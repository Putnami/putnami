package http

import "testing"

// TestRouterFindAllocatesNothing pins that matching a path allocates nothing,
// for a static route and for a route with up to two parameters, on a path of
// up to 8 segments: the match holds the parameters it captures. A catch-all
// allocates the one string it captures.
func TestRouterFindAllocatesNothing(t *testing.T) {
	r := NewRouter[string]()
	r.Add("/health", "health")
	r.Add("/tasks/{id}", "task")
	r.Add("/users/{userId}/posts/{postId}", "post")
	r.Add("/a/b/c/d/e/f/g/{h}", "deep")
	r.Add("/{module...}/@v/{version}", "module")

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
	for path, want := range map[string]struct{ params, allocs int }{
		"/tasks/42":                           {1, 0},
		"/a/b/c/d/e/f/g/h":                    {1, 0},
		"/users/7/posts/9":                    {2, 0},
		"/go.putnami.dev/http/@v/v1.0.0.info": {2, 1},
	} {
		if m, ok := r.find(path); !ok || len(m.params()) != want.params {
			t.Fatalf("find(%q) = %+v, %v, want a match with %d params", path, m, ok, want.params)
		}
		if allocs := testing.AllocsPerRun(100, func() { r.find(path) }); allocs != float64(want.allocs) {
			t.Errorf("find(%q) allocates %v objects, want %d", path, allocs, want.allocs)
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
	if m := r.lookup("//"); m == nil || m.Handlers[0] != "root" || len(m.params()) != 0 {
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
	if m := noRoot.lookup("//"); m == nil || m.Handlers[0] != "param" || m.param("id") != "" {
		t.Fatalf("lookup(//) with no root route = %+v, want /{id} with an empty id", m)
	}
}
