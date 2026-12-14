package activate

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"go.putnami.dev/app"
	configloader "go.putnami.dev/config"
	putnami_http "go.putnami.dev/http"
	"go.putnami.dev/logger"

	cloudruntime "go.putnami.dev/cloud/runtime"
	"go.putnami.dev/protocol/features/spectest"
)

const testBootReference = "pcb_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

func TestActivatedTelemetryPresentsTheBootTokenOnEverySignal(t *testing.T) {
	spectest.Proves(t, "cloud/go-runtime-destination", "workload-token-presentation", "collector-exports-carry-the-workload-token-beside-the-google-token")
	const token = "eyJhbGciOiJFUzI1NiJ9.boot-claims.signature"
	config := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		expiresAt := time.Now().Add(15 * time.Minute).UTC().Format(time.RFC3339)
		_, _ = w.Write([]byte(`{"config":{},"workloadToken":{"token":"` + token + `","expiresAt":"` + expiresAt + `"}}`))
	}))
	defer config.Close()

	var mu sync.Mutex
	pushes := map[string][2]string{}
	collector := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		mu.Lock()
		pushes[r.URL.Path] = [2]string{r.Header.Get("Authorization"), r.Header.Get(cloudruntime.WorkloadTokenHeader)}
		mu.Unlock()
	}))
	defer collector.Close()

	for name, value := range map[string]string{
		"K_SERVICE": "", "GOOGLE_CLOUD_PROJECT": "", "PUTNAMI_CLOUD_TOKEN": "", "PUTNAMI_TOKEN": "",
		cloudruntime.PreparedBootBindingEnv: testBootReference,
		"CONFIG_SERVER_URL":                 config.URL,
		"CONFIG_SERVER_AUDIENCE":            "https://config.example.test",
		"CONFIG_SERVER_TOKEN":               "google-id-token",
		"OTEL_SDK_DISABLED":                 "",
		"OTEL_EXPORTER_OTLP_ENDPOINT":       collector.URL,
		cloudruntime.PlatformCollectorEnv:   collector.URL,
	} {
		t.Setenv(name, value)
	}
	previous := collectorBearer
	collectorBearer = func(string) func(context.Context) (string, error) {
		return func(context.Context) (string, error) { return "google-id-token", nil }
	}
	t.Cleanup(func() { collectorBearer = previous })

	if _, err := configloader.Load(configloader.Config[struct{}]("boot")); err != nil {
		t.Fatalf("boot: %v", err)
	}

	server := putnami_http.NewServerPlugin(putnami_http.ServerConfig{Port: 0})
	server.GET("/hello", func(_ *putnami_http.Context) *putnami_http.Response { return putnami_http.JSON("hi") })
	a := app.New("svc")
	a.Use(server)
	a.Run(func(context.Context) error {
		logger.Default().Info("served")
		rec := httptest.NewRecorder()
		server.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/hello", nil))
		return nil
	})
	if err := a.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := a.Stop(context.Background()); err != nil {
		t.Fatalf("stop: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	for _, path := range []string{"/v1/metrics", "/v1/traces", "/v1/logs"} {
		got, ok := pushes[path]
		if !ok {
			t.Errorf("no push on %s", path)
			continue
		}
		if got[0] != "Bearer google-id-token" || got[1] != token {
			t.Errorf("%s push carries Authorization %q and workload token %q, want the Google token and the boot's token", path, got[0], got[1])
		}
	}
}

func TestActivatedTelemetryKeepsTheTokenFromOtherCollectors(t *testing.T) {
	spectest.Proves(t, "cloud/go-runtime-destination", "workload-token-confinement", "a-foreign-collector-endpoint-never-receives-the-token")
	const token = "eyJhbGciOiJFUzI1NiJ9.boot-claims.signature"
	config := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		expiresAt := time.Now().Add(15 * time.Minute).UTC().Format(time.RFC3339)
		_, _ = w.Write([]byte(`{"config":{},"workloadToken":{"token":"` + token + `","expiresAt":"` + expiresAt + `"}}`))
	}))
	defer config.Close()
	var mu sync.Mutex
	pushes := map[string]string{}
	collector := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		mu.Lock()
		pushes[r.URL.Path] = r.Header.Get(cloudruntime.WorkloadTokenHeader)
		mu.Unlock()
	}))
	defer collector.Close()
	previous := collectorBearer
	collectorBearer = func(string) func(context.Context) (string, error) {
		return func(context.Context) (string, error) { return "google-id-token", nil }
	}
	t.Cleanup(func() { collectorBearer = previous })

	for _, platform := range []string{"", "https://ws-otel-collector.example.test"} {
		for name, value := range map[string]string{
			"K_SERVICE": "", "GOOGLE_CLOUD_PROJECT": "", "PUTNAMI_CLOUD_TOKEN": "", "PUTNAMI_TOKEN": "",
			cloudruntime.PreparedBootBindingEnv: testBootReference,
			"CONFIG_SERVER_URL":                 config.URL,
			"CONFIG_SERVER_AUDIENCE":            "https://config.example.test",
			"CONFIG_SERVER_TOKEN":               "google-id-token",
			"OTEL_SDK_DISABLED":                 "",
			"OTEL_EXPORTER_OTLP_ENDPOINT":       collector.URL,
			cloudruntime.PlatformCollectorEnv:   platform,
		} {
			t.Setenv(name, value)
		}
		if _, err := configloader.Load(configloader.Config[struct{}]("boot")); err != nil {
			t.Fatalf("boot: %v", err)
		}
		if _, held := cloudruntime.DefaultWorkloadTokens().Token(); !held {
			t.Fatal("the boot left no token to keep away")
		}
		mu.Lock()
		clear(pushes)
		mu.Unlock()
		server := putnami_http.NewServerPlugin(putnami_http.ServerConfig{Port: 0})
		server.GET("/hello", func(_ *putnami_http.Context) *putnami_http.Response { return putnami_http.JSON("hi") })
		a := app.New("svc")
		a.Use(server)
		a.Run(func(context.Context) error {
			logger.Default().Info("served")
			server.Handler().ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/hello", nil))
			return nil
		})
		if err := a.Start(context.Background()); err != nil {
			t.Fatalf("start: %v", err)
		}
		if err := a.Stop(context.Background()); err != nil {
			t.Fatalf("stop: %v", err)
		}
		mu.Lock()
		for _, path := range []string{"/v1/metrics", "/v1/traces", "/v1/logs"} {
			got, ok := pushes[path]
			if !ok {
				t.Errorf("platform %q: no push on %s", platform, path)
			} else if got != "" {
				t.Errorf("platform %q: a user-set collector received the token on %s", platform, path)
			}
		}
		mu.Unlock()
	}
}
