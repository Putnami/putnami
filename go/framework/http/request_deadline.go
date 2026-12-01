package http

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// defaultWriteTimeout bounds a response when ServerConfig.WriteTimeout is left
// unset, mirroring the struct tag's documented default.
const defaultWriteTimeout = 30 * time.Second

// writeTimeout resolves the server write timeout. Zero means the documented
// default; a negative value disables it.
func (c ServerConfig) writeTimeout() time.Duration {
	if c.WriteTimeout == 0 {
		return defaultWriteTimeout
	}
	return c.WriteTimeout
}

// requestDeadline is how long a request runs before its context ends with
// context.DeadlineExceeded: nine tenths of the write timeout. A disabled write
// timeout sets no deadline.
func (c ServerConfig) requestDeadline() time.Duration {
	return deadlineWithin(c.writeTimeout())
}

// deadlineWithin is the request deadline under a write timeout: nine tenths of
// it. Over HTTP/2, a write timeout that fires first resets the stream and
// cancels the request context, so a stalled handler would read
// context.Canceled, the error a caller that left produces. The margin also
// leaves the handler time to write its 5xx answer.
func deadlineWithin(writeTimeout time.Duration) time.Duration {
	return writeTimeout - writeTimeout/10
}

// longLivedRequest reports a request whose response outlives the write timeout
// on purpose: a WebSocket upgrade, a Server-Sent Events stream, or a gRPC or
// Connect stream. Each clears the server write deadline and bounds its own
// writes, so a request deadline would cut it.
func longLivedRequest(r *http.Request) bool {
	if isWebSocketRequest(r) || acceptsEventStream(r) {
		return true
	}
	contentType := firstHeaderValue(r.Header, "Content-Type")
	return hasPrefixFold(contentType, "application/grpc") ||
		hasPrefixFold(contentType, "application/connect+")
}

func hasPrefixFold(value, prefix string) bool {
	return len(value) >= len(prefix) && strings.EqualFold(value[:len(prefix)], prefix)
}

// requestContext is a request context that ends with
// context.DeadlineExceeded at its deadline, with its parent, or when the
// server cancels it, and starts no runtime timer of its own. It owns its done
// channel, created on the first Done, and implements AfterFunc, so a context
// derived from it, or a watch such as pgx's, registers on it without a
// goroutine. Once something waits on it, the shared sweeper ends it at its
// deadline, and learns of its parent's end by polling it every
// parentPollInterval (ADR 0006). A read of Err ends it at once when its
// deadline passed or its parent ended.
//
// It fixes how it ends on the first observation: past its deadline, it ends
// with context.DeadlineExceeded even when its parent ended too; before it,
// with its parent's error. The server's cancel ends it with context.Canceled
// unless one of those ends came first.
type requestContext struct {
	context.Context
	deadline time.Time

	// end is the context's end: running, canceled or deadline exceeded. It is
	// written under mu and read without it.
	end atomic.Uint32

	mu         sync.Mutex
	done       chan struct{} // nil until the first Done
	afterFuncs []afterFunc
	inline     [2]afterFunc // backs afterFuncs for the usual one or two watches
	nextFunc   uint64
	watched    bool // registered with the sweeper; under mu

	sweepIndex int // index in the sweeper; under the sweeper's lock
}

// The ends of a request context.
const (
	running uint32 = iota
	endedCanceled
	endedDeadline
)

// afterFunc is a function registered with AfterFunc, and the id its stop
// function removes.
type afterFunc struct {
	id uint64
	f  func()
}

// closedChan is the done channel of a context that ended before anything
// asked for it.
var closedChan = func() chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}()

// cancelCtxKey is the key under which the context package resolves the
// cancellation state of a context, as context.Cause asks for it. It is nil
// when the probe finds none. The request context answers nil for it, so
// context.Cause reads its Err and a derived context registers through
// AfterFunc.
var cancelCtxKey = probeCancelCtxKey()

// keyProbe is an ended context that records the first key a Value call asks
// for.
type keyProbe struct {
	context.Context
	key any
}

func (p *keyProbe) Err() error {
	return context.Canceled
}

func (p *keyProbe) Value(key any) any {
	if p.key == nil {
		p.key = key
	}
	return nil
}

// probeCancelCtxKey returns the key context.Cause looks up first: the
// context package's cancellation key.
func probeCancelCtxKey() any {
	probe := &keyProbe{Context: context.Background()}
	if context.Cause(probe) == nil {
		return nil
	}
	return probe.key
}

// newRequestContext returns a context that ends with
// context.DeadlineExceeded after timeout, or with the parent, as
// requestContext states. The caller cancels it with cancel once the request
// is done.
func newRequestContext(parent context.Context, timeout time.Duration) *requestContext {
	c := &requestContext{}
	c.init(parent, timeout, time.Now())
	return c
}

