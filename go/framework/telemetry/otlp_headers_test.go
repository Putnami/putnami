package telemetry

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"go.putnami.dev/logger"
	otlp "go.putnami.dev/protocol/telemetry"

	"go.putnami.dev/protocol/features/spectest"
)

// headerCollector records the headers of every push it receives.
type headerCollector struct {
	mu     sync.Mutex
	pushes map[string]http.Header
}

func (c *headerCollector) server(t *testing.T) *httptest.Server {
	t.Helper()
	c.pushes = map[string]http.Header{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		c.mu.Lock()
		c.pushes[r.URL.Path] = r.Header.Clone()
		c.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (c *headerCollector) header(path string) http.Header {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.pushes[path]
}

func TestHeaderSourceHeadersReachEverySignal(t *testing.T) {
	spectest.Proves(t, "go/service-telemetry", "per-push-headers", "header-source-headers-reach-every-signal")
	col := &headerCollector{}
	srv := col.server(t)
	calls := 0
	cfg := OTLPConfig{
		Endpoint:    srv.URL,
		BearerToken: "google-id-token",
		HeaderSource: func(context.Context) map[string]string {
			calls++
			return map[string]string{"X-Workload-Token": "workload-token"}
		},
	}
	client := newOTLPClient(cfg)
	for _, path := range []string{otlp.PathMetrics, otlp.PathTraces} {
		if err := client.post(context.Background(), path, []byte(`{}`)); err != nil {
			t.Fatalf("post %s: %v", path, err)
		}
	}
	sink := NewOTLPLogSink(cfg)
	sink.Write(logger.LogEntry{Level: logger.LevelInfo, Message: "hello"})
	if err := sink.Flush(); err != nil {
		t.Fatalf("flush logs: %v", err)
	}
	for _, path := range []string{otlp.PathMetrics, otlp.PathTraces, otlp.PathLogs} {
		h := col.header(path)
		if h == nil {
			t.Fatalf("no push on %s", path)
		}
		if got := h.Get("X-Workload-Token"); got != "workload-token" {
			t.Errorf("%s X-Workload-Token = %q, want the header source's value", path, got)
		}
		if got := h.Get("Authorization"); got != "Bearer google-id-token" {
			t.Errorf("%s Authorization = %q, want the bearer beside the header", path, got)
		}
	}
	if calls != 3 {
		t.Errorf("header source asked %d times, want once per push (3)", calls)
	}
}

func TestHeaderSourceNeverReplacesContentTypeOrAuthorization(t *testing.T) {
	spectest.Proves(t, "go/service-telemetry", "per-push-headers", "header-source-never-replaces-content-type-or-authorization")
	col := &headerCollector{}
	srv := col.server(t)
	client := newOTLPClient(OTLPConfig{
		Endpoint:    srv.URL,
		BearerToken: "google-id-token",
		HeaderSource: func(context.Context) map[string]string {
			return map[string]string{"authorization": "Bearer stolen", "Content-Type": "text/plain", "X-Empty": ""}
		},
	})
	if err := client.post(context.Background(), otlp.PathMetrics, []byte(`{}`)); err != nil {
		t.Fatalf("post: %v", err)
	}
	h := col.header(otlp.PathMetrics)
	if got := h.Get("Authorization"); got != "Bearer google-id-token" {
		t.Errorf("Authorization = %q, want the configured bearer", got)
	}
	if got := h.Get("Content-Type"); got != otlp.ContentType {
		t.Errorf("Content-Type = %q, want %q", got, otlp.ContentType)
	}
	if _, ok := h["X-Empty"]; ok {
		t.Errorf("an empty header value was sent")
	}

	// A source that answers nothing adds nothing.
	col2 := &headerCollector{}
	srv2 := col2.server(t)
	client = newOTLPClient(OTLPConfig{Endpoint: srv2.URL, HeaderSource: func(context.Context) map[string]string { return nil }})
	if err := client.post(context.Background(), otlp.PathTraces, []byte(`{}`)); err != nil {
		t.Fatalf("post: %v", err)
	}
	if got := col2.header(otlp.PathTraces).Get("Authorization"); got != "" {
		t.Errorf("Authorization = %q, want none", got)
	}
}

func TestEnvironmentHeaderSourceIsBuiltForTheEndpoint(t *testing.T) {
	spectest.Proves(t, "go/service-telemetry", "per-push-headers", "environment-header-source-is-built-for-the-endpoint")
	t.Setenv(EnvSDKDisabled, "")
	t.Setenv(EnvOTLPEndpoint, "https://collector.example.test/")
	var asked string
	plugin := FromEnvironment(EnvironmentOptions{
		HeaderSource: func(endpoint string) func(context.Context) map[string]string {
			asked = endpoint
			return func(context.Context) map[string]string { return map[string]string{"X-A": "b"} }
		},
	})
	env, ok := plugin.(*environmentPlugin)
	if !ok {
		t.Fatalf("FromEnvironment = %T, want the environment plugin", plugin)
	}
	if asked != "https://collector.example.test" {
		t.Errorf("header source built for %q, want the trimmed endpoint", asked)
	}
	if env.otlp.HeaderSource == nil || env.otlp.HeaderSource(context.Background())["X-A"] != "b" {
		t.Errorf("the OTLP configuration does not carry the built header source")
	}
}

func TestAPushWithSourceHeadersFollowsNoRedirect(t *testing.T) {
	spectest.Proves(t, "go/service-telemetry", "per-push-headers", "a-push-with-source-headers-follows-no-redirect")
	target := &headerCollector{}
	targetSrv := target.server(t)
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetSrv.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(redirector.Close)

	withHeaders := newOTLPClient(OTLPConfig{Endpoint: redirector.URL, HeaderSource: func(context.Context) map[string]string {
		return map[string]string{"X-Workload-Token": "workload-token"}
	}})
	if err := withHeaders.post(context.Background(), otlp.PathMetrics, []byte(`{}`)); err == nil {
		t.Fatal("a redirected push with source headers succeeded")
	}
	if target.header(otlp.PathMetrics) != nil {
		t.Fatal("the redirect target received the push")
	}

	// Without source headers, a redirect is followed as before.
	plain := newOTLPClient(OTLPConfig{Endpoint: redirector.URL, HeaderSource: func(context.Context) map[string]string { return nil }})
	if err := plain.post(context.Background(), otlp.PathTraces, []byte(`{}`)); err != nil {
		t.Fatalf("plain push: %v", err)
	}
	if target.header(otlp.PathTraces) == nil {
		t.Fatal("a push without source headers did not follow the redirect")
	}
}
