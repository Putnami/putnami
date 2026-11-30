# ADR 0010 — A Standard Schema validator publishes the JSON Schema it declares

- **Status**: accepted
- **Scope**: `@putnami/application` (`api/route/`, `openapi/`), `@putnami/utils`
  (`shared/schema/`)

## Context

`.params()`, `.query()`, `.body()` and `.returns()` accept a Standard Schema
validator (Zod, Valibot, …) beside the native schemas. The Standard
Schema interface validates a value and carries the validator's types, but
not its shape: the OpenAPI document and the first-party client contract
need a JSON Schema for each declared input and output, and the client
generator types the operation from it.

The dependency on `@standard-schema/spec` is types only, and the framework
imports no validator library: an application loads Zod or Valibot only when
its own code imports it. The framework's own Standard Schema modules load
with the package; the request path of an endpoint that declares no
validator runs nothing new.

## Options

1. **A vendor converter per library**, such as `zod`'s `toJSONSchema` or
   `@valibot/to-json-schema`, chosen by the validator's `vendor`. The
   framework would depend on, or dynamically import, one converter per
   library, follow each converter's options and versions, and still have no
   answer for a library it does not list.
2. **The Standard JSON Schema interface** (`~standard.jsonSchema`, from the
   same `@standard-schema/spec` package). The validator converts itself:
   `jsonSchema.input({ target })` for an input, `jsonSchema.output(...)` for
   a response. Zod 4 implements it on every schema; Valibot through
   `toStandardJsonSchema()` of `@valibot/to-json-schema`.

## Decision

Option 2. Where the document is built, at build time and when the
`openapi()` plugin builds its document at startup, the framework reads
`~standard.jsonSchema.input` for params, query and body, and `output` for returns, with the target `openapi-3.0` the
document is written in, and `draft-07` when the library refuses that
target. The result is normalized into the closed schema subset the
first-party contract reads (`const` to a one-value `enum`, a null branch to
`nullable`, local `$defs` inlined). A generated client decodes a union to
exactly one branch, so an `anyOf` is published as `oneOf` only when its
branches are provably disjoint. In a first-party document, a keyword or an
overlapping union the contract cannot represent fails publication with the
route and the keyword named; a document without a client contract keeps the
keywords OpenAPI 3.0 defines. A validator that does not implement the
interface fails publication in both. The conversion never runs on the
request path.

## Consequences

- The framework carries no converter and no vendor list: a library that
  implements the interface works unchanged, and its conversion stays its
  own.
- A Valibot schema is wrapped once with `toStandardJsonSchema()` before it
  reaches the endpoint; the documentation says so.
- Params and query keep one parameter per property: their JSON Schema must
  be an object with named properties.
- 2026-11-30: `@putnami/utils` no longer depends on `@standard-schema/spec`.
  It carries its own copy of the Standard Schema and Standard JSON Schema
  interfaces, as
  [`framework-packages-carry-no-third-party-runtime-dependency`](../../../../../decisions/framework-packages-carry-no-third-party-runtime-dependency.json)
  requires. The interfaces, and this decision, are unchanged.
