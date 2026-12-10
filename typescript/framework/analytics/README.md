# @putnami/analytics

Cookieless web analytics collection for Putnami web applications. Page views,
declared actions, form outcomes, sessions, and daily aggregates land in the
application's own PostgreSQL. Without a database, page views and actions are
counted in the application's own OTel metrics, and, on Putnami Cloud where
the platform turned on the workspace's analytics store, also forwarded to the
platform, which keeps them 90 days (`platform: false` turns that off). No
third party, no default egress, and no consent banner in the default mode.

## Compose it

```ts
import { analytics, declareEvents } from '@putnami/analytics';
import { application, http, logger } from '@putnami/application';
import { sql } from '@putnami/database';
import { react } from '@putnami/web';

export const events = declareEvents({ counter_click: { value: String } });

export const app = () =>
  application().use(http()).use(logger()).use(sql({ autoApply: true })).use(react()).use(analytics({ events }));
```

`analytics()` after `sql()`: the four tables are the plugin's own migration
source. Without `sql()` the plugin logs one warning, stores nothing, and counts
page views and actions in the application's OTel metrics — the application
still serves.

Set `analytics.secret` (any string of 32 characters or more) or
`session.cookieSecret`. Startup fails closed without one.

## What is collected

| Kind | Written by | Carries |
|---|---|---|
| `page_view` | the server on every rendered page, enriched by the browser | route, path, referrer, the five `utm_*` parameters, engagement time, session |
| `action` | `track()` server-side, `track`/`useTrack`/`data-track` in the browser | a declared name and its declared properties |
| `form_submit` | the server, from the action outcome | route and `ok` / `validation_error` / `error` |

Every row also carries the application, the environment, the version, a visitor
id, the browser and operating-system families, the device type, the language,
the viewport class, and an optional country from a trusted edge header.

Pre-rendered pages count. A `page().static()` route is served from build output
the renderer never touched, so the middleware injects the tracker and that
request's page-view id into the response — a fully pre-rendered site collects
sessions, engagement, and declared actions like any other. Each page the build
declared counts under its own path: the pages a `[...page]` catch-all
pre-rendered count one by one, not under the catch-all.

## What is never collected

No IP address, no raw `User-Agent`, no query string, no page title, no form
field, no token, no e-mail address. The `analytics_event` column list is the
privacy boundary: what a schema has no column for cannot be stored by an
accident upstream. The browser is never told who the visitor is.

## Where the data lands

The database decides, with no option:

| Composition | Sink | What it gives |
|---|---|---|
| with `sql()` | four tables in the application's own database: `analytics_event` and the daily `analytics_daily_counter`, `analytics_daily_visitor`, and `analytics_daily_session` folds | raw events, page views and actions by every dimension, unique visitors, sessions, bounce, entry and exit, action properties |
| without `sql()` | the application's OTel metrics: `analytics.page_views`, `analytics.actions`, `analytics.page_view.render_ms`, `analytics.page_view.engagement_s` | page views by route (the declared path, or the route pattern), referrer type and host, UTM source and campaign, country, device type and status class; actions by name and outcome; render and engagement time by route |

The metrics cannot give unique visitors, sessions, raw events, action
properties or funnels. They leave the process only when the application exports
telemetry; the tables never do. See the
[data model](doc/data-model.md#without-a-database-the-metrics).

## Documents

- [Getting started](doc/getting-started.md) — install, compose, run, read the tables.
- [Configuration](doc/configuration.md) — every option and the two fail-closed startup checks.
- [Data model](doc/data-model.md) — the tables, the sentinels, the dedup rule, the daily fold.
- [Client API](doc/client-api.md) — the browser tracker, sessions, the queue, the retry rules.
- [Privacy](doc/privacy.md) — lawful basis, retention, opt-out signals, access and erasure.
- [Privacy notice template](doc/privacy-notice-template.md) — the paragraph to paste into your own privacy page.

Contract: [web-analytics-collection specification](specs/web-analytics-collection.json).
The wire contract belongs to `go.putnami.dev/protocol/analytics`.
