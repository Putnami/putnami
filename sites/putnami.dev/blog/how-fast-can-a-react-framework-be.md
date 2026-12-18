---
title: How fast can a React framework be?
description: Measuring the cost of abstraction across seven React frameworks, and how Putnami ended up with just 42 µs of overhead.
author: Fabien Dumay
date: 2026-12-09
---

**Update, December 18, 2026.** This post measures `@putnami/web` 0.6.2. With 0.7.0, the next campaign on the same bench puts its overhead on the home page at 23 µs instead of 42, and the 1,000-row page within noise of React alone ([2026-12-16-web-bun][bun07]). The numbers below are those of 0.6.2.

How much CPU time should a framework add to React?

My zero is React alone: React 19's server rendering behind `Bun.serve`, routes matched by hand, the page hydrated in the browser ([react-floor][floor]). What a framework adds on top, such as routing, layouts, data loading and its hydration payload, is its overhead. I ran seven React frameworks on the same pages, all on Bun, and measured the CPU time each one uses per request on one pinned core.

On the home page, [`@putnami/web`][web] adds 42 µs to React alone. On a page of 1,000 rows, it adds 64 µs. On that home page, on one core, it serves 15 times the requests per second of Next.js App Router, and 1.6 times those of Astro, which comes second and does not hydrate that page.

Performance was not the original goal. I built `@putnami/web` for the people and the agents who write code with me: one way to write a page, its data, its form and its cache; strict checks that answer before a reviewer does; secure defaults that nobody has to remember. I measured it afterwards, and the result surprised me.

## The overhead, page by page

![CPU time each framework adds to React alone per request, on the home page and on 1,000 rows, all on Bun, log scale](/assets/blog/how-fast-can-a-react-framework-be/overhead.svg)

Each value is a median over 5 rounds at saturation, minus React alone on the same page (KPI [`cpu_per_request`][kpis], campaign [2026-12-07-web-bun][bun]). I give µs because a multiple of React alone follows the size of the page: `@putnami/web` is 2.5 times React alone on the home page and 1.03 times on 1,000 rows. Next.js appears twice: the App Router, the default of [`create-next-app`][nextinstall], and the Pages Router.

- **Less CPU time on every page.** On each page, the slowest round of `@putnami/web` is below the fastest round of every framework with a valid result there.
- **Astro comes second, on a page where it does less.** On the home page it sends no JavaScript. On B `/static`, a cached page that every framework hydrates, `@putnami/web` adds 11 µs and Astro 60 µs.
- **The small numbers are tens of µs.** On 1,000 rows, the rounds of React alone spread from 1,930 to 2,052 µs: 64 µs is a difference of medians, not a figure to the µs.

## An overhead that does not follow the page

