# First-party client contract

`api({ client })` and `endpoint().client(policy)` declare what a generated
client of this service resolves and how each operation travels. This page is
the full reference; the [AI.md](../AI.md) quick reference lists the methods.

`api({ client })` declares the service identity and credential profiles a generated client resolves
(`ClientServiceContract`); `endpoint().client(policy)` declares one operation's client security
alternatives, idempotency, and resilience overrides (`ClientOperationPolicy`). Both project into the
OpenAPI document's `x-putnami-client` extension — the versioned, language-neutral contract the
TypeScript and Go client generators read (`protocols/clientcontract`). Generation fails rather than
emit a lossy or ambiguous client: an unsupported schema constraint, a security alternative weaker
than the route's own `.secure()` guard, or an idempotency key header that collides with a
framework-owned header (`Authorization`, `X-Client-Id`, …) all reject at spec-generation time.

Cookies an endpoint declares with `.cookies()` are not part of the contract: the browser carries
them, and a generated client never sends the framework-owned `Cookie` header. A first-party
document publishes no cookie parameter, required ones included, so a generated client called
outside a browser does not send a cookie the endpoint requires: such an operation answers 400 to it.

`openapi()` documents every `api()` registered on the module it resolves (that module, else the
closest ancestor that uses `api()`): the routes each plugin registered and the routes it scanned,
at build time and at runtime. To publish a contract for a subset of a workload's routes, give that
subset its own module with its own `api({ client })` and `openapi()`. The `api()` plugins of one
document must declare the same client contract; a mix fails generation. Scanned routes are
documented under the plugin's `prefix`, else its module's `.path()`, as they are served.

Each `openapi()` of an application writes its own document. The one that publishes a client
contract takes `schema/openapi.json` (or `.gen/schema/openapi.json` with `output: false`), its
`.gz`, and `/_/openapi.json` — the one document `clientGenerator()`, workspace client discovery and
the capability manifest read; when none does, the first in module-tree registration order takes
them. The others, in module-tree registration order, take slot `n` from 1:
`.gen/schema/openapi-<n>.json` unless `output` names a path, the asset key `schema/openapi-<n>.json`,
and `/_/openapi-<n>.json`. An application whose documents publish two client contracts fails
generation.

An endpoint that answers anonymous and authenticated callers alike declares `.secure({ optional:
true })`: a request that presents no credential is served with `ctx.user` unset, the other
requirements apply to an authenticated caller only, and a request whose non-empty `Authorization`
header resolved no identity still gets 401. With `verify`, the verifier is the only identity source:
a request without a bearer token is anonymous even when another resolver set `ctx.user`. Its client security then lists the credential first and an
anonymous alternative (`{ allOf: [] }`) last; a generated client presents the credential when its
binding holds one and calls anonymously otherwise. An anonymous alternative on an endpoint that
requires authentication, or before a credentialed one, rejects at spec-generation time (ADR an-optional-rule-serves-a-caller-that-presents-no-credential of
`go/framework/security`).

```ts
endpoint()
  .params({ name: String })
  .returns(resolvedSchema)
  .secure({ optional: true, scopes: ['packages:read'] })
  .client({
    security: { alternatives: [{ allOf: [{ profile: 'user', scopes: ['packages:read'] }] }, { allOf: [] }] },
    idempotency: { kind: 'safe' },
  });
```

`ClientOperationPolicy` also decides how the operation travels:

- `transports` is the operation's preference order. It reorders and narrows the transports the bound
  server actually serves; it cannot add one. A protocol named twice, or one this provider does not
  serve for the route's shape, rejects at spec-generation time with the route named. Every generated
  client dispatches in this order.
- `connectEncodings` is the operation's Connect payload encoding order. Connect is the one transport
  a provider serves in more than one encoding: the contract carries one Connect transport entry per
  encoding and a generated client dispatches the first it can carry, so this is where a provider
  states which encoding travels. Like `transports` it reorders and narrows what the mounted `grpc()`
  plugin serves and never adds an encoding. Absent, the plugin order applies.
- `resume: true` states that this server stream can be continued after a broken socket. It is
  published as `websocket.resume` and is accepted only on a **server** stream declared **safe**:
  continuing is re-reading a position the caller already consumed, which is only harmless there.
  `resilience.stream.reconnect` is the consumer half of the same agreement, and one without the
  other rejects.
