# ADR 0010 — The check before a statement does not build the request's signal

- **Status**: accepted
- **Scope**: `@putnami/database` (`typescript/framework/database`) and the
  request abort hooks of `@putnami/application`
  (`src/http/client-sweep.ts`, `src/http/http.plugin.ts`); amends decision 4
  of [ADR 0008](0008-a-client-that-leaves-is-swept-before-it-is-listened-to.md).

## Context

Before a statement, `useTxConnection()`, `abortableQuery()` and the
repositories ask the request's abort hooks whether the request ended
(`aborted()`). The hooks read `req.signal.aborted` to answer. In Bun, the
first read of `req.signal` builds the request's `AbortSignal`; later reads
cost a few nanoseconds. Measured on a Mac M1 Pro with Bun 1.4.5, in a
`Bun.serve` handler, over 5 000 requests: the first read costs about 185 ns,
a later one 3 to 4 ns.

ADR 0008 made the sweep and the listener the only paths that follow the
client for a running statement. A request whose statements all end within
one sweep interval never needs the signal, yet the check before its first
statement built it.

## Decision

1. **`aborted()` reads the signal only once it is built.** The hooks keep a
   flag, set when the sweep reads the client (`clientLeft()`), when the
   request listens to its client (`follow()`), and when the request builds
   its own signal (`signal()`, a request with a deadline). Before that,
   `aborted()` tells only the timeout.
2. **The sweep still sees a client that left.** Bun sets `aborted` on a
   signal first read after the client left (ADR 0008, Context). So a
   statement that holds a listener sees a client that left before it within
   one sweep interval, as it sees one that leaves while it runs.

## Consequences

- A statement that starts after the request timed out is still refused
  before anything is sent. One that starts after its client left is refused
  only once the sweep or the listener saw the client leave. Before that:
  - a repository statement, or one run through `abortableQuery()`, is sent,
    then cancelled within one sweep interval, 5 ms, later while the event
    loop is saturated;
  - a statement with no listener, such as a `sql` template run through
    `useTxConnection()`, runs to the end, as it already did for a client
    that leaves while it runs.
- `ctx.signal` still follows the client at once. A request with no deadline
  that read `ctx.signal` built `req.signal`, but its hooks do not know it:
  their `aborted()` waits for the sweep, as above.
- The tasks API of the `06-database` sample on a Mac M1 Pro, native, Bun 1.4.5, wrk 2 threads and 64 connections, 15 s measured
  after 3 s of warm-up, PostgreSQL 17 in a local container. Metric:
  instructions retired per request, whole process (`proc_pid_rusage`), 4
  rounds, order flipped each round, branch minus main, with the same
  `@putnami/database` build on both sides:

  | Route | main | branch | paired difference: median, mean (min..max) |
  |---|---|---|---|
  | `GET /tasks/<id>` | 108.66 k | 108.47 k | −0.57 k, −0.41 (−0.99..+0.46) |
  | `GET /health` | 44.16 k | 44.19 k | +0.02 k, −0.08 (−0.49..+0.11) |

  CPU cycles per request on this host vary by ±2 k between rounds, so they
  are not used. `GET /health` runs no statement and reads no signal on
  either side.
- Tests: `test/http/request-abort-hooks.test.ts` in `@putnami/application`
  counts the reads of `req.signal` and checks that a client that left is
  seen through the sweep.
