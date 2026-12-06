# The Connect bridge re-enters the endpoint pipeline on a published wire shape

## Decision

The bridge serves each bound api endpoint by calling the endpoint's own built
handler, unchanged, so validation, security, middleware and error responses
match REST by construction. Its URL is `POST /<package>.<Service>/<RPCName>`,
named by the published descriptor's method identity
([ADR a-descriptor-states-the-wire-shape-the-schema-states of proto](../../../proto/doc/adr/a-descriptor-states-the-wire-shape-the-schema-states.md));
only a provider with no descriptor computes it with `clientcontract.RPCName`.
Document-only endpoints, external-authority routes, and client or
bidirectional streams get no URL; a declared server stream is served.

The request is the envelope `{"params": {…}, "query": {…}, "body": {…}}`; a
flat object is refused, and JSON numbers keep their decimal text. With a
descriptor, the bridge also serves `application/proto` and
`application/connect+proto` by walking it, with no generated stub. The JSON
side is the published schema's JSON, not proto3 canonical JSON: a 64-bit
integer is a number, an enum is its published member, a Duration is int64
nanoseconds.

An error is the Connect document `{code, message, details}` with one of the
sixteen specification codes; the first-party facts travel in the typed detail
`putnami.client.v1.FrameworkError` (`code = 1`, `http_status = 2`,
`details_json = 3`, the declared details as verbatim JSON). Two deviations
from the specification are deliberate: a successful unary response is HTTP
200 even when the endpoint declares 201 or 204, and a stream refused before
its response headers keeps its real HTTP status.

## Why

A second handler per operation would drift from REST. Flattening params,
query and body collides on the most common update shape (`PUT /users/{id}`
with a body field `id`), and `float64` decoding corrupts identifiers above
2^53. One value must read the same on `rest-json`, `connect+json` and
`connect+proto`, and a third-party Connect client reads the code and ignores
the detail. Go and TypeScript clients and providers answer to this shape, so
a deployed client depends on it.

## What would reopen it

A Connect specification change that carries the declared status or the
first-party error natively, or a need to interoperate with clients that only
speak canonical proto3 JSON. Either changes what deployed clients decode and
needs a versioned wire.
