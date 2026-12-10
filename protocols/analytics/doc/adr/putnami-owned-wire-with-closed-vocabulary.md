# The web analytics wire is Putnami-owned, closed and bounded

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

A measurement that needs a dimension no closed list can hold. A telemetry
pipeline whose retention, sampling and egress fit audience data was the second
condition; it is met, and the section below records how.

## Reopened: the forwarded record

The second condition is met. On Putnami Cloud, a workload without a
database forwards each accepted event to the platform as an OTLP log record,
through the exporter it already has: the per-workspace collector stamps the
workspace, verifies the workload, bounds the load and keeps a daily quota, and
the store keeps the records 90 days in the workspace's own runtime project.
That pipeline's retention, sampling and egress fit audience data, so the
platform hop is OTLP.

The browser wire does not change, and the record changes no part of this
decision for it. The record is a second contract of this module, held to the
same rule: closed, bounded, one fixture corpus in both languages
(`fixtures/record/`). It carries the event's bounded columns, the visitor as
the daily hash keyed on the event's own UTC day, and the trace of a server page
view only; never an IP address, a raw user agent, a query string beyond the
five utm values, a referrer path, a cookie id, a user id, the action's
properties or an e-mail. The collector validates each record against
`ValidateRecord` and keeps only what `NormalizeRecord` keeps, because the
sender is a workload, not a party it trusts.

The workload and the collector deploy apart, so the collector takes a change
of the record first: a new attribute or member reaches workloads only once a
collector release accepts it.

The record would reopen in turn for a view that needs the action's
properties or the user id: neither crosses today, and a view that needs one
names its declared type and bound first.
