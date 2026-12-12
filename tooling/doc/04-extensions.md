# Extensions

Extensions teach the CLI new capabilities. Each extension provides commands — build, test, lint, serve, publish — for a specific language, framework, or tool. The extension model is open: you can write extensions in any language and distribute them as workspace packages or standalone directories.

## Official extensions

Three language extensions run projects with Putnami's own jobs and scaffold
them from its templates:

| Extension | Purpose | Commands | Details |
|-----------|---------|----------|---------|
| `@putnami/typescript` | TypeScript/JavaScript toolchain | build, test, lint, serve, run, package, generate | [TypeScript extension](/docs/frameworks/typescript/extension) |
| `@putnami/go` | Go toolchain | build, test, lint, serve, run, package | [Go extension](/docs/frameworks/go/extension) |
| `@putnami/python` | Python toolchain | test, lint, serve | [Python extension](/docs/frameworks/python/extension) |

Each language extension page documents its commands, flags, caching behavior, and templates in full.

Seven stack extensions run the other languages with the tools each repository
already uses, and read the repository the way `putnami observe` does:

| Extension | Runs | Reference |
|-----------|------|-----------|
| `@putnami/dart` | Dart and Flutter packages | [Dart and Flutter](/docs/labs/languages/dart) |
| `@putnami/dotnet` | C#, F# and Visual Basic projects | [.NET](/docs/labs/languages/dotnet) |
| `@putnami/java` | Gradle projects and Maven modules, in Java or Kotlin | [Java and Kotlin](/docs/labs/languages/java) |
| `@putnami/php` | Composer components, such as a Symfony application | [PHP](/docs/labs/languages/php) |
| `@putnami/ruby` | Rails applications, packwerk packs and local gems | [Ruby](/docs/labs/languages/ruby) |
| `@putnami/rust` | Cargo crates | [Rust](/docs/labs/languages/rust) |
| `@putnami/swift` | Swift packages and Xcode projects | [Swift](/docs/labs/languages/swift) |

Six more run a repository on the monorepo tool it already uses: `@putnami/bazel`,
`@putnami/moon`, `@putnami/nx`, `@putnami/pants`, `@putnami/rush` and
`@putnami/turbo`. See [Monorepo tools](/docs/labs/monorepo-tools). Every language and
tool, with the support status of its extension, is on
[Languages and monorepo tools](/docs/labs/languages).

Beside them, three cross-language extensions serve every ecosystem:

| Extension | Purpose | Commands | Activates on |
|-----------|---------|----------|--------------|
| `@putnami/scaffold` | Packages a project template into a distributable archive | package | `putnami.template.json` |
| `@putnami/clientgen` | Generates typed REST clients for a service's consumers from its OpenAPI document | clientgen | A provider project |
| `@putnami/sdd` | Specification-driven development: authored features, durable specs, executable architecture, generated contracts, a CODEOWNERS file generated from declared owners | validate, validate-workspace, features, specs, architecture, contracts | `putnami.features.json` or `specs/*.json` |

None is tied to one language: a template is packaged the same way whatever it
renders into, a client is generated from the provider's published contract
rather than from either side's source, and a spec is prose about intent. See
[Templates](/docs/tooling-&-workspace/templates) for scaffolding and
[Write a feature spec](/docs/labs/spec-driven-development/write-a-feature-spec) for SDD.

`@putnami/sdd` is **experimental** and entirely opt-in. Its four command groups
used to be compiled into the CLI; they are not
any more. A workspace that does not declare the extension has none of them, and
`putnami` prints a hint naming the extension if you ask for one. Activation is
two conditions: the files must match **and** the project must name the extension
in its own `putnami.json`.

## Installing extensions

```bash
putnami extensions install @putnami/typescript @putnami/go @putnami/python
```

A workspace loads the extensions that `putnami.workspace.json` → `extensions`
declares, pinned in `putnami.lock.json`, and the extensions that its
`extensions` entries depend on. A scope or project `putnami.json` → `extensions`
field only names the extensions that scope or project uses. No `package.json`
and no `node_modules` directory is a source of extensions: an extension that
only `devDependencies` declares does not load.

An extension can depend on other extensions through `extensionDependencies`.
Declare only the extensions you use: `putnami install` also installs each
registry extension they depend on, and pins it in `putnami.lock.json`. It
never adds a dependency to `putnami.workspace.json`. Discovery then loads each
dependency the lock pins. A workspace project with a dependency's name does
not replace that dependency's build.

A key of `extensions` that names a project's `name` and is not that project's path pins the published build, and every project runs that build, though the project still builds, tests, packages and publishes itself. List the project's path (`"/tools/acme": ""`) to run the source instead. A project can name the extension either way in its own `extensions`; a path entry also keeps it an extension consumer for `--impacted`, so a change to the extension's source re-runs that project's jobs of the extension, and a name entry adds no such edge.

