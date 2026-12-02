# Job Execution

Job execution is the core workflow of the CLI. When a user runs `putnami build --impacted`, the CLI plans which jobs to run, resolves their dependency order, and executes them as subprocesses with parallel scheduling and caching.

## Execution Pipeline

```
Command(s) + Project Selection
        │
        ▼
  ┌─────────────┐
  │  Discovery   │  Load workspace, discover extensions
  └──────┬──────┘
         │
         ▼
  ┌─────────────┐
  │  Validation  │  Contract validation on task I/O wiring
  └──────┬──────┘
         │
         ▼
  ┌─────────────┐
  │  Selection   │  Filter projects (--impacted, --tag, ...)
  └──────┬──────┘
         │
         ▼
  ┌─────────────┐
  │   Planning   │  Match commands → extensions, expand pipelines, resolve deps
  └──────┬──────┘
         │
         ▼
  ┌─────────────┐
  │   Baseline   │  Capture generated artifacts before anything writes
  └──────┬──────┘
         │
         ▼
  ┌─────────────┐
  │  Scheduling  │  DAG execution with parallel workers, cache, hooks
  └──────┬──────┘
         │
         ▼
  ┌─────────────┐
  │  Reporting   │  Render results, record session, emit telemetry
  └─────────────┘
```

## Planning

The planner (`internal/jobs/planner/planner.go`) produces a flat list of `ScheduledJob` entries with resolved dependencies.

### Job Matching

For each `(command, project)` pair, the planner finds every compatible extension job:

1. **Collect candidates** — All extensions providing this command name.
2. **Filter** — Remove disabled jobs/extensions (workspace or project level). Check channel compatibility. Check activation files.
3. **Sort** — By priority (descending), then project extension match, then activation file specificity, then extension name.
4. **Compose** — Every remaining candidate contributes its `run` steps to the plan. A single matching extension keeps the historical job names; multiple matching extensions get internal namespaced DAG keys while the displayed command/step names remain readable.

Activation files are glob patterns (e.g., `tsconfig.json`, `go.mod`, `**/*.go`) that must exist in the project directory for a job to activate. This enables multi-language workspaces where only the relevant extension handles each project.

A project plans the jobs of an extension only when it uses that extension: its `putnami.json` lists it in `extensions` or `dependencies`, or the job is workspace-wide. When a run over an explicit selection plans nothing because its selected projects use no extension serving the command, it fails with exit 2 and names the fix on stderr; an `--impacted` run exits 0 without the hint:

```
putnami: no job matched command(s) web-i18n-sync over 1 selected project(s) (/site) from 1 loaded extension(s)
putnami: @putnami/web serves web-i18n-sync and the project /site does not use it: add "@putnami/web" to "extensions" in its putnami.json
```

When multiple active contributors define the same flag for a command, the definitions must be byte-for-byte equivalent after manifest parsing. Identical shared flags are accepted and merged once. Incompatible shared flags fail planning with an error naming the command, flag, and extensions. Flags that only one contributor declares remain available to that contributor through normal command params.

### Pipeline Expansion

When a matched job has `pipelineSteps`, each step is expanded into an individual scheduled job:

1. **Activation pruning** — Steps that declare an `activation` gate are dropped when the target project doesn't match. Activation probes the project's files, so the planner can remove steps that would deterministically skip at runtime — e.g. a Go `describe` step for a project that doesn't import the app framework. A pruned step is *spliced out* rather than dropped: its dependents inherit its dependencies, so ordering and data-flow through the remaining steps are preserved. Conditions fail closed (a missing/unreadable file makes the step inactive), mirroring the runtime skip checks so pruning never removes a step that would have done real work.
2. **Evaluate conditions** — Plan-time `if` expressions are evaluated against merged params, the order-independent effective command set for the current provider/project (`commands.<name>`), each effective command's fully resolved params (`commandParams.<command>.<name>`), and the target's resolved classification (`project.type`). Steps whose condition is false are excluded (their edges are dropped, not bridged). Disabled, unmatched, or dependency-synthesized commands do not become replacement evidence, and a context-free compatibility caller keeps conditions that need planner facts rather than pruning from an unknown value.
3. **Dead-code elimination** — Walk backward from surviving leaves to collect only needed dependencies. Unreachable steps are pruned.
4. **Name qualification** — Each step gets a displayed name: `{commandName}~{stepId}` (e.g., `build~generate`, `build~transpile`). If multiple extensions contribute to the same command for the same project, scheduler keys are internally namespaced by extension identity to avoid collisions.
5. **Dependency resolution** — Intra-pipeline references become qualified names. External references (`^`, `/`, `*`) are passed through for cross-project resolution.

#### Step activation

A pipeline step may declare an `activation` gate in the extension manifest:

```json
{
  "id": "describe",
  "task": "build-describe",
  "dependsOn": ["^describe", "generate"],
  "activation": { "contains": { "go.mod": "go.putnami.dev/app" } }
}
```

| Field | Meaning |
|-------|---------|
| `files` | Step is active only if at least one project file matches one of these globs. |
| `contains` | Map of project-relative file path → required substring; the step is active only if every listed file exists and contains its substring. |

Use `activation` when the decision requires probing project files. Use `if`
when it is a function of resolved params, top-level invocation commands, or
project classification. Older toolchains that predate `activation` ignore the
field and fall back to scheduling-and-skipping, so adding a gate is backward
compatible.

### Parameter Merging

Job parameters are merged from multiple sources in a defined order (later overrides earlier):

1. **Workspace config defaults** — `options.*`, `options.{command}`, `options.{extension}`, `options.{extension}:{command}`
2. **Manifest flag defaults** — Default values declared in the extension manifest's `flags` field
3. **Project options** — `options.{command}`, `options.{extension}`, `options.{extension}:{command}` from `putnami.json`
4. **CLI flags** — Flags passed on the command line (highest priority)

This merged parameter set is used alongside the planner-owned command/project
facts for plan-time `if` evaluation and is passed to job subprocesses.

### Cross-Project Dependencies

After expanding all pipelines, the planner resolves external dependency references:

| Reference | Meaning | Resolution |
|-----------|---------|------------|
| `^stepId` | Same step in upstream dependency projects | Resolves to `{depProject}:{command}~{stepId}` for each dependency outside the project's dependency cycle, over every project of that cycle (`UpstreamOf`) |
| `/stepId` | Same step at workspace level | Resolves to `{workspaceName}:{command}~{stepId}` |
| `*stepId` | Same step in all other projects | Resolves to all matching jobs across the plan |

Upstream emission ensures transitive dependencies get their required pipeline steps planned, even if those projects weren't in the original selection.

### Command Barriers

Command-level `dependsOn` can also auto-plan prerequisite commands:

```json
{
  "publish": { "dependsOn": ["!lint", "!test", "!build", "!package"] },
  "deploy": { "dependsOn": ["!publish"] }
}
```

Bare command names are same-project prerequisites. `dependsOn: ["build"]`
plans `build` for each project that has the dependent command, then the
dependent command's root steps wait for that project's `build` leaf steps.

`dependsOn: ["build~describe"]` plans all of `build` the same way. The
dependent command's root steps depend on that project's `describe` step, in
every extension that runs it, and run after the other `build` leaf steps
through order-only edges (`SerializeAfter`). A step the plan does not hold adds
no dependency, and the order-only edges remain. A dependency counts as a read
of the producer's files, and an order-only edge counts only when the waiter's
key reads a file the leaf writes (ADR 0082), so naming the step lets a
`minimal` cache session serve the other `build` leaves, such as a compile, from
their result alone. The form requires extension contract 18.

The `!` prefix creates a session barrier. `!build` plans `build` across the
current project selection, then root steps of the dependent command wait for
every `build` leaf job in the final plan. These are functional dependencies, so
a failing barrier job skips downstream side-effecting jobs unless
`--continue-on-error` is set.

