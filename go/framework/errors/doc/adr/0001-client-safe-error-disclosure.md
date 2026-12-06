# ADR 0001 — An error's meaning is inspectable, and only its category lets it reach a client

## Decision

An `Error` carries a stable code, a message, an optional cause, attributes, a
category and its retryability, and it wraps and inspects as an ordinary Go
error. Server-side loggers see the whole chain.

Only the `user` and `security` categories are client-safe: `MarshalJSON` and
`WriteHTTPError` expose their message and allowed details. Every other
category, and a missing one, gets the generic message "An internal error
occurred" and no attributes. The stack and the cause are never serialized.
Both serialization paths gate through one check, so marshaling an error
directly cannot bypass it.

## Why

Messages, attributes, stacks and causes hold query text, paths, credentials
and infrastructure names. Disclosure that depends on the author classifying an
error makes the safe path the default: an unclassified error leaks nothing.

## What would reopen it

A new client-safe category, which changes what clients see on the JSON and
HTTP paths together, or a cross-service error wire that must carry more than a
client may read; the error JSON is a client-facing serialization, not that
wire.
