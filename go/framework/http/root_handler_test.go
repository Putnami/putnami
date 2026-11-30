package http

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// muxResult is what a request gets from a root handler: the status, the
// redirect target, whether the framework handler ran, and the pattern it saw.
type muxResult struct {
	status   int
	location string
	served   bool
	pattern  string
}

func serveRoot(t *testing.T, root func(http.HandlerFunc) http.Handler, raw string) muxResult {
	t.Helper()
	req, err := http.ReadRequest(bufio.NewReader(strings.NewReader(raw)))
	if err != nil {
		t.Fatalf("read %q: %v", raw, err)
	}
	served, pattern := false, ""
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		served, pattern = true, r.Pattern
		w.WriteHeader(http.StatusTeapot)
	})
	rec := httptest.NewRecorder()
	root(handler).ServeHTTP(rec, req)
	return muxResult{status: rec.Code, location: rec.Header().Get("Location"), served: served, pattern: pattern}
}

// TestRootHandlerAnswersAsServeMux pins that the server's root handler answers
// every request as a ServeMux that mounts the router on "/" does: a clean
// path reaches the router, and the mux's own answers (a redirect to the
// cleaned path, 400 for an asterisk-form request, CONNECT handling) stay.
func TestRootHandlerAnswersAsServeMux(t *testing.T) {
	viaMux := func(handler http.HandlerFunc) http.Handler {
		mux := http.NewServeMux()
		mux.HandleFunc("/", handler)
		return mux
	}
	requests := []string{
		"GET / HTTP/1.1\r\nHost: example.com\r\n\r\n",
		"GET /health HTTP/1.1\r\nHost: example.com\r\n\r\n",
		"GET /tasks/42?limit=20 HTTP/1.1\r\nHost: example.com\r\n\r\n",
		"GET /a/b/ HTTP/1.1\r\nHost: example.com\r\n\r\n",
		"GET /.well-known/x HTTP/1.1\r\nHost: example.com\r\n\r\n",
		"GET /a..b/c... HTTP/1.1\r\nHost: example.com\r\n\r\n",
		"GET /a/../b HTTP/1.1\r\nHost: example.com\r\n\r\n",
		"GET /a/./b?q=1 HTTP/1.1\r\nHost: example.com\r\n\r\n",
		"GET //a HTTP/1.1\r\nHost: example.com\r\n\r\n",
		"GET /a//b HTTP/1.1\r\nHost: example.com\r\n\r\n",
		"GET /a/. HTTP/1.1\r\nHost: example.com\r\n\r\n",
		"GET /a/.. HTTP/1.1\r\nHost: example.com\r\n\r\n",
		"GET /a/%2E%2E/b HTTP/1.1\r\nHost: example.com\r\n\r\n",
		"GET /a%2F..%2Fb HTTP/1.1\r\nHost: example.com\r\n\r\n",
		"GET /a%2Fb HTTP/1.1\r\nHost: example.com\r\n\r\n",
		"GET http://example.com HTTP/1.1\r\nHost: example.com\r\n\r\n",
		"GET http://example.com/tasks/42 HTTP/1.1\r\nHost: example.com\r\n\r\n",
		"GET http://example.com/a/../b HTTP/1.1\r\nHost: example.com\r\n\r\n",
		"OPTIONS * HTTP/1.1\r\nHost: example.com\r\n\r\n",
		"CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\n",
		"POST /tasks HTTP/1.1\r\nHost: example.com:8080\r\nContent-Length: 0\r\n\r\n",
	}
	for _, raw := range requests {
		name, _, _ := strings.Cut(raw, " HTTP/")
		t.Run(name, func(t *testing.T) {
			want := serveRoot(t, viaMux, raw)
			got := serveRoot(t, rootHandler, raw)
			if got != want {
				t.Errorf("root handler answers %+v, ServeMux %+v", got, want)
			}
		})
	}
}

// TestRootHandlerAllocatesNothingOnACleanPath pins that a clean path reaches
// the router with no allocation of the root handler's own.
func TestRootHandlerAllocatesNothingOnACleanPath(t *testing.T) {
	root := rootHandler(func(http.ResponseWriter, *http.Request) {})
	req := httptest.NewRequest(http.MethodGet, "/tasks/0f8c2b4e-5f7a-4c1e-9d3b-2a6e8f1c7d90", nil)
	w := &benchWriter{header: http.Header{}}
	if allocs := testing.AllocsPerRun(100, func() { root.ServeHTTP(w, req) }); allocs != 0 {
		t.Errorf("the root handler allocates %v objects on a clean path, want 0", allocs)
	}
}

// TestStartedServerRedirectsAnUncleanPath pins that the server Start runs
// keeps the mux's redirect of a path it would clean.
func TestStartedServerRedirectsAnUncleanPath(t *testing.T) {
	t.Setenv("PORT", "0")
	plugin := NewServerPlugin(ServerConfig{})
	plugin.GET("/b", func(_ *Context) *Response { return Text("b") })
	if err := plugin.Start(context.Background(), nil); err != nil {
		t.Fatalf("start server: %v", err)
	}
	defer func() { _ = plugin.Stop(context.Background(), nil) }()
	endpoints := plugin.ReadyEndpoints()
	if len(endpoints) != 1 {
		t.Fatalf("endpoints = %+v, want one", endpoints)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	base := "http://127.0.0.1:" + strconv.Itoa(endpoints[0].Port)

	// The redirect a ServeMux answers for this path, whatever its status.
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(http.ResponseWriter, *http.Request) {})
	want := httptest.NewRecorder()
	mux.ServeHTTP(want, httptest.NewRequest(http.MethodGet, "/a/../b", nil))
	if want.Code/100 != 3 {
		t.Fatalf("the reference mux answers %d for /a/../b, want a redirect", want.Code)
	}

	resp, err := client.Get(base + "/a/../b")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != want.Code || resp.Header.Get("Location") != want.Header().Get("Location") {
		t.Errorf("GET /a/../b = %d to %q, want the mux's %d to %q",
			resp.StatusCode, resp.Header.Get("Location"), want.Code, want.Header().Get("Location"))
	}

	resp, err = client.Get(base + "/b")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("GET /b = %d, want 200", resp.StatusCode)
	}
}
