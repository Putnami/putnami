# ADR 0001 — The bundle digest addresses migrations, not the build that made them

## Decision

`ComputeBundleDigest` normalizes a migration bundle, sorts its operations
canonically (kind, target, namespace, order key, name, then hashes to break
ties) and hashes only `protocol`, `appName` and `operations`, payload
references included. `version`, `git`, `imageDigest`, `generatedAt`, `source`
and the digest itself are excluded. The algorithm is byte-identical in Go and
TypeScript, pinned by `fixtures/equivalence/bundle.golden.json`. The digest is
the identity for publish idempotence and for test-template reuse.

## Why

A bundle is published once and executed later, from another machine or
pipeline: the same migrations must address the same artifact, while provenance
differs on every build. A changed migration body must change the digest even
under the same file name.

## What would reopen it

A new bundle protocol: changing the hashed subset, the operation order or the
normalization breaks every published digest.
