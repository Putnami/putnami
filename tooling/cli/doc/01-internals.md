# Internals

For contributors to `tooling/cli`. User behavior lives in the published pages under `tooling/doc`. Contracts live in `tooling/cli/specs`, in `tooling/cli/features`, and in the protocols (`protocols/cli/doc`, `protocols/extension/doc`, `protocols/cache`, `protocols/runner`, `protocols/collaboration`). The command and flag catalog is generated: `putnami help`, `tooling/cli/command-surface.json`. Why a one-way door was chosen is in [`adr/`](adr/). This page records the shape of the code and the mechanics a test or a spec will not tell you.

## Two modules

- `go.putnami.dev/tooling/cli` (`tooling/cli/`) is the orchestrator.
- `go.putnami.dev/cli/model` (`tooling/cli-model/`) is the data model: `workspace`, `extension` and `jobs`, holding type declarations and pure methods. Its `go.mod` requires only `go.putnami.dev/protocol/*`, so it cannot import the CLI. Anything with an effect stays in `tooling/cli`, which imports the model packages directly; the origin packages declare no alias of a model name, which `internal/cli/model_alias_free_test.go` holds. See the [model README](../../cli-model/README.md).

`tooling/cli` is not dependency-free. Besides the in-repo `go.putnami.dev/protocol/*` modules and the model, `go.mod` requires `go.putnami.dev/sdk/extension` (`tooling/extension-sdk`), `golang.org/x/sys` and `golang.org/x/mod`. There is no CLI framework: arguments are parsed in `internal/cli/args.go`.

## Boot sequence

1. `cmd/putnami/main.go` creates a context that SIGINT and SIGTERM cancel, then calls `internal/cli`'s `App.Run`.
2. `App.Run` finds the workspace root by walking up to the nearest `putnami.workspace.json` (`workspace.FindRoot`).
3. If the lock pins a CLI, or declares the workspace its own source (`cli.source: "workspace"`), `launch.Relaunch` re-executes into the pinned binary or refuses to run any other. The pin and source commands are exempt, so a broken pin stays repairable.
4. It loads configuration, parses and routes the arguments. A structured command (`projects`, `cache`, `sessions`, `version` and so on) is served by its vertical.
5. A job command discovers the extensions, then calls `engine.Engine.Run`, the single run lifecycle: select projects, plan, schedule, finalize the session.

Extensions never load into the CLI. It reads each `putnami.extension.json` and starts job and command code as subprocesses, which receive a context file through `--putnamiContext` and answer in JSONL events, so a crashing job cannot take the CLI down. The wire format is in `protocols/extension/doc` and `protocols/job`.

## Package layout

`internal/` holds the engine and its support packages. The principal ones:

| Package | Role |
|---------|------|
| `cli` | Argument parsing, routing, help, and the structural ratchet tests |
| `commands/*` | One vertical per command surface: `agentctx`, `cachecmd`, `ci`, `completion`, `configcmd`, `doctor`, `extensions`, `lifecycle`, `migrate`, `sessions`, `treecmd`, `versioncmd` |
| `engine` | `Engine.Run`; watch runs go through it too (`watch.go`) |
| `jobs/*` | `planner`, `scheduler`, `cachekey`, `remotecache`, `toolchain`, `publication` and the other job packages |
| `store` | Local content-addressed store, leases, GC |
| `machineproc` | The machine process, below |
| `extension`, `workspace`, `lockfile`, `hooks`, `output`, `watch` | Discovery and install, workspace loading, lock I/O, hooks, renderers, watch iterations |

`internal/commands` is a container with no logic of its own (`doc.go`). A vertical may import `shared`, `sharedtest` (test helpers, kept apart so `testing` never links into the binary), the model and support packages, but not a sibling vertical except through the written exceptions in `internal/cli/vertical_isolation_ratchet_test.go`.

The count of packages under `internal/` is a ceiling, `internalPackageCountCeiling` in `internal/cli/core_isolation_ratchets_test.go`, whose comment states when a package may be added. Read the ratchet tests of `internal/cli` before adding a package or an import across a boundary.

## Mechanics