For a dependent-owned conditional prerequisite, `sessionPrerequisites` adds a
selection override, per-project policy, gate commands, and invocation-local
parameter bindings. The planner first filters the projects, expands all
contributors to the prerequisite command with those local params, wires every
prerequisite root after every declared gate leaf, then wires the dependent roots
after every prerequisite leaf. Constant bindings use `{ "value": ... }`;
`{ "fromProjectParam": "path" }` copies a dotted path from the dependent
command's parameters for that project. The bindings do not alter a separate,
explicit invocation of the prerequisite command. If that invocation, an
ordinary `dependsOn`, or another relation already planned the same command with
different local parameters, planning fails; keys are never first-wins. A plan
that holds only some of the command's contributors, because a dependency asked
for those steps, gains the others.
Relation-local params cannot overwrite literal `run[].with` bindings, and a
missing `fromProjectParam` path also fails closed. Workspace-once contributors
accept shared constants and merge compatible project selections, but reject a
project-derived binding across multiple selected projects.

### Write-Resource Serialization

Functional dependencies (`dependsOn`) express correctness ordering: a step needs
another step's *output*. They are deliberately distinct from ordering that exists
only to stop two jobs from writing the same place at once. Tasks declare the
resources they touch so the planner can add the latter without conflating it with
the former:

```jsonc
"build-generate": { "writes": ["gen"] },              // rewrites the .gen tree
"build-compile":  { "reads":  ["gen"] },              // consumes generated code
"publish-push":   { "writes": [{ "id": "registry", "scope": "workspace" }] }
```

A resource reference is a bare string (shorthand for project scope) or an object
with an explicit `scope`:

