package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	phttp "go.putnami.dev/http"
)

// TestAnEndpointCORSOriginPassesTheOriginGuard pins that the origins an
// endpoint's CORS names by entry pass the server's origin guard on that
// endpoint, which runs ahead of the endpoint's own middleware, and only there.
func TestAnEndpointCORSOriginPassesTheOriginGuard(t *testing.T) {
	server := phttp.NewServerPlugin(phttp.ServerConfig{})
	provider := New(server)
	created := func(*phttp.EndpointContext) *phttp.Response { return phttp.NoContent() }
	provider.Register(Endpoint("POST", "/orders").
		Cors(phttp.CORSOptions{AllowOrigins: []string{"https://shop.example"}}).
		Handle(created))
	provider.Register(Endpoint("POST", "/refunds").Handle(created))
	provider.Register(Endpoint("POST", "/open").Cors(phttp.CORSOptions{}).Handle(created))
	if err := provider.Configure(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	handler := server.Handler()

	cases := []struct {
		path, origin string
		want         int
	}{
		{"/orders", "https://shop.example", http.StatusNoContent},
		{"/orders", "https://evil.example", http.StatusForbidden},
		{"/refunds", "https://shop.example", http.StatusForbidden},
		{"/open", "https://evil.example", http.StatusForbidden},
	}
	for _, tc := range cases {
		req := httptest.NewRequest("POST", "http://api.example.com"+tc.path, nil)
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		req.Header.Set("Origin", tc.origin)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Errorf("POST %s from %s = %d, want %d", tc.path, tc.origin, w.Code, tc.want)
		}
	}
}
