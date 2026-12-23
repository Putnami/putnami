# @putnami/web

React SSR with file-based routing, server-side data loading, progressive
enhancement, static rendering and islands.

[Build a web app with a table and forms](doc/build-a-web-app.md) is the quick
start: a page and its layout, a loader, a form and its action, a table, its
migration and its service, the configuration, a health check and the tests.

## Methods

| `page()` (`page.tsx`) / `layout()` (`layout.tsx`) | Purpose |
|--------|---------|
| `.secure(options \| guard)` | Protects the page and its generated loader and action endpoints |
| `.cors(options)`, `.rateLimit(options)`, `.use(middleware)` | HTTP middleware of the route |
| `.cache(options)` | HTTP and SSR caching |
| `.status(code)` | The response status (`page()` only) |
| `.static(options?)` | SSG, or ISR with `{ revalidate }`, or `{ paths }` for dynamic routes (`page()` only) |
| `.render(Component)` | **Required, last**; a layout renders its children through `<Outlet />` |

| `loader()` (`loader.ts`, `layout.loader.ts`) / `action()` (`action.ts`) | Purpose |
|--------|---------|
| `.params(schema)`, `.query(schema)` | Typed path and query parameters |
| `.body(schema)` | Validated form or JSON body (`action()` only) |
| `.inject(tokens)` | DI injection |
| `.secure(options \| guard)` | Authorization |
| `.cache(options)`, `.static()` | Server-side caching; run at build and bake into the HTML (`loader()` only) |
| `.evict(...patterns)` | Evict cached loader data on success (`action()` only) |
| `.handle(handler)` | **Required, last**: returns the loader data or the action result |

An action fails with typed data and a status, 422 by default, through
`invalid(data, { status })`; the page reads it with
`useActionData<Success, Failure>()`, on the branch `result.ok` narrows to false.

A loader or action handler takes the context alone, and the deps first after
`.inject()`: `loader().inject({ posts: PostService }).handle((deps, ctx) => ...)`.
Given its handler directly: `loader((ctx) => ...)`.

`error()` (`error.tsx`) takes `.status(code)` and `.render(Component)`;
`notFound()` (`not-found.tsx`) takes `.render(Component)` and answers a path no
route matches, with status 404;
`island()` (`*.island.tsx`) takes `.load(strategy)` or `.media(query)` and
`.render(Component)`. An API route is `endpoint()` of `@putnami/application`.

| Hook / component | Use |
|------|-----|
| `useLoaderData<T>()` / `useActionData<T, F>()` | The route's loader data / last action result, its failure typed `F` |
| `useNavigation()` / `useNavigate()` / `useParams()` | Navigation state, programmatic navigation, route parameters |
| `useRouteError()` / `isRouteErrorResponse(err)` | The error in an error boundary, narrowed to a thrown response, `data()` or a loader's `HttpException` |
| `<Form method="post">` / `<CsrfInput />` | Progressive-enhancement form / CSRF token for no-JavaScript forms |
| `<Link to>` / `<Outlet />` / `Slot` | Client navigation / layout children / static children inside an island |
| `<Title>` / `<Lang>` / `<Meta>` | The document's `<title>`, `<html lang>` and meta tags, from a layout or a page |

The router is the framework's own: its types (`Location`, `To`, `RouteObject`,
`SubmitOptions`, ...) come from `@putnami/web`, never `react-router`. A
submission sends form fields; a JSON or text `encType` throws.
`fetcher.submit(data, { defaultShouldRevalidate: false })` skips revalidation.

A client navigation to another path announces the page's title to screen
readers and focuses its `h1`: give each page a `<Title>` and an `h1` in `main`.
`autoFocus` or `preventScrollReset` keeps the focus elsewhere.

## Setup

```ts
import { application, http } from '@putnami/application';
import { react } from '@putnami/web';

export const app = () => application().use(http()).use(react());
```

## File-based routing

