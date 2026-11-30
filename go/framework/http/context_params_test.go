package http

import (
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

// serveRoute serves one request for path through a server that routes
// pattern, and returns the Context the route saw.
func serveRoute(t *testing.T, pattern, path string) *Context {
	t.Helper()
	server := NewServerPlugin(ServerConfig{})
	var seen *Context
	server.GET(pattern, func(ctx *Context) *Response {
		seen = ctx
		return NoContent()
	})
	server.wrapRoutesOnce()
	server.buildHandler()(httptest.NewRecorder(), httptest.NewRequest("GET", path, nil))
	if seen == nil {
		t.Fatalf("the route %s did not run for %s", pattern, path)
	}
	return seen
}

// TestParamsYieldInPatternOrder pins that a routed Context answers each path
// parameter by name and yields them all in the order the pattern names them,
// beyond the ones its buffer holds too.
func TestParamsYieldInPatternOrder(t *testing.T) {
	spectest.Proves(t, "go/http-services", "routing", "captured-parameters-read-by-name-and-in-pattern-order")
	ctx := serveRoute(t, "/orgs/{org}/users/{user}/posts/{post}", "/orgs/acme/users/7/posts/9")

	names := make([]string, 0, 3)
	values := make([]string, 0, 3)
	for name, value := range ctx.Params() {
		names = append(names, name)
		values = append(values, value)
	}
	if !slices.Equal(names, []string{"org", "user", "post"}) || !slices.Equal(values, []string{"acme", "7", "9"}) {
		t.Errorf("Params() yields %v = %v, want [org user post] = [acme 7 9]", names, values)
	}
	if got := ctx.Param("post"); got != "9" {
		t.Errorf(`Param("post") = %q, want 9`, got)
	}
	if got := ctx.Param("missing"); got != "" {
		t.Errorf(`Param("missing") = %q, want ""`, got)
	}
	for range ctx.Params() {
		break
	}
	if got := maps.Collect(ctx.Params()); len(got) != 3 || got["org"] != "acme" {
		t.Errorf("maps.Collect(Params()) = %v", got)
	}
}

// TestSetParamReplacesOrAdds pins that SetParam replaces the value of a
// parameter the route captured and adds one it did not.
func TestSetParamReplacesOrAdds(t *testing.T) {
	ctx := serveRoute(t, "/tasks/{id}", "/tasks/42")
	ctx.SetParam("id", "43")
	ctx.SetParam("tenant", "acme")
	if got := maps.Collect(ctx.Params()); len(got) != 2 || got["id"] != "43" || got["tenant"] != "acme" {
		t.Errorf("Params() = %v, want id=43 tenant=acme", got)
	}

	built := NewContext(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	built.SetParam("id", "1")
	if got := built.Param("id"); got != "1" {
		t.Errorf(`a Context built with NewContext answers Param("id") = %q, want 1`, got)
	}
}

// TestWithContextCopyHoldsItsOwnParams pins that a copy made with WithContext
// and its original change their path parameters apart.
func TestWithContextCopyHoldsItsOwnParams(t *testing.T) {
	for name, path := range map[string]string{"inline": "/a/1/b/2", "beyond the buffer": "/a/1/b/2/c/3"} {
		pattern := "/a/{a}/b/{b}"
		if name != "inline" {
			pattern += "/c/{c}"
		}
		original := serveRoute(t, pattern, path)
		copied := original.WithContext(original.Context())
		copied.SetParam("a", "copy")
		original.SetParam("b", "original")
		if got := original.Param("a"); got != "1" {
			t.Errorf("%s: the original's a = %q after the copy set it, want 1", name, got)
		}
		if got := copied.Param("b"); got != "2" {
			t.Errorf("%s: the copy's b = %q after the original set it, want 2", name, got)
		}
	}
}

// TestRouteParamsCostARequestNothing pins that a request to a route with path
// parameters allocates what a request to a static route does.
func TestRouteParamsCostARequestNothing(t *testing.T) {
	server := NewServerPlugin(ServerConfig{})
	resp := NoContent()
	server.GET("/tasks", func(*Context) *Response { return resp })
	server.GET("/users/{user}/tasks/{id}", func(*Context) *Response { return resp })
	server.wrapRoutesOnce()
	handler := server.buildHandler()
	w := &benchWriter{header: make(http.Header)}
	run := func(path string) float64 {
		req := httptest.NewRequest("GET", path, nil)
		return testing.AllocsPerRun(100, func() { handler(w, req) })
	}
	if static, params := run("/tasks"), run("/users/7/tasks/42"); params != static {
		t.Errorf("a route with two parameters allocates %v objects, a static route %v; want the same", params, static)
	}
}

// TestMatchBacksOffPastSpilledParameters pins that a match that captured more
// parameters than its stack holds, then backs off, answers only the parameters
// of the route it reaches, in pattern order.
func TestMatchBacksOffPastSpilledParameters(t *testing.T) {
	r := NewRouter[string]()
	r.Add("/p/{a}/q/{b}/{c}/end", "static suffix")
	r.Add("/p/{a}/{x}/{y}/{z}/{w}", "parameters")
	r.Add("/m/{a}/{b}/{c}/{mod...}/@v/{ver}", "catch-all with suffix")
	r.Add("/d/{x}/b/{x}", "repeated name")

	for _, c := range []struct {
		path, route string
		want        []routeParam
	}{
		{"/p/1/q/2/3/end", "static suffix", []routeParam{{"a", "1"}, {"b", "2"}, {"c", "3"}}},
		{"/p/1/q/2/3/other", "parameters", []routeParam{{"a", "1"}, {"x", "q"}, {"y", "2"}, {"z", "3"}, {"w", "other"}}},
		{"/m/1/2/3/x/y/@v/v1.info", "catch-all with suffix", []routeParam{{"a", "1"}, {"b", "2"}, {"c", "3"}, {"mod", "x/y"}, {"ver", "v1.info"}}},
		{"/d/1/b/2", "repeated name", []routeParam{{"x", "1"}, {"x", "2"}}},
	} {
		m, ok := r.find(c.path)
		if !ok || m.Handlers[0] != c.route {
			t.Fatalf("find(%q) = %+v, %v, want the %s route", c.path, m, ok, c.route)
		}
		if got := m.params(); !slices.Equal(got, c.want) {
			t.Errorf("find(%q) captures %v, want %v", c.path, got, c.want)
		}
	}
	if m, _ := r.find("/d/1/b/2"); m.param("x") != "2" {
		t.Errorf(`a pattern naming x twice answers Param("x") = %q, want the last value 2`, m.param("x"))
	}
}

// TestSetParamReplacesTheValueParamAnswers pins that SetParam on a name the
// pattern repeats changes the value Param answers.
func TestSetParamReplacesTheValueParamAnswers(t *testing.T) {
	ctx := serveRoute(t, "/d/{x}/b/{x}", "/d/1/b/2")
	ctx.SetParam("x", "3")
	if got := ctx.Param("x"); got != "3" {
		t.Errorf(`Param("x") = %q after SetParam, want 3`, got)
	}
}
