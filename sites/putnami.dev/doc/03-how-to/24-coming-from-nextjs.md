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
| `process.env.NEXT_PUBLIC_*` and the `env` block in client code | `putnami.react.public` in a configuration file, read as `process.env.<name>` |
| `fetch(url, { next: { revalidate } })` | A cache around `fetch`; see [Caching](/docs/frameworks/typescript/caching) |
| `@vercel/blob` | A `Bucket` of `@putnami/storage` |
| A build script that migrates the database | A plugin's `migrate()` hook, run before the server listens |
| `next dev`, `next build`, `next lint` | `putnami serve`, `putnami build`, `putnami lint` |

## Steps

### 1) Create the workspace and move the code

At the root of the Next.js repository:

```bash
putnami init --extension typescript --project web --project-path apps/web
```

`init` keeps the repository's package manager and its lockfile: in a pnpm repository, `putnami install` runs `pnpm install` and keeps `pnpm-lock.yaml`, so the versions the app ran with stay resolved as they were, transitive packages included.

In a pnpm repository, `putnami install` lists `apps/web` under `packages:` of `pnpm-workspace.yaml`, creating the file when the repository has none and keeping its other lines, and adds a `catalog:` entry for each `@putnami/*` package the project uses. It fails, naming the project and the package, when a member's `catalog:` dependency has no entry. With Tailwind, add `allowBuilds: { bun: false }` to `pnpm-workspace.yaml` yourself today: `bun-plugin-tailwind` depends on the `bun` npm package, whose install script pnpm blocks, and the toolchain's own Bun runs the build.

Then add each direct dependency of the app to the project with `putnami deps add <package>@<version> --projects web`, at the version the lockfile holds, and run `putnami install`.

Move `app/` to `apps/web/src/app/` and the shared folders (`components/`, `lib/`, `hooks/`) under `apps/web/src/`, `public/` to `apps/web/public/`, which the app serves once `src/main.ts` adds `.use(staticFiles())` from `@putnami/application`. Remove the template's pages along with their tests: the example pages under `src/app/(examples)/` with `test/examples.test.ts`, and `test/app.test.ts`, which asserts the template's welcome page and fails once your home page replaces it. Point the `@/*` alias at `./src/*` in the project's `tsconfig.json`.

The workspace `tsconfig.json` adds `noImplicitOverride`, `noPropertyAccessFromIndexSignature`, `noImplicitReturns` and `noFallthroughCasesInSwitch` to `strict`. Code written under Next.js's defaults fails the first type-check on them: turn off the ones you need in the project's `tsconfig.json`, and turn each back on once the code passes it. An application's type-check emits no declarations, so a declaration error such as TS2742, an inferred type that names a package reached only through pnpm's `.pnpm` folder, fails only a library.

Keep your Biome config as the workspace's `biome.json`: `putnami lint` runs it, and replaces a pre-commit hook. Re-root its `files.includes` under the project's `src/`, and exclude the generated `schema/` and `infra/` folders of the project, which the build rewrites. Run `putnami lint --no-fix` first, since `--fix` is the default.

#### React 19 types

The template pins React 19 and `@types/react` 19, and its own code needs them: keep them rather than the app's `@types/react` 18. Code written against the 18 types fails the type-check where:

- `useRef<T>()` is called without an argument: write `useRef<T>(undefined)`, or `useRef<T>(null)` for a DOM ref.
- A `RefObject<T | null>`, what `useRef<T>(null)` returns, is passed where a `RefObject<T>` is declared: declare the prop or parameter as `RefObject<T | null>`.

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

A handler that returns a Fetch `Response`, as the AI SDK's `createUIMessageStreamResponse()` does, returns it as is: the endpoint answers with its status, headers and body, and a streamed body streams.

```ts nocheck
import { endpoint } from '@putnami/application';
import { createUIMessageStream, createUIMessageStreamResponse } from 'ai';

export const POST = endpoint().handle(async () => {
  const stream = createUIMessageStream({ execute: async () => {} });
  return createUIMessageStreamResponse({ stream });
});
```

To change the answer first, such as adding a header, wrap it with `HttpResponse.from(res)` rather than copying its headers by hand: a `Response` that `fetch()` received carries its body decoded, and `HttpResponse.from()` drops its `Content-Encoding`, which a hand copy would forward over that body.

The stream reaches the client chunk by chunk. The default request body limit is 1 MiB; an upload route sets its own. API routes skip the CSRF token check; the origin check still applies.

### 3) Move the middleware

