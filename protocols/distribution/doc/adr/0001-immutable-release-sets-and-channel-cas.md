# ADR 0001 — Release sets are immutable mixed-version snapshots behind channel compare-and-swap

## Decision

A publication produces a `distribution/release-set/v2` set: a full, immutable
namespace snapshot whose members, keyed by `(ecosystem, coordinate)`, each
carry their own exact version, artifact digest, exact internal dependencies,
source revision and selection fingerprint. Its identity is the SHA-256 of one
canonical projection (`protocolVersion`, `namespace`, members sorted by key,
fixed field order, empty optional fields omitted), referenced as `rs_<hex>`
and `sha256:<hex>`; only the exact canonical bytes parse. Ecosystems,
coordinates and versions are opaque bounded strings that the extension and the
registry validate, not this module.

A channel is a mutable `(namespace, channel)` head that points at one set and
carries a monotone generation. The provider stores a set and compare-and-swaps
every listed channel from its expected head in one transaction, through four
operations: `resolve`, `release`, `channel-set` and `channel-status`. Deploy
keeps the reference the publication returned and never resolves the channel
again. The provider resolves visibility per member, keeps the widest level
ever resolved and never narrows it.

## Why

A sparse publication cannot give every artifact one version without naming
artifacts nobody published. Resolving each tag on its own assembles versions
that never belonged to one publication, and advancing without an expected head
lets concurrent publishers overwrite each other. The contract crosses
repositories: if each spelled ordering or hashing its own way, identical sets
would get different identities.

## What would reopen it

A change to field interpretation, ordering, hashing or a closed outcome, which
needs a new protocol version and a staged cross-repository rollout. An additive
optional member field keeps every existing reference only when it is omitted
when empty.
