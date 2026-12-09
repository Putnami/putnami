# Router prototype

A router of `@putnami/web`'s own, measured beside React Router on the same
host. It settles the go or no-go of the ADR
[Web owns its router](../../doc/adr/web-owns-its-router.md): its client
router must weigh at most 14 KiB gzip for the kept API (10 KiB, then
12 KiB, until the owner raised it, as the ADR records), and its server
match-and-load must take at most 7 µs on the six-route page of
[`ssr-render`](../ssr-render/README.md).

| File | What it holds |
| --- | --- |
| `router.ts` | the route table, matching, the server's `createStaticHandler(...).query`, the hydration payload and the browser router: navigation, submissions, fetchers, revalidation, history and scroll positions, and `loadMatches`, the one loading call per navigation the framework supplies |
| `react.tsx` | the provider, `Outlet`, `Link`, `Form`, `useFetcher` and the hooks the kept API names |
| `client.ts` | the kept client API by its names: the module the `prototype` rows weigh |
| `bench.ts` | the two measures and a match-and-load parity check against React Router |
| `smoke.tsx` | the prototype end to end in a DOM: server render, hydration of a page, of a failed loader and of a 404, a back step that drops the fragment, links, a same-URL link and its one loading call, a revalidation, fetcher submissions with and without revalidation, a step back |

Nothing imports the prototype outside this folder, and no test, build or CI
run executes it: bundle bytes are deterministic, times depend on the machine
and compare only between rows of one run.

## Run

With the Bun the workspace pins, from `typescript/framework/web`, on Linux x64
with Bun 1.4.5:

```bash
ROUNDS=5 NODE_ENV=production taskset -c 0 ~/.putnami/toolchains/bun/bun-1.4.5/bun-linux-x64/bun run bench/router-prototype/bench.ts
~/.putnami/toolchains/bun/bun-1.4.5/bun-linux-x64/bun run bench/router-prototype/smoke.tsx
```

`REACT_ROUTER_ROOT=<folder of a react-router package>` names the React Router
the bench measures: `@putnami/web` no longer depends on it, so the workspace
installs none, and the run stops without one. Every row still bundles the
workspace's React and React DOM. `ROUTER_CLIENT_ENTRY=<module>` weighs
another router client in the `prototype` rows: a module that exports the kept
API by the names of `client.ts`, as the router core does to quote itself
against the bound; the run fails when the module misses a name of the kept
API. `ROUTER_CORE_ENTRY=<module>` weighs a router core without React behind
the prototype's React bindings: it replaces `router.ts` wherever `react.tsx`
and `client.ts` import it, and the run fails when it misses a name they read.
`ROUTER_SERVER_ENTRY=<module>` points the server rows and the parity check at
another router's `createStaticHandler`, `data` and `redirect`. `ROUNDS=<n>` sets the alternated server rounds (9 by
default; the results below use 5).

A React Router version is measured from the registry's tarball, extracted under
`node_modules/react-router` of a scratch folder, with `cookie` and
`set-cookie-parser` linked to the workspace's copies:

```bash
mkdir -p rr7142/node_modules/react-router && cd rr7142
curl -sSfL https://registry.npmjs.org/react-router/-/react-router-7.14.2.tgz | tar -xz -C node_modules/react-router --strip-components=1
for dep in cookie set-cookie-parser; do ln -s "$(readlink -f <workspace>/node_modules/.bun/$dep@*/node_modules/$dep)" node_modules/$dep; done
REACT_ROUTER_ROOT=$PWD/node_modules/react-router ...   # then the bench command above
```

### Client bytes

