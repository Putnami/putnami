# ADR 0007 — A generated client is built from the provider's committed contract, never committed

## Decision

A provider commits its contract, `schema/openapi.json`, carrying the
`x-putnami-client` metadata its code declaration emits. That committed document
is the one input a client is generated from: no generator reads the provider's
source, and no generation builds the provider.

A client project commits only its authored files: its `putnami.json`, its
`go.mod` or `package.json` and `tsconfig.json`, and handwritten code and tests.
Its `putnami.json` names the provider's service id, the language and the
generation options in `generatedFrom`, and its own `client-generate` command
writes the generated closure, the Go `client.gen.go` or the TypeScript `src`
directory, from the provider's committed contract. Git holds no generated
client file, and every generated path is ignored. A client that lives inside
the provider's own module is declared in the provider's committed
`clientgen.json`.

A published client carries its generated code, because packaging runs after
`client-generate`. A consumer outside the workspace resolves a client through
its registry or the Go module proxy, never through Git.

## Why

A committed client records the digest of its contract and of every generated
file, so two pull requests that change one API conflict on bytes that
regenerating resolves and that carry no content. Generating from a committed
contract, instead of from provider source, keeps one reader per language and
lets a Go provider serve a TypeScript consumer and the reverse.

## What would reopen it

A consumer that must build a client from a Git checkout without running
Putnami, such as one that fetches Go modules with `GOPROXY=direct`, or a
contract format that can no longer be committed beside its provider.
