# Web owns its router

## Decision

`@putnami/web` replaces React Router with a router of its own, in the browser
and on the server. Go: the prototype under
[`bench/router-prototype`](../../bench/router-prototype/README.md) holds both
bounds the decision set before it was measured.

| Measure | Bound | Prototype | React Router 7.14.2 | React Router 7.18.1 |
| --- | --- | --- | --- | --- |
| client router of the kept API, gzip added to React and React DOM | 14 KiB | 8.3 KiB | 34.3 KiB | 34.9 KiB |
| server match-and-load, six-route page of `bench/ssr-render` | 7 µs | 1.5 to 1.6 µs (1.4 to 2.4 over the pinned runs) | 23.8 µs | 7.9 µs |

The client bound was set at 10 KiB before the prototype was measured, and the
prototype holds it; the owner raised it to 12 KiB once the router core, with
the parity its reviews required (fragment-step errors, failed lazy modules,
fetcher owners and submissions to a failed module), weighed 10.1 KiB behind
the prototype's React bindings, since the real bindings carry more than the
prototype's. The owner raised it again to 14 KiB once the router core with
its own React bindings weighed 12.5 KiB by the bench, leaving room for the
framework code the swap adds. 14 KiB still removes three-fifths of React
Router's 34.9 KiB, and the 12.5 KiB measured almost two-thirds. The server
bound stays at 7 µs.

Two runs on one host, one per React Router version, each with the prototype
beside it: 4-vCPU Intel Xeon @ 2.10 GHz Linux container, Bun 1.4.5, the
workspace's React and React DOM 19.3.1 in every row, the client build's
flags, gzip -6, one pinned CPU, medians of five alternated rounds. The
prototype answers 25 URLs as React Router does (status, matched routes,
params, pathnames, loader data and errors), and its smoke run hydrates a
page, a failed loader and a 404 from a server render, then navigates,
revalidates, submits and steps back in a DOM.

The 8.3 KiB is a lower bound: it weighs the kept API, not the framework's code
around it (i18n route aliases, navigation events, hot updates, prefetch), and
the prototype's README lists the React Router behaviors it leaves out. The
router core with its React bindings, which carry them, weighs 12.8 KiB, which
leaves about 1.2 KiB under the bound. The client of an application without
locales is built without the locale code (`ssr/generator/localized-build.ts`),
and there the router weighs 12.0 KiB.

The replacement lands in steps, which this record names by role: the API cut
makes the public router API Putnami's own while it still runs on React
Router; the router core matches, navigates, loads and submits without React;
the React bindings put the kept API on that core; the swap runs the framework
on it and drops React Router; the one data request per navigation then
replaces the per-route loader endpoints.

No consumer imports `react-router` or uses the hooks the router drops: no
project of this repository or of Putnami/cloud does. The public API still
changes: the API cut removes the dropped hooks and carries the renames of React
Router's types to Putnami types.

### The router API kept

Public, exported by `@putnami/web` (the API cut declares them in the spec
`web-application-delivery`):

- Components: `Link` (with `relative`, `replace`, `state`,
  `preventScrollReset`, `reloadDocument` and `defaultShouldRevalidate`),
  `Form`, `Outlet`.
- Hooks: `useLocation`, `useParams`, `useNavigate` (with `relative`),
  `useNavigation`, `useSearchParams` (its setter takes a value or a function
  of the current params), `useMatch`, `useLoaderData`, `useRouteLoaderData`,
  `useActionData`, `useRouteError`, `useRevalidator`, `useFetcher` (with
  `load`, `submit`, `Form`, `state`, `data`).
- `isRouteErrorResponse`.

Internal, used by the framework alone: `createBrowserRouter`,
`RouterProvider`, `createStaticHandler` and the static provider, `useHref`,
`useInRouterContext`, `matchRoutes`, `generatePath`, `parsePath`,
`createPath`, `data`, `redirect`, `redirectDocument`, and the router's
contexts.

Behavior kept:

