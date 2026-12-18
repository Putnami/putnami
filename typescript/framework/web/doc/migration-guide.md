# Migration Guide: React v1 to v2

## 0.7: a preloaded module brings `createReactApplication`

The generated `.react-application.gen` module exports `createReactApplication(config)`, and `react()` builds the application from it with the options it received and the configuration it resolved. A `preloadedModule` that names only the default export, such as `{ default: reactApplication }`, serves an application built without them: `react({ compression: false })` and every other option are ignored. Pass the generated module itself (`preloadedModule: await import('./.gen/src/app/.react-application.gen')`), or at least its `createReactApplication` export. The server logs a warning naming `createReactApplication` when a module lacks it.

## After 0.7.1: a route group's layout nests, and its routes' ids name the group

A `layout.tsx` in a route group folder such as `(chat)/` used to replace the root layout. It now nests inside the layouts above it and wraps the pages of its group only; its `.secure()` and other middleware guard its group only, and the group's `error.tsx` and `not-found.tsx` belong to the layout of their folder.

A route group that holds a layout, at any depth, now has a node of its own in the route tree, so the ids of the routes below it name the group: `(app)/dashboard/layout.tsx` is `root-(app)-dashboard-layout`, no longer `root-dashboard-layout`, and its page `root-(app)-dashboard-page`. A `useRouteLoaderData(routeId)` call that names such a route takes the new id. The not-found catch-all of a folder under a group names the group as well: `(misc)/admin/not-found.tsx` is `root-(misc)-admin*-page`, no longer `root-admin*-page`. Other ids under a group without any layout do not change.

A group's `not-found.tsx` answers unknown URLs outside the group's layout when the root's, or an outer folder's, answers the same URLs: one catch-all answers a URL prefix, the outermost page's within a scan root. It still renders, inside its layout, for the 404 a loader of its group throws.

A page render runs the middleware of the layouts the router renders for its request, root first, then the page's own: a group's section layout that matches a URL, such as one without an index page or one that shadows a page outside the group, runs its `.secure()` for it.

The server cache key of a group layout's loader is its URL followed by `#` and its route with the group, such as `/#/(chat)`, apart from the root layout's: an eviction pattern that names the URL with a trailing `*`, such as `loader:/dashboard*`, still evicts it.

This guide helps you migrate from React v1 to v2 in Putnami. The v2 release includes significant improvements to routing, SSR, and client-side features.

## Router API of its own (breaking)

`@putnami/web` runs on a router of its own and no longer depends on React Router: hooks, components and types carry the framework's own types, and `react-router` is not imported by an application.

### Removed hooks

| Removed | Use instead |
|---------|-------------|
| `useSubmit` | `useFetcher().submit`, or `<Form>` |
| `useOutletContext`, `useOutlet` | A React context around `<Outlet />` (it takes no props), or `useRouteLoaderData(routeId)` |
| `useBlocker`, `useBeforeUnload` | A `beforeunload` listener in a `useEffect`; blocking an in-app navigation is not offered |
| `useNavigationType` | Not offered; `useNavigation()` gives the state of a navigation in flight |
| `useResolvedPath`, `useFormAction`, `useLinkClickHandler` | `<Link to>` and the `action` of `<Form>`, which resolve relative paths themselves |
| `useRoutes` | File-based routes |

### Types from `@putnami/web`

`Location`, `To`, `Params`, `Path`, `NavigateFunction`, `NavigateOptions`, `SubmitOptions`, `Fetcher`, `FetcherWithComponents`, `FormProps`, `PathMatch`, `Revalidator`, `ErrorResponse`, `LoaderFunction`, `ActionFunction`, `ShouldRevalidateFunction`, `RouteObject`, `RouteMatch` and `RouterState` are exported by `@putnami/web`. An application that imported them from `react-router` switches:

```ts
// Before
import type { Location, To } from 'react-router';
// After
import type { Location, To } from '@putnami/web';
```

### Submission without revalidation

`defaultShouldRevalidate: false` makes a submission skip the page's loaders. It applies to `fetcher.submit`, `useFetcher().Form`, `Form`, `Link` and `navigate`. React Router 7.14 named it `unstable_defaultShouldRevalidate`; use the name without the prefix.

### Options and fields no longer typed

The framework's types leave out what its router will not keep:

