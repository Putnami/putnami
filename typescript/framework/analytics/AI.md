# @putnami/analytics

Cookieless web analytics for Putnami web applications: page views, declared
actions, form outcomes, sessions and daily aggregates land in the
application's own PostgreSQL, or, without a database, are counted in its own
OTel metrics. No third party, no default egress, no consent banner in the
default mode.

## Methods

| Symbol | Side | What it does |
|---|---|---|
| `analytics(options)` | server | The plugin. Registers the page-view middleware, the tracker asset route, and `POST /_putnami/analytics/events`. |
| `declareEvents(events)` | server | Declares action names and property types (`String`, `Number`, `Boolean`). Validates at declaration; throws naming the offending name, key, or type. |
| `track(ctx, name, props)` | server | Records one declared action. Resolves on acceptance into the write queue, never on a commit. Throws **synchronously** on an undeclared name. |
| `flushAnalytics(deadlineMs?)` | server | Writes what the queue is holding, or gives up at the deadline. For tests and maintenance, never for a response path. |
| `forget(ctx)` | server | Erases the `identified` cookie on the response. |
| `useTrack()` | browser + server | React hook returning `track(name, props)`. Reads `window.__putnamiAnalytics` at call time, so it is a no-op during SSR and on a static page. |
| `track(name, props)` | browser | Records one declared action from the tracker. |
| `data-track="name"` | browser | Declarative click tracking, no handler needed. |
| `onNavigation(listener)` | browser + server | Subscribes to client-side route changes; re-exported from `@putnami/web`. |

| Option | Default | What it does |
|---|---|---|
| `mode` | `'cookieless'` | `cookieless` is a daily-rotating server-side hash and needs no banner; `identified` writes a first-party cookie and requires `consent` |
| `datasource` / `schema` | `'analytics'` / inherited | Where the tables live; falls back to `default` when the datasource is declared nowhere |
| `secret` | `session.cookieSecret` | The HMAC key of the visitor hash and of the server's page-view ids (sensitive) |
| `consent` | — | **Code only.** `(ctx) => boolean \| Promise<boolean>`; required in `identified` mode |
| `events` | `{}` | **Code only.** The `declareEvents()` result |
| `retentionRawDays` / `retentionAggregateDays` | `90` / `760` | Retention of raw rows and daily aggregates |
| `platform` | `true` | Forward to Putnami Cloud without `sql()`, where Runtime set `PUTNAMI_ANALYTICS_FORWARD`; `doc/data-model.md`, "the forwarded record" |

Every other option (`enabled`, `serverPageViews`, `respectGpc`, `respectDnt`,
`countryHeader`, `trustedProxies`, rate limit, queue and flush bounds, cookie
name and lifetime) lives in the `analytics` config section: see
`doc/configuration.md`.

## What each sink gives

The database decides the sink; there is no option.

| Composition | Sink | Gives | Cannot give |
|---|---|---|---|
| with `sql()` | four tables in the app's Postgres | raw events, every dimension, unique visitors, sessions, entry and exit, action properties | — |
| without `sql()`, on Putnami Cloud with `PUTNAMI_ANALYTICS_FORWARD` | the metrics, and each event forwarded to the platform as the protocol's record (`platform: false` turns it off) | per-page events kept 90 days by the platform, for its read views | action properties, `user_id` |
| without `sql()` | OTel metrics: `analytics.page_views`, `analytics.actions`, `analytics.page_view.render_ms`, `analytics.page_view.engagement_s` | page views by `route`, `referrer_type`, `referrer_host`, `utm_source`, `utm_campaign`, `country`, `device_type`, `status_class`; actions by `action` and `outcome`; render and engagement time by `route` | unique visitors, sessions, raw events, action properties, funnels |

Metric attribute values are bounded: a value outside its vocabulary, a new
`route`, `utm_source` or `action` past `maxPathKeysPerDay` that day, or a new
`referrer_host` or `utm_campaign` past 100 that day (or `maxPathKeysPerDay`,
when lower), counts as `other`; a missing one is `__none__`. Labels and counting rules:
`doc/data-model.md`, section "Without a database: the metrics".

## Canonical example

