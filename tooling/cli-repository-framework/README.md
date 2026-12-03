# @putnami/cli-repository-framework

The CLI's tests that execute the TypeScript framework's sources: the extension
cases and the client generation whose workspaces link an extension of the
framework (`@putnami/application`, `@putnami/web`) or a package of it
(`@putnami/client`), which Bun runs with the libraries they import
(`@putnami/runtime`, `@putnami/utils`, `@putnami/migration`,
`@putnami/spectest`).

## Why this is a separate project

These tests read this repository like the others
[`@putnami/cli-repository`](../cli-repository/README.md) runs, and they also
execute the framework's sources, so their key holds those sources. In
`@putnami/cli-repository`, that key made a one-line edit of a framework
library, a comment included, run every test that reads this repository: 167 s
of tests on a 4 vCPU machine, 131 s of them in extension cases that execute no
framework source. Here, such an edit runs these tests alone: 11 s of tests, a
35 s step with the compilation of their packages
([ADR 0002](../cli-repository/doc/adr/0002-a-test-that-executes-the-framework-runs-from-its-own-project.md)).

A test of this project marks itself with `repotest.RequireFramework(t)` as its
first statement, where a test of `@putnami/cli-repository` calls
`repotest.Require(t)`. Both projects run their marked tests with the same
runner, `go.putnami.dev/tooling/cli/repository/markedrun`.

The key holds the whole tree of each framework package these tests reach, and
of each extension their workspaces load: a file they do not read costs a
rerun, never a stale verdict.

It also holds every Go file the marked tests compile outside the runner this
project links: the CLI's closure with its tests, and the closure of each
extension they build from source, with `go.work` and every `go.mod` and
`go.sum` it uses. `TestTheKeyHoldsEveryGoFileTheMarkedTestsCompile` lists
those closures with `keyclosure` and fails on a file the key does not hold
([ADR 0003](../cli-repository/doc/adr/0003-the-key-holds-every-go-file-the-marked-tests-compile.md)).

## The tests it runs

`TestTheInventoryListsEveryMarkedTest` keeps this list equal to the marked
tests.

<!-- marked-tests:start -->
- `internal/cli/e2e/clientgencache.TestACachedTypeScriptClientGenerationRestoresTheTreeItsExecutionWrote`
- `internal/cli/e2e/orchestration.TestTheFrameworkExtensionCounts`
- `internal/commands/agentctx.TestTheWebAppTaskPackOfTheFrameworkFitsItsBound`
<!-- marked-tests:end -->
