# ADR 0001 — Source content has its own identity

## Decision

The runner source manifest version 1 binds, per entry, the portable path, the
file bytes, the size, the executable mode, the exact relative symlink target
and the `bound` mark, under a deterministic canonical JSON digest. It lists
tracked and non-ignored untracked files, plus each Git-ignored path a planned
task declares as an input, marked `bound: true`; an explicit `false` is
non-canonical. Git version-stamp context stays a separate, credential-free
value. Fixture bytes and digests are the conformance authority for every
implementation.

Manifest validation grants no authority: it does not replace rooted,
collision-safe materialization or blob digest verification, and execution
identity and cache keys keep their own Git, platform, engine and policy inputs.

## Why

An uncommitted worktree cannot be identified by its Git HEAD, and committing
unchanged source must not change its content identity. Omitting an ignored file
a task reads would make the executing engine judge different inputs than the
submitting one.

## What would reopen it

A new manifest version: any change to the canonical form or to the bound fields
changes every source digest.
