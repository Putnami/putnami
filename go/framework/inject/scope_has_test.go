package inject

import (
	"context"
	"testing"
)

type scopeHasPublic struct{}
type scopeHasPrivate struct{}
type scopeHasScoped struct{}
type scopeHasMissing struct{}

// startedScopeHasContext registers a public singleton, a private singleton and
// a scoped provider on a started container context.
func startedScopeHasContext(t *testing.T) *ContainerContext {
	t.Helper()
	cc := NewContainerContext("app")
	for _, reg := range []Registration{
		ProvideValue(TokenOf[*scopeHasPublic](), &scopeHasPublic{}),
		ProvideValue(TokenOf[*scopeHasPrivate](), &scopeHasPrivate{}, WithVisibility(Private)),
		Provide(TokenOf[*scopeHasScoped](), func(_ Resolver) (any, error) { return &scopeHasScoped{}, nil }, WithScope(Scoped)),
	} {
		if err := cc.Register(reg); err != nil {
			t.Fatal(err)
		}
	}
	if err := cc.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cc.Close() })
	return cc
}

// TestDetachedScopeHasCreatesNoContainer pins that Has on a scope nothing
// resolved from answers from the parent, as the scope's own container would,
// without creating that container.
func TestDetachedScopeHasCreatesNoContainer(t *testing.T) {
	cc := startedScopeHasContext(t)
	cases := []struct {
		name  string
		token Token
		want  bool
	}{
		{"public singleton", TokenOf[*scopeHasPublic](), true},
		{"private singleton of the parent", TokenOf[*scopeHasPrivate](), false},
		{"scoped provider", TokenOf[*scopeHasScoped](), true},
		{"no provider", TokenOf[*scopeHasMissing](), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lazy, err := cc.CreateScope()
			if err != nil {
				t.Fatal(err)
			}
			defer lazy.Close()
			if got := lazy.Has(tc.token); got != tc.want {
				t.Errorf("Has = %v, want %v", got, tc.want)
			}
			if lazy.materialized() != nil {
				t.Error("Has created the scope's container")
			}

			materialized, err := cc.CreateScope()
			if err != nil {
				t.Fatal(err)
			}
			defer materialized.Close()
			if got := materialized.materialize().Has(tc.token); got != tc.want {
				t.Errorf("the scope's container answers %v, want %v", got, tc.want)
			}
		})
	}
}

// TestDetachedScopeHasAfterClose pins that a scope closed before its first
// resolution still answers Has from its parent, as the closed container it
// would create does.
func TestDetachedScopeHasAfterClose(t *testing.T) {
	cc := startedScopeHasContext(t)
	scope, err := cc.CreateScope()
	if err != nil {
		t.Fatal(err)
	}
	if err := scope.Close(); err != nil {
		t.Fatal(err)
	}
	if !scope.Has(TokenOf[*scopeHasPublic]()) {
		t.Error("a closed scope no longer sees its parent's public provider")
	}
	if !scope.materialize().Has(TokenOf[*scopeHasPublic]()) {
		t.Error("the closed container of a closed scope no longer sees its parent's public provider")
	}
}

// TestInScope pins InScope: false with no scope in the context, the scope's
// Has otherwise, and no container created either way.
func TestInScope(t *testing.T) {
	if InScope(context.Background(), TokenOf[*scopeHasPublic]()) {
		t.Error("InScope is true with no scope in the context")
	}
	cc := startedScopeHasContext(t)
	scope, err := cc.CreateScope()
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Close()
	ctx := scope.Context(context.Background())
	if !InScope(ctx, TokenOf[*scopeHasScoped]()) {
		t.Error("InScope is false for a scoped provider")
	}
	if InScope(ctx, TokenOf[*scopeHasMissing]()) {
		t.Error("InScope is true for a token with no provider")
	}
	if scope.materialized() != nil {
		t.Error("InScope created the scope's container")
	}
}

// TestInScopeAllocatesNothing pins the cost of asking whether a request scope
// has a provider: no container, no key built again.
func TestInScopeAllocatesNothing(t *testing.T) {
	cc := startedScopeHasContext(t)
	scope, err := cc.CreateScope()
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Close()
	ctx := scope.Context(context.Background())
	token := TokenOf[*scopeHasMissing]()
	if allocs := testing.AllocsPerRun(100, func() { InScope(ctx, token) }); allocs != 0 {
		t.Errorf("InScope allocates %v objects, want 0", allocs)
	}
}

// TestTokenKeysAreBuiltOnce pins that a class token's key is the same string
// on every call, built once, and that a named token keeps its key format.
func TestTokenKeysAreBuiltOnce(t *testing.T) {
	class := TokenOf[*scopeHasPublic]()
	if got, want := class.Key(), "type:*go.putnami.dev/inject.scopeHasPublic"; got != want {
		t.Errorf("class key = %q, want %q", got, want)
	}
	if allocs := testing.AllocsPerRun(100, func() { _ = class.Key() }); allocs != 0 {
		t.Errorf("a class token key allocates %v objects, want 0", allocs)
	}
	named := Named[*scopeHasPublic]("primary")
	if got, want := named.Key(), "named:primary:*go.putnami.dev/inject.scopeHasPublic"; got != want {
		t.Errorf("named key = %q, want %q", got, want)
	}
	if named.Key() == Named[*scopeHasPublic]("replica").Key() {
		t.Error("two names of one type share a key")
	}
}