- Route objects keep their shape: `id`, `path`, `index`, `caseSensitive`,
  `children`, `loader`, `action`, `shouldRevalidate`, `lazy`, `element`,
  `errorElement`, `Component`, `ErrorBoundary`, `handle`. Matching keeps
  React Router's ranking, which splits an optional segment into a branch with
  it and one without (`about` beside `:lang?/about` matches `/about`),
  splats, case-insensitive paths and decoding.
- Revalidation as React Router does it: a navigation to the current URL runs
  every loader again, `useRevalidator().revalidate()` leaves
  `useNavigation()` idle, a lazy route module loads once and one that fails
  to load renders its nearest boundary, and a fetcher whose component
  unmounts still finishes its submission and the page's revalidation. A
  navigation that starts or commits behind a fetcher's action loads every
  loader again, and a fetcher's reload that read behind an older action never
  overwrites one that read behind a newer one.
- Scroll restoration per history entry, entries the browser makes for an
  in-page `#` link included.
- Fragment steps, as the spec's `fragment-history-steps` requires: a back or
  forward step whose path and query are unchanged and whose fragment is
  changed, added or dropped keeps the loaded data, its errors and its
  matches, and runs no loader, unless a route's `shouldRevalidate` returns
  true, and then that route's alone. The exception is a step taken while an
  action's revalidation is still unseen and a route asks to reload: it
  reloads every route that allows it, as React Router does. A link that only adds or changes the
  fragment keeps the data without asking `shouldRevalidate`, as React Router
  does. The back or forward rule is stricter than React Router's
  `isHashChangeOnly`, which reloads a step that drops the fragment. The
  router does what `fragment-steps.ts` does today, so that file goes.
- One loading call per navigation and per revalidation: the router hands the
  matches it loads to one framework-supplied function (`loadMatches` in the
  prototype) that answers each route's result, so the router core takes the
  one-request endpoint that follows the swap without another change.

### The router API dropped

The ten re-exported hooks no consumer uses: `useBlocker`, `useBeforeUnload`,
`useRoutes`, `useOutlet`, `useOutletContext`, `useNavigationType`,
`useLinkClickHandler`, `useResolvedPath`, `useFormAction`, `useSubmit`. Path
resolution stays inside the router, where the framework's `Link` and its
prefetch read it today through `useResolvedPath`. Also React Router's view
transitions, middleware, client loaders, `HydrateFallback`, `<Await>`, and
its `UNSAFE_` and `unstable_` exports, which no Putnami code reads once the
router is its own.

### Submission without revalidation

A submission runs the page's loaders again after its action, unless it says
`defaultShouldRevalidate: false`: on `fetcher.submit`, `useFetcher().Form`,
`Form`, `Link` and `navigate`. On a navigation it applies to the routes that
stay; new routes always load. A route's `shouldRevalidate` still decides, and
receives that value as `defaultShouldRevalidate`. Putnami/cloud posts with it
(`InPlaceForm` with `revalidate={false}`, the invitation preview), so its
name and meaning stay. React Router 7.14.2, the lower end of the range
`@putnami/web` declared when this was measured, names it
`unstable_defaultShouldRevalidate`; 7.18.1, the version the workspace
installed then, names it as Putnami/cloud writes it.

### Hydration payload

The prototype reads the payload the server writes today, and the swap may change
it, since an application rebuilds with that change. What stays is its
content: `loaderData` and `actionData` keyed by route id, and `errors` keyed
by the id of the boundary that renders them, a route error response as its
own fields `{ status, statusText, internal, data }` and an error as
`{ message, status }` (`sanitizeErrors` in `src/ssr/page.renderer.ts`).
`isRouteErrorResponse` reads a response error by that shape, as React Router
does, and the router turns `{ message }` back into an `Error`. Route ids keep
their generated values (`root-layout`, `...-page`). A page hydrates without
running a loader when every route above its first error boundary has its
data; an unmatched URL hydrates the 404 the server rendered at the root.

### Data endpoints

