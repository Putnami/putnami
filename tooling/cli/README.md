# go.putnami.dev/tooling/cli

Polyglot build orchestrator for monorepo workspaces. A single static Go binary that reads extension manifests, resolves a dependency DAG, and executes tasks in parallel via subprocesses.

## Features

- **Manifest-driven orchestration**: reads `putnami.extension.json` declaratively and runs extension code as subprocesses, never in-process
- **Multi-command execution**: `putnami lint,test,build --impacted` in a single invocation
- **Impact analysis**: `--impacted` runs only on projects affected by git changes, with transitive propagation
- **Parallel DAG scheduling**: dependency-aware ordering over a bounded worker pool
- **Content-addressed caching**: local store, optional remote cache through a provider extension
- **Watch mode**: `--watch` replans on file changes; `serve` restarts the workload
- **Output formats**: live terminal, text, JSONL, Google Cloud Logging
- **Session recording**: an audit trail with the plan and the event stream of each run
- **Shell completion**: bash, zsh and fish

## Layout

The CLI is two modules:

- **`tooling/cli`** (`go.putnami.dev/tooling/cli`): the orchestrator, one package per command surface under `internal/commands/`, and the engine under `internal/`.
- **`tooling/cli-model`** (`go.putnami.dev/cli/model`): the data model (`workspace`, `extension`, `jobs`). It requires only `go.putnami.dev/protocol/*` and cannot import the CLI.

[Internals](doc/01-internals.md) maps the packages and the rules that keep them apart.

## Installation

```bash
curl -fsSL https://putnami.dev/install.sh | bash
```

macOS and Linux, on `amd64` or `arm64`. The installer verifies the download
against the digest the registry advertises for it, refuses what it cannot verify,
and never uses `sudo`. The [CLI page](../doc/02-cli.md) describes the installer and its
options, and the [installer decision](doc/adr/install-trust-and-release-smoke.md)
records what it trusts and refuses.

Upgrade an existing install with `putnami upgrade --global` — the script is
only needed for the first install.

Or use the workspace wrapper (no manual install needed):

```bash
./putnamiw build --impacted
```

## Quick Start

```bash
# Initialize a workspace
putnami workspace init

# Install extensions, install hooks, agent workflows, and dependencies
putnami install

# Build with the smart default selection
putnami build

# Test only what changed
putnami test --impacted

# Lint, test, and build in one shot
putnami lint,test,build --impacted

# Serve with hot-reload
putnami serve my-app

# Preview execution plan
putnami build --impacted --plan
```

The `@putnami/contributor` extension supplies the `build`, `spec`, `design`,
`review`, and `check` workflows, plus the explicit
`content-bump` utility. Its `putnami change language` checks repository
prose and task records; the core's `putnami doctor --machine` reports local check
capacity. Its `putnami change verify --workflow FILE` checks a separately
versioned local workflow record. With a configured proposals provider, its
`putnami change finalize` publishes the branch: it consumes current
verification and does not rerun the gate.

## Documentation

The user documentation is published with the framework docs, from `tooling/doc`:

- **[Workspace](../doc/01-workspace.md)**: discovery, projects, dependency graph, configuration, version lines
- **[CLI](../doc/02-cli.md)**: installation, commands, selection, output, sessions, environment variables
- **[Jobs and caching](../doc/03-jobs-&-caching.md)**: planning, execution, cache keys and stores, remote cache, watch
- **[Extensions](../doc/04-extensions.md)**: manifests, pipelines, the JSONL event protocol, providers
- **[Templates](../doc/05-templates.md)**: project and workspace templates
- **[Error handling](../doc/06-error-handling.md)**: exit codes, diagnostics, failure output
- **[Releases](../../RELEASE.md)**: cadence, checklist, version lines, provenance and rehearsal
- **[Workload qualification](../dev/doc/01-workload-qualification.md)**: `putnami serve` and `qualify`, served by `@putnami/dev`

The contracts the CLI implements are specified beside the code that owns them:
[CLI results and sessions](../../protocols/cli/doc/), [extensions](../../protocols/extension/doc/),
[cache and provider RPC](../../protocols/cache/README.md),
[portable runner](../../protocols/runner/README.md) and
[collaboration](../../protocols/collaboration/README.md). Behavior is held by the
executable specs in `specs/` and `features/`.

For contributors, `tooling/cli/doc` holds:

- **[Internals](doc/01-internals.md)**: modules, boot sequence, package layout, engine mechanics
- **[Compatibility and migration](doc/02-compatibility-and-migration.md)**: the supported version window per artifact format and the remedy for each refusal
- **[Telemetry](doc/cli-telemetry-lia.md)**: the legitimate-interest assessment behind the anonymous usage counts
- **[Release rehearsal report](doc/reports/release-rehearsal.md)**: the recorded GO/NO-GO verdict for the intended public release
- **[Design records](doc/adr/)**: one record per one-way door

## Command Reference

The command list is **generated from the command catalog**, never hand-written — a table in a README
is one more copy that drifts:

```bash
putnami help                 # categorized command list with global flags
putnami help <command>       # one command: usage, flags, examples, related commands
putnami help --markdown      # the full reference as Markdown
putnami help --man           # the full reference as a man page
```

`putnami help --markdown` is the complete reference: job commands, every
structured command with its subcommands and flags, the global flags
`putnami help` lists, and the aliases of the loaded verb vocabulary. The [CLI page](../doc/02-cli.md) explains the concepts around it.
