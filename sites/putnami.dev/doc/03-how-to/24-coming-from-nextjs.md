# Coming from Next.js

You will move a Next.js App Router application to a Putnami TypeScript workspace: its routes, route handlers, server actions, middleware, layouts, navigation, auth and platform services, each to its Putnami counterpart. The mapping below comes from a real migration, the Vercel AI chatbot, whose end-to-end suite passed on both sides with one test changed for timing.

## Map each concept

| Next.js | Putnami |
|---|---|
| `app/**/page.tsx`, `export default function Page()` | `src/app/**/page.tsx`, whose default export is a function component or `page().render(function Page() { ... })` |
| `app/**/layout.tsx` | `src/app/**/layout.tsx`, `layout().render(...)`; its server reads go to a `layout.loader.ts` |
| Route groups `(auth)`, `(chat)` | Route groups, same folder syntax, under `src/app/` |
| A server component that reads data | A `loader.ts` beside the page or layout |
| `app/**/route.ts` with `GET`, `POST` exports | `src/api/**/route.ts` with the same named exports, each an `endpoint()` |
| Server actions (`"use server"`) | `action()` for a `<form>` post; an endpoint and a client stub for a function a component calls |
| `middleware.ts` / `proxy.ts` with a `matcher` | An `http()` middleware, with a test on the path |
| `NextResponse.json(x)` | `json(x)`, or a returned object |
| `NextResponse.redirect(url)` | `redirect(url, 307)` of `@putnami/application`, which throws the answer |
| `next/navigation`: `useRouter`, `usePathname` | `useNavigate()`, `useLocation()` of `@putnami/web` |
| `next/link` | `Link` of `@putnami/web`, with `to` in place of `href` |
| `next/image` | A plain `<img>`; files of `public/` through `staticFiles()` |
| `next/font` | A stylesheet with `@font-face` |
| `export const metadata`, `<html lang>` | `<Title>`, `<Meta>`, `<Lang>` rendered by a layout or page |
| next-auth, Auth.js | Sessions of `@putnami/application` (`setSession`, `useSession`, `deleteSession`), or its `oAuth2()` plugin |
| `process.env.NEXT_PUBLIC_*` in client code | Configuration a loader returns, or an env module the client imports |
| `fetch(url, { next: { revalidate } })` | A cache around `fetch`; see [Caching](/docs/frameworks/typescript/caching) |
| `@vercel/blob` | A `Bucket` of `@putnami/storage` |
| A build script that migrates the database | A plugin's `migrate()` hook, run before the server listens |
| `next dev`, `next build`, `next lint` | `putnami serve`, `putnami build`, `putnami lint` |

## Steps

### 1) Create the workspace and move the code

```bash
putnami init --extension typescript
putnami projects create web --template typescript-web --path apps/web
```

Move `app/` to `apps/web/src/app/` and the shared folders (`components/`, `lib/`, `hooks/`) under `apps/web/src/`, `public/` to `apps/web/public/`, then remove the template's example pages. Point the `@/*` alias at `./src/*` in the project's `tsconfig.json`.

Before the first `putnami install`, pin each direct dependency to the version the old lockfile resolved, with `putnami deps add <package>@<version> --projects web`, and pin the transitive packages too, with `overrides` in the root `package.json` generated from the old lockfile: a fresh resolution can move a transitive package and change the app's behavior. After a change of the overrides, remove `node_modules` and `bun.lock` and install again.

The workspace `tsconfig.json` adds `noImplicitOverride`, `noPropertyAccessFromIndexSignature`, `noImplicitReturns` and `noFallthroughCasesInSwitch` to `strict`. Code written under Next.js's defaults fails the first type-check on them: turn off the ones you need in the project's `tsconfig.json`, and turn each back on once the code passes it.

Keep your Biome config as the workspace's `biome.json`: `putnami lint` runs it, and replaces a pre-commit hook. Re-root its `files.includes` under the project's `src/`, and exclude the generated `schema/` and `infra/` folders of the project, which the build rewrites. Run `putnami lint --no-fix` first, since `--fix` is the default.

### 2) Move the route handlers

A `route.ts` under `src/api/` takes the named exports `GET`, `POST`, `PUT`, `PATCH` and `DELETE`, the Next.js shape. Mount the folder under `/api` with `api({ prefix: '/api' })`:

```ts
// src/api/history/route.ts
import { endpoint } from '@putnami/application';

export const GET = endpoint().handle(async (ctx) => {
  const limit = Number(ctx.queryParams()['limit'] ?? '10');
  return { chats: [], limit };
});
```

A handler that returns a Fetch `Response`, as the AI SDK's `createUIMessageStreamResponse()` does, wraps it in an `HttpResponse` today: a raw `Response` is serialized as `{}`. Pass its headers as an array of pairs, which keeps the content type and the stream's own headers:

```ts nocheck
import { endpoint, HttpResponse } from '@putnami/application';
import { createUIMessageStream, createUIMessageStreamResponse } from 'ai';

const toHttpResponse = (res: Response) =>
  new HttpResponse(res.body ?? undefined, { status: res.status, headers: [...res.headers] });

export const POST = endpoint().handle(async () => {
  const stream = createUIMessageStream({ execute: async () => {} });
  return toHttpResponse(createUIMessageStreamResponse({ stream }));
});
```

The stream reaches the client chunk by chunk. The default request body limit is 1 MiB; an upload route sets its own. API routes skip the CSRF token check; the origin check still applies.

### 3) Move the middleware

