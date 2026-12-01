package http

import (
	"context"
	"fmt"
	"reflect"
	"sync"

	"go.putnami.dev/errors"
	"go.putnami.dev/inject"
	"go.putnami.dev/logger"
)

// scopeFailureResponse logs a per-request scoped DI resolution failure
// server-side and returns a generic 500. The internal error text (provider type
// names, wrapped messages) must not reach the client — this mirrors the
// sanitize-then-log pattern in server.go's buildHandler and the api resolver.
func scopeFailureResponse(ctx context.Context, err error) *Response {
	logger.Default().Named("http").ErrorCtx(ctx, "DI scope resolution failed", err)
	return InternalError("Internal Server Error")
}

var (
	contextType         = reflect.TypeOf((*Context)(nil))
	endpointContextType = reflect.TypeOf((*EndpointContext)(nil))
	responseType        = reflect.TypeOf((*Response)(nil))
)

// injectedParam describes a single parameter in an Inject-wrapped handler.
type injectedParam struct {
	index     int          // position in the function signature
	typ       reflect.Type // parameter type
	token     inject.Token // DI token (nil for context params)
	isContext bool         // true if this is *Context or *EndpointContext
	isScoped  bool         // true if this dep is scoped (resolved per-request)
	isLazy    bool         // true if this singleton is resolved on call (lazy container)
}

// InjectedHandler holds the metadata of a handler wrapped with Inject, or with
// one of the typed constructors Inject1 to Inject4. Before finalization,
// calling the handler panics. After finalization, singleton
// deps are pre-resolved and cached; scoped deps are resolved per-request. On a
// lazily started container (the build-time describe phase), singletons are not
// pre-resolved: each call resolves them from the container, which builds a
// singleton once and caches it.
type InjectedHandler struct {
	fn        reflect.Value // the handler Inject wraps; invalid for a typed handler
	typed     typedCall     // the call of a typed handler; nil for Inject
	params    []injectedParam
	ctxIndex  int // index of the *Context / *EndpointContext param
	finalized bool
	hasScoped bool                     // true if any param is scoped
	hasLazy   bool                     // true if any singleton param is resolved on call
	resolved  []reflect.Value          // pre-resolved values (zero value placeholder for context and scoped slots); Inject only
	values    []any                    // pre-resolved singletons (nil for context, scoped and lazy slots); typed handlers only
	cc        *inject.ContainerContext // container used for finalization (for idempotency check)
	argsPool  sync.Pool                // pool for []reflect.Value slices
}

// DependencyTokens returns the DI dependencies declared by the wrapped
// handler, excluding its request context. Build-time design discovery uses the
// same reflection metadata as runtime injection, so authors declare nothing a
// second time.
func (ih *InjectedHandler) DependencyTokens() []inject.Token {
	tokens := make([]inject.Token, 0, len(ih.params))
	for _, param := range ih.params {
		if !param.isContext {
			tokens = append(tokens, param.token)
		}
	}
	return tokens
}

// Inject wraps a function with DI-resolved parameters. Inject1 to Inject4 do
// the same for a handler with one to four dependencies followed by its
// request context, and call it without reflection.
//
// The function must return *Response. One parameter must be *Context (or
// *EndpointContext for use with the endpoint builder). All other parameters
// are resolved from the DI container.
//
// Singleton deps are resolved once at startup (zero per-request cost). The
// build-time describe phase starts the container lazily and resolves none of
// them, so a dependency that needs a live system, such as *database.Pool,
// never fails the build.
//
//	server.GET("/users", http.Inject(func(svc *UserService, ctx *http.Context) *http.Response {
//	    return http.JSON(svc.ListAll())
//	}))
func Inject(handler any) *InjectedHandler {
	fn := reflect.ValueOf(handler)
	ft := fn.Type()

	if ft.Kind() != reflect.Func {
		panic(fmt.Sprintf("http.Inject: expected a function, got %T", handler))
	}
	if ft.NumOut() != 1 || ft.Out(0) != responseType {
		panic(fmt.Sprintf("http.Inject: function must return *http.Response, got %s", ft))
	}

	ih := &InjectedHandler{
		fn:     fn,
		params: make([]injectedParam, ft.NumIn()),
	}

	ctxFound := false
	for i := 0; i < ft.NumIn(); i++ {
		pt := ft.In(i)
		if pt == contextType || pt == endpointContextType {
			if ctxFound {
				panic("http.Inject: function must have exactly one *Context or *EndpointContext parameter")
			}
			ctxFound = true
			ih.params[i] = injectedParam{index: i, typ: pt, isContext: true}
			ih.ctxIndex = i
		} else {
			ih.params[i] = injectedParam{
				index: i,
				typ:   pt,
				token: inject.TokenOf2(pt),
			}
		}
	}
	if !ctxFound {
		panic("http.Inject: function must have a *Context or *EndpointContext parameter")
	}

	return ih
}

