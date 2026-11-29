# Telemetry credential

This page is for runtime package authors: an application author needs none of
it.

`registerTelemetryTokenSource(source)` installs the process-wide function the
telemetry plugin of `@putnami/application` asks, before each push, for the
bearer of the collector at `endpoint`; `getTelemetryTokenSource()` reads it.
A runtime package registers it (`register()` from `@putnami/cloud/runtime`
does); the source owns its cache. Tests reset it with
`resetTelemetryTokenSourceForTest` from `@putnami/runtime/testing`.
