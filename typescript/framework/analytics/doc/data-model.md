# Data model

Four tables in the application's own database, created by the plugin's
migration source under the `putnami-analytics` migration namespace. JSON keys
are camelCase on the wire and snake_case in Postgres.

The tables live in the datasource's schema: `analytics.schema` when it is set,
otherwise the schema the workload's other SQL sources or `sql({ datasource })`
declare for that datasource, otherwise `public`
([configuration.md](configuration.md#the-schema)). The DDL below is
unqualified; the migration runner applies the schema as its `search_path`, and
the sink sets it for each write transaction.

## The schema, verbatim

```sql
-- 001_create_analytics_event
CREATE TABLE IF NOT EXISTS analytics_event (
    event_id       uuid        PRIMARY KEY,
    received_at    timestamptz NOT NULL DEFAULT now(),
    ts             timestamptz NOT NULL,
    day            date        NOT NULL,
    name           text        NOT NULL,
    source         text        NOT NULL,
    app            text        NOT NULL,
    env            text        NOT NULL,
    app_version    text,
    visitor_id     text        NOT NULL,
    visitor_kind   text        NOT NULL,
    session_id     uuid,
    seq            integer,
    user_id        text,
    route          text        NOT NULL,
    path           text,
    referrer       text,
    referrer_type  text        NOT NULL,
    utm_source     text,
    utm_medium     text,
    utm_campaign   text,
    utm_content    text,
    utm_term       text,
    status_code    smallint,
    render_ms      integer,
    engagement_ms  integer     NOT NULL DEFAULT 0,
    action_name    text,
    outcome        text,
    props          jsonb       NOT NULL DEFAULT '{}'::jsonb,
    browser        text        NOT NULL,
    browser_major  smallint,
    os             text        NOT NULL,
    device_type    text        NOT NULL,
    language       text,
    viewport_class text,
    country        text
);
CREATE INDEX IF NOT EXISTS idx_analytics_event_day ON analytics_event (day);
CREATE INDEX IF NOT EXISTS idx_analytics_event_session ON analytics_event (session_id) WHERE session_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_analytics_event_user ON analytics_event (user_id, day) WHERE user_id IS NOT NULL;

-- 002_create_analytics_daily
CREATE TABLE IF NOT EXISTS analytics_daily_counter (
    day       date   NOT NULL,
    dimension text   NOT NULL,
    key       text   NOT NULL,
    count     bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (day, dimension, key)
);
CREATE TABLE IF NOT EXISTS analytics_daily_visitor (
    day        date NOT NULL,
    visitor_id text NOT NULL,
    PRIMARY KEY (day, visitor_id)
);
CREATE TABLE IF NOT EXISTS analytics_daily_session (
    day           date        NOT NULL,
    session_id    uuid        NOT NULL,
    visitor_id    text        NOT NULL,
    first_route   text        NOT NULL,
    last_route    text        NOT NULL,
    page_views    integer     NOT NULL DEFAULT 0,
    engagement_ms bigint      NOT NULL DEFAULT 0,
    started_at    timestamptz NOT NULL,
    ended_at      timestamptz NOT NULL,
    PRIMARY KEY (day, session_id)
);
```

`003_schedule_analytics_retention` is contributed only when
`retentionMode: 'pg_cron'`. See [privacy.md](privacy.md#retention).

## `analytics_event` — one row per event

| Column | Type | Notes |
|---|---|---|
| `event_id` | uuid | Primary key, UUID v7. The same id from the server and from the browser, which is what makes a retry idempotent. |
| `received_at` | timestamptz | Server default. |
| `ts` | timestamptz | Canonical event time. Server events: the receive instant. Client events: the client instant re-based on the batch send time, clamped into the last 24 hours. |
| `day` | date | UTC day of `ts`, computed in TypeScript. |
| `name` | text | `page_view` \| `action` \| `form_submit`. |
| `source` | text | `server` \| `client`. |
| `app`, `env`, `app_version` | text | Envelope. |
| `visitor_id` | text | 22 base64url chars. See below. |
| `visitor_kind` | text | `daily` \| `cookie`. |
| `session_id`, `seq` | uuid, integer | Client-owned; null on server rows. |
| `user_id` | text | `ctx.user.sub`, or null. Never sent to the browser. |
| `route` | text | `NOT NULL`. See the sentinels below. |
| `path` | text | Root-relative, query and fragment stripped, 512 bytes max. Null on actions and form submits. |
| `referrer`, `referrer_type` | text | `origin + pathname`; type is `direct` \| `internal` \| `search` \| `social` \| `other`. |
| `utm_source` … `utm_term` | text | 128 chars each. |
| `status_code`, `render_ms` | smallint, integer | Server rows only. |
| `engagement_ms` | integer | Visible time, from the browser. `GREATEST` on conflict, so a re-send only ever raises it. |
| `action_name`, `outcome` | text | Actions and form submits. `outcome` is `ok` \| `validation_error` \| `error`. |
| `props` | jsonb | Declared properties only. |
| `browser`, `browser_major`, `os`, `device_type` | text, smallint | Classified families, never the raw `User-Agent`. |
| `language`, `viewport_class`, `country` | text | Bounded vocabularies. |

**There is no column for an IP address, a raw `User-Agent`, a query string, a
page title, a form field, a token, or an e-mail.** The column list is the
privacy boundary: what a schema has no column for cannot be stored by accident
upstream.

## What `route` holds

`route` is `NOT NULL` and is a counter dimension, so it can never carry a value
a caller chose freely — that would turn a 404 sweep into an unbounded series.
It takes one of three shapes:

- **The pre-rendered path.** When the static mount of `@putnami/web` answers
  the request with a page the build pre-rendered, the view records the path
  the build wrote that page for: `/docs/frameworks/go/http` counts as itself,
  not as `/docs/*` or `/*`, and a `/blog/[slug]` article the build
  pre-rendered from its `paths()` counts as `/blog/<slug>`. The mount names
  the path from the page file the build wrote, and the middleware reads it
  once the handler answered, before it injects the tracker, so the browser
  is told the same route. This holds in a deployed workload, which carries
  the pre-rendered pages but not the build's route fragment.
- **The declared path.** Otherwise, when the build declared the requested
  path as a page of its own in the route fragment, the view records that
  path. A `[...page]` catch-all the build pre-rendered page by page declares
  each page by its path. The query, the fragment and one trailing slash are
  not part of the path, and each segment is compared percent-decoded. The
  server's view and the browser's sends resolve it from the path each
  carries. A form submitted from such a page counts under the same path.
- **The route pattern.** Any other view records the pattern that matched it:
  `/blog/[slug]` for a parameterized page rendered live, and `/docs/*` for a
  catch-all path the build did not pre-render.
- **A sentinel**, below.

A pre-rendered path comes from the files the build wrote, a declared path from
the known-route set. A server pattern comes from the routes the application
registered, and a client route counts only when it is in the known-route set
or is a pre-rendered path this instance served.
So neither a request nor a browser can add a value the build or the
application did not write.

### The three sentinels

| Sentinel | Means | Written when |
|---|---|---|
| `__unmatched__` | A server view whose request matched no route pattern and whose path the build did not declare. | The middleware records a view, the path is not in the known-route set, and `ctx.route` is undefined. |
| `__unknown__` | A client route outside the set the build declared. | The browser named neither a path nor a route that is in `.gen/http-routes.d/web.json`. |
| `__none__` | Not applicable. | Actions: the wire `action` event carries no page. |

The known-route set is read once at warmup. When the fragment is absent — a
test, a dev run that never generated, or a deployed image, which today ships
the build's public output and not `.gen/http-routes.d` — the set is empty. A
view of a pre-rendered page still records its pre-rendered path, and the
browser's sends of a page this instance served count under the same path.
Every other client route is recorded as `__unknown__`, and a form submit or a
page rendered live keeps its pattern.

## Visitor identity

- **`daily` (the default).** `visitor_id = base64url(HMAC(dayKey, app + "\n" + ip + "\n" + browser/os))[0..22]`,
  where `dayKey = HMAC(secret, "putnami-analytics/v1/" + utcDay)`. The key
  rotates at UTC midnight, so the same visitor yields unrelated ids on
  different days *by construction*, not by a deletion policy. The IP address
  exists only inside that function: it is never returned, logged, or stored.
- **`cookie`.** A random 16-byte id signed with the same secret, minted only
  after `consent(ctx)` returned `true` and only when neither `Sec-GPC: 1` nor
  `DNT: 1` is present. `forget(ctx)` erases it.

## Aggregates

| Table | Grain | Filled from |
|---|---|---|
| `analytics_daily_counter` | `(day, dimension, key)` | Newly inserted rows only, so a retried batch moves no counter. |
| `analytics_daily_visitor` | `(day, visitor_id)` | Newly inserted rows only. |
| `analytics_daily_session` | `(day, session_id)` | Page views with a session, pre-folded per session before the upsert. |

Counter dimensions are a closed set: `event`, `route`, `path`, `referrer_host`,
`referrer_type`, `utm_source`, `utm_medium`, `utm_campaign`, `country`,
`device_type`, `browser`, `os`, `language`, `action`, `form_submit`. A missing
value folds under `__none__`; `path` folds under `__overflow__` past
`maxPathKeysPerDay`.

### The path cap

`path` is the only dimension a visitor can enumerate: a crawler walking
generated URLs would otherwise mint a counter key per URL. Before writing a
batch that carries page views, the sink reads how many distinct `path` keys
each UTC day in the batch already holds. Past `maxPathKeysPerDay` (2000 by
default) **every** path for that day folds under `__overflow__`, existing keys
included — distinguishing them would need the day's whole key set in memory.
Each day's answer is cached independently for one minute, so a UTC rollover or
a late event never reuses another day's state. The cap is a safety valve, not a
feature: a day that hits it has an unbounded URL space, and the `route`
dimension is the one to read.

### Dedup and enrichment on `event_id`

One page view is one `event_id`, minted by the server before the handler
renders and published to the browser as `pv`. The tracker re-sends **the same
id** with what only a browser knows, and the raw upsert takes its conflict
branch:

- `session_id` and `seq` are filled when they were null, never overwritten.
- `engagement_ms` takes the `GREATEST` of the two, so a re-send only raises it.
- `referrer`, the five `utm_*` columns, `language`, and `viewport_class` are
  filled when they were null.
- Nothing else moves. `route`, `path`, `source`, `ts`, and `props` are the
  server's, and a browser cannot rewrite them.

The statement returns `(xmax = 0) AS inserted`, which is the whole dedup story:
only rows the statement *created* move a counter, a visitor, or a session. Post
a batch twice and the second delivery changes no aggregate — the sample proof
in `typescript/samples/13-fullstack-app/test/analytics.test.ts` compares all
four tables before and after a replay and asserts they are byte-identical.

A per-instance cache of recently written event ids spares the database the
round trip for an obvious retry. It is an optimization, never the truth, and it
deliberately lets any row carrying engagement through — an engagement re-send
repeats the event id on purpose.

### The daily fold

Each committed batch is folded in memory before it reaches the three daily
tables, because `ON CONFLICT … DO UPDATE` cannot touch one row twice in a
single statement. Two page views of one session in one batch therefore arrive
as a single pre-aggregated row with `page_views = 2`, the earliest
`started_at`, and the latest `ended_at`.

Session engagement is not accumulated: after the fold, the total is recomputed
from the session's raw page-view rows. Recomputing is idempotent, so a
duplicate delivery of an engagement re-send is harmless.

A session row is opened by a page view the upsert **inserted**. Enriching a
server-rendered view fills its `session_id` but does not open a session, so
`analytics_daily_session.page_views` counts client-minted views. Read total
page views from `analytics_daily_counter` where `dimension = 'route'`.

### Bounce, entry, and exit

None of the three is stored. Each is derived at read time from
`analytics_daily_session`, because storing them would be a second copy of a
fact a late-arriving event could contradict:

| Metric | Read as |
|---|---|
| entry route | `first_route` |
| exit route | `last_route` |
| bounce | `page_views = 1` |
| session duration | `ended_at - started_at` |
| engagement | `engagement_ms` |

## Without a database: the metrics

An application that composes no `sql()` gets the metrics sink instead of the
tables. It stores nothing. Each accepted event adds to an OTel counter or
histogram of `@putnami/application`, which leaves the process only when the
application exports telemetry (`OTEL_EXPORTER_OTLP_ENDPOINT`, or
`telemetry()`).

| Metric | Kind | Attributes |
|---|---|---|
| `analytics.page_views` | counter | `route`, `referrer_type`, `referrer_host`, `utm_source`, `utm_campaign`, `country`, `device_type`, `status_class` |
| `analytics.actions` | counter | `action`, `outcome` |
| `analytics.page_view.render_ms` | histogram, milliseconds | `route` |
| `analytics.page_view.engagement_s` | histogram, seconds | `route` |

- `route` is what the `route` column holds: the path the build pre-rendered
  or declared as a page, the route pattern otherwise, never an undeclared
  path, with the sentinels of the tables (`__unmatched__`, `__unknown__`).
- Only a successful HTML document is a view: a JSON answer, an asset or an
  error page counts nothing, whatever route served it.
- `referrer_host` is the host of an external referrer, lowercased, without
  `www.`. A direct visit is `__none__`, and so is an internal one, and
  `referrer_type` tells the two apart. A referrer is internal when its host is
  the request's `Host`: behind a proxy that rewrites `Host`, or on a site
  served under two hostnames, a same-site navigation counts as `other` and
  names the site's own host.
- `utm_campaign` is the `utm_campaign` value of the landing URL, trimmed and
  cut to 128 bytes; a blank one is `__none__`, and one that holds an `@`, the
  shape of an e-mail address, is `other`.
- `status_class` is `2xx` or `3xx` for a view the server recorded, and
  `__none__` for a client navigation, which has no response. The server
  records no row for an error page, so without a database an error page is not
  counted.
- A declared action counts with `outcome` `__none__`. A form submission counts
  as action `__form_submit__`, a value no declared name can take, with outcome
  `ok`, `validation_error` or `error`.
- A missing value is `__none__`. A value outside its vocabulary is `other`, and
  so is a new `route`, `utm_source` or `action` once an instance has seen
  `maxPathKeysPerDay` distinct values of it that UTC day, or a new
  `referrer_host` or `utm_campaign` once it has seen 100 (or
  `maxPathKeysPerDay`, when lower). The cap bounds each attribute, not their
  combination.

The series of `analytics.page_views` are the combinations an instance sees in
a day, so they never outnumber its views, and the caps bound how far each
attribute splits them. `referrer_host` splits `referrer_type` and
`utm_campaign` splits `utm_source`; at the route cap of 2000, each could
multiply the series up to 2000-fold, which a store that keeps metrics past 90
days pays for in series. At 100, the long tail of sites and campaigns folds
into `other` early in a day: the first 100 distinct values an instance sees
keep their own series, which reads the top sources of a site with a few
instances but can miss one that first appears late in a busy day.

Over a UTC day, one instance adds at most
`min(views, routes × referrer types × hosts × sources × campaigns × countries ×
device types × status classes)` series, each attribute at its cap. The views
bound it in practice: a site with 10 000 views a day adds at most 10 000
series, and since a host mostly maps to one `referrer_type` and a campaign to
one `utm_source`, the two attributes split only the combinations that several
sites or campaigns fed: a direct or internal view keeps one series.

First come, first served also means a sender can fill a day's cap on purpose:
about 100 requests with a browser user agent and a `Referer` on a distinct external host, or a
distinct `utm_campaign`, just after midnight UTC leave every later new host or
campaign of that day as `other` on that instance. The cap keeps the store
bounded; it does not keep the top sources exact under such a sender.

A view the server recorded counts once, at its row. The browser's sends of
that view count nothing, except the send that carries its engagement time,
which feeds the engagement histogram. A client navigation counts when that
send arrives. The server's page-view ids carry an HMAC tag under
`analytics.secret`, so any instance tells the two apart.

Actions and client navigations count once per instance memory. The browser
keeps a batch it handed to `sendBeacon` and sends it again at its next flush
(see [Client API](client-api.md)): the instance that counted the first
delivery counts nothing for the second, but another instance, or the same one
after a restart, counts it again, and observes its engagement time again.

No visitor id is derived for the metrics, and identified mode mints no cookie;
a workload that forwards to Putnami Cloud (below) derives the daily hash of
each event and forwards it. The metrics cannot give unique visitors, sessions, raw
events, action properties or funnels: those need the tables.

## Without a database, on Putnami Cloud: the forwarded record

On Putnami Cloud, a workload without `sql()` also forwards each accepted event
to the platform, beside its metrics, when all of these hold:

- `analytics.platform` is not `false` (`analytics({ platform: false })` turns
  forwarding off);
- Runtime set `PUTNAMI_ANALYTICS_FORWARD=1` on the workload, which it does only
  once the workspace's store exists and its collector accepts the records;
- the workload runs on Putnami Cloud and exports its telemetry to the
  platform collector: `OTEL_EXPORTER_OTLP_ENDPOINT` has the origin of
  `PUTNAMI_TELEMETRY_COLLECTOR_URL`. A workload that points its telemetry at a
  collector of its own forwards nothing, and logs why at startup.

Each event becomes one OTLP log record of scope `putnami.analytics`, the
forwarded record of `go.putnami.dev/protocol/analytics`, whose README lists its
29 attributes. It carries the event's bounded columns:

- event id, name and source, time and UTC `day`, app version;
- session and sequence;
- route and path, referrer host and type, the five `utm_*` values;
- status and render time of a server view, engagement;
- the declared action, or `__form_submit__` with its outcome;
- browser and OS families, browser major version, device type, language,
  viewport class and country.

- **The visitor** is the daily hash, `analytics.visitor`, keyed on the event's
  own `day`, not on the day the server received it: a client event queued
  before midnight and sent after keeps its day's hash, so one visitor has one
  hash per event day. It is derived per event at ingest, while the request's
  address exists, in identified mode too: the cookie id never leaves.
- **The trace** of the request is kept on a server page view only, and only
  when the request's trace was sampled, so the console joins a page to the
  latency and errors of its route through a sampled trace only.
- **Never forwarded:** a network address, a raw user agent, a query string
  other than the five `utm_*` values, a referrer path, a page title, a form
  field, the cookie visitor id, `user_id`, and the action's properties.
- **Folded or left out**: a `utm_*` value holding an `@` is `other`, as in the
  metrics. A route outside the record's grammar is `__unknown__`. An
  app version, browser version, country or trace the record would refuse is
  left out, so the collector never drops an event for one of them.

The browser re-sends a page view under the same id, with its session and
engagement. Each send is forwarded, and the platform folds the records of one
`event_id` into one event.

Forwarding is at most once and never in a response path. A write hands each
record to a bounded queue of its own (10 000 records), which
`@putnami/application` pushes in the background and on `stop()`, at most 512
records a request. Each record handed to the queue counts in
`analytics.platform.forwarded`. A record that never reaches the collector
counts in `analytics.platform.dropped`: past the bound the oldest records are
dropped; a push the collector refuses or never answers, or one sent without a
credential, is not retried; a batch the collector answers with a 429 that
carries a Retry-After goes back to the queue; and at `stop()`, which gives the
push 2 s, no batch starts past that deadline, whichever push runs it, and the
records still queued then, or while the collector asks to wait, are dropped.
At most one request is in flight past the deadline: it may still leave after
`stop()` returns, or be lost uncounted. The records are pushed with the
workload's own telemetry credential, to the collector it already exports to:
no new endpoint, credential or egress.

## What a read side must do

This package writes. It exposes no read API, and a dashboard built on these
tables owes the visitor two things:

- **Small-group suppression.** A `(day, dimension, key)` cell with a count of
  one is a single visitor. Hide or bucket any cell below a threshold you choose
  before publishing an aggregate outside the operating team.
- **Aggregate before exposing.** `analytics_event` is per-event and carries
  `user_id`. Expose the daily tables, not the raw one.

Visualisation and any read API belong to Putnami Cloud, not here.

## Rows are written asynchronously, at most once

**A row is not in the database when the response returns.** Every accepted row
goes into a bounded in-memory queue, and no response path waits for the sink:
the page-view middleware, the ingest route, and `track()` all return on
acceptance into the queue, not on a commit. `202` has always meant "accepted",
never "stored"; that is now true of a rendered page and of `track()` as well.

The queue is drained by one elected request every `flushIntervalMs`, by an
unref-ed ticker on the same period, and by `stop()` — which is where a
scale-to-zero instance lands what it was holding, inside `flushDeadlineMs`.

Collection is therefore **at-most-once with bounded loss**:

- a burst past `queueCapacity` drops the **oldest** rows, counted as
  `analytics.ingest.dropped.overflow`;
- a failed write drops the rows it carried, counted as
  `analytics.ingest.dropped.sink_error`, and never retries them;
- a crash, or a drain that outlives its deadline, loses what was queued.

Nothing above is a bug: analytics is not allowed to perturb serving, and a gap
in a dashboard is cheaper than a slow page. What is *delivered* is
still exactly once — `ON CONFLICT (event_id)` makes a retried event idempotent.

Anything that reads rows back immediately after producing them — a test, a
maintenance script — calls `await flushAnalytics()` first.

## The ingest response is not an oracle

`POST /_putnami/analytics/events` answers `202` with an empty body whether every
event was stored, some were, or all were dropped. `400` means the body was not
JSON or the content type was neither `application/json` nor `text/plain`; `413`
means over 65 536 bytes; `429` means the per-peer budget is spent. A sender that
could tell acceptance from a silent drop could enumerate the declared action
names and the known-route set by observation. Drops are counted as
`analytics.ingest.dropped.<reason>` metrics instead.
