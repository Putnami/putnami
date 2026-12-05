# Telemetry

`go.putnami.dev/telemetry` provides OpenTelemetry integration for the Putnami Go framework. It exposes tracing, metrics, HTTP instrumentation, and structured error bridging as an application plugin.

## Overview

The telemetry module wraps OpenTelemetry's tracing and metrics APIs into a plugin that integrates with the Putnami application lifecycle. When the plugin starts, it registers a `TracerProvider` and `MeterProvider` in the DI container and sets them as the OpenTelemetry globals. When the application stops, it flushes pending telemetry data and shuts down exporters gracefully.

Key capabilities:

- **Tracing** -- create spans, propagate context, record errors
- **Metrics** -- counters, histograms, gauges, up-down counters
- **HTTP middleware** -- automatic request tracing and duration metrics
- **Error bridge** -- automatic `errors_total` counter incremented on every structured error

## Installation

```bash
go get go.putnami.dev/telemetry
```

## Plugin Setup

Register the telemetry plugin with your application. Putnami is serverless-first,
so telemetry is **pushed** to a collector: set `Config.OTLP` and the plugin
auto-wires the built-in OTLP/JSON-over-HTTP exporters (metrics to `/v1/metrics`,
traces to `/v1/traces`) with no OpenTelemetry exporter SDK dependency.

```go
package main

import (
    "os"

    "go.putnami.dev/app"
    "go.putnami.dev/telemetry"
)

func main() {
    application := app.New("my-service")
    application.Use(telemetry.NewPlugin(telemetry.Config{
        ServiceName:    "my-service",
        ServiceVersion: "1.0.0",
        OTLP: &telemetry.OTLPConfig{
            Endpoint:    "https://collector.example:4318", // OTLP/HTTP collector base URL
            BearerToken: os.Getenv("OTLP_TOKEN"),          // optional, static
            // For credentials that expire, set BearerTokenSource instead — it
            // resolves the bearer per request and wins over BearerToken. On GCP,
            // telemetry.NewGCPIDTokenSource(collectorURL) authenticates to a
            // private collector with the workload's own identity (no secret).
            // HTTPClient, Headers, FlushInterval (logs, default 10s), MetricInterval (default 60s), Timeout (default 5s) optional
        },
    }))

    application.ListenAndServe()
}
```

Metrics leave every 60 seconds by default; `OTLPConfig.MetricInterval` or, when
it is zero, `OTEL_METRIC_EXPORT_INTERVAL` (milliseconds) changes that.

`OTLP` only fills `TraceExporter`/`MetricReader` when they are nil, so you can
still supply your own `sdktrace.SpanExporter` / `sdkmetric.Reader` directly via
those fields to override either subsystem. If none of `OTLP`, `TraceExporter`,
or `MetricReader` is set, the providers are created but produce no output.

When the collector requires rotating credentials, provide an `HTTPClient` whose
transport authenticates every request. For example,
`idtoken.NewClient(ctx, collectorURL)` from `google.golang.org/api/idtoken`
returns a client that refreshes Google ID tokens automatically. The injected
client is shared by the metrics, traces, and logs exporters and used verbatim;
the caller owns its timeout, and `OTLPConfig.Timeout` only applies to the
built-in client.

### Configuration

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `ServiceName` | `string` | -- | Sets `service.name` on the OTel resource attached to every span and metric. When unset, telemetry falls back to the SDK default (`unknown_service`). |
| `ServiceVersion` | `string` | -- | Sets `service.version` on the OTel resource attached to every span and metric. |
| `OTLP` | `*telemetry.OTLPConfig` | `nil` | When set, auto-wires the built-in OTLP/JSON push exporters (metrics + traces) to `OTLPConfig.Endpoint`. Only fills `TraceExporter`/`MetricReader` when they are nil. |
| `TraceExporter` | `sdktrace.SpanExporter` | `nil` | Explicit span exporter. Tracing is disabled when nil (and `OTLP` is unset). |
| `MetricReader` | `sdkmetric.Reader` | `nil` | Explicit metric reader. Metrics are disabled when nil (and `OTLP` is unset). |
| `TraceSampling` | `*telemetry.TraceSampling` | `telemetry.DefaultTraceSampling()` when nil | Trace budget: the first `Budget` roots, then the roots `Ratio` picks, with at least `FloorPerMinute` roots each minute. Each `telemetry.traces` config key overrides its field. |
| `SpanBatchDelay` | `time.Duration` | `30s` | Longest a completed span waits before its batch is exported; a batch of 512 spans leaves at once. When zero, `OTEL_BSP_SCHEDULE_DELAY` (milliseconds) sets it. |
| `ShutdownTimeout` | `time.Duration` | `5s` | Maximum time to wait for exporters to flush on shutdown. |

`TraceSampling` is a pointer so the plugin can distinguish an omitted value
from an explicit zero: leave it nil for the default budget (100 roots, then
1 %, with 1 root per minute), or pass `&telemetry.TraceSampling{}` to sample
no root trace. A span with a parent follows its parent's sampled flag, unless
`Parent` is `telemetry.ParentDecide` and the parent came from outside, such as
a load balancer's edge: that server span then takes a root decision.