- `fetcher.reset()`: load or submit again instead.
- `formEncType`, `json` and `text` on a fetcher: read `formData` of a form submission. A JSON or text submission exposes no body while it runs; keep the value you submitted in the component's state.
- `useFetcher<typeof loader>()`: name the data type, `useFetcher<Data>()`; the data is no longer inferred from a loader.
- `viewTransition` and `flushSync` on `navigate`, `Link` and `Form`: no replacement.
- `discover`, `mask` and `prefetch="viewport"` on `Link`: use `prefetch="intent"` or `"render"`.
- `formEncType`, `json` and `text` on `useNavigation()`: read `formData` of a form submission.

### Submissions send form fields

A submission sends form fields, URL-encoded or multipart: `SubmitOptions.encType` takes `application/x-www-form-urlencoded` or `multipart/form-data`, and `fetcher.submit` takes a form, a submit button or input, a `FormData`, a `URLSearchParams` or a record of strings. The `JsonValue` type is gone. A JSON or text submission, `encType: 'application/json'` or `'text/plain'` on a call, a `<Form>` or a submit button's `formEncType`, is refused with an error. Post a `FormData`, and parse it in the action:

```ts
// Before
fetcher.submit({ ids: [1, 2] }, { method: 'post', encType: 'application/json' });
// After
const body = new FormData();
body.set('ids', JSON.stringify([1, 2]));
fetcher.submit(body, { method: 'post' });
```

### React Router leaves the dependencies

`@putnami/web` no longer depends on `react-router`. The router it runs keeps the API listed above and React Router's behavior for it: route matching and ranking, revalidation, fetchers, scroll restoration and error boundaries. An application that imported `react-router` itself declares it as its own dependency, and its components do not read the framework's router.

A history entry's state is `{ usr, key }`: an application that read `history.state.idx`, which React Router wrote, no longer finds it. The hydration payload and the generated client change: rebuild the application, as for any release of `@putnami/web`. A generated route no longer carries `hydrateFallbackElement`, and `RouteObject` drops it: the router loads a page's lazy routes before it hydrates.

### One data request per navigation

A client navigation and a revalidation load every matched route's data in one request to the page's path with the `.data` suffix (`/_root.data` for the root page), which names the routes in the `X-Putnami-Loader` header and answers them keyed by route id. The loader endpoints, a page's `<path>.json` and a layout's `<layout path>-layout.json`, are gone: a route of the application may answer `<path>.json` again. A client that fetched those endpoints itself reads its route's entry:

```ts
// Before
const data = await (await fetch('/w/acme-layout.json', { headers: { 'X-Putnami-Loader': '1' } })).json();
// After
const answers = await (await fetch('/w/acme/settings.data', { headers: { 'X-Putnami-Loader': 'root-w-workspace-layout' } })).json();
const data = JSON.parse(answers['root-w-workspace-layout'].body);
```

Each loader still runs under its own route's middleware, and a route its middleware refuses answers that refusal alone. The answer is `Cache-Control: private, no-store`: a loader's HTTP cache options (`maxAge`, `etag`, `cacheControl` and the rest) no longer cache a client navigation, while its `ttl` still caches its result on the server. A `Link` with `prefetch` loads the route modules only and no longer warms the page's data. A path ending in `.data` is the data route of the page it names: an application route such as `/export.data` beside a page `/export` shadows that page's data route, or is shadowed by it, depending on which registers first, so move such a route. The generated client attaches `routeLoaderHandler(routeId)` in place of `pageLoaderHandler()` and `layoutLoaderHandler(pattern)`, which are removed: rebuild the application.

## Overview of Changes

### Breaking Changes

1. **Router Parameter Matching**: Fixed behavior for nested parameter routes (e.g., `/docs/[package]` vs `/docs/[package]/[topic]`)
2. **Path Normalization**: Trailing slashes are now automatically normalized
3. **React Router Upgrade**: Upgraded from `7.10.1` to `7.12.0`
4. **Generator API**: `ReactApplicationGenerator` now properly implements `addError()` method

### New Features

1. **Prefetching**: New `Link` component with intelligent prefetching (`intent`, `render`, `none`)
2. **Route Tree Utilities**: Shared utilities for consistent route ID generation
3. **Suffix Pattern Support**: Router now supports parameter routes with suffixes (e.g., `/users/[id].json`)
4. **Enhanced Type Safety**: Better TypeScript types for hydration data

## Step-by-Step Migration

### 1. Update Dependencies

Update your `package.json`:

```json
{
  "dependencies": {
    "@putnami/web": "workspace:*"  // or latest version
  }
}
```

Then run:
```bash
bun install
```

### 2. Update Router Usage

