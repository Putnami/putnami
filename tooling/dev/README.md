# `@putnami/dev`

The development verb vocabulary, the version commands, the supervisor of
`putnami serve`, workload qualification, and the version pin check of
`putnami validate`. The extension's manifest declares
the eleven development verbs, in the order help lists them, with the
description, aliases, related commands and default traits of each. The
language extensions declare and run the jobs of every verb; the serve verb
names `serve-up` as its supervisor, which starts the whole system. Its
executable serves `putnami version get`, `putnami version notes`,
`putnami version tag`, `putnami serve` (through `serve-up`),
`putnami qualify` and the version pin step of `putnami validate`.

The Go, TypeScript and Python extensions name `@putnami/dev` in their
`extensionDependencies`, so installing any of them installs this extension
too.
The [development-verbs specification](specs/development-verbs.json) states what
this extension declares, the
[version-commands specification](specs/version-commands.json) how it serves the
version commands, the
[workload-qualification specification](specs/workload-qualification.json) how
it serves qualify, and the [local-system specification](specs/local-system.json)
how `putnami serve` starts the whole system.

## The verbs

| Verb | Aliases | Default traits | Kind, workload and effects |
|---|---|---|---|
| `build` | `b` | none | `files` kind |
| `test` | `t` | none | `verification` kind |
| `lint` | `l` | none | `diagnostics` kind |
| `serve` | `s` | requires a runnable project | `serve` workload |
| `run` | none | requires a runnable project | `once` workload |
| `format` | `f` | none | rewrites sources |
| `package` | none | injects the project's publish channels | none |
| `publish` | `p`, `P` | injects the publish channels; changes a registry | none |
| `deploy` | `d`, `D` | changes a cloud | consumes the release set |
| `generate` | none | none | none |
| `validate` | none | none | `criteria` kind |

The core CLI declares none of these verbs. Help and completion take each
verb's description, aliases and related commands from this vocabulary, and the
CLI runs a verb where a loaded extension declares its command. The kind, workload and
effects need CLI contract 11. The manifest claims contract 15, which a
command group whose default subcommand takes a positional needs. A job takes them from
its verb unless its command declares its own `traits`, which replace the
verb's wholesale. The CLI reads a command's workload, source rewriting and
side effects from these traits, not from its name; the [verbs
reference](../../protocols/extension/doc/06-verbs.md) defines each value.

## Use it

A workspace receives the extension through a language extension. To declare
it directly:

```json
{
  "extensions": ["@putnami/dev"]
}
```

This repository declares it by path (`/tooling/dev`), which satisfies the
dependency of every language extension the repository loads by path.

## The version commands

| Command | What it does |
|---|---|
| `putnami version get [--scope <line>]` | Prints each version line with the version HEAD has on it, or only the line `--scope` names. `--output=json` and `--output=jsonl` print one result envelope. |
| `putnami version notes <line>@<version>... [--dry-run] [--yes]` | Prepares the notes of several lines: writes each line's `CHANGELOG.md` as `version tag` does, in one commit on the current branch, with no tag and no push. Then names the other files the last release modified. Without `--yes`, it only proposes the notes. |
| `putnami version tag [<tag>] [--scope <line>] [--push] [--dry-run] [--yes]` | Releases one line: writes the release under the title of the line's `CHANGELOG.md`, commits it, and puts an annotated tag on that commit. `--push` pushes HEAD and the tag. Without `--yes`, it only proposes the release. |

`putnami version` runs `get`. A workspace with more than one line names the
line to release with `--scope`. A `<tag>` replaces the proposed release when
it matches the line's tag pattern.

All three are interactive subcommands. putnami launches the executable in the
workspace root and opens a host RPC channel, through which the command asks
the core for the version lines (`version.lines`). The core computes every
version; the executable prints it, `version notes` runs git to commit, and
`version tag` runs git to commit, tag and push. A hosted run
(`--credential-fd`) opens no channel, so none of them runs there.

A usage error exits 2. `version tag` refuses with exit status 2 when the
workspace has several lines and no `--scope`, when HEAD is already tagged,
when the tree is not clean, when the tag exists, when the tag does not match
the line's pattern, when `PUTNAMI_SOURCE_REVISION` binds the run to a commit
other than HEAD, and under `--output=json` or `--output=jsonl`. A failure of
git or of the host exits 1, and so does a dependency graph the host could not
refresh.

