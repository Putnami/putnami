# Telemetry

The `TelemetryPlugin` collects application metrics and pushes them to a standard **OpenTelemetry collector** as **OTLP/JSON over HTTP**. It auto-instruments HTTP requests and provides a simple API for custom counters, gauges, and histograms.

Putnami is serverless-first, so telemetry is *pushed* (not scraped): metrics are aggregated per second in memory and POSTed to the collector's `/v1/metrics` every N seconds. The wire format is the canonical OTLP/JSON envelope shared with the Go runtime — see the [telemetry protocol](../../../../protocols/telemetry/README.md) — so the same collector ingests both runtimes identically.

## From the environment

When the environment sets `OTEL_EXPORTER_OTLP_ENDPOINT`, every `application()` adds the telemetry plugin by itself and pushes to that collector. Putnami Cloud sets this variable on every workload.

| Variable | Effect |
|---|---|
| `OTEL_EXPORTER_OTLP_ENDPOINT` | Collector base URL. Without it, the application gets no telemetry and nothing leaves the process. |
| `OTEL_SDK_DISABLED=true` | Turns this default telemetry off, whatever the endpoint says. |
| `OTEL_SERVICE_NAME` | The `service.name` of every pushed resource; without it, the `service.name` pair of `OTEL_RESOURCE_ATTRIBUTES`, then the plugin's `app` option or the log sink's `serviceName` option. |
| `OTEL_RESOURCE_ATTRIBUTES` | Comma-separated `key=value` pairs added to every pushed resource. `putnami.framework` keeps the framework's value. |
| `OTEL_METRIC_EXPORT_INTERVAL` | Milliseconds between two metric pushes when the plugin sets no interval. Default 60000. |
| `OTEL_BSP_SCHEDULE_DELAY` | Longest wait, in milliseconds, of a completed span before its batch is pushed, when the plugin sets no delay. Default 30000. |
| `OTEL_BSP_MAX_EXPORT_BATCH_SIZE` | Spans that make a full batch, pushed at once. Default 512. |

Every pushed resource also names its process: a random `service.instance.id`, drawn once per process, unless `OTEL_RESOURCE_ATTRIBUTES` sets one. Two instances of one revision then write two metric series, which a collector that requires points in order accepts.

An application that registers `telemetry()` itself owns its metrics and traces: the environment adds no second plugin, so a request is counted once.

The same variables export logs: `application()` routes the root logger to an `OtlpLogSink` when it starts, unless that logger already holds one the application configured. The sink replaces the root logger's stdout sinks, for every logger derived from it, and a `run()` runner flushes it when it returns. Applications started in the same process share that sink; the last one to stop closes it and gives the root logger its sinks back. Once the sink holds, stdout keeps only the records that carry the `putnami.ready` readiness marker, which `putnami serve` reads there; a record written before the sink attaches or after the last application releases it reaches stdout. A failed start releases the sink before it logs its error, so the error reaches stdout, and a forced exit after a failed or timed-out shutdown flushes the sink first. The exporter's own warnings go as JSON lines to stderr, never through the root logger. A batch the collector refuses or never answers is dropped: nothing falls back to stdout and nothing is retried. An explicit `telemetry()` plugin exports no logs, so it does not stop this sink; `OTEL_SDK_DISABLED=true` does.

## Explicit plugin

> **The explicit plugin is opt-in.** It is **disabled by default** and has **no default endpoint**. If it is enabled without an endpoint, it logs a warning and stays inert — it never falls back to a hardcoded destination.

```typescript
import { application, http, telemetry } from '@putnami/application';

const app = application()
  .use(
    telemetry({
      enabled: true,
      endpoint: process.env.OTLP_ENDPOINT, // collector base URL, e.g. https://collector:4318
    }),
  )
  .use(http({ port: 3000 }));

await app.start();
// HTTP metrics are collected automatically.
```

## Credentials

