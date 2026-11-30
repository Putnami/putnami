# ADR 0002 — The receiver counts in platform metrics and keeps no database

- **Status**: accepted
- **Scope**: `telemetry.putnami.dev` (`sites/telemetry.putnami.dev`)
- **Supersedes**: [ADR 0001](0001-aggregate-only-anonymous-receiver.md)

## Context

ADR 0001 made the receiver aggregate-only: it folded every record into daily
Postgres aggregates, kept a 35-day projection of rotating device identifiers
to withhold groups with fewer than five distinct contributors, and served the
counts through an authenticated read route.

The projection was the only reason for the database, and the device
identifier was the only reason for the projection. The workload already pushes
OTel to the platform's collector, which stores metrics. CI jobs and coding
agents, the main way the CLI runs, were not counted at all.

## Decision

The receiver keeps no database and serves no read route. It keeps the ingest
of ADR 0001 unchanged: anonymous, unauthenticatable, limited per caller
address and per instance, never a redirect, and a `202` that says nothing
about what happened next.

Each accepted record adds to OTel counters through `go.putnami.dev/telemetry`,
which push to the platform's collector. A counter is fed by one event, and a
multi-valued field, such as the commands of a session or its flags, gets a
counter of its own, so no attribute set is a product of lists. Every attribute
is a closed value: a vocabulary entry, a boolean, or a fixed range. Project
counts, job counts and durations are ranges, never exact values.

No identifier reaches the receiver. The CLI sends whether a run is the
machine's first eligible run of the UTC week and of the UTC month; the count of
session ends that say so is the count of active machines. The CLI also sends
the CI provider and the coding agent it detects, as closed values.

Each counter keeps at most a fixed number of attribute sets. A set past the
bound adds to one overflow set, `otel.metric.overflow=true`, so a sender cannot
grow the number of series without limit.

The receiver no longer re-emits the records as logs: the counters are its only
output.

## Rejected alternatives

- **Keep the device identifier and the projection.** They are the only reason
  for the database. Distinct counts come from the two first-run booleans.
- **A stock OTel collector with a filter in front of the platform.** The CLI
  cannot hold a credential for the platform's collector, and the allowlist is
  Putnami code with its tests.
- **One counter per event with every field as an attribute.** The commands and
  flags of a session are lists; their combinations would make the series
  unbounded.
- **Keep the raw log stream for debugging.** It kept exact values the counters
  replace with ranges, and nothing reads it.

## Consequences

- Small-group suppression goes with the projection. Closed vocabularies and
  fixed ranges bound what a group can reveal, and no attribute identifies a
  machine.
- Counts live as long as the platform keeps its metrics; the receiver retains
  nothing itself.
- A released CLI that still sends a device identifier is counted: the
  sanitizer drops the identifier with the other unknown fields.
- The public documentation page, the legitimate interests assessment and this
  workload change together.