```
src/app/
  layout.tsx              -> root layout (wraps all pages)
  layout.loader.ts        -> server data for the layout
  page.tsx                -> /
  loader.ts               -> server data for / (not the layout)
  error.tsx               -> error boundary of the segment
  not-found.tsx           -> 404 page
  posts/
    page.tsx              -> /posts
    loader.ts             -> server data for /posts
    [id]/
      page.tsx            -> /posts/:id
      action.ts           -> POST handler for /posts/:id
```

A layout without `layout.loader.ts` that calls `useLoaderData()` throws in development.

## Canonical example

A page, its loader and its action, in `src/app/posts/`:

```tsx
import { page } from '@putnami/web';

export default page().render(function MyPage() {
  return <div>Hello</div>;
});
```

### Loader

```ts
import { loader } from '@putnami/web';

// Simple
export default loader(async (ctx) => {
  const posts = await fetchPosts();
  return { posts };
});

// With DI injection
export default loader()
  .inject({ db: PostRepository })
  .handle(async ({ db }, ctx) => {
    return { posts: await db.find({}) };
  });

// With query params
export default loader()
  .query({ page: Optional(Int) })
  .inject({ posts: PostService })
  .handle(async ({ posts }, ctx) => {
    return { items: await posts.list(ctx.queryParams().page ?? 1) };
  });
```

```tsx
import { useLoaderData } from '@putnami/web';

export default function PostsPage() {
  const { posts } = useLoaderData<{ posts: Post[] }>();
  return <ul>{posts.map(p => <li key={p.id}>{p.title}</li>)}</ul>;
}
```

### Action

```ts
import { action } from '@putnami/web';

// Simple: ctx.body() parses the form or JSON body
export default action(async (ctx) => {
  const form = await ctx.body<{ name: string; email: string }>();
  await saveContact(form?.name, form?.email);
  return { ok: true };
});

// With body validation
export default action()
  .body({ name: String, email: Email })
  .handle(async (ctx) => {
    const data = await ctx.body();
    return { ok: true };
  });

// With DI
export default action()
  .body({ name: String, message: String })
  .inject({ contacts: ContactService })
  .handle(async ({ contacts }, ctx) => {
    const data = await ctx.body();
    await contacts.save(data);
    return { ok: true };
  });
```

`ctx.body()`, and `ctx.req.formData()`, `text()`, `json()`, `arrayBuffer()`, read under `maxBodySizeBytes` (1 MiB, 413 over).

```tsx
import { Form, useActionData } from '@putnami/web';

export default function ContactPage() {
  const result = useActionData<{ ok: boolean }>();
  return (
    <Form method="post">
      <input name="name" required />
      <input name="email" type="email" required />
      <button type="submit">Send</button>
      {result?.ok && <p>Sent!</p>}
    </Form>
  );
}
```

Without JavaScript, an action that returns data answers the page's HTML, with
that data as `useActionData()` and the action's status; a redirect answers the
redirect. See `doc/forms-and-actions.md`.

### Error boundary and layout

```tsx
import { error, isRouteErrorResponse, useRouteError } from '@putnami/web';

export default error().render(function ErrorPage() {
  const err = useRouteError();
  if (isRouteErrorResponse(err)) {
    return <div>{err.status} {err.statusText}</div>;
  }
  return <div>Error: {err instanceof Error ? err.message : 'Unknown error'}</div>;
});
```

```tsx
import { Lang, layout, Outlet, Title } from '@putnami/web';

export default layout().render(function RootLayout() {
  return (
    <>
      <Lang>en</Lang>
      <Title>My App</Title>
      <nav>...</nav>
      <Outlet />
    </>
  );
});
```

The framework renders `<html>`, `<head>` and `<body>`; a layout renders what
goes inside. Without `<Title>` the document has no title; without `<Lang>`, it
is `lang="en"`.

## Rendering modes

The mode is explicit and never inferred: SSR by default, `.static()` for SSG,
`.static({ revalidate })` for ISR, islands for interactive parts of a static
page (`load` | `idle` | `visible` | `media`).

