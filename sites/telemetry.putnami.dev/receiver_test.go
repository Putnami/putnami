package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"go.putnami.dev/protocol/features/spectest"
	telemetry "go.putnami.dev/protocol/telemetry"
	cliusage "go.putnami.dev/protocol/telemetry/cliusage"
	ptelemetry "go.putnami.dev/telemetry"
)

// fakeEmitter captures emitted resource logs for assertions.
type fakeEmitter struct {
	mu   sync.Mutex
	logs []telemetry.ResourceLogs
}

func (f *fakeEmitter) Emit(rl []telemetry.ResourceLogs) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logs = append(f.logs, rl...)
}

func (f *fakeEmitter) captured() []telemetry.ResourceLogs {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]telemetry.ResourceLogs, len(f.logs))
	copy(out, f.logs)
	return out
}

func permissiveConfig() receiverConfig {
	return receiverConfig{port: 0, perIPPerMinute: 1_000_000, globalQPS: 1_000_000}
}

func post(t *testing.T, ts *httptest.Server, path string, body []byte, headers map[string]string) *http.Response {
	t.Helper()
	req, err := http.NewRequest("POST", ts.URL+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", telemetry.ContentType)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestEndpointStatusMatrix(t *testing.T) {
	ts := newServer(permissiveConfig(), &fakeEmitter{}).TestServer()
	defer ts.Close()

	t.Run("accepted returns 202", func(t *testing.T) {
		resp := post(t, ts, telemetry.PathLogs, cliusage.GoldenLogsJSON, nil)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("want 202, got %d", resp.StatusCode)
		}
	})

	t.Run("malformed JSON returns 400", func(t *testing.T) {
		resp := post(t, ts, telemetry.PathLogs, []byte("not json{"), nil)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("want 400, got %d", resp.StatusCode)
		}
	})

	t.Run("oversize body returns 413", func(t *testing.T) {
		big := make([]byte, maxBodyBytes+4096)
		for i := range big {
			big[i] = 'a'
		}
		resp := post(t, ts, telemetry.PathLogs, big, nil)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Fatalf("want 413, got %d", resp.StatusCode)
		}
	})

	t.Run("wrong signal path /v1/metrics returns 404", func(t *testing.T) {
		resp := post(t, ts, telemetry.PathMetrics, cliusage.GoldenLogsJSON, nil)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("want 404, got %d", resp.StatusCode)
		}
	})

	t.Run("wrong signal path /v1/traces returns 404", func(t *testing.T) {
		resp := post(t, ts, telemetry.PathTraces, cliusage.GoldenLogsJSON, nil)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("want 404, got %d", resp.StatusCode)
		}
	})
}

// TestUnnormalizablePayloadDropsTo202 proves a content problem never earns a 400
// (fail-silent anonymous contract): a decodable-but-non-conforming payload is
// accepted (202) and silently dropped, emitting nothing.
func TestUnnormalizablePayloadDropsTo202(t *testing.T) {
	spectest.Proves(t, "telemetry-putnami-dev/cli-usage-receiver", "acceptance-is-not-an-oracle", "a-content-problem-answers-like-a-clean-accept")
	em := &fakeEmitter{}
	ts := newServer(permissiveConfig(), em).TestServer()
	defer ts.Close()

	// Structurally valid OTLP logs, but not CLI usage telemetry.
	body, err := telemetry.MarshalCanonical(telemetry.LogsRequest{ResourceLogs: []telemetry.ResourceLogs{{
		Resource: telemetry.Resource{Attributes: []telemetry.KeyValue{
			telemetry.Attr(telemetry.AttrServiceName, telemetry.StringVal("some-other-service")),
		}},
		ScopeLogs: []telemetry.ScopeLogs{{LogRecords: []telemetry.LogRecord{{
			SeverityNumber: telemetry.SeverityInfo,
			Attributes:     []telemetry.KeyValue{telemetry.Attr("foo", telemetry.StringVal("bar"))},
		}}}},
	}}})
	if err != nil {
		t.Fatal(err)
	}

	resp := post(t, ts, telemetry.PathLogs, body, nil)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("want 202, got %d", resp.StatusCode)
	}
	if got := em.captured(); len(got) != 0 {
		t.Fatalf("expected nothing emitted, got %+v", got)
	}
}

func TestPerIPRateLimit429(t *testing.T) {
	spectest.Proves(t, "telemetry-putnami-dev/cli-usage-receiver", "caller-address-is-not-retained", "the-caller-address-is-used-to-apply-a-per-caller-limit")
	cfg := receiverConfig{port: 0, perIPPerMinute: 2, globalQPS: 1_000_000}
	ts := newServer(cfg, &fakeEmitter{}).TestServer()
	defer ts.Close()

	var statuses []int
	for i := 0; i < 3; i++ {
		resp := post(t, ts, telemetry.PathLogs, cliusage.GoldenLogsJSON, nil)
		statuses = append(statuses, resp.StatusCode)
		resp.Body.Close()
	}
	if statuses[0] != http.StatusAccepted || statuses[1] != http.StatusAccepted {
		t.Fatalf("first two requests should be 202, got %v", statuses)
	}
	if statuses[2] != http.StatusTooManyRequests {
		t.Fatalf("third request should be 429, got %v", statuses)
	}
}

