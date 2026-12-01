# ADR 0003 — The key holds every Go file the marked tests compile

- **Status**: accepted
- **Date**: 2026-12-01
- **Scope**: `@putnami/cli-repository`, and every project that runs the CLI's
  marked tests
- **Applies**: go/extension [ADR 0017](../../../../go/extension/doc/adr/0017-a-test-run-keys-on-the-identity-of-its-test-binaries.md),
  decision 5

## Context

Since go/extension ADR 0017, a Go test step keys on its project's files, on
the identity of the test binaries it links, and on
`options.test.filePatterns`. A dependency's source that a test compiles at run
time, outside the binaries it links, is keyed only when the project declares
it (decision 5).

This project links only its runner. The runner starts `go test` over the
CLI's packages, which compile 34 modules outside `tooling/cli`, and marked
tests build extensions from source, which compile `go/framework/*`,
`cloud/clients/*` and others. The key held the CLI's tree and a few extension
trees, so a body change in `protocols/agentcontext` replayed a cached verdict
for CLI code that behaved differently.

## Decision

**The project declares every Go file its marked tests compile, and a test
fails when a closure reaches past the declaration.**

1. `filePatterns` holds `go.work` and the `go.mod` and `go.sum` of every
   module it uses, which together choose and verify the workspace's build
   list, the client generation configurations an overlay generator reads, and,
   for each module in the closures, its Go, C and assembly sources, its
   `.syso` objects and the files it embeds: the protocols, the CLI model, the
   extension SDK, and the `go/framework` modules the built extensions import.
2. `keyclosure` lists the closures with the Go toolchain: `go list -deps
   -test ./...` in `tooling/cli`, as the runner's `go test` compiles it, and
   `go list -deps` with `GOWORK=off` over each main package of a module whose
   `go.mod` and command sources the project declares, as its prepare script
   builds it. A module whose prepare script builds through an overlay of
   generated sources (`cloud/extension`, its cloud clients) is listed through
   the overlay its generator writes; the generated files are not read, the
   generator's inputs are. The check names every compiled or embedded file,
   `go.mod`, `go.sum` and `go.work` the declaration does not select. A file
   only a `git:` pattern selects must be one Git lists, tracked or untracked
   and not ignored, as the CLI collects it. A package that does not load
   fails the check: its files are unknown. Paths are compared physically, so a
   checkout reached through a symbolic link is checked as any other.
3. `TestTheKeyHoldsEveryGoFileTheMarkedTestsCompile` fails on any such file.

### Rejected

- **A link-closure identity**: a new `go/extension` step listing the content
  IDs of the CLI's test binaries and of each built command. Content IDs follow
  compiled bytes, so a comment would not re-run the suite, but it adds a
  keyed listing of the CLI's 5,000-test closure to every run, needs the
  flags each marked test builds with, and still needs the set of commands
  declared. It would amend ADR 0017's decision 5 for two projects.
- **Whole module trees**: they hold about 4,700 files to cover about 800
  compiled ones, so a fixture or document edit in a protocol would re-run the
  suite.

## Consequences

- Once a closure's root is declared, the declaration cannot fall behind
  silently: a closure grows only by an edit of a file the key already holds
  (an import in a keyed source, a `go.mod`), so the key moves, the suite
  runs, and the check fails until the project declares what the closure
  reaches.
- The roots come from the declaration: a new marked test that builds an
  extension the project does not declare is not checked. ADR 0001 already
  requires a marked test's reads to be declared, and building an extension
  reads its `go.mod` and command sources; review keeps that rule.
- An edit of a test file in a declared module re-runs the suite: a file the
  tests do not compile costs a run, never a stale verdict.
- Listing the closures costs about 20 s of the suite.

## Invariants

- `TestTheKeyHoldsEveryGoFileTheMarkedTestsCompile` (each project).
- `TestARootIsADeclaredModuleWithADeclaredCommand`,
  `TestMissingNamesWhatTheClosureReachesPastThePatterns`,
  `TestAGitPatternHoldsOnlyAFileGitLists`,
  `TestGitListsUntrackedFilesItDoesNotIgnore`,
  `TestAPrepareScriptThatBuildsWithAnOverlayNamesItsGenerator`,
  `TestAClosureThatDoesNotLoadFails` (`keyclosure`).
