# ADR 0002 — A server runtime generates the accepted-input check

- **Status**: accepted
- **Scope**: `@putnami/utils` (`typescript/framework/utils`)

## Context

`compileAcceptedInput` builds, once per schema, the check that answers the data
of a valid input; `validateSchema` uses it from the second validation of a
schema object, and each endpoint uses it for its params, query and body. An
input the check rejects goes to the interpreter, which reports the errors
([ADR 0001](0001-one-schema-vocabulary-browser-safe-by-construction.md)).

The check was a tree of closures. Its code is shared by every field of every
schema, so each field name is read from a variable, and the engine caches no
property access. On the bench route `POST /tasks/check` (1,000 items of
`{ title: String, done: Optional(Boolean) }`, Bun 1.4.5, Apple M-series), the
900 valid items cost 51 ns each in `validateSchema`. A function written for
the schema, with its field names in its code, costs 14 ns.

## Decision

- **On a server runtime, the check is generated.** When `process.versions.node`
  exists (Bun, Node.js and Deno set it) and a first `new Function` runs, the
  check is one function generated from the schema. It reproduces the closure
  tree step by step: the same presence, default, coercion, base type and
  constraint checks, in the same order, and the same data.
- **Only field names enter the code**, as JSON string literals. A default and a
  constraint are values the function reads from constants: no schema value is
  ever written in the code.
- **Elsewhere, the closure tree stays.** A browser never tries, so its content
  security policy reports nothing. A runtime that refuses `new Function` (a
  Cloudflare worker) gets the closure tree.
- **Rejections stay with the interpreter.** The generated check answers
  `undefined` for an input it does not accept, as the closure tree does.
- The parity suite runs both forms against the interpreter.

## Rejected alternatives

- **A faster closure tree.** Any closure code shared by fields reads the field
  name from a variable: the cost this decision removes.
- **A generated validator with errors.** ADR 0001 rejects it: the error path is
  cold, and a second error writer can drift.
- **Generate at build time only.** The build-time validators cover the
  endpoints of a bundled build, not a schema an application validates itself.

## Consequences

- A change to the closure tree needs the same change in the generator; the
  parity suite fails until both agree.
- The first compile of a schema costs a `new Function` call, at its second
  validation or when its endpoint is built.
