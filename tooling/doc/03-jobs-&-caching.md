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
{ "commands": { "test": { "dependsOn": ["build", "^build"] } } }
```

`build` waits for the project's own build, `^build` for the builds of the
projects it depends on. Any other form is refused when the file loads.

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

`writes` and `reads` keep two tasks from touching a resource at the same time. `resources` states how many units of a **divisible** scarce thing, such as database connections, one execution of the task holds. The caller declares the budget with the repeatable `--resource` flag: a task starts only when every resource it claims has budget left, and a resource with no budget is unlimited.

```json
"test-exec": { "kind": "command", "command": "...", "resources": { "db-connections": 230 } }
```

```bash
putnami lint,test,build --impacted --max-parallel 8 --resource db-connections=400
```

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

A project plans an extension's jobs only when its `putnami.json` lists the extension in `extensions` or `dependencies`. An explicit selection that plans nothing for that reason exits 2; an `--impacted` run exits 0.

If a dependency is already in the scheduling stack, the edge is skipped to avoid cycles. Planning continues, but the cycle indicates a configuration problem.

Use `--plan` to preview the execution tree without running:

```bash
putnami build --impacted --plan
```

`--dry-run` prints the same table with a cache column (`HIT`, `MISS`, `NO-CACHE`, or `UNKNOWN: depends on <task>`), writes nothing to the store and does not ask the remote cache. A task is `UNKNOWN` while a planned task may still move its key, such as one that may write a file the key reads or produce an artifact the key folds, and `<task>` names the task it waits for. A task that rewrites sources, such as a lint fix, is a writer of its own project only.

A task that rewrites a committed generated file fails with `generated-output-drift` when its output differs from the committed bytes. On your machine, a command with no side effects warns instead: it passes with the refreshed files, names them, and you commit them. Such a run proves no tree: its session records none and it leaves no successful-run marker, so the run after the commit is the gate. Only the drift of a contract that a generated client of the run reads still fails, since that client read the old contract: on a terminal, in text output, the command then runs once more, which generates the client from the refreshed contract. A `serve` run on your machine warns on any drift, names the output to commit, and serves the refreshed files. In CI, in a hosted run, in a `publish` or `deploy` run, or with `--fail-on-drift` the run fails, serve included; `putnami serve --fail-on-drift` hands the flag to every member run.

## Caching

Caching avoids re-executing tasks whose inputs have not changed. A hit restores the task's result and declared outputs without starting its subprocess.

### What the key holds

A task's key is a SHA-256 over its identity (extension, task, project), the extension's implementation and toolchain, its parameters and the command's flags, the content of the files its `inputs` declare, the environment variables it declares, and the keys of the tasks it depends on. No input names the checkout directory, and none names the commit, so a branch and its merge share entries; the exception is a task whose output embeds the publish version (a package, an archive, an image): its manifest declares `cache.versionAware: true` (or the task declares a `version-var` input and it is set), and its key holds the full version, commit suffix included. A generate asset that copies a project's build stamp also keys the stamp's commit fields.

A workspace-root file that the workspace adapter of a task's extension lists in `rootShares`, such as `bun.lock` for `@putnami/typescript` or `go.work` for `@putnami/go`, keys the task on its project's share of the file instead of its bytes: the digest the extension answers for the part of the file the project reads. An edit of another project's part keeps the key, and `--impacted` selects a project by the same digests. The answer depends on the file's bytes alone, so it is recorded in the artifact store by the file's content digest, and a later run, or another checkout with the same bytes, asks nothing. A file the extension cannot attribute, a call that fails, a task of the workspace root project, a task that reads the run's selection or its nested projects, and a task that rewrites its sources key the whole file ([how a root file is shared out](../../protocols/extension/doc/07-lifecycles.md#how-a-root-file-is-shared-out)).

The environment a key reads is the one the task receives. An extension that declares an environment catalog keys its cached tasks on the settings configured in `options["<extension>"].environment`, the project's `registries` entry, and the machine variables, files and PATH programs the catalog names, with paths under the workspace or the home written relative to them so checkouts and users share keys; `options.test.capabilities` adds which listed capabilities are present, never their values. Every cached task runs in a closed environment, whatever its extension declares: an undeclared variable neither reaches it nor moves its key, a task of an extension without a catalog receives a defined minimum (the machine base, its declared inputs, `TZ=UTC`, `LANG=C.UTF-8`), and an inherited value that contradicts the configured one fails the run with the line to write. A key also folds the project's registry entry and each flag that has a `ciDefault`. A result that carries a `service-unavailable` diagnostic, such as tests skipped because their database did not answer, is not stored, so the next run executes the task again. Such a run records no successful-run marker either, so the next bare run still selects the projects it covers. The test database mode is the `infra` parameter (`auto`, `require` on CI), not the `CI` variable. The catalog is specified in [the extension protocol](../../protocols/extension/doc/02-commands-and-tasks.md#the-environment-catalog-environment).

The store is machine-global and per repository: every worktree shares `~/.putnami/store/<repo-id>` (`PUTNAMI_STORE_DIR` moves it). `putnami cache clean` clears the repository's entries and `putnami cache gc` collects down to the budget (`PUTNAMI_STORE_MAX_BYTES`, default 10 GiB; `PUTNAMI_STORE_MAX_IDLE_BUILDS`, default 100; `PUTNAMI_STORE_GC_GRACE`, default `1h`, which should exceed your longest build).

### Declared outputs

A task caches what its manifest declares as outputs, and a restore writes exactly that set. Before a task executes, the engine empties each directory output it owns, except subpaths the declaration cedes (`excludes`) or preserves (`preserves`), so write a hook's files outside declared directory outputs.

### Source-bound tasks

A task whose outputs embed the project's source binding, such as the feature evidence of Go `build-describe` and TypeScript `build-generate`, declares `cache.sourceBound`: the binding stays out of its key, so a dependent's key does not move when only the binding does. The manifest requires CLI contract 10.

### Controlling the cache

```bash
putnami build --no-cache                      # skip reads and writes for this run
putnami build --no-cache-projects /services/catalog   # same, for these projects and their planned dependents
putnami test --retry-failed                   # run tasks whose identical failure is cached
putnami build --cache-trust=none              # ignore the remote cache, keep the local one
```

A failed task is recorded under its key, and a later run with the same key replays the failure, marked `replayed`, until `--retry-failed`, an input change or a success clears it.

`--cache-trust` falls back to `PUTNAMI_CACHE_TRUST`, then `options.<command>.cache-trust`, then `ci` in CI or `any` locally. To see why a task missed, use `--dry-run` or `--output=jsonl`.

### Remote cache

The remote cache shares results across machines and CI runs. It applies only when an installed extension declares the `cache-provider` command, such as `@putnami/cloud`; the provider owns the configuration, and a remote failure falls back to the local cache. [Remote cache trust](/docs/concepts/remote-cache-trust) explains which entries a run may read, and [the cache protocol](../../protocols/cache/README.md#provider-rpc-out-of-process-cache-provider) the provider contract.

The provider's materialization mode decides when a remote hit's files are fetched: `full` (the local default) always, `toplevel` for the projects the run selected, `minimal` only when a planned job reads them. A status-only hit leaves the task's output files as they are, possibly absent or stale: when a step outside Putnami reads them after the run, such as a CI step that ships a binary, run in `full` mode, or in `toplevel` mode with that task's project selected.

## Watch mode

The `--watch` flag enables pipeline-aware file watching. The full plan runs once; when files change, running tasks are aborted and only the affected tasks run again.

```bash
putnami test . --watch
putnami build --all --watch
putnami serve my-app
```

**Behavior:**

- Putnami polls the workspace every 500 ms and coalesces edits within 150 ms.
- `.git/`, `node_modules/`, `.putnami/`, `__pycache__/` and `.venv/` are never watched; `dist/` and `build/` are skipped when Git ignores them, and `test-results/`, `playwright-report/` and `coverage/` unless Git tracks a file in them, so an end-to-end run does not restart the server it tests. A change to any Git-ignored path re-runs nothing, except dotenv files (`.env*`).
- Changed files are mapped to projects and tasks through declared inputs, and dependencies propagate transitively. A change to a workspace-level input, such as a lockfile, re-runs every selected project.
- Outside `serve`, every iteration runs with `--no-cache`. Watch never uses the remote cache.

`serve` watches by default: `--no-watch` runs the server once, with no restarts. A restart names the changed path that caused it, such as `[watch] restarting server: web/src/routes/home.ts changed (+2 more)`. Under a supervised `serve`, a request that reaches the stable address during a restart waits up to 30 seconds for the new server instead of failing with 503.

### Multi-service sessions

`putnami serve web-app` starts `web-app` with the services it calls: the projects its `runsWith` names (in `putnami.json`, or under `putnami.runsWith` in a TypeScript `package.json`) and the provider of each generated client it depends on directly, transitively. A library it imports adds nothing. `--exclude <project>` leaves one of them out.

```bash
putnami serve web-app                       # web-app and the services it calls
putnami serve web-app --exclude @acme/items  # all but @acme/items
```

The projects you select watch: a change to one of them restarts that service behind the same address, and the others keep running. The services they bring run without watch. [Run your system locally](/docs/how-to/run-your-system-locally) covers tags, addresses, names and databases.

## Options

`options` in `putnami.workspace.json`, a scope or a project's `putnami.json` gives jobs default parameter values under a key that names where they apply: `"*"` (every command), `"build"` (that command of any extension), `"@putnami/typescript"` (any command of that extension) or `"@putnami/typescript:build"`. Values merge from the least to the most specific key. Two reserved options set run-wide policy: `cache-trust` (see [Controlling the cache](#controlling-the-cache)) and `cpu-policy`. `options.generate.schema=false` keeps a project's generated config schema in the git-ignored `.gen/config-schema.json`; set it for apps.

A project can tune the scheduler for an expensive task, keyed by pipeline step or command, without changing a cache key: `cpuWeight` multiplies its CPU budget and `timeoutMs` is a positive deadline in milliseconds.

```json
{ "tasks": { "lint": { "cpuWeight": 4 }, "lint~golangci-lint": { "timeoutMs": 900000 } } }
```

## Workspace hooks

`hooks` in `putnami.workspace.json` or `~/.putnami/config.json` runs shell commands around a whole `putnami` invocation: `hooks.cli` brackets every run, `hooks.commands.<name>` the runs that include that command (`"*"` for all).

```json
{
  "hooks": {
    "cli": { "before": ["./scripts/preflight.sh"], "timeoutMs": 30000 },
    "commands": { "build": { "before": ["nvm use && npm run codegen"], "loginShell": true } }
  }
}
```

Each hook runs under `sh -c` from the workspace root and fails the run after `timeoutMs` (120 000 by default). Set `loginShell` only for a binary a version manager puts on `PATH`: it makes the repository behave differently per developer. A failing `before` hook aborts the run, and `after` hooks also run on Ctrl-C. Across config scopes the `before` and `after` lists accumulate; `timeoutMs` and `loginShell` come from the later scope.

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
