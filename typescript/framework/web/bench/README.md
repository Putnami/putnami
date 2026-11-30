# @putnami/web — SSR performance benchmarks

In-process SSR **render-to-completion** throughput for the real `pageRenderer`.
The harness makes render cost measurable instead of relying on a qualitative
"performance must not regress" claim.

It drives the actual `pageRenderer` (streaming SSR + hydration-data serialization)
and drains the full document body each iteration — no network, no server, so the
numbers are stable enough to gate CI against a committed baseline. Mirrors the
harness in `application/bench/bench.ts`.

## Run

```bash
cd typescript/framework/web
bun run bench/bench.ts
```

## Baseline

Indicative figures on **Bun 1.4.0** (linux/x86_64 dev container, Intel Xeon
@ 2.10 GHz, 4 vCPU; median of 3 runs) — **render cost is machine-dependent**, so
regression detection must compare runs on the *same* host (that is what the CI
gate will do). Treat the ratios between rows as the stable signal, not the
absolute numbers.

| Benchmark                 | ops/s  | avg      | p99      |
| ------------------------- | ------ | -------- | -------- |
| SSR render: minimal page  | 11,322 | 88 µs    | 246 µs   |
| SSR render: 100-row table | 1,261  | 793 µs   | 1.14 ms  |
| SSR render: 1000-row table| 158    | 6.32 ms  | 6.71 ms  |

### Static handler per route tree

Each renderer is built once, as the application builds one per page, and
shares the application's static handler cache: React Router's static handler is
built once per route tree and basename, not per request. The
`handler per request` row keeps the former behavior, for comparison.

Same-process A/B, `NODE_ENV=production`, pinned to one CPU with `taskset`,
four runs (Bun 1.4, linux/x86_64 container):

| Benchmark                                   | avg, four runs     |
| ------------------------------------------- | ------------------ |
| SSR render: minimal page, six routes        | 141 µs to 160 µs   |
| SSR render: six routes, handler per request | 219 µs to 375 µs   |

A CPU profile of the cached rows no longer shows `createStaticHandler`,
`flattenRoutes` or `compilePath` on the request path; what React Router keeps
per request is `createStaticRouter`'s conversion of the data routes, about 2 %
of that profile (8.3 % of the six-route profile below, which counts the whole
router it builds).

### Per-request cost after the static handler cache

Three cuts, each chosen from a CPU profile of the six-route page on `main`
after the static handler cache. Each share below is what the work cost in that
profile, not what the cut saves:

- **Static router.** React Router's static router is built once per static
  handler; a request's router carries only its basename and state.
  `createStaticRouter` and its route conversion took 8.3 % of the process.
- **Span IDs.** Telemetry span and trace IDs are encoded with a byte table, not
  an array and a padded string per byte. Generating the IDs, random bytes
  included, took 7.4 % of the process.
- **Document stream.** The document is written through one pull-based
  `ReadableStream`, not piped through a `TransformStream` whose writer awaited
  every chunk: `TransformStream` alone took 1.9 %, its writes and sink about 2 %.

