package telemetry

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	puthttp "go.putnami.dev/http"
	"go.putnami.dev/protocol/features/spectest"
	otlp "go.putnami.dev/protocol/telemetry"
)

// traceResponseCase is one response case of the telemetry/request-logs
// fixture.
type traceResponseCase struct {
	TraceID string `json:"traceId"`
	SpanID  string `json:"spanId"`
	Sampled bool   `json:"sampled"`
	Header  string `json:"header"`
}

func readTraceResponseCases(t *testing.T) []traceResponseCase {
	t.Helper()
	data, err := os.ReadFile(requestLogsFixturePath)
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Trace struct {
			ResponseCases []traceResponseCase `json:"responseCases"`
		} `json:"trace"`
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Trace.ResponseCases) == 0 {
		t.Fatal("the fixture holds no response case")
	}
	return fixture.Trace.ResponseCases
}

// useTracing installs a tracer provider with the entry id generator and
// sampler, recording into the returned exporter, and the proxy-safe
// propagator, and restores the global ones when the test ends.
func useTracing(t *testing.T, sampler sdktrace.Sampler) *tracetest.InMemoryExporter {
	t.Helper()
	savedProvider, savedPropagator := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSyncer(exporter),
		sdktrace.WithSampler(sampler),
		sdktrace.WithIDGenerator(entryIDGenerator{}),
	)
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(ProxySafeTraceContext{}))
	t.Cleanup(func() {
		_ = tp.Shutdown(t.Context())
		otel.SetTracerProvider(savedProvider)
		otel.SetTextMapPropagator(savedPropagator)
	})
	return exporter
}

// tracedServer answers /traced through HTTPMiddleware, starting a child span
// in the handler, and reports the child's span context into child.
func tracedServer(child *trace.SpanContext) *puthttp.ServerPlugin {
	server := puthttp.NewServerPlugin(puthttp.ServerConfig{})
	server.Use(HTTPMiddleware("ids-svc"))
	server.GET("/traced", func(ctx *puthttp.Context) *puthttp.Response {
		_, span := Tracer("ids-svc").Start(ctx.Context(), "child")
		*child = span.SpanContext()
		span.End()
		return puthttp.JSON("ok")
	})
	return server
}

func TestAGoServerSpanHasTheRequestIDs(t *testing.T) {
	spectest.Proves(t, "telemetry/request-logs", "request-trace-identity", "a-go-server-span-has-the-request-ids")
	for _, c := range []struct {
		name    string
		headers map[string]string
		traceID string
	}{
		{"a root span adopts both ids", nil, ""},
		{"a span under a remote parent adopts the span id", map[string]string{"traceparent": "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"}, "4bf92f3577b34da6a3ce929d0e0e4736"},
		{"a root span adopts the X-Cloud-Trace-Context trace id", map[string]string{"X-Cloud-Trace-Context": "105445aa7843bc8bf206b12000100000/1;o=1"}, "105445aa7843bc8bf206b12000100000"},
	} {
		t.Run(c.name, func(t *testing.T) {
			exporter := useTracing(t, sdktrace.AlwaysSample())
			var child trace.SpanContext
			req := httptest.NewRequest(http.MethodGet, "/traced", nil)
			for name, value := range c.headers {
				req.Header.Set(name, value)
			}
			w := httptest.NewRecorder()
			tracedServer(&child).Handler().ServeHTTP(w, req)
			parsed, ok := otlp.ParseTraceparent(w.Header().Get(otlp.HeaderTraceResponse))
			if !ok {
				t.Fatalf("traceresponse = %q", w.Header().Get(otlp.HeaderTraceResponse))
			}
			if c.traceID != "" && parsed.TraceID != c.traceID {
				t.Errorf("trace id = %s, want %s", parsed.TraceID, c.traceID)
			}
			var server sdktrace.ReadOnlySpan
			for _, span := range exporter.GetSpans().Snapshots() {
				if span.Name() != "child" {
					server = span
				}
			}
			if server == nil {
				t.Fatalf("no server span among %d", len(exporter.GetSpans()))
			}
			sc := server.SpanContext()
			if sc.TraceID().String() != parsed.TraceID || sc.SpanID().String() != parsed.SpanID {
				t.Errorf("server span %s %s, want the request ids %s %s", sc.TraceID(), sc.SpanID(), parsed.TraceID, parsed.SpanID)
			}
			if child.TraceID() != sc.TraceID() || child.SpanID() == sc.SpanID() || !child.SpanID().IsValid() {
				t.Errorf("child span %s %s, want the trace %s and a span id of its own", child.TraceID(), child.SpanID(), sc.TraceID())
			}
		})
	}
}

func TestTheGoServerWritesTheFixtureTraceresponse(t *testing.T) {
	spectest.Proves(t, "telemetry/request-logs", "trace-response-header", "the-go-server-writes-the-fixture-traceresponse")
	for _, c := range readTraceResponseCases(t) {
		t.Run(c.Header, func(t *testing.T) {
			if got := otlp.FormatTraceResponse(c.TraceID, c.SpanID, c.Sampled); got != c.Header {
				t.Fatalf("FormatTraceResponse = %q, want %q", got, c.Header)
			}
			sampler := sdktrace.NeverSample()
			if c.Sampled {
				sampler = sdktrace.AlwaysSample()
			}
			useTracing(t, sampler)
			var child trace.SpanContext
			req := httptest.NewRequest(http.MethodGet, "/traced", nil)
			req.Header.Set("traceparent", "00-"+c.TraceID+"-"+c.SpanID+"-01")
			w := httptest.NewRecorder()
			tracedServer(&child).Handler().ServeHTTP(w, req)
			got := w.Header().Get(otlp.HeaderTraceResponse)
			parsed, ok := otlp.ParseTraceparent(got)
			if !ok || got != otlp.FormatTraceResponse(c.TraceID, parsed.SpanID, c.Sampled) {
				t.Errorf("traceresponse = %q, want the fixture trace id %s and sampled %v", got, c.TraceID, c.Sampled)
			}
			if parsed.SpanID == c.SpanID {
				t.Errorf("the server reused the parent span id %s", c.SpanID)
			}
		})
	}
}
