# ADR 0001 — Memory stores share one layout, one identity and one revision format on every backend

## Decision

Both backends of `@putnami/memory-store`, `file` (a directory) and `git` (a
branch of a local or remote repository), hold the same layout: `store.json`,
with the format and a random store id, and `records/<id>.json`, one record
document of format 1. A reference is
`{"source": "file:<store id>" | "git:<store id>", "id": <record id>}`. A
mission's record id derives from its workspace, repository and mission name,
so every backend finds a mission at the same id. A store that holds records
without `store.json` is refused, never given a new id.

A revision is `<sequence>.<digest>`: the sequence counts the record's writes,
and the digest covers the whole document, so a document has the same revision
on either backend. A record keeps the digests of the idempotency key and of
what its checkpoint asked for.

The Git backend touches nothing but its branch: it builds commits with
plumbing in a private index, with hooks off, no signature and the committer
`Putnami memory <memory@putnami.invalid>`; it never moves a branch a worktree
has checked out and never searches upward for a repository. A remote whose URL
carries a password, an HTTP user, a query or a fragment is refused, and
authentication comes only from Git's credential helpers and SSH agent, with no
prompt.

## Why

Memory outlives the version of the provider that wrote it, and a remote shares
it between machines that run different versions. A reader must find the same
records at the same ids, and a reference a skill stored must keep naming its
record. The Git backend runs inside a person's repository with their
credentials, so it must change nothing else there and leak nothing.

## What would reopen it

A record format 2 that needs a migration of existing stores, or a hosted
memory service that replaces the local stores.
