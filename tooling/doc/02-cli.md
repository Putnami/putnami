# Commands

The Putnami CLI is the single entry point for your workspace. It abstracts the underlying toolchains and provides a consistent interface for developers, CI systems, and AI agents.

New to a workspace? Discover it with `putnami workspace describe`,
`putnami projects list` and `putnami context map`, preview a run with `--plan`,
then [verify a change](#verify-a-change). An agent reaches the workspace through
these same commands: see [Develop with AI assistants](/docs/how-to/develop-with-ai).

## Installation

```bash
curl -fsSL https://putnami.dev/install.sh | bash
export PATH="$HOME/.putnami/bin:$PATH"
```

Supported platforms are macOS and Linux on `amd64` or `arm64`. Putnami does not
support Windows for now: Windows support is suspended since 2026-11-26, no
Windows build is published, and `https://putnami.dev/install.ps1` installs
nothing. See the
[decision](https://github.com/Putnami/putnami/blob/main/tooling/cli/decisions/windows-support-is-suspended.json).

The installer compares the download against the SHA-256 the registry advertises
for it and refuses to install anything it cannot verify. It never uses `sudo`:
it installs into `~/.putnami/bin` and links `putnami` only into a directory that
is already on your `PATH` and writable by you. The `export` line makes `putnami`
reachable in a shell whose `PATH` names none of those directories; when the
installer cannot link the CLI, it prints that line and appends it to your shell
startup file. It registers nothing with Claude Code or Codex. See the
[Getting Started](/docs/getting-started) guide for the full walk-through.

| Flag | Environment | Purpose |
|------|-------------|---------|
| `--version <v>` | `PUTNAMI_VERSION` | Channel (`latest`, `stable`, `canary`) or exact version to install; default `latest` |
| `--install-dir <dir>` | `PUTNAMI_INSTALL_DIR` | Install as `putnami` in this directory instead of `~/.putnami/bin` |
| `--no-agent-hosts` | `PUTNAMI_NO_AGENT_HOSTS=1` | Leave the Claude Code and Codex configuration alone |
| `--run <command>` | `PUTNAMI_RUN` | After installing, run one command |
| | `PUTNAMI_REGISTRY_URL` | Registry to install from; plain `http` is refused unless it is loopback or `PUTNAMI_ALLOW_INSECURE_REGISTRY=1` |
| | `PUTNAMI_UNSAFE_INSTALL=1` | Install without integrity verification; the only override |
| | `PUTNAMI_HTTP_TIMEOUT` | Timeout of the CLI's own registry downloads, such as `putnami upgrade --cli`; default `60s`, accepts `2m` or `90` |

To install an older CLI, pass its version: `curl -fsSL https://putnami.dev/install.sh | bash -s -- --version 1.2.3`.
To make one workspace run an older CLI without touching the installed one, use
`putnami pin 1.2.3`.

### Run one command without a workspace

Some extension commands work in any directory. The run form installs the CLI,
pins the extension that provides the command for your user, and runs
`putnami <command>` in the directory you started from, with its exit status:

```bash
curl -fsSL "https://putnami.dev/install.sh?run=<command>" | bash
```

`--run <command>` and `PUTNAMI_RUN` set the same value. The installer's messages
go to stderr, so stdout carries only the command's output. A command the
installer does not list exits non-zero before anything is installed.

### The workspace wrapper

The CLI is a single static Go binary with zero runtime dependencies. A
repository that builds the CLI from source provides `./putnamiw`: it builds the
CLI from the repository, reuses the build while the sources are unchanged, and
runs it. In such a workspace, use `./putnamiw` for build, test, lint, dependency
and generation workflows; an installed `putnami` is refused there.

- `./putnamiw --bootstrap <args>` rebuilds from source even when the build is up to date.
- `./putnamiw --download <args>` downloads a pre-built binary instead of compiling, so no Go is needed. The archive runs only when its SHA-256 is the one the registry advertised. It is for consumer workspaces and refused in a repository that holds `tooling/cli`.

The local loop (install, build, test, serve and the local action cache) needs no
cloud extension, credential or network access beyond fetching dependencies.
Without a cache provider extension the cache stays local, silently; a command
that needs a missing extension, such as `publish` or `deploy`, fails with a
`putnami install` hint.

## Command index

The list is generated from the command catalog; `putnami help <command>` gives flags.

<!-- catalog:generated:begin -->
- `impact-plan`: Emit the impacted plan of a change for a command list
- `projects`, `projects list`, `projects create`, `projects describe`, `projects owner`, `projects deps`, `projects why`, `projects sync`, `projects tag`: Manage projects
- `scopes`, `scopes list`: List workspace scopes
- `init`: Initialize a new workspace
- `install`: Install extensions and dependencies
- `upgrade`: Upgrade CLI, extensions, and dependencies
- `pin`: Pin the CLI version this workspace uses
- `workspace`, `workspace init`, `workspace describe`: Manage workspace
- `cli`, `cli list`, `cli use`: Installed CLI binaries
- `extensions`, `extensions install`, `extensions list`, `extensions update`, `extensions remove`, `extensions prepare`, `extensions validate`: Manage extensions
- `templates`, `templates install`, `templates list`, `templates update`, `templates remove`, `templates validate`, `templates test`, `templates package`: Manage templates
- `deps`, `deps install`, `deps add`, `deps remove`, `deps prune`, `deps rm`: Manage dependencies
- `cache`, `cache clean`, `cache gc`, `cache verify`: Manage cache
- `config`, `config show`, `config set`: Manage configuration
- `context`, `context generate`, `context map`, `context pack`: Manage AI context
- `doctor`: Preflight production readiness under a deployment profile
- `sessions`, `sessions list`, `sessions inspect`, `sessions replay`, `sessions export`, `sessions summary`: Inspect execution sessions
- `tree`, `tree fingerprint`: Identify the worktree the CLI runs in
- `report`: Read back a run's report
- `migrate`, `migrate vnext`: Migrate Putnami workspace files forward
- `machine`, `machine status`, `machine stop`, `machine on`, `machine off`: Show, stop or turn the machine process on or off
- `telemetry`, `telemetry on`, `telemetry off`, `telemetry status`, `telemetry show`: Manage anonymous telemetry
- `completion`, `completion bash`, `completion zsh`, `completion fish`: Generate shell completions (bash, zsh, fish)
- `help`: Show help for a command
<!-- catalog:generated:end -->

The development verbs (`build`, `test`, `lint`, `serve`, `run`, `format`,
`package`, `publish`, `deploy`, `generate`, `validate`) come from extensions, not
from this index.

## Job commands

Job commands are provided by extensions and run across projects:

```bash
putnami build .              # Build the current project
putnami test --impacted      # Test only what changed
putnami lint --all           # Lint the whole workspace
putnami serve my-app         # Serve an app with its dependencies
putnami package .            # Create distributable artifacts
putnami publish .            # Publish a package
putnami deploy my-app        # Deploy through a deployer extension
```

Run multiple jobs in a single invocation:

```bash
putnami lint,test,build --impacted
```

Jobs run sequentially in the order specified, all sharing the same project selection.

### Command aliases

The verb vocabulary of `@putnami/dev`, which the language extensions install,
gives common jobs single-letter shortcuts:

| Alias | Command |
|-------|---------|
| `b` | `build` |
| `t` | `test` |
| `l` | `lint` |
| `s` | `serve` |
| `f` | `format` |
| `p` | `publish` |
| `P` | `publish` |
| `d` | `deploy` |
| `D` | `deploy` |

Define custom aliases in `putnami.workspace.json`:

```json
{
  "aliases": {
    "ci": "lint,test,build",
    "dev": "serve"
  }
}
```

## Structured commands

These built-in commands manage workspace infrastructure:

### `putnami workspace`

- `putnami workspace init` — Initialize a new workspace in the current directory, or adopt the repository it runs in
  - `--extension <languages>` — Declare and install the extension of each language: `dart`, `dotnet`, `go`, `java`, `php`, `python`, `ruby`, `rust`, `swift` or `typescript` (`ts` and `py` name `typescript` and `python`), or a comma-separated list such as `rust,java`. When the repository holds a marker of a declared language, such as a `Cargo.toml`, `init` runs `putnami projects sync` and its projects join the workspace
  - Without `--extension`, `--from` or `--project`, `init` proposes the languages whose markers it finds: a terminal asks with all of them preselected; without one, `init` writes nothing and prints the `putnami init --extension` command to run. At the root of a monorepo tool's repository it writes nothing and points at `putnami init --from <tool>`. A directory with no marker gets `typescript`
  - `<project>` or `--project <name>` — Scaffold an initial project from the starter of the first `--extension` language: `typescript`, `go` and `python` ship one, rendering `typescript-web`, `go-server` and `python-server` by default
  - `--template <name>` — With a project, render another template, by its full name such as `go-library`, which declares its language without `--extension`, or a short name such as `server`; `putnami init --help` lists them
  - `--project-path <path>` — Custom path for the initial project
  - `--channel <name>` — Resolve the extensions, the template and the starter's dependencies on one release channel (default: `PUTNAMI_CHANNEL`, then the channel the CLI was installed from, then `latest`)
  - `init` writes a `README.md`, a `.gitignore` and a `.gitattributes` (`* text=auto eol=lf`) when they do not exist, and leaves an existing one, or a symbolic link, as it is. In an existing `.gitignore` it appends `.putnami/` and `.gen/` under a `# Putnami` comment unless a line already ignores them
- `putnami workspace describe` — Show workspace configuration
- `putnami init` — Alias for `workspace init`
- `putnami init --from <tool>` — Turn a repository that Pants, Bazel, Nx, moon, Turborepo or Rush describes into a workspace: each of the tool's packages becomes a project
  - `--mode import|delegate` — For Nx, moon, Turborepo and Rush: `import` lets Putnami's runner and cache take over the targets it can map, `delegate` keeps the tool running each target with its cache. Without it, a rerun keeps the recorded mode; a first run asks in a terminal, with `import` preselected, and imports otherwise
  - `--apply` — Rerun in a workspace that exists, `init --from` prints what the sync and the mode change would write, and writes nothing; `--apply` records the mode, installs the extensions it needs and synchronizes the projects

  See [Adopt Putnami on an existing monorepo](/docs/labs/monorepo-tools/adopt-putnami-on-an-existing-monorepo)

### `putnami projects`

- `putnami projects list` — List all projects with paths and tags
- `putnami projects create <name> --template <template>` — Scaffold a new project from a template
- `putnami projects describe <project>` — Show project details
- `putnami projects sync` — Sync project configuration (e.g., Go workspace)
- `putnami projects tag <project> [tags]` — Manage project tags
- `putnami projects owner <path>` — List the projects that own a workspace-relative path: the nearest project whose directory holds it, plus every project that claims it as an asset. A path no project owns is reported and exits 0
- `putnami projects deps <project>` — List the projects it depends on; `--dependents` lists the projects that depend on it, and `--transitive` follows the edges to the end of the graph
- `putnami projects why <from> <to>` — Say whether a change to `<from>` impacts `<to>`, with the path, the kind of each edge and the tasks `<to>` runs. When it does not, it says so and exits 0
- `putnami scopes list` — List the scopes declared by `putnami.json` `scopes` and `includes`, with their projects, groups and tags

`projects list`, `describe`, `owner`, `deps` and `why` accept `--output=jsonl`. A project is named by its ID or its name, and an unknown one is a not-found error.

### `putnami extensions`

- `putnami extensions install` — Install extensions from workspace config
- `putnami extensions install --platform <os>/<arch> --dest <dir>` — Materialize artifacts for another platform into a packageable artifact-store root (skips install hooks and the lock write)
- `putnami extensions update` — Update extensions to latest compatible versions. On a channel, it never moves a pin to an older build: it keeps the pin and prints `kept:` with the build the channel serves. To go back, name the exact version, as in `putnami extensions install <name>@<version>`
- `putnami extensions list` — List extensions with their version constraint, installed version and source
- `putnami extensions remove <ext>` — Remove an installed extension
- `putnami extensions install --user <@scope/name[@version]>` — Pin one extension in the user scope (`~/.putnami/user`), outside any workspace. Inside a workspace only its own pins count. Outside one, only the interactive subcommands declared `workspace: "optional"` run, and nothing is written to the directory
- `putnami extensions list --user` / `putnami extensions remove --user <ext>` — List or drop user-scope pins
- `putnami extensions validate [path]` — Validate an extension manifest
- An extension is a workspace project: `putnami test <project>` runs its tests and `putnami package <project>` packages it for distribution, through its language extension

### `putnami templates`

- `putnami templates install` — Install templates from `putnami.workspace.json`
- `putnami templates update` — Update to latest compatible versions
- `putnami templates list` — List configured and discovered templates
- `putnami templates remove <name>` — Remove an installed template
- `putnami templates validate [path]` — Validate a template manifest
- `putnami templates test [path]` — Test a template: render it, create a project from it, build and test it
- `putnami templates package [path]` — Package a template for distribution

### `putnami upgrade`

- `putnami upgrade` — Upgrade everything: CLI, extensions, templates, and framework dependencies
- `putnami upgrade --cli` — Only upgrade the CLI binary
- `putnami upgrade --global` — Upgrade the global CLI in `~/.putnami/bin` instead of the workspace pin; runs anywhere (no workspace required) and implies `--cli`
- `putnami upgrade --extensions` — Only upgrade extensions and templates
- `putnami upgrade --deps` — Only upgrade framework dependencies
- `putnami upgrade --channel canary` — Follow the canary channel on every registry (npm dist-tag, Go `@v/<channel>.info` per module, the put registry's channel projection)
- `putnami upgrade --release rs_<64-hex> --namespace putnami` — Use one exact immutable release set
- `putnami upgrade --version 1.2.3` — Upgrade to an exact Putnami release version
- `putnami upgrade --dry-run` — Resolve and print the plan without changing files

Flags can be combined. When no flags are given, all phases run against the `stable` channel. Every endpoint comes from the workspace `registries` entry for that ecosystem, and the archive downloads carry the user's credential. The resolution table shows the source revision of every version it resolved. There is no `--branch`: a branch is not a distribution channel. When an upgrade moves an extension or template that `putnami.workspace.json` pins to one exact release, it writes the new release to that pin as well as to `putnami.lock.json`; ranges, channels and unpinned entries stay as they are. `--dry-run` lists each pin it would move. See the [Upgrade Putnami](/docs/how-to/upgrade-putnami) guide for details.

### `putnami deps`

- `putnami install` — Install workspace dependencies across all active technologies. Also accepts an extension name (e.g., `putnami install @putnami/go`) to download and install that extension.
- `putnami deps install` — Install dependencies and run extension workspace installers
- `putnami deps add <dependency>` / `putnami deps remove <dependency>` — Edit one project's language manifest through the `deps-edit` job of its extension: the project `--projects <name>` names, or else the only project whose extension declares the job. `--dry-run` prints the planned edit and changes nothing
- `putnami deps prune` — Remove the declared edges no import backs; `--dry-run` lists them, `--projects` narrows the run. It refuses, and asks for `putnami install` first, when a file the last install recorded has changed

#### First-use install

A fresh checkout, a new worktree or a CI runner has no installed workspace state. The first ordinary command there runs `putnami install` once before it. The CLI re-installs only when the content of the workspace's install inputs, `putnami.lock.json` and the lockfiles its extensions declare, changed, so a `git pull` that only touches modification times triggers nothing. It is best effort: when the install fails, the command still runs and reports its own error. It is inert under `--plan` and `--dry-run`. Set `PUTNAMI_NO_AUTO_INSTALL=1` to disable it, for a pipeline that runs `putnami install` as an explicit step.

#### Agent host hooks

`install`, `init` and `upgrade` write agent host hooks into `.claude/settings.json` (Claude Code) and `.codex/hooks.json` (Codex), and into each host's user hook file; no other command writes them, and each run keeps every entry it did not write. They write no user file in CI. `putnami doctor` reports a host whose hook file lacks them, and a `putnami` missing from the `PATH`.

### `putnami config`

- `putnami config show` — Show merged configuration
- `putnami config set <key> <value>` — Set a value (dot-notation paths supported)

Configuration merges three scopes, a later one overriding an earlier one: `~/.putnami/config.json` (user-wide), `putnami.workspace.json` at the workspace root, and the `putnami.json` of the current directory when it is not the root. The build store's garbage collection is tuned by `store.maxBytes`, `store.gcGrace` and `store.maxIdleBuilds`, in the global or the workspace config; `PUTNAMI_STORE_MAX_BYTES`, `PUTNAMI_STORE_GC_GRACE` and `PUTNAMI_STORE_MAX_IDLE_BUILDS` override them, and `PUTNAMI_STORE_DIR` moves the store, which only the environment sets.

Other environment variables: `PUTNAMI_NO_AUTO_INSTALL=1` turns the first-use install off. `PUTNAMI_REGISTRY_URL` overrides the registry the CLI updates from (default `https://put.putnami.dev`). `PUTNAMI_REGISTRY_ORIGINS`, as comma-separated `host=https://origin` pairs, sends the requests for a registry host to another address of the same registry, for a machine that reaches it by a private address; image references and credentials keep the registry host.

### `putnami cache`

- `putnami cache clean [--all]` — Delete this repository's shared build cache, which every worktree of the repository reads; `--all` deletes every repository's store
- `putnami cache gc` — Garbage-collect the machine-global stores down to their byte budgets
- `putnami cache verify` — Run the workspace gate twice and fail on a cache key or restore that differs

`putnami cache` with no subcommand deletes nothing: it lists these subcommands and exits with a usage error.

### `putnami sessions`

- `putnami sessions list` — List recorded job sessions; `--revision <sha>` keeps those recorded on that commit
- `putnami sessions inspect <id>` — Show details for a session
- `putnami sessions export` — Stream every retained `session.json`, one per line, oldest first; `--since <RFC 3339 time>` keeps the later ones. Run it before you delete a worktree to keep per-run CPU, task counts and cache reuse
- `putnami sessions summary` — One row per recorded run; `--command <list>` matches the recorded command set exactly, so `--command lint,test,build,validate` lists the gates; `--by-digest` groups the task records by the cache key they were keyed on
- `putnami sessions replay --session <id>` — Resume the delivery of a session to its reporters

Each run records `.putnami/sessions/<id>/` with `plan.json`, `events.jsonl` and `session.json`; `latest` points at the most recent run. The store keeps 20 sessions by default. `sessions.keep` in the workspace config, else in `~/.putnami/config.json`, sets another count of at least 1; no environment variable does. `putnami tree fingerprint` prints the digest of the worktree that a session records as its tree fingerprint.

`PUTNAMI_SESSION_REPORTER=<extension>` hands each run to an installed `session-reporter` extension. A job run from a terminal returns once its result is stored locally and a background `sessions replay` uploads the rest; CI, a hosted run and any other command wait for the delivery. Reporting never changes the exit code.

### `putnami report`

- `putnami report` — Print the bounded report a finished run recorded under `.putnami/reports/<session-id>.json`; `--session <id>` reads another one, and `--output=json` prints the recorded document as it is. A run that was killed records none, and when there is no report the command exits 1

### `putnami migrate`

- `putnami migrate vnext --check` — Report the pending `putnami.lock.json` migration, read-only; exits 2 when one is pending
- `putnami migrate vnext --apply` — Perform it: atomic and idempotent, it never changes a pin or contacts a registry

### `putnami machine`

- `putnami machine status` — Show the supervisor, its workers and why runs do or do not use them
- `putnami machine stop` — Stop the supervisor and its workers once no run is active
- `putnami machine on` / `putnami machine off` — Let runs go through the machine process, or run every command in its own process and stop it

The machine process keeps the engine warm between runs, with the same keys, results and exit code as a run in its own process. It is on by default on Linux and macOS, and `PUTNAMI_MACHINE=off` turns it off. A run always uses its own process in CI, in watch mode, for `publish` and `deploy`, and when the worker refuses it.

### `putnami context`

- `putnami context generate` — Regenerate the Putnami guidance block in `CLAUDE.md` and `AGENTS.md`; `--force` rewrites a block that was edited
- `putnami context map` — Print the workspace orientation map as Markdown, or as data with `--output=json`. In a workspace that declares extensions it refuses and points at `putnami projects sync` when the provider view is missing
- `putnami context pack` — Print each project's agent-context document, with the `AI.md` of the `@putnami` packages it depends on. `--task <name>` prints instead the page `doc/build-a-<name>.md` of a `@putnami` package the project depends on, with its references

### `putnami pin`

- `putnami pin <version>` — Run exactly this CLI in this workspace, recording its per-platform digest in `putnami.lock.json`
- `putnami pin` / `putnami pin --remove` — Show the current pin, or drop it

### `putnami telemetry`

- `putnami telemetry status` / `on` / `off` — Show the effective state and the rule that decided it, opt in, or opt out; `off` also deletes the local buffer
- `putnami telemetry show` — Print the buffered events awaiting delivery; `--output=jsonl` prints one record per event

See [CLI telemetry](/docs/concepts/cli-telemetry) for what is collected.

### Collaboration contracts

A workspace that binds a provider to a collaboration contract in `options.collaboration` gets one command group per contract, such as `tasks`, `proposals` or `memory`:

```bash
putnami <contract> <operation> [--input <json> | --input-file <path|->] [--output=json]
putnami tasks                       # the contract, its binding and every operation
```

Every call prints one envelope: the contract, version and operation, the provider that answered, an `outcome`, and a `result` or an `error`. The command exits 0 only when the outcome is `ok`, 1 for every other outcome, and 2 for a usage error. Putnami never retries a call: repeat an unresolved create with the same `idempotencyKey` to reconcile it. See the [collaboration operations](https://github.com/Putnami/putnami/blob/main/protocols/collaboration/doc/01-operations.md#failures) for the outcomes.

### `putnami cli`

- `putnami cli list [--global]` — List the installed CLI binaries in `.putnami/bin` (or `~/.putnami/bin` with `--global`) and mark the active one
- `putnami cli use <name> [--global]` — Switch the active CLI binary to an installed `putnami-<name>`

## Commands that left the core CLI

These commands left the core CLI. Most moved into the extension that owns
their domain, and work once a workspace declares that extension. `change-plan`
has no successor command: its document is the projection of an impact plan.
The `dev` root moved to the `extensions` and `templates` commands of the core,
which need no extension. The `contributor` root split: its machine load moved
to `putnami doctor --machine` in the core, and its language check moved to the
`change` command group of `@putnami/contributor`. The `tree` command keeps
`tree fingerprint`; `tree verify` moved to the same `change` group. The
`proposals` command group keeps the operations of the collaboration contract;
`proposals finalize` moved to the `change` group too. `version get` and
`version tag` keep their names and moved to `@putnami/dev`, which every
language extension depends on. `qualify` keeps its spelling and moved to
`@putnami/dev` too, as the `qualify` command group whose default subcommand
takes the project. `compose` moved there as well, and was then removed:
`putnami serve <project>`, which `@putnami/dev` supervises, starts a workload
with the workloads it calls.

| Former command | Command now | Extension that serves it |
|---|---|---|
| `putnami channel set`, `putnami channel status` | `putnami cloud channels set`, `putnami cloud channels status` | `@putnami/cloud`, which owns hosted delivery |
| `putnami ci init`, `ci validate`, `ci fmt`, `ci explain` | `putnami cloud ci init`, `cloud ci validate`, `cloud ci fmt`, `cloud ci explain` | `@putnami/cloud` |
| `putnami features`, `specs`, `architecture`, `contracts` | Unchanged | `@putnami/sdd` |
| `putnami version list`, `putnami version use <name>` | `putnami cli list`, `putnami cli use <name>` | None: the core serves `cli` |
| `putnami version get`, `putnami version tag` | Unchanged | `@putnami/dev`, which every language extension depends on |
| `putnami compose <project>` | `putnami serve <project>` | `@putnami/dev`, which supervises `putnami serve` |
| `putnami qualify <project> --target local` | Unchanged, or `putnami qualify run <project> --target local` | `@putnami/dev` |
| `putnami infra plan [<project>]` | `putnami cloud infra plan [<project>]` | `@putnami/cloud` |
| `putnami change-plan --base <commit>` | `putnami impact-plan lint,test,build,validate --base <commit>`, then `ChangePlanFromImpactPlan` from `go.putnami.dev/protocol/ci` | None: the core serves `impact-plan` |
| `putnami dev extension validate [path]` | `putnami extensions validate [path]` | None: the core serves `extensions` |
| `putnami dev template validate [path]`, `dev template test [path]`, `dev template package [path]` | `putnami templates validate [path]`, `templates test [path]`, `templates package [path]` | None: the core serves `templates` |
| `putnami contributor language <mode>` | `putnami change language <mode>` | `@putnami/contributor` |
| `putnami contributor machine-load` | `putnami doctor --machine` | None: the core serves `doctor` |
| `putnami tree verify` | `putnami change verify` | `@putnami/contributor` |
| `putnami proposals finalize` | `putnami change finalize` | `@putnami/contributor` |

To get a moved command, add its extension to `extensions` in
`putnami.workspace.json`, then run `putnami install`:

```json
{
  "extensions": ["@putnami/cloud"]
}
```

The CLI refuses `putnami channel …`, `putnami ci …`, `putnami change-plan`,
`putnami infra …`, `putnami dev …`, `putnami contributor …`, `putnami
compose …` and `putnami qualify …`, and `putnami help` of each, with exit
code 2, unless an installed extension declares that root. It always refuses `putnami tree verify …`, `putnami proposals finalize …`
and `putnami help` of each, because the core still answers `tree` and
`proposals`. The refusal of `putnami dev …` names the `extensions` and
`templates` spellings, and the refusal of `putnami contributor …` names
`putnami doctor --machine`, and the refusal of `putnami compose …` names
`putnami serve <project>`. The refusals of `putnami tree verify …` and
`putnami proposals finalize …` name no successor. The refusals link to this
section. A command that no loaded extension declares, a moved SDD command
included, is refused with exit code 2 and a message that says how to add an
extension.

## Project targeting

### Target expressions

```bash
putnami build /typescript/frameworks/web     # Exact project by ID
putnami build /typescript/...                # All projects under /typescript/
putnami build ./relative-path                # Relative to current directory
putnami build web                            # Alias (from projectAliases)
putnami build frontend                       # Group (from groups)
putnami build /a,/b,-/c                      # Union and subtraction
```

### Flags

| Flag | Purpose |
|------|---------|
| `.` | Current project (or all projects under current directory) |
| `--impacted` | Projects affected by git changes (propagates through dependency graph) |
| `--all` | Every project in the workspace |
| `--projects <list>` | Comma-separated project names |
| `--tag <tags>` | Filter by tags (comma-separated). Overrides workspace `excludeTags` for matched tags. |
| `--exclude-tag <tags>` | Exclude by tags (comma-separated) |
| `--exclude <names>` | Exclude by name (comma-separated) |
| `--baseline <branch>` | Custom git baseline for `--impacted`. Without it, `--impacted` resolves workspace `baseline`, the nearest `epicBranches` branch, the trunk (`origin/HEAD`, `origin/main`, `origin/master`), local `main`/`master`, then the upstream tracking ref unless it is the branch's own counterpart. A job command given `--baseline` with no target or `--all` implies `--impacted`. |

### Default behavior

When no target is given:

- **Feature branches** — targets projects impacted vs trunk (`origin/HEAD`, `origin/main`, `origin/master`, then local `main`/`master`)
- **`main`/`master` with a local same-command/params marker** — targets projects impacted vs that marker SHA
- **`main`/`master` with no local marker and an active remote-cache run marker** — targets projects impacted vs the remote marker SHA, if that SHA resolves locally
- **`main`/`master` with no usable marker** — targets all projects

Use `.` when you want current-directory scope instead of the smart default.

## Execution flags

| Flag | Purpose |
|------|---------|
| `--no-cache` | Force re-execution (skip cache reads and writes; the stored entry stays) |
| `--watch`, `-w` | Re-run on file changes (150ms debounce) |
| `--plan` | Show execution plan without running |
| `--verbose`, `-v` | Show job results and diagnostics |
| `--debug` | Stream all job events in real-time (implies `--verbose`) |
| `--dry-run` | Show changes without applying |
| `--continue-on-error` | Don't abort on first failure |
| `--max-parallel <mode\|n>` | Parallelism policy (`auto`, `eco`, `max`) or explicit worker count |
| `--retry <n>` | Retry transient failures |
| `--where local\|remote` | Where the run executes; `local` by default. `remote` hands the run to the extension that declares a runner provider, and runs locally when there is none |

Job commands and extension command groups read `--watch`, `--plan`,
`--dry-run`, `--continue-on-error`, `--max-parallel` and `--retry`, among other
job-only flags. A core command that does not declare one refuses it with a
usage error that names the flag: `putnami projects list --dry-run` fails, while
`putnami projects sync --dry-run` runs.

## Verify a change

While iterating, select the projects you changed with `--projects <a>,<b>`: it keeps the upstream steps they need and skips every project that depends on them, which `--impacted` does not. Before declaring work complete, run the gate once:

```bash
putnami lint,test,build --impacted --enforce-coverage
```

A `putnami.ci.json` replaces this gate with its blocking commands, in the document's order. To diagnose a failure, re-run with `--output=jsonl`, then read `putnami sessions inspect <id>`, `putnami report` and `putnami doctor`. Machine consumers should parse the protocol output, not terminal prose.

## Output modes

| Flag | Format | Use case |
|------|--------|----------|
| *(default)* | Text with progress bars | Interactive terminal |
| `--output=json` | One aggregated result envelope when the run ends | Scripts that read a single document |
| `--output=jsonl` | Streaming JSONL events | CI integration, programmatic consumption |
| `--output=cloud-logging` | Google Cloud structured JSON | Cloud Run (auto-detected via `K_SERVICE`) |

Without `--output`, a run on a terminal that supports it shows a live project table; in CI, on a dumb terminal or with `NO_COLOR` set, it prints text; with `K_SERVICE` set it prints Cloud Logging JSON. Color follows the first of: the `--color` or `--no-color` flag, `PUTNAMI_COLOR`, `NO_COLOR` or `PUTNAMI_NO_COLOR`, then terminal detection. In the progress views `↻` marks a result restored from the cache.

Environment variables: `PUTNAMI_OUTPUT=jsonl`, `PUTNAMI_VERBOSE=true`, `PUTNAMI_QUIET=true`, `PUTNAMI_COLOR=true`, `PUTNAMI_NO_COLOR=true`.

An implicit install before a JSON, JSONL or Cloud Logging command writes its progress to stderr, so stdout stays the requested stream. The test line of the end-of-run summary shows `coverage 93.3% (validation @ abcdef1)` when this run measured none and replays the last validation run's figure, with the commit it came from. [Error handling](06-error-handling.md) covers the failure blocks and the checks summary.

The live JSONL stream is bounded to 1 MiB, or 8 MiB with `--verbose`; `.putnami/sessions/<id>/events.jsonl` holds the complete stream. The `--output=jsonl` stream follows the session stream contract defined by the CLI protocol (`protocols/cli/schemas/result-v2.json`): `task:start` / `task:event` / `task:end` records per task, each stamped `protocolVersion: 2`, closed by one `session:end` aggregate. The subprocess runtime event a `task:event` carries is specified by `protocols/runtime/doc/04-output-contract.md`; the record around it by `protocols/cli/doc/02-result-v2.md`.

## Global flags

| Flag | Purpose |
|------|---------|
| `--help`, `-h` | Show help |
| `--version` | Show CLI version |
| `--quiet`, `-q` | Suppress non-error output |
| `--no-color` | Disable color output |
| `--color` | Force color output |
| `--profile <dev\|test\|production>` | Select the deployment profile (resolution: flag > `PUTNAMI_PROFILE` > workspace `profile` > `dev`) |
| `--trace-profile <path>` | Write a Chrome trace of the run, which Perfetto and `chrome://tracing` open, and print a scheduler tuning report: the parallelism chosen, the critical path and the ready wait per command |

A flag goes after the full command: `putnami <command> [subcommand] [options]`.
A flag before the command word, as in `putnami -v projects list`, between a
command and its subcommand, as in `putnami projects -v describe web`, or before
a word of the command that `help` describes, as in `putnami help -v projects`,
is a usage error that names the flag. `putnami --help`, `putnami --version`,
`putnami help --man`, `putnami help --markdown`, and flags alone, such as
`putnami -v` or `putnami --output json`, still print help, the reference or the
version. Shell completion offers nothing after a flag that comes before
the command or before a word of the command that `help` describes.

## Job-specific flags

Extensions declare their own flags, which the CLI passes to the job:

```bash
# The --target flag is declared by @putnami/go for the build command
putnami build --all --target linux/amd64
```

Global flags end at the first `--`: every argument after it reaches the job as written, so `putnami run my-job -- --verbose` leaves the CLI's own output unchanged.

A job flag takes the next argument as its value when that argument does not begin with a hyphen, or holds several words; otherwise the flag is `true`. A one-word value that begins with a hyphen needs the `=` spelling, because `--args --gate` reads as two flags:

```bash
putnami run my-job --args "--check --dry-run"
putnami run my-job --args=--gate
```

Use `=` as well when the first word of the value holds `=`, as in `--args="--port=3000 --watch"`. A switch such as `--verbose` takes no value but accepts an inline boolean: `--verbose=false` leaves it off, and `--color=false` is `--no-color`. Any other inline value on a switch is a usage error. A flag no command declares is passed through to the job, with a typo suggestion when it looks like a known flag.

## Shell completion

The install script sets up completions automatically. Manual setup:

```bash
# Bash
putnami completion bash > ~/.local/share/bash-completion/completions/putnami

# Zsh (oh-my-zsh)
mkdir -p ${ZSH_CUSTOM:-~/.oh-my-zsh/custom}/completions
putnami completion zsh > ${ZSH_CUSTOM:-~/.oh-my-zsh/custom}/completions/_putnami

# Zsh (without oh-my-zsh)
mkdir -p ~/.zfunc
putnami completion zsh > ~/.zfunc/_putnami

# Fish
putnami completion fish > ~/.config/fish/completions/putnami.fish
```

`putnami upgrade --cli` refreshes the installed completion file for your current
shell. For zsh, clear the completion cache after an upgrade if completions still
look stale:

```bash
rm -f ~/.zcompdump*
exec zsh
```

Completions cover commands, subcommands, project names, flags, and flag values.
After `putnami help`, completion offers the command names, then the
subcommands of the command you typed, and no project name.
After a flag that takes a value, completion offers that flag's values only:
project targets after `--projects`, project names after `--exclude`, the listed
values of a flag such as `--output`, and nothing for a free value such as
`--baseline`.

## Dynamic command loading

The CLI builds its command tree dynamically from installed extensions. This keeps the core small while ensuring the CLI always reflects what is actually installed:

- Different workspaces get different commands based on their extensions
- Help output stays accurate because commands are discovered at runtime
- AI agents see the same command surface as developers

Run `putnami --help` to see the full command tree for your workspace.

## Support and maturity

`@putnami/cli` is stable under the repository's pre-1.0 migration policy: breaking changes may ship in a minor release, with a changelog entry and a migration path. Support status and feature maturity are separate: the first is the compatibility promise, the second describes the evidence behind a feature. Evidence is never hand-authored; the build and test producers emit it.

Python integration is experimental, explicit opt-in, non-default, and does not claim Go or TypeScript parity. `@putnami/sdd`, which provides `features`, `specs`, `architecture` and `contracts`, is experimental on the same terms. The current license remains FSL-1.1-MIT.

The internal `@putnami/cli-model` module holds the pure workspace, extension, planning and result data of the CLI. It is unpublished, absent from the support catalog and not a public API.

In a repository that provides `./putnamiw`, use that wrapper for build, test, lint, dependency and generation workflows.
