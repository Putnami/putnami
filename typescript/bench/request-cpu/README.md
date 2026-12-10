# Cost per request

`request-cpu.ts` measures what one request costs the server on the
framework's request path (application, database and runtime), on four routes
of its own subject and a mix of the four, and compares it with
`request-cpu.baseline.json`:

| Scenario | Request | What it exercises |
| --- | --- | --- |
| health | `GET /livez` | the HTTP pipeline alone, no database |
| get | `GET /users/:id` | a validated path parameter and a point read |
| list | `GET /users?limit=20` | query validation, a 20-row read and a count |
| insert | `POST /users` | body validation and an insert |
| mixed | the four in turn | every route over one connection pool, so each call site of the shared request path sees every route |

On demand (`--scenarios`), three more measure the answers a server gives at
a route's path without its handler's method; a baseline holds none of them:

| Scenario | Request | Expected |
| --- | --- | --- |
| head | `HEAD /users/:id` | 200 where the server handles HEAD (`default`, `matched`), 404 otherwise |
| options | `OPTIONS /users/:id` | 204 with `Allow` where the server handles OPTIONS, 404 otherwise |
| wrong | `PUT /users/:id` | 405 with `Allow` |

For each scenario it reports, per request:

- the server's CPU time (user and system);
- the bytes allocated;
- the eden and the full collections, per 100 000 requests;

and for each configuration, the live heap after a full collection: its bytes
and its objects.

## Subject

The bench owns the service it measures, under `subject/`: a `users` table,
its migration, and three endpoints (`subject/users.ts`) that mirror the
`users` routes of the `typescript/samples/06-database` sample, registered on
`api()` the way the generated route loader registers them, beside
`platform()`'s `/livez`. Nothing in it imports the sample: a change to the
sample never moves the baseline, and a change to `subject/` is a change of
the measured subject, quoted as such.

## Configurations

`subject/serve.ts` serves the subject in the configurations `--configs`
names, `bare` and `matched` by default, each set through documented options
only. CSRF tokens, CORS, rate limiting,
compression and telemetry stay off in every configuration:

| Configuration | Server |
| --- | --- |
| `bare` | `http({ secure: false, httpMethods: false, maxBodySizeBytes: 0, requestTimeoutMs: 0, contentNegotiation: false })`: no origin check, no security headers, no HEAD, OPTIONS or 405 handling, no body bound, no request deadline; no request log |
| `matched` | `http({ contentNegotiation: false, securityHeaders: { strictTransportSecurity: false } })`: the framework's secure defaults, six reference protections: the security headers (`X-Content-Type-Options: nosniff`, `Content-Security-Policy: frame-ancestors 'none'`, no HSTS on plain HTTP), the origin check (403 on a cross-site write), the 1 MiB body bound (413), the 30 s request deadline (408), HEAD, OPTIONS and 405 with `Allow`, and input validation (400); no request log |
| `off` | `bare` with `asyncContext: false`, and `sql({ requestAbort: false })`: everything the framework lets a user switch off |
| `default` | `http()` and `logger()` as shipped: secure defaults, content negotiation and the request log |

## Run

Run it with the Bun the workspace pins (`packageManager` in the root
`package.json`), which `./putnamiw` installs under
`~/.putnami/toolchains/bun/bun-<version>/<platform>/bun`; on Linux x64 with
Bun 1.4.5:

```bash
~/.putnami/toolchains/bun/bun-1.4.5/bun-linux-x64/bun typescript/bench/request-cpu/request-cpu.ts
```

The bench stops with the pinned version in its message when it runs on another Bun.