// scopeContext extracts the framework context.Context from the handler's
// context parameter. This is the context where the server attaches the DI
// scope (via ctx.WithContext), NOT ctx.Request.Context() which is the raw
// HTTP request context without the scope.
func (ih *InjectedHandler) scopeContext(args []reflect.Value) context.Context {
	ctxVal := args[ih.ctxIndex].Interface()
	switch c := ctxVal.(type) {
	case *Context:
		return c.ctx
	case *EndpointContext:
		return c.ctx
	default:
		panic("http.Inject: unexpected context type")
	}
}

// Handle is the Handler func that gets registered on the router.
// Before finalization it panics. After finalization it calls the wrapped
// function with pre-resolved singletons and per-request scoped deps.
func (ih *InjectedHandler) Handle(ctx *Context) *Response {
	if !ih.finalized {
		panic("http.Inject: handler called before DI finalization — ensure the server plugin is used with app.Use()")
	}
	if ih.typed != nil {
		return ih.typed(ih, ctx, ctx)
	}

	argsp := ih.argsPool.Get().(*[]reflect.Value) //nolint:errcheck // pool always returns *[]reflect.Value
	args := *argsp
	copy(args, ih.resolved)
	args[ih.ctxIndex] = reflect.ValueOf(ctx)

	if ih.hasScoped || ih.hasLazy {
		scopeCtx := ih.scopeContext(args)
		if err := ih.resolvePerCall(args, scopeCtx); err != nil {
			ih.argsPool.Put(argsp)
			return scopeFailureResponse(scopeCtx, err)
		}
	}

	results := ih.fn.Call(args)
	ih.argsPool.Put(argsp)
	if results[0].IsNil() {
		return nil
	}
	return results[0].Interface().(*Response) //nolint:errcheck // return type validated in Inject()
}

// HandleEndpoint is like Handle but accepts *EndpointContext.
// Used by the EndpointBuilder when the injected function takes *EndpointContext.
func (ih *InjectedHandler) HandleEndpoint(ctx *EndpointContext) *Response {
	if !ih.finalized {
		panic("http.Inject: handler called before DI finalization — ensure the server plugin is used with app.Use()")
	}
	if ih.typed != nil {
		return ih.typed(ih, ctx, ctx.Context)
	}

	argsp := ih.argsPool.Get().(*[]reflect.Value) //nolint:errcheck // pool always returns *[]reflect.Value
	args := *argsp
	copy(args, ih.resolved)
	args[ih.ctxIndex] = reflect.ValueOf(ctx)

	if ih.hasScoped || ih.hasLazy {
		scopeCtx := ih.scopeContext(args)
		if err := ih.resolvePerCall(args, scopeCtx); err != nil {
			ih.argsPool.Put(argsp)
			return scopeFailureResponse(scopeCtx, err)
		}
	}

	results := ih.fn.Call(args)
	ih.argsPool.Put(argsp)
	if results[0].IsNil() {
		return nil
	}
	return results[0].Interface().(*Response) //nolint:errcheck // return type validated in Inject()
}

// resolvePerCall resolves the parameters that are not pre-resolved: scoped
// parameters from the request context's DI scope, and, on a lazily started
// container, singleton parameters from the container.
func (ih *InjectedHandler) resolvePerCall(args []reflect.Value, ctx context.Context) error {
	for i := range ih.params {
		p := &ih.params[i]
		if !p.isLazy && !p.isScoped {
			continue
		}
		val, err := ih.resolveParam(p, ctx)
		if err != nil {
			return err
		}
		args[p.index] = injectedValue(val, p.typ)
	}
	return nil
}

