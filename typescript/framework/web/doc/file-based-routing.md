# File-based Routing

`@putnami/web` uses file-based routing to automatically generate routes from your file structure. This convention-over-configuration approach makes routing intuitive and maintainable.

## Basic Concepts

Routes are created by placing files in the `src/app/` directory (or the folder `putnami.react.scanPath` names in a configuration file). The file structure directly maps to URL paths.

```
src/app/
├── page.tsx           → /
├── about/
│   └── page.tsx       → /about
└── blog/
    ├── page.tsx       → /blog
    └── [slug]/
        └── page.tsx   → /blog/:slug
```

The web build records every page (and colocated `action.ts`) in
`.gen/schema/http-routes.json` using the provider-neutral
`putnami.http-routes.v1` syntax, so `/blog/:slug` is emitted as the
single-segment template `/blog/{slug}`. Hashed client bundles are represented
by bounded asset prefixes. A static catch-all with a finite `paths()` registry
is expanded into exact routes; any other catch-all is recorded as a named
catch-all template, `/docs/{path...}`, as an `api()` catch-all route is.

Every successful run of the web pre-build hook reports a complete route
evaluation in its summary. A project without an app directory or route files
contributes no routes. The TypeScript build requires that report from every
pre-build hook, so upgrade `@putnami/web` and `@putnami/typescript`
together.

The hook runs live whenever the TypeScript generate task executes. Cache reuse
restores the enclosing task's outputs; the hook has no separate cached result.

### What a page proves

A page can name the feature requirements it proves, with the `feature` and
`requirement` keys a test binds with in `specTest`. `at` is a concrete path
that renders the page with fixture data:

```tsx
// src/app/w/[workspace]/changes/[change]/code/page.tsx
import { type PageProof, page } from '@putnami/web';

export const proves = [
  { feature: 'acme/change-review', requirement: 'tabs-in-mission-order', at: '/w/acme/changes/pr-24/code' },
] satisfies PageProof[];

export default page().render(CodeTab);
```

The build writes each entry into the page's routes in the route inventory
whose path admits its `at`. Under localization, `at` names one locale's path,
and only that locale's route carries the entry. The build fails on a
malformed list, on a feature or requirement ID that does not follow the
feature grammar, on an `at` with a template parameter, and on an `at` that no
route of the page admits. A tool then finds the pages of a requirement by
reading `schema/http-routes.json`, without following imports.

`proves` is an optional member of the inventory protocol. A consumer of
`schema/http-routes.json` built before it refuses an inventory that carries
it, so upgrade every consumer before a page declares `proves`. The build
checks that a route of the page admits `at`, not that the router sends `at` to
this page: pick a path that no more specific page claims, such as a static
page beside a template one.

## Route File Conventions

| File | What it is |
|------|------------|
| `page.tsx` | The page of the folder's route |
| `layout.tsx` | The layout that wraps the folder's routes |
| `loader.ts` | The server data of the folder's page, read with `useLoaderData()` in `page.tsx` |
| `layout.loader.ts` | The server data of the folder's layout, read with `useLoaderData()` in `layout.tsx` |
| `action.ts` | The POST handler of the folder's page |
| `error.tsx` | The error boundary of the folder's segment |
| `not-found.tsx` | The 404 page of the folder's segment |

A `loader.ts` beside a `layout.tsx` is the loader of that folder's index page,
not of the layout: a layout's loader is `layout.loader.ts`. A layout that
calls `useLoaderData()` with no `layout.loader.ts` throws in development with a
message that names the missing file.

### Page Components (`page.tsx`)

Every `page.tsx` file creates a route. The file path determines the URL.

```tsx
// src/app/page.tsx → /
export default function HomePage() {
  return <h1>Home</h1>;
}

// src/app/about/page.tsx → /about
export default function AboutPage() {
  return <h1>About</h1>;
}
```

### Layouts (`layout.tsx`)

