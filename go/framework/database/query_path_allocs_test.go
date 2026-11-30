package database

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// TestPool_QueryPathAllocatesOnlyItsContext pins what the query path of a
// logical pool allocates before pgx: one shared PGXPool view, built with the
// pool, and one context that carries the datasource's search_path request,
// whose value was boxed once.
func TestPool_QueryPathAllocatesOnlyItsContext(t *testing.T) {
	// A pgxpool that never opened: the view only checks that one is there.
	// Its Close would panic (it closes a channel it never made), so the test
	// marks the pool closed instead of closing it.
	physical := newPhysicalPool(&pgxpool.Pool{}, PoolConfig{}.withDefaults(), "allocs")
	pool := newLogicalPool(physical, PoolConfig{SearchPath: " core "})

	first, second := pool.PGXPool(), pool.PGXPool()
	if first == nil || first != second {
		t.Fatalf("PGXPool() = %p then %p, want one shared view", first, second)
	}
	if allocs := testing.AllocsPerRun(100, func() { _ = pool.PGXPool() }); allocs != 0 {
		t.Errorf("PGXPool() allocates %v objects, want 0", allocs)
	}

	ctx := context.Background()
	if got, ok := searchPathRequestFrom(pool.acquireContext(ctx)); !ok || got != "core" {
		t.Errorf("acquire context request = (%q, %v), want (core, true)", got, ok)
	}
	if allocs := testing.AllocsPerRun(100, func() { _ = pool.acquireContext(ctx) }); allocs != 1 {
		t.Errorf("acquireContext allocates %v objects, want 1 (the context)", allocs)
	}

	pool.closed.Store(true)
	if pool.PGXPool() != nil {
		t.Error("a closed pool must expose a nil view")
	}
}

// TestPool_LiteralPoolKeepsItsQueryPath pins that a Pool built without
// newLogicalPool, as tests do, still marks its acquires and answers a view.
func TestPool_LiteralPoolKeepsItsQueryPath(t *testing.T) {
	pool := &Pool{physical: newPhysicalPool(&pgxpool.Pool{}, PoolConfig{}.withDefaults(), "literal"), cfg: PoolConfig{SearchPath: "billing"}}
	if got, ok := searchPathRequestFrom(pool.acquireContext(context.Background())); !ok || got != "billing" {
		t.Errorf("acquire context request = (%q, %v), want (billing, true)", got, ok)
	}
	if view := pool.PGXPool(); view == nil || view.pool != pool {
		t.Errorf("PGXPool() = %+v, want a view of the pool", view)
	}
}
