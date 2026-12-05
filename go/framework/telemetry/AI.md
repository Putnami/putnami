# go.putnami.dev/telemetry

OpenTelemetry integration with distributed tracing, metrics, and HTTP middleware.

## Quick Start

With `OTEL_EXPORTER_OTLP_ENDPOINT` set, register `FromEnvironment` once as a
default plugin and every application counts, times and traces its HTTP requests
with no other wiring:

```go
app.RegisterDefaultPlugin(func() app.Plugin {
	return telemetry.FromEnvironment(telemetry.EnvironmentOptions{})
})
```

It also routes the default logger, and every logger derived from it, to an
OTLP log sink instead of stdout (`logger.RouteDefault`): records carrying the
`putnami.ready` marker still reach stdout, the exporter's own diagnostics go to
stderr, and the last application to stop flushes the sink and restores stdout.
`OTEL_SDK_DISABLED=true` turns it off. An explicit `NewPlugin` owns the
providers; the default plugin then only instruments the servers and keeps
exporting the logs.

To configure telemetry yourself:

```go
import (
	"go.putnami.dev/app"
	"go.putnami.dev/telemetry"
)

// Supply a TraceExporter and/or MetricReader to enable the respective subsystem.
plugin := telemetry.NewPlugin(telemetry.Config{
	ServiceName:    "my-service",
	ServiceVersion: "1.0.0",
	TraceExporter:  traceExporter, // sdktrace.SpanExporter; nil disables tracing
	MetricReader:   metricReader,  // sdkmetric.Reader; nil disables metrics
	TraceSampling:  &telemetry.TraceSampling{Budget: 100, Ratio: 0.5, FloorPerMinute: 1, Parent: telemetry.ParentDecide}, // optional; nil takes DefaultTraceSampling(); ParentDecide samples behind a load balancer's edge
})

a := app.New("my-service")
a.Use(plugin)
a.ListenAndServe()
```

## Tracing

```go
ctx, span := telemetry.StartSpan(ctx, "my-service", "process-order")
defer span.End()

telemetry.SpanAttrs(span, "order.id", orderID) // string key/value pairs
span.AddEvent("payment processed")

if err != nil {
	telemetry.SetSpanError(span, err)
} else {
	telemetry.SetSpanOK(span)
}
```

## Metrics

```go
meter := telemetry.Meter("my-service")

counter, _ := telemetry.Counter(meter, "orders_processed")
counter.Add(ctx, 1)

histogram, _ := telemetry.Histogram(meter, "request_duration_ms")
histogram.Record(ctx, 42.5)
```

`Gauge` and `UpDownCounter` are also available. Creation helpers accept the same
options as their OpenTelemetry counterparts (e.g. `metric.WithDescription`,
`metric.WithUnit`).

## HTTP Middleware

```go
server.Use(telemetry.HTTPMiddleware("my-service")) // auto-traces all requests
// Two HTTPMiddleware on one request record it once: the outer one wins.
```

See `doc/getting-started.md` for full reference.

## Outbound calls

Once the plugin is configured, every `http.Client` the framework builds
(generated clients, storage, event transports, token introspection and
metadata fetches) records a client span per request beneath the request span;
each storage operation and each event publish records its span too. JWKS and
OIDC discovery fetches go through the same transport but run outside a request
context, so they record no span. Wrap the clients your application builds
itself in one line:

```go
github := &http.Client{Transport: telemetry.Transport(nil)} // nil wraps http.DefaultTransport
```

The span (`GET api.github.com`) carries `url.full` without query string or
credentials, and the request carries `traceparent` and
`x-putnami-traceparent`. Nothing is recorded outside a sampled span, and the
OTLP exporters' own requests are never traced.

## Maintained contract

This public package is `stable` in the workspace [support
catalog](../../../putnami.support.json). Its behavior is defined by the [service
telemetry specification](specs/service-telemetry.json), the [push-transport
ADR](doc/adr/0001-push-otlp-json-without-an-exporter-sdk.md), the
[span-ownership ADR](doc/adr/0002-the-middleware-owns-the-span.md), and the
[default-telemetry ADR](doc/adr/0003-telemetry-is-on-by-default-from-the-environment.md).
Before v1.0,
follow the workspace [migration-based compatibility
policy](../../../RELEASE.md); do not infer strict compatibility between every
`0.x` minor.
