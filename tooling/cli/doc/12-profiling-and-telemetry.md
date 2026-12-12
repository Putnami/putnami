# Profiling and Telemetry

## Profiling

The CLI supports performance profiling via the Chrome Trace Event Format. This produces a JSON file that can be visualized in `chrome://tracing` or compatible tools (Perfetto, Speedscope).

### Usage

```bash
putnami build --all --trace-profile trace.json
```

This generates `trace.json` alongside normal execution. The file contains timing data for every job and phase.

> `--profile` selects the deployment profile (`dev`/`test`/`production`).
> Passing a path to `--profile` is a hard usage error that points you at
> `--trace-profile`.

`--trace-profile` also prints a scheduler tuning report to the console — the selected parallelism, the critical path (longest dependency chain by duration), and ready wait per command — so common questions can be answered without loading the trace or running external analysis scripts. The same report is available in `--debug` runs and is persisted to each session's `session.json` under `scheduler`.

### What Gets Profiled

| Event | Category | Description |
|-------|----------|-------------|
| Job execution | `job` | Start and end of each job subprocess, with status and duration |
| Phases | `phase` | Named phases within jobs (e.g., `compile`, `link`, `test`) |
| Cache hits | `cache` | Instant events marking cache hits |
| Coalesced misses | `cache` | `cache-coalesced` instant events marking work published by a sibling process |
| Errors | `error` | Instant events for failures |

### Chrome Trace Format

The output follows the Chrome Trace Event Format (JSON Array):

```json
[
  {"name":"my-lib:build~generate","cat":"job","ph":"B","ts":0,"pid":1,"tid":1,"args":{}},
  {"name":"compile","cat":"phase","ph":"B","ts":50000,"pid":1,"tid":1},
  {"name":"compile","cat":"phase","ph":"E","ts":300000,"pid":1,"tid":1},
  {"name":"my-lib:build~generate","cat":"job","ph":"E","ts":800000,"pid":1,"tid":1,"args":{"status":"success","duration":"800ms"}},
  {"name":"cache-hit","cat":"cache","ph":"i","ts":100000,"pid":1,"tid":2,"s":"t","args":{"job":"my-app:build~generate"}},
  {"name":"process_name","ph":"M","pid":1,"args":{"name":"putnami"}},
  {"name":"thread_name","ph":"M","pid":1,"tid":1,"args":{"name":"my-lib:build~generate"}}
]
```

### Phase Types

| Phase | Code | Description |
|-------|------|-------------|
| Begin | `B` | Start of a duration event |
| End | `E` | End of a duration event |
| Complete | `X` | Duration event with `dur` field |
| Instant | `i` / `I` | Point-in-time event |
| Metadata | `M` | Process/thread naming |

### Thread Assignment

Each job gets a unique thread ID for clear parallel visualization. Thread IDs are stable per job key — the same job always appears on the same trace lane. Metadata events provide human-readable thread names.

### Viewing Traces

1. Open `chrome://tracing` in Chrome.
2. Click "Load" and select the trace JSON file.
3. Use the timeline to zoom, pan, and inspect events.
4. Click events to see detailed metadata (status, duration, args).