// resolveParam resolves one parameter that is not pre-resolved: a lazy
// singleton from the container, a scoped one from the request scope.
func (ih *InjectedHandler) resolveParam(p *injectedParam, ctx context.Context) (any, error) {
	if p.isLazy {
		val, err := ih.cc.Get(p.token)
		if err != nil {
			return nil, errors.Wrapf(err, CodeScope, "http.Inject: failed to resolve DI dependency",
				errors.String("token", inject.TokenName(p.token)))
		}
		return val, nil
	}
	val, err := inject.ResolveFromContext(ctx, p.token)
	if err != nil {
		return nil, errors.Wrapf(err, CodeScope, "scoped dependency resolution failed",
			errors.String("token", inject.TokenName(p.token)))
	}
	return val, nil
}

// Finalize resolves all DI parameters from the container. Singletons are
// resolved once and cached. Scoped deps are marked for per-request resolution.
// This is called by ServerPlugin.Configure().
//
// On a lazily started container (inject.ContainerContext.Lazy, the build-time
// describe phase), Finalize checks that each singleton has a provider but
// builds none: describe never builds an injected dependency. A handler
// finalized that way resolves its singletons when it is called. At real
// start-up the container is eager and every singleton resolves here, so a
// misconfiguration fails before the server listens.
//
// If cc is nil (no DI container was created), context-only handlers are
// finalized successfully. Handlers with DI dependencies return a clear
// error at startup instead of panicking at request time.
func (ih *InjectedHandler) Finalize(cc *inject.ContainerContext) error {
	if ih.finalized && ih.cc == cc {
		return nil // idempotent — already finalized with this container
	}
	// Build the new state in locals and commit it only on success, so a failed
	// re-finalization leaves the handler as it was.
	params := make([]injectedParam, len(ih.params))
	copy(params, ih.params)
	resolved := make([]reflect.Value, len(params))
	values := make([]any, len(params))
	hasScoped, hasLazy := false, false
	lazy := cc != nil && cc.Lazy()

	for i, p := range params {
		params[i].isScoped = false
		params[i].isLazy = false
		if p.isContext {
			resolved[p.index] = reflect.Zero(contextType)
			continue
		}

		if cc == nil {
			return errors.New(CodeScope,
				"http.Inject: handler requires a DI dependency but no DI container is available "+
					"— register providers with app.Provide/ProvideFunc",
				errors.String("token", inject.TokenName(p.token)))
		}

		paramType := p.typ

		// Check if this is a scoped provider — resolve per-request instead of at startup
		if cc.IsScopedProvider(p.token) {
			params[i].isScoped = true
			hasScoped = true
			// Use zero value as placeholder; resolved per-request in Handle
			resolved[p.index] = reflect.Zero(paramType)
			continue
		}

		// Lazy container (describe): build nothing, resolve on call. A missing
		// provider is a wiring mistake, not a missing live system, so it still
		// fails here.
		if lazy {
			if !cc.Has(p.token) {
				return errors.New(CodeScope, "http.Inject: failed to resolve DI dependency: no provider is registered",
					errors.String("token", inject.TokenName(p.token)))
			}
			params[i].isLazy = true
			hasLazy = true
			resolved[p.index] = reflect.Zero(paramType)
			continue
		}

		val, err := cc.Get(p.token)
		if err != nil {
			return errors.Wrapf(err, CodeScope, "http.Inject: failed to resolve DI dependency",
				errors.String("token", inject.TokenName(p.token)))
		}
		resolved[p.index] = injectedValue(val, paramType)
		values[p.index] = val
	}

	ih.params = params
	ih.values = values
	ih.resolved = resolved
	ih.hasScoped = hasScoped
	ih.hasLazy = hasLazy
	n := len(params)
	ih.argsPool = sync.Pool{
		New: func() any {
			s := make([]reflect.Value, n)
			return &s
		},
	}
	ih.finalized = true
	ih.cc = cc
	return nil
}

// injectedValue converts a resolved dependency to the handler parameter. A
// provider that resolves to nil yields the parameter's typed zero, since the
// zero reflect.Value would make the call panic.
func injectedValue(val any, paramType reflect.Type) reflect.Value {
	if val == nil {
		return reflect.Zero(paramType)
	}
	return reflect.ValueOf(val)
}
