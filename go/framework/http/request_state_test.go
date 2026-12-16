package http

import (
	"bufio"
	"bytes"
	"context"
	stderrors "errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"go.putnami.dev/logger"
)

// hijackWriter is a response writer that flushes and hijacks, as an HTTP/1
// response writer does.
type hijackWriter struct {
	benchWriter
}

func (*hijackWriter) Flush() {}

func (*hijackWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return nil, nil, stderrors.New("hijack not supported")
}

// serveOnce serves one request through the server's handler, with the given
// middleware installed and a writer that flushes and hijacks, and returns the
// Context the route saw and the writer.
func serveOnce(t *testing.T, middleware ...Middleware) (*Context, *hijackWriter) {
	t.Helper()
	w := &hijackWriter{benchWriter{header: make(http.Header)}}
	return serveOnceOn(t, w, middleware...), w
}

// serveOnceOn serves one request through the server's handler on w, with the
// given middleware installed, and returns the Context the route saw.
func serveOnceOn(t *testing.T, w http.ResponseWriter, middleware ...Middleware) *Context {
	t.Helper()
	server := NewServerPlugin(ServerConfig{})
	for _, mw := range middleware {
		server.Use(mw)
	}
	var seen *Context
	server.GET("/tasks", func(ctx *Context) *Response {
		seen = ctx
		return NoContent()
	})
	server.wrapRoutesOnce()
	server.buildHandler()(w, httptest.NewRequest("GET", "/tasks", nil))
	if seen == nil {
		t.Fatal("the route did not run")
	}
	return seen
}

// TestRequestStateStatusWriterKeepsTheWritersInterfaces pins that the status
// writer Logging takes from the request state flushes, hijacks, unwraps and
// reaches io.ReaderFrom like the one it allocates.
func TestRequestStateStatusWriterKeepsTheWritersInterfaces(t *testing.T) {
	inner := &hijackableRecorder{ResponseRecorder: httptest.NewRecorder()}
	log := logger.New("test", logger.LevelInfo, logger.NewMemorySink())
	ctx := serveOnceOn(t, inner, Logging(LoggerOptions{Logger: log}))

	seen := ctx.Writer
	if seen != http.ResponseWriter(&ctx.state.status) {
		t.Fatal("Logging's status writer is not the request state's")
	}
	flusher, ok := seen.(http.Flusher)
	if !ok {
		t.Fatal("the status writer does not implement http.Flusher")
	}
	flusher.Flush()
	if !inner.Flushed {
		t.Error("Flush did not reach the wrapped writer")
	}
	hijacker, ok := seen.(http.Hijacker)
	if !ok {
		t.Fatal("the status writer does not implement http.Hijacker")
	}
	if _, _, err := hijacker.Hijack(); err != nil || !inner.hijacked {
		t.Errorf("Hijack did not reach the wrapped writer: %v", err)
	}
	if unwrapper, ok := seen.(interface{ Unwrap() http.ResponseWriter }); !ok || unwrapper.Unwrap() != http.ResponseWriter(inner) {
		t.Error("Unwrap does not return the wrapped writer")
	}
	_, err := io.Copy(seen, struct{ io.Reader }{strings.NewReader("body")})
	if !inner.readFrom || !stderrors.Is(err, http.ErrBodyNotAllowed) {
		t.Errorf("a copy to the status writer after a 204 did not reach the wrapped io.ReaderFrom: %v", err)
	}
}

// TestServerRequestStateHoldsTheRequest pins that a routed request's Context,
// deadline context, request ID context and status writer are the request
// state's own fields.
func TestServerRequestStateHoldsTheRequest(t *testing.T) {
	log := logger.New("test", logger.LevelInfo, logger.NewMemorySink())
	ctx, w := serveOnce(t, RequestID(), Logging(LoggerOptions{Logger: log}))

	state := ctx.state
	if state == nil || ctx != &state.ctx {
		t.Fatal("the route's Context is not the request state's")
	}
	if ctx.Request.Context() != context.Context(&state.deadline) {
		t.Error("the request context is not the request state's deadline context")
	}
	if ctx.Writer != http.ResponseWriter(&state.status) {
		t.Error("Logging's status writer is not the request state's")
	}
	if state.requestID.id == "" || state.requestID.id != ctx.RequestID {
		t.Errorf("the request state's ID context holds %q, want the request ID %q", state.requestID.id, ctx.RequestID)
	}
	if got := RequestIDFromContext(ctx.Context()); got != ctx.RequestID {
		t.Errorf("RequestIDFromContext = %q, want %q", got, ctx.RequestID)
	}
	if got := w.header.Get(requestIDHeader); got != ctx.RequestID {
		t.Errorf("X-Request-Id = %q, want %q", got, ctx.RequestID)
	}
	if state.status.ResponseWriter != http.ResponseWriter(w) {
		t.Error("Logging's status writer does not wrap the server's writer")
	}
	if w.status != http.StatusNoContent {
		t.Errorf("status written %d, want %d", w.status, http.StatusNoContent)
	}
}

