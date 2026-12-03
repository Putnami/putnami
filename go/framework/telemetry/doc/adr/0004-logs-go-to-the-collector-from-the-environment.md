# ADR 0004 — Logs go to the collector when the environment names one

- **Status**: accepted
- **Scope**: `go.putnami.dev/telemetry` (`FromEnvironment`, `NewOTLPLogSink`),
  with `RouteDefault` in `go.putnami.dev/logger`

## Context

[ADR 0003](0003-telemetry-is-on-by-default-from-the-environment.md) turns on
metrics and traces from `OTEL_EXPORTER_OTLP_ENDPOINT`, but logs stay opt-in:
a service exports them only when its main package builds a logger around
`NewOTLPLogSink`. Every other service writes its logs to stdout, which the
platform must then collect on its own path, outside the collector.

The default logger cannot change sinks after loggers were derived from it:
`Named` and `With` copy the sink slice, so a sink added later reaches only
loggers derived afterwards.

## Decision

1. **The default logger routes to the collector.** When the application the
   plugin `FromEnvironment` returns serves starts, the default logger, and every logger
   derived from it before or after, writes to an OTLP log sink instead of
   stdout. `logger.RouteDefault` holds that route: the default logger writes
   through one indirection, so a route reaches loggers derived earlier.
2. **Some records stay on stdout.** A record that carries the `putnami.ready`
   readiness marker also reaches stdout, because `putnami serve` reads it
   there. A record written before the exporter starts or after it stops, such
   as a final fatal error, reaches stdout because no route holds then.
3. **The exporter never logs to itself.** Its own diagnostics, such as a
   dropped batch, go as JSON lines to stderr. A batch the collector refuses
   or never answers is dropped: nothing falls back to stdout and nothing is
   retried, as `telemetry/otlp-push-contract` accepts.
4. **Stopping flushes.** The plugin takes the route in its start phase and
   gives it up in its stop, which the application runs after a failed start
   too; an application that fails to configure, or only validates, describes
   or migrates, never takes it, so its fatal error reaches stdout.
   Applications in one process share the route, and the last to stop restores
   stdout, then flushes and closes the sink.
5. **One identity.** The log resource carries the identity of the providers
   `FromEnvironment` builds: `OTEL_SERVICE_NAME`, `OTEL_RESOURCE_ATTRIBUTES`
   and the process `service.instance.id`.

## Rejected alternatives

- **Write to both stdout and the collector.** The platform would collect
  every record twice, once outside the collector.
- **Fall back to stdout when a batch fails.** The collector's contract drops a
  failed batch; a fallback would reopen the path the collector replaces.
- **Replace the default logger.** Loggers derived before the swap would keep
  writing to stdout.

## Consequences

- Every Go workload that imports `go.putnami.dev/cloud/runtime/activate`
  exports its logs to the collector once its framework version carries this
  change, and writes only its readiness records, and what precedes or follows
  the exporter, to stdout.
- A test that sets `OTEL_EXPORTER_OTLP_ENDPOINT` and starts an application
  with the default plugin sees its default-logger records leave stdout.
