# ADR 0013 — The dev server does not regenerate generated clients

- **Status**: accepted
- **Scope**: `@putnami/application` (`putnami-dev`, `src/dev/`), the clients of
  `@putnami/clientgen`
- **Date**: 2026-11-30

## Context

A TypeScript client is a project of its own that names its provider in
`generatedFrom`. It is generated from the provider's committed
`schema/openapi.json` by `putnami client-generate`, which `putnami build`,
`test`, `lint`, `serve` and `package` run first
([clientgen ADR 0007](../../../../../tooling/clientgen-extension/doc/adr/0007-a-generated-client-is-built-not-committed.md):
no project writes into another).

After a change to a provider's endpoint, a `putnami build` refreshes the
committed contract and stops on its drift, and the next one regenerates the
client: 2 builds, 2,580 ms median from the edit to a passing type-check
(`typescript/dx-bench`, iteration `client-add-field`, 5 rounds on `main` at
`5d01a9a4`, 4-vCPU Intel Xeon @ 2.30 GHz). Under `bun dev`, `putnami-dev`
already writes the contract, so one build regenerates the client.

A prototype had `putnami-dev` regenerate, at each contract change, every
TypeScript client whose `generatedFrom` names the provider, which needs an
exception to clientgen ADR 0007. Measured on the same host, 5 rounds, with
`bun dev` running: the consumer type-checked with no build, 5,033 ms median
from the edit against 1 build and 10,689 ms on `main`. Of a 5,102 ms round,
the client files landed about 440 ms after the write (the generate step
115 ms, the emitter 290 ms, of which Biome 206 ms); a cold `tsc --noEmit`
took 3,780 ms and the benchmark's quiet window 506 ms. Agents, which the
agent benchmark measures, build through the CLI and do not run `bun dev`.

## Decision

**`putnami-dev` does not write into another project, and does not regenerate
generated clients.** The Putnami CLI regenerates them (`putnami build`,
`putnami client-generate`). Clientgen ADR 0007 stands unchanged.

The owner's reasons: for now Putnami optimizes for development done by
agents, so a person live-coding under `bun dev` weighs less; and
regenerating clients is what the Putnami CLI does, which is a reason to
install it.

## Consequences

- Under `bun dev`, a consumer of a changed provider type-checks after one
  `putnami build`, which regenerates its client from the contract the dev
  server wrote. Until then the dev server serves the previous client.
- The time a regeneration costs is cut in the generator, which serves the CLI
  path, not by a second writer.

## Alternatives rejected

- **`putnami-dev` regenerates the clients of its contract** (the prototype
  above): a dev-time exception to a single-writer rule, for a workflow agents
  do not use.
- **Infer the client's types from the provider's routes**: left out of the DX
  follow-up epic.
