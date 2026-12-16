# Cost per request

`request-cpu.ts` measures what one request costs the server on the
framework's request path (application, database and runtime), on six routes
of its own subject and a mix of the six, compares it with
`request-cpu.baseline.json`, and holds the allocation budgets of
`request-cpu.budgets.baseline.json` (below):

| Scenario | Request | What it exercises |
| --- | --- | --- |
| probe | `GET /livez` | `platform()`'s liveness probe, a route of Bun's table, no database |
| health | `GET /health` | a compiled route answering a constant JSON value, no database |
| get | `GET /users/:id` | a validated path parameter and a point read |
| list | `GET /users?limit=20` | query validation, a 20-row read and a count |
| insert | `POST /users` | body validation and an insert |
| check | `POST /check` | body validation alone, answered without a database |
| mixed | the six in turn | every route over one connection pool, so each call site of the shared request path sees every route |

On demand (`--scenarios`), three more measure the answers a server gives at
a route's path without its handler's method, on the framework's
configurations only (not `plain`); a baseline holds none of them:

| Scenario | Request | Expected |
| --- | --- | --- |
| head | `HEAD /users/:id` | 200 where the server handles HEAD (`default`, `matched`), 404 otherwise |
| options | `OPTIONS /users/:id` | 204 with `Allow` where the server handles OPTIONS, 404 otherwise |
| wrong | `PUT /users/:id` | 405 with `Allow` |

On demand too, on every configuration, `plain` included, one more measures
the DI request scope; a baseline holds none of it:

| Scenario | Request | What it exercises |
| --- | --- | --- |
| inject | `GET /inject` | a handler that injects a singleton (`.inject()`), no database; no provider of the subject is request-scoped. `plain` answers the same JSON from a module-level object |

For each scenario it reports, per request:

- the server's CPU time (user and system);
- the bytes allocated;
- the eden and the full collections, per 100 000 requests;

and for each configuration, the live heap after a full collection: its bytes
and its objects.

## Subject

The bench owns the service it measures, under `subject/`: a `users` table,
its migration, three endpoints (`subject/users.ts`) that mirror the
`users` routes of the `typescript/samples/06-database` sample, and three
without a database, `health`, `check` and `inject` (a handler that injects
the `Greeting` singleton the application provides), all registered on
`api()` the way the generated route loader registers them, beside
`platform()`'s `/livez`. `subject/plain.ts` serves the same routes, with the
same successful answers (paths, statuses, JSON bodies), on `Bun.serve` and Bun's SQL client alone, its validation
written by hand: the floor, measured in the same run. Its errors differ: a
body or parameter it refuses answers 400 with `{"error": "Invalid input"}`,
where the framework answers its own error document, and it takes `limit=0`
as is where the framework takes the default; no measured request reaches
either path. Nothing in it imports the sample: a change to the
sample never moves the baseline, and a change to `subject/` is a change of
the measured subject, quoted as such.

## Configurations

`subject/serve.ts` serves the subject in the configurations `--configs`
names, `bare`, `matched` and `plain` by default, each set through documented options
only. CSRF tokens, CORS, rate limiting,
compression and telemetry stay off in every configuration:

| Configuration | Server |
| --- | --- |
| `bare` | `http({ secure: false, httpMethods: false, maxBodySizeBytes: 0, requestTimeoutMs: 0, contentNegotiation: false, traceResponse: false })`: no origin check, no security headers, no HEAD, OPTIONS or 405 handling, no body bound, no request deadline, no request ids at entry; no request log |
| `matched` | `http({ contentNegotiation: false, securityHeaders: { strictTransportSecurity: false } })`: the framework's secure defaults, six reference protections: the security headers (`X-Content-Type-Options: nosniff`, `Content-Security-Policy: frame-ancestors 'none'`, no HSTS on plain HTTP), the origin check (403 on a cross-site write), the 1 MiB body bound (413), the 30 s request deadline (408), HEAD, OPTIONS and 405 with `Allow`, and input validation (400); no request log |
| `off` | `bare` with `asyncContext: false`, and `sql({ requestAbort: false })`: everything the framework lets a user switch off |
| `default` | `http()` and `logger()` as shipped: secure defaults, content negotiation and the request log |
| `default-aa` | `default` again: `default` against it is the A/A band of an ablation |
| `nolog`, `no-headers`, `no-hsts`, `no-origin`, `no-methods`, `no-deadline`, `no-bound`, `no-negotiation`, `no-async`, `no-http2` | `default` with one option switched off (`ablation.ts`, below): what the option costs is `default` against it |
| `no-op` | `default` again, read as an ablation: the negative control of an ablation (below) |
| `plain` | `subject/plain.ts`: the same routes on `Bun.serve`, no framework module loaded, no protection: the floor of `bare` |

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

By default (`--routes generated`), each framework configuration serves the
routes generated for its shape, as a built application serves its build's
routes by default; `plain` serves its own handler in both modes, the same
floor (`http({ routes })`, see the HTTP server guide of
`@putnami/application`): before its servers start, the subject starts once,
writes the routes of its shape, as a build would, and exits. A server that
does not serve them (it logs `generated routes not served`) stops the run. The
printed host line names the routes the run served, and the baseline line the
routes its baseline served; `--write-baseline` records them as `routes` (a
baseline that names none served the compiled routes). The generated modules
are written to a temporary directory the run removes when it ends.
`--routes compiled` serves the compiled routes (`http({ routes: false })`).
`--write-budgets` serves the generated routes too, as a built application
does, and records them in the budgets file; `--check-budgets` serves the routes
its budgets were measured on (the compiled routes for budgets that name none);
with `--routes` naming other routes, it cannot compare, and exits 2.