Before each push, the plugin asks the telemetry token source registered with `registerTelemetryTokenSource` from `@putnami/runtime` for a bearer, so an expiring token is renewed without a restart. `register()` from `@putnami/cloud/runtime` registers a source that returns a Google ID token for the collector on Google Cloud. A static `bearer` wins over the source. When the source fails, the batch is dropped. The first collector refusal (`401` or `403`) and the first credential failure each log one warning. Each push also adds the headers the source registered with `registerTelemetryHeaderSource` answers, such as the workload token `register()` from `@putnami/cloud/runtime` presents; a failing header source adds none and drops nothing.

## How It Works

1. **Collect** — Every HTTP request is counted in `http.server.request_count` and timed in `http.server.duration`, labeled by method, route pattern and status code, and records a span, via a middleware that runs in front of every other one on each HTTP server the application composes, so a refused request is counted too. Telemetry starts no server of its own. Custom metrics are recorded with `incCounter()`, `setGauge()`, and `observeHistogram()`.
2. **Aggregate** — Metrics are bucketed by Unix second in memory. This keeps the memory footprint small and gives the backend per-second resolution.
3. **Flush** — Every 60 seconds a timer drains completed buckets, renders them as an OTLP/JSON metrics request, and POSTs it to `<endpoint>/v1/metrics`. Completed spans go to `<endpoint>/v1/traces` in batches at most 30 seconds apart, and a batch of 512 spans leaves at once. On shutdown, remaining buckets and spans are flushed immediately. Collector errors are dropped — telemetry never affects application behaviour.

## Configuration

```typescript
telemetry({
  enabled: true,                  // default: false (opt-in)
  endpoint: 'https://collector:4318', // OTLP/HTTP collector base URL — required when enabled, no default
  bearer: 'my-token',
  metricIntervalS: 60,            // default (seconds)
  spanBatchDelayS: 30,            // default (seconds)
  app: 'my-service',              // service.name when OTEL_SERVICE_NAME is unset
});
```

