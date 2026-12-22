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
| | `PUTNAMI_REGISTRY_URL` | Registry to install from; plain `http` is refused unless it is loopback or `PUTNAMI_ALLOW_INSECURE_REGISTRY=1` is set |

`install.sh --help` lists the remaining options. To install an older CLI, pass its version: `curl -fsSL https://putnami.dev/install.sh | bash -s -- --version 1.2.3`. To make one workspace run an older CLI without touching the installed one, use `putnami pin 1.2.3`.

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

These built-in commands manage workspace infrastructure. `putnami help <command>` gives the usage and flags of each; this section holds only the behavior the catalog does not.

- `putnami init` adopts the repository it runs in. Without `--extension`, `--from` or `--project` it proposes the languages it finds markers for; outside a terminal it writes nothing and prints the command to run. `init --from <tool>` turns a Pants, Bazel, Nx, moon, Turborepo or Rush repository into a workspace; in an existing workspace it only prints what it would write until `--apply`. See [Adopt Putnami on an existing monorepo](/docs/labs/monorepo-tools/adopt-putnami-on-an-existing-monorepo). `init --from next` adopts a Next.js app with `@putnami/next`: its build, lint and test run the app's own scripts until its routes move to a Putnami project, and the workspace receives the `migrate-from-next` skill that moves them. An `init --from` that fails before its adoption task starts moving files removes the files it wrote and restores the root files it changed, so the same command can run again; once the task moved a file, it removes nothing
- `putnami projects` commands name a project by its ID or its name.
- `putnami extensions update` never moves a pin on a channel to an older build: it prints `kept:`. To go back, name the exact version. `--user` pins extensions in the user scope (`~/.putnami/user`), outside any workspace
- An extension is a workspace project: `putnami test <project>` and `putnami package <project>` work on it.
- `putnami upgrade` works against the `stable` channel. `putnami upgrade --channel <name>` installs the CLI as `putnami-go-<name>`, as the installer does, so `putnami init` resolves on that channel by default. An extension or template that `putnami.workspace.json` pins to one exact release gets its new release written to that pin and to `putnami.lock.json`; ranges, channels and unpinned entries stay as they are. See the [Upgrade Putnami](/docs/how-to/upgrade-putnami) guide.
- A fresh checkout, a new worktree or a CI runner runs `putnami install` once before its first command, and again only when `putnami.lock.json` or an extension's lockfile changed. Set `PUTNAMI_NO_AUTO_INSTALL=1` to turn it off, for a pipeline that installs explicitly.
- `install`, `init` and `upgrade` write the host hooks an extension declares into `.claude/settings.json` (Claude Code) and `.codex/hooks.json` (Codex) when the workspace opts into that extension's agent content and binds the collaboration contract the hooks need. They keep every entry they did not write and remove their own when the opt-in or the binding goes away. `putnami doctor` reports a host whose hook file lacks them.
- `putnami doctor --environment` reports, read-only, the environment cached tasks will receive: for each selected project, the inherited variables its extensions' catalogs class (with the line to write for a setting that contradicts the configuration), the machine files that exist, its unlocked sources, and the extensions that declare no catalog.
- `putnami config` merges three scopes, a later one overriding an earlier one: `~/.putnami/config.json` (user-wide), `putnami.workspace.json` at the workspace root, and the `putnami.json` of the current directory when it is not the root. `PUTNAMI_REGISTRY_URL` overrides the registry the CLI updates from (default `https://put.putnami.dev`).
- `putnami cache clean` deletes this repository's shared build cache, `--all` every repository's store; `cache verify` runs the workspace gate twice and fails on a cache key or restore that differs.
- `putnami report` exits 1 when the run recorded no report under `.putnami/reports/<session-id>.json`; `putnami migrate vnext --check` exits 2 when a `putnami.lock.json` migration is pending.
- `putnami machine`: the machine process keeps the engine warm between runs, with the same results and exit code. It is on by default on Linux and macOS; `PUTNAMI_MACHINE=off` turns it off. `putnami machine status` shows what the last run answered, keyed and looked up, and why it loaded and planned again.
- `putnami context pack --task <name>` prints the page `doc/build-a-<name>.md` of a `@putnami` package the project depends on.
- `putnami pin <version>` records the per-platform digest of the CLI in `putnami.lock.json`; `putnami cli use <name>` switches the active CLI to an installed `putnami-<name>`.
- `putnami telemetry off` also deletes the local buffer. See [CLI telemetry](/docs/concepts/cli-telemetry).