### Two passes

- **The CPU pass** serves as shipped. Its windows give the CPU time, the
  collections and the live heap.
- **The allocation pass** serves with the collection timers off, Bun's
  (`BUN_GC_TIMER_DISABLE=1`) and JavaScriptCore's (below). Its windows give the bytes allocated. The
  timer starts a collection about once a second. When the server runs on one
  or two CPUs, as pinned, JavaScriptCore logs no `ca=` field, and such a
  collection logs no allocated bytes: with the timer on, the bytes counted
  miss 3 to 6 % on this host, a share that follows the host's throughput.
  With it off, an allocation starts every collection under load. The pass
  also turns off JavaScriptCore's own eden and full collection timers
  (`BUN_JSC_percentCPUPerMBForEdenTimer`, `BUN_JSC_percentCPUPerMBForFullTimer`
  and `BUN_JSC_collectionTimerMaxPercentCPU` set to 1e-9, which pushes their
  delay out of any window): on a host so busy that the pinned server serves
  few requests a second, those timers started up to 90 % of a window's
  collections, none of which logged its bytes, and the window could not be
  measured. With both off, no window of a run with two processes spinning on
  the server's CPU logged a collection without its bytes. Production runs with
  the timers on, so the CPU pass keeps them.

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
  collection that still logs no bytes, one no allocation started, is counted
  under the window's line: the window's bytes miss its cycle.
  The window fails when none of its collections logged bytes (the log is not
  one the bench reads), or when more than 5 % of them logged none, which
  would bias the bytes down. The count of collections that logged none is
  kept with the result, as `unlogged`.
- **Collections** are the eden and full collections the log names in the
  CPU pass's window, with Bun's timer on as in production. Their number per
  request follows the throughput: the timer adds about one a second, so a
  slower host or a busier one counts more per request. Beside the bytes, the
  run also prints the allocation pass's own collections per 100 000 requests
  (`alloc gc/100k`): the cadence its bytes were measured at.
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
| `--configs LIST` | configurations, comma-separated: `default`, `default-aa`, the ablated ones, `bare`, `matched`, `off`, `plain` (`bare,matched,plain`) |
| `--ablation` | the ablation of the defaults (below): its configurations, on `health`, `get`, `list` and `insert` unless `--scenarios` says otherwise |
| `--scenarios LIST` | scenarios, comma-separated: the seven above and the method scenarios `head`, `options`, `wrong`, and `inject` (the seven above) |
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
| `--check-budgets` | run the budget check (below) instead of the full bench |
| `--write-budgets` | run the budget measure and write the budgets from it |
| `--budgets PATH` | budgets to check or write (`request-cpu.budgets.baseline.json`) |
| `--cpu` | run the CPU mode (below) instead of the full bench |
| `--equal-cadence` | run the allocation pass at one collection cadence for every configuration, to compare bytes with plain (below); 60 s allocation windows by default and at least |

## CPU mode

The full bench reads CPU per request beside the bytes, and on a loaded host
its CPU moves by up to 18 % between runs (A/A band, below): too much to read a
gap of 5 %. `--cpu` measures CPU per request alone, at the precision of an
A/B:

```bash
~/.putnami/toolchains/bun/bun-1.4.5/bun-linux-x64/bun typescript/bench/request-cpu/request-cpu.ts --cpu
```

- **Its own CPUs.** Every server runs on the first CPU this process may run
  on, the bench's PostgreSQL cluster on the second, and the load on the
  others. With two CPUs the database shares the load's; with `--database-url`
  the database runs where its host puts it; with one CPU, without `taskset`
  or with `--no-pin`, nothing is pinned. The run says which, once, on stderr
  and under its table.
- **wrk.** When `wrk` is installed, it drives a scenario of one `GET` or
  `POST` route whose body does not change and whose answer is a 2xx on every
  measured server, with one thread per load CPU (at most 4): the bench's own
  load process, a Bun `fetch` loop, kept one pinned server about 70 % busy on
  `health` on the host below, wrk keeps it busy. wrk tells a 2xx or 3xx
  answer from any other, not one status from another. Otherwise (`insert`,
  `mixed`, the method scenarios, or no `wrk`), the bench's own load process
  drives every server of the scenario, with a warning: one scenario never
  mixes the two. wrk takes whole seconds, so `--cpu` refuses fractional
  `--seconds` and `--warmup`.
- **The A/A band of the run.** `plain` runs twice, `plain` and `plain-aa`:
  `plain-aa` against `plain`, round by round, is the noise of this host in
  this run.
- **A fresh server each round.** A server process keeps a CPU offset of its
  own for its whole life, drawn at its start: two processes of one
  configuration differ by up to 1 µs per request on `health`, round after
  round (below). Each round therefore stops every server and starts a new one
  of each name, in the round's order, and lets it serve every route for the
  warm-up before its first window: the offset is drawn again each round, and
  the median and interval of the rounds hold it.
- **Paired gaps.** Each round measures every server and scenario once, in an
  order rotated each round and reversed every other round. The gap of a
  server is its CPU per request over the mean of the two plain servers of the
  same round, so a load that moves between rounds moves both sides of it.
- **What it records.** Per window, user and system time from
  `/proc/<pid>/stat`, the requests answered, the share of the wall time the
  server was busy, and the steal of the server's CPU from `/proc/stat`; per
  round, the load averages before and after and the steal. The servers run
  as in production, without the collection log the full bench reads.