Layouts wrap child routes and persist across navigation. They use the `<Outlet />` component to render child routes. The `layout()` builder declares the layout component and optional middleware in a single file.

```tsx
// src/app/layout.tsx (root layout)
import { layout, Outlet, Title } from '@putnami/web';

export default layout().render(function RootLayout() {
  return (
    <>
      <Title>My App</Title>
      <nav>Navigation</nav>
      <main>
        <Outlet /> {/* Child routes render here */}
      </main>
    </>
  );
});
```

The framework renders `<html>`, `<head>` and `<body>`: a layout renders what
goes inside, and sets the document's title and language with `<Title>` and
`<Lang>`.

Middleware can be chained before `.render()`:

```tsx
// src/app/admin/layout.tsx — protected layout with middleware
import { layout, Outlet } from '@putnami/web';

export default layout()
  .secure({ roles: ['admin'] })
  .render(function AdminLayout() {
    return (
      <div>
        <nav>Admin Navigation</nav>
        <Outlet />
      </div>
    );
  });
```

Available directives:
- `.secure(options)` — Require authentication
- `.rateLimit(options)` — Apply rate limiting
- `.use(middleware)` — Add custom middleware
- `.render(Component)` — Set the layout component and finalize the definition

Layout middleware composes with page middleware and nested layouts. Middleware runs in outermost-first order: root layout → nested layout → page middleware → handler. A page render runs the middleware of the layouts the router renders for its request, whatever page or catch-all answers its URL.

Layouts nest hierarchically:

```mermaid
graph TD
    A[Root Layout] --> B[Dashboard Layout]
    B --> C[Settings Page]
    A --> D[About Page]

    style A fill:#e1f5ff
    style B fill:#b3e5fc
    style C fill:#81d4fa
    style D fill:#81d4fa
```

A page nests under the layout of its directory and of each directory above it,
on the server and in the client, even when the layout comes from another scan
root (see `scanRoots` in [configuration](./configuration.md)).

### Loaders (`loader.ts`)

Loaders fetch data before rendering. They run on the server and receive the `HttpRequestContext`.

**Simple mode** — export a handler directly:

```typescript
// src/app/posts/loader.ts
import { loader } from '@putnami/web';

export default loader((ctx) => {
  return fetchPosts();
});
```

**Builder mode** — chain schema validation:

```typescript
// src/app/posts/[id]/loader.ts
import { loader } from '@putnami/web';
import { Uuid } from '@putnami/application';

export default loader()
  .params({ id: Uuid })
  .handle(async (ctx) => {
    // ctx.params.id is validated as a UUID
    return getPost(ctx.params.id);
  });
```

### Actions (`action.ts`)

Actions handle form submissions and mutations. They also receive `HttpRequestContext`.

**Simple mode** — export a handler directly:

```typescript
// src/app/posts/action.ts
import { action } from '@putnami/web';

export default action(async (ctx) => {
  const formData = await ctx.body();
  return { success: true };
});
```

**Builder mode** — chain schema validation:

```typescript
// src/app/posts/[id]/action.ts
import { action } from '@putnami/web';
import { Uuid } from '@putnami/application';

export default action()
  .params({ id: Uuid })
  .body({ title: String, content: String })
  .handle(async (ctx) => {
    // ctx.params.id — validated UUID
    // ctx.body.title, ctx.body.content — validated strings
    const post = await updatePost(ctx.params.id, await ctx.body());
    return { post };
  });
```

A layout has no action of its own. When a directory holds `layout.tsx`, `page.tsx`
and `action.ts`, a post to the directory's address reaches the page's action,
from a plain form, a `<Form>` or a `<fetcher.Form>`, with or without `?index`.
After a `<Form>` post, `useActionData()` in the page returns the result; after a
`<fetcher.Form>` post, `fetcher.data` holds it. Without `action.ts`, the post
answers 405.

### Error Boundaries (`error.tsx`)

