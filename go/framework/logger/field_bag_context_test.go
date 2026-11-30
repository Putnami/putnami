package logger

import (
	"context"
	"fmt"
	"testing"
)

// fieldBagContextSink makes the context escape, as a request's does.
var fieldBagContextSink context.Context

// TestNewFieldBagContextCarriesItsBag pins that the bag NewFieldBagContext
// returns is the one its context answers, shadows a parent's bag, and is
// allocated with the context.
func TestNewFieldBagContextCarriesItsBag(t *testing.T) {
	type key struct{}
	parent := ContextWithFieldBag(context.WithValue(context.Background(), key{}, "v"), NewFieldBag())

	ctx, bag := NewFieldBagContext(parent)
	if got := fieldBagFrom(ctx); got != bag {
		t.Fatalf("the context answers bag %p, want the returned %p", got, bag)
	}
	if fieldBagFrom(parent) == bag {
		t.Fatal("the new bag must shadow the parent's, not replace it")
	}
	if ctx.Value(key{}) != "v" {
		t.Error("the context lost its parent's values")
	}
	Set(ctx, "a.b", 1)
	if got := bag.Snapshot()["a"]; got == nil {
		t.Errorf("a write through the context did not reach the bag: %v", bag.Snapshot())
	}
	if allocs := testing.AllocsPerRun(100, func() { fieldBagContextSink, _ = NewFieldBagContext(parent) }); allocs != 1 {
		t.Errorf("NewFieldBagContext allocates %v objects, want 1", allocs)
	}
}

// TestFieldBagContextStringReadsNoField pins that formatting the context names
// it without reading the bag, and that a nil parent panics at once.
func TestFieldBagContextStringReadsNoField(t *testing.T) {
	ctx, bag := NewFieldBagContext(context.Background())
	Set(ctx, "secret", "value")
	for _, verb := range []string{"%v", "%s", "%#v", "%+v", "%d"} {
		if got := fmt.Sprintf(verb, ctx); got != "context.Background.WithFieldBag" {
			t.Errorf("Sprintf(%q, ctx) = %q, want the context's name alone", verb, got)
		}
	}
	_ = bag
	defer func() {
		if recover() == nil {
			t.Error("a nil parent did not panic")
		}
	}()
	var nilParent context.Context
	NewFieldBagContext(nilParent)
}
