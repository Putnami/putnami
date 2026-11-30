package http

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"go.putnami.dev/errors"
	"go.putnami.dev/logger"
)

// requestIDCtxKey is the unexported context key under which the RequestID
// middleware stores the correlation ID inside the request context.Context.
type requestIDCtxKey struct{}

// requestIDContext is a context.Context that carries a request ID under
// requestIDCtxKey and delegates everything else to its parent. It also holds
// the X-Request-Id header value, so the middleware allocates one object for
// both.
type requestIDContext struct {
	context.Context
	id     string
	header [1]string
}

// Value returns the request ID for requestIDCtxKey and the parent's value for
// any other key.
func (c *requestIDContext) Value(key any) any {
	if _, ok := key.(requestIDCtxKey); ok {
		return c.id
	}
	return c.Context.Value(key)
}

// RequestIDFromContext extracts the correlation ID stored by the RequestID
// middleware from a context.Context, or "" if none is present. It is wired into
// the logger's pluggable trace extraction (see the init below) so context-aware
// application and error logs carry the same ID as the access log.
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
// wins when this is the active extractor and no request ID is present.
func init() {
	if logger.TraceIDFromContext == nil {
		logger.TraceIDFromContext = RequestIDFromContext
	}
}

// RequestID middleware establishes a correlation ID for each request. It reuses
// an inbound X-Request-ID or X-Cloud-Trace-Context header when present and
// generates a fresh ID otherwise, so every request is correlatable. The
// resolved ID is stored on the Context (ctx.RequestID), injected into the
// request context.Context (so context-aware logs correlate via
// logger.TraceIDFromContext — see RequestIDFromContext), and echoed on the
// response via X-Request-ID.
func RequestID() Middleware {
	return func(ctx *Context, next func() *Response) *Response {
		traceID := firstHeaderValue(ctx.Request.Header, requestIDHeader)
		if traceID == "" {
			traceID = firstHeaderValue(ctx.Request.Header, cloudTraceHeader)
		}
		if traceID == "" {
			traceID = generateRequestID()
		}
		ctx.RequestID = traceID
		idCtx := ctx.allocRequestIDContext()
		*idCtx = requestIDContext{Context: ctx.Context(), id: traceID, header: [1]string{traceID}}
		ctx.SetContext(idCtx)
		// A full slice of the context's own array: an append to the header
		// copies it, and the ID the context answers is a field of its own, so
		// neither an append nor a write to the header changes it.
		ctx.Writer.Header()[requestIDHeader] = idCtx.header[:]
		return next()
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

// requestIDPrefix is the random 64-bit half every request ID of this process
// starts with, and requestIDCounter numbers the IDs this process generates.
var (
	requestIDPrefix  = newRequestIDPrefix()
	requestIDCounter atomic.Uint64
)

// newRequestIDPrefix returns 16 hex digits of entropy. On the vanishingly rare
// chance the entropy source fails, it derives them from the start time.
func newRequestIDPrefix() [16]byte {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		binary.BigEndian.PutUint64(raw[:], uint64(time.Now().UnixNano()))
	}
	var prefix [16]byte
	hex.Encode(prefix[:], raw[:])
	return prefix
}

// generateRequestID returns a 128-bit hex correlation ID: the process prefix
// followed by the next value of the process counter, so two IDs of one
// process never repeat and two processes share an ID only if their random
// prefixes collide.
func generateRequestID() string {
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], requestIDCounter.Add(1))
	var id [32]byte
	copy(id[:16], requestIDPrefix[:])
	hex.Encode(id[16:], counter[:])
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

	return func(ctx *Context, next func() *Response) *Response {
		// Skip excluded paths
		for _, prefix := range opts.Exclude {
			if strings.HasPrefix(ctx.Path, prefix) {
				return next()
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
		resp := next()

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

		// Any other outcome logs at debug: build nothing the logger drops.
		if outcome != "failure" && log.Skip(logger.LevelDebug) {
			return resp
		}

		durationMs := time.Since(start).Milliseconds()

		routePath := ctx.Route
		if routePath == "" {
			routePath = ctx.Path
		}

		// Re-read the request context at emit time so the terminal record
		// correlates via traceId regardless of RequestID/Logging ordering: a
		// RequestID middleware that runs inside next() attaches its id above the
		// bag, and reqCtx still resolves the bag beneath it.
		reqCtx := ctx.Context()

		// Domain fields travel as one closed "http" group — exactly method,
		// routePath, status, outcome, durationMs. The correlation id is NOT
		// duplicated here (no requestId key); it surfaces as the top-level
		// traceId emitted by the *Ctx logging path.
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
		switch {
		case outcome == "failure":
			// RequestError may be nil when nothing recorded an error (e.g. a
			// handler returned a bare 500); ErrorCtx then emits no error field.
			log.ErrorCtx(reqCtx, msg, logger.RequestError(reqCtx), httpGroup)
		default:
			// The access line is debug: a served request is counted by the
			// http.server.* metrics, and info stays readable under load.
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
