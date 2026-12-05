# Add observability

You will push your app's metrics and logs to an OpenTelemetry collector as OTLP/JSON — no scraping, no vendor SDK.

Putnami is serverless-first: instances scale to zero and are never externally addressable, so a `/metrics` scrape can't reach them. Telemetry is **pushed** instead, as standard OTLP/JSON over HTTP, identically from the TypeScript and Go runtimes.

## Steps

### 1) Enable the telemetry plugin

On the TypeScript runtime, setting `OTEL_EXPORTER_OTLP_ENDPOINT` to your collector's base URL is enough: every `application()` then pushes to it, and `OTEL_SDK_DISABLED=true` turns it off. Putnami Cloud sets the variable for you. On both runtimes, telemetry from the environment names its process in `service.instance.id`, unless `OTEL_RESOURCE_ATTRIBUTES` sets one, so each instance of a scaled-out service writes its own metric series. To configure telemetry in code instead, register the `telemetry` plugin and point it at your collector's base URL:

```typescript
import { telemetry } from '@putnami/application';

app.use(
  telemetry({
    enabled: true,
    endpoint: 'https://collector.example:4318', // OTLP/HTTP collector base URL
  }),
);
```

With the plugin active, framework metrics (HTTP, SQL pool, storage, …) are collected and POSTed to `<endpoint>/v1/metrics` automatically — no per-metric wiring.

### 2) Configure it from the environment

`telemetry` is a config section, so the endpoint and token stay out of code and vary per environment:

```yaml
# .env.production.yaml
telemetry:
  enabled: true
  endpoint: "${TELEMETRY_ENDPOINT}"
  bearer: "${OTLP_TOKEN}" # sensitive — kept in the environment, never in the file
  metricIntervalS: 60
```

Config string values interpolate `${VAR}` references from the environment when
the config is loaded, so the endpoint and the sensitive `bearer` token come from
the deployment environment and never land in the file. Use `${VAR:-fallback}` to
supply a default when the variable is unset.

Traces follow a budget: each instance keeps its first 100 root traces, then
1 % of them, with at least 1 root each minute. Set `telemetry.traces.budget`,
`ratio` and `floorPerMinute` to change it, in Go and in TypeScript. Behind a
load balancer, set `telemetry.traces.parent: decide`: a server span then
samples by that budget instead of following the edge's `traceparent`, whose
sampled flag is usually off, and stays on the edge's trace. A change
to a file under `conf/` applies within 30 seconds, without a restart; a change
in `CONFIG_DATA` applies at the next start, and so does a change in Putnami
Cloud config, unless the workload sets `CONFIG_SERVER_REFRESH` (for example
`1m`): the change then applies within that period plus a minute.

The collector can tune every service from its export responses, without a
redeploy: a `Putnami-Export-Directive: trace-ratio=1, trace-parent=decide,
log-level=warn, ttl=300` header replaces the trace budget, ratio, floor and
parent policy it carries, higher or lower, and raises the log level, for `ttl`
seconds, at most an hour; errors are always emitted. On Putnami Cloud,
`putnami cloud telemetry set --app <app> --ratio 1 --parent decide --for 1h`
sets what the collector sends: every trace of the app for an hour, its server
spans sampled by the app even behind a load balancer; once the last directive's
`ttl` runs out after that hour, the workspace's settings or the app's own apply
again. A `429` with a
`Retry-After` delays the next export of that signal.

Telemetry is opt-in and has **no default endpoint**: if it is enabled but no endpoint is set, the plugin logs a warning and stays off, so data is never shipped to a hardcoded collector.

### 3) Emit your own metrics

Record app-specific metrics from anywhere in your code — they ride the same push:

```typescript
import { incCounter, setGauge, observeHistogram } from '@putnami/application';

incCounter('orders.placed');
setGauge('queue.depth', queue.length);
observeHistogram('checkout.duration_ms', elapsed);
```

### 4) The same from Go

The Go runtime speaks the identical wire format. Add the telemetry plugin and set `OTLP`:

```go
import "go.putnami.dev/telemetry"

app.New("checkout").
    Use(telemetry.NewPlugin(telemetry.Config{
        ServiceName:    "checkout",
        ServiceVersion: "1.0.0",
        OTLP: &telemetry.OTLPConfig{
            Endpoint:    "https://collector.example:4318",
            BearerToken: os.Getenv("OTLP_TOKEN"),
        },
    }))
```

