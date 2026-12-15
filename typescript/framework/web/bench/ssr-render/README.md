# SSR render

In-process SSR **render-to-completion** cost of the real `pageRenderer`
(streaming SSR and hydration-data serialization): each iteration drains the
whole document body, with no network and no server. It makes render cost
measurable instead of relying on a qualitative "performance must not regress"
claim.

Render time depends on the machine, so this bench gates nothing: no test, build
or CI run executes it. A change on the render path quotes its numbers against
`main` measured on the same host in the same session, rounds alternated; the
ratios between rows are the stable signal, not the absolute numbers.

## Run

With the Bun the workspace pins (`packageManager` in the root `package.json`),
which `./putnamiw` installs under
`~/.putnami/toolchains/bun/bun-<version>/<platform>/bun`; on Linux x64 with
Bun 1.4.5:

```bash
cd typescript/framework/web
NODE_ENV=production ~/.putnami/toolchains/bun/bun-1.4.5/bun-linux-x64/bun run bench/ssr-render/bench.ts
```

Pin it to one CPU with `taskset -c 0` for an A/B. It prints one row per page:
operations per second, the average and the p99 of one render.

| Row | What it renders |
| --- | --- |
| minimal page | one route, a few elements |
| minimal page, six routes | the same page in a six-route tree |
| six routes, route stylesheets | the six-route page with the stylesheets an application that imports CSS registers |
| six routes, handler per request | the six-route page building the router's static handler per request, the behavior before the static handler cache, for comparison |
| 100-row table, 1000-row table | a table page, to show how cost grows with the document |

## Last reference result

`main` (105de5c2) against the per-request cuts (static router built once per
static handler, span IDs encoded with a byte table, one pull-based document
stream), `NODE_ENV=production`, one pinned CPU, rounds alternated, medians,
Bun 1.4.4, 4-vCPU Intel Xeon @ 2.10 GHz Linux container:

| Measure | main | change | delta |
| --- | --- | --- | --- |
| minimal page (8 rounds) | 145.6 µs | 124.8 µs | -14 % |
| minimal page, six routes (8 rounds) | 162.6 µs | 134.4 µs | -17 % |
| 100-row table (8 rounds) | 383.5 µs | 336.0 µs | -12 % |
| 1000-row table (8 rounds) | 2.26 ms | 2.07 ms | -8 % |
| six-route page, process CPU per render (10 rounds) | 124.7 µs | 107.2 µs | -14 % |
| `03-web` `/tasks/new` under load, server CPU per request (6 rounds) | 302 µs | 269 µs | -11 % |

Rounds on this host spread by about 15 to 20 %. What is left on the six-route
page: React Router 31 % of the process, most of it matching the request
(`matchRoutesImpl`, 16 %) and rendering its providers; React DOM 17 %; native
response and stream work 31 %.

## The router swap

`@putnami/web` on its own router against React Router 7.18.1 (`c45f88f9`),
`NODE_ENV=production`, one pinned CPU, five rounds alternated, medians, Bun
1.4.5, 4-vCPU Intel Xeon @ 2.10 GHz Linux container, 2026-12-09:

| Row | React Router | own router | delta |
| --- | --- | --- | --- |
| minimal page | 122.6 µs | 128.7 µs | +5 %, within the spread |
| minimal page, six routes | 131.0 µs | 105.0 µs | -20 % |
| six routes, route stylesheets | 110.1 µs | 94.1 µs | -15 % |
| six routes, handler per request | 282.3 µs | 154.3 µs | -45 % |
| 100-row table | 429.7 µs | 244.2 µs | -43 % |
| 1000-row table | 2.86 ms | 1.75 ms | -39 % |

Rounds on this host spread by about 15 to 30 %. The server keeps no React
Router build: its `node` condition loaded the development build, whose
warnings ran on every render, so the table rows gain the most. The router's
match-and-load on the six-route page takes 2.16 µs by the router bench (then
`bench/router-prototype`, now `bench/router-bounds`; bound 7 µs), against
7.96 µs for React Router's `query` in the same run.

## Rebuild of a tagged page

The `web` benchmark's rebuild CPU of part B `/tagged` (`web/SPEC.md`,
"Publication"): the service's CPU from `POST /publish` until it is idle,
less one cache hit. Measured on the bench's `putnami-web/cache` subject in
its `minimal` profile, bundled from this workspace's sources, against
`react-floor/cache`, each pinned to one CPU; 400 rounds of one publish and
one read per run, five runs alternated, medians, process CPU from `/proc`;
Bun 1.4.5, 4-vCPU Intel Xeon @ 2.10 GHz Linux container, 2026-12-09.