Through the swap the loader endpoints stayed as they were: a page's loader
answered at `<path>.json`, a layout's at `<pattern>-layout.json`. They are
gone: a client navigation and a revalidation send one GET to the page's path
with the `.data` suffix and the request's query string, the root page's to
`<basename>/_root.data`, aborted with its navigation. A `.data` path always
reaches this endpoint, under a catch-all route too, so `<page>.data` paths
are reserved. `X-Putnami-Loader` names the route ids it loads, URL-encoded
and separated by commas; without the header, every matched route with a
loader answers. The answer is a JSON object keyed by route id, each entry the
status, headers and body that route's own request answered. It always carries
`Cache-Control: private, no-store` and `Vary: X-Putnami-Loader`, whatever an
entry holds, so a loader's HTTP cache options no longer cache a client
navigation; each route's cookies go on the answer itself, and a route's
server error becomes its status. Each route runs under its own middleware, in
a context of its own with its own match's params, so a route its middleware
refuses answers that refusal and its loader never runs
([Data and request security remain server-authoritative](data-and-request-security-remain-server-authoritative.md)).
A link's prefetch loads the route's modules and requests no data. An action
is a POST to the page's path with `X-Putnami-Action` and the CSRF token. The
client reads redirects through `X-Putnami-Redirect`, and a document redirect
reloads the page.

## Why

React Router is most of the client JavaScript `@putnami/web` adds over React
alone, and a third of an SSR page's process time. Its data router core does
not tree-shake: `createBrowserRouter` and `RouterProvider` alone add
32.9 KiB, the prototype's 7.2 KiB. Keeping it also costs upkeep:
`production-builds.ts` exists because its exports select its development
build, `static-handler.cache.ts` overrides its router through a prototype,
`fragment-steps.ts` works around its revalidation, and the client reads four
`UNSAFE_` exports and an `unstable_pattern` that moved across 7.x minors.

## How the bounds are held

- Until the router ships, each step that grows it measures its client with
  the prototype's bench, pointed at its own module:
  `ROUTER_CLIENT_ENTRY=<module> bun run bench/router-prototype/bench.ts`.
  The bench fails when the module misses a name of the kept API
  (`bench/router-prototype/client.ts` lists them), so a partial module cannot
  quote a pass. The router core, which has no React, measures itself behind
  the prototype's React bindings: `ROUTER_CORE_ENTRY=<module>` replaces the
  prototype's `router.ts` under its `react.tsx`, and the kept API so built is
  weighed against the one 14 KiB bound. The React bindings then measure
  their own module with the core against the same bound. Each pull request
  quotes its row. The bench also weighs the core alone, from a module that
  imports no React, for information only (5.7 KiB for the prototype's).
- Until the router ships, the server side is measured the same way:
  `ROUTER_SERVER_ENTRY=<module>` points the bench's server rows and its
  parity check at a module that exports `createStaticHandler`, `data` and
  `redirect`, and the step quotes the six-route row against 7 µs beside
  React Router's from the same run. `bench/ssr-render` times a whole page
  render, not the match-and-load.
- Once the router ships with the swap, no gate holds either bound by itself.
  The client side is held by
  `typescript/framework/web/test/ssr/sample-client-bundles.test.ts`, which
  fails a route of the `03-web` sample whose client JS grows more than 5 %
  over `typescript/samples/03-web/web-manifest.baseline.json`; the swap
  lowers that baseline to the bytes it measures. Its 5 % tolerance lets a
  route grow by about 4 to 5 KiB gzip before it fails, so it catches a large
  regression, not every byte past the 14 KiB bound: each change that grows
  the router quotes the bench's row as well. And the decision the swap records holds React
  Router out of the dependencies with a check. The server time depends on
  the machine and no gate runs it: a change on the routing path quotes the
  bench's server row, as `bench/ssr-render` asks of a change on the render
  path.

## What would reopen it

- The replacement, once it carries the framework's routes, i18n aliases,
  navigation events, hot updates, the one data request per navigation and the
  behaviors the prototype leaves out, weighs more than 14 KiB gzip in the
  client by the bench above, or its match-and-load takes more than 7 µs on
  the six-route page.
- An application needs a dropped capability (blocking a navigation, view
  transitions, streamed `<Await>` data) that the framework cannot offer
  without React Router.
- React Router ships a data router whose kept API tree-shakes under 14 KiB
  gzip.