```json
"extensions": { "@acme/tool": "1.4.0" }
```

`putnami extensions install` is lock-first: it installs the exact versions `putnami.lock.json` records, so a channel moving ahead never changes what a bare install fetches. `putnami extensions update` and `install --latest` move the pins, and a pin that `putnami.workspace.json` holds at one exact release moves with them. A channel never moves a pin back: when the channel serves an older build than the pin, or one that does not compare with it, the command downloads nothing and reports `kept: channel latest serves the older build <version>`. Name an exact version to go back. Downloads time out after 60 seconds, set by `PUTNAMI_HTTP_TIMEOUT` (`90s`, `2m`, or bare seconds), and an archive with no SHA-256 digest is refused unless `PUTNAMI_UNSAFE_INSTALL=1`.

## Extension caching

Discovered extensions are cached in `.putnami/extensions.cache.json` for fast startup. The cache auto-invalidates when dependencies change.

## The extension manifest

Every extension is defined by a `putnami.extension.json` file. The manifest declares **commands** (the public API) and **tasks** (atomic executable units).

### Minimal manifest

```json
{
  "$schema": "https://putnami.dev/schemas/putnami-extension.json",
  "name": "@acme/example",
  "commands": {
    "build": {
      "run": [{ "id": "build", "task": "build-exec" }]
    }
  },
  "tasks": {
    "build-exec": {
      "kind": "command",
      "command": "echo",
      "args": ["built"]
    }
  }
}
```

### Top-level fields

