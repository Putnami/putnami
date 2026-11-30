package inject

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"testing"
	"time"
)

// scopeContextSink makes the scope's context escape, as a request's does.
var scopeContextSink context.Context

// TestScopeAndItsFirstContextAreOneObject pins that a scope and the context its
// first Context call returns take one allocation, that a later call still
// returns a context carrying the same scope, and that formatting the context
// names it without the scope.
func TestScopeAndItsFirstContextAreOneObject(t *testing.T) {
	cc := startedScopeHasContext(t)
	allocs := testing.AllocsPerRun(100, func() {
		scope, err := cc.CreateScope()
		if err != nil {
			t.Fatal(err)
		}
		scopeContextSink = scope.Context(context.Background())
	})
	if allocs != 1 {
		t.Errorf("a scope and its context allocate %v objects, want 1", allocs)
	}

	scope, err := cc.CreateScope()
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Close()
	first, second := scope.Context(context.Background()), scope.Context(context.Background())
	for _, ctx := range []context.Context{first, second} {
		if got := ctx.Value(scopeKey{}); got != scope {
			t.Errorf("the context carries %v, want the scope", got)
		}
	}
	if !InScope(second, TokenOf[*scopeHasPublic]()) {
		t.Error("a later context does not reach the scope's providers")
	}
	if got := fmt.Sprint(first); got != "context.Background.WithScope" {
		t.Errorf("fmt.Sprint(ctx) = %q, want the context's name alone", got)
	}
}

// TestCreateScopeRefusesAContextNotStarted pins the refusal of CreateScope
// before Start and after Close.
func TestCreateScopeRefusesAContextNotStarted(t *testing.T) {
	cc := NewContainerContext("app")
	if _, err := cc.CreateScope(); err == nil {
		t.Error("CreateScope before Start returned no error")
	}
	if err := cc.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err := cc.CreateScope(); err != nil {
		t.Errorf("CreateScope after Start: %v", err)
	}
	if err := cc.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := cc.CreateScope(); err == nil {
		t.Error("CreateScope after Close returned no error")
	}
}

// typeNamedContext is a parent context with no String method.
type typeNamedContext struct{ context.Context }

// TestScopeContextFollowsItsParent pins that the context a scope returns takes
// its deadline, cancellation, error and cause from its parent, that a context
// derived from it attaches to the parent's cancellation without a goroutine,
// and that it is named after a parent without a String by its type.
func TestScopeContextFollowsItsParent(t *testing.T) {
	cc := startedScopeHasContext(t)
	scope, err := cc.CreateScope()
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Close()

	cause := errors.New("caller left")
	parent, cancel := context.WithCancelCause(context.Background())
	parent, stop := context.WithDeadline(parent, time.Now().Add(time.Hour))
	defer stop()
	ctx := scope.Context(parent)

	want, _ := parent.Deadline()
	if got, ok := ctx.Deadline(); !ok || !got.Equal(want) {
		t.Errorf("Deadline() = %v, %v, want the parent's %v", got, ok, want)
	}
	before := runtime.NumGoroutine()
	derived, cancelDerived := context.WithCancel(ctx)
	defer cancelDerived()
	if after := runtime.NumGoroutine(); after > before {
		t.Errorf("a derived context started %d goroutines", after-before)
	}
	cancel(cause)
	<-ctx.Done()
	<-derived.Done()
	if !errors.Is(ctx.Err(), context.Canceled) || !errors.Is(context.Cause(ctx), cause) {
		t.Errorf("Err() = %v, Cause() = %v, want context.Canceled and the parent's cause", ctx.Err(), context.Cause(ctx))
	}

	other, err := cc.CreateScope()
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	named := other.Context(typeNamedContext{context.Background()})
	if got, want := fmt.Sprint(named), "inject.typeNamedContext.WithScope"; got != want {
		t.Errorf("fmt.Sprint(ctx) = %q, want %q", got, want)
	}
}

// TestScopeContextConcurrentCalls pins that concurrent Context calls with
// different parents each get a context over their own parent, all carrying
// the scope.
func TestScopeContextConcurrentCalls(t *testing.T) {
	cc := startedScopeHasContext(t)
	scope, err := cc.CreateScope()
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Close()
	type key struct{}
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			parent := context.WithValue(context.Background(), key{}, i)
			ctx := scope.Context(parent)
			if ctx.Value(key{}) != i || ctx.Value(scopeKey{}) != scope {
				t.Errorf("call %d got parent value %v and scope %v", i, ctx.Value(key{}), ctx.Value(scopeKey{}))
			}
		}()
	}
	wg.Wait()
}
