# ADR 0008 — A client that leaves is swept before it is listened to

- **Status**: accepted; decision 4 amended by
  [ADR 0010](0010-the-check-before-a-statement-does-not-build-the-request-signal.md)
- **Scope**: `@putnami/database` (`typescript/framework/database`) and the
  request abort hooks of `@putnami/application`
  (`src/http/http.plugin.ts`, `src/http/client-sweep.ts`); amends decision 5
  of [ADR 0001](0001-the-request-is-the-transaction-boundary.md).
  `@putnami/application`'s
  [ADR 0009](../../../application/doc/adr/0009-a-request-listens-to-its-client-once-it-outlives-the-client-sweep.md)
  points here.

## Context

A statement bound to an HTTP request is cancelled when the request ends:
at its `requestTimeoutMs`, or when its client leaves. The statement reaches
the request through its abort hooks (`REQUEST_ABORT_HOOKS`), and the request
listened to its client by adding one `abort` listener to Bun's `req.signal`
for its first statement.

That listener is the cost. The CPU measurements of this record share one
method and one host. Two services run side by side against the same PostgreSQL and
are loaded at the same time, each by its own wrk 4.1.0 (32 connections, one
thread), so both see the same host conditions. A round warms up for 5 s and
measures for 20 s. A service's CPU per request is its user and system CPU
time over that window divided by the requests wrk completed, and a round's
paired difference is the second service's CPU per request minus the
first's. The host is a Firecracker VM with 4 vCPUs (Intel Xeon, 2.30 GHz),
running Bun 1.4.5 and PostgreSQL 16.15 on the same VM. Two copies of the
same tree measured this way differed by −0.58 to +0.58 µs over 4 rounds.

The rows below run no code of this repository, so no commit applies: they
are Elysia 1.4.32 copies of the tasks API of the `06-database` sample
(`GET /tasks/<id>`, the same Bun.SQL statement) that differ only in what
they do with `request.signal`. Each row is 6 rounds, measured on 2026-11-28
and 2026-11-29:

| Second service, against the first | paired difference: median, mean (min..max) |
|---|---|
| reads `request.signal.aborted`, against no use of the signal | +0.08 µs, +0.15 (−0.34..+0.85) |
| adds one `abort` listener, against no use of the signal | +2.61 µs, +2.66 (+2.09..+3.50) |
| adds the listener and removes it before the response, against adding it | +0.29 µs, +0.49 (−0.05..+1.43) |

Removing the listener before the response saved nothing: adding it is the
cost. Under that load a request is in flight for about 1.7 ms (32
connections over about 19 000 requests a second for each service), its
point read and the wait for a pooled connection included, so nearly every
request paid for a listener that never fired.

Bun sets `req.signal.aborted` when the client disconnects whether or not a
listener was ever added, and whether or not the signal was read before: a
`Bun.serve` handler whose client closed its socket 20 ms in saw `aborted`
turn true 22 ms in by polling alone, and a handler that first read
`req.signal` after the disconnect saw it aborted too.

## Decision

1. **One sweep for the process.** A request that holds abort listeners and
   does not listen to its client yet is an entry of one shared sweep
   (`clientSweep`). Every 5 ms the sweep reads `req.signal.aborted` of each
   entry; a client that left has its request call every listener it holds,
   as the `abort` event did.
2. **A held request listens.** An entry still held at its second tick (it
   was added before the previous tick, so it held its listeners for one to
   two intervals) leaves the sweep and adds the one `abort` listener to
   `req.signal`, which serves every later statement of the request. A long
   statement keeps an immediate cancellation; a statement that ends before
   that never pays for the listener.
3. **Idle is free.** The timer runs only while the sweep holds an entry and
   never keeps the process alive. An entry is the request itself, a node of
   an intrusive list: adding and removing it is O(1) and allocates nothing.
   A request leaves the sweep when it gives back its last listener, when its
   listeners are called, and when it starts listening. A listener the sweep
   calls may remove or add other entries: every entry due on a tick is
   still read on it, and the one timer is armed again whatever the tick's
   listeners do or throw.
4. **The bound.** While a request is on the sweep, a client that leaves is
   seen at the next tick: within one interval, 5 ms, and later while the
   event loop is saturated, because a tick waits for the callbacks queued
   ahead of it. The request leaves the sweep at its second tick, once it
   held its listeners for one to two intervals (5 to 10 ms, longer under
   the same saturation); a client that leaves after that is seen at once.
   The timeout still calls the listeners at once, and a statement that
   starts after either end is still refused before anything is sent.
   `ctx.signal`, built on its first read, still follows `req.signal` at once.

The saturation is measured on the same host with Bun 1.4.5: a 5 ms timer
armed again at each tick, while eight callbacks of 1 ms of CPU each queued
themselves again with `setImmediate`, fired every 8.0 ms (median of 100
ticks in each of three runs; 99th percentile 8.1 to 10.2 ms, slowest 9.6
to 13.3 ms).

5 ms is the interval: under the bench's load, 58 of 251 359 requests held
a statement until their second tick (Consequences), so point reads almost
never reach the listener. A shorter interval (1 to 2 ms) would tighten the
bound. It was not measured, so it is neither chosen nor rejected here; a
change to `CLIENT_SWEEP_INTERVAL_MS` measures the listener count and the
CPU per request again, as the Consequences do.

## Rejected alternatives

- **Keep the listener, remove it before the response.** Measured in the
  Context: removing it saved nothing (+0.29 µs median, within the A/A
  band), while adding it costs +2.61 µs.
- **Poll per statement in `@putnami/database`.** The request timeout would
  then reach a statement only at the next tick; sweeping the request's client
  keeps the timeout immediate and needs no change to the statement path.

## Consequences

- The tasks API of the `06-database` sample, measured as in the Context,
  6 rounds each, branch minus main:

  | Route | branch | main | paired difference: median, mean (min..max) |
  |---|---|---|---|
  | `GET /tasks/<id>` | `19a380e00` | `d856c2b0a` | −1.74 µs, −1.75 (−2.77..−0.75) |
  | `GET /tasks/<id>` | `b14634670` | `819c8a9b5` | −1.21 µs, −1.40 (−3.04..−0.20) |
  | `GET /health` | `b14634670` | `819c8a9b5` | −0.28 µs, +0.05 (−0.83..+1.11) |

  In the run on `819c8a9b5`, the branch against the Elysia subject of the
  Context: `GET /tasks/<id>` +3.48 µs, +3.37 (+2.06..+4.37); `GET /health`
  −0.07 µs, +0.16 (−0.80..+2.08).
- Counted with a preload that counts every `abort` listener added to an
  `AbortSignal`, over one round of the same load (5 s of warm-up and 10 s
  measured): main at `d856c2b0a` added 242 567 listeners for 242 568
  requests; the branch at `19a380e00` added 58 for 251 359.
- A client that leaves while its request is on the sweep is seen up to one
  interval later than before, more while the event loop is saturated; the
  statement's result, if it answers within that time, is read and the
  request answers a client that is gone.
- A request served with `requestTimeoutMs: 0` has abort hooks too, with no
  deadline: its client alone ends it, through the same sweep. Before, it had
  none, and each of its statements added one listener to `req.signal`.
- Tests: `test/http/client-sweep.test.ts` and
  `test/http/request-abort-hooks.test.ts` in `@putnami/application`;
  `test/request-cancel.live.test.ts` here, against PostgreSQL, which counts
  the `abort` listeners of `req.signal` to tell which path cancelled the
  statement.
