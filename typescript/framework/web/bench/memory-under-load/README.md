# Memory under load

What an application on `@putnami/web` holds in memory under load, part by
part, against React's own server rendering (the `react-floor` subject of the
`web` benchmark). It names the memory that the benchmark's
`memory_under_load` KPI reports over the other subjects. The record,
[memory-under-load.baseline.json](memory-under-load.baseline.json), holds the
raw rounds and what [attribute.ts](attribute.ts) computes from them; the
decision
[web-memory-under-load-is-kept](../../decisions/web-memory-under-load-is-kept.json)
keeps each part it names, the page cache's entries within their TTL and the
cuts the record marks kept; a test of `@putnami/web` recomputes the record
and checks that the decision states its figures, each beside its label.

Every resident mapping of the server falls in one part, so the parts always
sum to the memory they read. A set's residual compares two readings of one
window: the RSS sampled every 100 ms, and the mappings and heap read every
2 s. A set is `attributed` when that residual is within the spread of its
rounds.

Memory depends on the machine, so this bench gates nothing: no test, build or
CI run executes it.

## Run

With the Bun the workspace pins, which `./putnamiw` installs under
`~/.putnami/toolchains/bun/bun-<version>/<platform>/bun`; on Linux x64 with
Bun 1.4.5, `BUN=~/.putnami/toolchains/bun/bun-1.4.5/bun-linux-x64/bun`.

1. Build the benchmark's subject: `web/subjects/putnami-web/cache/web`
   (part B) or `render/web` (part A) of the public `Putnami/bench` repository
   at tag `2026-12-07-web` (beaaa038), unchanged.
   - On this workspace's sources: copy it into a project of this workspace,
     with `@putnami/web`, `@putnami/application` and `@putnami/runtime` as
     `workspace:*`, then `./putnamiw build --compile --projects <it>`.
   - As published (0.6.2): in the subject's own workspace, run its CLI, the
     `putnami` 0.6.2 its `putnami.lock.json` pins (sha256
     `bccd154db0a769000e5c51436885885c110230c5bae43c81adcd948f4f27c30f` for
     linux/amd64): `putnami install`, then `putnami build --compile --projects web`.

   Copy the executable and its `.gen/public` and `.gen/version.json` next to
   each other, as the image does.
2. Start the server alone on one CPU, with `BUN_OPTIONS` holding the heap
   preload and nothing else: a shell that exports `--smol` there changes the
   collector.

   ```bash
   BUN_OPTIONS=--preload=$PWD/bench/memory-under-load/heap-preload.ts HEAP_OUT=/tmp/putnami NODE_ENV=production PORT=8085 PROFILE=minimal taskset -c 0 ./web
   ```

   Start `react-floor` the same way, from its directory, with
   `$BUN server.tsx` and another `HEAP_OUT`.
3. Load it from other CPUs, from `typescript/framework/web`, with the
   `HEAP_OUT` of the server it loads, one fresh server per round, rounds
   alternated between the servers, one file per server. A page alone
   (`USERS=0` for part A):

   ```bash
   HEAP_OUT=/tmp/putnami taskset -c 2,3 $BUN bench/memory-under-load/load.ts http://127.0.0.1:8085/user/live <server pid> >> putnami.jsonl
   ```

   Part B's pages in the benchmark's order, the peak reset before each
   window and read as VmHWM, then 65 s idle:

   ```bash
   HEAP_OUT=/tmp/putnami taskset -c 2,3 $BUN bench/memory-under-load/sequence.ts http://127.0.0.1:8085 <server pid> 65 >> change.jsonl
   ```

   The KPI set runs the same sequence on servers started with `BUN_OPTIONS`
   unset (no preload: it changes what a server holds) and without
   `HEAP_OUT`. The client asks for `Accept-Encoding: identity`, as the
   benchmark's wrk sends no `Accept-Encoding`: the server sends its HTML
   uncompressed.