`proxy.ts` or `middleware.ts` becomes a middleware registered with `http().use(...)`. Its `matcher` becomes a test on `ctx.url.pathname`; `next()` returns the response, so the middleware can also rewrite headers on the way out. See [HTTP & Middleware](/docs/frameworks/typescript/http-and-middleware).

### 4) Move the server actions

An action a `<form>` posts becomes an `action.ts` beside its page, with `action()` of `@putnami/web`. See [Forms & Actions](/docs/frameworks/typescript/forms-and-actions).

An action a component imports and calls as a function has no direct counterpart: move its body out of the client's reach, expose it as `POST /api/actions/<name>`, and keep a client stub with the same signature at the old import path, so call sites do not change:

```ts nocheck
// src/lib/actions/chat.ts, what the client imports
export async function updateChatVisibility(args: { chatId: string; visibility: string }) {
  const res = await fetch('/api/actions/update-chat-visibility', {
    method: 'POST',
    headers: { 'content-type': 'application/json' },
    body: JSON.stringify(args),
  });
  if (!res.ok) throw new Error((await res.json()).error);
  return res.json();
}
```

### 5) Move pages, layouts and metadata

A page's default export can stay a plain function component, or become `page().render(function Page() { ... })` to take the builder's options; a layout becomes `layout().render(...)`. Putnami renders `<html>`, `<head>` and `<body>` itself: a layout renders their content, and sets the document's language and metadata with `<Lang>`, `<Title>` and `<Meta>`. The work an async server component did, such as reading a cookie or the session, moves to the `loader.ts` beside the page or the `layout.loader.ts` beside the layout. A Next.js file convention such as `opengraph-image.png` becomes a file of `public/` and a `<Meta property="og:image">`. See [React Routing](/docs/frameworks/typescript/react-routing).

A route group's own `layout.tsx` replaces the root layout today instead of nesting in it. Render the group's shell from the root layout instead, chosen by the path.

### 6) Move navigation, links and images

Replace `useRouter().push()` with `useNavigate()`, `usePathname()` with `useLocation()`, and `router.refresh()` with `useRevalidator().revalidate()`, which reloads the route's loaders. A small module that re-exports these under the Next.js names keeps the call sites as they are:

```ts nocheck
// src/lib/compat/navigation.ts
import { useLocation, useNavigate } from '@putnami/web';

export function useRouter() {
  const navigate = useNavigate();
  return { push: (to: string) => navigate(to), replace: (to: string) => navigate(to, { replace: true }) };
}

export function usePathname() {
  return useLocation().pathname;
}
```

Next.js's `usePathname()` also follows the `history.pushState` calls an app makes itself; the router of `@putnami/web` follows its own navigations only.

`next/link` becomes `Link` with `to`. `next/image` becomes an `<img>`: there is no image optimizer. `next/font` has no counterpart: load the font from a stylesheet.

### 7) Move auth

The next-auth session becomes a session of `@putnami/application`: `setSession('user', user)` at sign-in, `useSession('user')` in an endpoint, a loader or a middleware, `deleteSession('user')` at sign-out. Keep an async `auth()` that returns `{ user }` or `null`, and every call site stays unchanged. The cookie secret is a 64-character hex string today; derive it from an `AUTH_SECRET` of another form. See [Sessions](/docs/frameworks/typescript/sessions), and [Auth](/docs/frameworks/typescript/auth) for OAuth providers.

On the client, the root layout's loader returns the session, and a small context serves `useSession()` from it: the session is there at the first render, with no `loading` state.

### 8) Move environment and platform services

Client code has no `process`: Next.js inlined `process.env.*` at build time. Return what the client needs from a loader, or read `process.env` only where `process` exists. Drop a `NEXT_PUBLIC_BASE_PATH` prefix from `fetch` calls unless you serve the app under a path.

| Vercel or Next.js | Putnami |
|---|---|
| `@vercel/blob` `put()` | `Bucket(...)` of `@putnami/storage`; see [Storage](/docs/frameworks/typescript/storage). The file backend's `url()` does not return a served URL today |
| `after()`, `waitUntil` | Not needed: a long-running server keeps the promise |
| `@vercel/otel` | Telemetry, on from the environment; see [Telemetry](/docs/frameworks/typescript/telemetry) |
| `geolocation()`, `ipAddress()` | Read the same request headers yourself |
| `next/script` with `lazyOnload` | A `useEffect` that appends the script; the page's Content Security Policy blocks inline and third-party scripts, and replacing it takes a middleware today |
| `import 'server-only'` | Remove it: Bun does not set the `react-server` condition, and the package throws |
| `next.config.ts` | Nothing: `images`, `reactCompiler` and `poweredByHeader` have no counterpart |

Database migrations that ran in the build script run in a plugin's `migrate()` hook, which the application calls after warmup and before it starts serving. An ORM such as Drizzle can stay.

### 9) Prove the move

Run the app's end-to-end suite against both sides before you change any of it: against `next dev` first, then against `putnami serve`, or the executable `putnami build --types --compile` writes. A test that reaches the app through HTTP and the browser only, without cookie names or exact redirect status codes, passes on both. [Browser tests with Playwright](/docs/frameworks/typescript/testing#browser-tests-with-playwright) shows the config.

Pages hydrate a moment after the `load` event today: a test that clicks as soon as `page.goto()` returns can hit the server HTML before its handlers are attached. Wait for an element the hydrated page shows.

The template's `test/app.test.ts` checks the home page by its heading: replace it with tests of your app when you replace the page.

You now have a Next.js application running as a Putnami workspace project, each concept on its Putnami counterpart, with its end-to-end suite as the proof.