Error boundaries catch errors in their route subtree. Errors bubble up to the nearest error boundary. The `error()` builder declares the error component and optional middleware in a single file.

```tsx
// src/app/error.tsx (catches all errors)
import { error, useRouteError } from '@putnami/web';

export default error().render(function ErrorBoundary() {
  const err = useRouteError() as Error;

  return (
    <div>
      <h1>Something went wrong</h1>
      <p>{err.message}</p>
      {process.env.NODE_ENV === 'development' && (
        <pre>{err.stack}</pre>
      )}
    </div>
  );
});
```

Middleware can be chained before `.render()`:

```tsx
// src/app/dashboard/error.tsx — with middleware
import { error, useRouteError } from '@putnami/web';

export default error()
  .secure({ roles: ['user'] })
  .status(500)
  .render(function DashboardError() {
    const err = useRouteError() as Error;
    return <div><h1>Dashboard Error</h1><p>{err.message}</p></div>;
  });
```

Available directives:
- `.secure(options)` — Require authentication
- `.rateLimit(options)` — Apply rate limiting
- `.status(code)` — Set HTTP status code
- `.use(middleware)` — Add custom middleware
- `.render(Component)` — Set the error component and finalize the definition

### Not Found Pages (`not-found.tsx`)

Not-found pages handle 404 errors. The root `not-found.tsx` catches all unmatched routes. The `notFound()` builder declares the component and optional middleware in a single file.

A loader that throws a 404, a `NotFoundException` or `new Response('...', { status: 404 })`, renders the not-found page in place of its route, inside every layout above it: the site's header and footer stay around it, on a full page load, a pre-rendered page and a client navigation alike. Any other loader error renders the error page the same way. Each is the page of the nearest layout at or above the route that declares one. A 404 with no not-found page above it renders the nearest error page instead. Where no layout above declares the page an error needs, the framework's default error page renders. Only an error of the root layout's own loader renders without the root layout.

A `not-found.tsx` or `error.tsx` belongs to the nearest layout of its folder: in a folder without a `layout.tsx`, it is declared on the nearest layout above, for that layout's whole subtree, and a layout keeps one page of each kind.

```tsx
// src/app/not-found.tsx
import { notFound } from '@putnami/web';

export default notFound().render(function NotFoundPage() {
  return (
    <div>
      <h1>404</h1>
      <p>Page not found</p>
    </div>
  );
});
```

Middleware can be chained before `.render()`:

```tsx
// src/app/not-found.tsx — with rate limiting
import { notFound } from '@putnami/web';

export default notFound()
  .rateLimit({ max: 50 })
  .render(function NotFoundPage() {
    return (
      <div>
        <h1>404</h1>
        <p>Page not found</p>
      </div>
    );
  });
```

Available directives:
- `.secure(options)` — Require authentication
- `.rateLimit(options)` — Apply rate limiting
- `.use(middleware)` — Add custom middleware
- `.render(Component)` — Set the not-found component and finalize the definition

### Page Configuration (in `page.tsx`)

Page middleware and directives are declared directly in `page.tsx` using the `page()` builder. The builder's `.render(Component)` method sets the page component and finalizes the definition. No separate `page.config.ts` file is needed.

```tsx
// src/app/dashboard/settings/page.tsx
import { page } from '@putnami/web';

export default page()
  .secure({ roles: ['user'] })
  .render(function SettingsPage() {
    return <h1>Settings</h1>;
  });
```

Available directives:
- `.secure(options)` — Require authentication (scopes, roles)
- `.rateLimit(options)` — Apply rate limiting
- `.status(code)` — Set HTTP status code
- `.use(middleware)` — Add custom middleware
- `.render(Component)` — Set the page component and finalize the `PageDefinition`

Middleware applies to the page renderer, its loader in the data request of a client navigation, and its action POST endpoint.

## Route Patterns

### Static Routes

Simple folder structure creates static routes:

```
src/app/
├── page.tsx          → /
├── about/page.tsx    → /about
└── contact/page.tsx  → /contact
```

### Dynamic Routes

Use square brackets `[param]` for dynamic segments:

```
src/app/
└── posts/
    └── [id]/
        └── page.tsx   → /posts/:id
```

Access the parameter in your loader or component:

```typescript
// src/app/posts/[id]/loader.ts
import { loader } from '@putnami/web';

export default loader(async (ctx) => {
  const id = ctx.params['id']; // a Record<string, string>, always defined
  const post = await getPost(id);
  return { post };
});
```

```tsx
// src/app/posts/[id]/page.tsx
import { useParams } from '@putnami/web';

export default function PostPage() {
  const { id } = useParams();
  return <div>Post ID: {id}</div>;
}
```

A layout under a dynamic segment, such as `src/app/w/[workspace]/layout.loader.ts`,
receives the same `ctx.params` on a full page load and on client navigation:
the params of the page, `workspace` included. During client navigation the
router loads the layout's data with its page's, in one request to the page's
path with the `.data` suffix (see
[Data Loading](./data-loading.md#one-data-request-per-navigation)).
One case differs: with `src/app/admin/not-found.tsx` beside a root
`src/app/not-found.tsx`, a full page load of `/admin/nowhere` gives the layouts
`{ '*': 'admin/nowhere' }`, the root not-found's params, while client
navigation gives them the admin not-found's match, `{ '*': 'nowhere' }`.

### Catch-all Routes

Use `[...param]` for catch-all routes:

```
src/app/
└── docs/
    └── [...path]/
        └── page.tsx   → /docs/* (matches /docs/a, /docs/a/b, etc.)
```

The matched rest of the path arrives as one string under the key `*`, whatever
the segment is named:

```typescript
import { loader } from '@putnami/web';

export default loader(async (ctx) => {
  const path = ctx.params['*']; // 'getting-started/installation' for /docs/getting-started/installation
  const segments = path.split('/');
});
```

A catch-all page renders without listing its URLs. The route inventory records
it as a catch-all template named after its file: `docs/[...path]/page.tsx` as
`/docs/{path...}`, and `share/[slug]/[[...path]]/page.tsx` as
`/share/{slug}/{path...}` and, when it renders its folder's URL, `/share/{slug}`.
A static catch-all page lists its URLs with `page().static({ paths })` (see
[rendering modes](rendering-modes.md)), and the inventory records each listed
URL instead. A catch-all matches the rest of the URL, so a page cannot sit
below a catch-all folder, as `[...slug]/edit/page.tsx` would, and the folder
names its parameter with an identifier, `[...post_slug]` rather than
`[...post-slug]`: generation fails on either, naming the page and its fix.

### Optional Catch-all

Use `[[...param]]` for optional catch-all (matches the segment itself too):

```
src/app/
└── shop/
    └── [[...category]]/
        └── page.tsx   → /shop, /shop/electronics, /shop/electronics/phones
```

An optional catch-all renders its folder's URL as that folder's index page, unless another page answers it: `[[...slug]]/page.tsx` renders `/` unless a root `page.tsx` exists. There, the `*` param is absent, in a loader's `ctx.params` and in `useParams()`: read it as `params['*'] ?? ''`. A required `[...slug]/page.tsx` needs at least one segment: at the root, `/` renders the root layout alone.

### Route Groups

Use parentheses `(group)` for organization without affecting the URL:

```
src/app/
├── (marketing)/
│   ├── about/page.tsx    → /about (group ignored)
│   └── contact/page.tsx  → /contact
└── (dashboard)/
    ├── settings/page.tsx  → /settings
    └── profile/page.tsx   → /profile
```

Route groups are useful for:
- Organizing related routes
- Sharing layouts within a group
- Applying middleware to groups

A group's `layout.tsx` nests inside the layouts above it and wraps the pages
of its group only; its middleware, such as `.secure()`, guards the pages of
its group only:

```
src/app/
├── layout.tsx            # Root layout: wraps every page
├── about/page.tsx        # /about — root layout only
└── (chat)/
    ├── layout.tsx        # Chat layout: nests inside the root layout
    └── chat/page.tsx     # /chat — root layout → chat layout → page
```

## Layout Hierarchy

Layouts nest from root to leaf. Each layout wraps its children:

```mermaid
graph TD
    A[Root Layout] --> B[Dashboard Layout]
    B --> C[Settings Layout]
    C --> D[Settings Page]

    style A fill:#e1f5ff
    style B fill:#b3e5fc
    style C fill:#81d4fa
    style D fill:#4fc3f7
```

Example structure:

```
src/app/
├── layout.tsx              # Root layout
├── dashboard/
│   ├── layout.tsx          # Dashboard layout (nested)
│   ├── page.tsx            # /dashboard
│   └── settings/
│       ├── layout.tsx      # Settings layout (nested)
│       └── page.tsx        # /dashboard/settings
```

## Error Handling Hierarchy

Errors bubble up to the nearest error boundary:

```mermaid
graph TD
    A[Root Error Boundary] --> B[Dashboard Error Boundary]
    B --> C[Settings Page Error]

    C -.error.-> B
    B -.if not handled.-> A

    style A fill:#ffebee
    style B fill:#ffcdd2
    style C fill:#ef9a9a
```

Example:

```
src/app/
├── layout.tsx
├── error.tsx           # Catches errors from ALL routes
├── dashboard/
│   ├── layout.tsx      # The layout dashboard/error.tsx belongs to
│   ├── error.tsx       # Catches errors only in /dashboard/*
│   └── settings/
│       └── page.tsx    # If this throws, dashboard/error.tsx catches it
```

## Route Precedence

When multiple routes could match, precedence rules apply:

1. **Static routes** take precedence over dynamic routes
2. **More specific routes** take precedence over less specific
3. **Exact matches** take precedence over catch-all routes

Examples:

```
/about          → matches /about/page.tsx (not /[...slug]/page.tsx)
/posts/123      → matches /posts/[id]/page.tsx
/posts/123/edit → matches /posts/[id]/edit/page.tsx (more specific)
/docs/a/b/c     → matches /docs/[...path]/page.tsx
```

When two pages match a URL, the page that renders it also answers it: its own middleware, such as `.secure()`, and its status apply, whatever the order the pages registered in. A page and a not-found page at the same route answer with the page. A URL the server's router matches to no route of the rendered page, such as one in another letter case, with a percent-encoded literal, or a catch-all's folder URL with no rest, is handed to the rendered page: its own middleware and status apply there too.

## Complete Example

Here's a complete example showing various routing patterns:

```
src/app/
├── layout.tsx                    # Root layout (layout().render(...))
├── page.tsx                      # / (home)
├── loader.ts                     # Loader for home
├── error.tsx                     # Global error boundary (error().render(...))
├── not-found.tsx                 # 404 page (notFound().render(...))
│
├── about/
│   └── page.tsx                  # /about
│
├── blog/
│   ├── layout.tsx                # Blog layout (layout().render(...))
│   ├── page.tsx                  # /blog (list)
│   ├── loader.ts                 # Loader for blog list
│   ├── [slug]/
│   │   ├── page.tsx              # /blog/:slug
│   │   └── loader.ts             # Loader for post
│   └── (admin)/
│       ├── new/
│       │   ├── page.tsx          # /blog/new (page().secure().render(...))
│       │   └── action.ts         # Create post action
│       └── [slug]/
│           └── edit/
│               ├── page.tsx      # /blog/:slug/edit (page().secure().render(...))
│               └── action.ts     # Update post action
│
└── dashboard/
    ├── layout.tsx                # Dashboard layout (layout().secure({...}).render(...))
    ├── page.tsx                  # /dashboard
    ├── error.tsx                 # Dashboard error boundary (error().render(...))
    ├── settings/
    │   ├── page.tsx              # /dashboard/settings (page().secure().render(...))
    │   ├── loader.ts             # Settings loader
    │   └── action.ts             # Settings action
    └── users/
        └── [id]/
            ├── page.tsx          # /dashboard/users/:id
            └── loader.ts         # User loader
```

## Best Practices

1. **Keep routes flat when possible** - Deep nesting can make navigation confusing
2. **Use route groups for organization** - Group related routes without affecting URLs
3. **Place shared layouts at appropriate levels** - Don't create unnecessary nesting
4. **Use error boundaries strategically** - Place them where you want error isolation
5. **Leverage TypeScript** - Route params are type-safe in loaders and actions

## Common Patterns

### Protected Routes

Use `layout()` with `.secure()` to protect an entire section with OAuth middleware:

```tsx
// src/app/dashboard/layout.tsx
import { layout, Outlet } from '@putnami/web';

export default layout()
  .secure({ roles: ['user'] })
  .render(function DashboardLayout() {
    return (
      <div>
        <nav>Dashboard</nav>
        <Outlet />
      </div>
    );
  });
```

Or protect individual pages directly in `page.tsx`:

```tsx
// src/app/admin/settings/page.tsx
import { page } from '@putnami/web';

export default page()
  .secure({ roles: ['admin'] })
  .render(function AdminSettings() {
    return <h1>Admin Settings</h1>;
  });
```

You can also use loaders for custom authentication logic:

```typescript
// src/app/dashboard/loader.ts
import { loader } from '@putnami/web';

export default loader(async (ctx) => {
  const user = await getCurrentUser(ctx);
  if (!user) {
    throw new Response(null, { status: 401 });
  }
  return { user };
});
```

### Redirects

Redirect in loaders:

```typescript
import { loader } from '@putnami/web';
import { redirect } from '@putnami/application';

export default loader(async (ctx) => {
  const user = await getCurrentUser(ctx);
  if (!user) {
    return redirect('/login');
  }
  return { user };
});
```

### Data Sharing Between Routes

Read the loader data of a matched layout or page with `useRouteLoaderData` and the route's ID. A layout's ID answers what its `layout.loader.ts` returns, a page's what its `loader.ts` returns:

```typescript nocheck
// In a child component
import { useRouteLoaderData } from '@putnami/web';

function ChildComponent() {
  const rootData = useRouteLoaderData<{ user: { name: string } }>('root-layout');
  return <div>{rootData.user.name}</div>;
}
```

A route's ID follows its file's place under `src/app`: `root-`, then its folders joined by `-`, then `layout` or `page`. A dynamic segment drops its brackets, and a catch-all segment `[...name]` becomes `*`. A route group that holds a layout at any depth keeps its parentheses; a group without one adds nothing.

| File | Route ID |
|---|---|
| `layout.tsx` | `root-layout` |
| `page.tsx` | `root-page` |
| `dashboard/layout.tsx` | `root-dashboard-layout` |
| `users/[id]/page.tsx` | `root-users-id-page` |
| `docs/[...slug]/page.tsx` | `root-docs-*-page` |
| `(app)/dashboard/layout.tsx` | `root-(app)-dashboard-layout` |
| `(marketing)/about/page.tsx`, with no layout in `(marketing)` | `root-about-page` |

A route of an extra scan root (`scanRoots` in [Configuration](configuration.md#scanroots)) takes its `routePrefix` first, as its URL does: `page.tsx` of the root mounted at `/projects` is `root-projects-page`, and its `settings/page.tsx` is `root-projects-settings-page`.

A localized route takes the ID of its source route with `@<locale>` added, such as `root-about-page@fr`.

## Next Steps

- Learn about [Data Loading](data-loading.md) for complex data fetching
- Explore [Advanced Patterns](advanced-patterns.md) for authentication and route guards
- Check [Troubleshooting](troubleshooting.md) for common routing issues
