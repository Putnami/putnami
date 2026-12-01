# ADR 0004 — A run-time closure is declared and checked with keyclosure

- **Status**: accepted
- **Date**: 2026-12-01
- **Scope**: `keyclosure`, and every Go project whose tests compile a module
  at run time outside the binaries they link; the root decision
  `a-run-time-closure-is-declared-and-checked-with-keyclosure` binds them.
  `go.putnami.dev/grpc` is the first to run the check.
- **Extends**: [ADR 0003](0003-the-key-holds-every-go-file-the-marked-tests-compile.md)
- **Applies**: go/extension [ADR 0017](../../../../go/extension/doc/adr/0017-a-test-run-keys-on-the-identity-of-its-test-binaries.md),
  decision 5

## Context

ADR 0003 keys the CLI's marked tests on every Go file they compile and checks
the declaration with `keyclosure`. Other projects have the same gap. The
interop test of `go.putnami.dev/grpc` and the client generation tests of
`go.putnami.dev/api` write a module that replaces `go.putnami.dev/client` with
this repository's source and build it with `GOWORK=off`. The Go template
proof renders projects into a workspace that copies the repository's
`go.work`, and builds and tests them. None of those closures is in the
binaries the projects link, so a body change in `go/framework/client`,
`protocols/clientcontract/connect` or `protocols/architecture` replayed a
cached verdict.

`keyclosure` lists the closure of modules inside the repository, always reads
the workspace's `go.work`, and is imported by a test. A published framework
module cannot require it: it lives in a module of the repository's tooling,
which nothing publishes.

## Decision

**Such a project declares the closure its tests compile at run time, and a
test of it runs `keyclosure` on that closure.** `keyclosure` takes three
additions; its mechanism is ADR 0003's.

1. A root may be an absolute path outside the repository, a project a test
   renders. Its own files are not named; what it compiles inside the
   repository is.
2. `go.work`, `go.work.sum` and the `go.mod` and `go.sum` of every module
   `go.work` uses are named only when a root is listed in workspace mode. A
   root listed with `GOWORK=off` chooses its build list from its own
   `go.mod` and the `go.mod` of the modules it reaches, which are named.
3. With `-linked`, the compiled and embedded files of every package the
   project's own test binaries link are exempt: the identity of those
   binaries keys them (ADR 0017). The `go.mod` and `go.sum` of their modules
   are not: a build with `GOWORK=off` chooses its build list from those
   `go.mod` files, which the identity of a workspace build does not name. A
   `go.sum` beside them is held as well, a superset of what the build
   verifies.
4. `keyclosure/cmd/keyclosure` runs the check from a test of a module that
   cannot require `keyclosure`: `GOWORK=off go run` from this module, with
   the roots as JSON. The command adds its own closure to the roots, since
   the caller compiles it at run time, so the caller declares it too.
5. This project and `@putnami/cli-repository-framework` call `keyclosure` in
   process. Every other project runs the command, so none of their modules
   requires a module of the repository's tooling.

### Rejected

- **A copy of the check in each project**: three listings of the Go
  toolchain's output that drift apart.
- **Requiring `keyclosure` from a published module**: its `go.mod` would name
  a module nothing publishes, and a consumer's build list would hold it.
- **Declaring the linked packages too**: correct, but the declaration then
  repeats what the identity keys, and a comment in a linked package re-runs
  the tests.

## Consequences

- A body change in a module a project's tests compile at run time re-runs
  them, and a closure that grows past the declaration fails the project's
  check, as ADR 0003 describes for the CLI's marked tests.
- A project that runs the command re-runs its tests when `keyclosure` or
  `go.putnami.dev/protocol/workspace` changes.
- A project whose tests stop linking a package its closure reaches fails the
  check until it declares that package.

## Invariants

- `TestARootBuiltWithoutTheWorkspaceReadsNoWorkspaceFile`,
  `TestWhatTheTestBinariesLinkIsExempt`,
  `TestARootOutsideTheRepositoryIsListedFromItsPath` (`keyclosure`).
- `TestTheCommandFailsOnAKeyThatDoesNotHoldTheClosure`
  (`keyclosure/cmd/keyclosure`).
- The key closure test of each project that runs the check:
  `TestTheKeyHoldsTheClientClosureTheInteropTestCompiles` (`go.putnami.dev/grpc`),
  `TestTheKeyHoldsTheClientClosureTheCompileTestsBuild` (`go.putnami.dev/api`),
  `TestTheKeyHoldsEveryGoFileARenderedProjectCompiles` (`@putnami/go-templates-proof`).