- **Planning.** Edges in `ScheduledJob.DependsOn` are functional. `SerializeAfter` edges (`planner_resources.go`) only order tasks that access one resource, and never enter a cache key. A reader of a project's `sources` runs after the tasks that write `source-fixes`, so one run checks the tree the fixers leave. Identical work across commands is grouped into shared executions (`plan_shared.go`): the first member by key leads, the others adopt its result. If the ordering cannot be scheduled the plan drops the sharing and warns `plan.shared_executions_dropped`.
- **Cache store.** An entry is addressed by `sha256(domain, format, key)` (`store/task_entry.go`), so a new entry format needs no migration. Publication is atomic and first-writer-wins. A computing session holds a lease per key, and `CoalescingFloor` (200 ms) lets cheap work skip it. Garbage collection takes the store's exclusive lock in sections of about 200 ms. A task that writes outputs locks, in this order, its command-output directory, its project, then the workspace (`scheduler/task_output_lock.go`).
- **Remote cache.** `remotecache.LoadRemoteCache` loads the provider and starts it on the first request that needs it. Blobs move through an exchange directory (`cache-provider-exchange-*`) that the session owns through `owner.lock` and that later sessions sweep once it is stale. The RPC is in `protocols/cache`.
- **Machine process.** `machineproc` keeps one supervisor per machine and user and one worker per CLI executable and worktree. A worker runs the same engine code as a run in its own process, and any doubt, refusal or failure makes the command run in its own process. A worker can answer a repeated request from memory, using the file index and a change journal. It then recomputes only the tasks a change reaches, at most `maxChangedPaths` (256) paths (`scheduler/held_partial.go`), and settles a run in the background (`settle_unix.go`). A run whose only writes in the worktree are rewrites, by its first plan before it keyed anything, of build stamps that already stood and that Git does not track is still held (`scheduler/held_stamps.go`). It reuses the held plan when no changed path can move it ([ADR](adr/a-warm-change-reuses-the-held-plan-when-no-changed-path-reaches-it.md)); a directory a run itself removes and writes again, such as a TypeScript `dist`, is a change of that run alone. Without the machine process, a run keeps its keys and their context in `.putnami/kept-keys/` and the next run of the same plan keys only what the moved paths reach ([ADR](adr/a-run-without-the-machine-process-keys-only-what-changed.md)). The package comments hold the invariants, and [the ADR](adr/an-unreachable-machine-supervisor-stops.md) covers the supervisor lifetime.
- **Watch.** A watch iteration is a replan through `Engine.Run`, bound in `engine/watch.go`. Watch adds change detection and the serve lifecycle, and arms on the first `ready` event of an iteration.
- **Process teardown.** A non-interactive job runs as the root of its own process group (a Job Object on Windows), and `extension-sdk/proctree` stops the tree. An interactive job gets `abort.InteractiveStopBudget` to exit on its own before the CLI's shutdown timeout in `main.go` applies.
- **Collaboration.** `internal/collaboration` has one routing function, which both the command line and the host RPC `collaboration.call` (`internal/hostrpc`) reach.
- **Agent artifacts.** `internal/agentartifacts` stages every file next to its target, renames them into place, and records ownership last. A collision aborts before anything is written.
- **Workspace probe.** The merged probe answer is stored in `.putnami/workspace-index.json`. The dependency graph sorts projects with Kahn's algorithm over sorted queues, so the order is deterministic.

## Building the CLI from source

`./putnamiw` builds the CLI from this checkout and runs it. It keys the build on the content of `go.work`, `go.work.sum`, `tooling`, `protocols` and `go` (`git ls-tree` plus the dirty overlay). The result is published first-writer-wins at `$PUTNAMI_HOME/artifacts/cli-source/<key>/putnami`, shared by every worktree, and `.putnami/bin/putnami` links to it. It exports `PUTNAMI_FROM_SOURCE` (the workspace root) and `PUTNAMI_FROM_SOURCE_KEY` (the build key), which are the proof the launcher checks in a source workspace (`internal/launch`).

`putnami build tooling/cli` installs the binary as `.putnami/bin/putnami-go-dev` (`install` in `tooling/cli/putnami.json`). An installed binary is named `putnami-<variant>-<version-or-channel>`. On Windows `putnami upgrade` and `putnami cli use` rename the running `putnami.exe` aside under `.putnami-switch.lock` and delete it once it no longer runs.

## Exit codes and errors

The exit taxonomy is `protocols/cli/exit.go`, shared with the extension SDK. Errors wrap with `%w` and are classified into those codes at the top level. The result envelope is in `protocols/cli/doc/02-result-v2.md`.

## Tests

Tests sit beside their sources and run with `./putnamiw test --projects @putnami/cli`. The ratchet tests in `internal/cli` pin the structure: package ceiling, vertical isolation, model decoupling, the `jobs` split. A test that replays a recorded production boundary uses `tooling/extension-sdk/recorded`.
