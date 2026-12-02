package http

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

// headersServer returns a server, with config, that answers JSON on /json,
// HTML on /page and nothing on /empty.
func headersServer(config ServerConfig, use ...Middleware) http.Handler {
	p := NewServerPlugin(config)
	for _, mw := range use {
		p.Use(mw)
	}
	p.GET("/json", func(*Context) *Response { return JSON(map[string]string{"ok": "yes"}) })
	p.GET("/problem", func(*Context) *Response {
		return Bytes(http.StatusBadRequest, "application/problem+json; charset=utf-8", []byte(`{}`))
	})
	p.GET("/page", func(*Context) *Response { return Bytes(http.StatusOK, "text/html; charset=utf-8", []byte("<p>hi</p>")) })
	p.GET("/framed", func(*Context) *Response {
		return Bytes(http.StatusOK, "text/html", []byte("<p>hi</p>")).
			WithHeader("X-Frame-Options", "SAMEORIGIN").
			WithHeader("Content-Security-Policy", "default-src 'self' https://cdn.example")
	})
	p.GET("/empty", func(*Context) *Response { return NoContent() })
	return p.Handler()
}

func get(h http.Handler, path string, tlsConn bool, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", path, nil)
	if tlsConn {
		req.TLS = &tls.ConnectionState{}
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// headerOnce fails unless the response carries name exactly once with want.
func headerOnce(t *testing.T, w *httptest.ResponseRecorder, name, want string) {
	t.Helper()
	got := w.Result().Header.Values(name)
	if len(got) != 1 || got[0] != want {
		t.Errorf("%s = %q, want exactly %q", name, got, want)
	}
}

func TestSecureHeaders_AJSONAnswerCarriesNosniffAndFrameAncestorsNone(t *testing.T) {
	spectest.Proves(t, "go/http-services", "secure-headers", "a-json-answer-carries-nosniff-and-frame-ancestors-none")
	h := headersServer(ServerConfig{})
	for _, path := range []string{"/json", "/problem"} {
		w := get(h, path, false)
		headerOnce(t, w, "X-Content-Type-Options", "nosniff")
		headerOnce(t, w, "Content-Security-Policy", JSONContentSecurityPolicy)
		for _, name := range []string{"X-Frame-Options", "Referrer-Policy", "Permissions-Policy", "X-XSS-Protection"} {
			if got := w.Header().Get(name); got != "" {
				t.Errorf("%s: JSON answer carries the document header %s %q", path, name, got)
			}
		}
	}

	// The refusals the server answers before any route carry them too.
	for _, path := range []string{"/missing", "/json"} {
		method := "GET"
		if path == "/json" {
			method = "DELETE"
		}
		req := httptest.NewRequest(method, path, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusNotFound && w.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s %s = %d, want a refusal", method, path, w.Code)
		}
		headerOnce(t, w, "X-Content-Type-Options", "nosniff")
		headerOnce(t, w, "Content-Security-Policy", JSONContentSecurityPolicy)
	}
}

func TestSecureHeaders_ADocumentAnswerCarriesTheDocumentHeaders(t *testing.T) {
	spectest.Proves(t, "go/http-services", "secure-headers", "a-document-answer-carries-the-document-headers")
	h := headersServer(ServerConfig{})
	for _, path := range []string{"/page", "/empty"} {
		w := get(h, path, false)
		headerOnce(t, w, "Content-Security-Policy", DefaultContentSecurityPolicy)
		headerOnce(t, w, "X-Content-Type-Options", "nosniff")
		headerOnce(t, w, "X-Frame-Options", "DENY")
		headerOnce(t, w, "Referrer-Policy", "strict-origin-when-cross-origin")
		headerOnce(t, w, "Permissions-Policy", DefaultPermissionsPolicy)
		headerOnce(t, w, "X-XSS-Protection", "0")
	}
}

func TestSecureHeaders_HSTSIsSentOnlyOverTLS(t *testing.T) {
	spectest.Proves(t, "go/http-services", "secure-headers", "hsts-is-sent-only-over-tls")
	h := headersServer(ServerConfig{})
	if got := get(h, "/json", false).Header().Get("Strict-Transport-Security"); got != "" {
		t.Errorf("plain HTTP: Strict-Transport-Security = %q, want none", got)
	}
	headerOnce(t, get(h, "/json", true), "Strict-Transport-Security", DefaultStrictTransportSecurity)
	headerOnce(t, get(h, "/page", false, "X-Forwarded-Proto", "https"), "Strict-Transport-Security", DefaultStrictTransportSecurity)
}

func TestSecureHeaders_KeepInnerHeadersAndTurnOff(t *testing.T) {
	spectest.Proves(t, "go/http-services", "secure-headers", "secure-headers-keep-inner-headers-and-turn-off")
	h := headersServer(ServerConfig{})
	w := get(h, "/framed", false)
	headerOnce(t, w, "X-Frame-Options", "SAMEORIGIN")
	headerOnce(t, w, "Content-Security-Policy", "default-src 'self' https://cdn.example")

	// A header an application middleware set on the writer stays.
	inner := headersServer(ServerConfig{}, func(ctx *Context, next Handler) *Response {
		ctx.SetHeader("Referrer-Policy", "no-referrer")
		return next(ctx)
	})
	headerOnce(t, get(inner, "/json", false), "Referrer-Policy", "no-referrer")

	// An explicit option replaces the response's value; "-" omits a header.
	custom := headersServer(ServerConfig{SecurityHeaders: SecurityHeadersOptions{
		FrameOptions:          "SAMEORIGIN",
		ContentSecurityPolicy: "default-src 'none'",
		PermissionsPolicy:     OmitHeader,
	}})
	w = get(custom, "/framed", false)
	headerOnce(t, w, "X-Frame-Options", "SAMEORIGIN")
	headerOnce(t, w, "Content-Security-Policy", "default-src 'none'")
	headerOnce(t, get(custom, "/json", false), "Content-Security-Policy", "default-src 'none'")
	if got := w.Header().Get("Permissions-Policy"); got != "" {
		t.Errorf("omitted Permissions-Policy = %q, want none", got)
	}

	off := headersServer(ServerConfig{SecurityHeaders: SecurityHeadersOptions{Disabled: true}})
	for _, name := range []string{"X-Content-Type-Options", "Content-Security-Policy", "X-Frame-Options"} {
		if got := get(off, "/page", true).Header().Get(name); got != "" {
			t.Errorf("Disabled: %s = %q, want none", name, got)
		}
	}
	if got := get(off, "/missing", false).Header().Get("X-Content-Type-Options"); got != "" {
		t.Errorf("Disabled: the 404 carries X-Content-Type-Options %q, want none", got)
	}

	// SecurityHeaders on top of the defaults sends no header twice.
	twice := headersServer(ServerConfig{}, SecurityHeaders())
	headerOnce(t, get(twice, "/json", false), "Content-Security-Policy", JSONContentSecurityPolicy)
	headerOnce(t, get(twice, "/page", false), "X-Frame-Options", "DENY")
}

func TestIsJSONMediaType(t *testing.T) {
	for contentType, want := range map[string]bool{
		"application/json":                true,
		"application/json; charset=utf-8": true,
		"application/problem+json":        true,
		"Application/JSON":                true,
		"text/html":                       false,
		"application/jsonp":               false,
		"":                                false,
	} {
		if got := isJSONMediaType(contentType); got != want {
			t.Errorf("isJSONMediaType(%q) = %v, want %v", contentType, got, want)
		}
	}
}

// TestSecureHeaders_Allocations pins what the secure defaults add inside the
// server to a routed JSON request, against the same server with both turned
// off, each request writing into a fresh header map: the headers fit the
// map's first group and add nothing. What net/http adds on the wire for each
// header is measured by TestSecureDefaultsAllocationsThroughRealTransports.
func TestSecureHeaders_Allocations(t *testing.T) {
	measure := func(config ServerConfig, tlsConn bool) float64 {
		server := NewServerPlugin(config)
		server.Use(RequestID())
		// JSONBytes answers JSON without encoding: encoding/json draws on a
		// sync.Pool, which the race detector empties at random, and the count
		// would move under -race.
		resp := JSONBytes([]byte(`{"ok":"yes"}`))
		server.GET("/tasks", func(*Context) *Response { return resp })
		server.wrapRoutesOnce()
		handler := server.buildHandler()
		req := httptest.NewRequest("GET", "/tasks", nil)
		req.Header.Set(requestIDHeader, "inbound-id")
		if tlsConn {
			req.TLS = &tls.ConnectionState{}
		}
		return testing.AllocsPerRun(100, func() {
			handler(&hijackWriter{benchWriter{header: make(http.Header)}}, req)
		})
	}
	off := ServerConfig{
		OriginGuard:     OriginGuardOptions{Disabled: true},
		SecurityHeaders: SecurityHeadersOptions{Disabled: true},
	}
	for _, tc := range []struct {
		name string
		tls  bool
		want float64
	}{
		{"plain HTTP", false, 0},
		{"TLS", true, 0},
	} {
		if got := measure(ServerConfig{}, tc.tls) - measure(off, tc.tls); got != tc.want {
			t.Errorf("%s: the secure defaults allocate %v objects per request, want %v", tc.name, got, tc.want)
		}
	}
}

func TestSecureHeaders_LeaveASharedResponseUnchanged(t *testing.T) {
	shared := Bytes(http.StatusOK, "text/html", []byte("<p>hi</p>")).
		WithHeader("X-Frame-Options", "SAMEORIGIN").
		WithHeader("Content-Security-Policy", "default-src 'self'")
	p := NewServerPlugin(ServerConfig{SecurityHeaders: SecurityHeadersOptions{
		FrameOptions:          "DENY",
		ContentSecurityPolicy: "default-src 'none'",
	}})
	p.GET("/page", func(*Context) *Response { return shared })
	h := p.Handler()
	done := make(chan struct{})
	for range 8 {
		go func() {
			defer func() { done <- struct{}{} }()
			for range 50 {
				w := get(h, "/page", false)
				if got := w.Result().Header.Values("X-Frame-Options"); len(got) != 1 || got[0] != "DENY" {
					t.Errorf("X-Frame-Options = %q, want exactly DENY", got)
				}
			}
		}()
	}
	for range 8 {
		<-done
	}
	if got := shared.Header().Get("X-Frame-Options"); got != "SAMEORIGIN" {
		t.Errorf("the shared response's X-Frame-Options = %q, want it unchanged", got)
	}
	if got := shared.Header().Get("Content-Security-Policy"); got != "default-src 'self'" {
		t.Errorf("the shared response's Content-Security-Policy = %q, want it unchanged", got)
	}
}

// TestSecureHeaders_ANilResponseCarriesTheEarlyHeaders pins what a handler
// that writes to Context.Writer and returns nil answers with: nosniff, and
// Strict-Transport-Security over TLS, set before the chain runs; the headers
// that depend on the response's media type are not set.
func TestSecureHeaders_ANilResponseCarriesTheEarlyHeaders(t *testing.T) {
	p := NewServerPlugin(ServerConfig{})
	p.GET("/raw", func(ctx *Context) *Response {
		ctx.Writer.Header().Set("Content-Type", "text/html")
		ctx.Writer.WriteHeader(http.StatusOK)
		_, _ = ctx.Writer.Write([]byte("<p>raw</p>"))
		return nil
	})
	w := get(p.Handler(), "/raw", true)
	headerOnce(t, w, "X-Content-Type-Options", "nosniff")
	headerOnce(t, w, "Strict-Transport-Security", DefaultStrictTransportSecurity)
	for _, name := range []string{"Content-Security-Policy", "X-Frame-Options", "Referrer-Policy"} {
		if got := w.Header().Get(name); got != "" {
			t.Errorf("%s = %q on a nil response, want none", name, got)
		}
	}
}
