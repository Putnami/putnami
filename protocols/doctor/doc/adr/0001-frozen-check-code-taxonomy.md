# ADR 0001 — The check-code taxonomy is frozen, and adding a code is additive

## Decision

A `CheckCode` is frozen once merged: renaming, repurposing or removing one, or
changing the closed `Severity` or `Profile` enums, requires a
`ProtocolVersion` bump. Adding a code does not, and an older parser that meets
a newer code rejects it (`doctor.invalid_check_code`). A retired check keeps
its code reserved. Every code carries one remediation sentence in
`CheckRemediations`. The package only checks that a waiver's `expires` parses;
the engine compares it with an injected clock.

## Why

A check code is the join key between a report, a committed
`doctor.waivers.json` and evidence producers. A waiver file outlives the
release that wrote it and fails closed on an unknown code, so moving a code
breaks every repository that accepted a finding, and a version bump per added
code would fail every committed waiver file for no reader benefit.

## What would reopen it

A readiness gate that must tolerate unknown codes, which needs a
forward-compatible waiver format.