Defaults: `health` and `get`, 9 rounds, 10 s measured after 3 s of warm-up,
64 connections, the generated routes; `--scenarios`, `--rounds`,
`--seconds`, `--warmup`, `--connections`, `--configs`, `--routes` and
`--database-url` change them, and `--json` prints every window, every round
and the rows. It reads no baseline and writes none: `--write-baseline`, the
budget flags and the regression limits are refused. Inserted rows are deleted
and the table vacuumed after each window that inserts, as in the full bench.

It prints, per server and scenario, the median CPU per request, its
quartiles, the median user and system time, how busy the server was, and the
gap to plain as its median, the median's interval (the notch, ± 1.58 × IQR
/ √n, which covered the median about 80 % of the time at 9 rounds and 89 % at
36 in a simulation; two notches that do not overlap differ at about 95 %) and
its quartiles; `--cpu` takes 3 rounds or more. Then, per scenario, the A/A band: the median gap of
`plain-aa` against `plain` plus its interval, what two servers that differ by
nothing but noise show in this run. A gap is read when its median lies
outside the band and its interval does not contain 0; otherwise it cannot
be told from noise on this host. The quartiles of single rounds stay as wide
whatever the rounds; the intervals, and so the band, narrow as 1/√n: four
times the rounds halve them.

A run of the request path of main at `e7596047`, with one server of each configuration for the whole run (before each round started fresh servers), on a 4-vCPU Intel Xeon @
2.10 GHz host, Bun 1.4.5, PostgreSQL 16, the defaults (9 rounds, generated
routes), server on CPU 0, database on CPU 1, wrk on CPUs 2 and 3, load1 2.7
to 4.1, steal at most 1.3 % a round:

| Server | Scenario | CPU µs per request, median (q1 to q3) | User µs | System µs | Gap to plain, median ± interval (q1 to q3) |
| --- | --- | --- | --- | --- | --- |
| bare | health | 10.99 (10.88 to 11.87) | 4.45 | 6.72 | +12.8 ± 4.0 % (+8.3 to +15.9 %) |
| matched | health | 11.62 (11.46 to 11.81) | 5.07 | 6.51 | +19.4 ± 4.1 % (+12.7 to +20.5 %) |
| plain | health | 9.90 (9.65 to 10.12) | 3.39 | 6.57 | |
| plain-aa | health | 9.69 (9.65 to 9.86) | 3.17 | 6.57 | −0.4 ± 1.9 % (−2.8 to +0.8 %), A/A |
| bare | get | 34.39 (33.80 to 35.51) | 18.88 | 15.10 | +15.1 ± 3.1 % (+11.8 to +17.7 %) |
| matched | get | 36.64 (36.21 to 38.38) | 21.58 | 15.70 | +23.1 ± 4.9 % (+17.6 to +26.9 %) |
| plain | get | 30.30 (29.63 to 32.00) | 14.56 | 15.84 | |
| plain-aa | get | 29.86 (29.58 to 30.09) | 14.65 | 15.26 | −2.3 ± 5.4 % (−8.6 to +1.7 %), A/A |

Every server was busy 98 to 99 % of each window. The A/A band was 2.3 % on
`health` and 7.7 % on `get`: every gap of `bare` and `matched` is read. The
gap is user time: system time differs from plain's by at most 0.75 µs, user
time by 1.1 and 1.7 µs on `health` (`bare`, `matched`) and 4.3 and 7.0 µs on
`get`. An earlier run of the
same method, from a script outside the bench, on main at `1d4069fb`, gave A/A
bands of 3.5 % on `health` and 7.8 % on `get` over 9 rounds: on this host, a
gap of 5 % reads on `health` at 9 rounds; on `get` it needs about four times
the rounds, or a quieter host.

## Ablation of the defaults

A service that changes nothing runs `http()` and `logger()` with their
defaults. `--ablation` measures what each default costs per request, and the
two totals around them:

```bash
# bytes allocated per request (and CPU, at the full bench's precision)
~/.putnami/toolchains/bun/bun-1.4.5/bun-linux-x64/bun typescript/bench/request-cpu/request-cpu.ts --ablation --rounds 5 --seconds 2 --warmup 2
# CPU per request, at A/B precision
~/.putnami/toolchains/bun/bun-1.4.5/bun-linux-x64/bun typescript/bench/request-cpu/request-cpu.ts --ablation --cpu --rounds 8 --seconds 8 --warmup 2
```

It runs `default`, each configuration of `ablation.ts` (`default` with one
option switched off through its documented value, and `no-op`, below),
`bare`, `plain`, and `default-aa`, a second `default`, every one in each
round, in the rotated order of its mode. `default-aa` sits halfway round from `default`, as far as
an ablated configuration on average, so the A/A band holds the drift within
a round that the other pairs see. After the usual table it prints, per
scenario and measure, what one server costs over another, paired round by
round, so a load that moves between rounds moves both sides:

- `default` over each ablated configuration: the cost of the option it
  switches off;
- `default` over `default-aa`: the A/A band. An option's cost is read when
  its median lies outside the band and its interval does not contain 0;
- `default` over `no-op`: the negative control. `no-op` is `default` under
  another name, read like an ablation: it must read within noise. On a
  scenario where it does not, no CPU cost of that run can be trusted; where
  it does, a CPU read smaller than its median difference is not one either;
- `default` over `bare`: what the defaults cost together, but
  `asyncContext` and `http2`, which `bare` keeps on. A total is read when
  its interval does not contain 0;
- `bare` over `plain`: the framework without its protections over plain Bun.

