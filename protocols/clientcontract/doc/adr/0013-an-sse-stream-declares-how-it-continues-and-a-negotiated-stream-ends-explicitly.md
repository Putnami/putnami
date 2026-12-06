# ADR 0013 — An SSE stream declares how it continues, and a negotiated stream ends explicitly

## Decision

A safe server stream's SSE transport may declare `sse.continuation`. In
`cursor` mode each output message carries the provider's position in a declared
field, and a reopening sends the last delivered position in a declared query
parameter; in `best-effort` mode a reopening resends the original query, and
messages from the gap may be lost or repeated. A cursor is a position, not a
credential: every opening and continuation runs the endpoint's full
authentication and authorization, and a stale, forged or out-of-scope cursor
is a typed error, never a restart. The runtime never interprets a cursor,
sends no `Last-Event-ID`, and reads no `id:` or `retry:`.

For such an operation the runtime sends `X-Putnami-Stream-Wire: putnami.sse.v1`
on every opening, and the provider echoes it on the admitted response head. On
that negotiated wire the event vocabulary is closed, and the successful
terminal is exactly `event: complete\ndata: {}\n\n`. A provider writes it only
when its handler succeeded and the consumer did not cancel, and a draining
provider ends the stream with no terminal. An end of body before a terminal is
an interruption, the only outcome a continuation follows. An old consumer
reads legacy framing byte for byte; a new consumer facing an old provider
fails at admission. `sse.go` and `fixtures/sse/` hold the vocabulary and every
mixed-version outcome.

A reopening stays in the same stream session: one terminal, one breaker
verdict, at most five continuations, credentials resolved again, and no other
transport. A generated client whose contract declares a continuation requires
the `sse-continuation` runtime capability.

## Why

Plain SSE cannot tell a finished stream from a dropped connection, so a
reconnect loop built on it reopens finished streams or drops live ones.
WebSocket resume grants live in one instance's memory and cannot follow a
provider that scales to zero, while a cursor that the provider checks on every
continuation can land on any instance without becoming a bearer grant.
Providers and consumers deploy independently, so the wire is negotiated per
request, and a terminal is never sent to a reader that did not ask for it.

## What would reopen it

A standard SSE mechanism that separates completion from interruption and names
its position field, or a need for delivery guarantees across a consumer
restart.
