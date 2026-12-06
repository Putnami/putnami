# ADR 0002 — Executable requirement criteria live in the feature manifest, and a run report is transport, never authority

## Decision

A spec requirement keeps exactly `id` and `text`. It is executable when the
same feature declares, in its manifest (version 2 and later), a requirement
with the same `id` and a verification criterion; the requirement ID is the only
join. `acceptance` names a non-empty set of stable check IDs. `threshold` names
one check with a complete objective: metric, unit, aggregation, non-strict
operator, finite target and window. A version 1 manifest that carries
`verification` is refused.

A run's `FeatureVerificationReport` states, per observation, the feature,
requirement and check, an acceptance status or a measurement, and a
project-relative location. It cannot state an issuer, a project, a source
binding, a threshold or a verdict for a numeric objective: core derives those
from the scheduled task, the owning project, the current source binding and the
authored criterion. Evaluation is a pure join: an active contradiction always
wins, a passing check never hides one that did not run, and a duplicated
observation leaves its check missing.

## Why

Without a machine criterion, deleting, renaming or skipping the test that
protects a requirement changes no reported state. A producer that reports both
the target and the result can make any objective pass. Criteria on the spec
would reopen the most-copied wire and rewrite every committed spec.

## What would reopen it

A criterion the closed vocabulary cannot express, or an issuer whose reports
core must trust beyond what it can derive.