The command starts a throwaway PostgreSQL cluster, starts two servers per configuration with
`NODE_ENV=production`, one per pass (below), and seeds 20 users. With
`--database-url`, it uses that database instead, and deletes only the rows it
wrote, all under the `request-cpu.bench.example` email domain, and runs
`VACUUM ANALYZE users` on it after each insert and mixed window. Each round
drives every configuration and every scenario with 64 keep-alive connections
from a separate load process: 3 s of warm-up, then 10 s measured on the CPU
pass's server, then 3 s of warm-up and 5 s measured on the allocation pass's
server. Rounds rotate the configuration and the scenario order, and each
measure reports the median of its rounds. When the host has two CPUs or more
and `taskset`, the servers run on CPU 0 and the load on the others;
`--no-pin` leaves the CPU pass's server and the load unpinned, never the
allocation pass's. Rows the insert added are deleted and vacuumed after each
window, so the list and the next insert see the same table each round.

Each configuration keeps its two servers for the whole run: a scenario of one
route runs on a server that has already served every route in earlier
windows, as a long-running service does. Its call sites have seen every
route's shapes, so a single-route window measures the shared request path
after the mix has warmed it, not a server that only ever saw that route.

With `--routes generated`, each configuration serves the routes generated for
its shape (`http({ routes })`, see the HTTP server guide of
`@putnami/application`): before its servers start, the subject starts once,
writes the routes of its shape, as a build would, and exits. A server that
does not serve them (it logs `generated routes not served`) stops the run. The
printed host line names the routes the run served, and the baseline line the
routes its baseline served; `--write-baseline` records them as `routes` (a
baseline that names none served the compiled routes). The generated modules
are written to a temporary directory the run removes when it ends. Compare it
with a run of the compiled routes, the default, on the same host.

### Two passes

- **The CPU pass** serves as shipped. Its windows give the CPU time, the
  collections and the live heap.
- **The allocation pass** serves with Bun's collection timer off
  (`BUN_GC_TIMER_DISABLE=1`). Its windows give the bytes allocated. The
  timer starts a collection about once a second. When the server runs on one
  or two CPUs, as pinned, JavaScriptCore logs no `ca=` field, and such a
  collection logs no allocated bytes: with the timer on, the bytes counted
  miss 3 to 6 % on this host, a share that follows the host's throughput.
  With it off, an allocation starts every collection under load. Production
  runs with the timer on, so the CPU pass keeps it.

The bytes also depend on the CPUs the server sees: on the same host and Bun,
`/livez` allocates about 2 545 bytes pinned to one CPU, 2 592 unpinned with
the concurrent collector, and 2 643 unpinned without it, a spread of 4 %,
beyond the A/A band. So the allocation pass always runs pinned to one CPU when
the host has two CPUs or more and `taskset` (mode `pinned-1-cpu`), and
unpinned otherwise (`unpinned-<n>-cpus`). The baseline records the mode and
the Bun: the bench compares bytes only with a baseline of the same mode and
Bun, says why otherwise, and a `--max-bytes-regression-percent` run then
exits 2.

Around each measured window, after a 200 ms pause that lets the server finish
the window's requests and their collections:

- **CPU** is read from `/proc/<pid>/stat`, divided by the requests answered
  with the expected status; a scenario with any other answer stops the run.
