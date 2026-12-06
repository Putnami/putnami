# A raw octet payload is declared with its media type and byte bound, never inferred

## Decision

A buffered raw octet payload is declared with two facts, and the declaration is
the whole contract: its media type and a mandatory byte bound,
`api.Binary(mediaType, maxBytes)` in Go and `Binary({ mediaType, maxBytes })`
in TypeScript. `application/json` and every `+json` suffix are refused at
declaration, and a contract that declares `format: binary` without a bound is
refused, never defaulted.

The contract publishes the media type with `{"type": "string", "format":
"binary"}` and the bound as `x-putnami-max-bytes` on the same media type
object. `format: binary` is legal only as the root schema of a non-JSON media
type; anywhere a JSON document reaches, generation fails naming the operation
and the member. `format: byte` stays base64 inside JSON everywhere.

Both ends enforce the bound before the whole payload exists, and the two
refusals are declared errors of the operation, `http.payload_too_large` and
`http.unsupported_media_type`. Connect is not advertised for such an
operation, and a stream carries no octet payload. Unbuffered bodies with a
sender-chosen media type are
[ADR streamed-octets-carry-their-own-media-type](streamed-octets-carry-their-own-media-type.md).

## Why

Base64 in a JSON string is a third larger and unbounded, so a provider would
buffer whatever a peer sends before it could refuse it. OpenAPI gives
`format: binary` no meaning inside a JSON document and has no keyword for a
byte bound, so the Go and TypeScript generators and runtimes need one
published encoding they all read, or they disagree.

## What would reopen it

A JSON Schema or OpenAPI keyword that carries a byte bound, or a Connect
framing for raw octets. Either changes what published contracts carry, so
readers of `x-putnami-max-bytes` keep being served during the change.
