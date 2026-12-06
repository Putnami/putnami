# ADR 0003 — The lock records each toolchain's archive, and extensions answer the pins

## Decision

From lock version 5, `toolchains` in `putnami.lock.json` is keyed by any lock
identity, and each entry records, per platform, the archive's `url`, `format`
and `executable` beside its integrity, with no `source`. A reader installs and
verifies any entry without knowing the toolchain. `integrities` is written
after `archives`, because `putnamiw` takes the last platform line of the `go`
entry as its digest.

An extension lists the lock identities it answers for in `runtime.resolves`,
and core asks for their pins through `<executable> __putnami
toolchain-resolve`, over the probe's transport. The answer is the lock's next
state for each identity: a pin held to the version 5 entry rules, a problem,
or no entry. A lock below version 5 that pins toolchains never migrates on its
own: each entry needs an answer from the extension that resolves it.

## Why

The lock is committed in every workspace and read by every CLI and by the
`putnamiw` wrapper committed beside it, so its layout is persisted data with
readers Putnami does not update. An exact archive and digest per platform let
any reader verify what it runs. Only the extension that runs a toolchain knows
its vendor's archives, so naming toolchains in core would make each new one a
protocol change.

## What would reopen it

A toolchain whose artifact cannot be described as a per-platform archive with a
digest, or a wrapper that reads the lock with a JSON parser rather than by its
line layout.
