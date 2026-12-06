# ADR 0002 — The receiver counts in platform metrics and keeps no database

## Decision

The receiver of the CLI's usage records keeps no database, stores no record
and serves no read route. Ingest is anonymous: it accepts no credential,
ignores a bearer token, uses the caller's address only to apply request
limits, never answers with a redirect, and answers an accepted record the same
way whatever happens to it next. Each accepted record, reduced to a compiled
field allowlist and closed vocabularies, only adds to OTel counters that push
to the platform's collector.

No identifier leaves a user's machine. Every counter attribute is a closed
value: a vocabulary entry, a boolean, a fixed range, or the CLI version reduced
to its release number. Counts and durations are ranges, never exact values.
Distinct machines are counted from the CLI's own first-of-the-UTC-week and
first-of-the-UTC-month booleans. A multi-valued field, such as the commands of
a session, gets a counter of its own, and each counter keeps a bounded number
of attribute sets, with one overflow set beyond the bound.

## Why

The public documentation tells users that nothing identifying leaves their
machine. That promise holds only when the service cannot answer an identifying
question, not when it stores raw events and promises not to look. Closed
values, fixed ranges and no identifier bound what any group of counts can
reveal, with no database, device identifier or suppression projection to
retain. An answer that says nothing keeps telemetry from ever slowing, failing
or steering a CLI command.

## What would reopen it

A usage question the closed counters cannot answer and that is worth
collecting more for. A new field, identifier or retained record changes this
decision, the public documentation page and the legitimate interests
assessment together, and reaches a deployed receiver before a CLI sends it.
