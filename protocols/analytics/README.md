# Analytics protocol

**One closed, Putnami-owned wire for a web application to measure its own audience — no third party, no consent banner, no open vocabulary.**

## Why

A Putnami web application has no way to count its own page views. Teams reach for Google Analytics or Amplitude, which ships visitor data to a third party and needs a consent banner; the alternative — a home-grown beacon — puts a visitor-controlled JSON blob straight into an application's database.

Both problems are the same problem: nobody owns the wire. This package owns it. It fixes the shape a browser tracker may POST to `/_putnami/analytics/events` and the exact vocabulary a server may accept, so the data at rest is bounded by construction rather than by whoever last edited the ingest route.

The vocabulary is closed for a reason that outlives this feature. Every accepted value becomes a key in a daily counter table on the receiving side, so an open vocabulary is an unbounded metric series that an anonymous visitor writes into. Cardinality is a security property here, not a tuning knob.

## What

- **`Batch`** — the request body: `protocolVersion` (exactly `1`), `sentAt`, and 1..50 `events`, with a 65 536-byte ceiling on the body.
- **`Event`** — one `page_view` or one `action`, keyed by a UUID v7 `eventId` so a retried beacon dedups. `form_submit` is exported so consumers share the name, and is **rejected on the wire**: it is recorded server-side, and accepting it from a browser would let a visitor forge a submission outcome.
- **`Page`** — the viewed `path`, the matched `route` pattern, the `referrer`, and the five `utm` campaign keys.
- **Closed enums** — viewport classes, referrer types, device types, browsers, operating systems, record sources, visitor kinds, form outcomes, campaign keys, and the daily-counter dimensions. Each has an `Is…` predicate; a consumer tests membership with the predicate, never with its own copy of the list.
- **18 error codes** under the `analytics.` prefix, pinned by `TestConformance_ErrorCodes`. The TypeScript sanitizer counts drop reasons by these strings minus the prefix.
- **The fixture corpora** in [`fixtures/`](fixtures/): four valid batches, one invalid batch per error code, the embedded golden batch, the bot-token list, 25 user-agent classification cases, and 12 referrer cases.

Every bound is a constant (`MaxEvents`, `MaxPropKeys`, `MaxPropStringLen`, …) rather than a literal, because the TypeScript sanitizer mirrors each one and a bound that only exists inside an `if` cannot be mirrored on purpose.

**Every length bound counts UTF-8 bytes, not characters.** `MaxPathLen`, `MaxRouteLen`, `MaxReferrerLen`, `MaxUTMLen`, and `MaxPropStringLen` are all applied with Go's `len()` on a string, which is its encoded byte length; `MaxBodyBytes` is the encoded request body. The unit is load-bearing across languages: a 300-character Cyrillic path is 600 bytes, so a sanitizer that measures characters would accept a path this package rejects, and no ASCII fixture can reveal the difference. `TestValidatePageBoundsAreBytes` pins it here.

## How

`strict.go` decodes with `DisallowUnknownFields` and **classifies** the decode failure instead of flattening it: a JSON type mismatch becomes `analytics.attribute_kind` on the offending field, an undefined field becomes `analytics.unknown_attribute` naming it, and only a genuinely undecodable body becomes `analytics.parse_error`. `validate.go` then applies the contract's rules and returns every violation, in document order, as `diagnostic.Diagnostic` values addressed by field path (`events[1].page.utm.source`).

The Go code here is the **contract**, not a runtime. There is no Go web layer, so nothing in this package serves traffic. Its job is to be the executable twin of the TypeScript sanitizer in `@putnami/analytics`, which runs the same fixture corpus: for every file in `fixtures/batch/valid/` the sanitizer must accept every event, and for every file in `fixtures/batch/invalid/` it must drop the batch or the offending event with a reason equal to the file-name stem. That naming rule is pinned here by `TestConformance_InvalidFixtureNamesMatchCodes`, and the completeness of the corpus by `TestConformance_InvalidFixturesCoverEveryCode` — a reject branch no fixture exercises is one the other runtime can silently omit.

`fixtures/bots.json` is embedded as `BotsJSON` and matched case-insensitively as lowercase substrings by `IsBotUserAgent`. An empty User-Agent counts as a bot: a real browser always sends one, so treating its absence as human would make the cheapest possible forgery the one that inflates the audience.

[`schemas/batch.json`](schemas/batch.json) and [`schemas/event.json`](schemas/event.json) are **published documentation**. No Go code reads them; the Go types and `validate.go` are the source of truth, and the schemas exist so a non-Putnami consumer can read the wire without reading Go.

### Notes for the TypeScript classifier

`fixtures/user-agents.json` and `fixtures/referrers.json` describe behaviour this package does not implement — the classifier and the referrer folder live in `@putnami/analytics`. The Go tests here check only that every expected value is a closed-enum member and that the `bot` column agrees with `IsBotUserAgent`; the TypeScript test checks the full classification.

Two rules the twin must implement deliberately, because JavaScript's defaults diverge from this package's:

- **Measure lengths in UTF-8 bytes** — `Buffer.byteLength(value)`, never `value.length`, which counts UTF-16 code units. See the bound note above.
- **Require whole numbers for `seq` and `engagementMs`** — `Number.isInteger(value)`, not `typeof value === 'number'`. Go's decoder rejects `1.5` into an `int` field and the failure surfaces as `analytics.attribute_kind`; a `typeof` check would accept it and store a fractional sequence number.

