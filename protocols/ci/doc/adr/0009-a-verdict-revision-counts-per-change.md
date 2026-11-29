# ADR 0009 — a verdict's revision counts per change at its head

- **Status**: accepted
- **Scope**: `go.putnami.dev/protocol/ci` (`protocols/ci`)
- **Amends**: [ADR 0006](0006-a-run-carries-one-verdict.md), decision 7

## Context

ADR 0006 decision 7 scoped `revision` to one run attempt: a run attempt may
compute its verdict more than once, for example when a late answer arrives,
and a higher revision replaces every lower one.

The CI plane now keeps one verdict per change: a repository, a reference and
a head commit. Several runs at the same head, such as a retry or a rerun of
one check, each fold their evidence into that one verdict. A count that
starts again at 1 for each run cannot order them: a later run's revision 1
would lose to an earlier run's revision 2, and a consumer would keep the
stale verdict.

## Decision

1. **A revision counts per change at its head.** `revision` counts from 1 the
   computations of the verdict of a change, identified by its repository and
   reference, at its head commit, whatever run they fold. A higher revision
   replaces every lower one, as before.
2. **A revision is unique for the change at its head.** Two verdicts of one
   change at one head never carry the same revision. The producer takes the
   next revision for the change at its head in one atomic step, such as a
   per-change lock or a compare-and-set, so two runs that finish together
   cannot both write the same revision.
3. **The run still names the evidence.** `predicate.run` names the run whose
   evidence a revision folds. Two revisions of one change may name different
   runs.
4. **The shape does not change.** The member, its type, its minimum of 1 and
   the rule that a later revision supersedes stay as ADR 0006 defined them.
   Version 1 keeps its predicate type.

## Rejected alternatives

- **A revision per run attempt, with the run deciding precedence.** A
  consumer would need a second order between runs, which the verdict does
  not carry, to know which verdict of a change is current.
- **A new predicate version.** The member and its rule are unchanged; only
  the scope of the count widens, so a version 1 reader orders revisions the
  same way.

## Consequences

- A producer takes the next revision of the change at its head, from any run,
  and writes its verdict with it in one atomic step. Reading the last revision
  and writing the next one in two steps lets two runs write the same revision.
- A consumer keeps, for a change at its head, the verdict with the highest
  revision, whatever run it names.
- A revision gap between two verdicts of one run is expected: another run of
  the same change computed the revisions in between.