4. Put the rounds into the record and compute it. The record keeps its
   context (host, Bun, builds, cuts tried); without an option, the command
   recomputes the record from the rounds it holds:

   ```bash
   $BUN bench/memory-under-load/attribute.ts bench/memory-under-load/memory-under-load.baseline.json --kpi kpi-0.6.2.jsonl kpi-main.jsonl kpi-change.jsonl kpi-react-floor.jsonl --alone putnami.jsonl react-floor.jsonl --sequence 0.6.2.jsonl main.jsonl change.jsonl react-floor-sequence.jsonl --table table-putnami.jsonl table-react-floor.jsonl
   ```

   The record's `pageCache.release` and `cpuCheck` were run by hand.
   `release`: start a server with the preload, run `load.ts` on
   `/user/cached` with `MEASURE_S=8`, wait 70 s, send it `SIGUSR2` (a full
   collection, then `<HEAP_OUT>.stats.json`) and read VmRSS. `cpuCheck`: on
   servers without the preload, `load.ts` on `/user/cached` then on
   `/user/live`, 4 rounds alternated.

   `BUN_JSC_logGC=1` logs each collection and its pause.

## Last run

Bun 1.4.5, 4-vCPU Intel Xeon @ 2.10 GHz Linux container, server pinned to
one CPU, 64 connections, 5 s warm-up, 20 s window, 2026-12-10. RSS counts the
executable's resident pages, its bundle and Bun's native code among them,
which the benchmark's container memory likely does not count; the container
memory counts file pages the process writes, which RSS does not. Idle reads
about 50 to 59 MiB here against 14.2 MiB in the campaign, so absolute values
differ.

### In the benchmark's sequence

Part B's pages in order, 3 rounds alternated between the published
0.6.2, `main` at 7ee7bce5d, `main` with the sweep and react-floor, one fresh server per
round, without the heap preload. Peaks (VmHWM), medians, MiB, with the range of
`/user/live`:

| Page | 0.6.2 | `main` | with the sweep | react-floor |
| --- | --- | --- | --- | --- |
| idle | 48.8 | 56.1 | 56.1 | 48.9 |
| `/` | 67.0 | 75.1 | 75.4 | 55.2 |
| `/static` | 69.3 | 78.0 | 78.1 | 54.7 |
| `/isr` | 91.9 | 88.8 | 89.4 | 67.5 |
| `/tagged` | 79.5 | 84.4 | 84.6 | 57.6 |
| `/user/cached` | 130.0 | 133.7 | 135.1 | 79.3 |
| `/user/live` | 149.6 (149.4 to 152.6) | 151.5 (151.1 to 153.3) | 153.6 (151.9 to 153.9) | 93.9 (93.5 to 93.9) |
| 65 s after | 126.5 | 101.1 | 99.4 | 65.9 |