// init sets up c, which nothing uses yet, as newRequestContext states for a
// request that started at now.
func (c *requestContext) init(parent context.Context, timeout time.Duration, now time.Time) {
	c.Context = parent
	c.deadline = now.Add(timeout)
	if cur, ok := parent.Deadline(); ok && cur.Before(c.deadline) {
		c.deadline = cur
	}
}

// observedEnd returns how c ends if it ended without being told: past its
// deadline, context.DeadlineExceeded; with its parent ended, the parent's
// end; otherwise running.
func (c *requestContext) observedEnd(now time.Time) uint32 {
	if !now.Before(c.deadline) {
		return endedDeadline
	}
	if err := c.Context.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return endedDeadline
		}
		return endedCanceled
	}
	return running
}

// finish ends c with end unless it already ended. It closes the done
// channel, leaves the sweeper and starts each registered function in its own
// goroutine, as the context package does.
func (c *requestContext) finish(end uint32) {
	c.mu.Lock()
	if c.end.Load() != running {
		c.mu.Unlock()
		return
	}
	c.finishLocked(end)
}

// finishLocked is finish for a caller that holds c.mu and checked that c
// still runs. It releases c.mu.
func (c *requestContext) finishLocked(end uint32) {
	c.end.Store(end)
	if c.done == nil {
		c.done = closedChan
	} else {
		close(c.done)
	}
	funcs := c.afterFuncs
	c.afterFuncs = nil
	registered := c.watched
	c.mu.Unlock()
	if registered {
		sweep.remove(c)
	}
	for _, af := range funcs {
		go af.f()
	}
}

// watchLocked registers c with the sweeper unless it is registered. The
// caller holds c.mu.
func (c *requestContext) watchLocked() {
	if !c.watched {
		c.watched = true
		sweep.add(c)
	}
}

// cancel ends the context with context.Canceled, unless it already ended: a
// context past its deadline, or whose parent ended, keeps that end.
func (c *requestContext) cancel() {
	c.mu.Lock()
	if c.end.Load() != running {
		c.mu.Unlock()
		return
	}
	end := c.observedEnd(time.Now())
	if end == running {
		end = endedCanceled
	}
	c.finishLocked(end)
}

// Deadline returns the instant the context ends with
// context.DeadlineExceeded.
func (c *requestContext) Deadline() (time.Time, bool) {
	return c.deadline, true
}

// Done returns the channel closed when the context ends. The first call
// creates it and has the sweeper watch the context.
func (c *requestContext) Done() <-chan struct{} {
	c.mu.Lock()
	if c.done != nil {
		done := c.done
		c.mu.Unlock()
		return done
	}
	if end := c.observedEnd(time.Now()); end != running {
		c.finishLocked(end)
		return closedChan
	}
	c.done = make(chan struct{})
	done := c.done
	c.watchLocked()
	c.mu.Unlock()
	return done
}

// Err returns why the context ended, or nil while it runs. A read past the
// deadline, or after the parent ended, ends the context.
func (c *requestContext) Err() error {
	end := c.end.Load()
	if end == running {
		if end = c.observedEnd(time.Now()); end == running {
			return nil
		}
		c.finish(end)
		end = c.end.Load()
	}
	if end == endedDeadline {
		return context.DeadlineExceeded
	}
	return context.Canceled
}

// AfterFunc calls f in its own goroutine once the context ends, as
// context.AfterFunc does, and returns the function that stops that call. The
// context package calls it for a context derived from this one and for
// context.AfterFunc, so neither starts a goroutine to follow it.
func (c *requestContext) AfterFunc(f func()) func() bool {
	c.mu.Lock()
	if c.end.Load() == running {
		if end := c.observedEnd(time.Now()); end != running {
			c.finishLocked(end)
			c.mu.Lock()
		}
	}
	if c.end.Load() != running {
		c.mu.Unlock()
		go f()
		return stopNothing
	}
	if c.afterFuncs == nil {
		c.afterFuncs = c.inline[:0]
	}
	c.nextFunc++
	id := c.nextFunc
	c.afterFuncs = append(c.afterFuncs, afterFunc{id: id, f: f})
	c.watchLocked()
	c.mu.Unlock()
	return func() bool { return c.stopAfterFunc(id) }
}

func stopNothing() bool { return false }

// stopAfterFunc removes the function registered under id and reports whether
// it removed it before the context ended.
func (c *requestContext) stopAfterFunc(id uint64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, af := range c.afterFuncs {
		if af.id == id {
			last := len(c.afterFuncs) - 1
			c.afterFuncs[i] = c.afterFuncs[last]
			c.afterFuncs[last] = afterFunc{}
			c.afterFuncs = c.afterFuncs[:last]
			return true
		}
	}
	return false
}

// Value answers nil for the context package's cancellation key, so
// context.Cause reads Err and a derived context registers through AfterFunc,
// and returns the parent's value for any other key.
func (c *requestContext) Value(key any) any {
	if key == cancelCtxKey && key != nil {
		return nil
	}
	return c.Context.Value(key)
}
