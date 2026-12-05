package telemetry

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"go.putnami.dev/ctxutil"
	"go.putnami.dev/protocol/features/spectest"
	otlp "go.putnami.dev/protocol/telemetry"
)

const conventionFixtures = "../../../protocols/telemetry/fixtures/conventions/"

// readConventionFixture decodes a convention fixture of the telemetry
// protocol into fixture.
func readConventionFixture(t *testing.T, name string, fixture any) {
	t.Helper()
	data, err := os.ReadFile(conventionFixtures + name)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, fixture); err != nil {
		t.Fatal(err)
	}
}

// fixtureShape returns the span shape a fixture expects, its integers as
// int64 like the shape of an exported span.
func fixtureShape(t *testing.T, raw json.RawMessage) otlp.SpanShape {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	var shape otlp.SpanShape
	if err := decoder.Decode(&shape); err != nil {
		t.Fatal(err)
	}
	for key, value := range shape.Attributes {
		if number, ok := value.(json.Number); ok {
			n, err := number.Int64()
			if err != nil {
				t.Fatalf("attribute %s = %v, want an integer", key, number)
			}
			shape.Attributes[key] = n
		}
	}
	return shape
}

// exportedShape returns the shape of a span as the OTLP exporter sends it.
func exportedShape(span tracetest.SpanStub) otlp.SpanShape {
	return otlp.SpanShapeOf(convSpan(span.Snapshot()))
}

// childrenOf returns the exported spans whose parent is span.
func childrenOf(spans tracetest.SpanStubs, parent trace.SpanContext) tracetest.SpanStubs {
	var children tracetest.SpanStubs
	for _, span := range spans {
		if span.Parent.SpanID() == parent.SpanID() && span.Parent.TraceID() == parent.TraceID() {
			children = append(children, span)
		}
	}
	return children
}

// assertConventionSpan fails unless span has the shape want and conforms to
// its family's convention.
func assertConventionSpan(t *testing.T, span tracetest.SpanStub, want otlp.SpanShape) {
	t.Helper()
	got := exportedShape(span)
	if violations := otlp.CheckSubResourceSpan(got); len(violations) != 0 {
		t.Errorf("span %q breaks its convention: %+v", got.Name, violations)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("span = %+v\nwant   %+v", got, want)
	}
}

// configureSpanTelemetry configures a plugin that records spans in memory.
func configureSpanTelemetry(t *testing.T) (*tracetest.InMemoryExporter, *Plugin) {
	t.Helper()
	saveOTelGlobals(t)
	exporter := tracetest.NewInMemoryExporter()
	plugin := NewPlugin(Config{
		ServiceName:   "orders",
		TraceExporter: exporter,
		MetricReader:  sdkmetric.NewManualReader(),
	})
	if err := plugin.Configure(context.Background(), nil); err != nil {
		t.Fatalf("configure telemetry: %v", err)
	}
	t.Cleanup(func() { _ = plugin.Stop(context.Background(), nil) })
	return exporter, plugin
}

// sampledRoot starts a sampled root span of the plugin's provider.
func sampledRoot(t *testing.T, plugin *Plugin) (context.Context, trace.Span) {
	t.Helper()
	ctx, root := plugin.tp.Tracer("test").Start(context.Background(), "request")
	if !root.SpanContext().IsSampled() {
		t.Fatal("the root span is not sampled")
	}
	return ctx, root
}

type httpClientFixture struct {
	Cases []struct {
		Name    string `json:"name"`
		Request struct {
			Method     string `json:"method"`
			URL        string `json:"url"`
			StatusCode int    `json:"statusCode"`
			ErrorType  string `json:"errorType"`
		} `json:"request"`
		Span json.RawMessage `json:"span"`
	} `json:"cases"`
}

type timeoutError struct{}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

// failureOf returns an error a Go transport returns for an error.type.
func failureOf(errorType string) error {
	switch errorType {
	case "timeout":
		return timeoutError{}
	case "canceled":
		return context.Canceled
	case "connection":
		return &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
	case "":
		return nil
	}
	return io.ErrClosedPipe
}

// failingBody fails its first read with err.
type failingBody struct{ err error }

func (b failingBody) Read([]byte) (int, error) { return 0, b.err }
func (b failingBody) Close() error             { return nil }

// scriptedTransport answers each request with a status, or fails it, and
// keeps the requests it saw.
type scriptedTransport struct {
	status    int
	err       error
	bodyErr   error
	mu        sync.Mutex
	requests  []*http.Request
	closeIdle int
}

func (s *scriptedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	s.mu.Lock()
	s.requests = append(s.requests, req)
	s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	var body io.ReadCloser = io.NopCloser(strings.NewReader("ok"))
	if s.bodyErr != nil {
		body = failingBody{err: s.bodyErr}
	}
	return &http.Response{StatusCode: s.status, Body: body, Header: http.Header{}, Request: req}, nil
}

func (s *scriptedTransport) CloseIdleConnections() { s.closeIdle++ }

