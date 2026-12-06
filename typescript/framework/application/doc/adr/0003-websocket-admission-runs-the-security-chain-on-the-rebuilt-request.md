# ADR 0003 — WebSocket admission runs the security chain on the rebuilt request

## Decision

The endpoint's security chain, its identity resolvers and middleware, is the one
authority that admits a stream, whatever the transport. No transport has an
authorization path of its own. An SSE request, a raw WebSocket upgrade and a
provider-owned WebSocket wire run the endpoint's admission middleware on that
request, and a refusal answers with its HTTP status before the stream writes a
byte or a socket opens.

A first-party WebSocket admits on its `init` frame, because a browser
`WebSocket` cannot put a credential on the upgrade. The provider rebuilds a
`Request` from the upgrade URL and method and the headers the frame declares:
each credential on the header its profile names, `X-Client-Id` from the frame's
identity, the propagation and ordinary headers. The identity resolvers and the
endpoint's middleware run on it before `ready` is sent, and `ready` is not sent
when the caller cancelled, its budget elapsed or the application began draining
meanwhile. The provider checks only what the chain cannot see: the frame
addresses this operation, its encoding and credential profiles are declared, the
profiles satisfy exactly one declared security alternative, no ordinary header
shadows a credential header, and the client identity is allowed. A refusal is a
typed `error` frame and a `1008` close whose reason is a fixed string that never
carries a message, a detail or a credential.

## Why

A second, WebSocket-only authorization path drifts from the chain the route's
HTTP and SSE requests run, and a route its author marked secure becomes
reachable without a credential on one transport. Rebuilding the request the
chain reads keeps one definition of who may call a route. The Go provider makes
the same choice.

## What would reopen it

A WebSocket client that carries credentials on the upgrade request in every
supported runtime, browsers included, so the `init` frame no longer stands in
for the request.