```tsx
// SSG — pre-rendered at build, zero client JS
export default page().static().render(About);

// ISR — revalidate every 60s, or on a cache tag
export default page().static({ revalidate: 60 }).render(News);
export default page().static({ revalidate: { tags: ['posts'] } }).render(Post);

// SSG for dynamic routes — enumerate params at build (pure fn)
export default page()
  .static({ paths: async () => (await listPosts()).map((p) => ({ slug: p.slug })) })
  .render(Post);

// Loader runs at build and is baked into the static HTML
export default loader().static().handle(async () => ({ posts: await listPosts() }));
```

A `.static()` route that touches request data fails the build
(`StaticRenderViolation`). `revalidateTag('posts')` re-renders the affected ISR
pages. A static page runs its layouts' and its own middleware (`.secure()`,
`.use()`, `.cache()`), and sends no Cache-Control unless it or a layout above
it declares `.cache()`.
Every build emits `.gen/putnami-web-manifest.json`;
`putnami-web-manifest-diff <a> <b>` gates rendering changes in CI. See
`doc/rendering-modes.md`.

## Localization

Configure `options["@putnami/web:generate"].i18n` (`locales`, `defaultLocale`,
`siteUrl`, `exclude`, `paths`, `domains`) in the project's `putnami.json`.
Declare messages in any `src/**/*.messages.ts(x)` with
`messages('home', { … })`, read them with `useT(home)`, run
`putnami i18n sync` after changing one and `putnami i18n translate` to draft
translations; never edit a catalog by hand. The `i18n` commands come from the `@putnami/web`
extension: outside this repository, run `putnami extensions install
@putnami/web` and name `@putnami/web` in the project's `putnami.json`
`extensions`; an npm dependency alone does not give them. `putnami build` fails on a missing
translation. The full guide is
[Localization](https://putnami.dev/docs/frameworks/typescript/localization).

## Security and failure boundaries

- Loaders and actions execute only in the server graph. Validate their declared
  inputs and resolve application services with `.inject()`.
- A layout/page `.secure()` declaration protects its SSR page and generated
  loader/action endpoints. Browser route metadata is only a UI hint; it never
  grants access, and function guards default-deny there because they cannot be
  serialized.
- React routes enable CSP/security headers and action CSRF checks by default.
  Use `<CsrfInput />` (masked per response) for no-JavaScript forms; enhanced
  clients echo the cookie token in a header.
- SSR serializes loader/action data through script-context escaping and includes
  only bounded role/scope state, never tokens or general user claims.
- Default page-cache keys include user identity and query parameters. A custom
  key must preserve every input that can change the HTML.
- Hydration failure keeps or restores the server HTML. Do not replace that
  readable fallback with a blank client root.

## Where the rest is

| Topic | Page |
|-------|------|
| Project setup, first page | `doc/getting-started.md` |
| Routing conventions, what a page proves (`proves`) | `doc/file-based-routing.md` |
| SSG, ISR, islands, the determinism manifest | `doc/rendering-modes.md` |
| Loaders and data fetching | `doc/data-loading.md` |
| Forms, actions, progressive enhancement | `doc/forms-and-actions.md` |
| Hooks and navigation | `doc/client-side-features.md` |
| From Next.js | https://putnami.dev/docs/how-to/coming-from-nextjs |
| Head, meta and scripts | `doc/document-management.md` |
| CSS imports, CSS Modules, Tailwind | `doc/styling.md` |
| Middleware, streaming, auth, plugin seams (`mergeClientBootstrap`, `pushClientScript`, `onNavigation`) | `doc/advanced-patterns.md` |
| Options, public `process.env` values | `doc/configuration.md` |
| Hot updates under `putnami-dev`: state-keeping edits, loader revalidation, errors in the page | `doc/hot-updates.md` |
| Browser / server entry boundary (contributors, in the repository) | `doc/contributing/browser-server-boundary.md` |

## Support and feature ownership

`@putnami/web` is classified `stable` and owns the modeled
[`typescript/web-application-delivery`](putnami.features.json) feature. Its
[specification](specs/web-application-delivery.json)
and [server-authority decision](doc/adr/data-and-request-security-remain-server-authoritative.md)
are canonical. OAuth identity, WebSocket/SSE endpoint transport, UI styling, and
persistence are owned by other packages; do not invent parallel web feature
claims for them. No default-framework or cross-language parity status is
implied.
