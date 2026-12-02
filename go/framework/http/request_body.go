package http

import (
	stderrors "errors"
	"io"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// requestBody is the body of a routed request. It enforces the route's body
// limit, and ends a read still waiting for the client at the request deadline,
// so a client that stalls mid-body gets an answer while the write timeout still
// allows one. It remembers which of the two ended a read, and the request
// answers 413 or 408 for it.
type requestBody struct {
	io.ReadCloser
	exceeded atomic.Bool
	timedOut atomic.Bool

	// w is the server's response writer, whose read deadline the body moves.
	w http.ResponseWriter
	// readBy is the request deadline. Zero means the request has none.
	// lateBy, after it and before the write timeout, ends a read that started
	// past readBy, which the cut at readBy could not see.
	readBy, lateBy time.Time

	mu    sync.Mutex
	timer *time.Timer
	// early counts the reads in flight that started before readBy, and late
	// those that started from readBy and before lateBy: the cut at readBy ends
	// only the first, the cut at lateBy both.
	early, late int
	stopped     bool

	// guarded records that the innermost route handler decided the answer,
	// and refused that it answered 413 or 408.
	guarded bool
	refused bool
}

// init sets up b, which nothing uses yet, to read body under limit, a
// negative limit reading it whole, and to end a read still waiting at readBy,
// or at lateBy for a read that started after readBy.
func (b *requestBody) init(w http.ResponseWriter, body io.ReadCloser, limit int64, readBy, lateBy time.Time) {
	b.ReadCloser = body
	if limit >= 0 {
		b.ReadCloser = http.MaxBytesReader(w, body, limit)
	}
	b.w = w
	b.readBy = readBy
	b.lateBy = lateBy
}

func (b *requestBody) Read(value []byte) (int, error) {
	slot := b.beginRead()
	n, err := b.ReadCloser.Read(value)
	if slot != nil {
		b.endRead(slot)
	}
	if err == nil {
		return n, nil
	}
	var maxErr *http.MaxBytesError
	switch {
	case err == io.EOF:
		// The whole body arrived: no read is left to end.
		b.stop()
	case stderrors.As(err, &maxErr):
		b.exceeded.Store(true)
	case stderrors.Is(err, os.ErrDeadlineExceeded):
		// A cut, or the server ReadTimeout before it, ended a read that
		// waited for the client: it did not send its body in time.
		b.timedOut.Store(true)
	}
	return n, err
}

// beginRead counts a read in flight, as early or late by when it starts, and
// on the first read starts the timer of the next cut: at readBy, or at lateBy
// for a first read past readBy. It returns the counter it incremented, nil for
// a read it does not count: one with no deadline, or one that starts at or
// past lateBy, which only ReadTimeout bounds. A body the handler never reads
// costs no timer.
func (b *requestBody) beginRead() *int {
	if b.readBy.IsZero() {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	var slot *int
	switch {
	case now.Before(b.readBy):
		slot = &b.early
	case now.Before(b.lateBy):
		slot = &b.late
	default:
		return nil
	}
	*slot++
	if b.timer == nil && !b.stopped {
		cut := b.readBy
		if slot == &b.late {
			cut = b.lateBy
		}
		b.timer = time.AfterFunc(time.Until(cut), b.cutRead)
	}
	return slot
}

func (b *requestBody) endRead(slot *int) {
	b.mu.Lock()
	*slot--
	b.mu.Unlock()
}

// cutRead ends the reads in flight that the current cut covers by moving the
// connection's read deadline to now, which only ever brings it forward: the
// request deadline never extends ReadTimeout. At readBy it ends a read that
// started before readBy, and otherwise rearms for lateBy: a handler busy with
// its own work past the deadline reads, in that margin, a body the client sent
// in time, and a read that waits for a client that stalls still ends before
// the write timeout. At lateBy it ends any read it counted. It holds b.mu, so
// once stop returns it touches the connection no more, and a connection that
// serves its next request keeps that request's read deadline.
func (b *requestBody) cutRead() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stopped {
		return
	}
	inFlight := b.early + b.late
	if time.Now().Before(b.lateBy) {
		// The cut at readBy.
		if b.early == 0 {
			b.timer.Reset(time.Until(b.lateBy))
			return
		}
		inFlight = b.early
	}
	if inFlight == 0 {
		return
	}
	// A writer that cannot move its read deadline, such as a recorder, keeps
	// the bound its host set.
	_ = http.NewResponseController(b.w).SetReadDeadline(time.Now()) //nolint:errcheck
}

// stop ends the deadline timer. It is idempotent.
func (b *requestBody) stop() {
	if b.readBy.IsZero() {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stopped = true
	if b.timer != nil {
		b.timer.Stop()
	}
}

// refusal returns the answer a body that ended a read in error decides: 413
// for a body past its limit, which wins, 408 for a body not received by its
// deadline, nil otherwise or for no body.
func (b *requestBody) refusal() *Response {
	switch {
	case b == nil:
		return nil
	case b.exceeded.Load():
		return payloadTooLargeResponse()
	case b.timedOut.Load():
		return requestTimeoutResponse()
	}
	return nil
}

// answer returns the response of a request whose handler returned resp: the
// body's refusal in its place, unless the handler already wrote its own answer
// to the response writer. It closes the stream of a replaced response.
func (b *requestBody) answer(p *ServerPlugin, resp *Response, wrote bool) *Response {
	b.guarded = true
	refusal := b.refusal()
	if refusal == nil || wrote {
		return resp
	}
	if resp != nil && resp.stream != nil {
		if err := resp.stream.Close(); err != nil {
			p.log.Error("close refused response stream", err)
		}
	}
	b.refused = true
	return refusal
}

// answerBodyRefusal is the innermost wrapper of every route handler: a request
// whose body ended a read past its limit or its deadline answers 413 or 408
// in place of what its handler returns, unless the handler wrote its own
// answer. It runs inside the middleware chain, so the access record carries
// the status the server writes.
func (p *ServerPlugin) answerBodyRefusal(next Handler) Handler {
	return func(ctx *Context) *Response {
		if ctx.state == nil || ctx.state.body.ReadCloser == nil {
			return next(ctx)
		}
		body := &ctx.state.body
		outer := ctx.Writer
		var writer http.ResponseWriter
		var written *statusWriter
		flusher, canFlush := outer.(http.Flusher)
		hijacker, canHijack := outer.(http.Hijacker)
		if canFlush && canHijack {
			slot := &ctx.state.bodyStatus
			slot.wrap(outer, flusher, hijacker)
			writer, written = slot, &slot.statusWriter
		} else {
			writer, written = newStatusWriter(outer)
		}
		ctx.Writer = writer
		resp := next(ctx)
		ctx.Writer = outer
		return body.answer(p, resp, written.status != 0)
	}
}