- `sseContinuation` states how this operation's SSE transport continues after a broken connection
  (clientcontract ADR an-sse-stream-declares-how-it-continues-and-a-negotiated-stream-ends-explicitly). `{ mode: 'cursor', cursor: { outputField, queryParameter } }` declares
  **cursor mode**: every output message carries the provider's opaque position after it in
  `outputField`, a required plain-string property, and a reopened connection sends the position of
  the last message the consumer received in `queryParameter`, a declared plain-string query
  parameter; the provider continues exclusively after it, on any instance. `{ mode: 'best-effort' }`
  declares **best-effort mode**: a reopened connection sends the original query and no position, and
  messages produced while no connection was open may be missing or repeated. Only a **server** stream
  declared **safe** may declare one; both cursor references are checked against the route's own
  schemas at spec-generation time, and every other shape rejects with the route named.
  `resilience.stream.reconnect` is effective when the operation carries `resume` or
  `sseContinuation`, and rejects otherwise. A route that declares one also speaks the negotiated SSE
  wire: a request carrying `X-Putnami-Stream-Wire: putnami.sse.v1` is acknowledged with the same
  header on the response head and reads `event: complete` once the handler returns; a request
  without the marker reads the legacy framing. A cursor is a position, not a credential: every
  reopening runs the route's security chain, and the handler owns the typed refusal of a position it
  never issued. The drain belongs to the HTTP plugin: when the application stops, the HTTP plugin
  aborts its drain signal before it waits on in-flight requests, and every negotiated stream it
  serves — a scanned route folder included — ends without a terminal, so a consumer reads an
  interruption and continues on another instance. The request-context member that carries the
  signal (`__drain`) is internal; a handler has no drain option.
- `external: 'OCI Distribution Specification v1.1'` names the external authority that owns a route
  of an `api({ client })` provider — a standard protocol served beside the Putnami routes. The route
  stays served and published, with `x-putnami-external-contract` and no `x-putnami-client`; it has
  no RPC in the proto document or the published descriptor and no generated client method, and it
  answers errors and streams the way an API without a contract does. Its own parameters, body and
  responses are projected the way a document without a client contract projects them — the standard
  owns those schemas — and never become a shared component; contract components stay first-party.
  `external` stands alone: blank, beside a non-zero policy field, or declared without
  `api({ client })`, it is refused before the route is bound and again at spec-generation time. A
  zero value such as `resume: false` is not a declaration, exactly as in Go.

```ts nocheck
endpoint()
  .params({ id: String })
  .returns(Stream(itemRevisionSchema))
  .client({
    transports: ['websocket', 'sse'],
    resume: true,
    resilience: { stream: { reconnect: true } },
  })
  .handle(async (ctx) => {
    // A continuation is told where the consumer left; a fresh stream is 0.
    const from = ctx.resumeFrom ?? 0n;
    ctx.send({ id: ctx.params.id, revision: (from + 1n).toString() });
  });

// A change feed a broken connection continues after the last change the
// consumer received, on whichever instance answers. `cursor` is a required
// string of itemChangeSchema and a declared string query parameter.
endpoint()
  .query({ cursor: Optional(String), until: Number })
  .returns(Stream(itemChangeSchema))
  .mayThrow('NotFound')
  .client({
    transports: ['sse'],
    sseContinuation: { mode: 'cursor', cursor: { outputField: 'cursor', queryParameter: 'cursor' } },
    resilience: { stream: { reconnect: true } },
  })
  .handle(async (ctx) => {
    const { cursor, until } = ctx.queryParams();
    // Continue exclusively after the position the consumer handed back. A
    // position this provider never issued is the declared NotFound: the feed
    // never restarts from the beginning.
    let after = changes.position(cursor);
    if (after === undefined) throw new NotFoundException('the position is not in the retained change log');
    while (after < until) {
      const change = await changes.next(after, ctx.signal);
      // Drained or abandoned: no terminal, and the consumer continues elsewhere.
      if (!change) return;
      ctx.send(change);
      after = change.revision;
    }
  });
```
