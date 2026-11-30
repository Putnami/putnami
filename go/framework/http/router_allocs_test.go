package http

import "testing"

// paramsSink makes the reference params map escape, as the router's does.
var paramsSink map[string]string

// TestRouterFindAllocatesOnlyItsParams pins that matching a path allocates no
// more than the params a route captures: a static route nothing, a route with
// one parameter its one-entry map, for a path of up to 8 segments.
func TestRouterFindAllocatesOnlyItsParams(t *testing.T) {
	r := NewRouter[string]()
	r.Add("/health", "health")
	r.Add("/tasks/{id}", "task")
	r.Add("/a/b/c/d/e/f/g/{h}", "deep")

	if allocs := testing.AllocsPerRun(100, func() { r.find("/health") }); allocs != 0 {
		t.Errorf("a static route allocates %v objects, want 0", allocs)
	}
	// A trailing slash misses the static map, so the trie matches it.
	if m, ok := r.find("/health/"); !ok || m.Pattern != "/health" {
		t.Fatalf("find(/health/) = %+v, %v, want /health", m, ok)
	}
	if allocs := testing.AllocsPerRun(100, func() { r.find("/health/") }); allocs != 0 {
		t.Errorf("a static route matched through the trie allocates %v objects, want 0", allocs)
	}
	oneParam := testing.AllocsPerRun(100, func() {
		params := make(map[string]string)
		params["id"] = "42"
		paramsSink = params
	})
	for _, path := range []string{"/tasks/42", "/a/b/c/d/e/f/g/h"} {
		if m, ok := r.find(path); !ok || len(m.Params) != 1 {
			t.Fatalf("find(%q) = %+v, %v, want a match with one param", path, m, ok)
		}
		if allocs := testing.AllocsPerRun(100, func() { r.find(path) }); allocs > oneParam {
			t.Errorf("find(%q) allocates %v objects, want at most the %v of its params map", path, allocs, oneParam)
		}
	}
}

// TestRouterRootAnswersADoubleSlash pins that "//" reaches the root route
// before a parameter or catch-all route at the root, as an empty first
// segment always did.
func TestRouterRootAnswersADoubleSlash(t *testing.T) {
	r := NewRouter[string]()
	r.Add("/", "root")
	r.Add("/{id}", "param")
	r.Add("/{rest...}", "catch-all")
	if m := r.lookup("//"); m == nil || m.Handlers[0] != "root" || len(m.Params) != 0 {
		t.Fatalf("lookup(//) = %+v, want the root route with no params", m)
	}

	both := NewRouter[string]()
	both.Add("/", "root")
	both.Add("//", "double")
	if m := both.lookup("//"); m == nil || m.Handlers[0] != "root" {
		t.Fatalf("lookup(//) with / and // registered = %+v, want the root route", m)
	}

	noRoot := NewRouter[string]()
	noRoot.Add("/{id}", "param")
	if m := noRoot.lookup("//"); m == nil || m.Handlers[0] != "param" || m.Params["id"] != "" {
		t.Fatalf("lookup(//) with no root route = %+v, want /{id} with an empty id", m)
	}
}
