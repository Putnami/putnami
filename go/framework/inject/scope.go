package inject

import (
	"context"
	"fmt"
)

// scopeKey is the context key for storing the scoped container.
type scopeKey struct{}

// withScope attaches a scope to a context.Context.
func withScope(ctx context.Context, scope *DetachedScope) context.Context {
	return context.WithValue(ctx, scopeKey{}, scope)
}

// scopeContext is a context that carries a scope, as withScope's does, held
// inside the scope itself.
type scopeContext struct {
	context.Context
	scope *DetachedScope
}

// Value returns the scope for the scope key and the parent's value for any
// other key.
func (c *scopeContext) Value(key any) any {
	if _, ok := key.(scopeKey); ok {
		return c.scope
	}
	return c.Context.Value(key)
}

// String names the context after its parent, by the parent's String or else
// its type, as the standard library's contexts do, without the scope.
func (c *scopeContext) String() string {
	if s, ok := c.Context.(fmt.Stringer); ok {
		return s.String() + ".WithScope"
	}
	return fmt.Sprintf("%T", c.Context) + ".WithScope"
}

// ScopeFrom retrieves the scoped container from a context.Context, creating
// it on the scope's first resolution. Returns nil if no scope is active.
func ScopeFrom(ctx context.Context) *Container {
	scope, ok := ctx.Value(scopeKey{}).(*DetachedScope)
	if !ok {
		return nil
	}
	return scope.materialize()
}

// InScope reports whether the scope attached to ctx sees a provider for token,
// whatever its lifetime: a scoped provider, or a public singleton of a parent.
// Unlike ScopeFrom(ctx).Has(token), it creates no container for a scope
// nothing resolved from yet. It reports false when no scope is active.
func InScope(ctx context.Context, token Token) bool {
	scope, ok := ctx.Value(scopeKey{}).(*DetachedScope)
	return ok && scope.Has(token)
}

// Resolve is a convenience function that resolves a typed dependency
// from the current scope in the context. This is the primary way to
// access scoped dependencies in request handlers.
//
//	func handler(ctx context.Context) {
//	    svc, err := inject.Resolve[*UserService](ctx, userToken)
//	    ...
//	}
func Resolve[T any](ctx context.Context, token Token) (T, error) {
	scope := ScopeFrom(ctx)
	if scope == nil {
		var zero T
		return zero, newNotRegisteredError(token, "no active scope in context")
	}
	val, err := scope.Get(token)
	if err != nil {
		var zero T
		return zero, err
	}
	typed, ok := val.(T)
	if !ok {
		var zero T
		return zero, newTypeMismatchError(token, typeNameOf[T]())
	}
	return typed, nil
}

// ResolveFromContext resolves a dependency by token from the scoped container
// in the given context. Unlike Resolve[T], this returns any — suitable for
// reflection-based callers like http.Inject.
func ResolveFromContext(ctx context.Context, token Token) (any, error) {
	scope := ScopeFrom(ctx)
	if scope == nil {
		return nil, newNotRegisteredError(token, "no active scope in context")
	}
	return scope.Get(token)
}

// ResolveAll is a convenience function that resolves all matching dependencies
// from the current scope.
func ResolveAll[T any](ctx context.Context, filter FilterOptions) ([]T, error) {
	scope := ScopeFrom(ctx)
	if scope == nil {
		return nil, newNotRegisteredError(filter, "no active scope in context")
	}
	vals, err := scope.List(filter)
	if err != nil {
		return nil, err
	}
	results := make([]T, 0, len(vals))
	for _, val := range vals {
		typed, ok := val.(T)
		if !ok {
			return nil, newTypeMismatchError(filter, typeNameOf[T]())
		}
		results = append(results, typed)
	}
	return results, nil
}