`proxy.ts` or `middleware.ts` becomes a middleware registered with `http().use(...)`. Its `matcher` becomes a test on `ctx.url.pathname`; `next()` returns the response, so the middleware can also rewrite headers on the way out. See [HTTP & Middleware](/docs/frameworks/typescript/http-and-middleware).

### 4) Move the server actions

An action a `<form>` posts becomes an `action.ts` beside its page, with `action()` of `@putnami/web`. See [Forms & Actions](/docs/frameworks/typescript/forms-and-actions). An action that sets a cookie and redirects, such as a sign-in, returns or throws the redirect with the cookie on it, as an `HttpResponse` or as a web `Response`: the router follows it with every header it carries. `redirect()` of `@putnami/application` throws a redirect with no other header.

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

A route group's own `layout.tsx` nests inside the root layout and wraps the pages of its group only, as in Next.js: keep it where it is.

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

The next-auth session becomes a session of `@putnami/application`: `setSession('user', user)` at sign-in, `useSession('user')` in an endpoint, a loader or a middleware, `deleteSession('user')` at sign-out. Keep an async `auth()` that returns `{ user }` or `null`, and every call site stays unchanged. Keep the app's `AUTH_SECRET` as the session's `cookieSecret`: a secret of 32 characters or more that is not a 64-character hex key has its key derived with HKDF, so a base64 `AUTH_SECRET` works unchanged. The session cookie is Putnami's own, not next-auth's, so users sign in once more after the switch. In a deployment, store the secret as a Cloud secret, as [Sessions](/docs/frameworks/typescript/sessions) shows. In development, put a development secret, distinct from the production `AUTH_SECRET`, under `session.cookieSecret` in `apps/web/conf/.secrets.local.yaml` (see [Configuration](/docs/frameworks/typescript/configuration)). Add `apps/web/conf/.secrets.*.yaml` to the root `.gitignore` first, and check it with `git check-ignore apps/web/conf/.secrets.local.yaml`: neither `init` nor a Next.js `.gitignore` ignores that file today. See [Auth](/docs/frameworks/typescript/auth) for OAuth providers.

On the client, the root layout's loader returns the session, and a small context serves `useSession()` from it: the session is there at the first render, with no `loading` state.

### 8) Move environment and platform services

Client code has no `process`: Next.js inlined `process.env.*` at build time. Declare each public value under `putnami.react.public` in `conf/.env.yaml`: the build inlines it as `process.env.<name>`, at module scope too, with the name you choose, `basePath` or `NEXT_PUBLIC_BASE_PATH` alike. Return any other value the client needs from a loader. Drop a `NEXT_PUBLIC_BASE_PATH` prefix from `fetch` calls unless you serve the app under a path.

| Vercel or Next.js | Putnami |
|---|---|
| `@vercel/blob` `put()` | `Bucket(...)` of `@putnami/storage`; see [Storage](/docs/frameworks/typescript/storage). With the file backend, `url()` points to a `/_storage/` route that the `storageServer()` plugin serves, with no token on a public bucket |
| `after()`, `waitUntil` | Not needed: a long-running server keeps the promise |
| `@vercel/otel` | Telemetry, on from the environment; see [Telemetry](/docs/frameworks/typescript/telemetry) |
| `geolocation()`, `ipAddress()` | Read the same request headers yourself |
| `next/script` with `lazyOnload` | A `useEffect` that appends the script; the page's Content Security Policy blocks inline and third-party scripts: allow the script's origin with the `securityHeaders` option of `react()`, whose `contentSecurityPolicy` replaces the policy |
| `import 'server-only'` | Remove it: Bun does not set the `react-server` condition, and the package throws |
| `next.config.ts` | Nothing: `images`, `reactCompiler` and `poweredByHeader` have no counterpart |

Database migrations that ran in the build script run in a plugin's `migrate()` hook, which the application calls after warmup and before it starts serving. An ORM such as Drizzle can stay.

### 9) Prove the move

Run the app's end-to-end suite against both sides before you change any of it: against `next dev` first, then against `putnami serve`, or the executable `putnami build --types --compile` writes. A test that reaches the app through HTTP and the browser only, without cookie names or exact redirect status codes, passes on both. [Browser tests with Playwright](/docs/frameworks/typescript/testing#browser-tests-with-playwright) shows the config.

A built page attaches its React root before the `load` event: a test that clicks as soon as `page.goto()` returns reaches the handler. The development server, which `putnami serve` runs while it watches the sources, may still hydrate a page a moment after `load`.

You now have a Next.js application running as a Putnami workspace project, each concept on its Putnami counterpart, with its end-to-end suite as the proof.