Each line gives the median difference, its interval (the notch of the CPU
mode) and quartiles, and the difference as a share of the second server.
`--json` carries them as `ablation`. It reads no baseline and writes none:
`--configs`, `--baseline`, `--write-baseline`, `--equal-cadence`, the budget
flags, the regression limits and the method scenarios (`plain` has no answer
of its own for them) are refused. An ablation run starts two servers for each
of its 15 configurations in the full bench, and one for each, with
`plain-aa`, in the CPU mode, started again each round, each with its own
connection pool: the bench's throwaway cluster accepts 500 connections. The
full bench keeps its servers for the whole run, so its CPU lines carry each
process's offset; read CPU from the CPU mode.

**Why each round starts fresh servers.** The CPU mode used to start each
server once and keep it for every round. `default` then read 0.4 to 1.3 µs
over nearly every server on `health`, its A/A twin included, on a route
answered from a response built at start. Two runs of the CPU ablation on
`health` alone, 8 rounds of 8 s each, on a 4-vCPU Intel Xeon @ 2.30 GHz host,
tell the candidates apart:

- `default` still started first, seeded the table and opened the first two
  rounds. In the first run it read 0.3 to 0.8 µs over most ablations again,
  but `default-aa` read as high (`default` over it: −0.12 ± 0.70 µs); in the
  second, it read within ±0.44 µs of every ablation and of `default-aa`
  (+0.10 ± 1.30 µs). Neither the start order nor the seeding makes it;
- in each run a few servers read high in nearly every round, by 0.4 to
  0.8 µs over the round's mean, and they were not the same servers from one
  run to the next: `no-methods` was high in 7 rounds of 8 in the first run and
  not in the second, `no-origin` in every round of the second and not in the
  first. Over the servers of the framework, the variance of the servers'
  means was 2.9 times what the noise of single windows explains in the first
  run (an F test at about 0.2 %): a per-process part of about 0.3 µs, so two
  processes of one configuration differ by up to 1 µs;
- the position of a window in its round showed no trend in either run.

A server process keeps a CPU offset of its own for its whole life, drawn at
its start, which the pairing by round cannot remove. Since a fresh server of
each name runs each round, that offset is drawn again each round and lands
in the interval of each pair, and `no-op` checks it: in a run of the full
ablation (8 rounds of 8 s, the same host, load1 3.7 to 8.4), `default` over
`no-op` read −0.16 ± 0.78 µs on `health`, −2.5 ± 2.7 on `get`, −13.7 ± 9.6
on `list` and +7.1 ± 11.7 on `insert`, all within the band (on `list`, outside
its own interval), and `default` over `default-aa` read −0.62 ± 1.02 µs on
`health`. A second run, on a newer
framework (load1 3.3 to 8.2), read `default` over `no-op` at +0.11 ± 0.77 µs
on `health`, −1.5 ± 2.0 on `get`, +3.7 ± 4.7 on `list` and −3.1 ± 4.8 on
`insert`, each interval holding 0. Its A/A pairs read `default` over
`default-aa` at −0.92 ± 1.93 µs on `health`, −5.3 ± 6.9 on `get`, −9.5 ± 12.4
on `list` and −6.3 ± 3.3 on `insert`, and `plain` over `plain-aa` at
−0.7 ± 1.8, −0.2 ± 3.7, +1.7 ± 8.1 and +3.9 ± 4.1: only the `default` twins
on `insert` read apart, so that run's `insert` CPU column is not resolved.
The variance of the servers' means on `health` was what the noise of single
windows explains (F 0.99). Under a load1 of up to twice the CPUs, the band
read ±2.8 µs on `health`, against ±1.0 µs in the run the table of
`http-server.md` first held.

Bytes compare configurations of the framework at the default cadence: the
live heaps of the ablated configurations differ from `default`'s by at most
0.2 MiB, so they collect at one cadence. `bare` over `plain` in bytes is read
at the default cadence too: at an equal cadence (below), the gap is smaller.
The application package's HTTP server guide gives the table of a run.

## What the HTTP path still costs

The HTTP path is what a request costs the framework before and after its
handler: Bun's route table, the generated route, its context, the async
context, the protections of `matched` and the answer. Costs below are
measured in process, the generated route's function called in a loop on
requests built beforehand (no socket), on a 4-vCPU Intel Xeon @ 2.10 GHz
host, Bun 1.4.5, medians of 7 to 9 runs: they move by about ±200 ns from
one run to the next, so a cut under that is shown by a microbenchmark of its
own. Before 0.7 (main at `c18d480e`) and after:

| Shape | `bare` | `matched` | Cut |
| --- | --- | --- | --- |
| probe (`/livez`) | 741 -> 285 ns | 1 149 -> 339 ns | `platform()` marks the handler as answering one JSON value: the route answers from the `Response` built at start, as `health` does |
| inject | 1 212 -> 775 ns | 1 433 -> 1 068 ns | the `.inject()` map is read once, when the handler is built; the wrapper adds no promise of its own; a singleton's resolution copies no resolution chain per container hop (29 -> 15 ns, microbenchmark) |
| wrong (`PUT /users/:id`) | | 3.7 -> 0.9 µs | the 405 is answered from Bun's table when the origin guard lets the request through from its headers alone; any other request keeps the pipeline |
| head (`HEAD /users/:id`) | | CPU 43.9 -> 37.4 µs with its read | a HEAD Bun hands a generated GET route runs the route's compiled HEAD, not the whole pipeline |

Also cut: the security headers' `passes`, known at start from the route's
matched handlers, answers a constant; the async context storage is read once
per copy of the runtime, not looked up on `globalThis` per run.

What stays, with its cost and why it cannot go:

