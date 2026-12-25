# Pages and layouts

A Putnami page or layout renders the same on the server and on the client;
its server reads go to a loader beside it. The framework renders `<html>`,
`<head>` and `<body>`: a layout renders what goes inside, with `<Outlet />`
where Next.js put `children`.

## Pages

1. **The page only reads `params` or `searchParams`**: drop the props, read
   them with `useParams()` and `useSearchParams()`, and wrap it in
   `page().render()`.
2. **The page awaits data** (the database, a fetch, the session): move the
   reads to `loader.ts` in the same folder and read them in the page with
   `useLoaderData()`. The page stops being async. A thrown 404 renders the
   nearest `not-found.tsx`; a thrown `redirect()` redirects on a full load
   and a client navigation alike.

   ```ts
   // src/app/things/[id]/loader.ts
   import { loader } from '@putnami/web';
   export default loader(async (ctx) => {
     const thing = await getThing(ctx.params.id);
     if (!thing) throw new Response('Not found', { status: 404 });
     return { thing };
   });
   ```

3. **The page reads `cookies()` or `headers()`**: its loader reads
   `ctx.req.headers`; a session read is `auth()` ([auth.md](auth.md)).
4. **`metadata` or `generateMetadata`**: `migrate` turns a `metadata`
   export that holds only a title into `withTitle()` of
   `src/lib/page-title.tsx`, which renders `<Title>`, the title composed
   with the title template of the nearest layout above it that gives a
   title, in its `metadata` or in the literal its `generateMetadata` returns.
   When it keeps the export, it says why, and for a page that needs a loader
   gives the whole title to render. Otherwise render
   `<Title>` and `<Meta>` of `@putnami/web` in the page, from loader data
   when dynamic. `migrate` drops the route segment config (`dynamic`,
   `revalidate`).
5. **The page renders nothing of its own**, because its layout renders the
   content from the URL: keep a page that renders `null`, so the URL exists.
6. **`generateStaticParams`**: the pre-rendering of `@putnami/web`
   (`paths()`); without it the route renders on request.
7. `error.tsx` → `error().render()`, reading the error with
   `useRouteError()`; `reset()` becomes a navigation or a reload.
   `not-found.tsx` → `notFound().render()`.

## Loading files

The router reads no `loading.tsx`, and `migrate` moves it as it is and lists it: a
loader runs before its page renders. Render its content from the layout while
`useNavigation().state` is `loading`, or as the fallback of a `<Suspense>` in
the page, then delete the file.

## Layouts

`migrate` wraps a layout that reads only `children` in `layout().render()`,
with `<Outlet />` in their place, and renders its default title; its title
template goes into the titles of its pages.

- **Root layout**: `layout().render()`. `<html lang>` → `<Lang>`;
  `metadata.title` → `<Title>`; the other metadata and `viewport` →
  `<Meta>`. A `className` on `<html>` or `<body>` moves to a wrapper, or to
  `document.documentElement` in an effect when a library reads it there.
  An inline `<script>` in `<head>` moves to a file under `public/` loaded
  with `Script`, or stays and is allowed by its hash in the page CSP.
  Providers stay in the root layout.
- **Server reads of a layout** (`auth()`, `cookies()`) move to
  `layout.loader.ts` beside it, not `loader.ts`, which is the loader of the
  index page of that folder. The layout reads `useLoaderData()`.
- **Route group layouts** `(group)/layout.tsx` nest in the root layout and
  wrap only the group's pages, as in Next.js; each gets its own
  `layout.loader.ts`.
- **Nested layouts** map one to one. `<Suspense>` fallbacks around server
  reads go: the loader runs before the render.
- **Open Graph and icon files** beside a page (`opengraph-image.png`,
  `icon.png`, `favicon.ico`) are a Next.js convention: move them to
  `public/` and render the `og:image` and `twitter:image` metas.
- **Parallel route slots** (`@modal`) have no counterpart: render the slot's
  content from the layout itself.

## Traps

- Loader data is serialized to the client: no `Date` without revival, no
  class instances.
- `searchParams` in a loader is `new URL(ctx.req.url).searchParams`.
