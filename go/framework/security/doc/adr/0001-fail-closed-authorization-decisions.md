# ADR 0001 — Identity resolution grants nothing, and authorization fails closed

## Decision

Resolvers validate credentials and populate `ctx.User`; they never grant
access. JWT and JWKS validation enforces the configured algorithm, expiration,
issuer and audience. Opaque token introspection is opt-in, bounded by a
deadline and a body size, caches only active results, and keys its cache by a
digest, never by the raw token.

Authorization runs after resolution. A request with no identity gets 401; an
identity that fails any declared role, scope, client or guard condition gets
403. Excluded paths are explicit prefixes. A plugin with no resolver rejects
every non-excluded path unless `AllowUnauthenticated` is set, even when an
earlier middleware populated a user.

Decision telemetry carries bounded reason codes and public subject
identifiers. Public JWKS, signing evidence, metrics and string renderings
exclude private JWK parameters, and secret verification uses versioned formats
and constant-time comparison.

## Why

Parsing a credential and deciding access answer different questions.
Conflating them blurs 401 and 403 for clients and monitoring, makes combined
API key, JWT and introspection checks order-dependent, and lets a missing
issuer publish protected routes. A raw token used as a cache key or a log
field turns caches and logs into credential stores.

## What would reopen it

A credential kind whose validation cannot be separated from the access it
grants, such as a capability token, or a need to serve an unconfigured plugin
openly, which would stay an explicit, reviewed option like
`AllowUnauthenticated`.
