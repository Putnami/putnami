# ADR 0001 — The web analytics wire is Putnami-owned, closed and bounded

## Decision

Browser audience events travel as a Putnami-owned JSON batch to
`POST /_putnami/analytics/events`, not as OTLP. Every enum (viewport class,
referrer type, device type, browser, operating system, source, visitor kind,
outcome, campaign key, counter dimension) is a closed list, every free field is
a bounded grammar, and an action name is accepted only when the server declares
it. `form_submit` is server-only and refused as a wire value.

The Go package is the contract and owns the fixture corpus the TypeScript
sanitizer is held to: a new event name, enum member or bound is a change in
both languages plus a fixture. A new required field is `protocolVersion: 2`.

## Why

The sender is a browser anyone can modify, and accepted values become keys of
a counter table in the application database: an unbounded name is a series an
anonymous sender writes and the owner pays for. Both runtimes must apply the
same bounds, or one of them is decorative. Open pages keep sending the version
they loaded with, so the version separates an old tracker from a hostile
sender.

## What would reopen it

A measurement that needs a dimension no closed list can hold, or a telemetry
pipeline whose retention, sampling and egress fit audience data.
