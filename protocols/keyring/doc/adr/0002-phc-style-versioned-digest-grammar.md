# ADR 0002 — Stored credentials use a PHC-style versioned digest string

## Decision

A stored credential digest is a self-describing PHC-style string with its own
version tag:

```
$pbkdf2-sha256$v=1$i=<iterations>$<b64-salt>$<b64-hash>
$hmac-sha256$v=1$<b64-salt>$<b64-hash>
```

The algorithm set is closed (`pbkdf2-sha256`, `hmac-sha256`), and the `v=` tag
(`DigestVersion`) is independent of the keyring document's version. Salt and
hash use standard base64 without padding, as PHC specifies. `ParseDigest` is
strict and names the failed rule, and `Digest.String()` is the canonical
encoder. Iteration bounds are grammar bounds; the hashing implementation owns
the minimum work factor.

## Why

A stored digest outlives the algorithm and parameters that made it, so the
string must name them to be re-read after a change, and one runtime may hash
what another verifies. An open algorithm set makes a downgrade a parsing
detail.

## What would reopen it

An algorithm the closed set cannot name, which adds a vocabulary entry,
fixtures and both runtimes together.
