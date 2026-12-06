# ADR 0006 — A server is secure by default

## Decision

`NewServerPlugin` installs two middlewares with no configuration, after every
middleware the application adds and before the route, so a refusal is logged,
traced and recovered like any other answer:

- the **security headers**: `X-Content-Type-Options: nosniff` on every
  answer, `Strict-Transport-Security` only over TLS,
  `Content-Security-Policy: frame-ancestors 'none'` on a JSON answer, and the
  document set (`Content-Security-Policy`, `X-Frame-Options: DENY`,
  `Referrer-Policy`, `Permissions-Policy`, `X-XSS-Protection: 0`) on any other.
  A header the answer already carries is kept.
- the **origin guard**: a request with any method but `GET`, `HEAD` and
  `OPTIONS` whose `Sec-Fetch-Site` is `cross-site`, or, without it, whose
  `Origin` host differs from the request `Host`, answers `403` with the code
  `forbidden`. A request with neither header passes.

The zero `ServerConfig` keeps both on; turning one off is explicit,
`OriginGuardOptions.Disabled` or `SecurityHeadersOptions.Disabled`. The guard
trusts only named origins: `TrustedOrigins`, an explicit `AllowOrigins` entry
of a `CORS` middleware ahead of it for the request's method, or an origin an
api endpoint's `Cors` names on its own route. A wildcard entry grants no trust.

## Why

A service built from the template accepted a cross-site `POST`, `PATCH` or
`DELETE`, the shape of a cross-site request forgery, and the TypeScript server
already refuses it. A protection that is opt-in, or a `Secure bool` whose zero
value means insecure, leaves every directly constructed server unprotected.
`CORS(CORSOptions{})` allows `*`, so trusting a wildcard would turn the guard
off for almost every application that uses CORS.

## What would reopen it

A browser mechanism that makes a cross-site state change impossible without
the server's cooperation, or a change of the defaults both runtimes share,
made in the TypeScript server at the same time.