- **The route context**, about 23 fields written per request (29 with a
  deadline): the one framework object of a request, which every
  handler, form and query reads.
- **The async context**, `AsyncLocalStorage.run` and one `getStore()` in
  the continuation of an asynchronous handler: about 20 ns in a
  microbenchmark, more under a server. It is what `useContext()` and the
  database read; `http({ asyncContext: false })` switches it off.
- **One continuation after an asynchronous handler**: the handler resolves
  a value, not a `Response`, and the framework builds the `Response` once it
  resolves. Plain Bun's handler builds its own.
- **The request deadline** (`matched`): two clock reads per request, about
  35 ns each: `deadlineAt`, a public field on the wall clock that a copy of
  the context keeps (the spec `generated-routes#route-context` holds its
  shape), and the arrival on the monotonic clock the deadline queue reads. An
  answer that waits takes one more promise, which the deadline settles with
  its 408 when the handler has not answered: a race needs a promise the
  framework settles.
- **Reading a header or the URL of a Bun request**: under a server, the
  first `req.headers.get()` costs about 440 ns (Bun builds every header on
  that read) and `req.url` about 330 ns. Content negotiation reads `Accept`,
  HSTS reads the scheme (`X-Forwarded-Proto` and the URL), the origin guard
  reads `Origin` and `Sec-Fetch-Site` of a write: each is the protection's
  own input. `matched` switches negotiation and HSTS off, so its `health` and
  probe read neither.
- **What `bare` reads of a request on `get` and `list`**: counted in process
  on the generated routes, `get` reads no header and not the URL; `list`
  reads `req.url` once, to parse its query, as plain Bun's `new URL(request.url)`
  does. No header is read on either (no `traceparent`, request id, `Origin`,
  `Accept`, `Content-Type` or `Host`): the context reads a header only when
  something asks for it.
- **`logger()`** reads the clock when a request enters: an error record
  written after a 5xx carries its duration, and which request fails is not
  known when it enters.
- **The answer**: `HttpResponse.json(...)` then its `Response` costs what
  `Response.json` with a frozen init costs (1.6 µs for the `insert` answer,
  microbenchmark): the serialization, `toISOString` of the entity's dates
  included, is the answer's own work.

An ablation of the defaults (`--ablation --cpu`, `health` and `get`, 3
rounds of 5 s, load1 1.6 to 6.3) read, on `health`: content negotiation
+2.31 ± 1.07 µs (its `Accept` read and the route it then runs), `default`
over `bare` +1.22 ± 0.61 µs, `bare` over `plain` +1.12 ± 0.37 µs; every
other default within the A/A band of ±2.11 µs. On `get` the band was
±6.09 µs: `default` over `bare` read +2.41 ± 1.82 µs and `bare` over `plain`
+2.80 ± 1.05 µs; no single default is read apart from noise at 3 rounds.

## Equal cadence

The bytes a request allocates, as the collection log counts them, depend on
how often the server collects. JavaScriptCore collects when the heap reaches
the larger of a minimum heap size and its live heap times a growth factor (2,
1.5 or 1.24 by heap size), so a server with more code loaded, a larger live
heap, collects less often. On `get`, Bun's SQL and HTTP path then counts more
bytes per request, about 340 to 480 bytes at the cadence of Putnami's live
heap, measured by loading Putnami's modules into plain Bun: bytes plain Bun would count too with as much code loaded.
Compared at the default cadence, plain looks lighter than it is.

`--equal-cadence` sets the growth factors to 1 and every minimum heap size to
64 MiB (`EQUAL_CADENCE_ENV`) in the allocation pass of every configuration,
plain included: each collects after about 60 MB allocated, whatever its live
heap. A growth factor alone does not equalize the cadence. On the request
path of main at `e7596047`, the allocation pass collected, per 100 000
requests (3 rounds; the last row 2):

| Allocation pass | plain `get` | plain `health` | bare `get` | bare `health` | MB allocated between collections, plain / bare `get` |
| --- | ---: | ---: | ---: | ---: | --- |
| default | 422 | 150 | 78 | 21 | 0.7 / 5.7 |
| growth factors 8 | 70 | 23 | 13 | 3.5 | 5.0 / 35 |
| 64 MiB, factors 1 | 5.8 | 1.6 | 7.7 | 2.1 | 66 / 61 |

At about 60 MB a cycle, a 5 s window holds 6 to 10 collections and carries
about one cycle of error: over 5 rounds of 5 s, `get` spread 17 % on bare and
22 % on plain (highest over lowest). So `--equal-cadence` measures the allocation pass over 60 s
windows or more (`--alloc-seconds`, 60 by default).

On the request path of main at `295874b1` (committed tree `84b59245`), a
4-vCPU Intel Xeon @ 2.10 GHz host, Bun 1.4.5, PostgreSQL 16, allocation pass
`pinned-1-cpu-equal-cadence`, 5 rounds of 60 s windows, load1 2.5 to 3.2, no
collection without its bytes:

| Configuration | `health` bytes | over plain | `get` bytes | over plain | collections per 100k, `health` / `get` | spread over the rounds, `health` / `get` |
| --- | ---: | ---: | ---: | ---: | --- | --- |
| plain | 1 049 | | 3 636 | | 1.6 / 5.5 | 1.5 % / 1.3 % |
| off | 1 205 | +156 (+15 %) | 4 538 | +902 (+25 %) | 1.9 / 7.3 | 1.3 % / 1.4 % |
| bare | 1 283 | +234 (+22 %) | 4 561 | +925 (+25 %) | 2.1 / 7.3 | 1.2 % / 0.9 % |
| matched | 1 602 | +553 (+53 %) | 5 032 | +1 396 (+38 %) | 2.6 / 8.1 | 0.8 % / 0.9 % |

