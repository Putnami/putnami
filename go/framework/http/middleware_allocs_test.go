package http

import (
	"net/http/httptest"
	"testing"

	"go.putnami.dev/logger"
)

// TestRequestIDAndLoggingAllocations pins what the RequestID and Logging
// middleware add to a request that brings its own ID and logs no access
// record: per middleware, the closure the chain builds for next and the one
// context it installs, plus Logging's status writer.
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
	if got, want := run(chained)-run(bare), 5.0; got != want {
		t.Errorf("RequestID and Logging allocate %v objects, want %v", got, want)
	}
}
