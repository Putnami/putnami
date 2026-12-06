# ADR 0002 — First-party WebSocket admission happens in the first frame

## Decision

A first-party WebSocket transport negotiates the constant subprotocol
`putnami.service.v1`. The first client frame is a bounded `init` control frame
that carries the operation and consumer identity, the deadline and remaining
budget, credential-profile values, declared headers, trace context, an optional
initial request and an optional resume cursor. The provider bounds and parses
it, joins it to the upgraded route, resolves the declared credential profiles,
authenticates and authorizes the caller, and only then creates the handler
context and sends `ready`; an application frame before `ready` is a protocol
violation, and a refused admission is a decodable typed error. Credential and
resume values are sensitive: no runtime puts them in a URL, a subprotocol, a
diagnostic, a span, a metric or a close reason.

The conversation is a closed state machine shipped as code,
`NextWebSocketStateV1` and `WebSocketConversationV1`, which every runtime and
the conformance corpus follow: `message` data frames with decimal uint64
sequence numbers, one `half-close` for client input, exactly one typed `result`
or `error` from the provider, `cancel`, `ping` and `pong` controls, and
automatic resume only for a safe server stream whose transport declares it.

## Why

A browser cannot attach headers to a WebSocket upgrade, and a token in the URL
or the subprotocol leaks into proxy logs and routing metadata. Treating the
first payload as an application message would run a handler before the
framework authenticated the caller. One shipped transition table keeps three
runtimes in two languages on one wire.

## What would reopen it

A browser API that carries headers on the upgrade request, or a successor
subprotocol version.
