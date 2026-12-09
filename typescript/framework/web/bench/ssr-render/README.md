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
match-and-load on the six-route page takes 2.70 µs by
`bench/router-prototype` (bound 7 µs), against 9.70 µs for React Router's
`query` in the same run.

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