| Option | Type | Default | Description |
|---|---|---|---|
| `enabled` | `boolean` | `false` | Enable telemetry collection (explicit opt-in) |
| `endpoint` | `string` | — (required when enabled) | OTLP/HTTP collector **base URL**; metrics POST to `<endpoint>/v1/metrics`. No default, so data is never shipped to a hardcoded destination |
| `bearer` | `string` | — | Static bearer token; wins over the registered token source |
| `metricIntervalS` | `number` | `60` | Seconds between two metric pushes. When unset, `OTEL_METRIC_EXPORT_INTERVAL` (milliseconds) sets it |
| `spanBatchDelayS` | `number` | `30` | Longest wait, in seconds, of a completed span before its batch is pushed; 512 spans push at once. When unset, `OTEL_BSP_SCHEDULE_DELAY` (milliseconds) sets it |
| `app` | `string` | — | The OTLP resource's `service.name` when neither `OTEL_SERVICE_NAME` nor a `service.name` resource attribute is set; `unknown` without all three |
| `traces` | `Partial<TraceSampling>` | budget `100`, ratio `0.01`, floor `1` per minute | Trace budget; each `telemetry.traces` config key overrides its field; a `conf/` file change applies within 30 s. See [Trace budget](#trace-budget) |

`metricIntervalS` and `spanBatchDelayS` replace `flushIntervalS`, which pushed metrics and spans together every 30 seconds. The configuration ignores a `flushIntervalS` key: rename it to `metricIntervalS`.

If `enabled` is `true` but no `endpoint` is set, the plugin logs a warning and does not start. The endpoint is any standard OTLP/HTTP collector base URL.

Configuration can also be set via YAML:

```yaml
# conf/.env.production.yaml
telemetry:
  enabled: true
  endpoint: "https://collector:4318"
  bearer: "..."
  metricIntervalS: 60
  app: "my-service"
```

## Trace budget

Each instance keeps its first `budget` root traces, then keeps a root when
`ratio` picks its trace ID, and keeps at least `floorPerMinute` roots each UTC
minute, so a rarely called service still exports traces. A span with a parent,
remote or ambient, takes its parent's sampled flag: a service follows its
caller's decision. The Go runtime applies the same rule to the same keys.

Behind a load balancer such as Cloud Run's, the edge sends a `traceparent`
whose sampled flag is usually off, so following it drops almost every server
span. With `parent: decide`, a server span whose parent came from outside, a
`traceparent` without an `x-putnami-traceparent` on the same trace, takes a
root decision by the budget instead, and keeps the parent's trace ID. A call
from another Putnami service sends both headers, so its decision still holds,
and so does an event's or an ambient parent.

| Key in `telemetry.traces` | Default | Meaning |
|---|---|---|
| `budget` | `100` | Root traces the instance keeps first |
| `ratio` | `0.01` | Share of root traces kept once the budget is spent, from 0 to 1 |
| `floorPerMinute` | `1` | Root traces kept each minute whatever the ratio picks |
| `parent` | `follow` | `follow` an outside parent's sampled flag, or `decide` as a root |

```yaml
# conf/.env.yaml, or CONFIG_DATA
telemetry:
  traces:
    budget: 100
    ratio: 0.01
    floorPerMinute: 1
    parent: decide
```

The `traces` option of `telemetry()` sets the same values in code; each
key of the config section overrides its field. While it runs, the plugin
reloads the config sources every 30 seconds with `readConfig()` and applies a
changed value to the next root decision, without a restart. A change to a file
under `conf/` applies within 30 seconds. `CONFIG_DATA` and the Putnami Cloud
remote sources keep their first load for the life of the process: to change a
running process there, call `sampler.update()`. A value out of range, or a
section that fails to load, keeps the settings in force and logs a warning.

A dropped span records nothing, and still injects its `traceparent` with the
flag `00`, so the services it calls drop the trace too. Each root decision
counts in the counter `trace.decisions`, labeled `outcome` `kept` or
`dropped`. Without a telemetry plugin, a root span is sampled.

A proxy between two services may insert a span it never exports and rewrite
the parent ID of `traceparent`. A client span therefore injects its
`traceparent` value twice, the second time in `x-putnami-traceparent`, which
proxies leave alone. When both headers carry the same trace ID and different
parent IDs, the server span parents to the one in `x-putnami-traceparent`, so
the trace keeps the call as one edge. When the second header is absent,
malformed or on another trace, the server uses `traceparent`. The Go runtime
applies the same rule. A WebSocket stream carries its context in the init
frame, which proxies do not rewrite, so it needs no second header.

An event carries the trace too: a publish inside a span runs in a producer
span, `publish <topic>`, and writes that span's `traceparent` and `tracestate`
into the event attributes, and `@putnami/events` runs each handler in a
consumer span, `process <topic>`, that continues that trace, or starts a new
root for an event without one. A TypeScript publisher and a Go consumer share
the trace.

Inside a request's span, each step that waits has its own child span, so a
slow request names where its time went:

| Span | Kind | Covers |
| --- | --- | --- |
| `session load`, `session commit` | internal | The read and the write of an asynchronous session store, such as `store: database` |
| `<operationId>`, `<operationId> attempt` | client | A generated client's call and each attempt, bound or built directly |
| `ssr loaders`, `ssr render` | internal | The route loaders (or a form post's action), then the React render of the page shell |
| `<method> <host>` | client | An outbound HTTP request sent through `tracedFetch` |
| `<operation> <bucket>` | client | An object operation of `@putnami/storage`: `put`, `get`, `delete`, `list`, `exists`, `copy` |
| `publish <topic>` | producer | An event publish of `@putnami/events` |

A step that fails ends with status `error`. A step its request stopped, because
the client left or the request passed its timeout, ends with `canceled`.

A framework step uses `span.within(step)`: the step runs on the request's own
context, with the span as its parent, and what it writes there stays. The
context holds one parent at a time, so a step awaits its work; work it starts
without awaiting gets its own span through `span.run()`.

### Outbound calls

Every call a service makes outside itself shows beneath the span that made
it, with the attributes the telemetry protocol pins for Go and TypeScript
alike (`protocols/telemetry`, `span_conventions.go`). The framework records its
own calls: the storage operations, the event publishes, and the HTTP requests
of OAuth, token introspection, client credential exchanges, a client's
transport negotiation and spec drift check, remote storage signature requests,
the GCP metadata server and the local events server. A circuit breaker's health
probe, which outlives the request that opened the breaker, is never traced. A
request another span already stands for records no span of its own, and
carries that span's context: a generated client's call under its
`<operationId> attempt` span, a remote storage object request under its
storage span, whose URL would hold the object key, and an Event Server publish
under its `publish <topic>` span.

Trace your own HTTP calls in one line with `tracedFetch`, which takes the
arguments of `fetch`:

```typescript
import { tracedFetch } from '@putnami/application';

const response = await tracedFetch('https://api.example.com/v1/rates?currency=EUR', {
  headers: { accept: 'application/json' },
});
```

Inside a span, the request records a client span named `GET api.example.com`,
with `http.request.method`, `server.address`, `server.port`,
`http.response.status_code` and `url.full`, the URL you passed without its
credentials, query string or fragment (`https://api.example.com/v1/rates`).
The request carries the span's context in `traceparent` and
`x-putnami-traceparent`, so the service it calls continues the trace. The span
ends when the response headers arrive; a status of 400 or more, or a failure
(`timeout`, `canceled`, `connection`, `_OTHER`), ends it with status `error`
and `error.type`, never the error's own text.

Outside a span, `tracedFetch` is `fetch`: the request goes out unchanged and
nothing is recorded. In an unsampled trace nothing is recorded either, and the
request carries the unsampled flag. The exporter's own pushes run outside any
span, so they are never traced. Call `tracedFetch` where you call another
service; do not replace `globalThis.fetch` with it, or the framework's own
requests would record a span twice.

A call that is not HTTP records its span with `traceSubResource(kind, action,
describe)`, where `describe` returns the span the conventions shape, such as
`storageSpan()` or `publishSpan()`; `checkSubResourceSpan()` and
`spanShapeOf()` check a recorded span against them in a test.

`TelemetryPlugin.sampler` (or `getTraceSampler()`) returns the installed
`TraceSampler`. Its `settings` are its own, without an export directive's,
which `inForce()` applies. Its `update()` changes the settings at runtime, and
they hold until the `telemetry.traces` section changes.

### Export directives

A push response may carry `Putnami-Export-Directive: trace-ratio=1,
trace-parent=decide, log-level=warn, ttl=300`. For `ttl` seconds, at most an
hour, each trace setting the directive carries (`trace-budget`,
`trace-ratio`, `trace-floor`, `trace-parent`) replaces the service's own,
higher or lower; the service applies the higher log level of the directive
and its own, and still emits every `error` record. Putnami Cloud sends the
settings a person set with `putnami cloud telemetry set`. `sampler.settings`
keeps its own values; `sampler.inForce()` returns the ones in force. A `429` with a `Retry-After` delays the next push of
that signal only; log records wait in the sink's queue.

## Auto-Collected HTTP Metrics

The plugin registers a middleware that records the following for every request:

`http.server.request_count` and `http.server.duration`, labeled by method, route pattern and status code, the same as the Go runtime. [Add observability](/docs/how-to/add-observability#http-server-metrics) lists them, with their unit and histogram buckets.

## Custom Metrics

Three metric types are available as standalone functions. They are safe to call anywhere — if telemetry is disabled they are no-ops.

### Counter

A monotonically increasing value.

```typescript
import { incCounter } from '@putnami/application';

incCounter('app.orders.created');
incCounter('app.emails.sent', 3);
```

### Gauge

A point-in-time value that can go up or down.

```typescript
import { setGauge } from '@putnami/application';

setGauge('app.queue.size', pendingJobs.length);
setGauge('app.connections.active', pool.active);
```

### Histogram

A distribution of observed values: count, sum, min, max and a count per bucket, bounded at 0, 5, 10, 25, 50, 75, 100, 250, 500, 750, 1000, 2500, 5000, 7500 and 10000, per second.

```typescript
import { observeHistogram } from '@putnami/application';

const start = Date.now();
await processOrder(order);
observeHistogram('app.order.processing.duration', Date.now() - start);
```

## Wire Format

Each flush POSTs an OTLP/JSON `ExportMetricsServiceRequest` to `<endpoint>/v1/metrics`. Counters become monotonic delta `Sum`s, gauges become `Gauge`s, and histograms become `Histogram`s with count, sum, min, max, their explicit bucket bounds and a count per bucket. A metric with a unit, such as `http.server.duration` in `ms`, carries it. The resource carries `service.name`, optional `service.version`, `putnami.framework: typescript`, and the `service.instance.id` of the process.

```json
{
  "resourceMetrics": [
    {
      "resource": {
        "attributes": [
          { "key": "putnami.framework", "value": { "stringValue": "typescript" } },
          { "key": "service.instance.id", "value": { "stringValue": "5f0c6c2e-8d1a-4f3b-9a7e-2b4d6e8f0a1c" } },
          { "key": "service.name", "value": { "stringValue": "my-service" } }
        ]
      },
      "scopeMetrics": [
        {
          "scope": { "name": "putnami" },
          "metrics": [
            {
              "name": "http.server.request_count",
              "description": "Total HTTP requests",
              "sum": {
                "dataPoints": [
                  {
                    "attributes": [
                      { "key": "http.method", "value": { "stringValue": "GET" } },
                      { "key": "http.route", "value": { "stringValue": "/api/users" } },
                      { "key": "http.status_code", "value": { "intValue": "200" } }
                    ],
                    "startTimeUnixNano": "1738800000000000000",
                    "timeUnixNano": "1738800001000000000",
                    "asInt": "42"
                  }
                ],
                "aggregationTemporality": 1,
                "isMonotonic": true
              }
            }
          ]
        }
      ]
    }
  ]
}
```

This is the canonical envelope defined by the [telemetry protocol](../../../../protocols/telemetry/README.md), byte-identical to what the Go runtime emits for equivalent input.

## Logs

Logs are pushed with the same wire format by an `OtlpLogSink`. When the environment names a collector, `application()` routes the root logger to one in place of its stdout sinks (see [From the environment](#from-the-environment)). To push logs to another collector, add your own sink to the root logger before `start()`; `application()` then attaches none:

```typescript
import { useLogger } from '@putnami/runtime';
import { OtlpLogSink } from '@putnami/application';

const otlp = new OtlpLogSink({ endpoint: 'https://collector:4318', serviceName: 'my-service' });
const remove = useLogger().addSink(otlp);
// on shutdown:
remove();
await otlp.close(); // flushes remaining records to /v1/logs
```

A sink on a logger you build yourself (`new Logger([...])`) receives only that logger's records, and does not stop `application()` from attaching the environment's sink to the root logger.

The sink batches records and POSTs them to `<endpoint>/v1/logs` on a background ticker (10s default) and on `close()`, so the logging path never blocks on the network. A bounded queue drops the oldest records if the collector wedges.

Its resource carries the same service identity as metrics and traces: `OTEL_SERVICE_NAME`, then the `service.name` pair of `OTEL_RESOURCE_ATTRIBUTES`, then its `serviceName` option, then `unknown`, with every other pair of `OTEL_RESOURCE_ATTRIBUTES`. Before each push it asks the registered telemetry token source for its bearer; a static `bearer` option wins. A credential failure drops the batch, and the first credential failure and the first refusal each write one warning to stderr, as for metrics.

## Event records

A package that emits its own events, such as the analytics records of `@putnami/analytics`, pushes them with an `OtlpRecordExporter`: each record is an OTLP log record with its own instrumentation scope, an `eventName`, typed attributes, an optional trace and span, and no body.

```typescript
import { OtlpRecordExporter } from '@putnami/application';

const records = OtlpRecordExporter.fromEnvironment({ scopeName: 'acme.events', scopeVersion: '1' });
records?.emit({ timeUnixNano: '1788343198250000000', eventName: 'acme.signup', attributes: { plan: 'pro', seats: 3 } });
// on shutdown:
await records?.close();
```

`fromEnvironment` answers `undefined` when the environment names no collector or `OTEL_SDK_DISABLED=true`. Records never go through a logger, so the minimum log level of an export directive does not filter them, and their bounded queue (10 000 records by default) is their own: a burst of records cannot evict the service's logs, nor the reverse. The transport is the log sink's: the same resource, the same credential, the same Retry-After. `emit` never touches the network; records are pushed on a background ticker, once a batch of 512 waits, and on `close()`, at most 512 records a request. A batch the collector answers with a 429 that carries a Retry-After goes back to the head of the queue; while that Retry-After holds, nothing is sent. Delivery is at most once, and `onDrop` hears of every record lost: past the bound the oldest records are dropped, a batch the collector refuses otherwise or never answers, or one without a credential, is not retried, and `close(deadlineMs)` (2 s by default) starts no batch past its deadline, whichever push runs it, and drops what is left, with a warning. The one push in flight past the deadline takes at most its credential lookup and the 5-second send timeout; a credential lookup that starts after `close()` is bounded by the deadline. An integer attribute is sent as an `intValue`, another number as a `doubleValue`.

## Lifecycle

| Phase | Behavior |
|---|---|
| `warmup` | Initializes the collector, registers the middleware outermost on every composed HTTP server |
| `start` | Starts the periodic flush timer |
| `stop` | Drains all remaining buckets (including the current second), POSTs a final OTLP/JSON request, clears the timer |

The flush timer is `unref()`'d so it does not keep the process alive. Telemetry failures never affect application behavior.

## Best Practices

1. **Use dot-delimited metric names** — e.g. `app.module.metric` for consistent namespacing.
2. **Keep counter cardinality bounded** — Avoid dynamic segments in metric names. Use route patterns, not resolved paths.
3. **Use histograms for durations, in milliseconds** — They give you count, sum, min, max and percentiles in a single metric.
4. **Set the `app` option** — Makes it easy to filter metrics per service in the backend.
5. **Prefer a token source to a static bearer** — It renews expiring tokens; never hardcode tokens in source code.

## Troubleshooting

### Metrics not appearing in the backend

- Without an explicit plugin, check that `OTEL_EXPORTER_OTLP_ENDPOINT` is set and `OTEL_SDK_DISABLED` is not `true`.
- With an explicit plugin, check that `enabled` is `true` and `endpoint` is set. If the endpoint is missing, the logs show `telemetry is enabled but no endpoint is configured`.
- A `the telemetry collector refused a push` warning means the credential is wrong: on Putnami Cloud, check that `src/activate.ts` calls `register()` from `@putnami/cloud/runtime`.
- A `telemetry could not obtain a credential` warning means the token source failed.
- Check application logs for `telemetry flush every Ns` at startup — if missing, the plugin did not initialize.

### High memory usage

The collector only keeps the current second's bucket plus any unflushed completed buckets. If the flush fails repeatedly, completed buckets accumulate. Ensure the endpoint is reachable.

### Metric names contain resolved paths instead of patterns

The middleware uses `ctx.route` (the matched route pattern). If a request does not match any route, the raw path is used as a fallback. Register routes before the telemetry middleware to ensure patterns are available.
