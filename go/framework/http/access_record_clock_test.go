package http

import (
	"net/http/httptest"
	"testing"
	"time"

	"go.putnami.dev/logger"
)

// TestLoggingCountsFromTheRequestStart pins that the access record measures
// the request from the server's start of it, the instant the request deadline
// counts from, not from the moment the logging middleware runs.
func TestLoggingCountsFromTheRequestStart(t *testing.T) {
	sink := logger.NewMemorySink()
	log := logger.New("test", logger.LevelDebug, sink)
	handler := Chain(Logging(LoggerOptions{Logger: log}))(func(*Context) *Response {
		return JSON("ok")
	})

	ctx := NewContext(httptest.NewRecorder(), httptest.NewRequest("GET", "/users", nil))
	ctx.startedAt = time.Now().Add(-1500 * time.Millisecond)
	handler(ctx)

	if len(sink.Entries) != 1 {
		t.Fatalf("expected 1 log entry, got %d", len(sink.Entries))
	}
	durationMs, ok := httpTerminalGroup(t, sink.Entries[0])["durationMs"].(int64)
	if !ok || durationMs < 1500 {
		t.Errorf("durationMs = %v, want at least the 1500 ms since the request started", durationMs)
	}
}

// TestServerSharesTheRequestStartWithTheDeadline pins that the request
// context's deadline counts from the instant the Context records as the
// request start.
func TestServerSharesTheRequestStartWithTheDeadline(t *testing.T) {
	server := NewServerPlugin(ServerConfig{WriteTimeout: 10 * time.Second})
	var started time.Time
	var deadline time.Time
	server.GET("/start", func(ctx *Context) *Response {
		started = ctx.startedAt
		deadline, _ = ctx.Context().Deadline()
		return NoContent()
	})
	server.wrapRoutesOnce()
	server.buildHandler()(httptest.NewRecorder(), httptest.NewRequest("GET", "/start", nil))

	if started.IsZero() {
		t.Fatal("the server recorded no request start on the Context")
	}
	if want := started.Add(deadlineWithin(10 * time.Second)); !deadline.Equal(want) {
		t.Errorf("deadline = %v, want the request start plus nine tenths of the write timeout, %v", deadline, want)
	}
}

// TestRouteWriteTimeoutCountsFromTheRequestStart pins that a route with its
// own write timeout builds its request deadline from the same start.
func TestRouteWriteTimeoutCountsFromTheRequestStart(t *testing.T) {
	server := NewServerPlugin(ServerConfig{WriteTimeout: 10 * time.Second})
	var started, deadline time.Time
	server.Route("GET", "/slow", func(ctx *Context) *Response {
		started = ctx.startedAt
		deadline, _ = ctx.Context().Deadline()
		return NoContent()
	}, WithWriteTimeout(time.Minute))
	server.wrapRoutesOnce()
	server.buildHandler()(httptest.NewRecorder(), httptest.NewRequest("GET", "/slow", nil))

	if started.IsZero() {
		t.Fatal("the server recorded no request start on the Context")
	}
	if want := started.Add(deadlineWithin(time.Minute)); !deadline.Equal(want) {
		t.Errorf("deadline = %v, want the request start plus nine tenths of the route's write timeout, %v", deadline, want)
	}
}
