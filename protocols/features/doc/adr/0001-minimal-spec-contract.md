# ADR 0001 — A spec details one authored feature with a closed field set and links its decision records

## Decision

A spec is a JSON file that is a direct child of `specs/` at the workspace or at
a project root, and it details exactly one feature that a manifest or a native
declaration already authors. `ValidateSpecRepository` refuses a spec whose
feature nothing declares (`features.unknown_feature`) and two specs of one
feature (`features.duplicate_spec`). The field set is closed:
`protocolVersion`, `feature`, `outcomes`, `nonGoals`, `requirements` and
`decisions`, plus the `$schema` pointer. Durable decisions are linked as
workspace-relative `doc/adr/*.md` paths, never embedded. Identity lives in
`feature`, never in the file name. Canonical bytes sort requirements and
decision links, and keep the authored order of outcomes and non-goals.

## Why

Every package change ships a spec, so whatever the spec wire accepts is the
shape hundreds of committed files take. Feature identity, design facts and
evidence each have an authority already; a spec that restated any of them
would be a hand-maintained copy that drifts. What no producer can emit is the
prose a reviewer needs.

## What would reopen it

A use case the closed field set cannot hold, which needs a new spec protocol
version and a migration of every committed spec.
