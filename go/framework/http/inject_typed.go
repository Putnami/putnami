package http

import (
	"fmt"
	"reflect"

	"go.putnami.dev/inject"
)

// HandlerContext is the request context a typed injected handler takes as its
// last parameter: *Context for a route, *EndpointContext for an endpoint built
// with the api package.
type HandlerContext interface {
	*Context | *EndpointContext
}

// typedCall calls a typed handler with its dependencies. c is the request
// context Handle or HandleEndpoint received, base the Context it holds: its
// framework context carries the request's DI scope.
type typedCall func(ih *InjectedHandler, c any, base *Context) *Response

// Inject1 wraps a handler with one DI-resolved dependency, like Inject, and
// calls it without reflection. The request context is its last parameter.
// The dependency is resolved as Inject resolves it: a singleton once at
// finalization, a scoped dependency on each request.
//
//	server.GET("/users", http.Inject1(func(svc *UserService, ctx *http.Context) *http.Response {
//	    return http.JSON(svc.ListAll())
//	}))
func Inject1[A any, C HandlerContext](handler func(A, C) *Response) *InjectedHandler {
	if handler == nil {
		panic("http.Inject1: handler is nil")
	}
	ih := newTypedHandler("http.Inject1", typeOf[C](), typeOf[A]())
	ih.typed = func(ih *InjectedHandler, c any, base *Context) *Response {
		a, err := typedArg[A](ih, 0, base)
		if err != nil {
			return scopeFailureResponse(base.ctx, err)
		}
		return handler(a, requestContextAs[C](c))
	}
	return ih
}

// Inject2 is Inject1 for a handler with two dependencies.
func Inject2[A, B any, C HandlerContext](handler func(A, B, C) *Response) *InjectedHandler {
	if handler == nil {
		panic("http.Inject2: handler is nil")
	}
	ih := newTypedHandler("http.Inject2", typeOf[C](), typeOf[A](), typeOf[B]())
	ih.typed = func(ih *InjectedHandler, c any, base *Context) *Response {
		a, err := typedArg[A](ih, 0, base)
		if err != nil {
			return scopeFailureResponse(base.ctx, err)
		}
		b, err := typedArg[B](ih, 1, base)
		if err != nil {
			return scopeFailureResponse(base.ctx, err)
		}
		return handler(a, b, requestContextAs[C](c))
	}
	return ih
}

// Inject3 is Inject1 for a handler with three dependencies.
func Inject3[A, B, D any, C HandlerContext](handler func(A, B, D, C) *Response) *InjectedHandler {
	if handler == nil {
		panic("http.Inject3: handler is nil")
	}
	ih := newTypedHandler("http.Inject3", typeOf[C](), typeOf[A](), typeOf[B](), typeOf[D]())
	ih.typed = func(ih *InjectedHandler, c any, base *Context) *Response {
		a, err := typedArg[A](ih, 0, base)
		if err != nil {
			return scopeFailureResponse(base.ctx, err)
		}
		b, err := typedArg[B](ih, 1, base)
		if err != nil {
			return scopeFailureResponse(base.ctx, err)
		}
		d, err := typedArg[D](ih, 2, base)
		if err != nil {
			return scopeFailureResponse(base.ctx, err)
		}
		return handler(a, b, d, requestContextAs[C](c))
	}
	return ih
}

// Inject4 is Inject1 for a handler with four dependencies.
func Inject4[A, B, D, E any, C HandlerContext](handler func(A, B, D, E, C) *Response) *InjectedHandler {
	if handler == nil {
		panic("http.Inject4: handler is nil")
	}
	ih := newTypedHandler("http.Inject4", typeOf[C](), typeOf[A](), typeOf[B](), typeOf[D](), typeOf[E]())
	ih.typed = func(ih *InjectedHandler, c any, base *Context) *Response {
		a, err := typedArg[A](ih, 0, base)
		if err != nil {
			return scopeFailureResponse(base.ctx, err)
		}
		b, err := typedArg[B](ih, 1, base)
		if err != nil {
			return scopeFailureResponse(base.ctx, err)
		}
		d, err := typedArg[D](ih, 2, base)
		if err != nil {
			return scopeFailureResponse(base.ctx, err)
		}
		e, err := typedArg[E](ih, 3, base)
		if err != nil {
			return scopeFailureResponse(base.ctx, err)
		}
		return handler(a, b, d, e, requestContextAs[C](c))
	}
	return ih
}

func typeOf[T any]() reflect.Type {
	return reflect.TypeOf((*T)(nil)).Elem()
}

// newTypedHandler builds the metadata of a typed handler: its dependencies in
// order, then its request context. A dependency typed as a request context is
// refused, as Inject refuses a second one.
func newTypedHandler(name string, ctxType reflect.Type, deps ...reflect.Type) *InjectedHandler {
	ih := &InjectedHandler{
		params:   make([]injectedParam, len(deps)+1),
		ctxIndex: len(deps),
	}
	for i, dep := range deps {
		if dep == contextType || dep == endpointContextType {
			panic(name + ": function must have exactly one *Context or *EndpointContext parameter, its last one")
		}
		ih.params[i] = injectedParam{index: i, typ: dep, token: inject.TokenOf2(dep)}
	}
	ih.params[len(deps)] = injectedParam{index: len(deps), typ: ctxType, isContext: true}
	return ih
}

// typedArg returns the dependency at index i: the singleton resolved at
// finalization, or, for a scoped or lazy one, the value resolved now. A nil
// value yields the zero T, as Inject passes the parameter's zero.
func typedArg[T any](ih *InjectedHandler, i int, base *Context) (T, error) {
	var zero T
	p := &ih.params[i]
	val := ih.values[i]
	if p.isScoped || p.isLazy {
		var err error
		if val, err = ih.resolveParam(p, base.ctx); err != nil {
			return zero, err
		}
	}
	if val == nil {
		return zero, nil
	}
	if v, ok := val.(T); ok {
		return v, nil
	}
	// A value of another type assignable to T, as Inject passes it: a named
	// slice for its underlying type, a channel for a directional one.
	return reflect.ValueOf(val).Convert(p.typ).Interface().(T), nil //nolint:errcheck // Convert yields T
}

// requestContextAs returns the request context as the handler's context type.
// A handler that takes *EndpointContext served as a plain route, or the
// reverse, panics, as the reflective call of Inject does.
func requestContextAs[C HandlerContext](c any) C {
	ctx, ok := c.(C)
	if !ok {
		var want C
		panic(fmt.Sprintf("http: a typed injected handler takes %T, called with %T", want, c))
	}
	return ctx
}
