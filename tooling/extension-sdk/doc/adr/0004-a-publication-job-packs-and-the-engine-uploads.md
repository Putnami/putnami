# ADR 0004 — A publication job packs into a checked outbox and never holds a bearer

## Decision

A publication job writes each managed member's artifacts into the private
directory `PUTNAMI_PUBLICATION_OUTBOX` names, and `outbox.json` last, with
`publicationoutbox.Writer`. It receives no registry credential and uploads
none of those members. The descriptor follows
`schemas/publication-outbox.json`: unknown, duplicate and null members are
refused, its members, its size and each ecosystem's artifacts are bounded,
every artifact states its SHA-256 and size, and every path is relative and
stays inside the outbox, read without following a symbolic link. A member
names no access level, no dist-tag and no registry the workspace does not
declare.

`publicationoutbox.Read` and `Outbox.ReadFile` refuse a size or digest other
than the descriptor's and hand on the bytes they hashed. The upload kit
(`publicationupload`, `npmpublish`, `gomodpublish`, `putpublish`,
`oci.PushLayout`) takes the bearer from its caller, never from the environment
or a process it starts, sends it only to the registry it was given, follows no
redirect and no ambient proxy, and puts it in no error. A version the registry
already serves at the artifact's digest is reused; one served at another
digest is refused.

## Why

A publication job runs repository code: its packer, its scripts and its
toolchain. A job that holds a bearer can use it for anything the bearer
allows, and a job that uploads decides which bytes the registry receives. A
strict, digest-checked outbox leaves repository code able to produce only the
bytes it packed, and the bearer reaches only the registry it is for.

## What would reopen it

A registry that accepts an upload only from the process that built the
artifact, or an ecosystem whose artifact cannot be stated by a digest and a
size before its upload.