- **Bytes allocated** come from JavaScriptCore's collection log
  (`BUN_JSC_logGC=1`, on the server's stderr): a collection started by an
  allocation logs the bytes allocated in its cycle, on its `ca=` field when
  it collects concurrently, or on the `Requesting GC because bytes allocated
  this cycle` line before it otherwise, as on one CPU. The sum over the
  window, divided by its requests, is the bytes allocated per request. A
  collection that still logs no bytes, which JavaScriptCore's own timers
  start, is counted under the window's line: the window's bytes miss its
  cycle.
  The window fails when none of its collections logged bytes (the log is not
  one the bench reads), or when more than 5 % of them logged none, which
  would bias the bytes down. The count of collections that logged none is
  kept with the result, as `unlogged`.
- **Collections** are the eden and full collections the log names in the
  CPU pass's window, with Bun's timer on as in production. Their number per
  request follows the throughput: the timer adds about one a second, so a
  slower host or a busier one counts more per request.
- **The live heap** is read at the end of each round of a configuration:
  `subject/heap-probe.ts`, preloaded into the server, runs a full collection
  on `SIGUSR2` and prints `bun:jsc`'s `heapStats()` size and object count.

The collection log was kept over an in-process counter: `bun:jsc` in Bun
1.4.5 offers snapshots of the heap (`heapStats()`, `memoryUsage()`) but no
cumulative count of the bytes allocated, and the log needs no change to the
served code. JavaScriptCore counts no objects allocated, only bytes:
per-request object counts are not available, and the bench reports the
objects the heap keeps alive after a full collection instead.

It prints one line per configuration and scenario: CPU, bytes, collections,
and the change of CPU and bytes against the baseline; then the live heap of
each configuration, the host, the commit and the highest one-minute load of
the run. The baseline file keeps the medians and what they were measured on
(commit, date, Bun, PostgreSQL, host, pinning, load, settings); the rounds
are summarized below, not committed.

| Flag | Meaning |
| --- | --- |
| `--configs LIST` | configurations, comma-separated: `default`, `bare`, `matched`, `off` (`bare,matched`) |
| `--scenarios LIST` | scenarios, comma-separated: the five above and the method scenarios `head`, `options`, `wrong` (the five above) |
| `--rounds N` | rounds over every configuration and scenario (3) |
| `--seconds S` | measured seconds of the CPU pass per scenario and round (10) |
| `--alloc-seconds S` | measured seconds of the allocation pass per scenario and round (5) |
| `--warmup S` | unmeasured seconds before each measure (3) |
| `--connections C` | keep-alive connections (64) |
| `--baseline PATH` | baseline to compare with (`request-cpu.baseline.json`) |
| `--write-baseline` | record this run as the baseline |
| `--max-regression-percent P` | exit 1 when a scenario costs more than P % CPU over the baseline |
| `--max-bytes-regression-percent P` | exit 1 when a scenario allocates more than P % over the baseline |
| `--json` | print the result as one JSON object |
| `--no-pin` | leave the CPU pass's server and the load unpinned; the allocation pass stays pinned |
| `--database-url URL` | use this database instead of a throwaway cluster |

## Reading a result

CPU time depends on the machine and its load, so this bench is not part of
the gate, and its CPU baseline is a reference for its own host only: the
output says when the host differs. A change on the request path quotes its
CPU against `main` measured on one machine in the same session: run the bench
on `main`, then on the change, alternate the two for at least three runs
each, and state the host load.

Bytes allocated per request depend on the code, Bun, the requests and the
allocation pass's mode: between runs of the same mode and Bun, they repeat
within the A/A band below, and a change quotes them against the baseline
directly. Both A/A runs ran under a load near 5 on one host; another load or
another host, in the same mode and with the same Bun, is not measured yet.

A run with `--max-regression-percent` or `--max-bytes-regression-percent`
exits 2 when it cannot compare: no baseline file, another version or shape,
a configuration the baseline lacks, or, for bytes, another allocation mode or
Bun. `--json` carries the reason as `baselineError` or `bytesRefused`.

## A/A band

Two runs of the bench, one after the other, from the committed tree
`40914e59` (the request path of `main` at `9df28365`), on a shared 4-vCPU
Intel Xeon @ 2.10 GHz Linux container, Bun 1.4.5, PostgreSQL 16.15, CPU pass
pinned, allocation pass `pinned-1-cpu`, 3 rounds each, highest load1 6.3 and
6.0. Each cell gives run A / run B and their gap, `|A − B|` over their mean:

| Configuration | Scenario | Bytes per request | CPU µs per request | Eden per 100k | Full per 100k |
| --- | --- | --- | --- | --- | --- |
| bare | health | 2 504 / 2 532 (1.1 %) | 13.5 / 15.9 (16.3 %) | 37.8 / 37.8 (0.0 %) | 9.2 / 9.3 (1.1 %) |
| bare | get | 5 488 / 5 501 (0.2 %) | 47.1 / 51.7 (9.3 %) | 95.1 / 93.1 (2.1 %) | 10.8 / 11.1 (2.7 %) |
| bare | list | 24 603 / 24 532 (0.3 %) | 137.5 / 144.4 (4.9 %) | 382 / 372.9 (2.4 %) | 49.8 / 51.1 (2.6 %) |
| bare | insert | 7 719 / 7 669 (0.6 %) | 54.7 / 60 (9.2 %) | 129.2 / 130.8 (1.2 %) | 12.6 / 13 (3.1 %) |
| bare | mixed | 10 072 / 10 194 (1.2 %) | 95.7 / 105.9 (10.1 %) | 166.6 / 165.3 (0.8 %) | 18.3 / 19.5 (6.3 %) |
| bare | live heap | 4.88 / 4.89 MiB (0.3 %), 36805 / 36969 objects | | | |
| matched | health | 3 284 / 3 284 (0.0 %) | 16.2 / 19.4 (18.0 %) | 49.6 / 49.5 (0.2 %) | 9.6 / 9.2 (4.3 %) |
| matched | get | 6 023 / 6 066 (0.7 %) | 47.6 / 54.6 (13.7 %) | 93.9 / 93.3 (0.6 %) | 9.8 / 10.5 (6.9 %) |
| matched | list | 24 928 / 24 841 (0.3 %) | 151.9 / 169.6 (11.0 %) | 345.3 / 342.9 (0.7 %) | 56.7 / 54.8 (3.4 %) |
| matched | insert | 8 378 / 8 397 (0.2 %) | 63.4 / 63.5 (0.2 %) | 131.6 / 130.5 (0.8 %) | 11.6 / 11.7 (0.9 %) |
| matched | mixed | 10 747 / 10 537 (2.0 %) | 93.8 / 99.4 (5.8 %) | 158.2 / 157.1 (0.7 %) | 17.9 / 16.7 (6.9 %) |
| matched | live heap | 5.14 / 5.18 MiB (0.9 %), 37343 / 37373 objects | | | |

- **Bytes allocated per request repeat within 2.0 %**: they can gate a
  change, and a difference over 3 % is a change of the code, Bun or the
  requests, in the same allocation mode.
- **CPU per request** moves by up to 18.0 % between two runs on this
  shared host under load 6: it decides only by A/B, rounds alternated, never
  against the baseline alone.
- **Eden collections** repeat within 2.4 %, **full collections** within
  6.9 %: a full collection follows the heap's growth, a few per window.
- **The live heap** repeats within 0.9 %.
- JavaScriptCore's own timers still started 10 and 12 collections that logged
  no bytes over the 30 windows of each run's allocation pass: at most 2 in a
  5 s window of about 100 collections, under the 5 % a window tolerates.

Its unit tests (the `/proc` parser, the collection log, the round order, the
medians, the comparison and the baseline's shape) run with
`./putnamiw test --projects @putnami/typescript-request-cpu-bench`; no test
runs the measure.

## Baseline

`request-cpu.baseline.json` is run A above: the subject on the request path
of `main` at `9df28365`, recorded from the committed tree `40914e59`, on
that host, `bare` and `matched`, allocation pass `pinned-1-cpu`.

| Scenario | `bare` bytes | `bare` CPU µs | `matched` bytes | `matched` CPU µs |
| --- | --- | --- | --- | --- |
| health | 2 504 | 13.5 | 3 284 | 16.2 |
| get | 5 488 | 47.1 | 6 023 | 47.6 |
| list | 24 603 | 137.5 | 24 928 | 151.9 |
| insert | 7 719 | 54.7 | 8 378 | 63.4 |
| mixed | 10 072 | 95.7 | 10 747 | 93.8 |

Refresh it when a measured change lands, with `--write-baseline`, from a
committed tree (the recorded commit then carries no `-dirty`), on the host it
names for CPU, and commit it with the change.