`version notes` names the root line with `/`, such as `/@1.0.0`. It refuses with
exit status 2 a line it does not know or that you name twice, a version that is
not `MAJOR.MINOR.PATCH` or not above the line's last release, a version whose
tag exists or whose section the changelog already holds, a tagged HEAD, a run
bound to another commit, and `--output=json` or `--output=jsonl`. Without
`--dry-run`, it also refuses a tree that is not clean, the default branch and a
detached HEAD; `--dry-run` prints the notes there. The default branch is the
one `origin/HEAD` points at, else `main` or `master`. A failure exits 1, as
for `version tag`.

## Serve and qualify

| Command | What it does |
|---|---|
| `putnami serve [<project> \| --projects <selector> \| --tag <tag>] [--exclude <projects>] [--port <n>] [--no-watch] [--ready-timeout <duration>] [--reset-databases]` | Starts every serveable project, or the selected ones and their upstream (their `runsWith` and the providers their generated clients are bound to), in waves, each member at a stable address on `127.0.0.1` and by name through the worktree's front proxy, with databases kept per worktree, until `SIGINT` or `SIGTERM`. A member that fails leaves the others running. A page open on a member that watches reloads once the member serves again after an edit. `--output=json` and `--output=jsonl` print the start and exit documents. |
| `putnami qualify <project> --print-contract` | Prints the smoke contract derived from the workload's route inventory, and runs nothing. |
| `putnami qualify <project> --target local` | Composes the workload with its upstream as `putnami serve <project> --no-watch --port 0` does, runs the contract against it, tears it down, and prints one verdict bound to the worktree fingerprint. |
| `putnami qualify <project> --target <url> --expect-sha <sha>` | Runs the contract against a deployment and binds the verdict to the sha its `/version` reports. |

`putnami serve` typed alone, with its flags, runs `serve-up`, the supervisor
the serve verb names, once; `putnami qualify <project>` runs `qualify run`,
the group's default subcommand, which takes the project as its positional.
putnami launches both as interactive commands in the workspace root, uncached
and without a deadline. The executable reads the workspace membership, and
for `serve-up` the serveable, selected and excluded projects, from the job
context putnami appends, and starts each member as a `putnami serve --serve-env`
run of the putnami executable that launched it (`PUTNAMI_CLI_EXECUTABLE`).
Only `passed` exits `0` for `qualify`; every other verdict exits `1`, and a
usage error exits `2`. `putnami compose` is removed: `putnami serve <project>`
replaces it.

`serve-up` declares the `serve` workload and `qualify-run` the `once`
workload, so a portable or commit-addressed run refuses both. A hosted run (`--credential-fd`) refuses both, as it refuses
every extension command group and the serve workload, so a hosted run does not
qualify a URL target. [Workload qualification](doc/01-workload-qualification.md)
describes the system, the contract, the targets, the phases and the
verdict.

## Version pins

The extension's `validate` command runs one step once per run
(`workspace-once`): `version-pins-validate` checks that every Putnami version
pin of the workspace names one version, in `putnami.workspace.json` and
`putnami.lock.json`, every `package.json`, `go.work` and the `go.mod` files
`go.work` uses. A disagreement fails with `dev.version_pins_disagree`, naming
each place and version, and says that pins move only through
`putnami upgrade`; a file that holds pins and does not parse fails with
`dev.version_pins_unreadable`. Every workspace that loads a language
extension runs it, whether or not it adopts spec-driven development; the
language extensions run every other `validate` step.
[Version pins](doc/02-version-pins.md) describes what it compares and its
cache key.

## Runtime

`cmd/putnami-dev` answers the runtime handshake
(`putnami-dev __putnami runtime-info`), serves the version commands,
`serve up`, `qualify run` and the `validate version-pins` job, and refuses every other invocation with exit status 2. The manifest declares it as
the extension's `runtime`. In a workspace that loads the extension by path,
`bin/prepare` builds it with the Go release `putnami.lock.json` pins.
`@putnami/go` builds it and packages it into the extension archive that a
workspace installs by name.

## Support status

- **Status**: `preview` — recorded in the workspace-root
  [`putnami.support.json`](../../putnami.support.json).
- **What may still change**: the verbs this extension declares, their
  presentation, and the commands it adds.
- **Evidence**: the [development verbs specification](specs/development-verbs.json),
  the [version commands specification](specs/version-commands.json), the
  [workload qualification specification](specs/workload-qualification.json),
  and the tests under `cmd/putnami-dev` and `internal`.
