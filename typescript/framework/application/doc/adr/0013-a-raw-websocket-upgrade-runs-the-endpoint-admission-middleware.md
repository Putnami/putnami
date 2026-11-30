# ADR 0013 — A raw WebSocket upgrade runs the endpoint's admission middleware

- **Status**: accepted
- **Scope**: `@putnami/application` (`typescript/framework/application`)

## Context

A stream endpoint served by an `api()` without a first-party client contract
answers two transports on one `GET` route: SSE, and a raw `Upgrade: websocket`
request that bridges JSON frames. The SSE request runs the endpoint's whole
middleware chain. The raw upgrade ran only the `.use()` list, so a stream
declared with `.secure()` refused an anonymous SSE request with 401 and
admitted an anonymous WebSocket, which the handler then served. A route its
author marked secure was reachable without a credential.

A provider-owned wire ([ADR 0005](0005-a-provider-owned-wire-admits-on-the-upgrade.md))
already runs the route's chain on its upgrade. A first-party contract admits on
the `init` frame ([ADR 0003](0003-websocket-admission-runs-the-security-chain-on-the-rebuilt-request.md)).
Neither changes here.

## Decision

The raw upgrade runs the endpoint's admission middlewares: `.use()`,
`.secure()` and `.rateLimit()`, in the order the builder declares them, first
declared outermost, as on an HTTP or SSE request. A refusal made before
`next()` answers the upgrade request with its status, 401 or 403 from
`.secure()`, 429 from `.rateLimit()`, or the status a `.use()` middleware
chose, and no socket opens. The stream handler's context carries no
principal, on this transport as on SSE: admission is where the upgrade's
identity is checked.

- `.secure()` runs because it is the route's authentication and authorization.
- `.rateLimit()` runs because it refuses a request too: each upgrade counts as
  one request against the route's limit, which bounds how fast a client opens
  sockets.
- `.cors()` does not run. It never refuses a request; it only adds headers that
  a `101` response carries to no reader, and browsers apply no CORS check to a
  WebSocket. A route that must check the upgrade's `Origin` does it in a
  `.use()` middleware.
- `.cache()` does not run. An upgrade is not a cacheable response, and an ETag
  computed over the framework's placeholder body could answer `304` after the
  socket was handed over.

The builder keeps the admission middlewares in their own ordered list,
`StreamEndpointDefinition.upgradeMiddleware`, which replaces `useMiddleware`.
A stream that declares none of the three registers the bare upgrade with no
chain, as before.

## Consequences

- An application whose stream relied on `.secure()` being skipped on the raw
  upgrade now sees anonymous upgrades refused with 401. That reliance was the
  defect.
- A stream declared with `.rateLimit()` now counts each upgrade, against one
  budget shared with its SSE requests, so a client that reconnects in a loop
  can be answered 429 where it was admitted before.
- A middleware on the upgrade must refuse before it calls `next()`: once
  `next()` returns, the socket is open and a later answer reaches no one.
- An application-level middleware (`http().use()`, `api().use()`) runs on the
  upgrade as it did; this decision covers only the endpoint's own list.