The spread is the highest over the lowest of the 5 rounds: every shape
repeats within 1.5 %, so a gap of about 2 % reads. Each configuration
collects after about 60 MB allocated (bytes per request × 100 000 over
collections per 100 000: 61 to 66 MB). Against the default cadence, plain
`get` counts about 600 bytes more and bare about 100: at an equal cadence,
the gap of bare to plain on `get` is about 925 bytes, not about 1 420.

The bytes of an equal-cadence run are other bytes: its allocation mode ends
in `-equal-cadence`, and the bench never compares them with the baseline. The
allocation budgets and the baseline stay at the default cadence: they gate
the framework against itself, where bytes repeat within 2 % over 5 s
windows, and `--equal-cadence` refuses `--write-baseline`, the budget runs and
the bytes regression limit.

## What a database read still costs

A profile of `bare` on `get` and `list` (`bun --cpu-prof` on the pinned
server under wrk, main at `c18d480e`), split by what the stack does, against
`plain`'s profile: on `get` the database path took about 3.8 µs more than
plain's driver call, the rest of the request path 1.2 µs more, validation 0.4
µs more. On `list`, 8.1 µs more on the database path, of which about 3.8 µs
reading the 20 rows (plain hands the driver's rows out as they are). The
sizes below are in-process microbenchmarks on one pinned CPU of the host of
the CPU mode, Bun 1.4.5.

Cut by this change:

- **Row reading of a compiled find.** A compiled find selects the schema's
  columns under their properties; its rows are now read in place by one
  function per table, built once, that reads each column under its own name,
  with no column list read from each result's first row. 20 rows: about
  1.75 µs to 0.8 µs; one row: about 160 ns to 75 ns. A row it does not read
  in place is read as before (`test/entity-helper-selected-rows.test.ts`).
- **Configuration of a fresh Repository.** A Repository built per request
  resolved its datasource's configuration twice for its two tunings; once now
  (about 12 to 21 ns a resolution).
- **Pool lease.** The most recently released member is taken with `pop`, not
  `splice`, and a release with no waiter does not `shift` an empty queue.

What stays, per query, with its reason:

| Cost | Size | Why it stays |
| --- | --- | --- |
| Datasource resolution (`openClient`, through `effectiveConfig`) | 23 to 36 ns, of which 2 `process.env` reads, 9 ns | A query follows a change of `DATABASE_URL` or `DATABASE_BINDINGS`: the documented test flow sets `DATABASE_URL` in test files, and `provision()` writes `DATABASE_BINDINGS` at runtime; a cache would query the old database (`test/database-url.test.ts`, "follows DATABASE_URL when it changes") |
| Clock read at the start | 44 ns | The failure record (`query failed`, its histogram) carries the query's duration; a failure is not known in advance |
| Pool clock at the lease | 44 ns | The member's lifetime and the stall guard are checked against it |
| Pool clock at the release of a shared member | 44 ns | The stall guard reads when the last statement finished (requirement `operations-share-a-connection`, check `a-stalled-member-takes-no-joiner`) |
| The statement object, its 3 continuations and its answer promise | 55 to 95 ns, and 17 ns for the promise | The answer rejects at once on the request's abort, before the driver settles; the member goes back when the driver settles; flattening the classes measured no gain |
| The request context read | 10 ns | The abort hooks, the transaction and the logger of the request |
| Compiled statement lookup | 24 to 38 ns | The filter's keys and the `orderBy` pick the compiled template; a request may send any of them |
| The dropped DEBUG `query executed` record | 24 ns in all: logger 6, level check 6, dropped call 15 | The runtime counts every dropped record (`log.records{outcome=dropped}`) for telemetry; the level can change live |
| The count of `list` | one more statement | The handler asks for it after its find; it is compiled once and sent in the call's turn on a shared member, as a find is, as a template with no parameter (the extended protocol, as plain's) |

## Reading a result

CPU time depends on the machine and its load, so the bench's CPU is not part
of the gate (only the allocation budgets are, below), and its CPU baseline is a reference for its own host only: the
output says when the host differs. A change on the request path quotes its
CPU against `main` measured on one machine in the same session, with the CPU
mode: plain is in both runs, so the gap to plain, not the raw µs, carries
from one run to the other. Run it on `main`, then on the change, then on
`main` again, and quote each run's gap to plain with its interval, its A/A
band and the host load: the change moves CPU when its notch overlaps neither
`main` run's, that is when its gap differs from each by more than the sum of
the two intervals.

Bytes allocated per request depend on the code, Bun, the requests and the
allocation pass's mode: between runs of the same mode and Bun, they repeat
within the A/A band below, and a change quotes them against the baseline
directly. Both A/A runs ran under a load near 5 on one host; another load or
another host, in the same mode and with the same Bun, is not measured yet.

A run with `--max-regression-percent` or `--max-bytes-regression-percent`
exits 2 when it cannot compare: no baseline file, another version or shape,
a configuration the baseline lacks, a baseline measured on the other routes
(`--routes`: the committed baseline names none, so it served the compiled
routes), or, for bytes, another allocation mode or Bun. `--json` carries the
reason as `baselineError`, `routesRefused` or `bytesRefused`.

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
- These two runs, and the baseline above, turned only Bun's timer off in the
  allocation pass: JavaScriptCore's own timers started 10 and 12 collections
  that logged no bytes over the 30 windows of each run, at most 2 in a 5 s
  window of about 100 collections, under the 5 % a window tolerates. Each
  such collection misses part of a cycle, so those bytes read slightly low
  against the allocation pass that turns both timers off.

