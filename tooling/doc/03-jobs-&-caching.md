# Jobs & caching

Extensions expose functionality through **commands** (the user-facing API) and implement it with **tasks** (atomic executable units). The CLI orchestrates tasks across projects and uses caching to avoid redundant work.

## Commands and tasks

A command is a user-facing operation (e.g., `putnami build`). Each command defines a pipeline of steps that reference tasks:

```json
{
  "commands": {
    "build": {
      "run": [
        { "id": "generate", "task": "build-generate", "dependsOn": ["^generate"] },
        { "id": "transpile", "task": "build-transpile", "dependsOn": ["generate"] }
      ]
    }
  },
  "tasks": {
    "build-generate": {
      "kind": "command",
      "command": "{extensionRoot}/bin/build",
      "args": ["generate"],
      "cwd": "{projectRoot}",
      "timeoutMs": 300000,
      "inputs": {
        "source": { "from": "project", "files": ["src/**/*.ts"] },
        "config": { "from": "project", "files": ["package.json"] }
      },
      "cache": { "enabled": true, "deterministic": true }
    }
  }
}
```

**Command fields:**

| Field | Required | Description |
| ----- | -------- | ----------- |
| `run` | **yes** | Pipeline step DAG |
| `description` | no | Human-readable description |
| `activationFiles` | no | File patterns that must exist for the command to activate |
| `flags` | no | CLI flags the command accepts |
| `priority` | no | Orders the contributors when several extensions provide the same command; all of them run (see [Command priority](04-extensions.md#command-priority)) |
| `quiet` | no | Suppress from job recap |
| `channel` | no | Execution channel for concurrency control |

**Task fields:**

| Field | Required | Description |
| ----- | -------- | ----------- |
| `kind` | **yes** | Execution kind (currently only `command`) |
| `command` | **yes** | Command to execute |
| `args` | no | Command arguments |
| `cwd` | no | Working directory (supports template variables) |
| `env` | no | Environment variables |
| `timeoutMs` | no | Execution timeout (default: 300000ms) |
| `inputs` | no | Input port declarations for cache invalidation |
| `outputs` | no | Output port declarations |
| `writes` | no | Resources written; conflicting accesses are serialized (see [Write-resource serialization](#write-resource-serialization)) |
| `reads` | no | Resources read; serialized against conflicting writers |
| `cache` | no | Cache policy (`{ "enabled": true }`) |

**Template variables** for `command`, `args`, `cwd`, and `env`:

| Variable | Description |
| -------- | ----------- |
| `{workspaceRoot}` | Absolute path to workspace root |
| `{projectRoot}` | Absolute path to project root |
| `{extensionRoot}` | Absolute path to extension package |
| `{selectedProjects}` | Comma-separated selected project names for workspace-once jobs |
| `{selectedProjectIDs}` | Comma-separated selected project IDs for workspace-once jobs |
| `{selectedProjectPaths}` | Comma-separated selected project paths for workspace-once jobs |
| `{selectedProjectRoots}` | Comma-separated selected project roots for workspace-once jobs |

## Pipeline steps

Each step in a command's `run` array references a task and declares its position in the DAG:

### Step fields

| Field | Required | Description |
| ----- | -------- | ----------- |
| `id` | **yes** | Unique step identifier |
| `task` | **yes** | Name of a task in the extension's `tasks` section |
| `dependsOn` | no | Step IDs or external references this step depends on |
| `with` | no | Input bindings passed to the task |
| `if` | no | Plan-time condition (excludes step from DAG when false) |
| `runOn` | no | Lifecycle condition: `success` (default), or `finally` with an explicit `finalizes` relation |
| `finalizes` | with `runOn: finally` | Invocation-resource producer and complete downstream consumer frontier |
| `optional` | no | If true, failure marks step as skipped instead of failed |

### Dependency references

The `dependsOn` field supports several reference types:

| Pattern | Meaning |
| ------- | ------- |
| `"transpile"` | Wait for step `transpile` in the same command |
| `"^generate"` | Wait for each upstream project's `generate` step of the same command |
| `"/workspace-install"` | Wait for the workspace-once command's `workspace-install` step |
| `"*generate"` | Wait for every other job that is the `generate` step, or belongs to the `generate` command |

The `^` prefix is the most common — it creates cross-project dependency chains so downstream projects wait for their dependencies to complete the same phase.

References resolve by **exact identity**: the step id a job *is*, within the
command the reference is written in (`*` additionally matches a command name).
Display names, internal plan names (`build~generate`) and synthesized
`project:name` keys are not addressable. A reference that matches no job by its
exact identity binds nothing: an upstream project that does not run the step
contributes no edge.

### Command barriers

Command-level `dependsOn` auto-plans prerequisite commands. Bare command names
are scoped to the same project:

```json
{ "publish": { "dependsOn": ["build"] } }
```

Use `!command` for a session barrier:

```json
{
  "publish": { "dependsOn": ["!lint", "!test", "!build", "!package"] },
  "deploy": { "dependsOn": ["!publish"] }
}
```

`!build` plans `build` across the current project selection and makes each root
step of the dependent command wait for every `build` leaf job in the final plan.
These are functional dependencies: if a barrier job fails, downstream
side-effecting jobs are skipped unless `--continue-on-error` is set.

A project adds `command` and `^command` dependencies of its own under
`commands.<command>.dependsOn` of its `putnami.json`, for its jobs alone: an
adopted monorepo keeps there the build order its tool declared.

```json
{
  "commands": {
    "build": { "dependsOn": ["^build"] },
    "test": { "dependsOn": ["build", "^build"] }
  }
}
```

`build` waits for the project's own build and `^build` for the build of every
project it depends on, directly or transitively. Any other form, such as
`!build` or `build~tsc`, is refused when the file loads. `putnami test` on such
a project plans its build too, a change that reaches an upstream build selects
the project's test, and the order reaches the cache key: a change to the inputs
of an upstream build moves the key of the test that waits for it.

### Embedded flags

Append flags after a dependency reference to request a specific subset of work:

```json
"dependsOn": ["^build --generate"]
```

The planner splits each string on whitespace — the first token is the reference, the rest are forwarded as arguments. When multiple steps schedule the same dependency with different flags, the planner upgrades to an unrestricted execution so the result satisfies all dependents.

### Task-level upstream dependencies

When a `^` ref matches a step in the current pipeline, the planner emits only that individual task for each upstream project — not the full pipeline:

```json
{
  "commands": {
    "package": {
      "run": [
        { "id": "generate", "task": "build-generate", "dependsOn": ["^generate"] },
        { "id": "transpile", "task": "build-transpile", "dependsOn": ["generate", "^transpile"] },
        { "id": "docker", "task": "package-docker", "dependsOn": ["transpile"], "if": "params.docker" }
      ]
    }
  }
}
```

Running `putnami package my-app` (where my-app depends on sdk which depends on utils):

- utils and sdk get only `generate` and `transpile` tasks
- my-app gets the full pipeline (generate, transpile, docker)
- No upstream docker tasks are scheduled

When the `^` ref does NOT match any step in the pipeline, the planner schedules the full command on upstream projects.

### Input bindings

Steps can pass data to tasks via `with`:

```json
{
  "id": "transpile",
  "task": "build-transpile",
  "with": {
    "target": { "value": "production" },
    "schemas": { "fromStep": "generate", "output": "schemas" }
  }
}
```

A step that reads the run's changed files gates on them and binds them from
the planner's context. This needs CLI contract 16:

```json
{
  "id": "test-race",
  "task": "test-race-exec",
  "dependsOn": ["test"],
  "activation": { "changedFiles": ["**/*.go", "!**/.gen/**"] },
  "with": { "changed-files": { "from": "context", "path": "selection.changedFiles" } }
}
```

The step is planned only for a project that owns a changed file its globs
select. The binding holds those files, project-relative and sorted, and they
key the step. A run that measured no diff (`--all`, `--projects`) plans the
step nowhere. `context` is the only `from` source and `selection.changedFiles`
its only path: packaging refuses any other, and so does loading a manifest
stamped 16.

### Conditional execution

- `if` — evaluated at plan-time. Removes the step entirely from the DAG: `"if": "params.compile"`
- `runOn` — evaluated at execution time. `success` (the default) runs only after successful dependencies. `finally` marks the containing step as the finalizer; `finalizes.producer` start arms it once and cleanup waits for each step in `finalizes.consumers` that the plan holds to become terminal; a consumer an `if` or an activation gate removed never runs and is not waited for. A finalizer uses no ordinary `dependsOn` and exports no result

```json
{
  "id": "teardown",
  "task": "database-down",
  "runOn": "finally",
  "finalizes": { "producer": "setup", "consumers": ["test"] }
}
```

## Write-resource serialization

`dependsOn` is for **functional** ordering — a step needs another step's output.
Some ordering, though, exists only to keep two jobs from writing the same place
at once: several commands regenerate the same `.gen` tree, and multiple projects
may publish to one shared output root. Expressing that as `dependsOn` would make
the DAG needlessly conservative and blur the line between "needs this output" and
"must not write at the same time."

Instead, a task declares the resources it touches:

```json
"tasks": {
  "build-generate": { "kind": "command", "command": "...", "writes": ["gen"] },
  "build-compile":  { "kind": "command", "command": "...", "reads":  ["gen"] }
}
```

The planner then serializes only **conflicting** accesses, independently of
functional dependencies:

| Access pair (same resource) | Result |
| --------------------------- | ------ |
| writer + writer | serialized — never run concurrently |
| writer + reader | serialized — the reader observes the writer it derives from |
| reader + reader | independent — run in parallel |

A resource is a bare string (project-scoped, e.g. each project's own `.gen`) or
an object with an explicit scope:

```json
"writes": [{ "id": "registry", "scope": "workspace" }]
```

| Scope | Conflict domain |
| ----- | --------------- |
| `project` (default) | Only within the same project |
| `workspace` | Across every project sharing the id |

Because these serialize edges are separate from `dependsOn`, they never enter
cache keys and a serialized predecessor failing does not skip its successor.
A read-only step (a no-fix lint check, or a build/test task reading project
sources) declares `reads` but no `writes`, so it stays parallel with other
readers and only serializes against a planned writer of the same resource. Split
mode-dependent tasks when needed: fix-mode lint can declare
`writes: ["sources"]`, while no-fix lint declares `reads: ["sources"]`.

## Resource budgets

`writes` and `reads` keep two tasks from touching a resource at the same time.
`resources` is different: it states how many units of a **divisible** scarce
thing, such as database connections or ports, one execution of the task holds
while it runs.

```json
"test-exec": { "kind": "command", "command": "...", "resources": { "db-connections": 230 } }
```

The caller declares what exists, once per resource, with the repeatable
`--resource` flag:

```bash
putnami lint,test,build --impacted --max-parallel 8 --resource db-connections=400
```

A task starts when the worker count allows it and every resource it claims still
has budget. A task that claims nothing is never held back by another's claim,
and a resource with no budget on the run is unlimited. A single task claiming
more than the whole budget is refused at plan time, naming the resource and both
amounts. Claims add up across a batch, because a batched tool runs its members
concurrently in one subprocess. A claim never enters a cache key.

## Orchestration

Job orchestration happens in two phases:

**Planning:**

1. Resolve target projects (`--all`, `--impacted`, explicit names, etc.)
2. Load extension command and task definitions
3. Expand `dependsOn` into concrete task nodes (project + task pairs)
4. Build a dependency DAG

**Execution:**

1. Start all tasks concurrently
2. Each task waits on its dependencies before running
3. Results and events are collected into a single session

Parallelism is automatic — tasks without mutual dependencies run at the same time. Use `--max-parallel auto`, `eco`, `max`, or an explicit number to tune concurrency.

Each task's CPU ceiling follows `--cpu-policy`: `critical-path` (the default) sizes it by the task's share of the plan's makespan, floored by the parallelism its history shows, and suits a plan bounded by one long chain; `measured` uses that measured occupancy alone, for a plan of many comparable tasks or a shared machine. The policy is an execution hint and never enters a cache key. History lives in `.putnami/stats/tasks.json`.

A task whose manifest declares a `batchable` policy can run for several projects in one extension process: when at least two compatible peers are ready, the scheduler groups them, and it never waits for peers to appear. Each project keeps its own result, outputs, cache entry and pass or fail; a failing or crashing project does not fail its batch-mates, except that a timeout or crash of the whole process fails every member. `maxProjects` bounds a group, and `1` keeps one process per project.

A project plans the jobs of an extension only when it uses that extension: its `putnami.json` lists it in `extensions` or `dependencies`, or the job is workspace-wide. When an explicit selection plans nothing because its projects use no extension that serves the command, the run exits 2 and names the fix, such as adding the extension to the project's `extensions`; an `--impacted` run exits 0.

If a dependency is already in the scheduling stack, the edge is skipped to avoid cycles. Planning continues, but the cycle indicates a configuration problem.

Use `--plan` to preview the execution tree without running:

```bash
putnami build --impacted --plan
```

`--dry-run` prints the same table with a cache column: `HIT` when the local store would serve the task, `MISS` when the run would execute it, `NO-CACHE` for a task that never caches, and `UNKNOWN: depends on <task>` when its key depends on a planned task that runs first. It computes the run's own keys, writes nothing to the store and does not ask the remote cache. With `--output=json` or `--output=jsonl`, both modes emit one plan document and run nothing.

A task that rewrites a committed generated file, such as a client or a schema sidecar, can fail with `generated-output-drift` when its output differs from the bytes the tree holds. On a terminal, outside CI, a command with no side effects that failed only on drift prints the files it refreshed and runs once more; commit the refreshed files. In CI, in a hosted run, in machine-readable output, or with `--fail-on-drift`, the run fails on the drift.

`putnami package` plans a step for each channel that is on: its flag (`--docker`, `--npm`, `--go` and so on), `options.package.<channel>` in the project's `putnami.json`, or the project's `publish` list. With every channel off it packages nothing: a project named directly (`--projects`, or the positional target) fails with exit 2, and a project reached by a broad selection (`--all`, `--impacted`) gets a `plan.package_channels_off` warning and leaves the exit code alone.

## Caching

Caching avoids re-executing tasks whose inputs have not changed. A hit restores the task's result and declared outputs without starting its subprocess.

### What the key holds

A task's key is a SHA-256 over:

- the task's identity: the extension, the task name and its declaration, and the project;
- the extension's implementation, as the digest of what it runs, or its version when it has none, and the toolchain it runs on;
- the task's parameters and the owning command's flags;
- the content of the files its `inputs` declare, and the values of the environment variables it declares;
- the keys of the tasks it depends on.

No input names the commit, the branch, the checkout directory or the selection, so two checkouts of one commit, and a pull request and its squash merge, share their entries. The one exception is a task that stamps the publish version into its output and declares `versionAware`. A CLI upgrade that changes the key format needs no `putnami cache clean`: entries of the old format are never read and are collected.

### Store

The store is machine-global and per repository: every worktree of one repository shares `~/.putnami/store/<repo-id>`, so the first build in any worktree warms the others. `PUTNAMI_STORE_DIR` points the store elsewhere. `putnami cache clean` clears the repository's entries for all its worktrees, `--all` clears every repository's, and `putnami cache gc` collects down to the budget. `putnami cache` alone only lists the subcommands.

### Declared outputs

A task caches what its manifest declares as outputs, and a restore writes exactly that set. Before a task executes, the engine empties each directory output the task owns, except subpaths the declaration cedes (`excludes`) or preserves (`preserves`); a file a hook writes inside such an output is gone after the task executes or is restored, so write it outside every declared directory output. The project's build stamp `.gen/version.json` belongs to the scheduler: it is never emptied, and a restore re-stamps it.

### Source-bound tasks

A task whose outputs embed the project's source binding, such as the feature evidence of Go `build-describe` and TypeScript `build-generate`, declares `cache.sourceBound`. The binding stays out of its key, so no dependent's key moves when only the binding does; the entry is stored and looked up at a digest of the key and the binding instead. A test-only edit therefore stores a second entry beside the first, and a tree that returns to an earlier binding hits the earlier entry. The manifest requires CLI contract 10.

### Failed tasks

A task that fails is recorded in the local store under the key that would have served its success, and a later run with the same key replays the verdict, marked `replayed`, instead of executing it. A replayed failure is a failure in every respect and is not counted as a cache hit. `--retry-failed` runs the task again, any change to a keyed input moves the key, and a success at the same key deletes the record, under any selection and under `--no-cache`. A timeout, a cancellation, a host-unsupported failure, a failure of a source-bound task and a job stopped by job control are never recorded. A failure record is never sent to a remote cache.

### Controlling the cache

```bash
putnami build --no-cache                      # skip reads and writes for this run
putnami build --no-cache-projects /services/catalog   # skip them for these projects and their planned dependents
putnami test --retry-failed                   # run tasks whose identical failure is cached
putnami build --cache-trust=none              # ignore the remote cache, keep the local one
```

`--no-cache` never replaces the entry stored at a key. An `options.<command>.cache-trust` entry sets the default trust per command; the resolution order is `--cache-trust`, `PUTNAMI_CACHE_TRUST`, the option, then `ci` in CI or `any` locally. For a run of several commands the strictest configured value applies.

To see why a task missed, run `--no-cache` to rule out a stale entry, `--output=jsonl` to read hit or miss per job, or `--dry-run` to preview. A miss comes from a changed file, parameter, upstream task, declared environment variable, extension implementation or publish version for a `versionAware` task; a glob that does not select a file the task reads leaves that file out of the key.

### Remote cache

The remote cache shares results across machines and CI runs. It is used only when an installed extension declares the `cache-provider` command, such as `@putnami/cloud`, and that provider serves the run; the provider owns the configuration and the credentials. A provider with no remote cache to serve is silent, and a failing one prints one line: every remote failure falls back to the local cache, so the remote cache can speed a build up and never break it. A read-only credential prints `putnami: the remote cache is read-only for this credential; the tasks built here stay in the local cache`. Local caching must be on for the remote cache to apply. [Remote cache trust](/docs/concepts/remote-cache-trust) explains which entries a run may read.

A remote hit's files are fetched when something needs them. The materialization mode the provider returns tunes that:

| Mode | A remote hit is restored with its files when |
|---|---|
| `minimal` | a planned job reads the task's files, or the task declares a post-run report or polices output drift. Every other hit is status only. |
| `toplevel` | the same, or the task belongs to a project the run selected. |
| `full` | always. The default for local development. |

A status-only hit leaves the task's output files in the workspace as they are, so they can be absent or stale. When a step outside Putnami reads a task's outputs after the run, such as a CI step that ships a binary or uploads a coverage report, run in `full` mode, or in `toplevel` mode with that task's project selected. Tasks with a registry or cloud effect are never shared through the remote cache. See [the cache protocol](../../protocols/cache/README.md#provider-rpc-out-of-process-cache-provider) for the provider contract.

### Garbage collection

The collector keeps the store within a byte budget and drops entries not hit in a number of builds. Three settings tune it, as environment variables or as the `store` section of `~/.putnami/config.json` or `putnami.workspace.json` (environment wins, then workspace, then global):

| Environment variable | `store` key | Default |
|---|---|---|
| `PUTNAMI_STORE_MAX_BYTES` | `maxBytes` | 10 GiB |
| `PUTNAMI_STORE_GC_GRACE` | `gcGrace` | `1h` |
| `PUTNAMI_STORE_MAX_IDLE_BUILDS` | `maxIdleBuilds` | `100` (`0` disables) |

Entries used within the grace window are spared, so keep the grace longer than your longest build. A pass runs after a build at most once an hour, and in the background when a run's own writes pass the budget.

## Watch mode

The `--watch` flag enables pipeline-aware file watching. The full plan runs once; when files change, running tasks are aborted and only the affected tasks run again.

```bash
putnami test . --watch
putnami build --all --watch
putnami serve my-app
```

**Behavior:**

- Putnami polls the workspace every 500 ms and coalesces edits within 150 ms into one batch.
- `.git/`, `node_modules/`, `.putnami/`, `__pycache__/` and `.venv/` are never watched. A `dist/` or `build/` directory is skipped when Git ignores it or the workspace is outside a Git repository; a tracked one holds sources and is watched.
- A change to a path Git ignores re-runs nothing, so a log or a browser snapshot is harmless, but a dotenv file (any name starting with `.env`) still counts. A tracked file always counts.
- Changed files are mapped to projects and tasks through the tasks' declared inputs. Dependencies propagate transitively: if a library changes, dependent apps re-run. A change to a workspace-level input, such as a lockfile or a root compiler config, re-runs every selected project. Each iteration prints `[watch] affected: <projects>`.
- Outside `serve`, every iteration runs with `--no-cache` so results are fresh. `serve` keeps the local cache, so a restart can skip generate steps. Watch never uses the remote cache.

`serve` watches by default, whatever the extension: any command whose traits declare the `serve` workload does. `--no-watch` (or `--watch=false`) runs the server once, with no restarts. A restart prints `[watch] restarting server...` and the changed files, then `[watch] server restarted — open pages reload` once the new server is ready; under `putnami serve`, the member's address reloads each page a browser holds open on it. The watcher arms on the server's first `ready` event, and between restarts waits up to 2 seconds for the stopped server's port to free.

### Multi-service sessions

`putnami serve web-app` starts `web-app` with the services it calls: the projects its `runsWith` names (in `putnami.json`, or under `putnami.runsWith` in a TypeScript `package.json`) and the provider of each generated client it depends on directly, transitively. A library it imports adds nothing. `--exclude <project>` leaves one of them out.

```bash
putnami serve web-app                       # web-app and the services it calls
putnami serve web-app --exclude @acme/items  # all but @acme/items
```

The projects you select watch: a change to one of them restarts that service behind the same address, and the others keep running. The services they bring run without watch. [Run your system locally](/docs/how-to/run-your-system-locally) covers tags, addresses, names and databases.

## Options

`options` in `putnami.workspace.json`, a scope or a project's `putnami.json` gives jobs default parameter values. A key names where a value applies, and values merge from the least to the most specific key, the more specific winning:

| Key | Applies to |
|---|---|
| `"*"` | Every command of every extension |
| `"build"` | The `build` command of any extension |
| `"@putnami/typescript"` | Any command of that extension |
| `"@putnami/typescript:build"` | Only that extension's `build` |

Two reserved options set run-wide policy: `cache-trust` (see [Controlling the cache](#controlling-the-cache)) and `cpu-policy`, as in `{"options": {"*": {"cpu-policy": "critical-path"}}}`. The `cpu-policy` order is `--cpu-policy`, `PUTNAMI_CPU_POLICY`, the option, then `critical-path`; two commands of one invocation configuring different policies is an error. `options.generate.schema=false` keeps a project's generated config schema in the git-ignored `.gen/config-schema.json` instead of the committed `schema/config.json`; set it for apps.

A project can tune the scheduler for an expensive task without changing a cache key. A key is a pipeline step (`build~transpile`) or a command (`lint`, applying to every step of the command unless a step entry exists), and each field resolves on its own:

```json
{
  "tasks": {
    "lint": { "cpuWeight": 4 },
    "lint~golangci-lint": { "timeoutMs": 900000 }
  }
}
```

`cpuWeight` is a relative multiplier on the CPU budget the task's history would earn, and `timeoutMs` is a positive deadline in milliseconds; zero and negative values are refused, so a project cannot switch off hang protection. Neither enters a cache key, except for a task that reads the project config as text, such as a formatter or a linter globbing `**/*.json`.

## Workspace hooks

`hooks` in `putnami.workspace.json` or `~/.putnami/config.json` runs shell commands around a whole `putnami` invocation. `hooks.cli` brackets every run, `hooks.commands.<name>` brackets the runs that include that command, and `hooks.commands."*"` brackets all of them. The CLI hook is the outermost within a phase:

```json
{
  "hooks": {
    "cli": { "before": ["./scripts/preflight.sh"], "timeoutMs": 30000 },
    "commands": { "build": { "before": ["nvm use && npm run codegen"], "loginShell": true } }
  }
}
```

Each hook runs under `sh -c`, not a login shell, from the workspace root, with the CLI's environment plus `PUTNAMI_WORKSPACE_ROOT` and `PUTNAMI_HOOK`, the config path that declared it (`hooks.commands.build.after`). It is killed and fails the run after `timeoutMs`, 120 000 by default. Set `loginShell` only when a hook needs a binary a version manager puts on `PATH` from your profile; it makes the same repository behave differently per developer. A failing `before` hook aborts the run before any workspace state is touched, and a failing `after` hook can turn a success into a failure but never masks a code the run already produced. `after` hooks still run on Ctrl-C or SIGTERM, with a shared 5-second budget. Across config scopes the `before` and `after` lists accumulate, while `timeoutMs` and `loginShell` are replaced by the later scope.

## Disabling jobs

Jobs can be disabled at workspace or project level. Disabled jobs are excluded during planning.

**Workspace level** — in the root `package.json`:

```json
{
  "putnami": {
    "disable": {
      "jobs": ["lint"]
    }
  }
}
```

**Project level** — in the project's `package.json`:

```json
{
  "putnami": {
    "disable": {
      "jobs": ["@putnami/typescript:lint"]
    }
  }
}
```

Unqualified names (e.g., `"lint"`) disable all jobs with that name. Qualified names (e.g., `"@putnami/typescript:lint"`) disable only that extension's job.

## Project-level jobs

A project cannot define or override jobs. A `jobs` key in `putnami.json` is parsed so older files load, then ignored with a warning that names the project. Jobs come from extensions; a project controls which of them run (`disable.jobs`) and how they are scheduled (`options` and `tasks`).

## Job status

Jobs return one of: `OK`, `FAILED`, or `SKIP` (and may be shown as `cached` when served from cache).

Common skip cases:

- A dependency failed
- The job decides to no-op in its own implementation
- The job is listed in `disable.jobs`

## Command naming scheme

Putnami uses a consistent naming scheme across all extensions:

| Command | Scope | Description |
| ------- | ----- | ----------- |
| `build` | project | Compile and bundle |
| `test` | project | Run tests |
| `lint` | project | Format and lint code |
| `serve` | project | Run development server |
| `package` | project | Create distribution packages |
| `publish` | project | Publish to registries |
