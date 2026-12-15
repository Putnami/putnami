# Router bounds

`bench.ts` measures the router `@putnami/web` ships against the two bounds of
the ADR [Web owns its router](../../doc/adr/web-owns-its-router.md): its client
router, the router core with its React bindings, must weigh at most 14 KiB
gzip for the kept API, and its server match-and-load must take at most 7 µs on
the six-route page of [`ssr-render`](../ssr-render/README.md). A missed bound
fails the run.

No test, build or CI run executes it: bundle bytes are deterministic, times
depend on the machine and compare only between rows of one run.

## Run

With the Bun the workspace pins, from `typescript/framework/web`, on Linux x64
with Bun 1.4.5:

```bash
ROUNDS=5 NODE_ENV=production taskset -c 0 ~/.putnami/toolchains/bun/bun-1.4.5/bun-linux-x64/bun run bench/router-bounds/bench.ts
```

| Variable | Default | What it names |
| --- | --- | --- |
| `ROUTER_CLIENT_ENTRY` | `src/client/bindings/index.ts` | the router client the `router` rows weigh; the run fails when the module misses a name of the kept API |
| `ROUTER_CORE_ENTRY` | `src/shared/router/index.ts` | the router core without React the `core-alone` row weighs, for information, no bound |
| `ROUTER_SERVER_ENTRY` | `src/shared/router/index.ts` | the module whose `createStaticHandler`, `data` and `redirect` the server rows time |
| `REACT_ROUTER_ROOT` | none | a `react-router` package: adds React Router's rows and a match-and-load parity check, which fails the run on a mismatch |
| `ROUNDS` | `9` | the alternated server rounds |

`@putnami/web` no longer depends on React Router. A version is measured from
the registry's tarball, extracted under `node_modules/react-router` of a
scratch folder, with `react`, `cookie` and `set-cookie-parser` beside it:

```bash
mkdir -p rr7181/node_modules/react-router && cd rr7181
curl -sSfL https://registry.npmjs.org/react-router/-/react-router-7.18.1.tgz | tar -xz -C node_modules/react-router --strip-components=1
ln -s "$(readlink -f <workspace>/node_modules/.bun/react@*/node_modules/react)" node_modules/react
for dep in cookie@1.0.2 set-cookie-parser@2.7.1; do mkdir -p node_modules/${dep%@*}; curl -sSfL https://registry.npmjs.org/${dep%@*}/-/${dep%@*}-${dep#*@}.tgz | tar -xz -C node_modules/${dep%@*} --strip-components=1; done
REACT_ROUTER_ROOT=$PWD/node_modules/react-router ...   # then the bench command above
```

### Client bytes

Each row bundles a page entry that hydrates React, with the client build's
flags (`src/ssr/generator/client-build.worker.ts`: browser target, ESM,
minified, `NODE_ENV` folded to production) and the locale code of a localized
application (`src/ssr/generator/localized-build.ts`), and exports one router's
symbols so the bundler keeps them. The added bytes are the row's gzip -6 bytes
less those of React and React DOM alone.

| Row | Exports |
| --- | --- |
| `router` | the kept API: the 27 names `@putnami/web` kept from React Router and the router's own contexts and scroll restoration, from `ROUTER_CLIENT_ENTRY` |
| `router-provider` | `createBrowserRouter` and `RouterProvider` alone, from the same module |
| `core-alone` | the kept names of the core without React, from `ROUTER_CORE_ENTRY` |
| `router, application without locales` | the `router` row, built as the client of an application without locales, which drops the locale code |
| `react-router-kept` | with `REACT_ROUTER_ROOT`: the same 27 symbols and the four internals the framework read before the swap |
| `react-router-all` | with `REACT_ROUTER_ROOT`: the same and the ten hooks the router drops |
| `react-router-provider` | with `REACT_ROUTER_ROOT`: `createBrowserRouter` and `RouterProvider` alone |

### Server match-and-load

One `query` of a `GET /` request on the six-route tree of `ssr-render` (a root
with an index page and five siblings, no loader), with a static handler built
once per tree as the application builds it; the second row adds a loader to
the root and to the page. Rounds alternate between the routers, and each row
quotes the median of the rounds' mean time per request.

With `REACT_ROUTER_ROOT`, before timing, the bench checks that both routers
answer 25 URLs alike over two trees (ranking of static and dynamic segments,
an optional segment, a splat, a static segment beside an optional one, an
encoded slash, case-insensitive paths, trailing slashes, an index route, a
loader error under a nested boundary, a redirect, a `data(..., 404)`, an
unmatched URL, and an error thrown two levels below its boundary): the same
status, matched route ids, params, pathnames, loader data and errors.

## Last result

2026-12-14, on a Linux x64 container, Bun 1.4.5, the workspace's React and
React DOM 19.3.1 in every row, `NODE_ENV=production`, one pinned CPU,
`ROUNDS=5`, React Router 7.18.1:

| Measure | React Router 7.18.1 | router | bound |
| --- | --- | --- | --- |
| React and React DOM alone, gzip | 65.1 KiB | 65.1 KiB | |
| client router, kept API, added gzip | +34.9 KiB | **+12.8 KiB** | 14 KiB |
| the same, application without locales | | +12.0 KiB | |
| `createBrowserRouter` and `RouterProvider` alone, added gzip | +33.5 KiB | +8.4 KiB | |
| core alone, without React bindings, added gzip | | +7.7 KiB | |
| server match-and-load, six routes | 6.96 µs | **2.04 µs** | 7 µs |
| server match-and-load, six routes, two loaders | 14.51 µs | 2.64 µs | |
| match-and-load parity | | 25/25 URLs | |

Both bounds hold. Without `REACT_ROUTER_ROOT`, the same run quoted 2.15 µs for
the six routes.
