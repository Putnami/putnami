# ADR 0001 — A committed capability manifest states only what its own project can justify

## Decision

`schema/capabilities.json` has two strict versions. Version 1 is frozen.
Version 2 is a separate wire shape with its own types, schema, readers and
diagnostics. Readers dispatch on the exact JSON integer `1` or `2`, never infer
the version from shape, and never rewrite one version into the other. Every
version 2 entry carries an owner-scoped `identity` (`ownerProject`, `kind`,
optional `subkind`, `key`).

Canonical emission only drops facts: it removes resolved dependency versions,
the source binding and packages outside the project's capability surface, and
never adds one. Workspace state such as the module closure lives in the
uncommitted stamp `.gen/version.json`. Readers validate a document as written,
so an older manifest that still carries those fields keeps validating.

## Why

The manifest is tracked, reviewed and content-addressed, and downstream
systems index and diff it, so every byte commits to when the file changes. A
dependency-only upgrade or a comment edit must not rewrite it. Optional
identity is not identity, and an aggregator that joins manifests needs an
identity that survives copying.

## What would reopen it

A consumer that needs a fact only the build state can give, or a version 3
that changes what the committed file promises.
