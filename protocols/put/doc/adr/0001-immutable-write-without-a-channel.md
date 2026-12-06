# ADR 0001 — A Put registry write is immutable and moves no channel

## Decision

A Put registry publish uploads the referenced blobs, then sends
`{version, media_type, payload}` to `/{namespace}/{package}/publish`. It
carries no `channel`, `visibility` or `source_ref`: the version is private,
and only a release-set provider moves channels, at `release`. The member digest
is the SHA-256 of the stored manifest payload, which is sent in the form the
registry stores, so the publisher computes it before the upload. A 409 is
accepted only when an authenticated readback returns the same media type and
payload bytes. Media types are a closed table per member kind, a manifest
references exactly the blobs the publisher uploads, and every message decodes
strictly on both sides.

## Why

A channel move outside `release` would be a second writer of channel state. A
digest the registry reports could not be checked against the digest the plan
states. The registry lives in another repository, so the request shapes are
one contract instead of a copy per job.

## What would reopen it

A member kind whose stored form cannot be computed before the upload.
