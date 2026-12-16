package http

import (
	"net/http"
	"sync/atomic"
)

// requestState is what the server allocates for a routed request, in one
// object: the request's Context, its deadline context and its body limit, and
// the request ID context and status writer that the RequestID and Logging
// middleware take, each on its first use for the request. Anything that keeps
// one of them, such as the request's context, keeps the whole state reachable,
// the Context, the request and its writer included.
type requestState struct {
	ctx       Context
	deadline  requestContext
	body      requestBody
	requestID requestIDContext
	// traceIDs are the ids the request took at entry, and traceCtx answers
	// them when deadline does not.
	traceIDs requestTraceIDs
	traceCtx traceIDsContext
	status   flushHijackStatusWriter
	// bodyStatus records whether the route handler of a request with a body
	// wrote its own answer.
	bodyStatus flushHijackStatusWriter

	// requestIDTaken and statusTaken hand each slot to one caller only: a
	// later caller allocates its own.
	requestIDTaken atomic.Bool
	statusTaken    atomic.Bool
}

// allocRequestIDContext returns an unused request ID context for c's request:
// the request state's slot on its first call, a new one otherwise.
func (c *Context) allocRequestIDContext() *requestIDContext {
	if s := c.state; s != nil && s.requestIDTaken.CompareAndSwap(false, true) {
		return &s.requestID
	}
	return new(requestIDContext)
}

// allocStatusWriter wraps w as newStatusWriter does. The first writer that
// flushes and hijacks, as an HTTP/1 response writer does, takes the request
// state's slot.
func (c *Context) allocStatusWriter(w http.ResponseWriter) (http.ResponseWriter, *statusWriter) {
	if s := c.state; s != nil {
		flusher, canFlush := w.(http.Flusher)
		hijacker, canHijack := w.(http.Hijacker)
		if canFlush && canHijack && s.statusTaken.CompareAndSwap(false, true) {
			s.status.wrap(w, flusher, hijacker)
			return &s.status, &s.status.statusWriter
		}
	}
	return newStatusWriter(w)
}
