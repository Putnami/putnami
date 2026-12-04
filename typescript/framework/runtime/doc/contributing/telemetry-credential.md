# Telemetry credential

This page is for runtime package authors: an application author needs none of
it.

`registerTelemetryTokenSource(source)` installs the process-wide function the
telemetry plugin of `@putnami/application` asks, before each push, for the
bearer of the collector at `endpoint`; `getTelemetryTokenSource()` reads it.
A runtime package registers it (`register()` from `@putnami/cloud/runtime`
does); the source owns its cache. Tests reset it with
`resetTelemetryTokenSourceForTest` from `@putnami/runtime/testing`.

`registerTelemetryHeaderSource(source)` installs, the same way, the function
asked before each push for headers to add beside the bearer, such as a
platform's workload token; `getTelemetryHeaderSource()` reads it. A header
named `Content-Type` or `Authorization` is ignored, and a failing source adds
no header and drops no batch. A push that carries one of its headers follows
no redirect. `register()` from `@putnami/cloud/runtime`
registers one; tests reset it with `resetTelemetryHeaderSourceForTest`.
