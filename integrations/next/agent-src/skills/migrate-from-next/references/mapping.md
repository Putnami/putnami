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
| Layouts that read only `children`, a `metadata` title | mechanical | [pages.md](pages.md) |
| Root layout, layout server reads, other metadata | guided | [pages.md](pages.md) |
| Server actions (`"use server"` modules) | guided | [Server actions](#server-actions) |
| next-auth | rewrite | [auth.md](auth.md) |
| Middleware with a matcher | guided | [middleware.md](middleware.md) |
| `next/link`, `next/image`, `next/form`, `next/script` | mechanical | [next/navigation](#nextnavigation-nextlink-and-friends) |
| `next-intl` | mechanical / guided | [next-intl](#next-intl) |
| `next/navigation` hooks | mechanical | [next/navigation](#nextnavigation-nextlink-and-friends) |
| `process.env` in code a page reaches | mechanical / guided | [Client process.env](#client-processenv-and-base-path) |
| A base path | guided | [Client process.env](#client-processenv-and-base-path) |
| `fetch(url, { next: { revalidate } })` | mechanical | [fetch cache](#fetch-cache) |
| Imports a move breaks, relative or through the app's alias | mechanical | `migrate` rewrites them ([tooling.md](tooling.md)) |
| Paths read from the working directory | guided | [services.md](services.md#build-time-database-migrations) |
| `useRef<T>()` with no argument | mechanical | [tooling.md](tooling.md) |
| `import "server-only"` | mechanical | [services.md](services.md) |
| Vercel and Next.js services | guided | [services.md](services.md) |
| Package manager, lint, TypeScript, Tailwind | guided | [tooling.md](tooling.md) |

**No counterpart**, to list apart in the plan: the Pages Router, parallel and
intercepting routes, `template.tsx`, `default.tsx`, `global-error.tsx`, `next/cache`, `next/og`,
generated `sitemap`, `robots` and `manifest`, the `i18n`, `images` and
`reactCompiler` keys of `next.config`, auth libraries other than
next-auth, inline `"use server"` functions, PostCSS plugins other than
Tailwind, Sass, image optimization, the React Compiler.

## Route handlers

- Rule: the handler body stays a function of a standard `Request` that
  returns a `Response`; the export becomes an endpoint that calls it:

  ```ts
  async function handleGET(request: Request) { /* body unchanged */ }
  export const GET = endpoint().handle((ctx) => handleGET(ctx.req));
  ```

  A handler under `/api` moves from `app/api/<path>/route.ts` to
  `src/api/<path>/route.ts`, route groups and the `api` segment dropped,
  and `main.ts` mounts `api({ prefix: '/api' })`, so no URL changes. A
  handler outside `/api` moves to `src/routes/<path>/route.ts`, which a
  second `api()` serves without prefix:

  ```ts
  .use(api({ prefix: '/api' }))
  .use(api({ scanPath: resolve(import.meta.dir, 'routes') }))
  ```

  A returned `Response` is sent as is, a stream included, with its status
  and headers. `handleGET` stays exported: code that called the route's
  `GET` calls it, and `migrate` rewrites such an import to
  `import { handleGET as GET }`.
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
- The files beside a route under `/api` that are not routes (`schema.ts`,
  a contract, `route.test.ts`) land beside its counterpart, which the
  router ignores, and those of another folder under `src/app/`: they move
  with it when nothing left in the app imports them, and are copied
  otherwise. A file the router would read as a route, such as `get.ts`,
  goes under `src/lib/`. Two modules with one counterpart, such as
  `util.ts` of two route groups' `api` folders, and a route under a hidden
  directory such as `.well-known`, which the routers skip, are listed under
  "No counterpart" and never moved: rename the one, serve the other from
  `main.ts`. So is a page of a parallel slot or an intercepting route.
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

- `useRouter`, `usePathname`, `useSearchParams` and `useParams`:
  `migrate` imports them from `src/lib/navigation.ts`, which it writes once, over `useNavigate()` and `useLocation()` of
  `@putnami/web`; an import of another export of `next/navigation`, such as
  `notFound()` or `redirect()`, stays a guided step: throw a 404 or a
  redirect from the loader. Next.js followed the `history.pushState` and
  `replaceState` calls the app makes itself; the Putnami router does not
  ([gaps.md](gaps.md)): a module that calls one imports `src/lib/history.ts`,
  which `migrate` writes once and which makes the router follow them as a back
  or forward step: the loaders run again, the page scrolls to the top, and the
  app's own `popstate` listeners run. Where one of these shows, such as a query
  kept in step while the user scrolls, call `useNavigate()` with
  `preventScrollReset` in place of `history`.
  `router.refresh()` → `useRevalidator().revalidate()`
  of `@putnami/web`, which reruns the route's loaders; a redirect the
  middleware made on a page load must live in the loader too, since a
  revalidation's `.data` requests pass the middleware.
- `Link` with `href` → `Link` of `@putnami/web` with `to`, which takes an
  external URL too; `prefetch={false}` → `prefetch="none"`, `prefetch` →
  `"intent"`, which loads the target's code on hover or focus;
  `scroll={false}` → `preventScrollReset`. A module that passes the component
  or its props on, such as a wrapper, or gives it an `href` that is no literal
  or template, an object maybe, imports
  `src/lib/link.tsx` in place of `next/link`: written once, it takes the props
  of `next/link`. `as`, `locale`, `onNavigate` and `legacyBehavior` have no
  counterpart: `migrate` lists each. `useLinkStatus()` → `useNavigation()`.
  `next/image` → `<img loading="lazy">`. `<Form action>` → `<form
  action>`. `<Script>` → `Script` of `@putnami/web`, its host added to the
  page CSP ([services.md](services.md)).

## Client process.env and base path

- Next.js inlined `NEXT_PUBLIC_*` and the `env` of `next.config` in the
  client bundle, at module level too. Declare each such value under
  `putnami.react.public` in `conf/.env.yaml`: the build inlines it where
  the code reads `process.env.<name>`, at module level too. The plan names
  the values and the modules that read them; `migrate` leaves those reads
  as written.
- Next.js read those values from the environment of the build. Putnami does
  not: a public value is the literal `conf/.env.yaml` holds, since the build is
  cached on that file, and a value that came from a variable would serve the
  bundle of another environment. Choose by what changes the value. The same in
  every environment: write it in the file. Different per environment, or set by
  who deploys: return it from the loader of the root layout, which reads the
  environment of the server on each request, so one build serves them all.
  Needed at module level, by code no loader reaches: have the pipeline write
  the file before `putnami build`.
- Any other `process.env` read throws `process is not defined` in the
  browser. A Putnami page renders on the client too: in every module a
  page, a layout or a `"use client"` module reaches, `migrate` guards it with
  `typeof process === "undefined" ? undefined : process.env.X`, and a value
  the browser needs comes from a loader. The build of the client bundle
  warns of each unguarded read, with its file and line: fix each.
- A base path (`NEXT_PUBLIC_BASE_PATH` or the like) is dropped, unless the
  app must keep serving under a prefix.

## next-intl

`next-intl` is `use-intl`, its core, with the wiring of Next.js around it.
`migrate` imports `use-intl` in its place, at the same version: the hooks
(`useTranslations`, `useLocale`, `useFormatter`) and types keep their names,
and `NextIntlClientProvider` becomes `IntlProvider`, which takes `locale`,
`messages` and `timeZone` as props. By hand:

- The request configuration, `i18n/request.ts`, and the plugin of
  `next.config` go: the root layout, or its loader, gives `<IntlProvider>` the
  locale and the messages that file returned.
- `getTranslations()` and the other functions of `next-intl/server`:
  `createTranslator({ locale, messages, namespace })` of `use-intl/core` in a
  loader.
- `next-intl/routing`, `next-intl/navigation` and `next-intl/middleware`: the
  localized routes of `@putnami/web`, or the app's own links and a middleware.

## fetch cache

`fetch(url, { next: { revalidate: N } })` → `fetchWithRevalidate(url, N)`,
an in-memory cache of successful GET answers, written once per app.
`next.tags`, `revalidateTag` and `cache: "force-cache"` are reported, not
rewritten.