What each cut saves, measured alone: the static router 4.2 µs to 0.8 µs per
request (a reviewer's measurement). An ID costs 0.89 µs to 0.12 µs here; a
reviewer measured a 16-byte and an 8-byte ID together at 1.77 µs to 0.85 µs.
A request makes about four IDs, so the cut saves 2 µs to 3 µs. The stream is
not measured alone: in the six-route profile, the `TransformStream`, its
writes and its sink came to about 6 µs per request, and the profile after the
change shows none of them.

`main` (105de5c2) against this change, `NODE_ENV=production`, pinned to one
CPU with `taskset`, rounds alternated, medians (Bun 1.4.4, linux/x86_64
container, 4 vCPU):

| Measure                                                             | main     | change   | delta |
| ------------------------------------------------------------------- | -------- | -------- | ----- |
| SSR render: minimal page (bench, 8 rounds)                          | 145.6 µs | 124.8 µs | -14 % |
| SSR render: minimal page, six routes (bench, 8 rounds)              | 162.6 µs | 134.4 µs | -17 % |
| SSR render: 100-row table (bench, 8 rounds)                         | 383.5 µs | 336.0 µs | -12 % |
| SSR render: 1000-row table (bench, 8 rounds)                        | 2.26 ms  | 2.07 ms  | -8 %  |
| Six-route page, process CPU per render (10 rounds)                  | 124.7 µs | 107.2 µs | -14 % |
| `03-web` `/tasks/new` under load, server CPU per request (6 rounds) | 302 µs   | 269 µs   | -11 % |

The load rows: the sample served by `bun src/serve.ts` on one pinned CPU, 64
keep-alive connections from a Bun client on two other CPUs, 10 s per round
after a 4 s warm-up, CPU read from `/proc`. Rounds on this host spread by about
20 %; five of six load pairs and every in-process pair favor the change.

What is left on the six-route page: React Router 31 % of the process, most of
it matching the request (`matchRoutesImpl`, 16 %) and rendering its
providers; React DOM 17 %; native response and stream work 31 %.

### Route stylesheets

`SSR render: six routes, route stylesheets` renders the six-route page with
the stylesheets an application that imports CSS registers: the head links the
root's and the page's, and the hydration script carries every route's. The
links of a set of matched routes are computed once, so a request pays a map
lookup and a longer head. An application without CSS registers none and takes
the path it took before: its render cost is within the noise of the base's.

Same host, `NODE_ENV=production`, one pinned CPU, load ratio 0.2 to 0.3 (one-minute
load 0.6 to 1.3 on 4 vCPU), Bun 1.4.4. Against the base branch, six rounds
alternated, medians [min-max]: minimal page 151.8 µs [131-180] on the base and
140.6 µs [132-171] here; six routes 149.2 µs [140-170] and 151.0 µs [138-182].
The six-route page with and without stylesheets, in one process, 30 alternated
batches of 1,000 renders, process CPU per render, three runs: 85.4, 73.9 and
78.4 µs without, 81.4, 84.4 and 96.4 µs with; the batches of each run spread
from about 50 µs to over 300 µs, so both differences are within the noise.

### React Router's production build

React Router's package exports select `dist/development` under every
condition. The client build resolves its bare imports itself and takes the
file of the same name under `dist/production`
(`src/ssr/generator/production-builds.ts`), so a production bundle runs it
with its development warnings off. The two builds differ by that flag
(`ENABLE_DEV_WARNINGS`), not by size: the warning text stays in the bundle
behind it, which the bundler does not fold, and the bytes move by noise. No other package of the client bundles
resolves a development build that way: React and React DOM switch on
`NODE_ENV`, which the build folds to production, and Emotion's `development`
condition is never passed.

Client JS of `03-web`, gzipped bytes per route, before and after (the
committed baseline stays: both are within its 5 % budget):

| Route                              | before   | after    |
| ---------------------------------- | -------- | -------- |
| `/` (islands)                      | 69,223 B | 69,225 B |
| `/tasks`, `/tasks/:id`, `/tasks/new` | 111,283 B | 111,295 B |

The server render path is unchanged: Bun resolves `react-router` with its
`node` condition, which also selects `dist/development`, and this change does
not touch it, so its CPU per request is the same before and after. To know
whether it matters, a same-host A/B loaded React Router's production build in
the bench process (`NODE_ENV=production`, one pinned CPU, six alternated
rounds, medians, Bun 1.4.4): minimal page 140.1 µs and 138.1 µs, six routes
148.8 µs and 144.1 µs, 100-row table 409.7 µs and 407.2 µs, 1000-row table
2.30 ms and 2.41 ms, development first. Every pair is within the spread of
its rounds (about 15 %), so the server keeps its resolution.

### History

Previous captures, kept for the row *ratios* only — each block was measured on a
different host, so absolute numbers are not comparable across blocks:

Bun 1.3.13, darwin/arm64 dev host:

| Benchmark                 | ops/s  | avg      | p99      |
| ------------------------- | ------ | -------- | -------- |
| SSR render: minimal page  | 11,765 | 85 µs    | 614 µs   |
| SSR render: 100-row table | 1,410  | 709 µs   | 968 µs   |
| SSR render: 1000-row table| 160    | 6.24 ms  | 6.83 ms  |

The minimal : 100-row : 1000-row ops/s ratios are ~72 : 8 : 1 on both captures,
so the render-cost profile is unchanged across the Bun 1.3.13 → 1.4.0 migration.
Bun 1.4's headline runtime wins (regex, URL parsing) don't show up here because
this workload is dominated by React's render loop.

## Bun 1.4 build-flag A/B (`build-ab.ts`)

Bun 1.4 shipped two build-time features this bench measures before either is
adopted: `--react-compiler` (Meta's auto-memoization compiler, in Rust) and
`optimizeImports` (barrel-import optimization). Decisions come from the bench,
not from release notes — `bench/build-ab.ts` rebuilds a real client entrypoint
with the exact flags `buildEntrypoint` (src/ssr/generator/build.ts) uses today,
once per arm:

```bash
# Requires the sample built first: ./putnamiw build --projects @example/03-web
cd typescript/framework/web
bun run bench/build-ab.ts                    # hydrate entry of 03-web
bun run bench/build-ab.ts --entry <path>     # any other entrypoint
```

Figures below: Bun 1.4.0, same container as the baseline above, median of 7
builds per arm. Bundle bytes are deterministic; build times are
machine-dependent (same-host comparison only).

### `--react-compiler`

| Measure                            | off       | on        | delta   |
| ---------------------------------- | --------- | --------- | ------- |
| hydrate bundle (03-web, gzip)      | 99,980 B  | 102,171 B | +2.2 %  |
| islands bundle (03-web, gzip)      | 76,872 B  | 77,518 B  | +0.8 %  |
| hydrate build time (median)        | 23.5 ms   | 25.9 ms   | +10 %   |
| SSR render throughput (all 3 rows) | —         | —         | ±4 % (noise) |

SSR throughput was A/B'd by bundling `bench.ts` with `--target=bun --production`
off vs on and running both bundles twice: every delta was within run-to-run
noise, in both directions. That is the expected result — for `bun`/`node`
targets the compiler uses its `ssr` output mode, which skips memoization
(`useMemoCache`) entirely. Hydration cost remains unmeasured (no browser/DOM
harness in the repo yet; see Coverage).

**Verdict: adopt as an opt-in build param** (same pattern as `metafile`),
default **off**. The transform is SSR-neutral and build-time-cheap, so
apps with re-render-heavy interactive components can opt in — but on the
reference app it only costs (+2.2 % client JS against the per-route budget
gate, +10 % client build time) with no measurable win, so there is no data to
justify default-on. The extension change that would wire this into the build
config ships separately from this bench.

### `optimizeImports`

The 03-web hydrate entry is genuinely barrel-heavy — it pulls 9 names through
the `@putnami/web` barrel, which re-exports ~28 modules — so the arm passes
`optimizeImports: ['@putnami/web', '@putnami/application', '@putnami/runtime',
'@putnami/utils']`.

| Measure                       | off       | on        | delta        |
| ----------------------------- | --------- | --------- | ------------ |
| hydrate bundle (03-web, gzip) | 99,980 B  | 99,980 B  | byte-identical |
| islands bundle (03-web, gzip) | 76,872 B  | 76,872 B  | byte-identical |
| hydrate build time (median)   | 23.5 ms   | 22.4 ms   | −5 % (noise) |

**Verdict: reject for now, with numbers.** The bundler already tree-shakes the
barrels — output is byte-identical — and the promised win (skipping the parse
of unused re-exports) is invisible on a client build that completes in ~23 ms.
Two notes for whenever build times grow enough to revisit: `optimizeImports` is
a `Bun.build()` API option with no CLI flag, and `buildEntrypoint` currently
shells out to the CLI; Bun also enables the optimization automatically for any
package with `"sideEffects": false` in its `package.json`, which the workspace
packages don't set.

## Client-JS budget gate

The render bench above measures **time**, which is machine-dependent — so it stays
a local/same-host tool, not a hard CI gate. The enforceable CI gate is on the
**per-route client-JS budget**, which the web build emits into the determinism
manifest (`.gen/putnami-web-manifest.json`). Byte sizes are deterministic build
outputs, so a committed baseline plus a growth tolerance is a stable,
machine-independent regression gate.

The gate runs in the `@putnami/web` tests
(`test/ssr/sample-client-bundles.test.ts`), which every
`putnami lint,test,build,validate` run reaching this package selects; the
samples carry the `e2e` tag, which the default selection leaves out. The test
copies the `03-web` sample into a consumer project, runs the web build hook
on it, and compares the manifest it writes with the sample's committed
`web-manifest.baseline.json`: it fails when any route's client JS grows more
than 5 % over its baseline or reaches 150 KiB gzipped, and its message names
the command that refreshes the baseline. The same test fails when a
production bundle of the sample includes a development-only module.

The same check is a command, `bin/manifest-budget.ts` (exposed as the
`putnami-web-manifest-budget` bin), for an application outside this
repository:

```bash
# Compare a build's manifest against the committed baseline (the 03-web sample).
bun typescript/framework/web/bin/manifest-budget.ts \
  typescript/samples/03-web/.gen/putnami-web-manifest.json \
  --baseline typescript/samples/03-web/web-manifest.baseline.json \
  --max-growth-percent 5 \
  --max-bytes 153600
```

| Flag | Meaning |
| --- | --- |
| `<current.json>` | Path to the freshly built manifest. Absent ⇒ gate is **skipped** (web not rebuilt). |
| `--baseline <path>` | Committed baseline to compare against (regression check). |
| `--max-growth-percent N` | Allowed per-route growth vs baseline before failing. Decreases always pass. |
| `--max-bytes N` | Absolute per-route ceiling, in bytes — a backstop independent of the baseline. |

**Exit codes:** `0` within budget (or skipped), `1` budget exceeded, `2` usage error.

### Refreshing the baseline

When a client-JS change is intentional, rebuild the sample and commit the new
baseline in the same change, so the gate tracks the new floor and review sees
the growth:

```bash
./putnamiw build --projects @example/03-web
cp typescript/samples/03-web/.gen/putnami-web-manifest.json \
   typescript/samples/03-web/web-manifest.baseline.json
```

## Coverage

Done:
- [x] SSR render-throughput bench (`bench.ts`) + captured baseline (above)
- [x] Per-route client-JS budget gate (`bin/manifest-budget.ts`) + committed baseline
- [x] Gate on the per-route budget of `03-web`, in the `@putnami/web` tests (`test/ssr/sample-client-bundles.test.ts`)
- [x] Bun 1.4 re-baseline + `--react-compiler` / `optimizeImports` A/B
  (`build-ab.ts`, verdicts above)

Not yet measured:
- [ ] Hydration-cost measurement (full hydration vs static + island) — needs a
  browser/DOM harness not yet present in the repo; also blocks measuring the
  React Compiler's client-side re-render win