One expectation resolves an ambiguity in the classification rules: **tablet wins over mobile**. A user agent carrying `iPad` or `Tablet`, or `Android` without `Mobi`, is a tablet; only then does `Mobi`/`Android` mean mobile. Ordering the rules the other way makes the tablet clause unreachable, and the corpus (`SM-X710`, an Android tablet with neither token) would classify as mobile.

## The forwarded record

On Putnami Cloud, a workload that composes no database forwards each accepted event to the platform as one OTLP log record ([`record.go`](record.go), [`specs/forwarded-record.json`](specs/forwarded-record.json)):

- **Scope `putnami.analytics`**, version `1`, event name `putnami.analytics.event`, no body, the event time as the record's `time_unix_nano`.
- **29 attributes** under `analytics.`, strings or integers, listed in [`fixtures/record/attributes.json`](fixtures/record/attributes.json), which `RecordAttributes()` and the TypeScript mapping's copy are tested equal to. `analytics.day` is the UTC day of the record time and keys the daily visitor hash, `analytics.visitor`.
- **`ValidateRecordScope`** checks the scope; **`ValidateRecord`** applies the wire's grammars and bounds and yields codes of the same closed set, listed by `RecordErrorCodes()`; **`NormalizeRecord`** keeps only the defined attributes, integers as `int64`, and the trace and span ids only on a server page view. A collector stores only what `NormalizeRecord` returns.
- **Versioning.** The workload and the collector deploy apart, so the collector ships first: it imports a release before any sink sends what that release adds. A new attribute, enum member or bound is a change of this module both sides take in that order; `ValidateRecordScope` refuses another scope version with `analytics.invalid_version`, so a collector never applies these rules to a record they do not describe. An attribute the record does not define is stripped, never refused; a value outside a closed vocabulary stays refused, with no lenient fold, so a new member reaches workloads only after a collector release that accepts it, and the collector's analytics floor is raised to that release.
- **The corpus**: valid records; one invalid record per code a record yields, except `parse_error`, which a JSON corpus cannot hold, and `invalid_version`, which concerns the scope; normalize pairs; mapping pairs of `analytics_event` columns and the record the TypeScript mapping must build for them; and `grammar.json`, the edge cases of each bound and pattern the mapping guards, which both runtimes run.

## Producers and consumers

| Role | Implementation |
| --- | --- |
| Producer | `@putnami/analytics` browser tracker — builds and POSTs the batch. |
| Consumer | `@putnami/analytics` server ingest — sanitizes against this vocabulary, then folds into the application's own Postgres. |
| Reference payload | `GoldenBatchJSON` — the one importable batch, proven conforming by `golden_test.go`. |
| Record producer | `@putnami/analytics` platform sink — without a database, on Putnami Cloud, forwards each accepted event as its record (`src/server/platform/`). |
| Record consumer | The Putnami Cloud collector — validates and normalizes each record before it stores it. |

## Versioning

Additive only. A new event name, a new enum member, or a new optional field is a **minor** change: it lands with new fixtures in the corpus, and both runtimes pick it up together; for the forwarded record, the collector takes it first (below). A new **required** field, a removed field, a narrowed bound, or a removed enum member is a breaking change and requires `protocolVersion: 2` — deployed browser trackers keep sending `1` long after a server ships, so the version is the only thing that lets a server tell an old tracker from a hostile one.

## Non-goals

- **No read API.** Querying and visualizing the collected data is not part of this contract.
- **No OTLP mapping of the browser wire.** The beacon is browser→own-server, not observability push; [`telemetry`](../telemetry/README.md) owns that wire. The one OTLP shape here is the forwarded record below, and the reasoning is in [the ADR](doc/adr/putnami-owned-wire-with-closed-vocabulary.md).
- **No transport.** The record fixes what a workload forwards, not how: the exporter and its queue belong to `@putnami/analytics` and `@putnami/application`.
- **No runtime.** No ingest handler, no storage schema, no identity derivation. Those belong to `@putnami/analytics`.

## Ownership and support status

- **Owner**: `go.putnami.dev/protocol/analytics` (`protocols/analytics`).
- **Status**: `preview` — recorded in the workspace-root
  [`putnami.support.json`](../../putnami.support.json) under the classification
  contract in [`protocols/support`](../support/README.md). Support status is a
  public commitment, not a maturity stage.
- **Evidence**: the version, the 18 error codes, every bound, and every closed
  enum are pinned by `conformance_test.go`; the invalid corpus carries one file
  per code and is proven exhaustive against `ValidErrorCodes`; the golden batch
  is validated rather than asserted. It is not `stable`: its only consumer,
  `@putnami/analytics`, lives in this repository, and the corpus should still be
  able to change.

## Feature and spec

The module owns the feature of its contract,
`analytics/collection-wire-contract`, specified in
[`specs/collection-wire-contract.json`](specs/collection-wire-contract.json).
The tests here prove the version, the codes, the bounds, the closed
vocabulary, the strict decode and the fixture corpus. `@putnami/analytics`
(`typescript/framework/analytics`) proves under its own `the-typescript-…`
checks that its sanitizer, its classifiers, its bot list and its byte measure
give the corpus the verdicts the contract states. The collection itself, with
its ingest route, storage and visitor identity, stays the feature of
`@putnami/analytics`. The design intent is
[ADR putnami-owned-wire-with-closed-vocabulary](doc/adr/putnami-owned-wire-with-closed-vocabulary.md).
