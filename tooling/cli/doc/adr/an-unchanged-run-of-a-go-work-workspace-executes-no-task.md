# What an unchanged run of a go.work workspace executes

## Context

A large Go workspace runs `lint,test,build,validate --all`: 1,722 tasks
over 142 projects, Go modules whose framework requirements resolve
through `go.work` replace directives, generated Go clients nested in the
workloads that serve them, and native Config members that `@putnami/cloud`
validates. Measured on a 4 vCPU Linux container, signed out, remote cache
off, after `putnami install`, three runs in a row of the unchanged tree:

| Run | Wall | Tasks executed |
|---|---|---|
| 1, cold | 2,324 s | every task |
| 2 | 102 s | 108 |
| 3 | 58 s | 78 |

The tasks the second run executes fall in four classes:

| Class | Tasks | Cause |
|---|---|---|
| A | 72 `build~@putnami/go~tidy-check`, every run | Module-mode `go mod tidy -diff` cannot resolve the module graph: go.mod files require framework versions the module origin does not serve, which only `go.work` pins, and workspace modules without a module-local replace. The check skips, and a skip is never recorded |
| B1 | 28 `validate~@putnami/cloud~cloud-config-member`, after a cold run | The key reads `.gen/config-schema.json` and the merged values `build` writes. `reads: ["gen"]` alone orders a reader that derives from no writer before the writers, so the cold run keyed the member before `build~generate` wrote the schema |
| B2 | `lint~golangci-lint-check-only` and `lint~staticcheck-check-only` of a workload, after a cold run | The key's `**/*.go` reaches the generated client of the Go module nested in the workload, which `client-generate` of that nested project writes with no edge to the workload's tasks |
| C | `cloud-image-layers`, `breaking-marker`, `feature-coverage-ratchet`, and two tasks of the workspace's own extension | Uncached by declaration |

Classes B1 and B2 are order-dependent keys: the run after a cold run, or
after any change, executes the task once more, and the run after it is
served.

```mermaid
flowchart LR
  subgraph cold["run 1"]
    v1["validate reads .gen: absent"] --> g1["build~generate writes .gen/config-schema.json"]
  end
  subgraph next["run 2"]
    v2["validate reads .gen: present<br/>key moved, executes"]
  end
  cold --> next
```

## Decision

**B1: Config validation waits for the build that writes what its key reads.**
`@putnami/cloud`'s `validate` declares `dependsOn: ["build~generate",
"build~describe"]`, as `publish` already does: `generate` stages
`.gen/config-schema.json` and `describe` commits `schema/config.json`. The
Config member step then derives from the writers, so it runs after them and
after the other `build` steps through order-only edges, and its key reads
the bytes the run leaves. A
`validate` alone plans `build` for the projects it validates: the schema it
validates is the one the tree builds, not one an earlier run left.

**B2 is closed by [a project pattern stops at the roots of nested
projects](a-project-pattern-stops-at-nested-project-roots.md).** The
CLI stops every project and closure pattern at the root of a project nested
in the project it reads, and the Go code generator and config extraction
stop at a nested `go.mod`, so neither path below reaches the client module
nested in a workload. A check holds it: a `go.work` workspace whose
workload nests a project generating its Go client into the workload's
module runs the workload alone, so the workload's generate, compile and tidy
check key before the client exists, then runs the whole workspace, which
generates the client and serves those three tasks, then runs it again
unchanged and executes no task
(`TestAGoWorkWorkspaceWithANestedClientRunTwiceExecutesNoTask`). What this section measured before that change: a
selector that lists a Go module's own sources, less the modules nested below
it, was built and measured, then withdrawn: it does not keep a write into a
nested module out of the enclosing project's keys. Two paths still reached
the nested module:

- every `closure` input covers the seed project itself, and its `**/*.go`
  reaches the nested module, so the lints and the tidy check still read it;
- compile folds generate's key, and generate keeps `**/*.go`, because the
  code generator and the config extraction walk into a nested module.

Keeping the nested module out needs the CLI's closure roots to leave out a
nested workspace project that is no member of the closure, and the code
generator and config extraction to stop at a nested `go.mod`: a change to
every extension's closure inputs, and one that may move what generate
writes. Both are left to their own change.

```mermaid
flowchart TD
  w["workload/ (module A)"] --> c["closure input of A's lints and tidy check:<br/>A's **/*.go, nested module included"]
  w --> g["generate of A: **/*.go, nested module included"]
  n["clients/go/ (module B), written by B's client-generate"] --> c
  n --> g
  g --> k["compile of A folds generate's key"]
```

**A: a tidy check records a skip only when its key explains it.** The
check classifies the failure of `go mod tidy -diff`:

- every failed lookup is a 404 or 410 answer of an http(s) proxy for a
  module that `go.work` uses or replaces: the workspace's build takes that
  module from `go.work`, which the key holds, as a workspace that replaces
  the framework placeholders its `go.mod` files require does. The check
  skips with its warning, and the skip is recorded;
- any other failure is no verdict of the key, and the check skips with its
  warning and marks the result `host-unsupported`, which is never recorded:
  a refused, unauthorized or failed lookup; a `file://` proxy, whose missing
  file says nothing of the version when the proxy is not mounted; and an
  absent version of a module `go.work` does not provide, which a later
  publication of the version, or another host's module cache that already
  holds it, would resolve under the same key.