Its unit tests (the `/proc` parser, the collection log, the round order, the
medians, the comparison, the baseline's and the budgets' shapes) run with
`./putnamiw test --projects @putnami/typescript-request-cpu-bench`; one test,
`test/budgets.test.ts`, runs the budget check (below).

The A/A band above was measured when `health` named the `/livez` probe, now
`probe`. Three budget runs of one round each (below), one after the other on
the same host under load near 4, repeat within 1.9 % on every shape of `bare`
and `matched`; with the gate's own runs of the check, `matched check` spreads
2.1 % (3 569 to 3 645 bytes), at the edge of the band.

## Baseline

`request-cpu.baseline.json` is the subject on the request path of `main` at
`42900a78`, recorded from the committed tree `54751276`, on the host above
(4-vCPU Intel Xeon @ 2.10 GHz, Bun 1.4.5, PostgreSQL 16, highest load1 5.1),
3 rounds, allocation pass `pinned-1-cpu`. `plain` is the floor, measured in the
same run.

| Scenario | `bare` bytes | `bare` CPU µs | `matched` bytes | `matched` CPU µs | `plain` bytes | `plain` CPU µs |
| --- | --- | --- | --- | --- | --- | --- |
| probe | 2 305 | 11.1 | 2 898 | 12.0 | 998 | 8.0 |
| health | 1 383 | 8.7 | 1 506 | 9.9 | 995 | 8.1 |
| get | 5 213 | 39.9 | 5 570 | 41.1 | 3 068 | 32.1 |
| list | 20 642 | 114.9 | 24 664 | 119.7 | 11 417 | 90.2 |
| insert | 7 375 | 41.7 | 8 073 | 45.3 | 3 814 | 34.9 |
| check | 3 014 | 13.5 | 3 626 | 16.3 | 1 528 | 11.6 |
| mixed | 6 572 | 54.2 | 7 607 | 59.7 | 3 538 | 43.8 |

Refresh it when a measured change lands, with `--write-baseline`, from a
committed tree (the recorded commit then carries no `-dirty`), on the host it
names for CPU, and commit it with the change.

## Allocation budgets

`request-cpu.budgets.baseline.json` holds the bytes each request shape may
allocate per request, in `bare` and `matched`: `health`, `get` (a point read),
`list`, `insert` and `check` (a validated body). The requirement
`typescript/request-allocation-budgets#shapes-stay-within-budget`
(`putnami.features.json`, `specs/`) holds them: `test/budgets.test.ts` proves
it, so a gate where the check fails or does not run misses its proof. The
decision `decisions/request-allocation-budgets.json` records them, and its
check holds the digest of their values.

`--check-budgets` runs the allocation pass alone, on those two configurations
and five shapes: each server first serves every route through one warm-up,
then each shape is measured, 3 rounds with the order rotated, and each keeps
its median. With the collection timers off, every collection of a window
logs its bytes: no window of the committed runs had one that did not, and
neither did any window of a run with two processes spinning on the server's
CPU. Should a collection log none, it starts part-way through a cycle and
counts at half the average cycle of its window's others, and a window where
more than 5 % of the collections logged none is measured again, up to 3
times. Each run records every window's bytes, collections and the share u of
collections that logged none. It exits 1 when a shape allocates over its
budget, with a line that names the measured bytes and the budget:

```
matched get: 6290 B allocated per request, over its budget of 6163 B (+2.1 %)
```

