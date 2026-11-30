package http

import (
	"net/http/httptest"
	"testing"

	"go.putnami.dev/logger"
	"go.putnami.dev/protocol/features/spectest"
)

// TestChainAllocatesNothingPerRequest pins that a request walks a composed
// chain without allocating: every middleware gets the next handler the chain
// built once.
func TestChainAllocatesNothingPerRequest(t *testing.T) {
	spectest.Proves(t, "go/http-services", "middleware-order", "middleware-is-composed-once-not-per-request")
	pass := func(ctx *Context, next Handler) *Response { return next(ctx) }
	resp := NoContent()
	composed := Chain(pass, pass, pass)(func(*Context) *Response { return resp })
	ctx := NewContext(&benchWriter{header: make(map[string][]string)}, httptest.NewRequest("GET", "/tasks", nil))
	if got := testing.AllocsPerRun(100, func() { composed(ctx) }); got != 0 {
		t.Errorf("a request through three middleware allocates %v objects, want 0", got)
	}
}

// TestRequestIDAndLoggingAllocations pins what the RequestID and Logging
// middleware add to a request that brings its own ID and logs no access
// record: the one context each installs, plus Logging's status writer.
func TestRequestIDAndLoggingAllocations(t *testing.T) {
	log := logger.New("test", logger.LevelInfo, logger.NewMemorySink())
	handler := func(*Context) *Response { return nil }
	bare := Chain()(handler)
	chained := Chain(RequestID(), Logging(LoggerOptions{Logger: log}))(handler)

	req := httptest.NewRequest("GET", "/tasks", nil)
	req.Header.Set(requestIDHeader, "inbound-id")
	w := &benchWriter{header: make(map[string][]string, 1)}
	run := func(h Handler) float64 {
		return testing.AllocsPerRun(100, func() {
			ctx := NewContext(w, req)
			h(ctx)
		})
	}
	if got, want := run(chained)-run(bare), 3.0; got != want {
		t.Errorf("RequestID and Logging allocate %v objects, want %v", got, want)
	}
}