`memory_under_load` on `/user/live` goes from 149.6 MiB on 0.6.2 to
151.5 MiB on `main` and 153.6 MiB with the sweep (React alone
93.9); its CPU per request from 665.3 to 466.1 and
506.4 µs (React alone 372.9). The CPU of a `/user/cached` hit:
42.3 µs on `main`, 43.5 µs with the sweep. The CPU
of `/user/live` separates in these rounds (440.1 to 467.5 µs on `main`, 477.7
to 596.5 with the sweep); a targeted A/B does not: 4 rounds alternated,
`/user/cached` then `/user/live`, `main` 678.4 to 745.4 µs and the sweep
562.4 to 800.4, lower in 3 rounds of 4, and a `/user/cached` hit 43.4 to 47.5
against 43.3 to 48.8 µs (the record's `cpuCheck`): the sweep, one pass a second
of about 150 µs at 10,000 entries, costs no measurable CPU per request. A run in an
earlier container, 3 rounds, read 156.2 MiB on 0.6.2 and 150.5 MiB on `main`
at f0b9ca5b: the two runs disagree on 0.6.2 by 6.6 MiB, so servers compare only
within one run. 65 s
after the last page, RSS reads 101.1 MiB on `main` and 99.4 MiB with
the sweep: no collection runs while the server is idle, so the swept
entries return their memory at the next one.

The heap preload changes what a server holds, so the attribution runs
apart: the same sequence, 3 rounds, each server with the preload. Over
React alone, on `/user/live` at the end of the sequence, `main` with the sweep holds
60.4 MiB on average over the window (61.7 MiB at peak; spread 4.2):
the collected heap 30.9, strings and other cell memory outside it 6.1, other anonymous memory 8.3, the embedded bundle 5.8, the executable's read-only data 0.7, Bun's native code 6.4, JIT code 1.9, libraries and stack 0.0; residual 0.3 MiB. The page cache's strings fall in
the memory outside the heap, and the heap they widen in the collected heap.

The page cache of `/user/cached` holds 1,000 entries, one per user: each is
one 8-bit string of the page's 11,767 ASCII characters, about 12,190 bytes,
11.6 MiB in all, outside the collected heap; React alone stores 6.4 kB pages
without hydration data. The decision keeps these entries within their TTL:
the subject caches each user's page for 60 s, and the page hydrates with its
data. The collector sizes its heap from what it keeps alive, so the entries
also widen the heap while they live: over React alone, the collected heap is
30.9 MiB at the end of the sequence against 13.7 with `/user/live` alone, the
17.2 MiB between them mostly the earlier pages' data, inferred, not split. They live for
their TTL, 60 s here: before the sweep, an expired entry stayed until a
read of its key or the 10,000th entry, and the sweep releases them: once a
second, while some entry carries a TTL, a pass reads every entry, maxSize at
most (10,000 by default); a pass over 10,000 entries takes 150.4 µs, median
of 50 on one CPU, and up to 1.9 ms in the first passes, before the JIT (the
record's `pageCache.passUs`). A first version resumed each
pass from an iterator kept between passes; since every hit moves its key to
the end of the map, the live iterator kept the map's old tables alive, and the
peak of `/user/cached` rose by up to 9.5 MiB. In isolation, 2,000,000 moves
over 1,000 keys hold 225 MB with an iterator alive and 0.2 MB without. 70 s after the cache filled, a full collection leaves
a heap of 18.0 MB and 14.1 MB outside it on `main`, 5.5 MB and 1.9 MB with
the sweep, and RSS reads 95.8 to 96.9 against 76.7 MiB (2 rounds, in the
record's `pageCache.release`). In the benchmark's sequence the entries are
still within their TTL when `/user/live` reads its peak, so the sweep leaves
that peak as it is: 151.5 MiB on `main`, 153.6 MiB with the sweep,
within the range of their rounds.

Before the page cache kept per-user pages in memory only, it also wrote each per-user page to a disk layer,
copied an entry on each read, and the cache held 1,002 files, 16 MB, under
`.putnami/cache` (0.6.2 and f0b9ca5b): RSS does not count those file pages,
the benchmark's container memory does. On f0b9ca5b, 0.6.2 held 62.7 MiB over
React alone on `/user/live`; with those files, about 79 MiB, against the
72 MiB the campaign reports from the container's peak on its own host: an
estimate, not a measure, since VmHWM and the container's memory count
different pages.

### A page alone

4 rounds each, alternated, mean RSS over the window:

| Page | putnami-web peak | react-floor peak | gap, mean | spread | residual |
| --- | --- | --- | --- | --- | --- |
| B `/user/live`, with the sweep | 107.0 MiB | 72.9 MiB | 32.7 MiB | 2.6 | 0.0 |
| A `/table/1000`, `main` | 135.8 MiB | 117.4 MiB | 27.9 MiB | 4.0 | 0.3 |

Parts, MiB, B then A: the collected heap 13.7 and 12.6; strings and other cell memory outside it 1.3 and 2.1; other anonymous memory 5.3 and 5.0; the embedded bundle 5.6 and 5.1; the executable's read-only data 0.0 and -0.1; Bun's native code 5.3 and 1.4; JIT code 1.5 and 1.4; libraries and stack 0.0 and 0.1

The record marks `cutTried: false` on the parts no cut was tried on: other
anonymous memory, the executable's read-only data, Bun's native code, JIT code,
libraries and stack.

## Cuts tried

Same host, peak RSS on `/user/live` alone unless stated:

| Cut | Rounds | Saves | Outcome |
| --- | --- | --- | --- |
| the `api()` plugin | 2 | 1.4 MiB idle, 2.5 to 3.0 MiB at peak | kept: the subject's `/health` and `/publish` need it |
| every plugin but `http()` | 1 | 3.3 MiB idle; its peak was not measured | kept: what boots is what serves a request |
| the page's hydration data | 2 | 0 MiB with `/user/live` alone, nothing cached, and 10 % of the CPU per request; in the sequence each user's page caches it, about (12.2 - 6.4) kB x 1,000 = 5.5 MiB, not measured | kept: the page hydrates with it |
| the copy of a cache entry on each read, and the disk files of per-user pages | 1 | 0 MiB at peak, 15 % of the CPU of a `/user/cached` hit, 16 MB of files | landed: per-user cached pages stay in memory only, and a hit serves the frozen entry |
| modules the application never uses | 2 | 2 to 2.5 MiB at peak | kept: the same cut on `/table/1000` (507 to 335 modules) gave no p99 gain in [bench/fixed-rate](../fixed-rate/README.md); a bundle-size cut stays the owner's call |
| expired in-memory cache entries | 3 | after their TTL, see the sequence above; at peak in the sequence, nothing: the entries are within their TTL | landed: the sweep |

Modules the application never uses. The server bundle holds 518 modules,
gRPC, OAuth, session and migration among them, which the subject never
calls. Two causes keep them: the generated server application imports each
page with `import()`, so Bun wraps every module it reaches in a lazy
initializer and prunes none, and no `@putnami/*` package declares
`sideEffects`, so Bun keeps every module a barrel reaches and runs its top
level, such as `Config("oauth", ...)`, at start. Importing the pages
statically and declaring `"sideEffects": false` on `application`, `runtime`,
`utils`, `web` and `migration` (2 rounds) leaves 345 modules, cuts the heap
at rest from 4.54 MB to 4.25 to 4.36 MB, the peak by 2 to 2.5 MiB, and a full
collection's cycle from 17.8 to 17.1 ms. The same cut on part A's subject,
which bundles 507 modules where part B's bundles 518 (the render subject
against the cache subject), left 335 and gave no p99 gain in
[bench/fixed-rate](../fixed-rate/README.md). The decision keeps these
modules; a bundle-size cut stays the owner's call.

The embedded bundle, per compile variant, 3 rounds each: the bytes of the
executable's `.bun` section, its resident MiB under load, the peak, median
and range.

| Variant | Bytes | Resident | Peak |
| --- | --- | --- | --- |
| as built: bytecode, `NODE_ENV` read at run time | 7.10 MB | 5.9 MiB | 103.4 (101.6 to 103.7) MiB |
| no bytecode | 2.42 MB | 2.8 MiB | 105.0 (103.4 to 106.2) MiB |
| minified | 5.55 MB | 5.2 MiB | 103.6 (103.2 to 103.8) MiB |
| `NODE_ENV` inlined: no React development build | 5.67 MB | 5.3 MiB | 104.2 (101.3 to 104.4) MiB |
| inlined and minified | 4.55 MB | 4.6 MiB | 101.2 (101.1 to 102.8) MiB |
| inlined, no bytecode | 1.62 MB | 2.0 MiB | 103.3 (102.9 to 103.8) MiB |

React's development builds weigh 1.43 MB of the bundle and 0.6 MiB resident.
A variant saves up to 3.9 MiB of resident bundle, and no variant moves the
peak beyond the spread of its rounds (0.6 to 3.1 MiB). Inlining `NODE_ENV`
would also freeze the framework's own run-time reads of it, which the compile
keeps on purpose, so the bundle is kept as built.

## Findings

- **No leak.** On `/user/live` alone, after the load and a full collection,
  the heap keeps 6.9 MB (React alone 2.9 MB), and RSS falls from 101 to
  76 MiB. A heap snapshot under load holds 64 requests and their contexts,
  under 0.2 MB.
- **The heap grows with code, not with requests.** Its live part under load
  is 9.7 MB against 3.5 MB, mostly bytecode (3.6 MB against 1.4 MB) and the
  module record of the one-module bundle (2.5 MB). Rendering the page without
  its hydration data cut 10 % of the CPU per request and moved the memory by
  0 MiB.
- **Not the request rate.** With 1 connection (45 answers a second) the gap
  is already 28 MiB at peak and 17 MiB on average.
- **JIT.** Without FTL, both servers drop 8 to 10 MiB; without DFG, 16 to
  21 MiB. The optimizing tiers cost both alike.
- **Collections and latency.** On `/table/1000` at saturation, 2 rounds
  each, putnami-web collects 38 to 39 times a second, each pause 1.03 ms on
  average, at most 1.9 to 3.0 ms; React alone 61 to 63 times, 0.95 ms, at
  most 3.1 to 3.8 ms. A full collection's cycle, concurrent marking included,
  lasts 19 to 20 ms against 11 ms, at most 41 against 29. At a fixed rate,
  [bench/fixed-rate](../fixed-rate/README.md) finds that about half of the
  tail is a timing loop of the collector, whose collections promote the
  request in flight (a heap snapshot 5 ms after a response differs from one
  at rest by 16 KB), with a full collection every 115 requests against 257
  for React alone, and the other half in requests that met no collection.
  The memory attributed here is not shown to cause that tail; cutting the
  modules the server never runs gave it no gain.