and 2 when it cannot compare: no budgets file, or budgets measured in another
allocation mode or on another Bun. `test/budgets.test.ts` runs it in the gate,
on a database of its own that `provision()` makes, and drops after, from the
test binding `DATABASE_TEST_BINDINGS`, else the server `PUTNAMI_TEST_PG_URL`
names (the CI's), else the server `DATABASE_URL` names; with none, on a
throwaway cluster from local PostgreSQL binaries. The bench declares no
`infra/requirements.json`: a TypeScript build writes that file from what an
application's plugins declare, and removes one nothing declares. The budgets were measured with the server pinned to
the first CPU this process may run on (`Cpus_allowed_list`) and the load on
the others. A host that allows fewer than two CPUs, or has no `taskset`,
would measure other bytes (the allocation modes above differ by up to 4 %):
there the check does not run, says why on stderr, and the requirement goes
unproved, so its gate fails.

The test runs in every gate that impacts the bench: a change to the bench or
to any of the 23 projects of its transitive dependency closure, most of them
protocol modules, beside `@putnami/application`, `@putnami/database`,
`@putnami/migration` and `@putnami/runtime`, the framework packages its
subject serves from. It costs about 4.5 minutes, with the CPUs it pins busy.
`--check-budgets` and `--write-budgets` measure the generated routes the
subject writes for `bare` and `matched`, as the full bench does; a check
against budgets measured on other routes cannot compare, and exits 2.

`--write-budgets` measures 5 such runs (`--budget-runs`) and records each, the
host class, and per shape the highest of the runs as `measured`; each budget
is that value plus an 8 % band, rounded up: 3 % for one host's own repeats,
wider than the bytes' 2 % A/A band because under gate load the check's own
repeats spread 2.1 % on `matched check`, and 5 % across hosts, because the CI
runner (4 vCPUs) measured the shapes its check printed 1 to 4 % above the host
the budgets come from: `bare list` 21 539 bytes against 20 810, `bare check`
3 038 against 2 977, `matched health` 1 562 against 1 541. The gate still
fails a change that adds more than 8 % to a shape on the host the budgets come
from, and about 4 % on the CI runner.

Today's, on the generated routes. `matched` comes from the committed tree
`9e7b2667`, which gives every response its request ids and a `traceresponse`
header: 5 runs on a linux x64 host, 4 CPUs (Rosetta on Apple silicon,
`VirtualApple @ 2.50GHz`), Bun 1.4.5, allocation pass `pinned-1-cpu`. No
window had a collection that logged no bytes, and the spread of each shape over
the runs is at most 2.3 %. Its shapes measure 2 % under the CI runner's check
(`matched health` 1 159 against 1 184), as the host before did. `bare` turns
the request ids off, so it keeps its runs, measure and budget from `81860109`,
on a linux x64 host, 4 CPUs (Intel Xeon @ 2.10 GHz): the runs of `9e7b2667`
measure it at most at `bare health` 983 bytes and `bare check` 2 648. The
budgets before were `matched health` 1 046 and `matched check` 3 213.

The floor column is not a budget measure: it is `plain` in the full bench's
baseline above, uncorrected, measured at `42900a78`, at the default cadence;
bytes compared with plain Bun go through `--equal-cadence` (above). `plain probe` there is
`/livez` on `Bun.serve`, the same handler as `plain health`.

| Shape | `bare` measured | `bare` budget | `matched` measured | `matched` budget | `plain` floor |
| --- | --- | --- | --- | --- | --- |
| health | 965 | 1 043 | 1 176 | 1 271 | 995 |
| get | 4 284 | 4 627 | 4 948 | 5 344 | 3 068 |
| list | 14 863 | 16 053 | 15 401 | 16 634 | 11 417 |
| insert | 5 499 | 5 939 | 6 102 | 6 591 | 3 814 |
| check | 2 584 | 2 791 | 3 272 | 3 534 | 1 528 |

The budgets file records `budgetsDigest`, a digest of its budgets, and the
decision's check equals it: raising a budget changes the decision file, in the
same proposal, with its evidence.

A change that lowers the bytes of a shape rewrites the budgets with
`--write-budgets`, from a committed tree, and commits them with the change:
the budgets follow the code down. A change that raises them over a budget
fails the gate.

## What a write and a validation still cost

The body read, the input checks and the save path of `insert`, `check`, and
the validation share of `get` and `list`, as profiled on `bare` for 0.7, on the
4-vCPU host of the CPU mode, Bun 1.4.5.

Cut for 0.7:

- `Repository.save` sends its compiled statement in the turn of the call,
  as a find does, and reads the returned row into the entity in the
  continuation of the driver's result: no await for the connection and no
  async frame of its own. A save in a transaction, on a subclass that
  overrides `conn()`, or with a value that is a query of the client takes
  the connection path, as before, with the same errors and metrics.
- The validation of a saved entity runs one check compiled per sequence of
  the entity's keys, not one check and one object per field: 0.20 to
  0.145 µs per entity of the `users` table, in process.
- A query string that needs no decoding is read in place, not through
  `URLSearchParams` and `Object.fromEntries`: 0.73 to 0.27 µs for
  `limit=20`, in process; a name or value with `%` or `+`, and the name
  `__proto__`, still take `URLSearchParams`.
- The generic validator each compiled input check falls back to, and the
  check of a body read in one frame, are built once per endpoint, not per
  request.
- A `Content-Type` of exactly `application/json` is compared as sent.

What stays, and why:

- **The content type of a JSON body is read.** A body is parsed as JSON
  only under a JSON content type: a cross-site form can send `text/plain`
  without a preflight, so a JSON endpoint must not read it. `plain` reads no
  header; the first header read of a request makes Bun build them all, about
  0.44 µs, which this read pays when nothing read a header before it. No
  type the route declares can replace it: the check is on what the client
  sent.
- **What `check` costs over `plain` is outside the body read.** On the real
  server, 7 interleaved rounds, medians in µs per request: `bare` 14.84,
  `bare` without its compiled body check 14.06, `bare` reading the body with
  `req.json()` alone 15.15, `bare` whose handler reads no body 11.38,
  `plain` 12.31 (quartiles about 1.5 µs apart). The compiled check costs
  0.040 µs in process, the hand check of `plain` 0.041; the async frame of
  the read against a `.then` chain, 0.80 and 0.79 µs. The rest is the route
  context, the async context and the answer, outside this section.
- **The body is read as text, then parsed.** `req.json()` would parse in
  one call, but a failed read and a malformed body would then look alike:
  only the malformed body is the caller's fault, which answers 400, and an
  empty or blank body reads as no body.
- **A save validates its entity again.** The endpoint's schema and the
  table's are two contracts: a repository is called from jobs, consumers
  and other services as well as from a validated handler, so it checks the
  `Uuid` and `Email` constraints of what it writes (the 0.145 µs above,
  most of it the two patterns).
- **Each validated input is a new object.** The handler reads the checked
  value, with its defaults applied and its strings coerced, never the raw
  input the client sent.
- **`ctx.body` and `ctx.queryParams` are functions built per request.** They
  are public accessors a handler may take off the context and call on their
  own, so each must hold its request; a shared method would need its
  `this`.
- **The answer of `insert`.** `HttpResponse.json` measured at the cost of
  `Response.json`: the answer is inherent, measured with the request path.
- **The database share outside `save`.** The datasource resolution, the
  disabled debug log and the clock reads of each statement are named with
  their reasons with the database reads.
- **The query reads `req.url`.** The query string is part of the URL Bun
  builds on the first read; `plain` reads it too.
