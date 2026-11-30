package http

// Middleware runs around the rest of a request's chain: it calls next with the
// request's Context to continue, and returns the response next returns or one
// of its own. A middleware that answers without calling next ends the chain.
// To change the context.Context the rest of the chain sees, it calls
// ctx.SetContext before next; a copy made with ctx.WithContext and passed to
// next keeps what the rest of the chain sets on it.
type Middleware func(ctx *Context, next Handler) *Response

// Handler is the final request handler that produces a response.
type Handler func(ctx *Context) *Response

// Chain composes middlewares into a single handler.
// Middlewares are called in order; the handler is called last.
//
//	chain := http.Chain(logging, auth, rateLimit)
//	handler := chain(myHandler)
//
// Composition happens once, when chain(handler) is called (e.g. at WrapAll
// time): a request walks the pre-built chain and allocates nothing for it.
func Chain(middlewares ...Middleware) func(Handler) Handler {
	return func(handler Handler) Handler {
		// Build the chain once, from right to left, into a single Handler.
		composed := handler
		for i := len(middlewares) - 1; i >= 0; i-- {
			mw, next := middlewares[i], composed
			composed = func(ctx *Context) *Response {
				return mw(ctx, next)
			}
		}
		return composed
	}
}