| Field | Required | Description |
|-------|----------|-------------|
| `$schema` | no | JSON Schema reference for editor support |
| `commands` | yes, unless the manifest declares a provider, agent content or a verb vocabulary | Public commands exposed to users |
| `tasks` | no | Atomic executable units referenced by commands |
| `hooks` | no | Lifecycle hooks: `preBuild` and `onInstall` (see [Lifecycle hooks](#lifecycle-hooks)) |
| `templates` | no | Project templates (see [Templates](/docs/tooling-&-workspace/templates)) |
| `contracts` | no | Input/output schemas for task validation |
| `extensionDependencies` | no | Other extensions this one needs, each with a version constraint. Installing this extension installs and pins each registry dependency (`@scope/name`), and the manifest then requires CLI contract 8 |
| `verbs` | no | A verb vocabulary: the verbs this extension gives meaning to, each with a description, aliases, default traits and related commands. Help, completion and alias resolution read it, and a job whose command declares no traits takes its verb's. The manifest then requires CLI contract 9 wherever it loads from |
| `workspaceDevDependencies` | no | NPM devDependencies required at workspace root |
| `autoServe` | no | Whether `serve` auto-discovers projects with this extension |
| `providers` | no | Collaboration providers, keyed by contract (see [Providers](#providers)). The manifest then requires CLI contract 19 |
| `runtime` | no | The extension's own executable and how to prepare it (see [Lifecycle primitives](#lifecycle-primitives)) |
| `workspace` | no | Project discovery and metadata this extension owns (see [Lifecycle primitives](#lifecycle-primitives)) |

### Commands

A command is a user-facing operation invoked via `putnami <command>`. It defines activation rules, CLI flags, and a pipeline of steps:

```json
{
  "commands": {
    "build": {
      "description": "Build the project",
      "activationFiles": ["tsconfig.json"],
      "flags": {
        "target": {
          "type": "string",
          "default": "production",
          "choices": ["development", "production"]
        }
      },
      "run": [
        { "id": "generate", "task": "codegen", "dependsOn": ["^generate"] },
        { "id": "transpile", "task": "build-transpile", "dependsOn": ["generate"] },
        { "id": "types", "task": "build-types", "dependsOn": ["generate"] }
      ]
    }
  }
}
```

**Command fields:**

| Field | Required | Description |
|-------|----------|-------------|
| `run` | **yes** | Pipeline step DAG |
| `description` | no | Human-readable description |
| `activationFiles` | no | File patterns that must exist for the command to activate |
| `flags` | no | CLI flags the command accepts |
| `defaults` | no | Default parameter values |
| `priority` | no | Orders the contributors when several extensions provide the same command; all of them run (see [Command priority](#command-priority)) |
| `quiet` | no | Suppress from job recap |
| `visibility` | no | `public` (default) or `internal` |
| `outputs` | no | Named outputs projected from step results |
| `channel` | no | Execution channel for concurrency control |

Commands only activate for projects that match `activationFiles` patterns. If no patterns are specified, the command activates for all projects that use the extension.

A flag reaches the job under its long name, whichever spelling the command line used: with `"short": "-t"` on `test`, `putnami test -t Unit` and `putnami test --test Unit` give the job the same param and the same cache key. Spelling one flag both ways, as in `-t a --test b`, is a usage error.

**Flag properties:**

| Property | Type | Description |
|----------|------|-------------|
| `type` | `"string" \| "boolean" \| "number" \| "array"` | Value type |
| `short` | `string?` | Short alias (e.g., `"-r"`) |
| `description` | `string?` | Help text |
| `default` | `any?` | Default value |
| `ciDefault` | `any?` | Default value when the `CI` environment variable is set. The flag then keys only the tasks that declare it as an input |
| `required` | `boolean?` | Whether the flag must be provided |
| `choices` | `string[]?` | Valid values for `string` or `array` types |

### Tasks

A task is an atomic executable unit — a subprocess with defined inputs, outputs, and caching:

```json
{
  "tasks": {
    "build-transpile": {
      "kind": "command",
      "command": "bun",
      "args": ["run", "{extensionRoot}/bin/build"],
      "cwd": "{projectRoot}",
      "timeoutMs": 300000,
      "inputs": {
        "source": { "from": "project", "files": ["src/**/*.ts", "src/**/*.tsx"] },
        "config": { "from": "project", "files": ["tsconfig.json", "package.json"] }
      },
      "outputs": {
        "dist": { "kind": "directory", "path": "dist/" }
      },
      "cache": {
        "enabled": true,
        "deterministic": true
      }
    }
  }
}
```

**Task fields:**

| Field | Required | Description |
|-------|----------|-------------|
| `kind` | **yes** | Execution kind (currently only `command`) |
| `command` | **yes** | Command to execute |
| `args` | no | Command arguments |
| `cwd` | no | Working directory (supports template variables) |
| `env` | no | Environment variables |
| `timeoutMs` | no | Execution timeout (default: 300000ms) |
| `inputs` | no | Input port declarations |
| `outputs` | no | Output port declarations |
| `writes` | no | Resources written; conflicting accesses are serialized (project- or workspace-scoped) |
| `reads` | no | Resources read; serialized against conflicting writers |
| `resources` | no | Budget claims, such as `{ "db-connections": 230 }`, held while the task runs (see [Resource budgets](03-jobs-&-caching.md#resource-budgets)) |
| `cache` | no | Cache policy (`{ enabled, deterministic }`) |
| `inputSchemaRef` | no | Reference to a contract schema for input validation |
| `outputSchemaRef` | no | Reference to a contract schema for output validation |

**Template variables** in task fields:

| Variable | Expands to |
|----------|------------|
| `{extensionRoot}` | Absolute path to the extension directory |
| `{projectRoot}` | Absolute path to the project directory |
| `{workspaceRoot}` | Absolute path to the workspace root |
| `{selectedProjects}` | Comma-separated selected project names for workspace-once jobs |
| `{selectedProjectIDs}` | Comma-separated selected project IDs for workspace-once jobs |
| `{selectedProjectPaths}` | Comma-separated selected project paths for workspace-once jobs |
| `{selectedProjectRoots}` | Comma-separated selected project roots for workspace-once jobs |

### Input ports

Tasks declare their inputs via `inputs`. Each input has a source:

| Source | Description |
|--------|-------------|
| `project` | Files from the project directory (use `files` for globs) |
| `task` | Output from another task in the pipeline |
| `params` | Command parameters |
| `env` | Environment variables |
| `runtime` | Runtime context (platform, arch, versions) |

### Pipeline steps

Each step in a command's `run` array references a task and declares its position in the execution DAG:

| Field | Required | Description |
|-------|----------|-------------|
| `id` | **yes** | Unique step identifier |
| `task` | **yes** | Name of a task in the extension's `tasks` section |
| `dependsOn` | no | Step IDs or external references this step depends on |
| `with` | no | Input bindings passed to the task |
| `optional` | no | If true, failure marks step as skipped (not failed) |
| `if` | no | Plan-time condition over params, effective commands and their resolved params, and project type — excludes step from DAG |
| `runOn` | no | Lifecycle condition: `success` (default), or `finally` with an explicit `finalizes` relation |
| `finalizes` | with `runOn: finally` | Invocation-resource producer and complete downstream consumer frontier |
| `cache` | no | Per-step cache override |
| `timeoutMs` | no | Per-step timeout override |

**Dependency references** in `dependsOn`:

| Pattern | Meaning |
|---------|---------|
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

Command-level `dependsOn` also supports release gates. Bare command names are
same-project prerequisites; `!command` is a session barrier across the current
project selection:

```json
{
  "publish": { "dependsOn": ["!lint", "!test", "!build", "!package"] },
  "deploy": { "dependsOn": ["!publish"] }
}
```

`!command` dependencies are functional: if a barrier job fails, downstream
side-effecting jobs are skipped unless `--continue-on-error` is set.

**Conditional execution:**

- `if` (plan-time): evaluated before the pipeline runs, removes the step entirely from the graph
- `runOn` (execution): `success` (default) runs only after successful dependencies; `finally` marks the containing step as the finalizer and requires `finalizes.producer` plus `finalizes.consumers`, every downstream step that uses the resource

```json
{ "id": "types", "task": "build-types", "if": "params.emitTypes == true" }
{
  "id": "teardown",
  "task": "database-down",
  "runOn": "finally",
  "finalizes": { "producer": "setup", "consumers": ["test"] }
}
```

Producer start arms the finalizer exactly once; cleanup waits until every listed
consumer the plan holds is terminal. The producer task must declare an invocation-scoped
output, and the finalizer has no ordinary `dependsOn` or result exports.

**Input bindings** via `with`:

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

### Command traits

From CLI contract 11, a command declares `traits`, and the core reads them instead of command names. A command that declares none takes the default traits of its verb, which `@putnami/dev` declares for the development verbs.

| Trait | Value | What the core reads |
|---|---|---|
| `kind` | `verification` | The verification report, coverage and the spec gate |
| `kind` | `criteria` | The criteria projection. A task scope never narrows the command |
| `kind` | `diagnostics` | A tally of errors and warnings |
| `kind` | `files` | A count of produced files |
| `workload` | `serve` | A workload that streams until interrupted |
| `workload` | `once` | A workload that streams once and forwards its exit code |
| `rewritesSources` | `true` | The command rewrites the source tree |
| `consumesReleaseSet` | `true` | The command binds a release set and an environment |
| `sideEffects` | `registry` or `cloud` | What the command mutates outside the workspace |

A command without `kind` reports its status only. A third-party command with no traits, in a workspace that loads no `@putnami/dev`, keeps its steps and loses the behaviors above.

### Providers

A collaboration provider declares its contract under `providers`, with one command and the operations it implements. The CLI runs that command for each operation: it writes one provider request on stdin and reads one response on stdout.

```json
{
  "cliContract": 19,
  "providers": {
    "tasks": {
      "version": 1,
      "command": "{extensionRuntime}",
      "args": ["provider"],
      "operations": {
        "get": { "description": "Read one issue by its id.", "openWorld": true }
      }
    }
  }
}
```

The shipped providers are [`@putnami/github-collaboration`](../github-collaboration/README.md), [`@putnami/gitlab-collaboration`](../gitlab-collaboration/README.md), [`@putnami/jira-collaboration`](../jira-collaboration/README.md), [`@putnami/linear-collaboration`](../linear-collaboration/README.md), [`@putnami/local-collaboration`](../local-collaboration/README.md) and [`@putnami/memory-store`](../memory-store/README.md). `putnami tasks` and `putnami proposals` call them.

Bind each contract in `options.collaboration` of `putnami.workspace.json`, and nowhere else: a project's `putnami.json` and the global configuration never bind a provider.

```json
{
  "extensions": ["@putnami/local-collaboration"],
  "options": {
    "collaboration": {
      "tasks": { "provider": "@putnami/local-collaboration", "version": 1 },
      "proposals": {
        "provider": "@putnami/local-collaboration",
        "version": 1,
        "require": ["merge"],
        "settings": { "repository": "acme/app" }
      }
    }
  }
}
```

`provider` names exactly one installed extension, `version` is the contract version the workspace speaks, `require` lists operations the binding depends on (a provider that lacks one makes the binding invalid instead of failing the first call that needs it), and `settings` is the provider's own configuration. A setting named like a credential (`token`, `secret`, `password`, `apiKey`) invalidates the binding: the provider resolves its own credentials. Contracts are independent, so `tasks` and `proposals` can name two providers. Putnami never picks a provider the workspace did not name and never falls back to another when the bound one fails, and a workspace with no binding reserves none of the command names. The operations and their outcomes are in [the collaboration protocol](../../protocols/collaboration/doc/01-operations.md).

## The JSONL event protocol

Extensions communicate with the CLI via JSON Lines on stdout. Each line is a JSON object with protocol version `v: 2` and a `type` field. The CLI advertises v2 in `PUTNAMI_RUNTIME_EVENTS`, and an extension that emits v1 does not load. A script that emits JSONL by hand must stamp `"v": 2` on every line. Stderr is reserved for human-readable diagnostic output.

### Invocation

The CLI spawns task commands as:

```text
{command} [args...] --putnamiContext <file> --output jsonl [job-flags...]
```

The `--putnamiContext` argument points to a temporary JSON file with workspace, project, extension, and parameter context:

```json
{
  "workspaceRoot": "/home/user/my-workspace",
  "workspace": { "name": "my-workspace", "rootPath": "/home/user/my-workspace" },
  "project": {
    "name": "@myorg/my-app",
    "path": "apps/my-app",
    "fullPath": "/home/user/my-workspace/apps/my-app"
  },
  "extension": { "name": "my-extension", "path": "./extensions/my-extension" },
  "job": { "name": "build" },
  "params": { "target": "linux/amd64" },
  "outputPath": "/tmp/putnami/my-extension/my-app/build",
  "cacheRoot": "/tmp/putnami/my-extension/my-app"
}
```

The `project` field is absent for workspace-level jobs.

### Event types

| Event | Description | Key fields |
|-------|-------------|------------|
| `meta` | Job metadata (emit once at start) | `data: { extension, job }` |
| `log` | Structured log message | `level`, `message` |
| `phase` | Lifecycle phase markers | `name`, `action` (`start`/`end`), `status` on end |
| `progress` | Progress reporting | `current`, `total`, `message` |
| `diagnostic` | Errors/warnings with source location | `severity`, `message`, `code`, `location: { file, line, column }` |
| `metric` | Performance and size metrics | `name`, `value`, `unit` |
| `artifact` | Output artifact registration | `id`, `name`, `kind`, `path` |
| `summary` | Human-readable label for job recap | `message` |
| `ready` | A server or the whole workload finished starting (`serve` jobs, once per start and restart; arms the file watcher) | `data: { target, endpoints }` |
| `result` | Job result (must be last event) | `data: { status: "OK" \| "FAILED" \| "SKIP" }` |

### Example JSONL output

```jsonl
{"v": 2, "type": "meta", "time": "...", "level": "info", "message": "Starting build", "data": {"extension": "my-ext", "job": "build"}}
{"v": 2, "type": "phase", "time": "...", "name": "compile", "action": "start"}
{"v": 2, "type": "log", "time": "...", "level": "info", "message": "Compiling 42 files..."}
{"v": 2, "type": "progress", "time": "...", "current": 21, "total": 42, "message": "Compiling..."}
{"v": 2, "type": "diagnostic", "time": "...", "severity": "warning", "message": "unused import", "code": "TS2304", "location": {"file": "src/main.go", "line": 5, "column": 1}}
{"v": 2, "type": "metric", "time": "...", "name": "binary-size", "value": 4096, "unit": "bytes"}
{"v": 2, "type": "artifact", "time": "...", "id": "binary", "name": "App Binary", "kind": "file", "path": "bin/app"}
{"v": 2, "type": "summary", "time": "...", "message": "Build complete (4.1 KB)"}
{"v": 2, "type": "phase", "time": "...", "name": "compile", "action": "end", "status": "success"}
{"v": 2, "type": "result", "time": "...", "level": "info", "message": "Job OK", "data": {"status": "OK"}}
```

## Lifecycle primitives

Beyond commands and tasks, an extension can take ownership of three generic
lifecycle surfaces. There is no fourth: anything that does not fit one of them
stays an ordinary typed task.

### Runtime preparation

Declare the executable your tasks run on, and how to build it, instead of the
CLI knowing which wrapper binary your ecosystem ships:

```json
{
  "runtime": {
    "executable": "bin/putnami-ts",
    "prepare": {
      "command": "{extensionRoot}/bin/prepare",
      "args": ["--output", "{runtimeOutput}"],
      "inputs": ["cmd/**", "internal/**", "go.mod", "go.sum"]
    }
  }
}
```

Tasks then reference it as `{extensionRuntime}`. Preparation runs once per run,
before any job is scheduled; it resolves dependencies from the extension's own
module alone, so a locally prepared runtime and one shipped inside a published
archive are the same artifact. The prepared artifact's digest is part of every
cache key for tasks that run on it. `prepare` is optional — omit it when each
platform archive already carries the binary. A preparation failure is reported
and stops the run; there is no fallback to a wrapper script. On Windows the CLI
runs the declared `executable` with an `.exe` suffix, so ship `bin/putnami-ts.exe`
for `bin/putnami-ts`, not a POSIX launcher script.

The remote-cache provider, the runner provider and the session reporter accept
`{extensionRuntime}` too. When their runtime cannot be prepared, the cache
provider falls back to the local cache with one notice that names the failure,
the runner provider stops the remote run before it submits anything, and the
session reporter says it is unavailable and keeps the session for
`putnami sessions replay`.

### Workspace adapter

Declare which directories are your projects, and what makes their metadata
stale:

```json
{
  "workspace": {
    "markers": ["package.json"],
    "inputs": ["package.json", "bun.lock", "tsconfig*.json"],
    "excludes": ["node_modules", "dist"],
    "syncTask": "workspace-sync"
  }
}
```

The CLI asks your extension — it never parses a language manifest itself. Every
`marker` must also appear in `inputs`, because the content digest of `inputs` is
what decides whether a recorded answer is still valid. Answers are cached in
`.putnami/workspace-index.json`, so an unchanged workspace starts **zero** probe
processes; only the providers whose own declared inputs moved are re-asked.
Provider-specific metadata is namespaced under your extension's name, and
`syncTask` is where you make your own manifest edits (`putnami projects sync`
runs it). An extension that declares no `workspace` block is never probed.

Two optional members describe your ecosystem rather than one project.
`installInputs` lists the files at the workspace root whose content change makes
the installed tree stale, such as `bun.lock` or `uv.lock`. Each entry is a
literal file name, never a path or a glob. `language` is the lowercase id of the
language your projects are written in, such as `go`, `typescript` or `python`.
The CLI records both per extension in `.putnami/workspace-index.json`.
`putnami context pack` lists your `language` among the languages of each project
your extension claims, and lists none for a project that no extension declaring a
`language` claims.

The first-use auto-install follows `installInputs`: when a declared file
changes, the next command runs `putnami install`. The CLI knows no lockfile of
its own besides `putnami.lock.json`, so a lockfile you do not declare never
triggers the install.

### Machine caches

An extension that keeps a machine-global cache owns it end to end. The CLI hands
it one stable directory (`extension.cacheRoot` in the job context) and never
looks inside. Declare the two reserved internal commands to participate in the
cache lifecycle:

| Command | Invoked by |
|---------|-----------|
| `cache-clean` | `putnami cache clean` — a cold reset |
| `cache-gc` | `putnami cache gc`, and the CLI's throttled opportunistic collection |

Both are ordinary commands running ordinary tasks, so cache policy is declared
and validated like the rest of your manifest.

### Invocation-scoped resources and cleanup

Use this for anything that exists only for the duration of one CLI invocation —
a throwaway database, a temporary credential, a socket:

```json
{
  "tasks": {
    "test-database-setup": {
      "kind": "command",
      "command": "{extensionRuntime}",
      "args": ["database", "up", "--dsn-file", "{invocationArtifactRoot}/database/dsn.env"],
      "cache": false,
      "declares": {
        "outputs": {
          "dsn": { "kind": "runtime-file", "scope": "invocation", "sensitive": true, "path": "database/dsn.env" }
        }
      }
    }
  },
  "commands": {
    "test": {
      "run": [
        { "id": "setup", "task": "test-database-setup" },
        { "id": "run", "task": "test-run", "dependsOn": ["setup"] },
        { "id": "teardown", "task": "test-database-teardown", "runOn": "finally",
          "finalizes": { "producer": "setup", "consumers": ["run"] } }
      ]
    }
  }
}
```

- `scope: "invocation"` keeps the output in the invocation's private scratch: it
  is never captured into the cache and never restored from it.
- `sensitive: true` guarantees its path and bytes never reach an event, a
  result, a session record, telemetry or cache traffic.
- `runOn: "finally"` plus `finalizes` makes a step the finalizer. The producer's
  start arms it exactly once, and it runs after every named consumer reaches a
  terminal state — including on failure and on Ctrl-C.
- A task with an invocation-scoped output must set `cache: false`: a cache hit
  would report success without ever creating the resource.

**Crash recovery.** A `SIGKILL` cannot run a finalizer, so cleanup is
contractual. The CLI holds a non-secret lease (invocation ID, PID, provider,
action digest, creation time); stamp the matching non-secret identity onto any
external resource you create, and reap resources whose lease has no live owner
before provisioning or reusing anything. The next invocation after a kill is
then the one that recovers the orphan, with no GC interval to wait for.
Credentials never belong in a lease, label, name, filter, log or error.

The full contract — every field, merge rule, lifecycle state and failure code —
is in `protocols/extension/doc/07-lifecycles.md`.

## Any-language extensions

Extensions can be written in **any language** — Go, Python, shell scripts, Rust — without requiring npm, TypeScript, or Bun. The only requirements are a `putnami.extension.json` manifest and executables that speak the JSONL protocol on stdout.

For an extension written in Go, the **extension SDK** (`putnami-extension-sdk`,
Go module `go.putnami.dev/sdk/extension`) supplies the orchestrator-facing half
so the extension only has to supply what its own ecosystem knows: the JSONL
emitter and structured log forwarding, the job context and flag parsing, the
manifest builder that runs the same validation the CLI runs *at build time*,
subprocess execution, and the neutral half of every shared lifecycle primitive —
machine-cache eviction, infra aggregation, database test environments,
checkout-independent generation paths, and the single writer of the
package→publish metadata index. Extensions in other languages implement the
manifest and the JSONL protocol directly, as the shell example below does.

```text
my-extension/
├── putnami.extension.json    # Manifest with commands and tasks
└── bin/
    ├── build                 # Executable (any language)
    ├── test
    └── lint
```

### Example: Shell script extension

**`putnami.extension.json`:**

```json
{
  "$schema": "https://putnami.dev/schemas/putnami-extension.json",
  "name": "@acme/example",
  "commands": {
    "build": {
      "flags": {
        "target": { "type": "string", "default": "release", "choices": ["debug", "release"] },
        "clean": { "type": "boolean", "default": false, "description": "Clean before building" }
      },
      "run": [{ "id": "build", "task": "build-exec" }]
    }
  },
  "tasks": {
    "build-exec": {
      "kind": "command",
      "command": "{extensionRoot}/bin/build",
      "cwd": "{projectRoot}",
      "inputs": {
        "source": { "from": "project", "files": ["src/**/*", "Makefile"] }
      },
      "cache": { "enabled": true }
    }
  }
}
```

**`bin/build`:**

```bash
#!/usr/bin/env bash
set -euo pipefail
source "$(dirname "$0")/putnami-jsonl.sh"

CONTEXT_FILE="" TARGET="release" CLEAN="false"
while [[ $# -gt 0 ]]; do
  case "$1" in
    --putnamiContext) CONTEXT_FILE="$2"; shift 2 ;;
    --output)        shift 2 ;;
    --target)        TARGET="$2"; shift 2 ;;
    --clean)         CLEAN="true"; shift ;;
    --no-clean)      CLEAN="false"; shift ;;
    *)               shift ;;
  esac
done

[ -z "$CONTEXT_FILE" ] && { echo "Error: --putnamiContext required" >&2; exit 2; }

parse_context "$CONTEXT_FILE"

emit_meta "$PUTNAMI_CTX_EXTENSION_NAME" "$PUTNAMI_CTX_JOB_NAME"
emit_phase_start "build"
emit_log "info" "Building $PUTNAMI_CTX_PROJECT_NAME (target=$TARGET)..."

if make -C "$PUTNAMI_CTX_PROJECT_PATH" "$TARGET" 2>/dev/stderr; then
  emit_phase_end "build" "success"
  emit_result "OK"
  exit 0
else
  emit_phase_end "build" "failed"
  emit_result "FAILED"
  exit 1
fi
```

### Example: Python extension

**`putnami.extension.json`:**

```json
{
  "$schema": "https://putnami.dev/schemas/putnami-extension.json",
  "name": "@acme/example",
  "commands": {
    "test": {
      "run": [{ "id": "test", "task": "test-exec" }]
    }
  },
  "tasks": {
    "test-exec": {
      "kind": "command",
      "command": "{extensionRoot}/bin/test",
      "cwd": "{projectRoot}",
      "inputs": {
        "source": { "from": "project", "files": ["**/*.py"] }
      },
      "cache": { "enabled": true }
    }
  }
}
```

**`bin/test`:**

```python
#!/usr/bin/env python3
import argparse, json, subprocess, sys
from datetime import datetime, timezone

def emit(event):
    event.setdefault("v", 2)
    event.setdefault("time", datetime.now(timezone.utc).isoformat())
    print(json.dumps(event), flush=True)

def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--putnamiContext", required=True)
    parser.add_argument("--output", default="jsonl")
    parser.add_argument("--verbose", "-V", action="store_true")
    args = parser.parse_args()

    with open(args.putnamiContext) as f:
        ctx = json.load(f)

    project = ctx.get("project")
    if not project:
        emit({"type": "result", "data": {"status": "SKIP"}})
        sys.exit(0)

    emit({"type": "meta", "level": "info", "message": "Starting test",
          "data": {"extension": ctx["extension"]["name"], "job": "test"}})
    emit({"type": "phase", "name": "test", "action": "start"})

    result = subprocess.run(
        ["python", "-m", "pytest", "-v" if args.verbose else "-q"],
        cwd=project["fullPath"], capture_output=True, text=True,
    )

    if result.returncode == 0:
        emit({"type": "phase", "name": "test", "action": "end", "status": "success"})
        emit({"type": "result", "level": "info", "message": "Job OK", "data": {"status": "OK"}})
    else:
        for line in result.stdout.splitlines():
            if "FAILED" in line:
                emit({"type": "diagnostic", "severity": "error", "message": line.strip()})
        emit({"type": "phase", "name": "test", "action": "end", "status": "failed"})
        emit({"type": "result", "level": "info", "message": "Job FAILED", "data": {"status": "FAILED"}})
        sys.exit(1)

if __name__ == "__main__":
    main()
```

## Lifecycle hooks

Extensions can define hooks for cross-cutting concerns like code generation. The manifest knows two, `preBuild` and `onInstall`, both command hooks.

### Command hooks

A hook executes as a subprocess:

```json
{
  "hooks": {
    "preBuild": {
      "kind": "command",
      "command": "bunx",
      "args": ["@my/extension:generate"],
      "cwd": "{projectRoot}",
      "timeoutMs": 120000
    }
  }
}
```

When several extensions declare the same hook for one project they share that
project's generated tree, so the order matters. Hooks run in ascending
`order` (default `0`), ties broken by extension name. Leave `order` unset for a
hook that only writes generated sources, and raise it for a hook that must
observe what the others generated — for example one that imports the workload
entry point.

A `preBuild` hook runs once per extension and project before the first job, with a context file for the workspace, project and extension, and a timeout of 120 seconds by default. It returns exports and assets in a JSONL `summary` event, which stays at `"v": 1` (the hook channel is not part of the runtime-event versions). A task starts from an empty owned output directory, so a file a hook writes inside a task's declared directory output is gone once that task executes or is restored: write outside every declared output, or under a subpath the task cedes (`excludes`) or preserves (`preserves`). `onInstall` hooks run when the extension is installed.

## Registering local extensions

Add extension paths to `putnami.workspace.json`:

```json
{
  "extensions": [
    "./my-extension",
    "/opt/shared-extensions/custom-ext"
  ]
}
```

Paths can be relative (resolved from workspace root) or absolute. Each path must contain a `putnami.extension.json`.

## Command priority

When several extensions provide the same command name, every one that matches a project contributes to one plan, so a canonical command such as `publish` or `deploy` composes the work of each extension. `priority` only orders the contributors: a higher value runs earlier (default 0), ties broken by extension name.

```json
{
  "commands": {
    "build": {
      "priority": 10,
      "run": [{ "id": "build", "task": "build-exec" }]
    }
  }
}
```

A contributor joins a project's plan only where its activation files, channel and disable filters match. Flags with the same name across contributors must have identical definitions, or validation fails. With a single match the job names are unchanged, such as `deploy~apply`; when several match, the plan output names each job with its extension, as in `deploy~apply (@putnami/pulumi)`.

## Managing extensions

```bash
putnami extensions list              # List extensions with their versions and source, and who requires each dependency
putnami extensions install           # Install extensions from workspace config, with their dependencies
putnami extensions update            # Update to latest compatible versions, dependencies included
putnami extensions remove <ext>      # Remove an installed extension and the dependencies nothing else requires
putnami extensions validate [path]   # Validate an extension manifest
putnami test <project>               # Run an extension project's tests
putnami package <project>            # Package an extension project for distribution
```

A dependency resolves from the lock while its version satisfies every
constraint of the graph. When it does not, the install resolves it again and
reports the move. An install fails without writing the lock when a version
misses a range, and names each extension that requires it.
`putnami extensions install @acme/app@canary` resolves the dependencies of
`@acme/app` on `canary` too. `putnami extensions remove` refuses an extension
that another declared extension still requires, and names the path.
`putnami extensions install --user` refuses an extension that has
dependencies.

To materialize artifacts for a platform other than the invoking machine's — pre-warming an image layer, for example — name the target and a destination:

```bash
putnami extensions install --platform linux/amd64 --dest ./.gen/warm-artifacts
```

`--dest` receives a drop-in artifact-store root (`<dir>/sha256/<xx>/<digest>/`) that can be copied into `~/.putnami/artifacts` on the target machine. A materialization skips install hooks, leaves the stable extension links and `putnami.lock.json` untouched, fails closed when the lock has no integrity for the requested platform, and produces a byte-reproducible tree.

## Validating extensions

`putnami extensions validate` checks:

- JSON Schema conformance
- All pipeline steps reference defined tasks
- Pipeline DAG is acyclic
- Every command name and pipeline step id is one path segment (`^[A-Za-z0-9][A-Za-z0-9._-]*$`): the CLI creates and removes `.putnami/out/<project>/~<command>[/<step>]`, and a plan name joins a command and a step with `~` (`build~compile`)
- Activation file patterns are valid globs
- Contract schema references are valid
- No command, command group or subcommand declares a flag that the core parses as its own global flag, by name, by short alias or, for a boolean, by its `--no-` negation, where the command never receives it. `--plan`, `--retry`, or `-w` on a flag other than `--watch`, always fail. Some global names stay allowed where the core hands the flag over:

  | Global flag | Commands that receive it |
  |---|---|
  | `--max-parallel`, `--no-cache` | every command |
  | `--dry-run` | a command group subcommand whose command, group or top-level subcommand declares it, or a publishing command; the core previews the plan of any other planned command and runs nothing. A nested subcommand cannot declare it alone |
  | `--watch` | a planned serve workload, an interactive one whose `watch` defaults to `true`, or a command whose own traits declare no workload |
  | `--projects`, `--all`, `--baseline` | an interactive subcommand, nested ones included |

```bash
putnami extensions validate ./my-extension
```