| Scope | Conflict domain |
|-------|-----------------|
| `project` (default) | Two accesses conflict only within the same project (e.g. each project's own `.gen`). |
| `workspace` | Accesses to the same id conflict across every project (e.g. a shared registry or output root). |

After functional dependencies are resolved, `serializeWriteResources`
(`internal/jobs/planner/planner_resources.go`) inspects declared accesses and adds
**serialize edges** (`ScheduledJob.SerializeAfter`) so that, per resource:

- two **writers** never run concurrently;
- a **reader** never overlaps a writer, and observes the writer it derives from;
- two **readers** stay independent and run in parallel.

Each writer gets a direct edge from every access before it: every earlier
writer, every reader of an earlier writer, and every reader that derives from
no writer. The order never depends on the writer in between. A pass that
removes planned jobs later, such as a release-set scope that drops the
`package` steps it does not publish, removes the edges to those jobs, and the
writers it keeps stay ordered. This is how the `build` and `test` runs of
`generate` on one project stay apart when the `package` run between them is
dropped.

The project's `sources` are the exception to the rule for readers that derive
from no writer, against the tasks that fix the sources in place, a lint fix or
a formatter, which write the write-only `source-fixes` resource beside
`sources`. A reader of the sources that derives from no writer runs after
those fixers, so one run checks the tree it leaves. In
`putnami lint,test,build`, `test~types`, `test~test` and `build~transpile` run
after `lint~check`; read before it, they would pass on files the fix then
changes, and the run would report a success the tree does not hold. The reader
joins the leading run of fixers in the write order. A fixer that functionally
waits for it, such as one that depends on the client generation, still runs
after it, and so does every fixer after that one, and every writer from the
first one that does not fix the sources in place, such as a publish that
records its config or a sync of the code owners, as before. The plan refuses a
task that reads `source-fixes`, and one that writes it without the
project-scoped `sources` or with the `cloud` or `registry` effect. Readers of
every other resource, and of a workspace-scoped resource named `sources`, read
the tree before its writers.

The TypeScript and Go lint fixes write `source-fixes`. The Python lint fix
does not: its `test` declares no source read, so there is nothing to order,
and Ruff applies only its safe fixes unless asked.

Edges are emitted along a deterministic topological order of the functional
graph, so they can never introduce a cycle. They are kept separate from
`DependsOn`: they order execution but are **not** functional dependencies — they
do not contribute to cache keys, and a serialize predecessor failing does not
skip its successor. Read-only steps (a no-fix lint check, a compile that only
reads generated code or project sources) declare `reads` but no `writes`, so
they only serialize when another planned task writes the same resource. A
fix-mode linter that mutates project files should be a distinct task from the
no-fix check and declare `writes: ["sources"]`; source-consuming build/test/lint
tasks should declare `reads: ["sources"]`.

This replaces an earlier heuristic that ordered every non-build `generate` step
after the whole build command; serialization is now driven by declared conflicts,
which keeps the shared `.gen` tree safe while letting independent work start
sooner.

### Generated-Client Ordering

A generated client is a project of its own. It generates itself with its own
`client-generate` task, from its provider's committed contract. The contract
edge between the client and its provider orders no job
([ADR 0087](adr/0087-a-fresh-worktree-restores-its-generated-clients.md)): no
job rewrites the committed contract, and the client's identity already folds
its digest.

The projects that compile a generated client still wait for it. Resources
cannot express that relation, because a resource conflicts only within one
project. After write serialization, `orderDependentReaders`
(`internal/jobs/planner/planner_deps.go`) applies one rule:

- **Dependents rule.** Every job of every project that depends on a writer's
  project, directly or transitively, waits for the writer. A writer is a job
  whose task declares a project-rooted output with `readByDependents`, such as
  `client-generate~go`: the client project generates its
  client, and the projects that depend on it compile it. The rule follows
  declared dependency edges. The implicit edge from a scope include to its
  scope reads nothing, so it does not count. A job that already depends on the
  writer takes no extra edge.

The rule adds ordering only. It never adds a job to the plan, so an unplanned
writer adds no edge. It skips finalizers, which the invocation runtime
dispatches. It also skips any edge that would close a cycle: the check covers
functional and write-serialization edges, so the plan stays a DAG.

A skipped edge leaves the order to the path that already exists, and that path
can pass through a job an `--impacted` task scope drops. A task scope keeps
the jobs a kept job depends on, and never a job it is only serialized after.
It replaces a kept job's serialize edge to a dropped job with edges to the
kept jobs that the dropped job waits for, found through dropped jobs only, and
leaves out an edge that duplicates a functional dependency. For any two kept
jobs, the narrowed plan orders them as the full plan does, whichever pass
added the edges.

### Cross-Command Shared Executions

Several commands can schedule separate DAG nodes over the **same** manifest
task, project, declared inputs and functional producer chain: `putnami
test,build` plans the Go `generate` and `describe` steps under `build` and
again under `test`. The cache cannot collapse that duplication: a task-owned
entry is addressed partly by the job name, so one command's node cannot reach
another's entry no matter how identical the work is.

`attachSharedExecutions` (`internal/jobs/planner/plan_shared.go`) groups those nodes at
plan time and stamps each group with a shared id, visible in `--plan` as
`[shared-1]`. At run time the first member to reach a cache **miss** executes;
every later member adopts its result instead of spawning an identical subprocess
and reports the outcome as `coalesced`.

What the grouping does **not** touch: the plan has the same nodes, the same
`dependsOn` edges and the same cache keys it had without it. Each member still
computes its own key, publishes its own entry and emits its own session row, so
a **warm** run is exactly what it was before — only a **cold** run loses the
duplicate subprocess. The shared subprocess appears once in the session's
physical execution ledger, referenced by every logical row that came out of it.

What the grouping orders, through `serializeAfter` edges only. A group's first
member by key leads, and the others follow it:

- The leader runs after every member's **ordering producers**: the producers in
  the member's project that declare no `writes` resource, such as build's
  `tidy` and test's config merge. What they leave in the tree reaches the
  member through files its own key reads, so they are not part of the shared
  identity.
- Each follower runs after its leader and after every follower before it in
  key order. A member whose own entry misses while an earlier one hit executes
  or restores, so no two members of a group run at the same time. In a Go
  `build,test,package` run, `package~generate` follows `build~generate` and
  `test~generate` follows both.
- A follower that adopts writes nothing to the tree, so it takes its leader's
  place in write serialization instead of a later one, and every reader in
  that place waits for it. In a Go `test,build` run, `test~generate` no longer
  waits for `build~compile`, and the project's test steps start when the
  shared `generate` and `describe` finish.
- A follower that adopts holds its task's output locks for reading until its
  capture, and skips the version-stamp refresh and the preBuild hook, which its
  leader ran in the same project. It stores its own entry only when it
  captures exactly the files of its leader's entry, and stores none when its
  leader stored none: another session can write the outputs between the
  leader's release of its locks and the follower's capture. The follower
  still adopts the result; it only loses its entry, and its next run executes
  it again.

Write serialization orders each resource on its own, so the edges a group adds
can close a cycle across two resources that no single group predicts. When the
ordering cannot be scheduled, the plan keeps no shared execution and is
serialized as if none had been found. The run then reports a
`plan.shared_executions_dropped` warning, as a `putnami: warning:` line and in
the `workspaceWarnings` member of its result envelope: its results are the
same, and it repeats the work sharing would have saved.

A node joins a shared group only when all of the following hold, and each
condition removes a way one physical run could fail to be what the second node
would have produced:

| Condition | Why |
|-----------|-----|
| Same project, extension, manifest task and task-contract digest | The identity of the work itself. |
| Same recursive functional-producer identity, ordering producers left out | Downstream nodes are not unified when any direct or transitive producer has different declared work or literal task params. |
| No `with:` binding on the candidate step | Literal values are live task params; a step-result binding has no plan-time value and a context binding carries a per-run fact, so input-bound candidates stay separate. TypeScript's `test` binds `mode: "test"` on its `generate`, so that pair stays separate. |
| Task declares `cache.deterministic` | The manifest's own statement that identical inputs give identical outputs. |
| Task declares a complete `inputs` contract | "The same declared inputs" is only a complete statement when the task declares them; contract-declared params and explicit step literals are compared. |
| Task declares at least one `writes` resource | A shared run's side effects must be ones the planner can serialize. |
| Task declares no `command-output` output | That directory resolves per command: the leader never writes the follower's, and the follower runs nothing, so it never empties it and would capture an earlier run's files. |
| Same resolved deadline, task file and env patterns, runtime inputs, selected projects | Everything else a cache key would have distinguished, minus the command name. A project's per-command `filePatterns` and `envInputs` are left out: they widen every key of one command and reach no task process. |

A follower takes its leader's earlier place in the write order, so its
dependents no longer wait, through it, for a later writer of another command.
A task whose output other projects read declares that output
`readByDependents`, and those projects wait for the task itself: the
`client-generate` tasks declare it on the client they write.

The plan orders the members, but the runtime designates no leader in advance,
which is what keeps the mechanism correct on partial plans: a member served
from its own cache entry takes no slot, and a member skipped by a failed
dependency never arrives, so the surviving node executes exactly as it would
have alone. A failure is adopted like a success — two nodes over identical
inputs fail identically, and each command's dependents then behave exactly as
they would have without the sharing.

### Scheduled Job Structure

```go
type ScheduledJob struct {
    Project        *Project              // Target project
    Extension      *ExtensionDescription // Providing extension
    JobDef         *JobDefinition        // Job definition with command, args, cache policy
    Step           *PipelineStep         // Pipeline step (nil for single-step jobs)
    DependsOn      []string              // Functional dependency keys (data/correctness)
    SerializeAfter []string              // Write-serialization edges (ordering only)
}
```

Job keys use the format `{projectName}:{jobName}` (e.g., `my-app:build~transpile`).

## Declared-Output Drift

A generator that writes into the worktree — a client, a schema sidecar —
produces bytes the repository commits. Whether those bytes still equal what
the current inputs generate is answered by the task that writes them, at the
moment it writes: a verifier that runs later in the session reads a tree the
generator, or a cache restore of its entry, has already rewritten.

A declared output carrying `drift: "warn" | "fail"` asks the scheduler for that
comparison. It snapshots the output path immediately before the task writes —
in `openTask`, before the preBuild hook and the subprocess, or in
`restoreDeclaredCacheHit`, before the recorded tree is swapped in — and walks
it again afterwards. A difference is the diagnostic `generated-output-drift`,
naming the added, removed and changed paths; under `fail` the task also fails
with that code, its outputs still written or restored so the worktree holds
the regenerated bytes to commit. An output that held no bytes before the run
is a first generation: outside a hosted run, it reports nothing when Git
tracks no file under the output's root; otherwise under `fail` it only warns,
unless the run is hosted or in CI. A `pathFrom` output is
judged inside a digest of its project root, taken before the run. Nothing about
drift reaches a cache key, an entry or the failure cache. See
[10-caching.md](10-caching.md#declared-output-drift-committed-generated-bytes)
and ADRs [0034](adr/0034-a-declared-output-polices-its-own-drift.md),
[0084](adr/0084-a-first-generation-warns-outside-ci.md),
[0143](adr/0143-a-first-generation-fails-in-ci-only-in-a-tracked-root.md) and
[0144](adr/0144-a-first-generation-in-an-untracked-root-reports-nothing.md).

Outside CI and a hosted run, a terminal job run in text output of a command
without side effects or workload (not `publish`, `deploy` or `serve`) that failed
only on `generated-output-drift` does not stop there: it prints the outputs it
refreshed and the planned clients whose `generatedFrom` names a provider whose
contract is among them, then runs the same command once more. An interrupted
run does not, and a run whose first failure is another task's stops before the
drift under fail-fast, as before. The second run
loads the workspace again, so it reads the refreshed contract, regenerates
those clients and checks their consumers; its result is the command's. So one
`putnami build` after a change to a provider's endpoints refreshes its
contract and builds its consumers. In CI, in a hosted run, with
`--fail-on-drift`, in machine-readable output, or when another task failed too,
the run fails on the drift as before. The refreshed files stay uncommitted:
commit them. See ADR
[0142](adr/0142-a-run-that-stops-only-on-drift-runs-again-outside-ci.md).

## Scheduling

The scheduler (`internal/jobs/scheduler/scheduler.go`) executes the planned DAG using a goroutine worker pool. The release-set, publication and deploy jobs come from `internal/jobs/publication`, which adds them to the plan with the in-process runners of its internal jobs; the scheduler runs the plan and never imports that package.

### DAG State Machine

The scheduler tracks unresolved dependency counts for each job:

1. **Initialization** — Count dependencies for each job. Jobs with zero dependencies are immediately ready.
2. **Dispatch** — Admit ready jobs against the run's CPU and usable-memory pool,
   then send them to workers through a buffered channel. The pending queue is
   ordered by each job's historical duration (longest first), so the task that
   bounds the makespan starts immediately instead of behind the short tail. If
   that task is temporarily too large for the remaining pool, the coordinator
   waits for a completion instead of backfilling shorter work into every newly
   released slot and starving the critical-path chain. Jobs without history
   keep deterministic key order.
3. **Completion** — When a job finishes, decrement its dependents' counters. Newly-ready jobs enter the pending queue.
4. **Termination** — When all jobs complete (or context is cancelled).

### Worker Pool

```
                ┌──────────┐
 pending ─────▶ │ readyCh  │ ◀──── coordinator
                └────┬─────┘
                     │
         ┌───────────┼───────────┐
         ▼           ▼           ▼
    ┌─────────┐ ┌─────────┐ ┌─────────┐
    │ worker1 │ │ worker2 │ │ worker3 │  (resolved worker policy)
    └────┬────┘ └────┬────┘ └────┬────┘
         │           │           │
         └───────────┼───────────┘
                     ▼
                ┌──────────┐
                │ doneCh   │ ────▶ coordinator
                └──────────┘
```

- **Max workers** defaults to the `auto` policy, configurable with `--max-parallel auto|eco|max|<n>`.
  `auto` and `max` run one worker per CPU of capacity and `eco` half of them
  (with no cap of 8),
  since every finite dispatch reserves at least one CPU; usable memory may
  lower that share, each serve step adds a worker, and an explicit count wins.
- **Resource admission** independently bounds physical subprocesses. The
  coordinator reserves a dispatch's named claims, attaches them to the
  dispatched group, and releases them when that group returns on success,
  failure, or cancellation. A group's CPU and memory are taken once its cache
  lookup missed, before its cache lease, its locks and its preparation, and returned when its
  subprocess ends; waiters start in longest-first order, so worker timing
  cannot choose who starts first.
- **Named resource budgets** are the second admission dimension, for a scarce
  thing *outside* the machine — connections, ports, bandwidth. A task declares
  what it consumes (`resources: { "db-connections": 230 }` in the manifest); the
  run declares what exists (`--resource db-connections=400`, repeatable). A task
  starts when the worker count allows it and every resource it claims still has
  budget, so one task kind's ceiling no longer caps tasks that never touch it. A
  resource with no budget on the run is unlimited, and a single claim larger than
  the whole budget is refused at plan time rather than waiting forever. See
  [Resource Budgets](07-extensions.md#resource-budgets).
- The coordinator uses non-blocking sends to avoid deadlock between the ready and done channels.
- Workers pull jobs from `readyCh` and push results to `doneCh`.

### Opportunistic task batching

Per-project tasks can opt into same-key batching through the extension
manifest's `batchable` policy. For a cached task, the coordinator groups jobs
only when at least two compatible peers are already ready; it never waits on a
coalescing window.
The group shares one extension invocation, whose `batchResults` are split back
into normal per-project results, cache entries, session rows, and dependency
outcomes.

The batch key includes the tool, task identity, effective parameters,
toolchain, resolved configuration, synthesized execution environment, and
policy bounds. `maxProjects` caps group size. `maxProjectsParam` lets a
workspace or project replace that cap through its options: the resolved value
takes the static cap's place in the batch key, an unset option leaves the key
unchanged, `1` keeps singleton dispatch, and a value that is not a positive
integer fails the plan. The parameter never enters a task cache key. `maxWorkers`
disables batching when the resolved scheduler concurrency exceeds a tool's
measured economic envelope. Extension tasks without the policy retain singleton
dispatch.

Batching comes in two forms. A **shared-config** tool (Biome lint, Ruff) passes
all grouped projects to one tool invocation, so its `configFiles` must resolve
to the same source before peers may group. An **extension-loop** producer (the
TypeScript build producers — `generate`, `transpile`, `types`, `compile`) runs
each project's own transpile/tsc/generate with its own config discovery inside
the shared process; it declares only a stable `tool` label and no `configFiles`,
so config compatibility never gates grouping — only same task kind, parameters,
and toolchain. Each project still writes its own outputs and gets its own cache
entry; the batch is execution-grouping only. A producer whose Data is nil (e.g.
transpile) carries its per-project counters through the wire result's `metrics`
field so the reconstructed terminal rows and metrics match a singleton run.
Because an extension-loop producer runs its projects **sequentially** under the
task's single timeout — and a timeout emits no `batchResults`, failing every
member including already-built peers — each producer sets a `maxProjects` bound
so a large or slow ready group cannot exceed that one window. Per-project tool
failures stay isolated (the loop records the failure and continues); only a
whole-batch timeout or crash fails peers together, which the bound and the
scheduler's one-shot batch retry contain.

A batchable task whose cache is off is a delegated tool's, such as moon's or
Nx's, and runs a verb as one tool command
([stacks ADR 0019](../../stacks/doc/adr/0019-a-delegated-verb-runs-as-one-tool-command.md)).
Its group has no project cap unless the policy states one, and it waits for
its peers: while a task of the same extension, task and tool is not ready yet,
and depends on no task of that verb, the ready ones wait, as long as other
work is in flight. Its batch key leaves out the project's own option layers of
its extension, which the stack reads from each project itself. Nothing is
cached, and each member still gets its own result.

Batching preserves the scheduler's longest-first queue: compatible peers may
join the job at the head of the ready queue, but a later batch never jumps
ahead of earlier ordinary work. A lone batch candidate may yield to ready
ordinary work when that work can unblock a compatible peer; the scheduler does
not otherwise wait for a cached batch to fill.

Batching amortizes only the extension-process overhead `F` (fork/exec +
extension boot + config + toolchain probe, ~0.18s/task). Each project still
pays its own tool startup: a single-tool task such as `lint` runs the tool once
over every grouped path, while an **extension-loop** task such as `test-run`
runs each project's suite in turn inside the shared process. Because grouping
serializes N suites onto one worker, heavy extension-loop tasks (`test-run`
carries `heavy: true`) set a conservative `maxWorkers`/`maxProjects` so grouping
only engages when workers are scarce and never serializes an unbounded cohort —
the amortization wins under constrained parallelism without regressing wall time
when workers are idle. Each grouped project keeps its own cache key/entry, its
own captured output directory (coverage, JUnit) via the per-project
`selectedProjects[].outputPath`, its own coverage-threshold evaluation, and its
own pass/fail: one project's failing or crashing suite is recorded as that
project's `FAILED` result and never fails or masks a batch-mate. A suite that
crashes non-gracefully (the tool dies or hangs past its per-project timeout) is
respawned once, then isolated as that project's failure.

### Resource admission and CPU ceilings

Worker count bounds how many dispatches run at once, cache lookups included.
Each physical subprocess holds a reservation it takes from stable machine
capacity when it starts and returns exactly once when it ends; a cache hit,
which starts none, holds none. Waiting subprocesses start in the coordinator's
longest-first order, the first never overtaken; the first starts while any CPU
is unreserved, even when its charge is larger than what is free, so a
fractional charge never leaves a CPU idle behind it:

- **CPU**: the ceiling the subprocess is granted is exported to the child
  and limits tool-native parallelism. Admission counts thousandths of a CPU.
  A task with history is charged the occupancy it measured (CPU over wall
  time, at the granted ceiling when its history holds an observation there),
  scaled by its weight, at least one CPU and at most its ceiling; a
  ceiling the critical-path lift raised is charged whole. A task with history
  is granted its planned ceiling raised to the CPUs the running ceilings leave
  free, so the last task of a run has the whole machine. A task with no
  history is granted the whole capacity and charged one CPU (first cold,
  below). A serve step, which runs
  until the run is interrupted, reserves none, so it never holds CPU a finite
  task waits for and keeps its planned ceiling. The planned ceiling of a task
  with history is deterministic for the same machine, task history, and plan;
  live peers and acquisition order only raise what it is granted. How it is
  *derived* is a policy — see below.
- **Memory**: the learned or first-cold envelope described below.

[ADR 0100](adr/0100-admission-charges-the-cpu-it-grants.md) records why a
history-backed task is charged its measured occupancy and granted the CPUs
left free, and why a cold task keeps the first-cold rule: every cold rule
measured to hold the load under 1.5 times the CPUs lengthened the run, so the
one-minute load of a no-cache run is reported in `run.orchestration.capacity`,
not bounded.

CPU capacity is the machine's logical CPUs clamped to its captured cgroup
bandwidth quota. At the opening environment sample, memory capacity captures
physical RAM and any finite cgroup limit with their provenance; its effective
value is the smaller available bound. That exact `effectiveBytes` value sizes
the scheduler's worker and admission pools and is persisted in
`session.json.environment.memoryCapacity` with `effectiveSource`. Admission
retains 25% as headroom and deliberately does not use instantaneous
`MemAvailable`: co-tenant activity must not change the schedule for an
otherwise-identical machine, history, and plan.

The other recorded memory facts are observe-only. Closing cgroup
current/anon/file/shmem gauges, the cgroup-lifetime peak, and session-window
event and PSI deltas do not resize the pool or trigger reclamation.
`executions[].maxRssBytes` remains the peak of one physical
subprocess tree and continues to feed the existing task-history admission
estimate; shared-cgroup gauges are never attributed back to a task. Cross-runner
qualification and the evidence threshold for a later policy change are defined
in [Profiling and Telemetry](12-profiling-and-telemetry.md#qualifying-memory-across-runner-substrates).

#### Ceiling policy: `--cpu-policy`

Two quantities can size a ceiling deterministically, and which one is right
depends on the repository's shape, so it is configurable — flag, then
`PUTNAMI_CPU_POLICY`, then `options.<command>.cpu-policy` in the workspace
config, then the default. An unrecognized value is an error, never a silent
fallback: this policy is precisely the variable a measurement campaign controls.

- **`critical-path`** (default) sizes the ceiling by the task's share of the
  plan's makespan — its expected wall time relative to the plan's longest job,
  squared, scaled over machine capacity — and takes the **maximum** of that and
  measured occupancy. Occupancy therefore only ever raises a ceiling, never
  lowers one.
- **`measured`** uses measured occupancy alone (CPU ms / wall ms, rounded up).

`critical-path` first asks whether the plan is bounded by one task at all: the
lift applies only when the longest job's wall exceeds what the rest of the plan
can absorb in parallel (`longest > (total − longest) / workers`). Below that
line the run is throughput-bound, no single ceiling can move the makespan, and
the policy degrades to `measured`. That is what lets one default serve
repositories of different shape — a repo whose makespan is one long chain gets
the lift, a repo of many comparable tasks does not, with nothing to configure.

The default is `critical-path` because measured occupancy alone is a feedback
loop with a starved fixed point. Occupancy measures what a task was *allowed* to
do, not what it could use: a task held at one core reports one core of demand
forever, and nothing in its own history can lift it back. Some tasks read far
below their real appetite for unrelated reasons — this CLI's own test suite
reads 0.73 because it is dominated by re-exec'd child processes — so on a plan
whose makespan is one long chain, occupancy hands the long pole a single core
and lengthens the whole run. Admission charges the lifted ceiling, so the cores
it adds come from work in the long pole's shadow, which finishes before the run
ends whatever it is granted, while under-granting the long pole costs makespan
one for one.

`measured` remains the honest choice for a plan of many comparable tasks, for a
shared machine where per-task accounting matters more than one chain's makespan,
or as the control arm of a scheduler experiment.

The criticality share is **plan-scoped and never persisted**. The same task is a
long pole under `--all` and an ordinary job in a single-project run; freezing one
plan's shape into task history would make a grant depend on which projects the
previous run selected. Only the occupancy-derived, plan-independent ceiling
travels into `.putnami/stats/tasks.json`. Both policies are equally
deterministic: the same machine, history and plan give the same planned
ceilings, which the CPUs left free may only raise when a task starts.

The bootstrap distinguishes two kinds of cache miss:

- **First cold** means the task has no history of its own. It keeps a
  portable full-machine CPU ceiling (naturally smaller under a cgroup quota),
  while admission charges one CPU, raised by an explicit CPU weight, and uses
  the declared resource class for memory: 512 MiB for a light task or 1280 MiB
  for a declared-heavy task, clamped to the machine. Charging a cold task its
  whole ceiling, or a seed of it, left CPUs idle on a fresh checkout: measured
  again once every tool a job starts honored its grant, the seed charged whole
  lengthened the no-cache gate by about a quarter (ADR 0100). The grant is
  never persisted as proven CPU demand; the execution still records its
  measured RSS and actual observation ceiling so the next regular-cold run has
  contextual evidence.
- **Regular cold** means the build/task cache missed but a learned profile is
  present. The ceiling comes from CPU/wall demand and configured/learned weight,
  and admission charges the occupancy it measured, at least one CPU and at
  most that ceiling. RAM admission uses peak RSS from the nearest observed ceiling,
  retains the measured high-water mark when the new ceiling is lower, scales it
  when the ceiling is higher, and adds confidence/saturation headroom.

A job's cache key depends on its dependencies' outputs, so the lookup happens
in the worker, after dispatch. A dispatch therefore reserves only its named
claims, and the CPU and memory are taken once a member missed the cache,
before it claims the cache lease, and before the task-output locks, the hooks
and the preparation. A batch's reservation covers its members that execute
and those not yet looked up, and shrinks without a wait as members hit, so a
hit ends holding none; memory a smaller batch learned to need beyond the
larger one's is taken only when it fits at once. A member that loses the lease gives the reservation
back while it waits for the lease owner, unless a member of its batch owns a
lease, and a follower of a shared node gives it back while its leader runs.
A worker that waits for CPU holds no lease or lock another task, or a
session that task started, waits for. A serve step keeps its memory reservation until the run is
interrupted, so many serves can leave less memory to the finite tasks. The waiters
start in the coordinator's longest-first order, so goroutine timing never
picks who runs first.

For a batch, members share the maximum CPU ceiling, and admission charges
their largest charge once, because there is one tool-native pool. First-cold memory similarly uses one shared physical-process
class envelope rather than multiplying it by the number of logical rows.
Learned singleton memory estimates add because shared-config tools may retain
several projects' inputs concurrently. A learned batch RSS is already one
physical-process envelope, so its observation retains batch size: the next
comparable batch apportions that envelope across its members, keeps at least one
full envelope for fixed process memory, and a later singleton still reserves
the full measured envelope.

Before dispatch, every batch-compatible planned class receives one fixed CPU
ceiling: the maximum recommendation among all members with the same
`readyBatchKey`. Each member receives that ceiling whether runtime timing runs
it alone, in a partial batch, or with the full compatible class. The shared
subprocess is stamped only after its members miss cache lookup.

The budget reaches the subprocess as `PUTNAMI_CPU_BUDGET` (all extensions) and
as `GOMAXPROCS` for `@putnami/go` jobs, which sets the default of `go build -p`
and of `go test -p` and `-parallel`, and bounds golangci-lint and staticcheck.
Each extension passes the budget on to the tools its steps start, through the
SDK's `cpubudget` package: `RAYON_NUM_THREADS` for Biome and ruff,
`BUN_JSC_numberOfGCMarkers` for bun and the tsc it runs, `--parallel=<budget>`
for a bun suite that opts into workers, `--maxWorkers` for Vitest and Jest
unless their configuration sets a worker count, and the ESLint fan-out. The
stack extensions and the delegated tools take it through their profile's
`cpuEnv`, `{cpus}` and `cpuConfig` (see the stacks design note's "The CPU
budget", which lists the tools that take no budget). A variable the operator
set, such as `GOMAXPROCS` or `RAYON_NUM_THREADS`, and a width the project's own
configuration sets, always win. An application a serve or run job starts
receives none of the tool variables.

A job's weight combines two inputs, both execution hints that never affect
cache keys:

- **Configured** — `cpuWeight` on the extension's pipeline step, overridden by
  the project's `putnami.json`:

  ```json
  { "tasks": { "lint": { "cpuWeight": 4 } } }
  ```

  Keys are a full step name (`build~transpile`) or a command name (`lint`,
  which covers all of that command's steps unless a step entry exists). The
  value is a relative multiplier on history-derived demand: otherwise-identical
  history gets 4× the budget at weight 4 versus weight 1, up to machine capacity.
- **Learned** — the scheduler records each task's CPU and wall time in
  `.putnami/stats/tasks.json` (machine-local, exponential moving average).
  A task whose CPU cost is far above the median of same-named tasks across
  projects gets a proportional boost, capped at 8× and at the task's measured
  use: the boost lifts the history-derived ceiling no higher than the highest
  occupancy its history recorded (its average or one of its observations),
  rounded up, since admission charges what it lifts. CPU time (not wall time)
  drives the boost; CPU divided by wall also records parallelism the task
  demonstrably consumed. That measured demand is rounded up to a whole-core
  ceiling before the current weight is applied. This deliberately keeps the
  measured EMA within its grant without an unmeasured fractional tolerance; a
  tighter rule for cases such as 1.02 measured cores needs benchmark evidence.
  The store retains the largest successful, history-backed singleton ceiling
  **before** configured or learned weight is applied, so a throttled observation
  cannot lower the next grant and starve a known long pole, while changing or
  removing a weight affects the next comparable run. A task with no history
  receives the whole machine for its first execution; that grant (and a
  batch's fixed class grant) is not persisted as proven singleton demand, so
  the next run uses the measurement it just learned. The store also retains a bounded set of at most
  eight concurrency-conditioned observations per task: CPU, wall, peak RSS,
  granted concurrency, physical batch size, sample count, confidence, and
  saturation. Measurements at different ceilings or batch sizes do not get
  averaged into a fictitious common RSS.
  A store of another version is ignored and every task starts cold once. Corrupt
  observations are discarded and fall back to the first-cold resource class. A
  history-backed singleton that receives a higher class ceiling persists only
  its own pre-weight recommendation, never the class inflation.
  Wall-time history remains separate and supplies the expected durations behind
  longest-first dispatch and cache waiting decisions.
  An executing dry run (`publish --dry-run`) keeps its own history for every
  task whose cache key carries `dry-run=true`: every step of a command that
  declares the flag, and every task that declares it as an input. What a preview
  measures never sizes the real execution, nor the reverse.

### Scheduler Observability

The scheduler records how it tuned itself and how the DAG behaved, so the choice
of worker count and any waiting is visible without external trace analysis.

- **Parallelism decision** — mode (`auto`/`eco`/`max`/`numeric`), selected worker
  count, detected logical CPUs, quota-clamped CPU capacity, stable total memory,
  its physical/cgroup provenance in the adjacent environment block, usable
  memory after headroom, the memory-derived worker cap, and the heavy-job ratio
  that drove the choice.
- **Ready wait** — cumulative time jobs spent ready (all dependencies satisfied)
  but waiting for a free worker, grouped by command. High values point to worker
  starvation rather than dependency stalls.
- **Critical path** — the longest dependency chain weighted by measured job
  durations, with its total duration and the jobs along it.
- **CPU budgets** — every singleton or shared-batch subprocess grant
  (job/group, effective weight, expected CPU work, cores), so "why did
  this task only get one core" is
  answerable from the run itself.
- **Capacity** — `run.orchestration.capacity`: the CPU capacity, the worker
  count, and the sum of the ceilings of the subprocesses running (serve steps
  aside) with the
  machine's one-minute load, sampled from the run's start to its end, with
  both peaks. `--trace-profile` prints the peaks.
- **Resource reservations** — the CPU/RAM admission charge for each executed
  job/group, its CPU rounded up to whole CPUs (retries reuse the same charge;
  a cache hit has none), sorted by
  public group key and
  bounded to keep session metadata finite. Internal reservation identifiers are
  never serialized.

Where it surfaces:

- **Human output** — `--verbose`/`--debug` print a compact parallelism summary;
  `--debug` (and `--trace-profile`) also print the critical path and ready wait.
- **Session metadata** — `session.json` includes a machine-readable `scheduler`
  object, and `events.jsonl` records a `scheduler:parallel` event at run start.
  Inspect with `putnami sessions inspect --output=jsonl`.

### Failure Handling

- **Default** — On first failure, cancel the context. In-flight jobs are drained. Remaining jobs are marked as `skipped`.
- **`--continue-on-error`** — Failures don't cancel execution. Dependent jobs of failed jobs are still skipped (dependency cascade).
- **Retry** — `--retry N` re-executes failed jobs up to N additional times before marking them as failed. Context cancellation is checked between retries.

### Hook Execution

Before the first job of each `(extension, project)` pair, the scheduler runs the extension's `preBuild` hook (if defined). Hooks run at most once per pair, tracked by a concurrent-safe map.

## Subprocess Execution

Each job executes as a child process (`internal/jobs/scheduler/runner.go`).

### Process Setup

1. **Context serialization** — Build a `JobContext` struct with workspace, project, extension, job metadata, and version info. Write it to a temporary JSON file. Runtime-backed jobs receive the synchronized executable as `extension.runtimePath`; `extension.cacheRoot` stays empty until the extension-cache ownership contract assigns one. The project block carries `tags`: the project's resolved tags (its own, else a workspace provider's, else its scopes'), trimmed, sorted and free of duplicates, which is the form the cache key's project metadata digest holds. The member is always present, and `[]` says the project resolves to no tags, so a task reads its tags there and resolves none from a `putnami.json`. Every job also receives `selection`: how this invocation chose its scope (`mode`, `scoped`, the `--impacted` `baseline` and `baselineSource`, and the sorted `projects` ids). It is run state, never a cache-key input — a task keyed on it would miss on every `--impacted` run. The `--impacted` fallback-to-all branch reports `mode: "all"`, because the run really did cover the whole workspace. A job that runs once for the whole workspace — a `workspace-once` task, or an interactive extension subcommand — also receives `selectedProjects`, one entry per selected project, each carrying the id, the resolved and declared names, the resolved `version` (project > scope > workspace) and both path forms. `selection` says which ids are in scope; `selectedProjects` is what a task opens a file with. Order is run order: the planned path reports the engine's, the interactive path reports the selection's canonical id order because it runs one process. EVERY job additionally receives `workspaceProjects`: the complete resolved membership in canonical id order, each entry carrying the resolved direct `dependencies` ids and the resolved `type` (authored, else the provider probe's, else `application`) and the resolved `runsWith` (authored, else the provider probe's; absent when the project runs with nothing). It is a different question from `selectedProjects` — that one is what the run acts on, this one is what the workspace contains — and a task cannot substitute one for the other: under `--impacted` a project outside the selection reads as absent and an edge into it is never walked. It reaches project-scoped jobs too, because a rule can report on one project and resolve against the whole workspace (a feature relation naming an identity a sibling declares). A task that reads it must declare `from: "workspace"` cache inputs covering what it opens, or a sibling's file changes its verdict without moving its key.
2. **Template expansion** — Resolve `{workspaceRoot}`, `{projectRoot}`, `{extensionRoot}`, `{outputRoot}`, and selection variables in the task's command, args, cwd, and env.
3. **Flag injection** — Convert merged params to CLI flags (`--name value` or `--name=value`).
4. **Process spawn** — Use `exec.CommandContext()` with timeout, working directory, and environment.

An interactive subcommand declared `workspace: "optional"` can run outside any
workspace, from an extension pinned in the user scope (see
[The User Scope](07-extensions.md#the-user-scope)). Its job differs in three
ways:

- The workspace is a synthetic one rooted at `~/.putnami/user`, with a single
  project named `user` at path `.`. `workspaceRoot`, the project paths, the
  output directory, the scratch space and the caches all live there or in the
  machine-wide caches.
- The context carries `userScope: {"callerDir": "<absolute path>"}`, the
  directory the command was invoked from, and the environment carries the same
  value as `PUTNAMI_CALLER_DIR`. The member is present only outside a
  workspace, so its presence is how a job knows that no workspace exists. A
  workspace job never receives it, even when its parent process had
  `PUTNAMI_CALLER_DIR` set.
- The process runs in `callerDir` instead of the project root. A task that
  declares its own `cwd` still runs there.

Every interactive launch, inside a workspace or outside one, also carries
`invocationDir` in the context and `PUTNAMI_INVOCATION_DIR` in the
environment: the directory the user typed the command in. A task runs in its
own `cwd`, often the workspace root, so a relative path argument resolves
against `invocationDir` (the SDK's `context.ResolvePath` does it). Unlike
`userScope` it does not say whether a workspace exists, and a planned job never
carries it. See [ADR 0075](adr/0075-an-interactive-command-knows-the-directory-it-was-typed-in.md).

`userScope` is run state, like `selection`: nothing derived from it reaches a
cache key or a session record.

### A Job and the Run's Terminal

A job that is not interactive runs in the background of the run's terminal:
its process group is not the terminal's foreground group, whether the run is
in a worker of the machine process or in its own process. There the kernel
stops a process that changes the terminal's settings, or writes to it with
`tostop` set, with SIGTTOU, and one that reads it with SIGTTIN, and nothing
would resume it.

On Linux, on amd64 and arm64, the runner starts such a job with SIGTTOU and
SIGTTIN ignored, and its processes inherit that, through a shell too:

- a change of the terminal's settings and a write go through, so a job can
  leave the person's terminal changed, as the same command would in a shell;
- a read of the terminal fails with EIO, so a job that waits for input fails
  instead of waiting for good.

A process that gives the signals back their default action, as Node and Bun
do for every process they spawn, can still be stopped. On Linux the runner
looks for the job's stopped processes once a second while the run has a
terminal; one found stopped twice in a row ends the job (SIGTERM, then
SIGCONT, then SIGKILL 5 seconds later), and the job fails with the process,
the signal and what to do: keep the command from using the terminal, by
redirecting its standard input from `/dev/null` and leaving the terminal's
settings alone. That failure, error code `job-control-stopped`, is never
recorded in the failure cache: it depends on the run's terminal.

A workspace hook runs in the background of the terminal too, and is handled
alike. On Linux, on amd64 and arm64, it starts with the signals ignored. On
Linux, one of its processes found stopped anyway ends the hook at once with
SIGKILL, the way a hook's timeout does, and the hook fails as stopped by job
control, with the process and its signal, rather than timed out
([Workspace Hooks](05-configuration.md#workspace-hooks)).

An interactive job is not concerned: it shares the CLI's process group, in
the terminal's foreground, with the CLI's own signal dispositions. On macOS and
other systems the runner does neither, and a job stopped this way still holds
the run; a hook stopped this way waits out its timeout and is reported as
timed out.

### Process Teardown

A job that is not interactive runs as the root of its own process tree: a
process group on Unix, a Job Object on Windows. A process the job starts joins
that tree unless it leaves it. The runner stops the tree:

1. **Timeout or cancellation** — The runner asks the tree to exit: SIGTERM on
   Unix, CTRL_BREAK_EVENT on Windows, or an immediate kill on Windows when the
   CLI has no console to send it through. When the root still runs 5 seconds
   later, the runner kills the tree.
2. **Root exit** — Once the root exits, for any reason, the runner asks the
   rest of the tree to exit. When a process still holds the job's stdout or
   stderr after 2 seconds, the runner kills the tree. When any process of the
   tree still runs 5 seconds after the job's output closed, the runner kills
   it.

A process that a task needs after its job ends must leave the tree: on Unix by
starting a new session or process group, on Windows by breaking away from the
Job Object. A container that a daemon runs was never in the tree.
`proctree.StartDetached` leaves the tree on Windows only. An interactive job
shares the CLI's process group, and the runner signals only its root. A
timed-out job stays failed with its error, and a canceled job stays canceled,
whatever the teardown had to do.

An interactive job stops on its own terms. On timeout or cancellation the
runner sends SIGTERM to its root on Unix, or CTRL_BREAK_EVENT to its Job
Object on Windows, and waits up to 90 seconds for it to exit before it kills
it, so a command that tears down what it started can finish. While an
interactive job runs, the CLI waits up to 100 seconds after the first SIGINT
or SIGTERM: those 90 seconds, then the 10 seconds any run gets to unwind. A
second signal kills the interactive job at once, and the CLI exits 130. A job
that exits by itself after the signal keeps its own exit code, 0 included,
because it owns its stop; the CLI exits 130 only when the job died by the
signal or the CLI killed it.

An interactive subcommand that passes its deadline prints
``putnami: `<group> <subcommand>` stopped: it passed its <deadline> deadline``
and exits 1, whatever code its process returned. A process that ends from a
signal outside a deadline also exits 1, and putnami prints the signal, except
SIGINT: a Ctrl+C that reaches the process first is an interrupted run, which
exits 130 and prints nothing. A positive exit code passes through, because the
process printed its own error.

### Version Info

The CLI computes git metadata once per session and combines it with each project's effective version. The effective version is resolved as project, then nearest scope, then workspace. This allows jobs (e.g., publish, build-info) to embed version information without running git themselves:

```json
{
  "version": {
    "base": "0.1.0",
    "full": "0.1.0-20260902173000-abc1234",
    "sha": "abc1234",
    "branch": "main",
    "tag": "canary",
    "suffix": "20260902173000-abc1234",
    "isDirty": false
  }
}
```

| Field | Description |
|-------|-------------|
| `base` | Effective project semver from project, scope, or workspace config (e.g., `"0.1.0"`) |
| `full` | Full version with suffix (e.g., `"0.1.0-20260902173000-abc1234"`) |
| `sha` | Short commit SHA (7 chars) |
| `branch` | Current git branch name |
| `tag` | Release channel: `"canary"` on main/master, `"dev"` on other branches |
| `suffix` | Version suffix — `sha` when clean, `sha-dirtyHash` when dirty |
| `isDirty` | Whether the working tree has uncommitted changes |

The `dirtyHash` is a 7-character SHA-256 hash of the `git diff HEAD` output, providing a stable identifier for the current dirty state. This means two developers with the same uncommitted changes get the same dirty hash.

### JSONL Event Protocol

Jobs communicate with the CLI via JSONL on stdout. Each line is a JSON object:

```json
{"v": 2, "type": "log", "time": "2025-03-02T14:15:30Z", "data": {"level": "info", "message": "compiling..."}}
{"v": 2, "type": "progress", "data": {"current": 1, "total": 3, "label": "Compiling..."}}
{"v": 2, "type": "phase", "data": {"name": "compile", "status": "start"}}
{"v": 2, "type": "phase", "data": {"name": "compile", "status": "end", "result": "success"}}
{"v": 2, "type": "metric", "data": {"name": "binary-size", "value": 4096, "unit": "bytes"}}
{"v": 2, "type": "diagnostic", "data": {"severity": "warn", "message": "unused import", "file": "main.go", "line": 5}}
{"v": 2, "type": "artifact", "data": {"id": "bin", "name": "app", "kind": "binary", "path": "dist/app"}}
{"v": 2, "type": "summary", "data": {"message": "Build completed in 1.2s"}}
{"v": 2, "type": "result", "data": {"status": "success", "data": {"binaryPath": "/out/app"}}}
```

The CLI parses these events in real-time and routes them to the active renderer and session recorder.

#### Protocol version negotiation

The event vocabulary is versioned (`protocols/runtime`): version 1 was the nine
types above, version 2 adds one — `ready`, the typed readiness signal a serve job
emits when its workload is actually listening. A stream may **not** mix
versions, so its version is chosen once, before its first line. The examples
above are stamped `"v": 2` because that is the only version a CLI speaking
contract 3 parses — see below.

The CLI advertises the highest version it accepts in the subprocess
environment, for every job:

```
PUTNAMI_RUNTIME_EVENTS=2
```

An extension's SDK resolves that advertisement (higher ⇒ clamped down; the Go
SDK writes v2 when it is absent or lower) and stamps the result on **every**
line it writes. Since CLI contract 3 the CLI
accepts **exactly** the version it advertises; it carries
unknown-to-a-renderer types through untouched, as before.

Consequences worth knowing:

- **v1 extension streams are rejected.** The manifest loader is what makes that
  safe: an extension only reaches the parser if its manifest declares CLI
  contract 3, and contract 3 requires an SDK that reads this variable. A v1 line
  therefore means the stream contradicts the manifest, not that the extension is
  merely old — and interpreting it would be guessing which half is true. (Before
  contract 3 the CLI accepted both, because rejecting on version would have
  dropped a whole job's output — logs and result included — for an extension
  that predated the advertisement.)
- Shell extensions that emit JSONL by hand must stamp `"v":2`. The
  `bin/putnami-jsonl.sh` helpers of the shell-extension sample
  (`tooling/samples/shell-extension`) do.
- **The hook summary wire is a different protocol.** A `preBuild`/`onInstall`
  hook reports its exports and assets on a channel of its own, pinned at
  `"v": 1` (see [07-extensions.md](07-extensions.md#prebuild-hook)) and outside
  this ladder: hook binaries must not negotiate `PUTNAMI_RUNTIME_EVENTS` for it,
  and everything above about "exactly the version it advertises" describes job
  streams only.
- Precedence is last-wins over `os.Environ()`: the CLI's advertisement is
  appended after inherited values, context variables, caller-supplied
  `extraEnv`, and manifest `tasks.<name>.env`. It is therefore authoritative:
  an outer `putnami` run, an operator, a manifest, or a caller cannot override
  the runtime event version parsed by this CLI.

### Result Extraction

- The `result` event provides the canonical job outcome.
- If no `result` event is received, the subprocess exit code determines success/failure.
- Stderr is captured as a fallback error message.
- Status values are normalized: `"succeeded"` → `"success"`, `"failure"`/`"error"` → `"failed"`, `"skip"` → `"skipped"`.

### Template Variables

| Variable | Resolves To |
|----------|-------------|
| `{workspaceRoot}` | Absolute path to workspace root |
| `{projectRoot}` | Absolute path to project directory |
| `{extensionRoot}` | Absolute path to extension directory |
| `{outputRoot}` | Job output directory (`.putnami/out/{project}/~{command}`) |
| `{cacheRoot}` | Per-workspace mutable scratch dir (`.putnami/cache/`), distinct from the machine-global content-addressed store |
| `{selectedProjects}` | Comma-separated selected project names for workspace-once jobs |
| `{selectedProjectIDs}` | Comma-separated selected project IDs for workspace-once jobs |
| `{selectedProjectPaths}` | Comma-separated selected project paths for workspace-once jobs |
| `{selectedProjectRoots}` | Comma-separated selected project roots for workspace-once jobs |
| `{extensionRuntime}` | Resolved extension runtime executable (`.exe` on Windows), for a task or a provider command (`cache-provider`, `runner-provider`, `session-reporter`) whose manifest declares `runtime`; prepared and verified before the task or provider starts |
| `{runtimeOutput}` | Prepared-runtime destination; available only to `runtime.prepare` |
| `{invocationArtifactRoot}` | Non-secret private artifact root; available only to the producer, listed consumers, and finalizer of one `finalizes` relation |

The invocation root is also carried as typed job-context
`invocation.artifactRoot`; manifest arguments use the token so task binaries
receive the location explicitly. It is not inferred from cwd and is not copied
into task results, runtime events, or cache documents.

## Invocation-Scoped Resources

A pipeline that provisions something for the duration of one run — a container,
a socket, a short-lived credential — declares it as an `invocation`-scoped
output and pairs it with a `runOn: finally` finalizer (see
`protocols/extension/doc/07-lifecycles.md`). The scheduler executes that
relation as follows.

**Private scratch.** Before the producing step starts, the CLI creates
`.putnami/invocations/<invocationId>/` at mode `0700` with an `artifacts/`
subdirectory, and reserves each declared `sensitive` output at mode `0600`. The
mode is re-asserted after the step runs, so a provider that writes through a
temporary file and renames still ends up with an owner-only artifact. A
sensitive output that was reserved and never written fails the step with
`sensitive.artifact_missing`.

**Confinement.** A sensitive artifact's path and its bytes are matched against
everything the relation's tasks emit — event messages and payloads, result data,
error messages. A match is redacted on the live stream and fails the task with
`sensitive.leak_detected`, so the value never reaches a cache entry, a session
record, or telemetry. Bytes are sampled under a bounded budget — 64 KiB per
artifact, shared across a sensitive artifact that is a directory, which is also
walked to a bounded entry count and depth — so the guard never costs I/O
proportional to the artifact. When a bound stops the guard from covering an
artifact completely it warns, naming the declared artifact and its provider (not
the private path), because bytes it did not read cannot be redacted.

**Cache identity.** A consumer's cache key folds in the producing action's
digest — derived from the producer's declared inputs, never from what it
produced. The producer starts when its first consumer misses the cache, at the
key that consumer computes when it starts, after every task that can move it
(ADR 0129): when every consumer in the frontier is served from the cache, the
producer and its finalizer are both skipped, and a consumer that misses runs
after the producer finished. A false or invalid `finalizes.pruneIf`, read under
the params the producer receives and its command's flag defaults, starts the
producer as an ordinary step.

**Exactly once.** Producer start arms the finalizer. It runs once when the
consumer frontier becomes terminal, and once at the end of the run otherwise —
consumer failure and cancellation included. After cancellation it receives an
independent, bounded cleanup context, so cleanup does not inherit the
cancellation that made it necessary. A failed setup blocks its consumers with
`sensitive.setup_failed` instead of the generic dependency-failure message,
including under `--continue-on-error`. A failed finalizer is reported with
`sensitive.finalizer_failed` and does not change the run's outcome.

**Crash recovery.** Each invocation writes a non-secret lease —
invocation id, pid, provider, action digest, creation time — that survives a
`SIGKILL`. Before provisioning, the next invocation reaps every scratch whose
lease has no live owner and reports each as `sensitive.lease_reaped`; there is
no GC interval to wait for. A lease carries only those five scalars, so it is
safe to stamp onto external resources as a label and to match orphans by.

## Cache Integration

Cache is checked during job execution (see [10-caching.md](10-caching.md) for full details):

1. **Hash computation** — Build a SHA-256 key from extension, task, project, params, file contents, env vars, and upstream hashes.
2. **Lookup** — Check if the hash exists in the store.
3. **Hit** — Restore the cached result and output files. Skip subprocess execution.
4. **Miss** — Execute the subprocess normally.
5. **Store** — On success, save the result and output directory to the cache.

Cache is disabled automatically in watch mode, or explicitly with `--no-cache`.
`--no-cache-projects <selector>` disables it for the named projects and their
planned dependents only, so a selection's dependency closure keeps its cache.

## Dry Run and Plan Modes

- **`--plan`** — Show the execution plan (projects, jobs, dependencies, cache status) and exit without running.
- **`--dry-run`** — Show the plan with a "dry-run mode" header and exit.

Both modes display a table grouped by project, followed by plan metrics:

```
  my-lib
    build~generate               MISS
    build~transpile              MISS  [deps: my-lib:build~generate]

  my-app
    build~generate               MISS
    build~transpile              MISS  [deps: my-app:build~generate, my-lib:build~transpile]

  4 jobs  ·  3 edges  ·  2 projects
  by command: build 4
```

The metrics line reports the DAG node count, dependency-edge count, and distinct
project count; `by command` breaks the node count down per root command. These
numbers make plan-shape changes (e.g. pruning deterministically-skipped nodes)
measurable across runs.

With explicit machine output, both modes preserve the same semantics without
printing this table. `--output=json` emits one successful result envelope with
`plan`; `--output=jsonl` emits one terminal `plan:end` record with the same
typed plan. Neither claims `run`, `session:end`, or a session artifact. A no-op
such as an empty `--impacted` selection is still one valid document with
`metrics.tasks: 0` and `tasks: []`, so automation can enforce non-empty work
without parsing “No jobs matched”.