The plugin reloads the config sources every 30 seconds and applies a changed
`telemetry.traces` key (`budget`, `ratio`, `floorPerMinute`, `parent`) without a restart.
A file under `conf/` that changes applies; `CONFIG_DATA` keeps its first load
for the process, and so do the Putnami Cloud remote sources unless
`CONFIG_SERVER_REFRESH` sets a refresh period. It
counts each root decision in `trace.decisions{outcome=kept|dropped}`.
`plugin.Sampler().Update(settings)` changes the settings at runtime until the
config section changes.

### DI Integration

During startup the plugin registers two singletons in the DI container:

- `trace.TracerProvider` -- the OpenTelemetry tracer provider
- `metric.MeterProvider` -- the OpenTelemetry meter provider

Any service that depends on these types can inject them directly.

## Tracing

### Creating Spans

Use `StartSpan` to create a span from the global tracer provider. The returned context carries the span for downstream propagation.

```go
ctx, span := telemetry.StartSpan(ctx, "my-service", "handleOrder")
defer span.End()

// ... do work ...
```

For more control, obtain a named tracer and start spans from it:

```go
tracer := telemetry.Tracer("my-service")
ctx, span := tracer.Start(ctx, "processPayment")
defer span.End()
```

### Setting Span Status

Mark a span as successful or failed:

```go
if err != nil {
    telemetry.SetSpanError(span, err)
} else {
    telemetry.SetSpanOK(span)
}
```

`SetSpanError` is a no-op when `err` is nil, so it is safe to call unconditionally.

### Adding Span Attributes

Use `SpanAttrs` for quick string key-value pairs:

```go
telemetry.SpanAttrs(span, "user.id", userID, "request.method", "GET")
```

Key-value pairs must be even in count. An odd count is silently ignored.

### Context Propagation

Retrieve the active span or trace ID from a context:

```go
span := telemetry.SpanFromContext(ctx)

traceID := telemetry.TraceIDFromContext(ctx)
// Returns a 32-character hex string, or "" if no span is active.
```

### Structured Error Recording

When working with `go.putnami.dev/errors` structured errors, use `SetSpanErrorStructured` to record rich error metadata on a span:

```go
telemetry.SetSpanErrorStructured(span, err)
```

This records the error and sets span attributes for `error.code`, `error.category`, `error.retryable`, and `error.source` when available.

## Metrics

### Creating Instruments

Obtain a meter and create instruments:

```go
meter := telemetry.Meter("my-service")

// Counter
requests, _ := telemetry.Counter(meter, "requests_total")
requests.Add(ctx, 1)

// Histogram
duration, _ := telemetry.Histogram(meter, "request_duration_ms")
duration.Record(ctx, 42.5)

// Gauge
temperature, _ := telemetry.Gauge(meter, "temperature")
temperature.Record(ctx, 72.5)

// Up-down counter (values that go up and down, e.g. active connections)
active, _ := telemetry.UpDownCounter(meter, "active_connections")
active.Add(ctx, 1)
active.Add(ctx, -1)
```

All creation helpers accept the same options as their OpenTelemetry counterparts (description, unit, etc.):

```go
counter, _ := telemetry.Counter(meter, "http.requests_total",
    metric.WithDescription("Total HTTP requests served"),
    metric.WithUnit("{request}"),
)
```

## Default telemetry from the environment

`FromEnvironment` returns the telemetry a service gets without wiring it. Register
it once as a default plugin, and every `app.New` starts with it:

```go
func init() {
    app.RegisterDefaultPlugin(func() app.Plugin {
        return telemetry.FromEnvironment(telemetry.EnvironmentOptions{
            BearerTokenSource: telemetry.NewGCPIDTokenSource, // optional
        })
    })
}
```

It reads the standard OpenTelemetry variables:

| Variable | Effect |
|----------|--------|
| `OTEL_EXPORTER_OTLP_ENDPOINT` | Collector base URL. Without it, the factory returns nil and the application gets no plugin. |
| `OTEL_SDK_DISABLED=true` | Turns the default telemetry off, whatever the endpoint says. |
| `OTEL_SERVICE_NAME`, `OTEL_RESOURCE_ATTRIBUTES` | Service identity on every metric and span. |
| `OTEL_METRIC_EXPORT_INTERVAL` | Milliseconds between two metric pushes when `OTLPConfig.MetricInterval` is zero. Default 60000. |
| `OTEL_BSP_SCHEDULE_DELAY` | Longest wait, in milliseconds, of a completed span before its batch is pushed, when `Config.SpanBatchDelay` is zero. Default 30000. |
| `OTEL_BSP_MAX_EXPORT_BATCH_SIZE` | Spans that make a full batch, pushed at once. Default 512. |

Every process also names its own instance: the resource carries a random
`service.instance.id`, drawn once per process, unless `OTEL_RESOURCE_ATTRIBUTES`
sets one. Two instances of one revision then write two metric series, which a
collector that requires points in order accepts.