```ts
import { analytics, declareEvents } from '@putnami/analytics';
import { application, http, logger } from '@putnami/application';
import { sql } from '@putnami/database';
import { react } from '@putnami/web';

export const events = declareEvents({ counter_click: { value: String } });

export const app = () =>
  application().use(http()).use(logger()).use(sql({ autoApply: true })).use(react()).use(analytics({ events }));
```

Record a declared action from an endpoint:

```ts
import { track } from '@putnami/analytics';
import { endpoint, type HttpRequestContext, json } from '@putnami/application';
import { Default, Int, useContext } from '@putnami/runtime';

export const POST = endpoint()
  .body({ projectId: String, title: String, priority: Default(Int, 1) })
  .inject({ taskService: TaskService })
  .handle(async (ctx) => {
    const body = await ctx.body();
    const task = await ctx.deps.taskService.createTask(body.projectId, body);
    await track(useContext<HttpRequestContext>(), 'task_created', { priority: body.priority });
    return json({ task }, { status: 201 });
  });
```

And from the browser, with the hook or the `data-track` attribute:

```tsx
import { useTrack } from '@putnami/analytics';

export function SignupButton() {
  const track = useTrack();
  return <button onClick={() => track('signup_click', { plan: 'pro' })}>Sign up</button>;
}
```

```tsx
<button type='button' data-track='counter_click' data-track-value='1'>
  Clicked
</button>
```

## Facts to rely on

- Warmup fails without `analytics.secret` or `session.cookieSecret`, and in
  `identified` mode without `consent`, with or without a database: the secret
  also tags the server's page-view ids. Without `sql()` the plugin stores
  nothing and counts in the metrics, which leave the process only when the
  application exports telemetry (`OTEL_EXPORTER_OTLP_ENDPOINT` or
  `telemetry()`); the application still serves.
- Without `sql()` a page view the server recorded counts once, at its row. A
  client navigation counts at the browser send that carries its engagement
  time; it and an action count once per instance memory, so a beacon batch the
  browser re-sends to another instance counts twice. No visitor id is derived.
- `track()` takes the full `HttpRequestContext`: an `endpoint()` handler reads
  it with `useContext<HttpRequestContext>()`. It throws synchronously on an
  undeclared name and resolves on acceptance into the write queue, never on a
  commit; `await flushAnalytics()` in a test that must see the row.
- Names and property keys match `^[a-z][a-z0-9_]{0,31}$`, at most 20
  properties per event, strings truncated to 256 UTF-8 bytes. `data-track-*`
  values are always strings: declare those properties `String`
  (`data-track-seat-count` becomes `seat_count`).
- `onNavigation` does not fire for the initial load.
- `POST /_putnami/analytics/events` answers `202` whatever was stored; `400`,
  `413` (over 65 536 bytes) and `429` (per-peer budget) are the only refusals.
- No IP address, raw `User-Agent`, query string beyond the `utm_*` keys, page
  title, form field, token or e-mail is ever stored.

## Where the rest is

| Topic | Page |
|-------|------|
| Install, compose, run, read the tables | `doc/getting-started.md` |
| Every option, the datasource resolution, the fail-closed checks | `doc/configuration.md` |
| The DDL, route sentinels, dedup, the daily fold, the ingest response | `doc/data-model.md` |
| The browser tracker, sessions, the queue, retries | `doc/client-api.md` |
| Lawful basis, retention, opt-out signals, access and erasure | `doc/privacy.md`, `doc/privacy-notice-template.md` |
| The browser / server entry boundary and how the bootstrap reaches the browser, for contributors | [doc/contributing/browser-server-boundary.md](doc/contributing/browser-server-boundary.md), in the repository |

## Support and feature ownership

`@putnami/analytics` owns the modeled
[`typescript/web-analytics-collection`](putnami.features.json) feature. Its
[specification](specs/web-analytics-collection.json) and
[identity decision](doc/adr/cookieless-by-default.md)
are canonical. The wire contract itself belongs to
`go.putnami.dev/protocol/analytics`; visualisation and any read API belong to
Putnami Cloud. The project verifies its spec under `enforce`, so a requirement
declared here needs a `specTest` binding before it can be added. No support
status, default-framework claim, or cross-language parity is implied.