func TestOutbound_TheGoRuntimeFollowsTheHTTPClientFixture(t *testing.T) {
	spectest.Proves(t, "go/service-telemetry", "outbound-http-spans", "an-outbound-request-is-a-conventional-client-span")
	spectest.Proves(t, "go/service-telemetry", "outbound-http-spans", "a-failed-outbound-request-records-its-error-type")
	var fixture httpClientFixture
	readConventionFixture(t, "http-client-spans.json", &fixture)
	exporter, plugin := configureSpanTelemetry(t)

	for _, c := range fixture.Cases {
		t.Run(c.Name, func(t *testing.T) {
			base := &scriptedTransport{status: c.Request.StatusCode}
			if c.Request.StatusCode == 0 {
				base.err = failureOf(c.Request.ErrorType)
			} else {
				base.bodyErr = failureOf(c.Request.ErrorType)
			}
			ctx, root := sampledRoot(t, plugin)
			req, err := http.NewRequestWithContext(ctx, c.Request.Method, c.Request.URL, nil)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := Transport(base).RoundTrip(req)
			if err == nil {
				_, _ = io.ReadAll(resp.Body)
				_ = resp.Body.Close()
			}
			root.End()

			children := childrenOf(flushSpans(t, plugin, exporter), root.SpanContext())
			if len(children) != 1 {
				t.Fatalf("client spans = %d, want 1", len(children))
			}
			assertConventionSpan(t, children[0], fixtureShape(t, c.Span))
		})
	}
}

func TestOutbound_TheRequestCarriesTheClientSpanInBothHeaders(t *testing.T) {
	spectest.Proves(t, "go/service-telemetry", "outbound-http-spans", "an-outbound-request-carries-the-proxy-safe-trace-context")
	exporter, plugin := configureSpanTelemetry(t)
	var headers http.Header
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers = r.Header.Clone()
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()

	ctx, root := sampledRoot(t, plugin)
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, server.URL+"/items?token=secret", nil)
	req.Header.Set("traceparent", "00-0102030405060708090a0b0c0d0e0f10-0102030405060708-01")
	client := &http.Client{Transport: Transport(nil)}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	root.End()

	if got := req.Header.Get("traceparent"); got != "00-0102030405060708090a0b0c0d0e0f10-0102030405060708-01" {
		t.Errorf("the caller's request changed: traceparent = %q", got)
	}
	children := childrenOf(flushSpans(t, plugin, exporter), root.SpanContext())
	if len(children) != 1 {
		t.Fatalf("client spans = %d, want 1", len(children))
	}
	span := children[0]
	want := "00-" + span.SpanContext.TraceID().String() + "-" + span.SpanContext.SpanID().String() + "-01"
	if got := headers.Get(otlp.HeaderTraceparent); got != want {
		t.Errorf("traceparent = %q, want the client span %q", got, want)
	}
	if got := headers.Get(otlp.HeaderPutnamiTraceparent); got != want {
		t.Errorf("x-putnami-traceparent = %q, want %q", got, want)
	}
	if got := exportedShape(span).Attributes[otlp.AttrURLFull]; got != server.URL+"/items" {
		t.Errorf("url.full = %v, want the URL without its query string", got)
	}
}

func TestOutbound_NoSpanOutsideASampledSpan(t *testing.T) {
	spectest.Proves(t, "go/service-telemetry", "outbound-span-scope", "no-outbound-span-outside-a-sampled-span")
	exporter, plugin := configureSpanTelemetry(t)
	base := &scriptedTransport{status: http.StatusOK}

	send := func(ctx context.Context) *http.Request {
		t.Helper()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.example.com/items", nil)
		resp, err := Transport(base).RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return base.requests[len(base.requests)-1]
	}

	outside := send(context.Background())
	if got := outside.Header.Get(otlp.HeaderTraceparent); got != "" {
		t.Errorf("a request outside a span carries traceparent %q", got)
	}

	unsampled := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: trace.TraceID{1, 2, 3},
		SpanID:  trace.SpanID{4, 5, 6},
	})
	carried := send(trace.ContextWithSpanContext(context.Background(), unsampled))
	if got, want := carried.Header.Get(otlp.HeaderTraceparent), "00-01020300000000000000000000000000-0405060000000000-00"; got != want {
		t.Errorf("traceparent = %q, want the unsampled context %q", got, want)
	}
	if got := len(flushSpans(t, plugin, exporter)); got != 0 {
		t.Errorf("spans = %d, want none outside a sampled span", got)
	}
}