### `putnami sessions`

Each run records `.putnami/sessions/<id>/` with `plan.json`, `events.jsonl` and `session.json`; `latest` points at the most recent run. The store keeps 20 sessions; `sessions.keep` in the config sets another count. `putnami sessions export` streams every retained `session.json`: run it before you delete a worktree. `PUTNAMI_SESSION_REPORTER=<extension>` hands each run to an installed `session-reporter` extension; reporting never changes the exit code.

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

`.` targets the current project, or all projects under the current directory. `--tag` overrides the workspace `excludeTags` for the tags it matches. `--impacted` compares against `--baseline`; [Dependency graph and `--impacted`](01-workspace.md#dependency-graph-and---impacted) gives how the baseline resolves when it is omitted.

With no target, a feature branch targets the projects impacted against the trunk, and `main`/`master` targets the projects impacted since the last run of the same command, or all projects when there is none. A feature branch in a repository with no trunk ref, such as a new repository whose only branch is the work branch, targets all projects and says `all projects (no trunk branch)`. Use `.` for current-directory scope instead.

## Global flags

<!-- catalog:flags:generated:begin -->
| Flag | Summary |
|------|---------|
| `--verbose`, `-v` | Show job results and diagnostics |
| `--debug`, `-d` | Stream all events in real-time |
| `--watch`, `-w` | Re-run on file changes |
| `--plan` | Show execution plan without running |
| `--help`, `-h` | Show help |
| `--all` | All projects |
| `--impacted` | Projects affected by git changes |
| `--projects <list>` | Comma-separated project names |
| `--tag <tags>` | Filter by tags |
| `--exclude-tag <tags>` | Exclude by tags |
| `--exclude <names>` | Exclude by name |
| `--baseline <branch>` | Custom git baseline for --impacted; a job command with no target or --all implies --impacted |
| `--impacted-strict` | Fail when baseline can't be resolved |
| `--providers <list>` | Credentials to ask the credential provider for: install, publish (comma list) |
| `--credential-fd <n>` | Read the run credential from descriptor \<n>; keeps it out of every environment and file; custody level 2 |
| `--no-cache` | Force re-execution (skip cache) |
| `--no-cache-projects <list>` | Force re-execution of these projects only |
| `--cache-trust <policy>` | Remote cache trust: ci \| any \| none |
| `--continue-on-error` | Don't abort on first failure |
| `--max-parallel <mode\|n>` | Parallelism: auto \| eco \| max \| number |
| `--resource <name=units>` | Budget for a named shared resource (repeatable) |
| `--cpu-policy <policy>` | CPU ceiling policy: critical-path \| measured |
| `--retry <n>` | Retry transient failures |
| `--retry-failed` | Re-run tasks whose identical failure is cached |
| `--fail-on-drift` | Fail on a committed generated output the run refreshed, as CI does, instead of warning or running again on it |
| `--profile <profile>` | Deployment profile: dev \| test \| production |
| `--serve-env <->` | Read the serve steps' process environment from stdin: one JSON object of string variables |
| `--dry-run` | Show changes without applying |
| `--output <format>` | Output format: text \| json \| jsonl \| cloud-logging |
| `--json` | Shorthand for --output=json |
| `--quiet` | Suppress non-error output |
| `--color` | Force color output |
| `--no-color` | Disable color output |
| `--trace-profile <path>` | Collect trace events (Chrome trace format) |
<!-- catalog:flags:generated:end -->

`--debug` implies `--verbose`. `putnami --version` (`-V`) prints the CLI version.

A core command that does not declare a flag refuses it: `putnami projects list --dry-run` fails. The project selection flags (`--all`, `--impacted`, `--projects`, `--tag`, `--exclude-tag`, `--baseline`) and `--no-cache` follow the same rule: `putnami telemetry on --impacted` fails, and `putnami help <command>` lists the ones a command takes. `--profile` resolves from the flag, then `PUTNAMI_PROFILE`, then the workspace `profile`, then `dev`.

A flag goes after the full command: `putnami <command> [subcommand] [options]`. Before the command word (`putnami -v projects list`) or between a command and its subcommand, it is a usage error.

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
