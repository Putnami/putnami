# ADR 0001 — One bucket contract across backends, and a browser holds no storage credential

## Decision

Every backend of `@putnami/storage`, memory, filesystem, S3 and the remote
service, validates a key before any I/O, signed-URL minting included: an empty
key, a null byte, an absolute path or a `..` segment is rejected, so a test
against the memory backend cannot accept a key production rejects. When a key
becomes a URL, each `/`-separated segment is percent-encoded, so a key cannot
add a query, a fragment or a separator.

A browser uploads and downloads through signed URLs, never with a storage
credential. A signed URL is bound to its method, bucket and key, and it expires:
after 15 minutes by default, 7 days at most. An expired, forged, unsigned,
wrong-method or wrong-key token is refused, and an upload enforces the bucket's
MIME allowlist and its size limit, while it streams. The storage server logs at
startup every bucket declared `public: true`, because each serves every object
to anonymous readers.

## Why

Keys often come from users. A key is a path, so `../` is traversal, and an
unencoded key in a URL is a request-forgery primitive, whatever the backend. A
scoped credential in a browser would move expiry, revocation and scope to a
client that keeps none of them well; a signed URL carries one operation on one
object for a bounded time.

## What would reopen it

A browser transfer that a URL bound to one method, bucket and key cannot
express, or a backend whose key space cannot follow these rules.
