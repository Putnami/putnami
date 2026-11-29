# @putnami/events

Typed event messaging: transport-agnostic topics, fluent handlers,
publishers, transactional outbox declarations, and a local in-memory broker
for development. Delivery is at-least-once: handlers must be idempotent. For
request/response use `@putnami/application`.

## Methods

| Function | Purpose |
|--------|---------|
| `events(options?)` | The plugin: discovers `src/events/**/*.on.ts`, uses the local broker without an `endpoint` / `EVENTS_ENDPOINT` |
| `topic(name, schema, { channel? })` | A typed contract: name and payload schema, no transport |
| `handler(topic)` | A handler builder (below) |
| `getPublisher(topic)` | A typed publisher: `publish(payload, { attributes?, traceId? })`, validated before it leaves |
| `outbox(name, { topics, table?, datasource? })` | Declares a transactional outbox for the design graph; creates no table, transaction or relay |
| `InferTopicPayload<typeof T>` | The payload type |

| `handler(topic)` | Purpose |
|--------|---------|
| `.options(opts)` | `distribution` (`competing` \| `broadcast`), `group`, `maxRetries` (total attempts), `maxBackoff`, `timeout`, `concurrency`, `queueLimit`, `overflow`, `dlq`, `ack` (`auto` \| `manual`) |
| `.filter(filter)` | Attribute-based server-side filtering |
| `.inject(tokens)` | DI dependencies, resolved per invocation in its own scope |
| `.handle(fn)` | **Required, last**: `(msg) => ...`, or `(deps, msg) => ...` after `.inject()` |

| `msg` member | Value |
|--------|-------|
| `payload`, `topic`, `id`, `key`, `dedupeKey`, `topicVersion`, `timestamp` | The event |
| `attributes`, `traceId` | Propagated context; `auth.*` holds the publisher's authenticated claims |
| `attempt`, `signal` | The delivery attempt and its cancellation |
| `ack()`, `nack(reason)` | Manual acknowledgment (`ack: 'manual'`); in auto mode, return acks and throw retries |

| Subpath | Exports |
|--------|---------|
| `@putnami/events/redis` | `redisStreamTransport()`, `redisStream()`, `redisPubSub()` |
| `@putnami/events/google` | `googlePubSubTransport()` |
| `@putnami/events/postgres` | `postgresRealtime()` (LISTEN/NOTIFY, live-only) |
| `@putnami/events/client`, `/topic`, `/protocol` | Browser and mobile clients over the Event Server WebSocket (`putnami.events.v1`) |

## Canonical example

```ts
// src/shared/topics/user.ts
import { topic, DateIso, Email, Uuid } from '@putnami/events';

export const UserCreated = topic('user.created', {
  id: Uuid,
  email: Email,
  name: String,
  createdAt: DateIso,
});
```

```ts
// src/events/user-created.on.ts
import { handler } from '@putnami/events';
import { UserCreated } from '../shared/topics/user';

export default handler(UserCreated)
  .options({ distribution: 'competing', group: 'welcome-mail', maxRetries: 5, timeout: 10_000, dlq: true })
  .inject({ mailer: WelcomeMailer })
  .handle(async ({ mailer }, msg) => {
    await mailer.send(msg.payload.email); // idempotent: a message may arrive twice
  });
```

```ts
// src/main.ts, and a publish from anywhere in the application
import { application } from '@putnami/application';
import { events, getPublisher } from '@putnami/events';
import { UserCreated } from './shared/topics/user';

export const app = () => application().use(events());

await getPublisher(UserCreated)({
  id: crypto.randomUUID(),
  email: 'jane@example.com',
  name: 'Jane',
  createdAt: new Date().toISOString(),
});
```

`events({ autoScan: false, handlers: [onUserCreated] })` registers handlers
explicitly. Folder names organize files; topic names come from `topic(...)`.

## Facts to rely on

- A failed message is retried with exponential backoff and jitter, then routed
  to `{topic}.dlq` when `dlq` is set. A terminal loss emits exactly one record.
- Publishing inside a request or a telemetry span propagates `traceId`,
  `traceparent` and the authenticated claims (`auth.*`); caller-supplied
  `auth.*` attributes are ignored.
- On an external transport, set stable `group` values: one group across the
  replicas of competing consumers, a distinct group per broadcast subscriber.
- `events({ transport })` selects one transport; `events({ transports, routes,
  defaultTransport })` routes by channel, then topic name. A fanout to several
  transports is not atomic.
- `delivery: 'push'` serves a scale-to-zero workload at
  `POST /_putnami/events/[subscription]`, with a verified OIDC token and a
  service-account allowlist.
- Transports take a client the application supplies; the package has no vendor
  SDK dependency.

## Where the rest is

| Topic | Page |
|-------|------|
| Getting started | `doc/01-getting-started.md` |
| Topics, versions, channels | `doc/02-topics.md` |
| Handlers, ack modes, retries, DLQ | `doc/03-handlers.md` |
| Publishing, outboxes, context propagation | `doc/04-publishing.md` |
| Plugin options, discovery, push delivery | `doc/05-plugin.md` |
| Observability | `doc/06-observability.md` |
| Realtime brokers: Redis Streams, Redis Pub/Sub, Postgres | `doc/07-redis-realtime.md` |
| Production transports, routing, the Event Server | `doc/08-production-transports.md` |
| Mobile and browser clients | `doc/09-mobile-client.md` |
| The wire protocol | `doc/10-protocol.md` |

## Maintained contract

This public package is `stable` in the workspace [support
catalog](../../../putnami.support.json). It owns the
[event-messaging specification](specs/event-messaging.json) with its
[at-least-once delivery ADR](doc/adr/0001-delivery-is-at-least-once-and-loss-is-recorded.md).
Before v1.0, follow the workspace
[migration-based compatibility policy](../../../RELEASE.md).