Every server and client ran with `BUN_OPTIONS` unset (`env -u
BUN_OPTIONS`): the shell of this container exports `BUN_OPTIONS=--smol`,
which shrinks the heap and runs the collector more often, and the bench's
Docker runs set no such option. Under `--smol` the same runs gave 5,425 µs
for this change against 4,175 µs for React alone, a 1,250 µs gap.

| Measure | main (`f0b9ca5b`) | this change | React alone |
| --- | --- | --- | --- |
| Rebuild CPU | 5,750 µs | 5,100 µs (paired −450 µs) | 3,700 µs |
| Cache hit of `/tagged` | 825 µs | 625 µs | 400 µs |

On this host this change costs 1,400 µs over React alone. The campaign
`2026-12-07-web-bun` measured 3,397 µs over React alone for `@putnami/web`
0.6.2 (6,215 against 2,818 µs), in a Docker container on its reference
machine, from the cgroup's CPU. Why React alone costs about 900 µs more
here is not known: the host, the container and the CPU counter all differ,
and none was measured apart. Rounds on this host spread by 10 to 15 %.

### Where the 1,400 µs go

Three measures split the gap, each against React alone on the same host:

1. **The framework's code**, 767 µs. A measurement build wraps each step of
   a rebuild in `globalThis.__step(label, fn)` and runs under
   `step-timers.preload.ts`, with the subject's 20 ms data wait removed:
   requests run one at a time, so a step's time on the main thread is its
   CPU. 1,000 rounds per run, three runs, medians. To rebuild it, apply
   `step-timers.patch` to the framework sources (`git apply
   typescript/framework/web/bench/ssr-render/step-timers.patch` from the
   workspace root, `git apply -R` after; at `5d1f7ff3`, before the route
   handler cut, the `render route handler` label wraps
   `createStaticHandler(localeTree, …)` instead and the other hunks apply as
   they are), build the subject against them, and
   in the subject replace the 20 ms `setTimeout` of `fetchRows` with
   `await null` and wrap the loop that builds its rows as
   `__step('data fetchRows', …)`. React alone runs the same preload, its
   `renderDocument` wrapped as `render react`. Every value is in µs per round:

   | Step | Putnami | React alone | Over | Outcome |
   | --- | --- | --- | --- | --- |
   | React's render of the page in the framework's tree (inferred split: its providers, layout and markers, and the collections it meets; see below) | 2,425 | 2,281 | +144 | Kept: `typescript/web-application-delivery#document-isolation`, `#island-hydration`; in order, with no outlined segment and no reveal script |
   | The subject's `fetchRows` | 209 | 192 | +18 | The subject's code, within the spread |
   | Router match and loader around the data | 53 | | +53 | Kept: `#ssr-response`, `#server-data-boundary` |
   | Route handler | 3 | | +3 | Cut from 45 µs (40–52, `5d1f7ff3`, same timers and condition): a static render reuses the application's handler |
   | Splice check | 10 (6–7 µs in `rebuild-steps.ts`) | | +10 | Cut from the splice of `main`, 211–254 µs on the same document in one process; kept as a guard: `#island-hydration` (zero-JavaScript page) |
   | Document around React: router state, head, wrap | 89 | | +89 | Kept: `#document-isolation`, `#static-loader-status` |
   | Cache lookup of a miss | 36 | | +36 | Kept: `typescript/cache-lifecycle#layered-storage` |
   | Cache write: disk JSON and write 201 and memory 18, started at once on the main thread; the per-layer timers overlap | 218 | | +218 | Kept: `#layered-storage`, `#disk-storage`. Cut: the copy of the page in memory, and the pool hop of the write |
   | Single flight, static handler, response | 27 | | +27 | Kept: `#single-flight`, `#static-route-middleware` |
   | ETag, MD5 of the document | 114 | | +114 | Kept: `etag: true` is documented as an MD5 ETag (`HttpCacheOptions.etag`, `doc/data-loading.md`) |
   | HTTP pipeline around the handler | 98 | 65 | +33 | Kept: `typescript/http-services#routing`, `#method-fallbacks` |
   | `revalidateTag`: tag registry, memory and disk eviction | 85 | | +85 | Kept: `revalidateTag` (`doc/rendering-modes.md`). Cut from 219 µs (209–238, `5d1f7ff3`, same timers and condition): an exact key is deleted directly, the file in one unlink |
   | `POST /publish` pipeline | 35 | 36 | −1 | |
   | Less one cache hit | −88 | −29 | −59 | |
   | **Total** | | | **767** | |

   Under `--smol`, the React render row was −97 µs: React alone's render
   took 2,779 µs and Putnami's 2,682. Without it, React alone's render drops
   by 498 µs and Putnami's by 257. Measured: React alone allocates two to
   four times as much per rebuild, and its collector's pauses per rebuild
   drop from 730–790 µs under `--smol` to 440–480 µs without it, Putnami's
   from 370–400 to 280–380 µs. Inferred, not measured apart: React alone's
   render met more of the collections `--smol` forces, so it lost more to
   them, and the row changed sign.

   The rows are rounded to the µs; the total sums the unrounded values.
   Rows read from one label give its value. The others, in label terms:
   router match and loader = `render query and loader` − `data fetchRows`;
   document = `isr render page` − `render react` − `render query and loader`
   − `render route handler` − `render splice check`; single flight, static
   handler and response = `static handler` − `cache get` − `isr render page`
   − `cache set`; HTTP pipeline = `http GET /tagged` − `static handler` −
   `etag md5` (React alone: `http GET /tagged` − `render react` − `data
   fetchRows`); `POST /publish` pipeline = `http POST /publish` − `publish
   revalidateTag`; one cache hit = `http GET /tagged` of the hit rounds.

