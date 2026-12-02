package http

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.putnami.dev/protocol/features/spectest"
)

// guardedServer returns a server with the go-server template's routes and no
// security configuration, so it runs the secure defaults.
func guardedServer(config ServerConfig, use ...Middleware) http.Handler {
	p := NewServerPlugin(config)
	for _, mw := range use {
		p.Use(mw)
	}
	p.GET("/tasks", func(*Context) *Response { return JSON([]string{}) })
	p.POST("/tasks", func(*Context) *Response { return JSONStatus(http.StatusCreated, "created") })
	p.PUT("/tasks/{id}", func(*Context) *Response { return JSON("put") })
	p.PATCH("/tasks/{id}", func(*Context) *Response { return JSON("patched") })
	p.DELETE("/tasks/{id}", func(*Context) *Response { return NoContent() })
	return p.Handler()
}

// guardRequest sends method path to h from a browser whose headers are given
// as name, value pairs, and returns the recorder.
func guardRequest(h http.Handler, method, path string, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://api.example.com"+path, strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestOriginGuard_ACrossOriginStateChangeAnswers403(t *testing.T) {
	spectest.Proves(t, "go/http-services", "origin-guard", "a-cross-origin-state-change-answers-403")
	h := guardedServer(ServerConfig{})
	cases := []struct {
		name, method, path string
		headers            []string
	}{
		{"cross-site POST", "POST", "/tasks", []string{"Sec-Fetch-Site", "cross-site", "Origin", "https://evil.example"}},
		{"cross-site POST without Origin", "POST", "/tasks", []string{"Sec-Fetch-Site", "cross-site"}},
		{"foreign Origin POST", "POST", "/tasks", []string{"Origin", "https://evil.example"}},
		{"foreign Origin PUT", "PUT", "/tasks/1", []string{"Origin", "https://evil.example"}},
		{"foreign Origin PATCH", "PATCH", "/tasks/1", []string{"Origin", "https://evil.example"}},
		{"foreign Origin DELETE", "DELETE", "/tasks/1", []string{"Origin", "https://evil.example"}},
		{"opaque null Origin", "POST", "/tasks", []string{"Origin", "null"}},
		{"same host on another port", "POST", "/tasks", []string{"Origin", "https://api.example.com:8443"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := guardRequest(h, tc.method, tc.path, tc.headers...)
			if w.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403", w.Code)
			}
			if body := w.Body.String(); !strings.Contains(body, `"code":"forbidden"`) || !strings.Contains(body, "Cross-origin request blocked") {
				t.Errorf("body = %s, want the forbidden envelope", body)
			}
			if got := w.Header().Get("X-Content-Type-Options"); got != "nosniff" {
				t.Errorf("the refusal carries X-Content-Type-Options %q, want nosniff", got)
			}
		})
	}
}

func TestOriginGuard_ASameOriginOrNonBrowserRequestPasses(t *testing.T) {
	spectest.Proves(t, "go/http-services", "origin-guard", "a-same-origin-or-non-browser-request-passes")
	h := guardedServer(ServerConfig{})
	cases := []struct {
		name, method, path string
		want               int
		headers            []string
	}{
		{"no Origin nor Sec-Fetch-Site", "POST", "/tasks", http.StatusCreated, nil},
		{"same-origin", "POST", "/tasks", http.StatusCreated, []string{"Sec-Fetch-Site", "same-origin", "Origin", "http://api.example.com"}},
		{"user-initiated", "POST", "/tasks", http.StatusCreated, []string{"Sec-Fetch-Site", "none"}},
		{"same-site", "PATCH", "/tasks/1", http.StatusOK, []string{"Sec-Fetch-Site", "same-site", "Origin", "https://app.example.com"}},
		{"Origin on the request host", "DELETE", "/tasks/1", http.StatusNoContent, []string{"Origin", "https://api.example.com"}},
		{"cross-site GET", "GET", "/tasks", http.StatusOK, []string{"Sec-Fetch-Site", "cross-site", "Origin", "https://evil.example"}},
		{"cross-site HEAD", "HEAD", "/tasks", http.StatusOK, []string{"Sec-Fetch-Site", "cross-site", "Origin", "https://evil.example"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if w := guardRequest(h, tc.method, tc.path, tc.headers...); w.Code != tc.want {
				t.Fatalf("status = %d, want %d: %s", w.Code, tc.want, w.Body.String())
			}
		})
	}

	strict := guardedServer(ServerConfig{OriginGuard: OriginGuardOptions{RejectSameSite: true}})
	if w := guardRequest(strict, "POST", "/tasks", "Sec-Fetch-Site", "same-site", "Origin", "https://app.example.com"); w.Code != http.StatusForbidden {
		t.Errorf("RejectSameSite: same-site status = %d, want 403", w.Code)
	}
}