![For each framework, the CPU time it adds to React alone on five pages, against React alone's own cost on each page, log scales](/assets/blog/how-fast-can-a-react-framework-be/overhead-by-page.svg)

From the home page to 1,000 rows, React alone goes from 28 to 1,966 µs per request. Over the five pages, `@putnami/web` adds 42 to 106 µs, and Next.js Pages Router 302 to 575 µs: their overhead stays where it was as the page grows. For three frameworks, it grows with the page: Waku from 415 to 10,604 µs, Next.js App Router from 1,015 to 13,667 µs, React Router from 782 to 20,356 µs.

This is the finding I care most about. Some of a framework's work is fixed per request: match the route, build a context, write the headers. Some grows with each element it renders. The bench shows which frameworks grow, not why: that takes a CPU profile of each. In my own framework, a profile found one such cost, below.

The numbers before any subtraction:

| Framework | Runs on Bun as | CPU per request, home | CPU per request, 1,000 rows | Requests per second, home |
|---|---|---|---|---|
| React alone 19.3.1 | `Bun.serve` | 28 µs | 1,966 µs | 35,628 |
| `@putnami/web` 0.6.2 | its own runtime | 70 µs | 2,030 µs | 14,337 |
| Astro 7.4.14 | its Node adapter's server, started by Bun | 110 µs | 2,241 µs | 9,097 |
| TanStack Start 1.170.1 | Nitro's `bun` preset | 190 µs | 2,955 µs | 5,269 |
| Vike 0.4.271 | its production server, started by Bun | 416 µs | 4,788 µs | 2,405 |
| Waku 1.0.0-rc.5 | its Bun adapter, experimental | 443 µs | 12,570 µs | 2,259 |
| Next.js 16.5.0, Pages Router | its standalone output, started by Bun | 487 µs | 2,541 µs | 2,053 |
| React Router 8.5.3 | its Node.js server, started by Bun | 810 µs | 22,321 µs | 1,234 |
| Next.js 16.5.0, App Router | its standalone output, started by Bun | 1,043 µs | 15,632 µs | 958 |

No framework compresses the HTML, logs requests or sends security headers here: `@putnami/web`, Next.js, React Router and Vike run their `minimal` profile, the others as shipped ([web/SPEC.md, "Pairs"][pairs]).

## Why everything runs on Bun

`@putnami/web` runs on Bun only; the others deploy on Node.js first. On Node.js ([2026-12-07-web-reference][ref]), the runtime was part of every gap: on the home page, Astro added 228 µs and Next.js App Router 1,708 µs. So a second campaign ran all of them on Bun 1.4.5, through their own Bun documentation where they have one, with nothing written for the bench ([METHOD.md][method], section 2). React Router is the exception: it costs more on Bun. `@putnami/web` did not move: 71 and 70 µs on the home page.

## How it stays lean

> A request should only do the work its page needs.

I applied that rule to each step between the route match and the HTML. These merged changes, all in the 0.6.2 measured here, took work off a request:

- **Handlers built once.** The React Router handler of each route tree is built once, not on each request ([#1689][pr1689]).
- **Context and headers on first use.** The request context and the request headers exist only when a step reads them ([#1423][pr1423], [#1937][pr1937]).
- **No getter per element.** A compiled app read each React export through a getter: 4,000 getter calls to render 1,000 rows, 56 µs per request in a profile. It now reads plain values ([#2097][pr2097]).
- **Less fixed work per page.** Timing the page handler step by step found three parts to remove: 3.7 to 4.7 µs per request ([#2096][pr2096]).
- **Pre-rendered pages from memory.** A pre-rendered page, such as B `/static`, is served from memory after its first read ([#1817][pr1817]).

These numbers use the `minimal` profile: no security headers, CSRF check, logger, request deadline or body size limit, like the frameworks that ship without them. Its defaults turn them all on, and the logger and the deadline add no promise to a request ([#1670][pr1670], [#1681][pr1681]). With them, it adds 60 µs on the home page instead of 42, and 163 µs on 1,000 rows instead of 64 ([summary][bunsummary], "part A, from React to the defaults").

## What each framework is built for

A cost means something only next to what the framework does.

| Framework | Built for, in its own words | Server Components ¹ | Server page cache ² | Security headers as shipped ² | Hydrates the home page ² |
|---|---|---|---|---|---|
| `@putnami/web` | "A React framework for people and agents, on Bun" | ✗ | ✓ | ✓ | ✓, 108.3 KiB |
| Next.js App Router | "The React framework for the web." | ✓ | ✓ | ✗ | ✓, 133.5 KiB |
| Next.js Pages Router | "The React framework for the web." | ✗ | ✓ | ✗ | ✓, 116.0 KiB |
| Astro | "The web framework for content-driven websites" | its own `.astro` components | ✓ | ✗ | ✗, 0 KiB |
| TanStack Start | "A full-stack framework for React and Solid." | experimental | ✗ | ✗ | ✓, 107.3 KiB |
| React Router | "A user‑obsessed, standards‑focused, multi‑strategy router you can deploy anywhere." | unstable | ✗ | ✗ | ✓, 112.5 KiB |
| Vike | "Build mission-critical applications with stability and development freedom." | experimental | ✗ | ✗ | ✓, 95.5 KiB |
| Waku | "The minimal React framework" | ✓ | ✓ | ✗ | ✓, 85.2 KiB |

¹ For `@putnami/web`, [below](#why-no-server-components). For the others, their documentation for the version measured, read on 2026-12-08: [Next.js App Router][rscnext], [Next.js Pages Router][rscnextpages], [Astro][rscastro], [TanStack Start][rsctanstack], [React Router][rscreactrouter], [Vike][rscvike], [Waku][rscwaku]. ² Measured ([2026-12-07-web-reference][ref]). TanStack Start, React Router and Vike render B `/tagged` on each request.

## Why no Server Components?

Loaders, actions and islands cover what I needed from them: server data, forms without JavaScript, static pages that hydrate only their islands. I left out the client/server boundary inside components: one way to write a component is easier to get right, for a person or an agent.

Next.js ships both models in one version: on 1,000 rows, its App Router adds 13,667 µs and its Pages Router 575 µs. The bench does not tell how much of that gap Server Components cause.

## Where it loses

From [2026-12-07-web-bun][bun], "Where Putnami loses":

1. **Client JavaScript.** 108.3 KiB gzipped on the home page, 43.1 KiB more than React alone. Astro sends none, Waku 85.2 KiB, Vike 95.5 KiB. A page rendered on each request still hydrates in full. Work: [#2105][i2105].
2. **Its own cost.** On one core, React alone serves 35,628 home pages per second, `@putnami/web` 14,337. Work: [#2106][i2106].
3. **Latency on a large page.** At 18 requests per second on 1,000 rows, its 99th percentile is 5.14 ms, against 3.76 ms for Astro and 3.49 ms for React alone. Kept: the decision `web-fixed-rate-tail-is-kept` holds this p99 at up to 85 % over React alone, about half of it a GC timing loop.
4. **Memory under load.** 124 MiB on B `/user/live`, against 65 to 107 MiB for TanStack Start, Astro, Vike and React Router. Kept: the decision `web-memory-under-load-is-kept` accounts for the 60.4 MiB over React alone, item by item.
5. **Uncompressed HTML.** 53,944 bytes on B `/static`, 7,830 gzipped. Fixed: `@putnami/web` now compresses page HTML by default, Brotli then gzip.
6. **The rebuild after a publish.** 6,215 µs of CPU time, against 5,535 µs for Astro and 2,818 µs for React alone. Work: [#2110][i2110].

## What this result does not say

- **No "fastest framework".** One KPI, on synthetic pages with data in memory. A real application adds database and network time that no framework removes.
- **One machine, one core.** Another CPU gives other numbers, and the gaps can move.
- **The versions of 2026-12-07.** Each image is pinned by digest in the campaign's `manifest.json`.

## What comes next

`@putnami/web` routes with React Router 7 today; a router of its own may cut its fixed cost. Compressed HTML comes first.

On the API side of the framework, my reference is [Elysia][elysia], and the next speed work goes there.

The next benchmark measures what I built it for: the tokens an agent spends to create an application, and above all to maintain and change it.

## Check my work

I wrote every setup, and no maintainer has reviewed one yet. If your framework has a faster setup, or a Bun setup I missed, tell me in the thread I opened with each project: [Astro][iastro], [TanStack Start][itanstack], [Waku][iwaku], [Next.js][inext], [React Router][ireactrouter], [Vike][ivike]. A merged correction is measured within four weeks, and this article then shows the new numbers.

The [method][method], the [setups][subjects], the [harness][harness] and the raw results ([Bun][bun], [reference][ref]) are public. Any Linux machine with Docker runs it:

```bash
web/harness/campaign.sh --runtime bun
```

## How I measured

- **The machine.** Google Cloud `c4-highcpu-32`, the server on one pinned core. Five VMs, one round each, each one first checked by an A/A test of React alone ([METHOD.md][method], section 3).
- **The load.** wrk, 64 connections, 20 s after a 5 s warm-up. The CPU time is the cgroup's `cpu.stat`, divided by the answers with the expected status ([KPIS.md][kpis]).
- **Invalid results.** Vike's streamed page fails under load, and React Router cannot keep the fixed rate on B `/static`. Each campaign's README gives the cause, and the latency, cache, start-up and browser results. There is no composite score.

## Try it

[Getting started](/docs/getting-started) installs the CLI and serves a first web app in four commands. [Build a web app](/docs/how-to/build-a-web-app) then adds a page, its loader and an island.

[web]: https://github.com/Putnami/putnami/tree/main/typescript/framework/web
[nextinstall]: https://nextjs.org/docs/app/getting-started/installation
[elysia]: https://elysiajs.com
[pr1423]: https://github.com/Putnami/putnami/pull/1423
[pr1670]: https://github.com/Putnami/putnami/pull/1670
[pr1681]: https://github.com/Putnami/putnami/pull/1681
[pr1689]: https://github.com/Putnami/putnami/pull/1689
[pr1817]: https://github.com/Putnami/putnami/pull/1817
[pr1937]: https://github.com/Putnami/putnami/pull/1937
[pr2096]: https://github.com/Putnami/putnami/pull/2096
[pr2097]: https://github.com/Putnami/putnami/pull/2097
[method]: https://github.com/Putnami/bench/blob/2026-12-07-web/METHOD.md
[kpis]: https://github.com/Putnami/bench/blob/2026-12-07-web/KPIS.md
[pairs]: https://github.com/Putnami/bench/blob/2026-12-07-web/web/SPEC.md#pairs
[subjects]: https://github.com/Putnami/bench/tree/2026-12-07-web/web/subjects
[floor]: https://github.com/Putnami/bench/tree/2026-12-07-web/web/subjects/react-floor
[harness]: https://github.com/Putnami/bench/tree/2026-12-07-web/web/harness
[ref]: https://github.com/Putnami/bench/blob/2026-12-07-web/results/2026-12-07-web-reference/README.md
[bun]: https://github.com/Putnami/bench/blob/2026-12-07-web/results/2026-12-07-web-bun/README.md
[bunsummary]: https://github.com/Putnami/bench/blob/2026-12-07-web/results/2026-12-07-web-bun/summary.md
[i2105]: https://github.com/Putnami/putnami/issues/2105
[i2106]: https://github.com/Putnami/putnami/issues/2106
[i2110]: https://github.com/Putnami/putnami/issues/2110
[rscnext]: https://nextjs.org/docs/app/getting-started/server-and-client-components
[rscnextpages]: https://nextjs.org/docs/app/guides/migrating/app-router-migration
[rscastro]: https://docs.astro.build/en/basics/astro-components/
[rsctanstack]: https://tanstack.com/start/latest/docs/framework/react/guide/server-components
[rscreactrouter]: https://reactrouter.com/how-to/react-server-components
[rscvike]: https://vike.dev/react#react-server-components
[rscwaku]: https://waku.gg/#server-components
[iastro]: https://github.com/withastro/community-support/discussions/18
[itanstack]: https://github.com/TanStack/router/discussions/9121
[iwaku]: https://github.com/wakujs/waku/discussions/2499
[inext]: https://github.com/vercel/next.js/discussions/103063
[ireactrouter]: https://github.com/remix-run/react-router/discussions/15888
[ivike]: https://github.com/vikejs/vike/issues/3863
[bun07]: https://github.com/Putnami/bench/tree/main/results/2026-12-16-web-bun