func TestOutbound_FrameworkClientsTraceThroughTheInstalledTransport(t *testing.T) {
	spectest.Proves(t, "go/service-telemetry", "outbound-http-spans", "framework-http-clients-trace-through-the-installed-transport")
	exporter, plugin := configureSpanTelemetry(t)
	base := &scriptedTransport{status: http.StatusOK}
	framework := &http.Client{Transport: ctxutil.OutboundTransport(base)}
	// An application that wraps a framework transport again still records
	// one span.
	wrapped := &http.Client{Transport: Transport(ctxutil.OutboundTransport(base))}

	for _, client := range []*http.Client{framework, wrapped} {
		ctx, root := sampledRoot(t, plugin)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "https://events.example.com/publish", nil)
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		root.End()
		children := childrenOf(flushSpans(t, plugin, exporter), root.SpanContext())
		if len(children) != 1 || children[0].Name != "POST events.example.com" {
			t.Fatalf("client spans = %v, want one POST events.example.com", children)
		}
		if traced := childrenOf(flushSpans(t, plugin, exporter), children[0].SpanContext); len(traced) != 0 {
			t.Errorf("the client span has %d spans beneath it, want none", len(traced))
		}
	}

	framework.CloseIdleConnections()
	if base.closeIdle != 1 {
		t.Errorf("CloseIdleConnections reached the base %d times, want 1", base.closeIdle)
	}

	if err := plugin.Stop(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	// A trace context on the caller is no longer written: no observer is
	// installed.
	sampled := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    trace.TraceID{1},
		SpanID:     trace.SpanID{2},
		TraceFlags: trace.FlagsSampled,
	})
	req, _ := http.NewRequestWithContext(trace.ContextWithSpanContext(context.Background(), sampled), http.MethodGet, "https://events.example.com/", nil)
	resp, err := framework.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if got := base.requests[len(base.requests)-1].Header.Get(otlp.HeaderTraceparent); got != "" {
		t.Errorf("after Stop, a framework request carries traceparent %q", got)
	}
}

func TestOutbound_TheExporterTracesNoneOfItsOwnRequests(t *testing.T) {
	spectest.Proves(t, "go/service-telemetry", "outbound-span-scope", "the-exporter-traces-none-of-its-own-requests")
	saveOTelGlobals(t)
	var mu sync.Mutex
	var bodies []string
	var traceparents []string
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		if r.URL.Path == "/v1/traces" {
			bodies = append(bodies, string(body))
			traceparents = append(traceparents, r.Header.Get(otlp.HeaderTraceparent))
		}
		mu.Unlock()
	}))
	defer collector.Close()

	plugin := NewPlugin(Config{ServiceName: "orders", OTLP: &OTLPConfig{Endpoint: collector.URL}})
	if err := plugin.Configure(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = plugin.Stop(context.Background(), nil) })

	ctx, root := plugin.tp.Tracer("test").Start(context.Background(), "request")
	// The export runs while a sampled span is active on the caller.
	root.End()
	if err := plugin.tp.ForceFlush(ctx); err != nil {
		t.Fatal(err)
	}
	if err := plugin.tp.ForceFlush(ctx); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 1 {
		t.Fatalf("trace exports = %d, want the one batch of the root span", len(bodies))
	}
	if strings.Contains(bodies[0], `"http.request.method"`) {
		t.Errorf("the export traced its own request: %s", bodies[0])
	}
	for _, traceparent := range traceparents {
		if traceparent != "" {
			t.Errorf("an export request carries traceparent %q", traceparent)
		}
	}
}

func TestOutbound_AnInstrumentedRequestGetsNoSpanAndKeepsItsHeaders(t *testing.T) {
	spectest.Proves(t, "go/service-telemetry", "outbound-span-scope", "a-generated-client-attempt-gets-no-span-beneath-it")
	exporter, plugin := configureSpanTelemetry(t)
	base := &scriptedTransport{status: http.StatusOK}
	client := &http.Client{Transport: ctxutil.OutboundTransport(base)}

	// A generated client's stream opens on the call's context, marked: the
	// attempt span already stands for the request and wrote its headers.
	ctx, root := sampledRoot(t, plugin)
	req, _ := http.NewRequestWithContext(ctxutil.WithInstrumentedRequest(ctx), http.MethodPost, "https://inventory.internal/stream", nil)
	req.Header.Set(otlp.HeaderTraceparent, "00-0102030405060708090a0b0c0d0e0f10-0102030405060708-01")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	root.End()

	if got := base.requests[0].Header.Get(otlp.HeaderTraceparent); got != "00-0102030405060708090a0b0c0d0e0f10-0102030405060708-01" {
		t.Errorf("traceparent = %q, want the attempt's own", got)
	}
	if children := childrenOf(flushSpans(t, plugin, exporter), root.SpanContext()); len(children) != 0 {
		t.Errorf("spans beneath = %d, want none", len(children))
	}
}

func TestOutbound_ADefaultTransportReplacedByTheWrapperDoesNotRecurse(t *testing.T) {
	saved := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = saved })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))
	defer server.Close()

	http.DefaultTransport = Transport(nil)
	resp, err := (&http.Client{}).Get(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()

	base := &scriptedTransport{status: http.StatusOK}
	http.DefaultTransport = Transport(base)
	req, _ := http.NewRequest(http.MethodGet, "https://api.example.com/", nil)
	resp, err = Transport(nil).RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if len(base.requests) != 1 {
		t.Errorf("base requests = %d, want 1", len(base.requests))
	}
}
