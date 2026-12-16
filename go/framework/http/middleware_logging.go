package http

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"go.putnami.dev/errors"
	"go.putnami.dev/logger"
	"go.putnami.dev/protocol/telemetry"
)

// requestIDCtxKey is the unexported context key under which the RequestID
// middleware stores the correlation ID inside the request context.Context.
type requestIDCtxKey struct{}

// requestIDContext is a context.Context that carries a request ID under
// requestIDCtxKey and delegates everything else to its parent. It also holds
// the X-Request-Id header value, so the middleware allocates one object for
// both, and the incoming X-Request-Id value a record carries as request_id.
type requestIDContext struct {
	context.Context
	id       string
	incoming string
	header   [1]string
}

// Value returns the request ID for requestIDCtxKey, the context itself for
// logger.RequestTraceIDsKey, so a record carries the incoming request id, and
// the parent's value for any other key.
func (c *requestIDContext) Value(key any) any {
	switch key.(type) {
	case requestIDCtxKey:
		return c.id
	case logger.RequestTraceIDsKey:
		return c
	}
	return c.Context.Value(key)
}

// RequestTraceIDs returns the ids the request took at entry, and as request
// id the incoming X-Request-Id value when it differs from the trace id and
// holds at most telemetry.MaxRequestIDBytes bytes.
func (c *requestIDContext) RequestTraceIDs() (traceID, spanID, requestID string) {
	if ids, ok := c.Context.Value(logger.RequestTraceIDsKey{}).(logger.RequestTraceIDs); ok {
		traceID, spanID, requestID = ids.RequestTraceIDs()
	}
	if c.incoming != "" && c.incoming != traceID && len(c.incoming) <= telemetry.MaxRequestIDBytes {
		requestID = c.incoming
	}
	return traceID, spanID, requestID
}

// RequestIDFromContext extracts the correlation ID stored by the RequestID
// middleware from a context.Context, or "" if none is present. It is wired into
// the logger's pluggable trace extraction (see the init below) so context-aware
// logs of a request the server did not route carry the same ID as the access
// log.
func RequestIDFromContext(ctx context.Context) string {
	id, ok := ctx.Value(requestIDCtxKey{}).(string)
	if !ok {
		return ""
	}
	return id
}

// init bridges the RequestID middleware's context value into the logger's
// pluggable trace extraction so that any *Ctx log emitted from a handler or
// service correlates to the request out of the box. A real telemetry package
// (e.g. go.putnami.dev/telemetry) may install a richer extractor; to avoid
// clobbering it we only set the default bridge when none has been registered
// yet, and the bridge itself falls through to "" so a telemetry-set value still
// wins when this is the active extractor and no request ID is present. A
// request the server routed carries its own ids, which win over the bridge.
func init() {
	if logger.TraceIDFromContext == nil {
		logger.TraceIDFromContext = RequestIDFromContext
	}
}

// RequestID middleware establishes a correlation ID for each request. It echoes
// an inbound X-Request-ID header when present and the request's trace id
// otherwise (telemetry/request-logs). The resolved ID is
// stored on the Context (ctx.RequestID), injected into the request
// context.Context (see RequestIDFromContext), and echoed on the response via
// X-Request-ID. It leaves the trace id the records carry as it is: a record
// carries an incoming X-Request-ID other than the trace id as request_id.
func RequestID() Middleware {
	return func(ctx *Context, next Handler) *Response {
		incoming := firstHeaderValue(ctx.Request.Header, requestIDHeader)
		id := incoming
		if id == "" {
			id, _ = ctx.RequestTraceIDs()
		}
		if id == "" {
			id = newTraceID()
		}
		ctx.RequestID = id
		idCtx := ctx.allocRequestIDContext()
		*idCtx = requestIDContext{Context: ctx.Context(), id: id, incoming: incoming, header: [1]string{id}}
		ctx.SetContext(idCtx)
		// A full slice of the context's own array: an append to the header
		// copies it, and the ID the context answers is a field of its own, so
		// neither an append nor a write to the header changes it.
		ctx.Writer.Header()[requestIDHeader] = idCtx.header[:]
		return next(ctx)
	}
}

// The canonical forms of the correlation headers, as net/http stores them.
const (
	requestIDHeader  = "X-Request-Id"
	cloudTraceHeader = "X-Cloud-Trace-Context"
)

