# ADR 0009 — A request listens to its client once it outlives the client sweep

- **Status**: accepted; recorded in `@putnami/database`'s
  [ADR 0008](../../../database/doc/adr/0008-a-client-that-leaves-is-swept-before-it-is-listened-to.md)
- **Scope**: `@putnami/application` (`http/http.plugin.ts`,
  `http/client-sweep.ts`, `http/http-context.builder.ts`)

The request abort hooks (`REQUEST_ABORT_HOOKS`) carry the cancellation of
the statements of `@putnami/database`, so that package's ADR 0008 records
the decision, its measurements and its bound. In short: a request that
holds abort listeners is an entry of one shared sweep (`clientSweep`, every
`CLIENT_SWEEP_INTERVAL_MS`, 5 ms) that reads `req.signal.aborted`, and it
adds one `abort` listener to `req.signal` only at its second tick, once it
held its listeners for one to two intervals. While the request is on the
sweep, a client that leaves is seen within one interval, later while the
event loop is saturated; after that, at once. The request timeout and
`ctx.signal` still act at once.