Setting `OTLP` auto-wires the metric reader (`/v1/metrics`) and the trace span exporter (`/v1/traces`). The metric reader flushes periodically and once more on shutdown, so short-lived containers never drop their last batch.

On the Go runtime, the plugin also traces what a request uses outside the service: every outbound HTTP request of a framework client (generated clients, storage, event transports, token introspection and metadata fetches), each storage operation and each event publish is a span beneath the request, by the telemetry protocol's sub-resource span conventions. Wrap the HTTP clients you build yourself in one line:

```go
github := &http.Client{Transport: telemetry.Transport(nil)}
```

Each request through it is a `GET api.github.com` client span whose `url.full` has no query string or credentials, and it carries the trace context to the server. Nothing is recorded outside a sampled span.

### 5) Ship logs too

When `OTEL_EXPORTER_OTLP_ENDPOINT` is set, both runtimes export logs over OTLP instead of writing them to stdout: records are batched and POSTed to `<endpoint>/v1/logs` with the same resource and credentials as metrics and traces. On the Go runtime, the default plugin from `go.putnami.dev/cloud/runtime/activate` (`telemetry.FromEnvironment`) routes the default logger to the sink; on the TypeScript runtime, `application()` routes the root logger to an `OtlpLogSink` from `@putnami/application`. Stopping the application flushes the sink.

Stdout keeps the `putnami.ready` readiness record, what is written before the exporter starts or after it stops, and a final fatal error. The exporter's own diagnostics, such as a dropped batch, go to stderr. A batch the collector refuses is dropped, not retried.

For a Go logger you build yourself, attach a sink:

```go
// Go
sink := telemetry.NewOTLPLogSink(telemetry.OTLPConfig{
    Endpoint:    "https://collector.example:4318",
    ServiceName: "checkout",
})
defer sink.Close() // final flush on shutdown
log := logger.New("checkout", logger.LevelInfo, sink)
```

To push TypeScript logs elsewhere, add your own `OtlpLogSink` to the root logger with `useLogger().addSink(sink)` before the application starts; `application()` then routes it to none.

## HTTP server metrics

Both runtimes record the HTTP requests a service answers under the same two metrics, with the same unit, labels and buckets:

| Metric | Type | Unit | Labels |
|---|---|---|---|
| `http.server.request_count` | Counter | — | `http.method`, `http.route`, `http.status_code` |
| `http.server.duration` | Histogram | `ms` | `http.method`, `http.route`, `http.status_code` |

- `http.route` is the route pattern (`/users/[id]` in TypeScript, `/users/{id}` in Go), never the request path, so series stay bounded. A TypeScript request that matches no route is labeled `__unmatched__`, and a nonstandard method `_OTHER`; the Go runtime answers such a request before its middleware runs and does not record it.
- `http.status_code` is the response status, an integer. Error rates filter on it: there is no separate error counter.
- `http.server.duration` counts each request in the buckets bounded by 0, 5, 10, 25, 50, 75, 100, 250, 500, 750, 1000, 2500, 5000, 7500 and 10000 ms, so a backend computes percentiles from it.
- The TypeScript runtime pushes per-second deltas, and the Go runtime cumulative totals. A backend that stores cumulative series, such as Prometheus, needs the collector's `deltatocumulative` processor in front of it for TypeScript services.

With the default OTLP-to-Prometheus name translation, which adds the unit and the counter suffix, the request rate is `rate(http_server_request_count_total[5m])` and the p95 latency `histogram_quantile(0.95, sum by (le) (rate(http_server_duration_milliseconds_bucket[5m])))`. A collector configured without suffixes drops `_total` and `_milliseconds`.

The [telemetry protocol](https://github.com/putnami/putnami/tree/main/protocols/telemetry) commits these names, labels and bounds, and both runtimes are tested against them.

## What you get

- **Metrics** — framework metrics out of the box, plus your own counters, gauges, and histograms.
- **Traces** — request spans from both runtimes, and one consumer span per event delivery, `process <topic>`, that continues the trace of the span that published the event. A request and the work its events start share one trace, even when a Go service publishes and a TypeScript service consumes.
- **Logs** — structured logs forwarded to the collector through the OTLP log sink, which replaces stdout when the environment names a collector.

Any standard OTLP/HTTP collector accepts this data. Collector errors are dropped by design — telemetry never affects the workload's request path.