// firstHeaderValue returns the first value of h under key, a canonical header
// name, or "" when h has none.
func firstHeaderValue(h http.Header, key string) string {
	if values := h[key]; len(values) > 0 {
		return values[0]
	}
	return ""
}

// newTraceID returns a random W3C trace id, for a request the server did not
// route and that so took no ids at entry.
func newTraceID() string {
	var id [32]byte
	putRandomHex(id[:])
	return string(id[:])
}

// LoggerOptions configures the logging middleware.
type LoggerOptions struct {
	// Logger is the logger to use. If nil, a default logger is created.
	Logger *logger.Logger
	// Exclude is a list of path prefixes to skip logging for (e.g., "/_/health").
	Exclude []string
}

// Logging middleware logs each request with method, path, status, and duration.
// The duration (durationMs) counts from the instant the server started handling
// the request, after routing, the instant its request deadline counts from; a
// Context built outside the server counts from the middleware.
// The status is the one written to the wire: a status the handler writes to
// ctx.Writer wins over the response it returns, and the record's level and
// outcome follow that status: a failure logs at error, any other request at
// debug.
//
//	server.Use(http.Logging(http.LoggerOptions{
//	    Exclude: []string{"/_/health"},
//	}))
func Logging(opts LoggerOptions) Middleware {
	log := opts.Logger
	if log == nil {
		log = logger.Default().Named("http")
	}

	return func(ctx *Context, next Handler) *Response {
		// Skip excluded paths
		for _, prefix := range opts.Exclude {
			if strings.HasPrefix(ctx.Path, prefix) {
				return next(ctx)
			}
		}

		// Install a fresh request-scoped field bag before the handler runs so
		// in-request work accumulates onto this one terminal record: event
		// publishes (S5) merge in as bag fields, and the 5xx path reads back the
		// real handler error recorded via logger.SetRequestError. Wrap whatever
		// context is current (e.g. the correlation id set by an outer RequestID
		// middleware) so the terminal record still correlates via traceId.
		bagCtx, _ := logger.NewFieldBagContext(ctx.Context())
		ctx.SetContext(bagCtx)

		writer, written := ctx.allocStatusWriter(ctx.Writer)
		ctx.Writer = writer

		// The record counts from the server's start of the request; a Context
		// built outside a server counts from here.
		start := ctx.startedAt
		if start.IsZero() {
			start = time.Now()
		}
		resp := next(ctx)

		// The logged status is the one on the wire: a status the handler wrote
		// to ctx.Writer is final, and otherwise the server writes resp.
		status := http.StatusOK
		switch {
		case written.status != 0:
			status = written.status
		case resp != nil && resp.Status != 0:
			status = resp.Status
		}

		// A handler that returns a 5xx after it wrote a lower status failed
		// mid-answer: the record keeps the written status and logs the failure.
		outcome := "success"
		switch {
		case status >= 500, resp != nil && resp.Status >= 500:
			outcome = "failure"
		case status == errors.StatusClientClosedRequest:
			outcome = "canceled"
		}

		routePath := ctx.Route
		if routePath == "" {
			routePath = ctx.Path
		}

		// A failure that recorded an error writes its error record. Any other
		// request logs at the level its access table gives
		// (telemetry/request-logs), looked up with the failing status of a
		// handler that failed mid-answer; off writes and counts nothing.
		reqCtx := ctx.Context()
		requestErr := logger.RequestError(reqCtx)
		level := logger.LevelError
		if outcome != "failure" || requestErr == nil {
			lookup := status
			if resp != nil && resp.Status >= 500 && status < 500 {
				lookup = resp.Status
			}
			access := requestAccessLevel(lookup, routePath)
			if access == telemetry.AccessOff {
				return resp
			}
			level = accessLogLevel(access)
		}

		// Build nothing the logger drops.
		if log.Skip(level) {
			return resp
		}

		durationMs := time.Since(start).Milliseconds()

		// Domain fields travel as one closed "http" group — exactly method,
		// routePath, status, outcome, durationMs. The correlation id is NOT
		// duplicated here (no requestId key); it surfaces as the top-level
		// traceId emitted by the *Ctx logging path, which re-reads the request
		// context at emit time so the record correlates whatever the order of
		// RequestID and Logging.
		httpGroup := slog.Any("http", map[string]any{
			"method":     ctx.Method,
			"routePath":  routePath,
			"status":     status,
			"outcome":    outcome,
			"durationMs": durationMs,
		})

		// Message is "[METHOD] routePath" for every status: severity plus the
		// structured error carry the failure, so no StatusText or error text
		// leaks into the message (matches the frozen conformance fixture).
		msg := "[" + ctx.Method + "] " + routePath
		switch level {
		case logger.LevelError:
			// requestErr may be nil when nothing recorded an error (e.g. a
			// handler returned a bare 500); ErrorCtx then emits no error field.
			log.ErrorCtx(reqCtx, msg, requestErr, httpGroup)
		case logger.LevelWarn:
			log.WarnCtx(reqCtx, msg, httpGroup)
		case logger.LevelInfo:
			log.InfoCtx(reqCtx, msg, httpGroup)
		default:
			log.DebugCtx(reqCtx, msg, httpGroup)
		}

		return resp
	}
}