The plugin adds `HTTPMiddleware` outermost on every HTTP server of the
application, so a request that an inner middleware refuses is still counted. It
builds the tracer and meter providers that push to the collector, unless the
application installs its own `NewPlugin`: that plugin then owns the providers.
A server that also adds `HTTPMiddleware` itself counts each request once. The
plugin registers nothing in the DI container. See [ADR
0003](adr/0003-telemetry-is-on-by-default-from-the-environment.md).

## HTTP Middleware

The `HTTPMiddleware` function returns a middleware for `go.putnami.dev/http` that automatically traces every request and records two metrics:

- `http.server.request_count` -- total requests, labeled by method, route, and status code
- `http.server.duration` -- request duration in milliseconds as a histogram

The TypeScript runtime records the same two metrics. [Add observability](/docs/how-to/add-observability#http-server-metrics) lists them, with their labels and histogram buckets.

```go
import (
    "go.putnami.dev/telemetry"
    putnami_http "go.putnami.dev/http"
)

server := putnami_http.NewServerPlugin(putnami_http.ServerConfig{Port: 8080})
server.Use(telemetry.HTTPMiddleware("my-service"))
```

Each request produces a span named `{METHOD} {route}` (e.g. `GET /api/users`). Responses with status codes >= 500 are marked as errors on the span.

## Outbound calls

Once the plugin is configured, every call a service makes outside itself is a
span beneath the request that makes it, shaped by the telemetry protocol's
sub-resource span conventions:

- **Outbound HTTP**: every `http.Client` the framework builds sends through
  an instrumented transport: generated clients, storage backends, event
  transports, token introspection, and metadata credential fetches. JWKS
  and OIDC discovery fetches go through it too, but run outside a request
  context, so they record no span. A request is a client span named
  `<METHOD> <host>`, with `url.full` stripped of its query string and
  credentials, `server.address`, `server.port`, the response status, and an
  `error.type` for a status of 400 or more or a transport failure, even one
  while the body is read. The request carries the span's context in
  `traceparent` and `x-putnami-traceparent`. A generated client's attempt
  span already stands for its request, so no HTTP span is added beneath it.
- **Storage**: each object operation of a `go.putnami.dev/storage` backend is
  a client span named `<operation> <bucket>`.
- **Event publish**: each publish of a `go.putnami.dev/events` publisher is a
  producer span named `publish <topic>`, and the `traceparent` the event
  carries names it, so the consumer span is its child.

Wrap the HTTP clients your application builds itself, such as a GitHub or
third-party API client, in one line:

```go
import (
    "net/http"

    "go.putnami.dev/telemetry"
)

var github = &http.Client{Transport: telemetry.Transport(nil)}
```

`telemetry.Transport(base)` wraps `base`, or `http.DefaultTransport` when it
is nil, and works whether or not the plugin is configured: the span is
recorded by the tracer provider of the span the request runs in. A transport
wrapped twice records one span.

These spans are recorded only inside a sampled span: a call outside a request
span, or in a trace that is not sampled, records nothing, and a request in an
unsampled trace still carries its trace context so the server follows the
decision. The OTLP exporters' own requests are never traced.

## Error Bridge

When the telemetry plugin starts, it registers a hook with `go.putnami.dev/errors` that automatically increments an `errors_total` counter every time a structured error is created. The counter is labeled with:

- `error.code` -- the error code (e.g. `"database.connection"`)
- `error.category` -- the error category
- `error.source` -- the source location of the error

This requires no manual instrumentation. Any code that creates errors via the `errors` package automatically contributes to this metric.

## Best Practices

1. **Name tracers and meters by service or package.** This groups telemetry data logically when multiple components share a provider.

2. **Always defer `span.End()`.** Forgetting to end a span causes memory leaks and incomplete traces.

3. **Use `SetSpanErrorStructured` over `SetSpanError`** when working with `go.putnami.dev/errors` to capture structured metadata (code, category, retryable).

4. **Tune the trace budget, not the code.** The default keeps 100 roots, then 1 %, with at least 1 root per minute. Change the `telemetry.traces` keys in a `conf/` file: the plugin applies them without a restart. In `CONFIG_DATA`, a change applies at the next start, and so does one in Putnami Cloud config unless the workload sets `CONFIG_SERVER_REFRESH`.

5. **Use the HTTP middleware early in the middleware chain** so that spans capture the full request lifecycle, including downstream middleware processing time.

6. **Propagate context through function calls.** Spans created with a context that carries a parent span are automatically linked as children, producing a complete trace tree.

7. **Flush on shutdown.** The plugin handles this automatically when used with `app.Module`. If using the providers standalone, call `TracerProvider.Shutdown()` and `MeterProvider.Shutdown()` before exit.

## Contract and compatibility

See the [service telemetry specification](../specs/service-telemetry.json), the
[push-transport ADR](adr/0001-push-otlp-json-without-an-exporter-sdk.md), the
[span-ownership ADR](adr/0002-the-middleware-owns-the-span.md), the
[default-telemetry ADR](adr/0003-telemetry-is-on-by-default-from-the-environment.md), and [support
evidence](../README.md#support-and-contract). The package is stable and
maintained, with the workspace's [pre-1.0 migration
policy](../../../../RELEASE.md), not strict compatibility between every `0.x`
minor.
