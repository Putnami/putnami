# ADR 0144 — A first generation in an untracked root reports nothing

- **Status**: accepted
- **Date**: 2026-12-02
- **Amends**: [ADR 0084](0084-a-first-generation-warns-outside-ci.md),
  [ADR 0143](0143-a-first-generation-fails-in-ci-only-in-a-tracked-root.md)
- **Scope**: `@putnami/cli` (`internal/jobs/scheduler`), requirement
  `generated-output-drift` of feature `cli/job-planning-execution`

## Context

ADR 0084 and ADR 0143 make a first generation, an output that held no bytes
before the run, a warning outside a hosted run, unless it fails in CI in a
tracked root. The warning says to commit the generated files.

A new user runs `putnami init webapp`, then `putnami serve webapp --verbose`.
The first serve writes `webapp/schema/http-routes.json` and warns "commit the
generated files so the repository holds them", while the user has committed
nothing yet: the project itself is new. The warning asks for nothing the user
would not do anyway when they commit the project, and it reads as a fault in
the first minute.

The warning is useful in one case: Git tracks the project, and its generated
output is missing from it. A commit of that project without its output fails
the next CI run, so the warning tells the developer before CI does.

## Decision

Outside a hosted run, a first generation reports nothing when Git tracks no
file under the output's root: the project directory for a `project` output,
the workspace root for a `workspace` output. The task keeps its status, and no
`generated-output-drift` diagnostic is recorded. This holds for `fail` and
`warn` outputs, on a developer's machine and in CI.

- The scheduler answers from the run's read of the Git index that ADR 0143
  uses, now on a developer's machine too. A workspace outside a Git work tree,
  or a host without Git, tracks nothing.
- When Git tracks a file under the root, the verdicts of ADR 0084 and ADR 0143
  hold: a warning that asks for the commit, and a failure in CI under `fail`.
- When the read fails otherwise, the run cannot tell, and the verdicts of
  ADR 0084 and ADR 0143 hold: a warning on a developer's machine, and a
  failure in CI under `fail` whose diagnostic names the error.
- A hosted run is unchanged: its checkout is what the repository holds, so a
  first generation under `fail` fails, and one under `warn` warns.

## Consequences

- `putnami init`, then `putnami serve`, `build` or `test`, print no warning
  about committing generated files, with or without `--verbose`, until the
  project is committed.
- Committing a project without its generated output still fails its CI run,
  and a fresh clone of that commit warns on a developer's machine. The
  developer who made the commit still holds the output in their worktree, so
  their own next run reports nothing.
- A developer's run now reads the Git index on a first generation. The read is
  the one the run shares with its tree facts (ADR 0068), so it costs at most
  one index read per run.
- Neither the read nor the verdict reaches a cache key, an entry or the
  failure cache, as in ADR 0034.

## Alternatives considered

- **Silence the warning under a serve workload only.** Rejected: `putnami
  build` right after `init` would still ask for a commit, and the command does
  not tell whether the project is committed; the Git index does.
- **Report nothing only while the index is empty.** Rejected: a new project
  in a repository that already tracks other projects would still ask for a
  commit of the generated files of a project nobody committed yet.
- **Keep the warning and reword it.** Rejected: any wording still reports a
  fault the user has not made.
