# ADR 0143 — A first generation fails in CI only in a tracked root

- **Status**: accepted
- **Date**: 2026-12-01
- **Amends**: [ADR 0084](0084-a-first-generation-warns-outside-ci.md)
- **Scope**: `@putnami/cli` (`internal/jobs/scheduler`, `internal/engine`),
  requirement `generated-output-drift` of feature `cli/job-planning-execution`

Outside a hosted run, a first generation in a root Git does not track now
reports nothing: see
[ADR 0144](0144-a-first-generation-in-an-untracked-root-reports-nothing.md).

## Context

ADR 0084 tells a new project's first generation from an output nobody
committed by the context of the run: in CI or a hosted run, a first
generation under `fail` fails. The rule assumes that a CI checkout holds every
project of the run. A project created during the run breaks that assumption:

- The release smoke runs `putnami init --project webapp`, then `putnami serve
  webapp`, on GitHub-hosted runners, where `CI` is `true`. The serve fails on
  `webapp/schema/http-routes.json`, on the four Unix targets, every night since
  2026-11-28. A release candidate needs these results, so the release stops.
- An agent that writes a project by hand in a sandbox that sets `CI` fails its
  first build the same way.

ADR 0084 lists the first case as a consequence. Its rejected alternative, to
run the generators inside `init`, fixes a project made from a template only,
not a project written by hand.

## Decision

A first generation under `fail` fails when the run is hosted, or when the run
is in CI and Git tracks at least one file under the output's root: the project
directory for a `project` output, the workspace root for a `workspace` output.
In every other case it warns, as on a developer's machine, except as the
bullets below say for an index the run cannot read.

- The scheduler answers from the run's read of the Git index, the one the
  tree facts and the emptied outputs already share (ADR 0068). A first
  generation reuses that read. It reads the index again only when the index
  file changed, or when its stamp cannot be taken.
- A workspace with no Git entry at or above its root counts as untracked: Git
  tracks nothing there, so the verdict is a warning. A host without Git counts
  as untracked too: the run cannot read the index, and the verdict is a
  warning.
- Any other error of the read proves nothing: a corrupt index, a checkout Git
  refuses for its owner, or a Git entry Git calls no repository, such as a
  gitfile that names a missing directory. The verdict of ADR 0084 holds: the
  first generation fails, and the diagnostic names the error.
- The engine sets `SchedulerConfig.FirstGenerationTrackedOnly` in a run that
  is not hosted. A hosted run keeps the verdict of ADR 0084.

## Consequences

- `putnami init --project <starter>`, then `putnami serve` or `putnami build`,
  pass in CI, with the warning that asks for the commit.
- A pull request that commits a project without its generated output still
  fails its CI run: the checkout tracks the project.
- A CI checkout without `.git`, such as a source archive, no longer fails on a
  missing output: it warns. A hosted run still fails.
- A CI run whose index Git cannot read fails as before this ADR, with the
  error in the diagnostic, so a broken checkout never silences the check.
- Neither the read nor the verdict reaches a cache key, an entry or the
  failure cache, as in ADR 0034.

## Alternatives considered

- **Run the generators inside `init` or `projects create`.** Rejected, as in
  ADR 0084: it needs the install and the extension runtime, and it misses a
  project written by hand.
- **Ship the generated outputs in each template.** Rejected: the route
  inventory names the project and the routes of the framework version, so a
  copy goes stale, and a stale copy fails the first serve on every machine.
- **Fail a first generation only for gate commands.** Rejected: a command does
  not tell where the project comes from, so `putnami build` right after `init`
  in CI still fails.
