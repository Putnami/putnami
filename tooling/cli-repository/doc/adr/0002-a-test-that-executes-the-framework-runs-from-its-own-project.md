# ADR 0002 — A test that executes the framework runs from its own project

- **Status**: accepted
- **Date**: 2026-12-01
- **Scope**: `@putnami/cli` (`internal/repotest`, the marked end-to-end tests),
  `@putnami/cli-repository`, `@putnami/cli-repository-framework`
- **Amends**: [ADR 0001](0001-the-cli-tests-of-this-repository-run-from-a-dependent.md)

## Context

A cache key is per project and per command. `@putnami/cli-repository` keyed
its tests on the sources of five TypeScript framework packages (`runtime`,
`utils`, `application`, `web`, `client`), because three of its marked tests
build workspaces that link an extension or a package of the framework, and
Bun runs those sources. A one-line edit of a framework library, a comment
included, therefore ran every marked test.

Measured on 2026-12-01 at `94b44e92`, on a 4 vCPU Linux container:

- `./putnamiw test --projects @putnami/cli-repository` took 3 min 3 s of
  wall, of which `TestTheCLITestsThatReadTheRepository` took 167 s.
- `go test -run 'TestTheExtensionCounts$' ./internal/cli/e2e/orchestration/`
  with the marker set took 131 s. Its `web` and `clientgen` cases, the two
  that link the framework, took 3.6 s and 8.8 s.
- The client generation cache test, the third, took 1.1 s.

The measurement of a comment-only edit in `typescript/framework/runtime`
found this test step at 165 to 205 s, the longest of that edit.

## Decision

- A test that executes the TypeScript framework's sources marks itself with
  `repotest.RequireFramework(t)`, which skips it unless
  `PUTNAMI_CLI_REPOSITORY_TESTS=framework`.
- `TestTheExtensionCounts` holds the extension cases that execute no source
  of the framework. `TestTheFrameworkExtensionCounts` holds the others, those
  whose `framework` field is set: `web` and `clientgen`.
- `@putnami/cli-repository-framework` runs the tests that marker selects,
  with the runner both projects share (`markedrun`). Its key holds the whole
  tree of each framework package those tests reach (`application`, `web`,
  `client`, and the libraries they import: `runtime`, `utils`, `migration`,
  `spectest`) and of each extension their workspaces load. The old key read
  the sources of five of them; `migration` and `spectest` were missing.
- `@putnami/cli-repository` declares no input under `typescript/framework/`,
  and `TestThisProjectKeysOnNoFrameworkSource` refuses one.
- `repotest.Reads`, which the helpers that find the repository root call,
  still fails unless `@putnami/cli-repository` runs the test: the new
  project's key holds none of the repository's manifests and decisions.
- Each project declares the proofs of its marked tests from its own
  `_test.go` file, through the `prove` function it passes to the runner: a
  report keeps a proof only when the reporting project's tree declares it.

Which tests execute the framework was established twice. No other marked test
names a framework path, and with a `throw` appended to every source and
entry point of the seven packages, every marked test of
`@putnami/cli-repository` passed but one, which fails the same way on the
unchanged tree in that container, while the `clientgen` case and the client
generation cache test of the new project failed.

## Consequences

- An edit of a framework library runs the new project's test step instead of
  every marked test. In
  `./putnamiw lint,test,build,validate --projects @putnami/cli,@putnami/cli-repository,@putnami/cli-repository-framework --enforce-coverage`
  on the same machine, `/tooling/cli-repository-framework:test~test` took
  34.9 s, compiling its two test packages and preparing the linked extension
  runtimes included, beside the CLI's suite; the marked tests themselves ran
  in 11 s. `/tooling/cli-repository:test~test` took 3.7 min in that run.
- The new project still keys on the framework's sources, not on the
  JavaScript they emit: a comment-only edit still runs it. Keying a Go
  project's test on a TypeScript project's emit manifest would need an
  artifact input across projects that do not depend on each other, which no
  contract offers today.
- A change to the CLI's sources runs both projects, as before for one.
- Neither key holds the Go modules the marked tests compile outside the CLI's
  tree, nor `node_modules`; that gap predates this decision and is tracked on
  its own.
- A marked test that starts executing the framework without the new marker
  keys on nothing that holds it. Review keeps such a test marked, as
  ADR 0001 says for the `repoRoot` globals.
