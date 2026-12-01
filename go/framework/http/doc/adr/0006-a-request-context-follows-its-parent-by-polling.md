# ADR 0006 — A request context ends without a timer of its own and follows its parent by polling

- **Status**: accepted
- **Scope**: `go.putnami.dev/http` (`go/framework/http`)
- **Amends**: [ADR 0005](0005-a-request-pays-for-the-work-it-uses.md), the
  request deadline

## Context

ADR 0005 armed the request deadline on the first wait: `context.WithDeadline`
on the request's parent. Every request that queries a database waits on its
context, since pgx watches the context of each query with
`context.AfterFunc`, so every such request paid for a timer context, a runtime
timer, a cancel function, its registration in the parent's child map and a
done channel.

Measured in process (`BenchmarkRequestQueryRoute`, go1.26.9, 4 vCPUs, main
94b44e929), a route that watches its context once as a query does allocates
22 objects per request; the same route with no watch, 12. A request context
that follows its parent through `context.AfterFunc` costs more than that:
the parent registration, not the timer, is the cost (18 objects against 16
for `WithDeadline`, in a single-watch measurement of the request context alone).

## Decision

The request context is a framework type that owns its done channel and
implements `AfterFunc`. It starts no timer and registers nothing on its
parent.

- One sweeper per process, with one runtime timer, ends each request context
  something waits on (a `Done`, an `AfterFunc`, a derived context) at its
  deadline, and reads the parent of each every 50 ms: a context whose parent
  ended ends with the parent's error within one poll.
- A read of `Err` ends the context at once when its deadline passed or its
  parent ended. The server's cancel, once the handler returns, ends it with
  `context.Canceled` unless one of those ends came first.
- It answers nil for the context package's cancellation key, so
  `context.Cause` reads its `Err`, and a derived context or a
  `context.AfterFunc` registers through its `AfterFunc` method, without a
  goroutine.

## Rejected alternatives

- **Keep `context.WithDeadline` on the parent (ADR 0005).** 22 objects per
  request with one query watch, against 16.
- **`context.WithDeadline` over `context.WithoutCancel` of the parent.** Drops
  the parent registration only: 16 to 14 objects in the single-watch
  measurement, with the same polling of the parent.
- **An inner `context.WithCancel` the request context exposes as its
  cancellation state.** A query watch on a cancel context costs 2 objects
  instead of 5 through `AfterFunc` (`TestRequestContextAQueryWatchAllocatesNoTimer`),
  but a context derived from the request would end with `context.Canceled` at
  the deadline: a cancel function cannot end a context with
  `context.DeadlineExceeded`, and a stalled handler would answer 499 instead of
  5xx.
- **Learn of the parent's end at once.** Registering on the parent is the
  cost this decision removes; the parent's end is polled instead.

## Consequences

- A client that leaves ends its request context, and cancels the query it
  waits on, up to 50 ms later instead of at once. A request nothing waits on
  learns of it on its next `Err`.
- Over HTTP/2, the stream reset that follows the write timeout reaches a
  waiting handler within the same 50 ms; the request deadline, at nine tenths
  of the write timeout, still ends it first.
- A watch through `context.AfterFunc` allocates 5 objects on this context
  against 2 on a cancel context, so a request with several queries saves less:
  three watches allocate 22 objects per request instead of 26
  (`BenchmarkRequestTransactionRoute`).
- The ends ADR 0005 states hold: a context first observed at or past its
  deadline ends with `context.DeadlineExceeded` even when its parent ended,
  and one the server canceled before its deadline ends with
  `context.Canceled`.