2. **The runtime's threads**, 170 µs: CPU per thread from
   `/proc/<pid>/task/*/schedstat`, rebuild rounds less hit rounds, three
   runs, medians: JavaScriptCore's compiler (`JITWorker`) +61, its garbage
   collector's helpers (`JSCWarmUp`, `Collector Thread`) +58, mimalloc's
   scavenger +51. Bun's I/O pool is at 0: the disk write and eviction no
   longer wake it, where they cost 245 to 260 µs at `5d1f7ff3`, same
   measure and condition.

3. **The runtime's main-thread work around the data wait**, 463 µs: the
   remainder (1,400 − 767 − 170), inferred, not measured. Without the data
   wait, the main thread's CPU from `schedstat` is 690 to 960 µs over React
   alone, which the 767 µs of the table covers. With it, the gap rises to
   890 to 1,170 µs. The rest is the runtime's work around the 20 ms idle
   period of each rebuild: the event loop's wake-up and the colder caches
   the resumed work runs on. It is not the collector's pauses:
   `BUN_JSC_logGC=1` shows 280 to 380 µs of pauses per rebuild for Putnami
   against 440 to 480 µs for React alone, which allocates more per rebuild
   (1.2 MB against 0.3 to 0.6 MB).

A hit costs 200 µs less: the copy and the comparison of the copied document
with the one its ETag was computed on take 4 to 30 µs in one process (the
copy 11 to 30 µs on the page object, 0.3 µs on a lone string; the comparison
4 µs); the rest is not explained, and the hit rounds of `main` and of this
change do not overlap.

`rebuild-steps.ts` times, in one process, the steps whose cost depends on
the document, three runs without `BUN_OPTIONS` (the splice of `main` from its
`static-render.ts`, on the same document):

| Step | CPU |
| --- | --- |
| Splice of the outlined table boundary, `main` | 211–254 µs |
| Splice of the outlined table boundary, this change | 198–220 µs |
| Splice check of an in-order document | 6–7 µs |
| ETag, MD5 of the document | 122–127 µs |
| In-memory copy of the page | 11–30 µs |
| Disk layer JSON | 82–96 µs |

## Findings

- **Static handler per route tree.** React Router's static handler is built
  once per route tree and basename, not per request. Over four runs on Bun
  1.4, a six-route render took 141 to 160 µs with the cache, against 219 to
  375 µs with a handler built per request.
- **Route stylesheets** cost nothing measurable: with and without them, the
  six-route page is within the noise of its rounds (Bun 1.4.4), and an
  application without CSS takes the path it took before.
- **React Router's production build** on the server, before the router swap:
  loading it in the bench process moved every row within the spread of its
  rounds (about 15 %, Bun 1.4.4), so the server kept the resolution Bun's
  `node` condition gave.
- **Fixed cost of a page.** Timed per step at concurrency 1 in a production
  server (Bun 1.4.5, 2026-12-07), a minimal page spends about 64 µs in its
  handler: React's shell 29, React Router's `query` 17 (its route matching
  10), the document wrap 7, the render lifetime 3, the CSP nonce 2.3 and the
  request router 2. A pooled nonce, a request router made as an object
  literal and an abort listener without options each cut 1.1 to 1.8 µs.
  Skipping `query` for a page without a loader cuts 0.5 µs and needs React
  Router's internals: not done.
- **Across Bun 1.3.13 and 1.4.0** the minimal : 100-row : 1000-row ratios
  stayed at about 72 : 8 : 1: this workload is dominated by React's render loop.

Not measured yet: hydration cost (full hydration against static and islands),
which needs a browser harness this repository does not have.

## Last run

2026-12-01, at `81797b09`, on a 4-vCPU Intel Xeon @ 2.10 GHz Linux container, Bun 1.4.5, unpinned, load1 about 3: minimal page 59 µs,
six routes 69 µs, six routes with stylesheets 70 µs, handler per request
113 µs, 100-row table 284 µs, 1000-row table 2.38 ms (averages of one run).
