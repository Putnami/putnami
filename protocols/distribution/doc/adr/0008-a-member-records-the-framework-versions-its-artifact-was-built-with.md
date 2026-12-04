# ADR 0008 — A member records the framework versions its artifact was built with

- **Status**: accepted
- **Scope**: `go.putnami.dev/protocol/distribution` (`protocols/distribution`),
  `go.putnami.dev/protocol/ci`, `putnami-extension-sdk`
  (`tooling/extension-sdk/releaseset`), `@putnami/cli`

## Context

A control plane must refuse to deploy, roll back to or run an image built with
a framework older than a floor, for example the first `go.putnami.dev/database`
and `@putnami/database` that read `connection.password`. It holds only the
channel head. No member, deployment declaration or image label names a
framework version, so the control plane can only answer "unknown", and an
unknown version counts as below the floor.

The publisher knows the project of each image member and reads its checkout.
The project's module graph names the framework versions: the `require` lines of
its `go.mod`, and the `@putnami/*` packages its `package.json` dependencies
resolve to under `node_modules`.

## Decision

`ReleaseSetMember` carries one more OPTIONAL provenance field, `frameworks`:
a map from a framework module path or package name to the version the
project's module graph resolved it to.

```json
"frameworks": {"@putnami/database": "0.6.0", "go.putnami.dev/database": "v0.6.0"}
```

1. **Bounded and opaque.** At most 256 entries. A name is 1 to 512 bytes and a
   version 1 to 256 bytes, both without control characters
   (`distribution.invalid_framework`, `distribution.bounds_exceeded`). The
   protocol does not interpret a name or a version: their grammar belongs to
   the ecosystem.
2. **Optional means optional.** An empty or absent map is omitted from the
   canonical bytes, so a set without it keeps its `rs_` reference.
3. **Part of identity.** The map is in the canonical bytes after `sourceTree`,
   with its keys sorted. A set that states it is a different immutable set.
4. **The artifact's record.** The frameworks belong to the publication that
   built the artifact, like its digest and platforms. An unchanged member
   inherits them verbatim. A reused member keeps the reuse head's record. A
   selected member carries none in the plan: the publisher records them when
   it commits the set, after the package tasks ran.
5. **What the CLI records.** On a republished image member, every
   `go.putnami.dev/` module of the project's `go.mod` and every `@putnami/`
   package its `package.json` dependencies resolve to, transitively through
   packages of any scope, with the resolved version. Under a `go.work`, a
   module's version is the highest any used module requires, after the
   replaces of the `go.work` and of the used modules: a lower bound of the
   version the build selects, which is the safe side for a floor. When the image holds two
   copies of one package, the lower version is recorded, because a floor holds
   only when every copy meets it. A module or package the workspace builds from source (a
   `go.work` `use`, a `replace` to a local path, a workspace link) records
   nothing: its version is not a published one. A graph that names none, or
   more than the bound, records no field. Publishing never fails because of
   this field.
6. **Opt-in, off by default.** The publisher records the field only when
   `putnami.ci.json` declares `distribution.memberFrameworks: true`, under
   rule 7 of ADR 0005: turn it on only after every reader of the affected
   channels carries the field. Once a head carries it, every later plan
   inherits it, so the declaration is one-way for every channel it reaches.

## Rejected

- **The language extension reports the frameworks in its published-member
  event.** The CLI reads that event strictly, so a newer extension would fail
  every publication of an older CLI. A managed-registry publication also sends
  no event: the engine pushes the image. The skew guard would need a third
  plan field.
- **The plan records them for a selected member.** The plan is part of the
  package tasks' cache keys, and `node_modules` may not exist yet when the
  plan is built.
- **Image labels.** The control plane reads the release set, not the image.
- **The language extension's workspace probe reports them.** The probe runs
  before install, so on a fresh checkout a TypeScript image finds no
  `node_modules` and records nothing, unless the extension parses the lockfile
  of every package manager it supports.

## Consequences

- A control plane compares the head's image member against a floor with no
  registry read.
- The CLI core reads `go.mod`, `go.work` and `node_modules`, which its
  provider-vocabulary and import ratchets otherwise refuse. Each carries one
  exception, recorded as the decision `release-set-frameworks-are-read-by-the-cli`.
  The exceptions go when an extension can answer a typed `frameworks` task after
  install.
- An image published before the opt-in, or built only from workspace sources,
  carries no frameworks until it is next republished, and the control plane
  answers "unknown" for it.
- The conformance corpus carries a valid fixture with frameworks and an invalid
  fixture for an empty framework version, and keeps the golden reference of a set
  without the field unchanged.
