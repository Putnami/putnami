# Streamed octets carry their own media type and a declared bound

## Decision

`BinaryStream(maxBytes)` declares one raw, unframed HTTP body on a unary REST
operation, never an SSE, Connect or WebSocket message stream. The contract
publishes it as the media entry `*/*` with `schema: {type: string, format:
binary}`, `x-putnami-streamed: true` and a strictly positive
`x-putnami-max-bytes`, beside the buffered form of
[ADR a-raw-octet-payload-is-declared-and-bounded](a-raw-octet-payload-is-declared-and-bounded.md).

The sender supplies a valid concrete `Content-Type`; an empty, malformed or
wildcard label is refused before reading, and parameters are kept unchanged.
Every label, JSON included, describes opaque octets: the body never enters a
document codec. The provider applies the declared bound to that route alone
and answers the declared 413 when `Content-Length` or the incremental read
exceeds it.

An upload reader is single-use: no retry, redirect or credential remint sends
it twice, and authentication happens before sending. A response cache on a
streamed operation is refused.

## Why

A blob upload streams an archive whose media type and size the caller decides,
and its download replays the stored media type. A fixed media type and an
in-memory buffer cannot express that, and removing the bound from the buffered
form would make a bounded allocation unbounded. A reader cannot be rewound, so
a replay would send a different body. A reader that predates the extension
refuses it instead of guessing a buffer policy.

## What would reopen it

A resumable or chunked upload protocol that lets a sender continue a body, or
a framing standard for raw octets on a message transport. Either changes the
published extension that generated clients already read.
