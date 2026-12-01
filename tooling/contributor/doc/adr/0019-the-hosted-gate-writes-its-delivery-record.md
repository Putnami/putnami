# ADR 0019 — The hosted gate writes its delivery record

- **Status**: accepted
- **Scope**: `@putnami/contributor` `change finalize`, `agent stage` and the
  `build` skill
- **Amends**: [ADR 0002](0002-build-and-versioned-workflow-record.md), on what
  a hosted publication with a task requires, and
  [ADR 0013](0013-a-merge-queue-can-stand-for-the-hosted-gate.md), item 4

## Context

A cloud session whose container cannot run every task of the gate publishes
through the hosted gate, `change finalize --gate ci`. With a task, the
command required `--workflow-file`: a workflow record with a receipt for each
stage, written by hand. Sessions refuse to write receipts for stages that have
not happened yet, such as the handoff to the merge queue, and a host's
permission classifier refuses the write as well. The fallback,
`--partial-delivery`, kept a non-closing task reference, so a complete change
left the owner to close its task by hand. A partial delivery without a
workflow was admitted only when every changed path belonged to a project that
declares `featureAuthority.none`.

## Decision

1. `agent stage` keeps the stages the session enters, oldest first, with the
   time it entered each: a stage recorded again in a row adds nothing, and
   the session cache keeps the newest 64.
2. `change finalize --gate ci` with a task and no `--workflow-file` writes a
   delivery record before any push or provider write, at
   `.putnami/<task>/hosted-delivery-<head>.json`. It names the task, whether
   the delivery is complete or partial, its task reference line, the base,
   branch, head and tree fingerprint, the session, and each loop stage as
   `recorded` or `not-recorded`. It lists the final gate and the merge as
   `owed`: the final gate to the hosted checks the policy names, or to the
   base's merge queue, and the merge to auto-merge, the merge queue or the
   repository's merge rules. No entry of the record says `passed`.
3. Git must ignore the record's path, so the tree stays clean; otherwise the
   command stops before any write.
4. The publication then runs as any hosted gate. A failing hosted check
   returns the proposal to draft and fails the run. Passing checks, or a
   merge queue, let a complete delivery keep `publication.taskReference`,
   move the task to `states.delivered` and turn auto-merge on, so the merge
   closes the task. A partial delivery keeps its non-closing reference, and
   turns auto-merge on too.
5. The verification comment names the record, the stages recorded and the
   steps owed; the result names the record by path and digest.
6. The rule on changed projects that declare `featureAuthority.none` is
   removed: a partial delivery without a workflow writes the same record.
7. `--workflow-file` keeps its meaning: it advances units with receipts and
   needs native completion eligibility for a complete delivery.

## Consequences

- A cloud session publishes a complete change through the hosted gate in one
  `change finalize` call, with auto-merge on, and its merge closes the task.
- A complete delivery without a workflow carries no local native proof of its
  requirements: the record says that the final gate is owed to the checks the
  policy names. The command knows them only by name, so a policy names checks
  that run the workspace's gate: in this repository, Putnami CI runs
  `lint,test,build,validate`, whose spec verification fails the check on an
  enforced requirement that is not verified.
- Toward a merge-queue base, the task moves to its delivered state and
  auto-merge turns on before any check ran, as ADR 0013 already does for a
  workflow record; the queue's checks gate the merge, and so the task's close.
- The record is local and ignored: the verification comment is the trace that
  stays on the proposal once a cloud container is gone.
- A session the command cannot find records no stage, and the record says why.

## Alternatives rejected

- Let the session write the workflow record with receipts for stages to come:
  it asks a session to state what has not happened, which it refuses, and a
  receipt that is not one would weaken every reader of the record.
- Mark the hosted stages `passed` once the checks pass: the merge still
  follows, and a record written before publication would have to be rewritten.
- Keep `--partial-delivery` as the path and close the task by hand: the owner
  does again what the command knows how to do.

## Reversal

Require `--workflow-file` again for `--gate ci` with a task; the stage marks
of the session cache stay harmless.