// statusWriter records the final status a handler writes to the wrapped
// writer: the first WriteHeader outside the informational 1xx range, or 200
// when the handler writes, copies or flushes a body first. Status 0 means nothing was
// written.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	informational := code >= 100 && code <= 199 && code != http.StatusSwitchingProtocols
	if w.status == 0 && !informational {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

// ReadFrom keeps the wrapped writer's io.ReaderFrom, so a copy to the
// response still reaches sendfile.
func (w *statusWriter) ReadFrom(r io.Reader) (int64, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if readerFrom, ok := w.ResponseWriter.(io.ReaderFrom); ok {
		return readerFrom.ReadFrom(r)
	}
	return io.Copy(struct{ io.Writer }{w.ResponseWriter}, r)
}

// Unwrap returns the wrapped writer, so http.ResponseController reaches it.
func (w *statusWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

type statusFlusher struct {
	recorder *statusWriter
	flusher  http.Flusher
}

func (w statusFlusher) Flush() {
	if w.recorder.status == 0 {
		w.recorder.status = http.StatusOK
	}
	w.flusher.Flush()
}

type statusHijacker struct{ hijacker http.Hijacker }

func (w statusHijacker) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return w.hijacker.Hijack()
}

// flushHijackStatusWriter is a statusWriter over a writer that flushes and
// hijacks.
type flushHijackStatusWriter struct {
	statusWriter
	statusFlusher
	statusHijacker
}

// wrap sets sw up over w, which flushes through flusher and hijacks through
// hijacker, with no status recorded.
func (sw *flushHijackStatusWriter) wrap(w http.ResponseWriter, flusher http.Flusher, hijacker http.Hijacker) {
	sw.statusWriter = statusWriter{ResponseWriter: w}
	sw.statusFlusher = statusFlusher{&sw.statusWriter, flusher}
	sw.statusHijacker = statusHijacker{hijacker}
}

// flushStatusWriter is a statusWriter over a writer that flushes.
type flushStatusWriter struct {
	statusWriter
	statusFlusher
}

// hijackStatusWriter is a statusWriter over a writer that hijacks.
type hijackStatusWriter struct {
	statusWriter
	statusHijacker
}

// newStatusWriter wraps w in a statusWriter that implements http.Flusher and
// http.Hijacker exactly when w does. It returns the writer to hand down and
// the recorder to read the status from.
func newStatusWriter(w http.ResponseWriter) (http.ResponseWriter, *statusWriter) {
	flusher, canFlush := w.(http.Flusher)
	hijacker, canHijack := w.(http.Hijacker)
	switch {
	case canFlush && canHijack:
		sw := &flushHijackStatusWriter{}
		sw.wrap(w, flusher, hijacker)
		return sw, &sw.statusWriter
	case canFlush:
		sw := &flushStatusWriter{statusWriter: statusWriter{ResponseWriter: w}}
		sw.statusFlusher = statusFlusher{&sw.statusWriter, flusher}
		return sw, &sw.statusWriter
	case canHijack:
		sw := &hijackStatusWriter{statusWriter: statusWriter{ResponseWriter: w}, statusHijacker: statusHijacker{hijacker}}
		return sw, &sw.statusWriter
	}
	sw := &statusWriter{ResponseWriter: w}
	return sw, sw
}
