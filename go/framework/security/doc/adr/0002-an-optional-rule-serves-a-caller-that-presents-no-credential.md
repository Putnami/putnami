# ADR 0002 — An optional rule serves a caller that presents no credential, and never downgrades one that does

## Decision

`security.Options{Optional: true}` in Go and `.secure({ optional: true })` in
TypeScript serve a request that presents no credential. Every other
requirement of the rule (roles, scopes, client, issuer, audience, principal
kind) applies to authenticated callers only. A custom Go rule opts in through
`phttp.SecurityOptionalAuthentication`.

A presented credential is never downgraded: a non-empty `Authorization` header
that resolves no identity gets 401, and an expired token is reported as such.
A header empty after trimming counts as absent.

The contract follows the rule. A first-party contract offers the anonymous
alternative, an empty `allOf`, only for an optional rule and only last; the
rule's scopes and roles merge into the credentialed alternatives only. The
plain OpenAPI operation adds the empty requirement `{}` beside its schemes. An
anonymous alternative on a rule that requires authentication, and a credential
alternative on a route with no rule, fail publication naming the route.

## Why

Some routes answer anonymous and authenticated callers alike, such as a
registry that serves a public package to anyone and a private one to a
credentialed caller. Generated clients choose the first alternative their
binding satisfies, and an empty `allOf` is always satisfied, so an anonymous
alternative placed first would mean no credential is ever presented. Serving
an unresolved credential anonymously would give an expired or forged token the
public answer and keep a service token from ever being refreshed.

## What would reopen it

A credential carried in another header that must also be refused when it
resolves no identity (today such a credential is served anonymously), or a
route that needs several anonymous tiers. The first extends the no-downgrade
rule rather than relaxing it.