// TestASecondMiddlewareUseAllocatesItsOwn pins that a middleware installed
// twice takes the request state's slot once: the inner use gets its own
// context and writer, and the outer one keeps what it installed.
func TestASecondMiddlewareUseAllocatesItsOwn(t *testing.T) {
	log := logger.New("test", logger.LevelInfo, logger.NewMemorySink())
	ctx, w := serveOnce(t,
		RequestID(), Logging(LoggerOptions{Logger: log}),
		RequestID(), Logging(LoggerOptions{Logger: log}))

	state := ctx.state
	if state.status.ResponseWriter != http.ResponseWriter(w) {
		t.Error("the outer status writer does not wrap the server's writer")
	}
	inner, ok := ctx.Writer.(*flushHijackStatusWriter)
	if !ok || inner == &state.status || inner.ResponseWriter != http.ResponseWriter(&state.status) {
		t.Error("the inner Logging does not wrap the outer one's status writer with its own")
	}
	innerID := RequestIDFromContext(ctx.Context())
	if innerID != ctx.RequestID {
		t.Errorf("RequestIDFromContext = %q, want the inner ID %q", innerID, ctx.RequestID)
	}
	// Both uses echo the request's trace id, each from a context of its own.
	if traceID, _ := ctx.RequestTraceIDs(); state.requestID.id != traceID || innerID != traceID {
		t.Errorf("the ID contexts hold %q and %q, want the trace id %q", state.requestID.id, innerID, traceID)
	}
	if inner, ok := ctx.Context().Value(logger.RequestTraceIDsKey{}).(*requestIDContext); !ok || inner == &state.requestID {
		t.Error("the inner RequestID does not install an ID context of its own")
	}
}

// TestRequestStateSlotsGoToOneCaller pins that each slot goes to one of many
// concurrent callers.
func TestRequestStateSlotsGoToOneCaller(t *testing.T) {
	state := &requestState{}
	ctx := &state.ctx
	ctx.state = state

	const callers = 16
	ids := make([]*requestIDContext, callers)
	recorders := make([]*statusWriter, callers)
	var wg sync.WaitGroup
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ids[i] = ctx.allocRequestIDContext()
			_, recorders[i] = ctx.allocStatusWriter(&hijackWriter{})
		}()
	}
	wg.Wait()

	idSlots, statusSlots := 0, 0
	for i := range callers {
		if ids[i] == &state.requestID {
			idSlots++
		}
		if recorders[i] == &state.status.statusWriter {
			statusSlots++
		}
	}
	if idSlots != 1 || statusSlots != 1 {
		t.Errorf("%d callers took the ID slot and %d the status slot, want 1 each", idSlots, statusSlots)
	}
}

// TestServerRequestAllocations pins what the server allocates for a routed
// request that brings no ID, with RequestID and Logging at the info level and
// a writer that flushes and hijacks: the request state, the request copy that
// carries its deadline, the generated ID and Logging's field bag context. A
// request with a body adds the reader http.MaxBytesReader returns; its limit
// is the request state's.
func TestServerRequestAllocations(t *testing.T) {
	log := logger.New("test", logger.LevelInfo, logger.NewMemorySink())
	server := NewServerPlugin(ServerConfig{})
	server.Use(RequestID())
	server.Use(Logging(LoggerOptions{Logger: log}))
	resp := NoContent()
	server.GET("/tasks", func(*Context) *Response { return resp })
	server.POST("/tasks", func(*Context) *Response { return resp })
	server.wrapRoutesOnce()
	handler := server.buildHandler()
	w := &hijackWriter{benchWriter{header: make(http.Header, 1)}}

	get := httptest.NewRequest("GET", "/tasks", nil)
	if got, want := testing.AllocsPerRun(100, func() { handler(w, get) }), 4.0; got != want {
		t.Errorf("a routed request allocates %v objects, want %v", got, want)
	}

	payload := []byte(`{"title":"a"}`)
	body := bytes.NewReader(payload)
	post := httptest.NewRequest("POST", "/tasks", nil)
	post.Body = io.NopCloser(body)
	if got, want := testing.AllocsPerRun(100, func() {
		body.Reset(payload)
		handler(w, post)
	}), 5.0; got != want {
		t.Errorf("a routed request with a body allocates %v objects, want %v", got, want)
	}
}
