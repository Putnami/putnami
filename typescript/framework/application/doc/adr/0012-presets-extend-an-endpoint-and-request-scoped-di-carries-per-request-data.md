# ADR 0012 — Presets extend an endpoint, and request-scoped DI carries per-request data

- **Status**: accepted
- **Scope**: `@putnami/application` (`api/route/`), `@putnami/runtime`
  (`inject/`)

## Context

Two needs come back in every API: several routes share the same endpoint
options (the same guard, the same injected services, the same rate limit),
and a handler needs typed data computed from its request (the tenant, the
feature set of the caller). Frameworks answer the second one in two ways:
middleware that writes members onto the request context, whose types the
handler then declares by hand or through a global augmentation, or
dependency injection scoped to the request.

`endpoint()` is a typed builder: each call keeps the types the earlier
calls declared, and `.inject()` types `ctx.deps` from its token map. The DI
container already resolves `scope: 'scoped'` providers once per request,
inside the request's context, where `useContext<HttpRequestContext>()`
reads the request. The framework itself types one member that a middleware
sets: `ctx.user`, the `Principal` its identity resolver (the `oAuth2()`
plugin's, or `authenticate()` with its strategies) puts there before
`.secure()` checks it.

## Options

1. **Middleware adds typed members to the request context.** Each member
   needs a type the handler cannot infer from its own route, a global
   augmentation that types it on every route whether its middleware runs
   or not, and an order between middleware.
2. **A preset for options, request-scoped DI for per-request data.** A
   preset is a function that returns a configured `endpoint()` builder: a
   route calls it and goes on with the builder, whose types the preset
   kept. Per-request data is a `scope: 'scoped'` provider whose factory
   reads the request; the handler names it in `.inject()` and reads it,
   typed, on `ctx.deps`.

## Decision

Option 2, as the decision file states it.

A preset is a function, never a shared builder value: the builder records
each call on itself, so a builder shared by two routes would carry the
options of both, even one whose definition it already produced.

The factory of a request-scoped provider is synchronous: the container
resolves an async factory only during `start()`, so an async one fails every
request that resolves it. Data that needs I/O is a synchronous provider whose
method loads it once and keeps the promise.

`ctx.user` stays the framework's one identity member, set by its identity
resolver; an application's own middleware adds no other. Pages that show a
middleware writing `ctx.user` by hand sketch an application without an
identity resolver, and point to it.

## Consequences

- A preset needs no framework API: it is a plain function, and composes
  with any other builder call.
- `.inject()` replaces the token map of an earlier `.inject()`: a preset
  that injects takes the route's own tokens as its argument.
- A per-request value is computed lazily, on its first resolution in a
  request (an `.inject()`, a dependent provider, a singleton's scope proxy),
  once per request, and is typed where it is declared. A factory that reads
  `useContext<HttpRequestContext>()` runs only inside an HTTP request.
- Middleware keeps its role on the response and the request flow (CORS,
  rate limits, caching, guards); it does not carry handler data.