func TestOriginGuard_ATrustedOrCORSAllowedOriginPasses(t *testing.T) {
	spectest.Proves(t, "go/http-services", "origin-guard", "a-trusted-or-cors-allowed-origin-passes")
	trusted := guardedServer(ServerConfig{OriginGuard: OriginGuardOptions{TrustedOrigins: []string{"https://admin.example.com"}}})
	if w := guardRequest(trusted, "POST", "/tasks", "Sec-Fetch-Site", "cross-site", "Origin", "https://admin.example.com"); w.Code != http.StatusCreated {
		t.Errorf("trusted origin: status = %d, want 201", w.Code)
	}
	if w := guardRequest(trusted, "POST", "/tasks", "Origin", "https://admin.example.com"); w.Code != http.StatusCreated {
		t.Errorf("trusted origin without Sec-Fetch-Site: status = %d, want 201", w.Code)
	}
	if w := guardRequest(trusted, "POST", "/tasks", "Sec-Fetch-Site", "cross-site", "Origin", "https://evil.example"); w.Code != http.StatusForbidden {
		t.Errorf("untrusted origin: status = %d, want 403", w.Code)
	}

	named := guardedServer(ServerConfig{}, CORS(CORSOptions{AllowOrigins: []string{"https://app.example.org"}}))
	w := guardRequest(named, "POST", "/tasks", "Sec-Fetch-Site", "cross-site", "Origin", "https://app.example.org")
	if w.Code != http.StatusCreated || w.Header().Get("Access-Control-Allow-Origin") != "https://app.example.org" {
		t.Errorf("CORS-named origin: status = %d, ACAO %q, want 201 with the origin", w.Code, w.Header().Get("Access-Control-Allow-Origin"))
	}
	if w := guardRequest(named, "POST", "/tasks", "Sec-Fetch-Site", "cross-site", "Origin", "https://evil.example"); w.Code != http.StatusForbidden {
		t.Errorf("origin CORS does not name: status = %d, want 403", w.Code)
	}

	// An origin CORS allows only for reads does not pass a state change.
	readOnly := guardedServer(ServerConfig{}, CORS(CORSOptions{AllowOrigins: []string{"https://app.example.org"}, AllowMethods: []string{"GET"}}))
	if w := guardRequest(readOnly, "POST", "/tasks", "Sec-Fetch-Site", "cross-site", "Origin", "https://app.example.org"); w.Code != http.StatusForbidden {
		t.Errorf("origin CORS allows for GET only: POST status = %d, want 403", w.Code)
	}
	if got := (CORSOptions{AllowOrigins: []string{"*", "https://a.example"}, AllowMethods: []string{"get"}}).TrustedOrigins("GET"); len(got) != 1 || got[0] != "https://a.example" {
		t.Errorf("TrustedOrigins(GET) = %q, want the named origin only", got)
	}
	if got := (CORSOptions{AllowOrigins: []string{"https://a.example"}, AllowMethods: []string{"GET"}}).TrustedOrigins("POST"); got != nil {
		t.Errorf("TrustedOrigins(POST) on a GET-only CORS = %q, want none", got)
	}

	// A wildcard allows any origin to read, never to change state.
	wildcard := guardedServer(ServerConfig{}, CORS(CORSOptions{}))
	if w := guardRequest(wildcard, "POST", "/tasks", "Origin", "https://evil.example"); w.Code != http.StatusForbidden {
		t.Errorf("wildcard CORS: status = %d, want 403", w.Code)
	}

	// A route that trusts an origin, as an api endpoint declaring CORS does,
	// lets it through on that route only.
	p := NewServerPlugin(ServerConfig{})
	p.POST("/hooks", func(*Context) *Response { return NoContent() })
	p.POST("/tasks", func(*Context) *Response { return NoContent() })
	p.TrustOrigins("POST", "/hooks", []string{"*", "https://partner.example"})
	routed := p.Handler()
	if w := guardRequest(routed, "POST", "/hooks", "Origin", "https://partner.example"); w.Code != http.StatusNoContent {
		t.Errorf("route-trusted origin: status = %d, want 204", w.Code)
	}
	if w := guardRequest(routed, "POST", "/tasks", "Origin", "https://partner.example"); w.Code != http.StatusForbidden {
		t.Errorf("route-trusted origin on another route: status = %d, want 403", w.Code)
	}
	if w := guardRequest(routed, "POST", "/hooks", "Origin", "https://evil.example"); w.Code != http.StatusForbidden {
		t.Errorf("TrustOrigins ignores its wildcard: status = %d, want 403", w.Code)
	}
}

func TestOriginGuard_ReportsOrTurnsOff(t *testing.T) {
	spectest.Proves(t, "go/http-services", "origin-guard", "the-origin-guard-reports-or-turns-off")
	report := guardedServer(ServerConfig{OriginGuard: OriginGuardOptions{ReportOnly: true}})
	if w := guardRequest(report, "POST", "/tasks", "Origin", "https://evil.example"); w.Code != http.StatusCreated {
		t.Errorf("ReportOnly: status = %d, want 201", w.Code)
	}
	off := guardedServer(ServerConfig{OriginGuard: OriginGuardOptions{Disabled: true}})
	if w := guardRequest(off, "POST", "/tasks", "Sec-Fetch-Site", "cross-site", "Origin", "https://evil.example"); w.Code != http.StatusCreated {
		t.Errorf("Disabled: status = %d, want 201", w.Code)
	}

	// The middleware guards a chain built without a server too.
	chain := Chain(OriginGuard(OriginGuardOptions{}))(func(*Context) *Response { return NoContent() })
	req := httptest.NewRequest("POST", "http://api.example.com/tasks", nil)
	req.Header.Set("Origin", "https://evil.example")
	if resp := chain(NewContext(httptest.NewRecorder(), req)); resp.Status != http.StatusForbidden {
		t.Errorf("OriginGuard in a Chain: status = %d, want 403", resp.Status)
	}
	if resp := Chain(OriginGuard(OriginGuardOptions{Disabled: true}))(func(*Context) *Response { return NoContent() })(NewContext(httptest.NewRecorder(), req)); resp.Status != http.StatusNoContent {
		t.Errorf("disabled OriginGuard in a Chain: status = %d, want 204", resp.Status)
	}
}

func TestOriginHost(t *testing.T) {
	for origin, want := range map[string]string{
		"https://example.com":      "example.com",
		"http://example.com:8080":  "example.com:8080",
		"https://example.com/path": "example.com",
		"null":                     "",
		"":                         "",
	} {
		if got := originHost(origin); got != want {
			t.Errorf("originHost(%q) = %q, want %q", origin, got, want)
		}
	}
}
