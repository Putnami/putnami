package grpc

import (
	"context"
	"slices"
	"testing"

	"go.putnami.dev/api"
	phttp "go.putnami.dev/http"
)

// trustingServer is a fakeServer that records the origins each route trusts,
// as the http server's origin guard does.
type trustingServer struct {
	*fakeServer
	trusted map[string][]string
}

func (s *trustingServer) TrustOrigins(method, path string, origins []string) {
	if len(origins) == 0 {
		return
	}
	s.trusted[method+" "+path] = append(s.trusted[method+" "+path], origins...)
}

// TestApiBridge_TrustsTheEndpointCORSOriginsOnItsConnectRoute pins that the
// origins an endpoint's CORS names for POST are trusted on the Connect route
// the bridge mounts for it, as on its REST route: the endpoint's CORS runs
// after the server's origin guard on both.
func TestApiBridge_TrustsTheEndpointCORSOriginsOnItsConnectRoute(t *testing.T) {
	server := &trustingServer{fakeServer: newFakeServer(), trusted: map[string][]string{}}
	apiPlugin := api.New(server)
	ok := func(*phttp.EndpointContext) *phttp.Response { return phttp.NoContent() }
	apiPlugin.Register(api.Endpoint("POST", "/orders").
		Cors(phttp.CORSOptions{AllowOrigins: []string{"*", "https://shop.example"}}).
		Handle(ok))
	apiPlugin.Register(api.Endpoint("GET", "/catalog").
		Cors(phttp.CORSOptions{AllowOrigins: []string{"https://shop.example"}, AllowMethods: []string{"GET"}}).
		Handle(ok))
	bridge := NewApiBridge(apiPlugin, server, WithPackage("test.v1"))
	if err := apiPlugin.Configure(context.Background(), nil); err != nil {
		t.Fatalf("api Configure: %v", err)
	}
	if err := bridge.Configure(context.Background(), nil); err != nil {
		t.Fatalf("bridge Configure: %v", err)
	}

	if got := server.trusted["POST /orders"]; !slices.Equal(got, []string{"https://shop.example"}) {
		t.Errorf("REST route trusts %q, want the named origin", got)
	}
	var connect []string
	for key, origins := range server.trusted {
		if key != "POST /orders" && key != "GET /catalog" {
			connect = append(connect, key)
			if !slices.Equal(origins, []string{"https://shop.example"}) {
				t.Errorf("%s trusts %q, want the named origin", key, origins)
			}
		}
	}
	if len(connect) != 1 {
		t.Errorf("Connect routes trusting origins = %q, want the one of POST /orders; trusted %v", connect, server.trusted)
	}
}
