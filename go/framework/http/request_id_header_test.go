package http

import (
	"net/http/httptest"
	"testing"
)

// TestRequestIDHeaderDoesNotReachItsContext pins that the header value the
// RequestID middleware shares an object with cannot change the ID its context
// carries: an append to the header copies it.
func TestRequestIDHeaderDoesNotReachItsContext(t *testing.T) {
	handler := Chain(RequestID())(func(ctx *Context) *Response {
		values := ctx.Writer.Header()[requestIDHeader]
		if len(values) != 1 || cap(values) != 1 || values[0] != ctx.RequestID {
			t.Errorf("header %v (cap %d), want the one request ID %q in a full slice", values, cap(values), ctx.RequestID)
		}
		ctx.Writer.Header()[requestIDHeader] = append(values, "appended")
		if got := RequestIDFromContext(ctx.Context()); got != ctx.RequestID {
			t.Errorf("RequestIDFromContext = %q after the append, want %q", got, ctx.RequestID)
		}
		return nil
	})

	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set(requestIDHeader, "inbound-id")
	handler(NewContext(httptest.NewRecorder(), req))
}