Alternative: open the trace in [Perfetto UI](https://ui.perfetto.dev/).

### Analyzing Performance

Common patterns to look for:

- **Long critical path** — The longest chain of sequential dependencies determines minimum build time.
- **Idle workers** — Gaps between jobs indicate insufficient parallelism or unbalanced pipelines.
- **Cache effectiveness** — Instant `cache-hit` events show skipped work. Few hits suggest cache key issues.
- **Cross-process deduplication** — `cache-coalesced` events and job-end status `coalesced` show cold misses computed by a sibling process instead of duplicated locally.
- **Slow phases** — Drill into job phases to find bottlenecks (compilation, type-checking, linking).

## Per-task Fixed-cost Instrumentation

Every terminal job has a compact row in `session.json` under `jobs`. The same
rows are returned by `putnami sessions inspect <id> --output=jsonl` at
`metadata.jobs`; text inspection renders the task kind, task wall, and startup
overhead without requiring callers to reconstruct them from the event stream.

| Field | Unit | Meaning |
|---|---:|---|
| `jobs[].taskKind` | label | Underlying extension task (`lint-format`, `build-generate`, `test-run`, etc.), stable across projects that run the same task. |
| `jobs[].taskWallMs` | ms wall | Scheduler wall around the whole task: lookup/restore/coalescing, hooks, every subprocess attempt, and result storage/publication. This is not startup overhead or CPU time. |
| `jobs[].spawnToFirstEventMs` | ms wall | Immediately before subprocess `Start` through parsing its first valid runtime JSONL event, before path mapping or renderer work. Measures fork/exec, wrapper, runtime startup, and extension initialization before useful protocol output. |

`spawnToFirstEventMs` is omitted when the job did not produce a first event:
cache hits and coalesced results do not spawn, and an eventless or pre-spawn
failure has no latency to report. Zero is therefore a real sub-millisecond
observation after millisecond rounding, not the missing-value sentinel.
Instrumentation uses one monotonic timestamp at spawn and one at the first
event; it performs no per-event work after that first observation. When retries
occur, the row retains the first attempt that emitted a valid event, even if a
later attempt is eventless; `taskWallMs` covers all attempts. Every planned job
gets exactly one terminal row, including drained, stuck-DAG, and never-started
cancellations.

## Orchestration Cost

A run reports where its orchestration time and CPU went, in `session.json` and
in its `--output=json` result under `run.orchestration`. The report is
information, in any workspace: it fails nothing.

**Orchestration** is the CPU a run spends on anything but the tools its jobs
run:

- the CLI process that runs the engine, its own CPU;
- each extension process without its children: a job built on the extension
  SDK reports its own CPU in its result (`processReport.selfCpuMs`), apart from
  the CPU of the processes it started;
- the control processes: an extension process the engine starts for anything
  but a job, such as a runtime handshake, the workspace probe, a hook or a
  provider, with the descendants it waited for;
- the CLI starts made by jobs, such as a registry credential;
- git, started by the engine or by an SDK job.

The tools a job runs, `go`, `bun`, `tsc` and what they start, are not
orchestration, and neither is the git a tool runs itself, such as
`go build -buildvcs`.

| Member | Meaning |
|---|---|
| `run.orchestration.phases[]` | Wall of each engine phase the run entered: `workspace-load`, `runtime-sync`, `probe`, `selection`, `plan`. |
| `run.orchestration.processes[]` | Processes started by `origin` (`engine`, or `jobs` built on the SDK) and `kind` (`job`, `batch`, `control`, `cli`, `git`, `other`), with the CPU of those that exited before the run ended. |
| `run.orchestration.git[]` | Git calls by origin and subcommand (`rev-parse`, `ls-files`). |
| `run.orchestration.cpu` | `engineMs`, `extensionMs`, `controlMs`, `cliMs`, `gitMs`, their sum `totalMs`, the run's whole CPU `runMs` (the CLI process and every child it waited for), `sharePermille` (`totalMs` over `runMs`, in thousandths, present exactly when `runMs` is above 0) and `perTaskMs` (`totalMs` over the selected tasks). `unreportedProcesses` counts the job processes that reported no CPU of their own: a runtime not built on the SDK or on a version of it that reports, an interactive job, or an SDK job that exited before writing its result. |
| `run.orchestration.capacity` | `cpus` (the CPU capacity admission charges ceilings against), `workers`, and `samples[]` every `intervalMs` from the run's start to its end: `grantedCpus`, the sum of the CPU ceilings of the subprocesses running (serve steps aside, since they reserve no CPU), and `loadCenti`, the one-minute load average times 100 (absent where the platform reports none). `peakGrantedCpus` and `peakLoadCenti` are the peaks; a long run keeps at most 512 samples by keeping every other one and doubling `intervalMs`. The load is the machine's, so it counts what else runs there. |
| `tasks[].orchestration` | Per task: `keyMs` (computing its cache key), `lockWaitMs` (waiting for a cache lease another process held, or for its task-output locks) and `restoreMs` (restoring a cache entry; for a remote entry, its lookup and the wait for the remote lease too). A step the task never entered is absent. |

The counts come from the processes themselves rather than from an outside
poller: the engine and the SDK start every process through one ledger
(`go.putnami.dev/sdk/extension/procstat`), and an SDK job writes its ledger in
its result. The first run of a CLI process covers the process since it started,
its bootstrap included; a later run in the same process, as `cache verify` and
an impact plan start, covers its own share only. Process CPU is measured where the platform reports
it (`getrusage` on Unix); elsewhere `cpu` is absent. A long-lived process still
running when the run ends, such as a cache provider, is counted but its CPU is
not. The `sysctl` probes the CLI runs on macOS to read the machine go around
the ledger and are not counted.

`--trace-profile`, and `--debug`, print the report after the scheduler summary:

```text
  Orchestration CPU: 23s of 1m35s (24.4%) · 1s per task (engine 14s · extensions 425ms · control 2s · cli 4s · git 466ms)
  Engine phases: workspace-load 49ms · runtime-sync 15s · probe 3s · selection 4ms · plan 14ms
  Processes (engine): job 12 · control 56 · git 35 · other 65
    git: diff 1 · ls-files 12 · rev-parse 18 · show 1 · status 2 · symbolic-ref 1
  Processes (jobs): cli 7 · git 1 · other 12
    git: ls-files 1
```

### Checking the counts

`tooling/cli/scripts/check-orchestration-counts.sh <putnami arguments>` runs
`./putnamiw` under `strace -f -ttt`, with a `git` shim first on `PATH` that logs each
call and runs the real git, and prints the counts each side saw:

```bash
tooling/cli/scripts/check-orchestration-counts.sh lint,test,build --projects /protocols/runtime --no-cache
```

From the trace it counts the processes whose first `execve` happens while their
parent is the CLI process or a job process (a child of the CLI started with
`--putnamiContext`), and compares them with `processes[]`; those whose
program is `git` it compares with `git[]`, and the shim log bounds the engine's
git calls from above. A process is a pid and the clone that returned it, since
a long run reuses pids. A process a tool started is in neither. The processes the CLI starts after the
session is settled, such as the git reads of the run report, are left out by
their trace time.

### Hot path budgets

The budgets of the CLI's hot paths are thresholds of the feature
`cli/hot-path-budgets` (`tooling/cli/features/hot-path-budgets.json`, spec
`tooling/cli/specs/hot-path-budgets.json`): the processes that listing the
projects, an impacted selection, planning, a cold run and a fully cached run
start, the file contents input hashing reads, and the heap objects each
allocates per project or per task, on a generated workspace of 60 projects.
`internal/cli/e2e/orchestration/budgets_test.go` measures each one and
publishes the value through `spectest.ObserveMeasurement`; the spec gate of a
run that tests and validates `/tooling/cli` compares it with the budget, and a
missed one fails the run with a `features.objective_missed` finding that names
both. A change that raises a budget raises it in the feature declaration and in
the spec sentence that states it, and says why in its pull request.

### Garbage collection

Every `putnami` process, the engine and the ones it starts, collects garbage at
200 percent (`debug.SetGCPercent`) unless `GOGC` is set, which then decides as
it does for any Go program; `GOMEMLIMIT` keeps its meaning. Other programs the
engine starts are not affected, but a `GOGC` a user exports reaches every Go
program among them. On unchanged runs of `lint,test,build,validate --all` of
this repository, against Go's default of 100, the engine's CPU fell from 35.8 s
to 31.3 s and its peak resident memory rose from 474 MB to 742 MB. A machine
short of memory sets `GOGC=100`, or a `GOMEMLIMIT`.

## Orchestration Counts

The tests in `tooling/cli/internal/cli/e2e/orchestration` hold the orchestration
counts of this repository under ceilings. They are tests of this repository: they run
when Putnami changes, never in a consumer workspace, and no consumer pull request
fails because of them. Wall times are not tested; they are read from the tooling
bench.

Each test runs the real CLI in a fixture workspace and reads the counts from its
`run.orchestration` report (`clitest.RunCounts`). The engine's fixture
(`clitest.CountsFixture`) runs trivial `/bin/sh` tasks, so what it starts is the
engine's alone. Its writing variant (`clitest.WritingCountsFixture`) keys each
task on its project's Git candidates and writes a report under the ignored
`.putnami`, so its counts show that such a write lists no candidate again.
The engine reads the index and the untracked files in-process,
so a listing is counted as an in-process read of the cut
(`git.InProcessCutReads`), and a git call only where the reader steps aside.
Each extension's fixture loads the extension from this tree with
one small project it serves, and runs on one worker from no task history
(`clitest.ForgetTaskHistory`), so its tasks run in the same order every time:
with a history, ready tasks dispatch longest first by the durations earlier
runs measured under the machine's load. The Go and TypeScript fixtures declare this repository's
registries: the engine, or a job that resolves a registry credential itself,
starts the CLI of the run, which answers with no token, so the start is counted
and nothing leaves the host. The Go fixture's engine materializes the module
origin's credential once for the run (`engine cli 1`), and its jobs start no CLI.

The counts are the same on a developer's machine, in a Putnami job and in CI:

- Each test unsets every variable an outer run may set, each `PUTNAMI_*`
  variable but `PUTNAMI_HOME`, `CI` and the `GITHUB_*` variables
  (`clitest.UnsetHostRunEnvironment`). The extension cases set the values an
  outer run would first, so a variable the helper misses fails them.
- The engine probes each candidate of a pinned toolchain until one answers
  with the pinned release, and each probe is an `other` process. An extension
  case sets `GOROOT` to the Go release this repository builds with and puts its
  pinned tools first on `PATH`, so the first candidate answers whatever else
  the host's `PATH` holds. The cases run in a Putnami home of their own,
  with empty `toolchains`, whose artifact store keeps the runs' records. The
  machine's pinned Go and Bun stay where it keeps them: each names its own
  executable through its probe's `self`, so it answers from a record once
  probed, and the runs a case counts after its first run probe nothing.
  A dispatcher, which names another file, is probed once per run, so a case
  is skipped when the host's Go or Bun is a script or a hard link.
- Nothing leaves the host. A case is skipped when a program it runs is not on
  `PATH`, when a path of this tree it reads is not installed, or when a tool its
  extensions would otherwise download is neither where they look for it first
  nor under the machine's Putnami home: Go's lint tools, Rust's
  `cargo-nextest` and `cargo-llvm-cov` (on `PATH` first, as `@putnami/rust`
  looks for them), and the pinned Bun (the `bun` on `PATH` when it is that
  release). The integrations read the graph export their tool writes in CI
  (`bazel-graph.json`, `pants-graph.json`, `moon-graph.json`) or the
  manifests, so no case runs Bazel, Pants, moon, Turborepo, Nx or Rush.

Where the cases run: Contributor CI provisions Go (`actions/setup-go`), the
pinned Bun (`oven-sh/setup-bun`), uv (`astral-sh/setup-uv`), from its
restored cache the Go lint tools under `~/.putnami/tools/go`, and the
toolchains `putnami.lock.json` pins, which `putnami install` installs; it
fetches no language package offline. Its nightly gate selects every project; then the engine tests run, and so do the sdd,
cloud, shell (`bash` and `make` of the runner), Bazel, Pants, moon,
Turborepo, Nx and Rush cases; the Go case runs when the restored tool cache
holds `~/.putnami/tools/go`; the TypeScript, clientgen and web cases run once
the gate's install has provisioned the pinned Bun and the repository's
`node_modules`; the Rust case is skipped, since that workflow installs no Rust
toolchain. It runs where `cargo` and the Rust test tools are on the machine.

Every extension built here is either the subject of a case, by its
`extensions`, or listed in `skippedExtensions` with the reason it holds no
count; `TestEveryExtensionBuiltHereIsCounted` walks the `putnami.extension.json`
files of this tree and fails on an extension in neither list. The cases count
Go, TypeScript, sdd, clientgen,
Rust, `@putnami/application` and `@putnami/web` (the hooks of a TypeScript
build), `@putnami/cloud` (`validate`), the sample `sample/shell-extension`
(`test`), and the Bazel, Pants, moon, Turborepo, Nx and Rush integrations
(`validate`, their graph check). The skipped ones and why:

- `@putnami/python`, `@putnami/java`, `@putnami/dotnet`, `@putnami/dart`,
  `@putnami/swift` and `@putnami/ruby`: their tasks run a toolchain
  Contributor CI does not provision (Python's resolve ruff and pytest from the
  package index).
- `@putnami/php`: the pinned PHP is installed, but its lint and test tasks run
  PHPStan and PHPUnit from `vendor/bin`, which Composer fetches from Packagist.
- `@putnami/dev`: its commands are interactive and print no run report, and it
  declares no hook or provider, so the fixtures that load it hold no process it
  starts.
- `@putnami/github-collaboration`, `@putnami/gitlab-collaboration`,
  `@putnami/jira-collaboration`, `@putnami/linear-collaboration`,
  `@putnami/local-collaboration` and `@putnami/memory-store`: providers with no
  command or task, which no run plans.
- `@putnami/events`: no command, task or hook.
- `@putnami/analytics`: its manifest names its extension dependencies under no
  CLI contract, so a workspace that loads it from this tree skips it.
- `@putnami/scaffold`: its task compiles its runtime with this repository's
  `go.work`, which a fixture workspace does not have.
- `@putnami/contributor` and `@putnami/observe`: their commands print their own
  output in place of the run's result, so no orchestration report is read.

The sources, manifests, prepare scripts and embedded profiles of the counted
extensions, the framework sources the web hooks import, and every extension
manifest, are inputs of `@putnami/cli`'s test task, so a pull request that changes one runs these tests again.

| Count | What it is | How it is lowered |
|---|---|---|
| Git calls per job | The engine's git calls on runs of 6 and 15 tasks, each on the default store under a home of its own, whose difference, what 9 more jobs cost, is held under a ceiling of 0; the git calls of the SDK jobs, by subcommand. | The engine reads the tree once per run and hands its facts to jobs in the job context; a job reads them there instead of running git. The engine reads the index and the work tree in-process, and asks Git only for objects, `status`, refs and the states its reader does not read; a run of the unchanged workspace answers those from the input record while their witnesses hold, and starts no git process. |
| Processes started by planning an unchanged workspace | Every process `--dry-run` starts on the workspace: git, toolchain probes, control processes. A plan reports no `run.orchestration`, so the test reads the process-wide ledger around it (`clitest.PlanCounts`). The engine's fixture also holds a whole run of the unchanged workspace, every task found in the cache. Each extension's plan is its git calls alone: a runtime handshake, a toolchain probe and an input-resolve answer are read from what the runs before recorded, and the workspace snapshot answers for the workspace probe, whether its toolchains are Putnami home releases or system toolchains that name their own executable. | A probe or a read that does not depend on the change is answered from what the run already knows, or from state kept between runs. |
| Tasks a second run executes | The tasks a run of the unchanged workspace executes once a first run, on every worker in the order its tasks take there, filled the cache, read from its task records (`clitest.ExecutedTasks`). The Go, TypeScript, sdd and clientgen cases execute none, but the tasks a case names as never served from the cache, each with its reason; the sdd checks of the proposed squash message and the coverage ratchet are keyed on the message and the change history they read, and execute none either. A library's `build~infra` skip is cached as the manifest's absence. A `--no-cache` run stores nothing, so a run after it is served from what the runs before it stored. | A key reads only what the tree holds: a fixture ignores `.gen` as `putnami init` writes it, which also ignores Python's `__pycache__` and `*.egg-info`, no lint rewrites what another task generated, and a fixture's sources are written as its lint formats them, since a lint that fixes a source changes the tree the next run reads. |
| Work of the run after a cold run | Without the machine process, the plans the run computes (`planner.PlansComputed`), the task keys it derives (`cachekey.KeysComputed`), the file contents it reads, by path (`fileindex.ObserveReads`), and its `run.orchestration` ledger, on the Go case's `test,build`: a cold run, then two unchanged runs, each a file-index margin after the one before. The run right after the cold run does the work of the run after it, but for what `afterColdRunLedger` lists with its reason: every task is keyed again, since the cold run wrote outputs after the stats it kept, some of which no key reads, the outputs are digested once more, and Git's status and ignored listing are read once more, since the cold run's writes moved the project directory they are witnessed by. The run after it keys no task: it looks each up at the key the run before kept (`.putnami/kept-keys`). A run records only what is older than its clock by the file index's margin, and the clock is read when it starts, so what a run writes is first recorded by the next one. | Work the run after a cold run does that the one after it does not is state the cold run leaves for it, or a cost listed in the ledger with the correctness reason that requires it. |
| CLI starts per job | The `putnami` processes the SDK jobs start, such as a registry credential a job resolves itself. The Go fixture's jobs start none: a task declares `nativeRegistryCredential`, and the engine materializes it once per origin and per 4-minute window, which its own ledger counts. | The engine materializes what jobs ask the CLI for once per run and hands it to them. |
| Extension processes per run | The job, batch and control processes the engine starts. | Ready tasks share a batch process, or one extension process runs many jobs. |
| Engine cost per task | The CLI process's own CPU, and the heap objects and bytes it allocates, per task on 300 and on 1,200 trivial batchable tasks run with `--no-cache` on four workers, each the least of three runs after a first one. The test fails when the CPU per task grows 1.5 times from the smaller plan to the larger, and when the objects or bytes per task on the larger plan move more than 1.25 or 1.5 times, either way, from their committed baselines. | Work the engine repeats per task or per pending candidate is done once per run, or once per job. |

Each extension case holds two ceiling ledgers, one line each: the run with
`--no-cache`, every task executed, and the plan of the unchanged workspace. A
case then runs the unchanged workspace once more, from the cache, and holds the
tasks it executes. A
ledger names every process kind the engine started, its git calls by
subcommand, then the CLI starts and git calls of the jobs. The tools jobs run
(`go`, `bun`, `cargo`) are the jobs' work and are left out.

Each count of a ledger is a ceiling: a run passes when every count is at or
below it, and a count the ceiling does not name has a ceiling of 0. A pull
request that lowers a count edits no test; a ledger check logs a ledger below
its ceiling, which a later change may lower. A pull request that raises a count
raises its ceiling in the same pull request and says why next to it, in one
short comment. When a test fails, it prints the ledger it got and each count
above its ceiling.
The engine cost test reads no time against a fixed threshold: a host's speed
and load change the engine's CPU per task by a factor of three on the same
tree, so an absolute time means nothing across machines. Two readings stand
for the engine's cost instead, and neither moves with the host's speed or
load:

- The growth of the engine's CPU per task from the smaller plan to the larger
  is a ratio of two readings of the same host and run. An engine whose work
  per task is the same on any plan reads below 1.4 on a 4-core Linux
  container, most often below 1.0, and work repeated for each pending task
  reads 1.6 to 2.3.
- The heap objects the engine allocates per task on the larger plan, and
  their bytes, count its work, whatever the host's speed or load: the same
  tree reads the objects within 4 % and the bytes within 25 % on an idle
  host, on one that runs three times as many busy threads as it has CPUs,
  with coverage or without, and with another `GOGC` or a longer `TMPDIR`.
  The test holds the objects within 1.25 times their committed baseline and
  the bytes within 1.5 times theirs, either way. Work added to every task
  alike raises them: a regression that builds and encodes a task's whole
  context again for each completed task adds few objects but 1.8 times the
  bytes. Unlike a ceiling, a count that falls past its margin also fails the
  test: the change that lowers it lowers the baseline, so the margin keeps
  its meaning. A change that moves a baseline says why next to it.

The test runs the engine with `GOMAXPROCS` 4, since a Putnami job sets it to
its CPU budget and the engine's CPU depends on it. The race detector
multiplies the CPU, so a run with `-race` skips that test.

## Qualifying memory across runner substrates

`session.json` supplies comparable memory facts; it does not declare what backs
runner scratch space. Substrate qualification belongs to the runner owner; the
CLI owns only the session facts. Use this procedure so the qualification itself
is repeatable:

1. Create an immutable campaign manifest containing the Putnami commit, merge
   base, runner image and toolchain revisions, cache seed, the literal workload
   command and selection, and the complete list of `--max-parallel` widths. The
   list must include width `1` as the attribution control and every candidate
   production width. Use the same manifest bytes for both substrate cohorts.
2. Have the runner owner declare each cohort `block-backed` or `memory-backed`
   from its trusted infrastructure configuration. Do not derive the declaration
   from mount names, filesystem type, `memory.stat`, PSI, or another heuristic;
   this CLI contract contains no scratch-backing field.
3. For every declared substrate × width cell, start from the same pinned cache
   state and run the same literal command, changing only the runner cohort and
   width. For example, a gate workload keeps the same `<jobs>` and `<selection>`:

   ```bash
   ./putnamiw <jobs> <selection> --max-parallel <width> --enforce-coverage
   ```

   Alternate substrate order and retain at least five completed trials per cell
   so one warm host or noisy neighbor does not become the conclusion. Record
   failed and aborted trials; do not silently replace them with successful ones.
4. Preserve the campaign manifest and the complete
   `.putnami/sessions/<id>/` directory for every trial, including `plan.json`,
   `events.jsonl`, and `session.json`. This keeps workload identity, outcome,
   execution MaxRSS, scheduler decision, and environment facts reviewable
   together instead of copying selected numbers into an untraceable table.
5. Compare like-for-like cells by width. Report run wall and outcome;
   `executions[].maxRssBytes`; capacity and its provenance; closing
   current/anon/file/shmem gauges; the cgroup-lifetime peak; windowed memory
   events; and scoped PSI deltas. Keep `fileBytes` inclusive of `shmemBytes`,
   keep host PSI separate from cgroup PSI, and label absent facts as unknown.

The decision rule is conservative: session facts are observation, not a new
scheduler input. Do not change admission, worker sizing, disk/output
reclamation, or scratch policy until the paired campaign demonstrates a
reproducible defect under the pinned workload. If it does, a separate reviewed
issue owns the policy change, success threshold, rollout, and rollback; the
qualification campaign remains its evidence rather than enforcement hidden in
the telemetry producer.

## Telemetry

Putnami collects a minimal, anonymous usage record to improve the CLI. It never
collects code, paths, project names, environment variables, error text, user
identity, or any identifier. The public disclosure and rights information live
at [`putnami.dev/docs/concepts/cli-telemetry`](https://putnami.dev/docs/concepts/cli-telemetry).
[ADR telemetry-counts-ci-and-agent-runs-and-sends-no-identifier](adr/telemetry-counts-ci-and-agent-runs-and-sends-no-identifier.md)
records why.

### Enablement and opt-out

Telemetry is on by default for every job run and for `putnami init`:
interactive, scripted, in CI, or under a coding agent. The first run that
records on a machine prints a one-line notice on stderr, whether stderr is a
terminal or not, so a CI log or an agent transcript shows it, and records its
timestamp locally. It is not a consent prompt: the documented basis is
legitimate interest, and users can object at any time.

The effective state is resolved in this order:

1. An explicit `putnami telemetry on` or `putnami telemetry off` setting.
2. `DO_NOT_TRACK=1` or `PUTNAMI_TELEMETRY=off|0|false` to disable; `PUTNAMI_TELEMETRY=on` to enable.
3. Otherwise, telemetry is enabled by default.

`putnami telemetry status` prints the effective state, the rule that decided
it, and the `ci` and `agent` values of the current environment.
`putnami telemetry off` deletes buffered events (including a temporary
delivery handoff), the week and month markers, and the armed first runs.

### What is collected

| Event | Closed, collected fields |
|-------|--------------------------|
| `session:start` | Names of the requested commands that Putnami's own extensions declare; project and job counts; presence-only booleans for `impacted`, `coverage`, `output`, `no-cache`, `projects`, and `watch`; `interactive`; `ci`; `agent` |
| `session:end` | Success; duration in milliseconds; `interactive`; a failure-only `errorCategory` of `usage`, `auth`, `api`, or `failure`; `ci`; `agent`; `firstOfWeek`; `firstOfMonth` |
| `first-run:outcome` | `command`, which is `init` or `serve` (`cliusage.FirstRunCommands`); `success`; `ci`; `agent` |

`first-run:outcome` is the one event outside a session. The notice run arms
both first runs in the config (`firstRunsPending`), and the first report of
each command disarms it, so a machine reports each first run once. A machine
that saw the notice before the field existed reports none. An init succeeds
when it exits 0, including an init that skips inside an existing workspace. A
serve succeeds on the first `ready` claim of one of its serve steps, in a
watch iteration or in a run that a supervisor started with `--serve-env -`. A
run that is not supervised fails when it ends before any claim. A supervised
member run (`engine.SupervisedServe`) reports only its readiness: the
supervisor reports the failure of the whole system, so a member that fails
does not decide the machine's first serve. A `--dry-run` or `--plan` preview
is not a serve. A first run that cannot record, because an environment
variable turned telemetry off for that run, still disarms its command.

A serve keeps running after it is ready, so the run that reports the success
starts the bounded background drain at once. That drain waits for the consent
lock within its own two-second budget, so a drain of the same run that still
holds the lock can delay the success to the next job run. A serve failure is
sent with the rest of its run's buffer: before the run exits in CI or under a
coding agent, and by the next job run otherwise. An init outcome waits for the
next job run; a machine that runs no job after an init sends nothing.

The OTLP representation adds the event name, CLI version, OS, and
architecture. Every attribute is checked against a compiled-in closed
vocabulary before it is written or exported. No event carries an identifier.

`ci` names the CI provider whose documented variable is set:

| Variable | `ci` |
|----------|------|
| `GITHUB_ACTIONS` | `github-actions` |
| `GITLAB_CI` | `gitlab` |
| `CIRCLECI` | `circleci` |
| `BUILDKITE` | `buildkite` |
| `JENKINS_URL` | `jenkins` |
| `TF_BUILD` | `azure-pipelines` |
| `TEAMCITY_VERSION` | `teamcity` |
| `CODEBUILD_BUILD_ID` | `codebuild` |
| `BITBUCKET_BUILD_NUMBER` | `bitbucket` |
| `CI` or `BUILD_ID`, and none of the above | `other` |
| none of these | `none` |

`agent` names the coding agent whose documented variable is set:

| Variable | `agent` |
|----------|---------|
| `CLAUDECODE` | `claude-code` |
| `GEMINI_CLI` | `gemini-cli` |
| `CURSOR_AGENT` | `cursor` |
| `AGENT`, and none of the above | `other` |
| none of these | `none` |

A variable set to an empty, `0`, `false`, `no`, or `off` value counts as unset.
An agent that documents no variable of its own is `other` when it sets the
cross-tool `AGENT` variable, and `none` otherwise.

`firstOfWeek` and `firstOfMonth` say whether a session end is the machine's
first of the UTC ISO week and of the UTC month. The CLI
keeps the week and the month of its last session end in a file of their own,
which a released CLI never rewrites; they never leave the machine. Counting the session ends that say `true` counts
active machines per week and per month without an identifier.

The command vocabulary (`cliusage.Commands` in `protocols/telemetry`) lists the
eleven development verbs `@putnami/dev` declares and every public command that
an extension of the `@putnami` scope declares. The CLI records a requested
command only when it is in that vocabulary and a loaded `@putnami` extension
declares it public, as a command or as a verb. A command that only an
extension whose name is outside the `@putnami` scope declares is omitted, even
when its name matches one in the vocabulary. Only a name in the closed
vocabulary can leave the machine. A structured subcommand
(`putnami <group> <sub>`, such as `putnami cloud deploy`) runs without an
observer and records nothing; only a flat command, such as
`putnami cloud-deploy`, is recorded. A verb that a supervisor runs, such as
`putnami serve` handed to `@putnami/dev`'s `serve-up`, records the verb, with
the count of selected projects and one job. The receiver drops a record that names a
command outside the vocabulary, so a receiver that knows a new command must be
deployed before a CLI that sends it.

Runner memory capacity, cgroup gauges/events, PSI, execution MaxRSS, workload
widths, and scratch-substrate declarations are **not** part of this anonymous
OTLP vocabulary. They remain local in `.putnami/sessions/<id>/session.json`
unless an operator explicitly preserves that session directory as a campaign
artifact.

### Local storage and delivery

Telemetry configuration and recorded events are stored in the user's home
directory:

```
~/.putnami-telemetry.json         # explicit state, notice timestamp, and armed first runs
~/.putnami-telemetry-periods.json # the UTC week and month of the last session end
~/.putnami-telemetry-buffer.jsonl # up to 1000 local events awaiting delivery
```

A buffer left from before any notice on the machine is deleted when the first
notice is recorded. A device identifier that an earlier CLI stored in the
configuration is removed by the next run, enabled or not, and never sent.

The CLI sends buffered events to the managed receiver at
`https://telemetry.putnami.dev`. `PUTNAMI_TELEMETRY_ENDPOINT` remains an
explicit override for controlled testing. Delivery is fail-silent, uses one
OTLP/JSON request with a two-second limit, and never changes the CLI result. It
uses **at-most-once delivery**: immediately before dispatch, the CLI atomically
hands the exact buffered batch off by removing it from local storage while
preserving events appended concurrently by the active run. This prevents a
receiver-accepted batch from being replayed after a fast CLI exit. The explicit
trade-off is bounded loss (at most the 1000-event local buffer) if the process
or transport fails after handoff and before the receiver accepts the request;
the CLI never retries that handed-off batch.

When the request is sent depends on the run. A run whose `ci` or `agent` is not
`none` sends its buffer, its own events included, before it exits, within the
two-second limit, even when a signal ended it: its machine may be reclaimed
once it exits. Any other run
sends the previous buffer in the background once its plan exists, never waits
for it, and leaves its own events for the next run.

The receiver adds each accepted record to OTel counters and keeps no event and
no database; see
[`sites/telemetry.putnami.dev`](../../../sites/telemetry.putnami.dev/README.md).

### Inspecting telemetry

```bash
putnami telemetry status
putnami telemetry show
putnami telemetry show --output=jsonl
putnami telemetry off
```

With `--output=jsonl`, `telemetry show` puts the buffered events under `data`
as an array at every count: `[]` when none is buffered.

The [Legitimate Interests Assessment](cli-telemetry-lia.md) records the purpose,
necessity, and balancing tests for this field set. It must be reviewed whenever
the allowlisted telemetry vocabulary changes.
