# ADR 0006 — Without a database, the sink counts in the application's metrics

- **Status**: accepted
- **Scope**: `@putnami/analytics` (`typescript/framework/analytics`)
- **Amends**: [ADR 0002](0002-app-owned-sink-and-daily-fold.md), whose
  consequence "an application without a database cannot use this package" no
  longer holds

## Context

An application that composes no `SqlPlugin` already composes `analytics()`
without failing: it gets a sink that counts accepted rows in
`analytics.ingest.accepted` and stores nothing. It keeps no page view per
route, no referrer and no declared action.

The same application already exports OTel metrics when
`OTEL_EXPORTER_OTLP_ENDPOINT` is set or `telemetry()` is composed, and a
platform that runs workloads sets that variable on each of them. Counting by
dimension in those metrics gives an application without a database the
numbers it most often wants, with no table, no migration and no egress it did
not configure.

One view reaches the sink up to three times: the server records it, the
browser completes it under the same event id, and the browser re-sends it with
its engagement time. A client navigation reaches it once or twice: the browser
sends it, then re-sends it with its engagement, or sends only the re-send when
both were still queued. ADR 0002 dedups these on the primary key. A metrics
sink has no shared state, and requests from one browser can reach different
instances.

## Decision

The database still decides the sink, with no option: with a `SqlPlugin`, the
Postgres sink of ADR 0002; without one, the metrics sink. The metrics sink
writes through the attributed counter and histogram API of
`@putnami/application`:

| Metric | Kind | Attributes |
|---|---|---|
| `analytics.page_views` | counter | `route`, `referrer_type`, `utm_source`, `country`, `device_type`, `status_class` |
| `analytics.actions` | counter | `action`, `outcome` |
| `analytics.page_view.render_ms` | histogram, milliseconds | `route` |
| `analytics.page_view.engagement_s` | histogram, seconds | `route` |

Engagement is in seconds so the framework's fixed histogram bounds, 0 to
10 000, cover a reading time of up to almost three hours.

A view is counted at one send, decided from the row alone:

- The server's page view counts, and gives the render time.
- A browser send with engagement gives the engagement time. It counts as a
  view only when the server did not mint its id, which is a client navigation,
  or when `serverPageViews` is off.
- A browser send without engagement counts nothing. It is either the browser's
  completion of a server row or a first send whose engagement follows.

The server mints its page-view ids with a tag: the last 32 bits of the
UUID v7 are an HMAC of its first 96 bits under `analytics.secret`. Every
instance holds the secret, so any instance tells a server-minted id from a
browser-minted one. A browser-minted id carries a valid tag with a
probability of 2^-32.

An action counts with its declared name and outcome `__none__`. A form
submission counts as action `__form_submit__` with its outcome; no declared
name can take that value, because a declared name starts with a letter.

Each instance remembers the last ten thousand ids it counted, by kind, so a
batch that reaches the same instance again counts nothing.

No visitor id is derived without a database: the metrics sink drops it, so
the daily hash is not computed and no identified-mode cookie is minted.

Every attribute value is bounded. `referrer_type`, `device_type`, `outcome`
and `status_class` are closed vocabularies; `country` is two uppercase
letters; `route` comes from the route table or a sentinel; `action` comes from
the declared names. `route`, `utm_source` and `action` also pass a per-instance
cap of `maxPathKeysPerDay` distinct values a UTC day, the existing path cap. A
value outside its vocabulary, or past the cap, counts as `other`; a missing
value counts as `__none__`.

## Invariants

- No raw event, visitor id, session id, path, referrer URL or action property
  reaches a metric, and no visitor id is derived.
- A view the server recorded is counted once, whichever instance receives the
  browser's sends.
- The metrics leave the process only when the application exports telemetry.
  Without it, the sink stores nothing, as before.

## Rejected alternatives

- **Count every accepted row.** The browser's sends would double or triple
  each view.
- **A shared dedup cache.** Wrong with two instances, as ADR 0002 says.
- **Count the browser's first send of a navigation.** The client queue merges
  a first send into its engagement re-send when both are queued, which a quick
  click does; those views would be lost.
- **A third mode chosen by configuration.** The database presence already
  decides the sink.
- **Action properties as attributes.** A string property is a value the
  browser chooses; each one is a new series.
- **The daily visitor hash as an attribute.** A series per visitor is an
  identifier stored in the metrics.

## Consequences

- Unique visitors, sessions, raw events, action properties and funnels need
  the Postgres sink.
- A client navigation counts when its engagement arrives. One that never
  becomes visible, or whose last send is lost, is not counted.
- A page the server answers with an error status records no server row, and
  its browser sends carry a server-minted id: it counts in neither.
- The browser keeps a batch it handed to `sendBeacon` and sends it again at
  its next flush, as ADR 0002 says. A tab that hides or closes sends its
  queue by beacon, so an action or the engagement send of a client navigation
  can reach ingest twice. The instance that saw the first delivery counts
  nothing for the second; another instance, or the same one after a restart,
  counts it again. Actions and client navigations are therefore counted at
  least once and at most once per instance memory; a view the server recorded
  is counted once. A replay marker on the wire would remove the excess; it is
  a protocol change.
- `status_class` is `2xx` or `3xx`: the server records no row for an error
  page.
- `analytics.secret` keys the page-view id tag, so it stays required without
  a database.
- `createNoopSink()` becomes `createMetricsSink(deps)`.
