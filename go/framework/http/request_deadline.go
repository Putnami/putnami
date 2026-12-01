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
// server cancels it, and starts no runtime timer of its own (ADR 0006).
//
// Once something waits on it (a Done, a derived context, a lookup of the
// context package's cancellation key), it creates its hub: a context.WithCancel
// over a private shim, which the context package registers on the shim once.
// Done returns the hub's channel and the cancellation key resolves to the hub,
// so a context derived from this one, through any number of value layers,
// registers in the hub's child map as it would on any cancel context, without
// a goroutine. The context's end cancels the hub through the shim, with the
// context's own error, so a derived context ends with
// context.DeadlineExceeded at the deadline.
//
// The shared sweeper ends a context with a hub at its deadline, and learns of
// its parent's end by polling it every parentPollInterval. A read of Err ends
// it at once when its deadline passed or its parent ended.
//
// It fixes how it ends on the first observation: past its deadline, it ends
// with context.DeadlineExceeded even when its parent ended too; before it,
// with its parent's error. The sweeper, which reads the parent at the
// deadline, takes the parent's end first. The server's cancel ends it with
// context.Canceled unless one of those ends came first.
type requestContext struct {
	context.Context
	deadline time.Time

	// end is the context's end: running, canceled, deadline exceeded, or the
	// end of its parent. It is written under mu and read without it.
	end atomic.Uint32

	mu       sync.Mutex
	hubEnd   func() // the function the hub registered on the shim; under mu
	watched  bool   // registered with the sweeper; under mu
	shim     hubShim
	hubOnce  sync.Once
	hub      context.Context
	hubReady atomic.Bool

	sweepIndex int // index in the sweeper; under the sweeper's lock
}

// The ends of a request context.
const (
	running uint32 = iota
	endedCanceled
	endedDeadline
	// endedWithParent is the end of a context whose parent ended first and
	// was canceled: its cause is the parent's.
	endedWithParent
)

// closedChan is the done channel of the shim of a context that ended.
var closedChan = func() chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}()

// openChan is the done channel of the shim of a running context: never
// closed, so the context package registers the hub on the shim.
var openChan = make(chan struct{})

// cancelCtxKey is the key under which the context package resolves the
// cancellation state of a context, as context.Cause and a derived context ask
// for it. It is nil when the probe finds none.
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
	c.shim.c = c
}

// observedEnd returns how c ends if it ended without being told, with the
// deadline first: past its deadline, context.DeadlineExceeded; with its parent
// ended, the parent's end; otherwise running.
func (c *requestContext) observedEnd(now time.Time) uint32 {
	if !now.Before(c.deadline) {
		return endedDeadline
	}
	return c.parentEnd()
}

// parentEnd returns the end c takes from its parent, or running while the
// parent runs.
func (c *requestContext) parentEnd() uint32 {
	err := c.Context.Err()
	switch {
	case err == nil:
		return running
	case errors.Is(err, context.DeadlineExceeded):
		return endedDeadline
	default:
		return endedWithParent
	}
}

// finish ends c with end unless it already ended: it leaves the sweeper and
// cancels the hub with c's error.
func (c *requestContext) finish(end uint32) {
	c.mu.Lock()
	if c.end.Load() != running {
		c.mu.Unlock()
		return
	}
	c.end.Store(end)
	hubEnd := c.hubEnd
	c.hubEnd = nil
	watched := c.watched
	c.mu.Unlock()
	if watched {
		sweep.remove(c)
	}
	if hubEnd != nil {
		hubEnd()
	}
}

// cancel ends the context with context.Canceled, unless it already ended: a
// context past its deadline, or whose parent ended, keeps that end.
func (c *requestContext) cancel() {
	if c.end.Load() != running {
		return
	}
	end := c.observedEnd(time.Now())
	if end == running {
		end = endedCanceled
	}
	c.finish(end)
}

// hubContext returns the hub, creating it on the first call and registering
// c with the sweeper.
func (c *requestContext) hubContext() context.Context {
	if c.hubReady.Load() {
		return c.hub
	}
	c.hubOnce.Do(func() {
		if c.end.Load() == running {
			if end := c.observedEnd(time.Now()); end != running {
				c.finish(end)
			}
		}
		// The context package registers the hub on the shim: through the
		// shim's AfterFunc while c runs, at once when c ended.
		c.hub, _ = context.WithCancel(&c.shim) //nolint:govet // the shim's end cancels the hub
		c.mu.Lock()
		if c.end.Load() == running && !c.watched {
			c.watched = true
			sweep.add(c)
		}
		c.mu.Unlock()
		c.hubReady.Store(true)
	})
	return c.hub
}

// Deadline returns the instant the context ends with
// context.DeadlineExceeded.
func (c *requestContext) Deadline() (time.Time, bool) {
	return c.deadline, true
}

// Done returns the hub's channel, closed when the context ends.
func (c *requestContext) Done() <-chan struct{} {
	return c.hubContext().Done()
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
	return endErr(end)
}

func endErr(end uint32) error {
	switch end {
	case running:
		return nil
	case endedDeadline:
		return context.DeadlineExceeded
	default:
		return context.Canceled
	}
}

// Value resolves the context package's cancellation key to the hub, so a
// derived context registers on it and context.Cause reads its cause, and
// returns the parent's value for any other key.
func (c *requestContext) Value(key any) any {
	if key == cancelCtxKey && key != nil {
		return c.hubContext().Value(key)
	}
	return c.Context.Value(key)
}

// hubShim is the parent of a request context's hub: it reports the request
// context's end, and its AfterFunc hands the hub's cancellation to it.
type hubShim struct {
	c *requestContext
}

func (s *hubShim) Deadline() (time.Time, bool) { return s.c.deadline, true }

// Done is closed once the request context ended, so a hub created after the
// end is canceled at once.
func (s *hubShim) Done() <-chan struct{} {
	if s.c.end.Load() != running {
		return closedChan
	}
	return openChan
}

func (s *hubShim) Err() error { return endErr(s.c.end.Load()) }

// Value answers the parent's cancellation state when the request context
// ended with its parent, so the hub records the parent's cause, and nil
// otherwise, so context.Cause reads Err.
func (s *hubShim) Value(key any) any {
	if key == cancelCtxKey && key != nil && s.c.end.Load() == endedWithParent {
		return s.c.Context.Value(key)
	}
	return nil
}

// AfterFunc records the hub's cancellation, which the request context's end
// calls. The hub is never canceled on its own, so its stop does nothing.
func (s *hubShim) AfterFunc(f func()) func() bool {
	c := s.c
	c.mu.Lock()
	if c.end.Load() != running {
		c.mu.Unlock()
		go f()
		return stopNothing
	}
	c.hubEnd = f
	c.mu.Unlock()
	return stopNothing
}

func stopNothing() bool { return false }
