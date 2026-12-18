---
title: We replaced React Router with 12.8 KiB of our own
description: React Router was most of the JavaScript our React framework added. What replacing it cost, what we gave up, and what the bench says now.
author: Fabien Dumay
date: 2026-12-21
---

"Never write your own router" is good advice. I followed it for two years. In December I stopped: `@putnami/web` 0.7.0 runs on a router of its own, and React Router is gone from its dependencies.

Here is why, what it cost, what I gave up, and what the bench says afterwards.

## The receipt

On December 9 [I measured][dec9] what `@putnami/web` adds on top of React alone: React 19's server rendering behind `Bun.serve`, routes matched by hand, the page hydrated in the browser. On the home page, 0.6.2 added 42 µs of CPU per request and 43.1 KiB of gzipped JavaScript ([Putnami/bench][bench]).

I looked at where those 43.1 KiB came from. 34.9 of them were React Router.

![Two grids of squares, one per KiB of gzipped JavaScript: React and React DOM take 65 squares in both; React Router adds 35 more, the router that replaced it 13](/assets/blog/we-replaced-react-router/router-weight.svg)

That is not a bug in React Router. It is a data router built for a much wider set of applications than mine: blocking navigations, view transitions, streamed data, framework mode, a long tail of options. Its core does not tree-shake. `createBrowserRouter` and `RouterProvider`, the two calls you cannot avoid, add 33.5 KiB on their own ([router bench][rb]). You pay for the whole router as soon as you render one route.

On the server it was smaller but visible: matching a URL and running the loaders of a six-route page took 7 µs with React Router 7.18.1, on a page whose whole overhead was 42. Credit where it is due: 7.14.2 took 23.8 µs, and the React Router team cut it by two-thirds in four minor versions.

## The upkeep nobody counts

Bytes were the visible cost. The invisible one was the code I wrote around the router to make it fit:

- A build step that rewrote imports, because React Router's package exports selected its development build in my production bundles.
- A cache that replaced methods of its static handler through a prototype, so it was not rebuilt on every request.
- A workaround for its revalidation rules on nested layouts.
- Four `UNSAFE_` imports and one `unstable_` one, which moved across minor versions.

Each of these is reasonable alone. Together, they are a framework negotiating with its own foundation every time either one changes.

## How I decided

I did not want to write a router on a feeling. So the decision record set two bounds before anything was measured: the client router must add at most 10 KiB gzip over React, and the server match-and-load must stay under 7 µs. Miss either, and React Router stays.

A throwaway prototype came first. It weighed 8.3 KiB and matched in 1.5 µs. Before any timing, the bench checks that it answers 25 URLs exactly as React Router does: status, matched routes, params, loader data, errors, including a splat, an optional segment, an encoded slash and an error thrown two levels below its boundary.

Then the real router, and an admission. The real one carries what the prototype skipped: errors in nested steps, failed lazy modules, fetcher submissions, locales, hot updates. It weighed more than the bound. I raised the bound twice, to 12 KiB, then to 14, and wrote down each time why. It ships at 12.8 KiB, and 12.0 KiB for an application without locales. Its match-and-load takes 2.0 µs against React Router's 7.0 on the same run, and 2.6 µs against 14.5 when two routes have loaders ([router bench][rb]).

The bounds are not a slide. A bench in the repository fails when either is missed, and a test fails the build when a sample route's client JavaScript grows by more than 5 %.

## What I gave up

Three things React Router does and mine does not: blocking a navigation (the "you have unsaved changes" prompt), view transitions, and streamed `<Await>` data. No application I run uses them today. The decision record names them as the conditions that would reopen it, with a third: React Router shipping a data router whose API tree-shakes under 14 KiB. If that happens, I will measure it again.

I also gave up "it's React Router" as an answer. Every routing bug is now mine.

## What the bench says now

Same method, same pinned core, same React 19.3.1 on the same Bun 1.4.5. Two campaigns a week apart, one per release. The bench never puts two campaigns' raw numbers in one table, so each column is the overhead over React alone within its own campaign. React alone moved by less than 1 % between them.

![A CPU timeline of one home page request: React's own work takes 28 µs in both releases; @putnami/web 0.6.2, with React Router, then adds 42 µs, ending at 70; 0.7.0, with its homemade router, adds 23, ending at 51](/assets/blog/we-replaced-react-router/overhead-per-release.svg)

| Page | 0.6.2 ([2026-12-07-web-bun][c1]) | 0.7.0 ([2026-12-16-web-bun][c2]) |
| --- | --- | --- |
| Home page | 42 µs | 23 µs |
| Nested layouts | 65 µs | 32 µs |
| Streamed page | 94 µs | 56 µs |
| Table, 100 rows | 106 µs | 55 µs |
| Table, 1,000 rows | 64 µs | -15 µs, within noise |
| Client JavaScript, home page, gzip | +43.1 KiB | +20.4 KiB |

CPU time per request above React alone in the same campaign, median of 5 rounds, profile `minimal`. On the 1,000-row table both numbers are smaller than the spread of the rounds: there, `@putnami/web` costs what React costs. Most other frameworks on the bench moved by less than 6 % on the home page between the two campaigns, with their own new versions.

The JavaScript column is the router: 22.7 KiB less, of which 22.1 is the router swap.

The CPU column is not the router alone, and I will not pretend it is. The router saves about 5 µs per request. The rest came from deleting work the server repeated on every request, in the same release: a request builds no dependency-injection scope when nothing in it is request-scoped, continuations stop carrying an async context they never read, and the route code generated for each endpoint allocates less per request. The bench measures releases, not commits, so I give one measured number, not five guessed ones.

## The rule I keep

A dependency is not free because it is popular, and it is not wrong because you could write it. It costs what your requests pay for the cases of every other application it serves, plus the code you write to make it fit. When I measured both, the borrowed router was most of my framework's weight on the client.

Write your own when you can set a bound before you start, check parity before you ship, and name what would make you go back. Otherwise, don't.

[dec9]: /blog/how-fast-can-a-react-framework-be
[bench]: https://github.com/Putnami/bench
[c1]: https://github.com/Putnami/bench/tree/main/results/2026-12-07-web-bun
[c2]: https://github.com/Putnami/bench/tree/main/results/2026-12-16-web-bun
[adr]: https://github.com/Putnami/putnami/blob/main/typescript/framework/web/doc/adr/web-owns-its-router.md
[rb]: https://github.com/Putnami/putnami/tree/main/typescript/framework/web/bench/router-bounds
