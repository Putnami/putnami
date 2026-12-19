# Mapping, Next.js App Router to Putnami TypeScript

One row per construct. Kind: **mechanical**, a codemod of `putnami next
migrate` does it; **guided**, a rule that needs a judgment, which `migrate`
lists as left by hand; **rewrite**, a module written once per app. `putnami
next plan` names the row of each file it lists.

| Construct | Kind | Rule |
|---|---|---|
| `app/**/route.ts` route handlers | mechanical | [Route handlers](#route-handlers) |
| A handler returning a Fetch `Response`, a stream included | mechanical | [Route handlers](#route-handlers) |
| Route segment config (`maxDuration`, `dynamic`, `runtime`, `revalidate`) | mechanical | [Route handlers](#route-handlers) |
| A handler reading a large body (`formData()`, files) | guided | below |
| `NextResponse.redirect`, `redirect()` | mechanical / guided | [Redirects](#redirects) |
| Pages, `error.tsx`, `not-found.tsx` | mechanical | [pages.md](pages.md) |
| Async pages, `params`, `searchParams`, `next/headers` | guided | [pages.md](pages.md) |
| Root, group and nested layouts, metadata | guided | [pages.md](pages.md) |
| Server actions (`"use server"` modules) | guided | [Server actions](#server-actions) |
| next-auth | rewrite | [auth.md](auth.md) |
| Middleware with a matcher | guided | [middleware.md](middleware.md) |
| `next/link`, `next/image`, `next/form`, `next/script` | mechanical | [next/navigation](#nextnavigation-nextlink-and-friends) |
| `next/navigation` | guided | [next/navigation](#nextnavigation-nextlink-and-friends) |
| `process.env` in client modules | mechanical | [Client process.env](#client-processenv-and-base-path) |
| A base path | guided | [Client process.env](#client-processenv-and-base-path) |
| `fetch(url, { next: { revalidate } })` | mechanical | [fetch cache](#fetch-cache) |
| Imports a move breaks, relative or through the app's alias | mechanical | `migrate` rewrites them ([tooling.md](tooling.md)) |
| Paths read from the working directory | guided | [services.md](services.md#build-time-database-migrations) |
| `useRef<T>()` with no argument | mechanical | [tooling.md](tooling.md) |
| `import "server-only"` | mechanical | [services.md](services.md) |
| Vercel and Next.js services | guided | [services.md](services.md) |
| Package manager, lint, TypeScript, Tailwind | guided | [tooling.md](tooling.md) |

**No counterpart**, to list apart in the plan: the Pages Router, parallel and
intercepting routes, `template.tsx`, `default.tsx`, `next/cache`, `next/og`,
generated `sitemap`, `robots` and `manifest`, the `rewrites`, `redirects`,
`headers` and `i18n` keys of `next.config`, auth libraries other than
next-auth, inline `"use server"` functions, PostCSS plugins other than
Tailwind, Sass, image optimization, the React Compiler.

## Route handlers

- Rule: the handler body stays a function of a standard `Request` that
  returns a `Response`; the export becomes an endpoint that calls it:

  ```ts
  async function handleGET(request: Request) { /* body unchanged */ }
  export const GET = endpoint().handle((ctx) => handleGET(ctx.req));
  ```

  The file moves from `app/<path>/route.ts` to `src/api/<path>/route.ts`,
  route groups dropped. When every handler was under `/api`, drop that
  segment and `main.ts` mounts `api({ prefix: '/api' })`, so no
  URL changes. A returned `Response` is sent as is, a stream included, with
  its status and headers.
- `NextRequest` → `Request`; `request.nextUrl` → `new URL(request.url)`;
  `NextResponse.json` → `Response.json`; `new NextResponse` → `new
  Response`. A handler that takes a second argument gets the route params as
  its signature types them, cast to that type: `{ params:
  Promise.resolve(ctx.params) }` for the promise of Next.js 15, so its `await
  params` keeps working, or `{ params: ctx.params }` for the object of
  Next.js 14. A handler a local list exports (`export { handler as GET }`)
  becomes an endpoint the same way.
- Route segment config is dropped: a long-running server has no function
  timeout, edge runtime or ISR. When `revalidate` cached something that
  matters, cache it explicitly.
- A module beside a route that is not a route (`schema.ts`, `queries.ts`)
  is copied to `src/lib/`, so the router does not see it.
- A route handler outside `/api`, in an app with route handlers under it,
  would be served under `/api` too: the plan lists it under "No
  counterpart". Keep its URL by hand.
- Traps: the body limit is 1 MiB. A handler whose own validation expects a
  larger body (an upload) gets `endpoint().maxBodySize(bytes)` above that
  limit, or it answers 413 before the handler runs. `request.cookies` has
  no equivalent: parse the `cookie` header or read the session. A handler
  re-exported from another module, built by a factory, or destructured
  (`export const { GET, POST } = handlers`), is left as is: wrap it by
  hand. API routes skip the CSRF token check.

## Redirects

- `NextResponse.redirect(new URL(path, request.url))` → `redirect(path,
  307)` of `@putnami/application`, which throws the answer; returning it
  reads the same. Tests accept any 3xx and compare the path and query of
  `Location`.
- `redirect()` of `next/navigation` in a server component: move the check to
  the page's or layout's loader, where `redirect()` works on a full load and
  on a client navigation alike.

## Server actions

- Rule: each exported function of a `"use server"` module becomes a `POST`
  endpoint under `src/api/actions/` with the same checks, and the old module
  becomes a client module that exports functions of the same names and
  signatures, which `fetch` the endpoint. Call sites, `useActionState`
  included, change only their import path.
- When the last argument is a `FormData`, the form is the body; otherwise
  the arguments are a JSON array.
- Traps: arguments and results must survive JSON (no `Date`, no `Map`).
  `redirect()` inside an action does not navigate: return a value and
  navigate in the client. `router.refresh()` after an action: see
  `next/navigation` below. Putnami's own `action()` is a form post bound to
  a page; it fits a `<Form>`, not a function an event handler calls.

## next/navigation, next/link and friends

- `useRouter`, `usePathname`, `useSearchParams`, `useParams` move to a
  small module of the project over `useNavigate()` and `useLocation()` of
  `@putnami/web`. Next.js followed `history.pushState` calls the app makes
  itself; the Putnami router does not, so that module patches `pushState`
  and `replaceState` to emit an event when the app calls them
  ([gaps.md](gaps.md)). `router.refresh()` → `useRevalidator().revalidate()`
  of `@putnami/web`, which reruns the route's loaders; a redirect the
  middleware made on a page load must live in the loader too, since a
  revalidation's `.data` requests pass the middleware.
- `Link` with `href` → `Link` of `@putnami/web` with `to`; an external link
  → `<a>`. `next/image` → `<img loading="lazy">`. `<Form action>` → `<form
  action>`. `<Script>` → `Script` of `@putnami/web`, its host added to the
  page CSP ([services.md](services.md)).

## Client process.env and base path

- Next.js inlined `NEXT_PUBLIC_*` and the `env` of `next.config` in the
  client bundle; the Putnami client bundle replaces only `NODE_ENV`, and any
  other `process.env` read throws `process is not defined` at hydration. In
  each module the client imports, a module-level read is guarded with
  `typeof process === "undefined" ? undefined : process.env.X`; a value the
  browser needs comes from a loader. The build of the client bundle warns of
  each unguarded read, with its file and line: fix each.
- A base path (`NEXT_PUBLIC_BASE_PATH` or the like) is dropped, unless the
  app must keep serving under a prefix.

## fetch cache

`fetch(url, { next: { revalidate: N } })` → `fetchWithRevalidate(url, N)`,
an in-memory cache of successful GET answers, written once per app.
`next.tags`, `revalidateTag` and `cache: "force-cache"` are reported, not
rewritten.
