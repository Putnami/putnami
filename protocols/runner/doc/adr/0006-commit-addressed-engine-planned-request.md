# ADR 0006 — A commit-addressed request is planned by the executing engine

## Decision

A version 2 execution request addresses a commit instead of a snapshot and
carries no plan and no environment. `source` names a full `commit` and, for an
impacted selection only, the full `base`; `selection` names the mode and, for
the projects mode only, the selectors. A document that mixes the version 1
snapshot address with the version 2 planner, or the reverse, is refused.
`CommitInputDigest` covers the commit, the invocation and the selection under
the domain `putnami/runner/execution-input/v2`. A version 2 request reaches an
engine only through the bound-request channel.

The executing engine refuses a version 2 request unless its checkout's HEAD is
`source.commit` with no modified tracked file, before any repository code runs.
It plans through its ordinary selection, refuses a command whose traits
declare a workload or `rewritesSources`, and holds a plan that publishes to
the `invocation.publication` checks.

## Why

A hosted CI service holds a commit, not a snapshot, and runs no engine before
the run, so it cannot freeze a plan. A frozen plan names no commit, so pairing
it with a commit address would bind two things nothing ties together. Binding
the checkout first keeps the bootstrap, hooks and tasks on the commit the
caller named.

## What would reopen it

A caller that needs a provenance statement for a version 2 run, which needs a
`protocols/cli` change of its own.