Each row bundles a page entry that hydrates React, with the client build's
flags (`src/ssr/generator/client-build.worker.ts`: browser target, ESM,
minified, `NODE_ENV` folded to production, React Router's production build),
and exports one router's symbols so the bundler keeps them. The added bytes
are the row's gzip -6 bytes less those of React and React DOM alone.

| Row | Exports |
| --- | --- |
| `react-router-kept` | the 27 React Router symbols `@putnami/web` imports in the browser and keeps, and the four internals it reads (`UNSAFE_DataRouterContext`, `UNSAFE_DataRouterStateContext`, `UNSAFE_RouteContext`, `UNSAFE_useScrollRestoration`) |
| `react-router-all` | the same and the ten hooks the replacement drops |
| `react-router-provider` | `createBrowserRouter` and `RouterProvider` alone |
| `prototype` | the equivalent of `react-router-kept` from `client.ts`, or from `ROUTER_CLIENT_ENTRY` |
| `core-alone` | the kept names a router without React exports, from `router.ts` or `ROUTER_CORE_ENTRY`, which import no React: for information, no bound |
| `prototype-provider` | `createBrowserRouter` and `RouterProvider` alone, from the same module |

### Server match-and-load

One `query` of a `GET /` request on the six-route tree of `ssr-render` (a root
with an index page and five siblings, no loader), with a static handler built
once per tree as the application builds it; the second row adds a loader to
the root and to the page. Rounds alternate between the routers, and each row
quotes the median of the rounds' mean time per request.

Before timing, `bench.ts` checks that both routers answer 25 URLs alike over
two trees (ranking of static and dynamic segments, an optional segment, a
splat, a static segment beside an optional one (`about` and `:lang?/about`),
an encoded slash, case-insensitive paths, trailing slashes, an index
route, a loader error under a nested boundary, a redirect, a `data(..., 404)`
an unmatched URL, and an error thrown two levels below its boundary, whose
layout keeps its data): the same status, matched route ids, params, pathnames,
loader data and errors.

## Last result

2026-12-09, on a 4-vCPU Intel Xeon @ 2.10 GHz Linux container, Bun 1.4.5,
the workspace's React and React DOM 19.3.1 in every row,
`NODE_ENV=production`, one pinned CPU, `ROUNDS=5`:

| Measure | React Router 7.14.2 | React Router 7.18.1 | prototype | bound |
| --- | --- | --- | --- | --- |
| React and React DOM alone, gzip | 65.1 KiB | 65.1 KiB | 65.1 KiB | |
| client router, kept API, added gzip | +34.3 KiB | +34.9 KiB | **+8.3 KiB** | 14 KiB |
| client router, all imported symbols, added gzip | +34.5 KiB | +35.2 KiB | | |
| `createBrowserRouter` and `RouterProvider` alone, added gzip | +32.9 KiB | +33.5 KiB | +7.2 KiB | |
| core alone, without React bindings, added gzip | | | +5.7 KiB | |
| server match-and-load, six routes | 23.8 µs | 7.9 µs | **1.5 to 1.6 µs** | 7 µs |
| server match-and-load, six routes, two loaders | 30.8 µs | 17.0 µs | 2.5 to 2.7 µs | |
| match-and-load parity | | | 25/25 URLs | |

Both bounds hold. React Router 7.14.2 was the lower end of the range
`@putnami/web` declared at the time of these measures (`^7.14.2`), and 7.18.1
the version the workspace installed, whose `query` is about three times
faster on this host. The prototype's numbers come from the two runs,
one per React Router version; its six-route row ranged from 1.4 to 2.4 µs
over the pinned runs made while the prototype was reviewed, and its
two-loader row from 2.1 to 3.0 µs. The smoke run passes its eighteen checks.

The router that ships, measured the same way on 2026-12-09 with
`ROUTER_CLIENT_ENTRY=src/client/bindings/index.ts` and
`ROUTER_SERVER_ENTRY=src/shared/router/index.ts`, `ROUNDS=5`, one pinned CPU:
the router core with its React bindings adds +12.8 KiB gzip (bound 14 KiB),
its match-and-load takes 2.16 µs on the six-route page (bound 7 µs) against
React Router 7.18.1's 7.96 µs in the same run, 3.21 µs with two loaders
against 18.33 µs, and it answers the 25 URLs as React Router does.

The bench builds each client row as the client of a localized application is
built, and adds one for an application without locales, whose build drops the
locale code (`localized-build.ts`). On 2026-12-09, the router weighed +12.8
KiB gzip with the locale code (bound 14 KiB) and +12.0 KiB without it.

The 8.3 KiB is a lower bound of the replacement: the prototype weighs the
kept API, not the framework's own code around it (i18n route aliases,
navigation events, hot updates, prefetch), nor these parts of React Router's
behavior it leaves out:

- the ten hooks no consumer uses, view transitions, blockers, middleware,
  `HydrateFallback`, client loaders, `<Await>` and `flushSync`;
- revalidation after an action that answers `data(..., 4xx)`: React Router
  skips the loaders after an action status of 400 or more, the prototype
  only after an action that throws;
- the `relative` option on `Form` and on fetcher submissions.
- the one data request per navigation that follows the swap: the prototype
  weighs the
  `loadMatches` seam it plugs into, not the request itself.
