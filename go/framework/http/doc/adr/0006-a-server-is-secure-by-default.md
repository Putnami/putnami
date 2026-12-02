# ADR 0006 — A server is secure by default

- **Status**: accepted
- **Scope**: `go.putnami.dev/http` (`go/framework/http`)

## Context

The TypeScript server refuses a cross-origin state-changing request and adds
security headers to every answer unless the application turns them off. The
Go server did neither: `CORS()` was its only origin control, and
`SecurityHeaders()` was opt-in, without a `Content-Security-Policy`. A Go
service built from the `go-server` template accepted a cross-site `POST`,
`PATCH` or `DELETE`, the shape of a cross-site request forgery.

## Decision

`NewServerPlugin` installs two middlewares with no configuration, after every
middleware the application adds and before the route:

- the **security headers**: `X-Content-Type-Options: nosniff` on every
  answer, and `Strict-Transport-Security` on a request that arrived over TLS;
  `Content-Security-Policy: frame-ancestors 'none'` on a JSON answer; the
  document policy, `X-Frame-Options: DENY`, `Referrer-Policy`,
  `Permissions-Policy` and `X-XSS-Protection: 0` on any other. A JSON body is
  never rendered as a document, so it takes no document header unless an
  option sets one, as on the TypeScript server. A header the answer already
  carries is kept.
- the **origin guard**: a request with any method but `GET`, `HEAD` and
  `OPTIONS` whose
  `Sec-Fetch-Site` is `cross-site`, or, without it, whose `Origin` host differs
  from the request `Host`, answers `403` with the code `forbidden`. A request
  with neither header, such as a server-to-server call, passes.

Placed inside the application's middleware, the refusal is logged, traced and
recovered like any other answer, and it carries the security headers.

The zero `ServerConfig` keeps both on ([ADR 0002](0002-framework-owned-bounds.md)):
the opt-out is explicit, `OriginGuardOptions.Disabled` or
`SecurityHeadersOptions.Disabled`. Between on and off, the guard takes
`TrustedOrigins`, `RejectSameSite` and `ReportOnly`, and each header can be
replaced, or omitted with `"-"`.

The guard also trusts an origin that a `CORS` middleware ahead of it allowed
by an explicit `AllowOrigins` entry, and on its route an origin that an `api`
endpoint's `Cors` names, since the endpoint's own middleware runs after the
guard, so an application whose CORS setup already
names its front end keeps working. A wildcard entry grants no such trust: it
would turn the guard off for every application that calls `CORS` without
options.

## Rejected alternatives

- **One `Secure bool` master switch.** Its zero value would mean insecure, so
  every directly constructed `ServerConfig` would run unprotected.
- **Keep the document headers on JSON answers.** They protect nothing a
  browser renders, and they cost a JSON request what the HTML column of the
  measurement shows instead of the JSON column.
- **Install the guard outermost.** The logging and telemetry middlewares would
  not see the refused requests.
- **Trust every origin `CORS` allows, wildcard included.** `CORS(CORSOptions{})`
  allows `*`, so the guard would protect almost no application that uses CORS.
- **Keep the protections opt-in and document them.** The issue is the default:
  an unprotected service is what a new project gets.

## Consequences

- A browser front end on another origin that sends state-changing requests to
  a Go service gets `403` until the service lists it in `TrustedOrigins`, in an
  explicit `CORS` entry, or turns the guard off.
- A handler that writes to `Context.Writer` and returns a nil `*Response`
  answers with `X-Content-Type-Options` and, over TLS,
  `Strict-Transport-Security` only: the other headers depend on the response's
  media type, known once a `*Response` is returned. No framework route serves
  a document that way.
- An application middleware that answers without calling `next` answers
  before the guard, and a per-endpoint `.Use(http.CORS(...))` runs after it
  and grants no trust; `.Cors(...)` on an `api` endpoint does.
- The guard trusts an origin `CORS` names only for a method `CORS` allows.
- `SecurityHeaders()` keeps its contract: it sets the document headers on
  every answer before the chain runs, JSON included, and adds the
  Content-Security-Policy and, over TLS, Strict-Transport-Security. Calling it
  on top of the defaults sends no header twice: a header the answer carries
  is kept.
- net/http copies every response header on the wire, so each header costs
  allocations per request; see the measurement below.

## Measurement

Allocations per request, client and server together, that the defaults add
against the same server with both protections disabled, for a route behind
`RequestID()` answering JSON (`/tasks`) or HTML (`/page`):

| Transport | JSON | HTML |
|---|---|---|
| HTTP/1.1 | +4 | +13 |
| HTTP/1.1 over TLS | +6 | +20 |
| HTTP/2 over TLS | +7 | +27 |
| h2c | +6 | +21 |

Command: `PUTNAMI_HTTP_MEASURE=1 ./putnamiw test --projects go/framework/http --no-cache`,
which runs `TestSecureDefaultsAllocationsThroughRealTransports` and fails when
a figure moves. Commit: `179c9e3fe`, on base `7283fdcf`. Machine: 4 vCPU
Intel Xeon at 2.10 GHz, linux/amd64, go1.26.9.

The HTML column carries the whole document set, the set a JSON answer would
carry if it kept the document headers; the JSON column carries three headers
at most. A JSON API pays a few allocations for the protection, and the
document headers stay where a browser renders the body. The HTML column
measures the document set on an HTML answer; it stands in for the rejected
option, which puts the same headers on a JSON answer.