The task declares `cache.deterministic`, and its key gains what tidy reads
besides the module files: the module's Go sources, its tests included, the
Go sources, `go.mod` and `go.sum` of its dependency closure, and the go
command's lookup variables (`GOPRIVATE`, `GONOPROXY`, `GONOSUMDB`,
`GOSUMDB`, `GOINSECURE`, `GOAUTH`, `GOFLAGS`). The workspace's
`registries` and `GO_REGISTRY_URL`, which every key leaves out on purpose,
route the lookups but are not in the key: a recorded skip names only modules
whose version the workspace's build takes from `go.work`, and a routing change
that reaches a proxy serving such a version leaves the recorded skip standing
until an input moves (What would reopen it). A recorded skip, like a recorded
success, moves when an import changes. `build` waits for the client
generation of the project's dependencies, as `lint` and `test` do, so a
client a closure project generates is written before the check keys it. A
client nested in a module of the checked project is not ordered before it,
and needs no edge: the check's patterns stop at the nested project's root,
so the client's generation moves no key of the check (B2).

The CLI records a skipped result of a deterministic task only when it is not
`host-unsupported`. That is CLI contract 37, `RecordedSkipContract`. A task
declares that it relies on it with `cache.recordsSkips`, which raises a floor:
a reader below it already records the skip of a deterministic task that
started, whatever its error, so it would record the transient skip and serve
it until the check's inputs move. A deterministic task that does not declare
it, such as the Go build's describe and compile steps, keeps its stamp, so a
`@putnami/go` published before this change still loads under this CLI. The
tidy check declares it, so `@putnami/go` is stamped 37 and refuses to load
under an older CLI: a workspace that moves its `@putnami/go` pin past this
change moves its CLI pin with it. The
machine process holds no answer whose run executed a skip that is not
recorded.

What a recorded skip can still miss: the proxy starting to serve a version
of a module `go.work` provides, which it answered as absent. The skip then
stands, with its warning, until an input of the check moves; the workspace's
build takes the module from `go.work`, not that version. In the measured
workspace such versions are `v0.0.1` placeholders no proxy serves and
framework pseudo-versions the origin no longer serves. A run that executes
the check answers as before: a skip stays a skip, a diff still fails. Only
whether a skip is recorded changes.

```mermaid
flowchart TD
  t["go mod tidy -diff"] -->|exit 0| ok["OK: recorded"]
  t -->|diff| failed["FAILED: recorded as a failure"]
  t -->|"lookup failed"| c{"every failure: a proxy<br/>404/410 for a module<br/>go.work provides?"}
  c -->|yes| skip["SKIP + warning: recorded"]
  c -->|no| transient["SKIP + warning, host-unsupported:<br/>never recorded"]
```

**C stays uncached, each for its stated reason.** `cloud-image-layers`
resolves upstream image tags such as `oven/bun:{version}-slim` to a digest
at run time and records the digest only as provenance: the bytes follow
what the registry serves under the tag, which no key names, so a recorded
layer could be stale. The two tasks of the workspace's own extension are
uncached for its own reasons, which no framework change reaches. The two
`@putnami/sdd` checks read Git history,
which no key names; keying them on the change history fact is another
change.

## Measured

The same container and workspace tree, with the CLI, `@putnami/go` and
`@putnami/cloud` of this change loaded from source, three runs in a row of
`lint,test,build,validate --all`: the first runs every task whose key moved
(850 s), and the second and third execute 10 tasks each, in 48 s, against
108 tasks and 102 s before. The 28 Config members and the workload lints
are served from the run after the first. That measurement ran with the
withdrawn source selector of B2 and before the tidy check required a
`go.work`-provided module: every absent module it met is one the workspace's
`go.work` replaces, so the recorded skips stay; the workload lints of B2 ran
again after a cold run whenever the run ordered them before the nested
client's generation, until project patterns stopped at nested project roots.
What still executed then:

| Tasks | Why |
|---|---|
| 5 `build~@putnami/go~tidy-check` | The module has no local replace for a workspace module, so tidy asks the module origin, and this container's network refuses the workspace's private modules with 403: the skip is marked `host-unsupported` and not recorded. `putnami projects sync` in the workspace adds those replaces; an origin that answers absent would also let the skip be recorded |
| The workload lints, compile, generate and tidy check of B2, after a cold run | Order-dependent, as above. Closed since project patterns stop at the nested client's root: the check above executes none of them |
| `cloud-image-layers` and the two tasks of the workspace's own extension | Uncached by declaration, as above |
| `breaking-marker`, `feature-coverage-ratchet` | Uncached by declaration; keying them on the change history is another change |

## Rejected

- **Ordering every key reader after each planned writer of a path its key
  reads, in the CLI.** The planner's write-resource rule deliberately orders
  a reader that derives from no writer before the writers, and a key's
  regions are directory-wide: `**/*.go` reaches the whole project, so every
  lint would wait for every writer of the project, and the new edges would
  close cycles with the serialize edges. The relation belongs to the task
  that reads a generated file, as `publish` already declares it.
- **A tidy check that resolves through the `go.work` pins, as `deps edit`
  does.** It gives a verdict, recorded like any success. Measured on 13 of
  the workspace's 100 Go modules, sampled every eighth: 5 pass, and 8 would
  fail with a diff, the requirements the pins raise. A workspace in that
  state would turn red until its go.mod files are realigned.
- **Recording every skip of the tidy check.** A connection reset would then
  stand until `go.mod` changes.
- **A selector of the module's own sources for the Go tasks that compile,
  lint or check it.** Measured on the same workspace: after a write
  into a nested module nothing imports, the workload's lints, compile and
  tidy check still re-key, through the closure input and generate's key.

## What would reopen it

A proxy that serves a version of a module `go.work` provides that it once
answered as absent, or that answers absent to a request without a
credential it would answer with one; a module cache that holds a version the
proxy answers as absent, which tidy would resolve on a host that has it; or a
change of `registries` or `GO_REGISTRY_URL` that routes the lookups to a proxy
that serves the version: a recorded skip then stands until an input of the
check moves.
