# ADR 0010 — The compatibility budget

## Decision

Every public format states the versions this build reads, what migrates and what is refused on purpose, once, in [the compatibility guide](../21-compatibility-and-migration.md); `TestCompatibilityBudgetDocumentMatchesTheCode` holds the guide to the code.

A version increment ships either a MIGRATION, a command that moves a workspace or an artifact onto the new version, or a documented REJECTION that names the remedy; never an adaptation that silently reinterprets an older artifact.

Evidence is prior-release bytes, and the bytes are immutable: each compatibility fixture is the artifact as committed at the release that shipped its format version, recorded with its provenance, and is never regenerated with the current writer.

## Why

Lock files, extension manifests and machine results outlive the build that wrote them, so consumers depend on each window. An adaptation is a private downgrade nobody reviewed. A fixture the current writer regenerates passes by construction, so only prior-release bytes prove that an older artifact still loads or is refused as documented.

## What would reopen it

A format whose readers can verify every field they trust from the artifact itself, so that an exact window or a migration is no longer needed.
