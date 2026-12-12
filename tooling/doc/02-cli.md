# Commands

The Putnami CLI is the single entry point for your workspace. It abstracts the underlying toolchains and provides a consistent interface for developers, CI systems, and AI agents.

New to a workspace? Run `putnami workspace describe`, `putnami projects list` and `putnami context map`, preview a run with `--plan`, then [verify a change](#verify-a-change). An agent uses these same commands: see [Develop with AI assistants](/docs/how-to/develop-with-ai).

## Installation

```bash
curl -fsSL https://putnami.dev/install.sh | bash
export PATH="$HOME/.putnami/bin:$PATH"
```

Supported platforms are macOS and Linux on `amd64` or `arm64`. Windows support is suspended since 2026-11-26: no Windows build is published, and `https://putnami.dev/install.ps1` installs nothing. See the [decision](https://github.com/Putnami/putnami/blob/main/tooling/cli/decisions/windows-support-is-suspended.json).

The installer verifies the download against the registry's SHA-256 and never uses `sudo`: it installs into `~/.putnami/bin` and links `putnami` only into a writable directory already on your `PATH`; otherwise it prints the `export` line above and appends it to your shell startup file. See the [Getting Started](/docs/getting-started) guide for the full walk-through.

| Flag | Environment | Purpose |
|------|-------------|---------|
| `--version <v>` | `PUTNAMI_VERSION` | Channel (`latest`, `stable`, `canary`) or exact version; default `latest` |
| `--install-dir <dir>` | `PUTNAMI_INSTALL_DIR` | Install as `putnami` in this directory |
| `--no-agent-hosts` | `PUTNAMI_NO_AGENT_HOSTS=1` | Leave the Claude Code and Codex configuration alone |
| | `PUTNAMI_REGISTRY_URL` | Registry to install from; plain `http` is refused unless it is loopback |

To install an older CLI, pass its version: `curl -fsSL https://putnami.dev/install.sh | bash -s -- --version 1.2.3`. To make one workspace run an older CLI without touching the installed one, use `putnami pin 1.2.3`.

To run one extension command in any directory, with no workspace, use the run form (`--run <command>` or `PUTNAMI_RUN` set the same value). It installs the CLI, pins the extension for your user, and runs `putnami <command>`:

```bash
curl -fsSL "https://putnami.dev/install.sh?run=<command>" | bash
```

### The workspace wrapper

A repository that builds the CLI from source provides `./putnamiw`: it builds the CLI from the repository, reuses the build while the sources are unchanged, and runs it. In such a workspace, use `./putnamiw` for build, test, lint, dependency and generation workflows; an installed `putnami` is refused there.

- `./putnamiw --bootstrap <args>` rebuilds from source even when the build is up to date.
- `./putnamiw --download <args>` downloads a pre-built binary, verified against the registry SHA-256, so no Go is needed. It is for consumer workspaces and refused in a repository that holds `tooling/cli`.

The local loop (install, build, test, serve, local cache) needs no cloud extension or credential; `publish` or `deploy` without theirs fails with a `putnami install` hint.

## Command index

The list is generated from the command catalog; `putnami help <command>` gives flags. The tree is built from the installed extensions, so `putnami --help` shows each workspace's own commands.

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

The development verbs (`build`, `test`, `lint`, `serve`, `run`, `format`, `package`, `publish`, `deploy`, `generate`, `validate`) come from extensions, not from this index.

## Job commands

Job commands are provided by extensions and run across projects:

```bash
putnami build .              # Build the current project
putnami test --impacted      # Test only what changed
putnami lint --all           # Lint the whole workspace
putnami serve my-app         # Serve an app with its dependencies
putnami package .            # Create distributable artifacts
```

Run several jobs in one invocation, in the order given, with the same project selection:

```bash
putnami lint,test,build --impacted
```

### Command aliases

The language extensions install single-letter shortcuts: `b` build, `t` test, `l` lint, `s` serve, `f` format, `p`/`P` publish, `d`/`D` deploy. Define custom aliases in `putnami.workspace.json`:

```json
{
  "aliases": {
    "ci": "lint,test,build",
    "dev": "serve"
  }
}
```

## Structured commands

These built-in commands manage workspace infrastructure.

### `putnami workspace`

- `putnami workspace init` (alias `putnami init`) — Initialize a workspace in the current directory, or adopt the repository it runs in
  - `--extension <languages>` — Declare and install the extension of each language (`dart`, `dotnet`, `go`, `java`, `php`, `python`, `ruby`, `rust`, `swift`, `typescript`; `ts` and `py` are accepted), or a comma-separated list such as `rust,java`. When the repository holds a marker of a declared language, such as a `Cargo.toml`, its projects join the workspace
  - Without `--extension`, `--from` or `--project`, `init` proposes the languages it finds markers for; outside a terminal it writes nothing and prints the command to run
  - `<project>` or `--project <name>` — Scaffold an initial project from the starter of the first `--extension` language; `--template <name>` renders another template (`putnami init --help` lists them); `--project-path <path>` sets its path
  - `--channel <name>` — Resolve extensions, template and starter dependencies on one release channel (default: `PUTNAMI_CHANNEL`, then the channel the CLI was installed from, then `latest`)
- `putnami workspace describe` — Show workspace configuration
- `putnami init --from <tool>` — Turn a repository that Pants, Bazel, Nx, moon, Turborepo or Rush describes into a workspace: each of the tool's packages becomes a project
  - `--mode import|delegate` — For Nx, moon, Turborepo and Rush: `import` lets Putnami's runner and cache take over the targets it can map (default), `delegate` keeps the tool running each target
  - `--apply` — In an existing workspace, `init --from` only prints what it would write; `--apply` writes it

  See [Adopt Putnami on an existing monorepo](/docs/labs/monorepo-tools/adopt-putnami-on-an-existing-monorepo)

### `putnami projects`

- `putnami projects list` — List all projects with paths and tags
- `putnami projects create <name> --template <template>` — Scaffold a new project from a template
- `putnami projects describe <project>` — Show project details
- `putnami projects sync` — Sync project configuration (e.g., Go workspace)
- `putnami projects tag <project> [tags]` — Manage project tags
- `putnami projects owner <path>` — List the projects that own a workspace-relative path
- `putnami projects deps <project>` — List the projects it depends on; `--dependents` lists the projects that depend on it, `--transitive` follows the edges to the end
- `putnami projects why <from> <to>` — Say whether a change to `<from>` impacts `<to>`, with the path and the tasks `<to>` runs
- `putnami scopes list` — List the scopes declared by `putnami.json` `scopes` and `includes`

`projects list`, `describe`, `owner`, `deps` and `why` accept `--output=jsonl`. A project is named by its ID or its name.

### `putnami extensions` and `putnami templates`

- `putnami extensions install [<name>@<version>]` — Install extensions from workspace config, or one at an exact version
- `putnami extensions update` — Update to the latest compatible versions. On a channel it never moves a pin to an older build: it prints `kept:`. To go back, name the exact version
- `putnami extensions list` / `remove <ext>` / `validate [path]` — List, remove or validate extensions
- `putnami extensions install --user <@scope/name[@version]>`, `list --user`, `remove --user <ext>` — Pin, list or drop extensions in the user scope (`~/.putnami/user`), outside any workspace
- `putnami templates install` / `update` / `list` / `remove <name>` / `validate [path]` / `test [path]` / `package [path]` — The same for templates; `test` renders a template, creates a project from it, builds and tests it

An extension is a workspace project: `putnami test <project>` and `putnami package <project>` work on it.

### `putnami upgrade`

`putnami upgrade` upgrades the CLI, extensions, templates and framework dependencies against the `stable` channel. Narrow or redirect it with `--cli`, `--extensions`, `--deps`, `--channel canary`, `--version 1.2.3` or `--release rs_<64-hex> --namespace putnami`; `--global` upgrades the CLI in `~/.putnami/bin` instead of the workspace pin and implies `--cli`; `--dry-run` prints the plan without changing files.

An extension or template that `putnami.workspace.json` pins to one exact release gets its new release written to that pin and to `putnami.lock.json`; ranges, channels and unpinned entries stay as they are. See the [Upgrade Putnami](/docs/how-to/upgrade-putnami) guide.

### `putnami deps`

- `putnami install` — Install workspace dependencies across all active technologies; with an extension name (`putnami install @putnami/go`), install that extension
- `putnami deps install` — Install dependencies and run extension workspace installers
- `putnami deps add <dependency>` / `remove <dependency>` — Edit one project's language manifest: the project `--projects <name>` names, or else the only project whose extension supports it. `--dry-run` prints the edit
- `putnami deps prune` — Remove the declared edges no import backs; `--dry-run` lists them

A fresh checkout, a new worktree or a CI runner runs `putnami install` once before its first command, and again only when `putnami.lock.json` or an extension's lockfile changed. Set `PUTNAMI_NO_AUTO_INSTALL=1` to turn it off, for a pipeline that installs explicitly.

`install`, `init` and `upgrade` write agent host hooks into `.claude/settings.json` (Claude Code) and `.codex/hooks.json` (Codex), keeping every entry they did not write. `putnami doctor` reports a host whose hook file lacks them.

### `putnami config`

`putnami config show` prints the merged configuration and `putnami config set <key> <value>` sets a value (dot-notation paths). Three scopes merge, a later one overriding an earlier one: `~/.putnami/config.json` (user-wide), `putnami.workspace.json` at the workspace root, and the `putnami.json` of the current directory when it is not the root. `PUTNAMI_REGISTRY_URL` overrides the registry the CLI updates from (default `https://put.putnami.dev`).

### `putnami cache`

- `putnami cache clean [--all]` — Delete this repository's shared build cache; `--all` deletes every repository's store
- `putnami cache gc` — Garbage-collect the machine-global stores down to their byte budgets
- `putnami cache verify` — Run the workspace gate twice and fail on a cache key or restore that differs

### `putnami sessions`

- `putnami sessions list [--revision <sha>]` / `inspect <id>` — List recorded job sessions, or show one
- `putnami sessions export [--since <RFC 3339 time>]` — Stream every retained `session.json`; run it before you delete a worktree
- `putnami sessions summary [--command lint,test,build,validate]` — One row per recorded run, filtered by command set
- `putnami sessions replay --session <id>` — Resume the delivery of a session to its reporters

Each run records `.putnami/sessions/<id>/` with `plan.json`, `events.jsonl` and `session.json`; `latest` points at the most recent run. The store keeps 20 sessions; `sessions.keep` in the config sets another count. `PUTNAMI_SESSION_REPORTER=<extension>` hands each run to an installed `session-reporter` extension; reporting never changes the exit code.

### Other commands

- `putnami report` — Print the report a finished run recorded under `.putnami/reports/<session-id>.json`; `--session <id>` reads another one. It exits 1 when there is none
- `putnami migrate vnext --check` / `--apply` — Report the pending `putnami.lock.json` migration (exits 2 when one is pending), or perform it
- `putnami machine status` / `stop` / `on` / `off` — The machine process keeps the engine warm between runs, with the same results and exit code. It is on by default on Linux and macOS; `PUTNAMI_MACHINE=off` turns it off
- `putnami context generate [--force]` — Regenerate the Putnami guidance block in `CLAUDE.md` and `AGENTS.md`; `context map` prints the workspace orientation map (`--output=json` for data); `context pack` prints each project's agent-context document, or with `--task <name>` the page `doc/build-a-<name>.md` of a `@putnami` package it depends on
- `putnami pin <version>` — Run exactly this CLI in this workspace, recording its per-platform digest in `putnami.lock.json`; `putnami pin` shows the pin and `--remove` drops it
- `putnami telemetry status` / `on` / `off` / `show` — Show the effective state, opt in, opt out (also deletes the local buffer), or print the buffered events. See [CLI telemetry](/docs/concepts/cli-telemetry)
- `putnami tree fingerprint` — Print the digest of the worktree
- `putnami cli list` / `use <name>` (`--global` for `~/.putnami/bin`) — List the installed CLI binaries and switch the active one to an installed `putnami-<name>`

### Collaboration contracts

A workspace that binds a provider to a collaboration contract in `options.collaboration` gets one command group per contract, such as `tasks`, `proposals` or `memory`:

Run `putnami <contract> <operation> [--input <json> | --input-file <path|->] [--output=json]`; `putnami <contract>` lists its operations. The command exits 0 only when the outcome is `ok`, 1 for every other outcome, and 2 for a usage error. Putnami never retries a call: repeat an unresolved create with the same `idempotencyKey`. See the [collaboration operations](https://github.com/Putnami/putnami/blob/main/protocols/collaboration/doc/01-operations.md#failures).

## Commands that left the core CLI

These commands left the core CLI. Most moved into the extension that owns their domain and work once a workspace declares it; `change-plan` has no successor command, since its document is the projection of an impact plan; `compose` was removed in favor of `putnami serve <project>`.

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

The CLI refuses `putnami channel …`, `ci …`, `change-plan`, `infra …`, `dev …`, `contributor …`, `compose …` and `qualify …`, and `putnami help` of each, with exit code 2, unless an installed extension declares that root. It always refuses `putnami tree verify …` and `putnami proposals finalize …`, because the core still answers `tree` and `proposals`. The refusal names the successor when there is one and links to this section. Any command no loaded extension declares, a moved SDD command included, is refused with exit code 2 and a message that says how to add an extension.

## Project targeting

```bash
putnami build /typescript/frameworks/web     # Exact project by ID
putnami build /typescript/...                # All projects under /typescript/
putnami build ./relative-path                # Relative to current directory
putnami build web                            # Alias (from projectAliases)
putnami build frontend                       # Group (from groups)
putnami build /a,/b,-/c                      # Union and subtraction
```

| Flag | Purpose |
|------|---------|
| `.` | Current project (or all projects under current directory) |
| `--impacted` | Projects affected by git changes (propagates through dependency graph) |
| `--all` | Every project in the workspace |
| `--projects <list>` | Comma-separated project names |
| `--tag <tags>` | Filter by tags (comma-separated). Overrides workspace `excludeTags` for matched tags. |
| `--exclude-tag <tags>` | Exclude by tags (comma-separated) |
| `--exclude <names>` | Exclude by name (comma-separated) |
| `--baseline <branch>` | Git baseline for `--impacted`; without it, the workspace `baseline`, then the trunk (`origin/HEAD`, `origin/main`, `origin/master`, local `main`/`master`). With no target, it implies `--impacted` |

With no target, a feature branch targets the projects impacted against the trunk, and `main`/`master` targets the projects impacted since the last run of the same command, or all projects when there is none. Use `.` for current-directory scope instead.

## Execution flags

| Flag | Purpose |
|------|---------|
| `--no-cache` | Force re-execution (skip cache reads and writes) |
| `--watch`, `-w` | Re-run on file changes |
| `--plan` | Show execution plan without running |
| `--verbose`, `-v` | Show job results and diagnostics |
| `--debug` | Stream all job events in real-time (implies `--verbose`) |
| `--dry-run` | Show changes without applying |
| `--continue-on-error` | Don't abort on first failure |
| `--max-parallel <mode\|n>` | Parallelism policy (`auto`, `eco`, `max`) or explicit worker count |
| `--retry <n>` | Retry transient failures |
| `--where local\|remote` | Where the run executes; `local` by default |

A core command that does not declare a flag refuses it: `putnami projects list --dry-run` fails.

## Verify a change

While iterating, select the projects you changed with `--projects <a>,<b>`: it skips every project that depends on them, which `--impacted` does not. Before declaring work complete, run the gate once:

```bash
putnami lint,test,build --impacted --enforce-coverage
```

A `putnami.ci.json` replaces this gate with its blocking commands. To diagnose a failure, re-run with `--output=jsonl`, then read `putnami sessions inspect <id>`, `putnami report` and `putnami doctor`. Machine consumers should parse the protocol output, not terminal prose.

## Output modes

| Flag | Format | Use case |
|------|--------|----------|
| *(default)* | Text with progress bars | Interactive terminal |
| `--output=json` | One aggregated result envelope when the run ends | Scripts that read a single document |
| `--output=jsonl` | Streaming JSONL events | CI integration, programmatic consumption |
| `--output=cloud-logging` | Google Cloud structured JSON | Cloud Run (auto-detected via `K_SERVICE`) |

In CI, on a dumb terminal or with `NO_COLOR` set, the default is plain text. Color follows the first of: `--color` or `--no-color`, `PUTNAMI_COLOR`, `NO_COLOR` or `PUTNAMI_NO_COLOR`, then terminal detection.

`PUTNAMI_OUTPUT`, `PUTNAMI_VERBOSE`, `PUTNAMI_QUIET`, `PUTNAMI_COLOR` and `PUTNAMI_NO_COLOR` set the matching flags.

The `--output=jsonl` stream follows the session stream contract of the CLI protocol (`protocols/cli/schemas/result-v2.json`): `task:start` / `task:event` / `task:end` records per task, each stamped `protocolVersion: 2`, closed by one `session:end` aggregate. `.putnami/sessions/<id>/events.jsonl` holds the complete stream; `protocols/cli/doc/02-result-v2.md` specifies the record. [Error handling](06-error-handling.md) covers the failure blocks and the checks summary.

## Global flags

| Flag | Purpose |
|------|---------|
| `--help`, `-h` | Show help |
| `--version` | Show CLI version |
| `--quiet`, `-q` | Suppress non-error output |
| `--no-color` | Disable color output |
| `--color` | Force color output |
| `--profile <dev\|test\|production>` | Select the deployment profile (resolution: flag > `PUTNAMI_PROFILE` > workspace `profile` > `dev`) |
| `--trace-profile <path>` | Write a Chrome trace of the run |

A flag goes after the full command: `putnami <command> [subcommand] [options]`. Before the command word (`putnami -v projects list`) or between a command and its subcommand, it is a usage error.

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

A switch such as `--verbose` takes no value but accepts `--verbose=false`. A flag no command declares is passed through to the job.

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

`putnami upgrade --cli` refreshes the installed completion file. For zsh, clear the completion cache after an upgrade if completions look stale:

```bash
rm -f ~/.zcompdump*
exec zsh
```

Completions cover commands, subcommands, project names, flags, and flag values.

## Support and maturity

`@putnami/cli` is stable under the repository's pre-1.0 migration policy: breaking changes may ship in a minor release, with a changelog entry and a migration path. Support status and feature maturity are separate: the first is the compatibility promise, the second describes the evidence behind a feature. Evidence is never hand-authored; the build and test producers emit it.

Python integration is experimental, explicit opt-in, non-default, and does not claim Go or TypeScript parity. `@putnami/sdd`, which provides `features`, `specs`, `architecture` and `contracts`, is experimental on the same terms. The current license remains FSL-1.1-MIT.

The internal `@putnami/cli-model` module holds the pure workspace, extension, planning and result data of the CLI. It is unpublished, absent from the support catalog and not a public API.

In a repository that provides `./putnamiw`, use that wrapper for build, test, lint, dependency and generation workflows.