func TestGlobalRateLimit429(t *testing.T) {
	cfg := receiverConfig{port: 0, perIPPerMinute: 1_000_000, globalQPS: 2}
	ts := newServer(cfg, &fakeEmitter{}).TestServer()
	defer ts.Close()

	var got429 bool
	for i := 0; i < 3; i++ {
		resp := post(t, ts, telemetry.PathLogs, cliusage.GoldenLogsJSON, nil)
		if resp.StatusCode == http.StatusTooManyRequests {
			got429 = true
		}
		resp.Body.Close()
	}
	if !got429 {
		t.Fatal("expected a 429 from the global limiter within 3 requests")
	}
}

// TestCollectorDownIndistinguishableFromSuccess proves an unauthenticated caller
// gets a byte-identical 202 whether the counters export or the collector is
// unreachable — no retry lever leaks.
func TestCollectorDownIndistinguishableFromSuccess(t *testing.T) {
	spectest.Proves(t, "telemetry-putnami-dev/cli-usage-receiver", "acceptance-is-not-an-oracle", "an-unavailable-downstream-answers-like-a-clean-accept")
	// Success path: capturing emitter.
	okServer := newServer(permissiveConfig(), &fakeEmitter{}).TestServer()
	defer okServer.Close()
	okResp := post(t, okServer, telemetry.PathLogs, cliusage.GoldenLogsJSON, nil)
	okStatus := okResp.StatusCode
	okBody, _ := io.ReadAll(okResp.Body)
	okResp.Body.Close()

	// Failure path: counters exported to a closed port (connection refused).
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(
		ptelemetry.NewOTLPMetricReader(ptelemetry.OTLPConfig{Endpoint: "http://127.0.0.1:1"}),
	))
	defer func() { _ = provider.Shutdown(context.Background()) }()
	counters, err := newCLICounters(provider.Meter(meterName))
	if err != nil {
		t.Fatal(err)
	}
	downServer := newServer(permissiveConfig(), counters).TestServer()
	defer downServer.Close()
	downResp := post(t, downServer, telemetry.PathLogs, cliusage.GoldenLogsJSON, nil)
	downStatus := downResp.StatusCode
	downBody, _ := io.ReadAll(downResp.Body)
	downResp.Body.Close()
	_ = provider.ForceFlush(context.Background())

	if okStatus != http.StatusAccepted || downStatus != http.StatusAccepted {
		t.Fatalf("both must be 202: ok=%d down=%d", okStatus, downStatus)
	}
	if !bytes.Equal(okBody, downBody) {
		t.Fatalf("response bodies differ: ok=%q down=%q", okBody, downBody)
	}
}

// TestNoClientIPReachesACounter asserts no counter attribute holds the
// client's IP (from RemoteAddr or X-Forwarded-For). The IP is used only as an
// in-memory rate-limit key, never kept.
func TestNoClientIPReachesACounter(t *testing.T) {
	spectest.Proves(t, "telemetry-putnami-dev/cli-usage-receiver", "caller-address-is-not-retained", "no-caller-address-reaches-a-counter")
	counters, reader := testCounters(t)
	const clientIPValue = "203.0.113.77"
	accept(t, counters, cliLogs(t, sessionStart(), sessionEnd()), map[string]string{
		"X-Forwarded-For": clientIPValue,
	})

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	var counted int
	for _, scope := range rm.ScopeMetrics {
		for _, m := range scope.Metrics {
			for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
				counted++
				for _, kv := range dp.Attributes.ToSlice() {
					if strings.Contains(kv.Value.Emit(), clientIPValue) || strings.Contains(kv.Value.Emit(), "127.0.0.1") {
						t.Fatalf("a caller address reached %s: %s=%s", m.Name, kv.Key, kv.Value.Emit())
					}
				}
			}
		}
	}
	if counted == 0 {
		t.Fatal("nothing was counted; the assertion proves nothing")
	}
}

// TestABearerTokenOnIngestIsIgnored proves ingest cannot be authenticated: a
// request with a bearer token is accepted and counted like one without.
func TestABearerTokenOnIngestIsIgnored(t *testing.T) {
	spectest.Proves(t, "telemetry-putnami-dev/cli-usage-receiver", "ingest-is-anonymous", "a-bearer-token-on-ingest-is-ignored")
	counters, reader := testCounters(t)
	accept(t, counters, cliLogs(t, sessionEnd()), nil)
	accept(t, counters, cliLogs(t, sessionEnd()), map[string]string{"Authorization": "Bearer not-a-token"})

	var total int64
	for _, value := range points(t, reader, MetricSessionEnds) {
		total += value
	}
	if total != 2 {
		t.Fatalf("counted session ends = %d, want 2: the bearer changed nothing", total)
	}
}

// TestTheIngestRouteNeverDrivesAKeyFetch sends a token whose header names a
// key set URL: the workload mounts no authentication, so nothing fetches it.
func TestTheIngestRouteNeverDrivesAKeyFetch(t *testing.T) {
	spectest.Proves(t, "telemetry-putnami-dev/cli-usage-receiver", "ingest-is-anonymous", "the-ingest-route-never-drives-a-key-fetch")
	var fetches atomic.Int32
	keys := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fetches.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer keys.Close()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","kid":"unknown","jku":"` + keys.URL + `/jwks"}`))
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"iss":"` + keys.URL + `","aud":"https://telemetry.putnami.dev"}`))
	token := header + "." + claims + ".c2lnbmF0dXJl"

	accept(t, &fakeEmitter{}, cliusage.GoldenLogsJSON, map[string]string{"Authorization": "Bearer " + token})
	if got := fetches.Load(); got != 0 {
		t.Fatalf("the ingest route triggered %d key fetches, want 0", got)
	}
}