If you're using manual route configuration, no changes are required. However, the router now handles nested parameter routes more accurately.

**Before (v1):**
```typescript
// /docs/[package] might incorrectly match /docs/[package]/[topic]
router.add('/docs/[package]', 'package-handler');
router.add('/docs/[package]/[topic]', 'topic-handler');
```

**After (v2):**
```typescript
// Now correctly distinguishes between routes
router.add('/docs/[package]', 'package-handler');
router.add('/docs/[package]/[topic]', 'topic-handler');
// /docs/core -> matches package-handler only
// /docs/core/config -> matches topic-handler
```

### 3. Update Link Components

A `Link` imported from `react-router` throws while it renders under the framework's own router, which is no React Router, so the page shows its error boundary: use the `Link` of `@putnami/web`:

**Before (v1):**
```tsx
import { Link } from 'react-router';

<Link to="/about">About</Link>
```

**After (v2):**
```tsx nocheck
import { Link } from '@putnami/web';

// Prefetch on hover/focus (default: 'none')
<Link to="/about" prefetch="intent">About</Link>

// Prefetch immediately on render
<Link to="/about" prefetch="render">About</Link>
```

### 4. Update Error Boundaries

If you're using the generator's `addError()` method, it now works correctly:

**Before (v1):**
```typescript
// addError() was not implemented
generator.addError('error.tsx'); // No-op
```

**After (v2):**
```typescript
// addError() now properly generates error boundary routes
generator.addError('error.tsx'); // Generates .reactError() call
```

### 5. Handle Path Normalization

Trailing slashes are now automatically normalized:

**Before (v1):**
```typescript
// /docs/ and /docs might be treated differently
router.find('/docs/'); // Might not match /docs route
```

**After (v2):**
```typescript
// Trailing slashes are normalized
router.find('/docs/'); // Automatically matches /docs route
router.find('/docs');  // Same result
```

### 6. Update Type Definitions

If you're accessing hydration data directly, use the new type:

**Before (v1):**
```typescript
const hydrationData = (window as any).__staticRouterHydrationData;
```

**After (v2):**
```typescript nocheck
// Type is now properly defined
const hydrationData = window.__staticRouterHydrationData;
// hydrationData is typed as StaticRouterHydrationData | undefined
```

## Adopting render modes (SSG / ISR / islands)

The render-mode APIs are **additive** — existing SSR pages keep working
unchanged. Opt in per route:

- Add `.static()` to a `page()` to pre-render it (SSG). See
  [Rendering Modes](./rendering-modes.md).
- Add `{ revalidate }` for ISR; enumerate dynamic params with `{ paths }`.
- Add `loader().static()` to run a loader at build and bake its data in.
- Move interactivity into `*.island.tsx` files (`island().load(strategy)`).

**Behaviour change to know about:** a `.static()` page is served as
zero-JavaScript HTML — it does **not** receive full-page client-side hydration.
Interactivity on a static page must come from islands. SSR pages are unaffected
and keep full-page hydration. A `.static()` route that reads request data
(`ctx.user`, headers, query, cookies) now fails the build with a
`StaticRenderViolation` instead of silently rendering per request — drop
`.static()` to keep it as SSR.

Each build also writes `.gen/putnami-web-manifest.json`; commit a baseline and
run `putnami-web-manifest-diff` in CI to review rendering changes.

## Testing Your Migration

1. **Test Route Matching**: Verify that nested parameter routes work correctly
2. **Test Path Normalization**: Ensure routes with/without trailing slashes work
3. **Test Prefetching**: Verify that link prefetching works as expected
4. **Test Error Boundaries**: Ensure error boundaries are properly registered
5. **Test Render Modes**: Verify static routes serve pre-rendered HTML and islands hydrate

## Common Issues

### Issue: Routes not matching after upgrade

**Solution**: Check that your route definitions don't rely on the old (incorrect) matching behavior. Nested parameter routes should now work correctly.

### Issue: Hydration errors

**Solution**: Ensure your server and client are using the same version of `@putnami/web`. The hydration data type has been improved for better type safety.

### Issue: Prefetching not working

**Solution**: Make sure you're using the `Link` component from `@putnami/web`. A `Link` from `react-router` throws while it renders under the framework's router, so the page shows its error boundary.

## Need Help?

- Check the [Troubleshooting Guide](./troubleshooting.md)
- Review the [API Reference](./api-reference.md)
- See [Advanced Patterns](./advanced-patterns.md) for migration examples
