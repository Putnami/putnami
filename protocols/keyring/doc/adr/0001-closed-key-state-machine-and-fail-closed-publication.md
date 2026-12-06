# ADR 0001 — Key lifecycle is a closed state machine, and publication derives from state

## Decision

A signing key is `active` (signs and verifies), `retiring` (verifies during
rollover, signs nothing), `revoked` (withdrawn) or `expired`. The legal edges
are `active → retiring | expired | revoked`, `retiring → expired | revoked` and
`expired → revoked`; `revoked` is the only terminal state, and a same-state
edge is refused (`Transition`, `CanTransition`). `PublicJWKS` publishes only
`active` and `retiring` keys, and never a symmetric `oct` key. The public `JWK`
type has no private parameter fields (`d`, `p`, `q`, `dp`, `dq`, `qi`, `k`),
and `ParseJWKS` refuses a document that carries one.

## Why

Implicit lifecycles fail by publishing too much: a compromised key that is
merely not active stays in the JWKS, and every verifier keeps trusting it. A
key ever published as revoked is distrusted everywhere, so recovery is a new
key. A type that cannot carry private material, and a parser that refuses it,
enforce what a test would only remind.

## What would reopen it

A state from which a key must return to signing, such as a suspension, which is
modeled outside the keyring. Adding a field to `JWK` is a security review.
