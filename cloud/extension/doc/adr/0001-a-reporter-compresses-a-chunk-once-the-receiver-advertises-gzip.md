# ADR 0001 — A reporter compresses a chunk only once the receiver advertises gzip

## Decision

The session reporter and the log reporter send a chunk with
`Content-Encoding: gzip` only when the latest answer of the same destination
carried `Accept-Encoding: gzip` with a nonzero weight (RFC 7694). A receiver
that advertises gzip decodes the body and stores the decoded bytes. The first
chunk to a destination, a chunk after an answer without the header, a chunk
after a request that got no answer, a chunk with no bytes and a chunk that gzip
does not shrink go uncompressed.

The stored bytes never depend on the encoding: the offset and the SHA-256 the
log reporter sends describe the chunk's own bytes, and a resent sequence
compares equal whether it is compressed or not. A 200 answer to a compressed
body that does not advertise gzip is not acknowledged: the reporter answers
`receiver_mismatch` without retry.

## Why

Reporters ship in released extensions and receivers deploy on their own
schedule, so neither can assume which version answers. A receiver that does
not read gzip ignores `Content-Encoding` and stores the compressed body as it
arrives, which corrupts its record. Negotiating on every answer, and failing
closed when an answer contradicts the request, keeps every stored session
byte-identical whatever pair of versions meets.

## What would reopen it

A versioned session contract that every deployed receiver and every supported
reporter release speak, and that names its encodings itself, would replace the
header negotiation.
