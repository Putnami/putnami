# ADR 0023 — A verb may name its supervisor

- **Status**: accepted
- **Date**: 2026-11-30
- **Scope**: `go.putnami.dev/protocol/extension` (`protocols/extension`), the
  `verbs` section of a manifest and the verbs reference
  (`doc/06-verbs.md`); CLI contract 33 (`go.putnami.dev/protocol/cli`,
  `protocols/cli/contract.go`); the job context
  (`go.putnami.dev/protocol/job`), whose launch of a supervisor carries the
  projects it supervises
- **Implements**: §9 of `@putnami/dev`'s
  [ADR 0005](../../../../tooling/dev/doc/adr/0005-putnami-serve-starts-the-whole-system.md),
  and the job context of its §3 and §4
- **Amends**: the verbs reference, where a vocabulary runs nothing

## Context

A verb vocabulary gives a verb its description, aliases, default traits and
related commands, and runs nothing: the jobs of a verb are the commands each
extension declares under its name, and the CLI plans one per selected
project. `putnami serve` therefore starts every selected project's serve step
at once, each on its own default port, and starts no database. `@putnami/dev`
decided that `putnami serve` starts the whole system through one process that
supervises a serve run per member (its ADR 0005). That process is a command of
`@putnami/dev`; the CLI must hand it the invocation, and only the invocation
the user typed, since each member it starts is itself a `putnami serve` run.

## Decision

1. **`supervisor`** is an optional member of a verb definition. It names a
   command of the same manifest, other than the verb itself, that runs the
   verb's invocation. The verb's declarer is the first vocabulary that
   declares it, in extension-name order, so a verb has at most one
   supervisor, and it is that declarer's command. Strict validation refuses
   a supervisor that is not a command name (`invalid-verb-supervisor`), that
   names the verb itself, or that names no command of the manifest
   (`unknown-verb-supervisor`).
2. **The CLI hands the invocation to the supervisor** when the command line
   names the verb alone, outside a supervised run (`--serve-env`). It runs the
   supervisor's command once, as it runs an interactive subcommand of a
   group: in the workspace root, uncached, inheriting the terminal, with the
   flags the user typed, and with the job context of an interactive launch.
   The flags the invocation accepts are the supervisor's own and those of
   every job of the verb. The preview flags follow the interactive rules:
   `--plan` is refused, since a supervisor has no plan to preview, and
   `--dry-run` reaches the supervisor only when its own command declares a
   `dry-run` flag, whatever the verb's jobs declare, and is refused
   otherwise. `--impacted` is refused whatever the preview flags, and so is a
   placement off this machine (`--where`). A selection that matches no
   project is refused as the engine refuses it, in its words. The verb combined with other commands (`build,serve`) and a supervised
   run plan through the engine as before, so the member runs a supervisor
   starts are ordinary runs of the verb.
   The launch carries `PUTNAMI_SUPERVISOR`, set to the verb, in the
   supervisor's environment, and no planned job carries it. A run of that
   verb that inherits it without `--serve-env` is refused, so a supervisor
   never starts itself again.
3. **The job context names what the supervisor supervises.** The launch of
   a supervisor carries `supervisor`, with the `verb`, and three sorted sets
   of project ids that the CLI resolves:
   - `serveable`: the projects of the workspace for which the CLI plans a
     step of the verb when the project is named directly, whatever the
     workspace's default tag exclusions;
   - `selected`: what the invocation selects, from the whole workspace
     whatever the current directory. With no selector, the projects the verb
     with `--all` plans a step for, under the same `--tag`, `--exclude-tag`
     and `--exclude`; with `--projects` or a positional, what the selector
     resolves to, under the same flags;
   - `excluded`: the projects `--exclude` names.
   Each `workspaceProjects` entry of a generated client also carries
   `boundProvider`, the id of the project the core binds the client to: the
   one project whose committed contract declares the client's service. A
   client that no project, or several, declares has none.
4. **The member enters as additive contract 33**
   (`VerbSupervisorContract`). `DeclaresVerbSupervisor` is the predicate, and
   `RequiredCLIContract` includes the rung. A reader below 33 would plan the
   verb's steps itself, so a manifest whose verb names a supervisor is stamped
   33 from every origin, and an older CLI refuses it with the remedy. A
   manifest whose vocabulary names none keeps its stamp, and a workspace whose
   loaded vocabulary names none, or that disables the declaring extension or
   the supervisor's command, runs the verb as before.

## Rejected

- **A trait of the command.** Traits describe a command, and a command that
  any extension declares under the verb would then take the invocation from
  the verb's declarer. The declarer of the verb is the one place that already
  decides what the verb means.
- **The supervisor as a command group of the verb's name.** A group shadows
  the flat command, so `build,serve` and the member runs would stop planning
  the verb's steps.
- **Selection resolved by the supervisor.** It would need the CLI's selector
  grammar, its tag filters and its planner, three things a subprocess must not
  own (job protocol ADR 0001).

## Consequences

- `@putnami/dev` is stamped 33 once its `serve` verb names `serve-up`, and a
  CLI below 33 refuses that manifest with "requires 33 for a verb that names
  its supervisor".
- `putnami serve` alone no longer plans the serve steps of the selected
  projects in the CLI's own process: the supervisor starts each member as a
  `putnami serve` run with `--serve-env`.
- `--impacted` is refused on a supervised verb: a running system is not a
  diff.
