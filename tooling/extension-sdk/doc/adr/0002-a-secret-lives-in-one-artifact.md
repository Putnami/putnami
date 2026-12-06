# ADR 0002 — A provisioned test credential lives in exactly one artifact

## Decision

The credential of a database the SDK provisions for a test run exists in one
place: an invocation-scoped output declared `sensitive`, which is never cached
and never restored into another run. A test task reads it with `BindingFrom`
and hands it only to the test process it starts. It never appears in the event
stream, a process argument, a cached output, the task's own environment or the
lease. An externally supplied binding wins over a provisioned one.

Beside it, a lease that carries no secret records what was provisioned, so a
later run recognizes and reaps the container of a run killed before its
cleanup. Teardown runs on the failure path too, and the `require` mode fails
rather than running tests without a database.

## Why

Every other channel outlives the run: the event stream is a session log that
`putnami report` reads back, a process argument is visible to any process
lister, a cached output is restored into other worktrees and may be uploaded,
and a variable on a shared parent reaches every sibling. Not emitting the
credential is correct once; redacting it would have to be correct everywhere,
forever.

## What would reopen it

A test runtime that can read its binding from nothing but an inherited
environment, or a provisioned credential short-lived enough that its exposure
outside the run costs nothing.
