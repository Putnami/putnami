# ADR 0001 — The agent context document aggregates by reference and fails closed before it leaves the workspace

## Decision

Every fact in the agent context document is a reference. An artifact is a
path and a `sha256:` digest; a representative source is a path, a 1-based line
range, a reason and a token estimate. No type has a slot for file content. The
document is built in memory on each read and never written to a file.

`ValidatePublishSafety` runs before a document leaves the workspace. It fails
on a reference to a caller-flagged sensitive path that is not marked
`sensitive`, a string long enough to look like embedded content, a
non-relative or escaping path, a duplicate reference and a nil document. The
caller supplies the sensitive-path set, because only it knows what is
gitignored, sensitive or keyring material. Author overrides
(`schema/agent-context.overrides.json`) may only add or remove representative
sources and docs and force a path sensitive.

## Why

A document that embeds content would hand gitignored files, `sensitive` config
values and keyring material to whatever consumes it. Structural absence plus a
fail-closed reference check is checkable; scanning strings for secrets is a
guess, and a warning on a publication path is an error nobody sees.

## What would reopen it

A consumer that needs content it cannot fetch under its own permissions, or a
second implementation of the document outside the CLI.
