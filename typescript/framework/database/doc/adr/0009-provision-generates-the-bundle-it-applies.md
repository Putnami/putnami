# ADR 0009 — `provision()` generates the bundle it applies

- **Status**: proposed
- **Scope**: `@putnami/database` (`typescript/framework/database`) and the test
  generation of `@putnami/application` (`src/testing/test-generate.ts`);
  amends the first consequence of
  [ADR 0004](0004-provision-applies-the-project-migration-bundle.md).

## Context

ADR 0004 made `provision()` apply the migration bundle the build writes under
`.gen/migration-bundle/`, and left a suite needing `putnami build` once, and
again after a migration changes. `putnami test` runs the generate step before
the tests, so a CLI user never sees that step. A project run with Bun alone
does: on a fresh clone, `.gen` is ignored by Git, `bun test` finds no bundle,
and the suite fails on a missing table after a warning. `createTestApp`
already generates the outputs its plugins read, in process, on a stamp under
`.gen` that a run where nothing changed checks with one `stat` per file.

## Decision

1. Outside a Putnami CLI task, `provision()` runs the project's generate step
   through `ensureGeneratedForTest`, with the same stamp, lock and CLI rule as
   `createTestApp`, before it reads the bundle, and before it derives a
   binding from `DATABASE_URL`, whose datasources the bundle may declare. It
   does so only when it would apply the project's own bundle: no `sources`
   passed and a binding that applies migrations.
2. The bundle is an optional output: a project without migrations writes
   none, and its absence alone does not make the step stale.
3. The stamp records each caller's inputs. A run refreshes every recorded
   entry, and a caller not recorded yet is fresh when a recorded run covered
   its inputs: a suite that calls `createTestApp` and `provision()` generates
   once per change.
4. A failed generate step is a warning that names `bun run putnami-generate`;
   `provision()` then applies the bundle on disk, if any, as before.

## Consequences

- `bun test` alone migrates the test databases of a fresh clone. Under
  `putnami test` nothing changes: the CLI generated before the tests.
- Like `bun run putnami-generate`, the step a test run starts writes the
  committed `infra/requirements.json` and route inventory the build writes,
  with the same bytes.
- A run where nothing changed pays one fingerprint walk of the project's
  sources and, once per process, the import of the test helpers.
