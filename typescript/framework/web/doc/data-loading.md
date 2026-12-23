# Data Loading

Data loading in `@putnami/web` happens on the server before rendering, ensuring fast initial page loads and SEO-friendly content. This guide covers loaders, actions, and best practices for data fetching.

## Overview

```mermaid
sequenceDiagram
    participant Client
    participant Server
    participant Loader
    participant Database

    Client->>Server: HTTP Request
    Server->>Loader: Execute Loader
    Loader->>Database: Fetch Data
    Database-->>Loader: Return Data
    Loader-->>Server: Data
    Server->>Server: Render React
    Server-->>Client: HTML + Data
    Client->>Client: Hydrate
```

## Loaders

Loaders are server-side functions that fetch data before rendering. They run on every request and have access to the full HTTP context.

### Basic Loader

```typescript
// src/app/posts/loader.ts
import { loader } from '@putnami/web';

export default loader(async (ctx) => {
  const posts = await fetchPosts();
  return { posts };
});
```

Use the data in your component:

```tsx
// src/app/posts/page.tsx
import { useLoaderData } from '@putnami/web';

interface PostsData {
  posts: Post[];
}

export default function PostsPage() {
  const { posts } = useLoaderData<PostsData>();

  return (
    <ul>
      {posts.map(post => (
        <li key={post.id}>{post.title}</li>
      ))}
    </ul>
  );
}
```

### Accessing Request Context

Loaders receive the request context with full access to the request:

```typescript
import { loader } from '@putnami/web';

export default loader(async (ctx) => {
  // URL and query parameters
  const url = ctx.req.url;
  const searchParams = new URL(ctx.req.url).searchParams;
  const page = searchParams.get('page') || '1';

  // Route parameters (for dynamic routes): a Record<string, string>
  const id = ctx.params['id'];

  // Headers
  const userAgent = ctx.req.headers.get('user-agent');

  // Cookies
  const sessionId = ctx.req.headers.get('cookie');

  // Fetch data based on context
  const data = await fetchData({ page, id });

  return { data };
});
```

### Type Safety

`ctx.params` is always defined: a `Record<string, string>` that is empty on a
route without parameters. TypeScript does not infer the parameters of a route
from its file structure, so read one with the bracket form: a Putnami project is
strict and sets `noPropertyAccessFromIndexSignature`, which rejects
`ctx.params.id` on an index signature.

```typescript
// src/app/users/[id]/loader.ts
import { loader } from '@putnami/web';

export default loader(async (ctx) => {
  const userId = ctx.params['id'];

  const user = await getUser(userId);
  return { user };
});
```

Declare the parameters with `.params()` to type them. The loader then reads
`ctx.params.id` directly, and the request is rejected when the value does not
validate:

```typescript
// src/app/users/[id]/loader.ts
import { loader } from '@putnami/web';
import { Uuid } from '@putnami/application';

export default loader()
  .params({ id: Uuid })
  .handle(async (ctx) => {
    const user = await getUser(ctx.params.id);
    return { user };
  });
```

For better type safety, define your return types:

```typescript
import { loader } from '@putnami/web';

interface UserData {
  user: {
    id: string;
    name: string;
    email: string;
  };
}

export default loader(async (ctx): Promise<UserData> => {
  const user = await getUser(ctx.params['id']);
  return { user };
});
```

### Error Handling

Loaders can throw errors or return error responses:

```typescript
import { loader } from '@putnami/web';
import { json } from '@putnami/application';
import { HttpException } from '@putnami/runtime';

export default loader(async (ctx) => {
  const post = await getPost(ctx.params['id']);

  if (!post) {
    // Option 1: Throw HttpException (caught by error boundary)
    throw new HttpException('Post not found', 404);

    // Option 2: Return error response
    // return json({ error: 'Not found' }, { status: 404 });
  }

  return { post };
});
```

Errors are caught by the nearest error boundary:

```tsx
// src/app/posts/error.tsx
import { error, isRouteErrorResponse, useRouteError } from '@putnami/web';

export default error().render(function PostsError() {
  const err = useRouteError();
  if (isRouteErrorResponse(err)) {
    // A thrown HttpException arrives here too: its message is `err.data.message`.
    return <div>Error loading posts: {err.status} {err.statusText}</div>;
  }
  return <div>Error loading posts: {err instanceof Error ? err.message : 'Unknown error'}</div>;
});
```

An `HttpException` a page loader throws answers with its own status: a `NotFoundException` renders the not-found page with a `404`, a `ForbiddenException` the error page with a `403`, on a full page load and on a client navigation alike. The boundary receives it as an `ErrorResponse` whose `data` is `{ statusCode, error, message }`. The server builds that `data` on both paths: the hydration payload of a full page load and the loader's answer in the data request of a client navigation carry the same three fields, and so does a pre-rendered page of a static route; the exception's other details stay on the server. `error` is the status text, or the exception's name for a status outside the status table, and `message` is the exception's message, except for an exception built on an `Error`, whose message may carry a driver's detail: its `message` is the status text. This applies to page and layout loaders; an `endpoint()` keeps its own error body.

The `onError` handler of `http()` sees a loader's `HttpException` only on a client navigation, where the data request answers each route's error as the dispatcher answers a route's: what `onError` returns answers that route, and the projection answers only when it returns nothing. On a full page load, the page renders the error boundary and `onError` does not see it. An `HttpException` a route middleware throws answers as any route's does, on the page and in the data request: `onError` sees it, and the route answers its `getResponse()`. On a client navigation, the boundary keeps a failed answer's body only when it is exactly `{ statusCode, error, message }` with the response's status, as a named exception built from a string answers (`new UnauthorizedException('Session expired')`); otherwise it gets the status and its status text, so `new HttpException('Session expired', 401)` shows `Unauthorized`. Keep a message the browser must show in the loader, or answer it from `onError`. An action's `HttpException` answers its action route, see [Actions](#actions).

When a loader throws, the server records the error as the request error, so the request log line of the `logger()` plugin carries it when the response status is 500 or more. The server also logs the error at ERROR with its stack, unless the error is an `HttpException`. A thrown `Response`, `HttpResponse` or `data()`, a redirect included, is a status the loader chose: the server does not log it as an error, and on a client navigation `onError` does not see it.

A full page load gives the browser no more than the data request answers the loader's route for the same throw, with the same status, and the boundary receives the same `ErrorResponse` on both paths. A thrown response that is no redirect, a `Response`, an `HttpResponse` or `data()`, whatever its status, renders the boundary with that status, the status table's text (`Error` for a status outside it), and its body as its `data`: JSON for a JSON content type, text otherwise, and the value given to `data()`. An `HttpException` below 400 is no error answer: it answers as any other error. Any other error answers a 500. In production the route answers `{ error: 'Internal Server Error' }`, and the page, its hydration payload included, gives the boundary an `ErrorResponse` whose `data` is `{ statusCode: 500, error: 'Internal Server Error', message: 'Internal Server Error' }`: nothing the error carries reaches the browser. In development the route answers the error's message and stack, and the page keeps the error itself, so the default boundary shows its message. Both paths read one development rule, once, when the server starts: `NODE_ENV` neither `production` nor `prod`, no `K_SERVICE`, and `PUTNAMI_DEV_ERRORS` not `false`. A pre-rendered page of a static route always takes the production answer, whatever the build's mode.

### Loading States

During navigation, you can access loading state:

```tsx
import { useNavigation } from '@putnami/web';

export default function Page() {
  const navigation = useNavigation();
  const isLoading = navigation.state === 'loading';

  if (isLoading) {
    return <div>Loading...</div>;
  }

  return <div>Content</div>;
}
```

### Parallel Data Loading

Loaders at different route levels run in parallel:

```typescript
// src/app/loader.ts (root)
import { loader } from '@putnami/web';

export default loader(async (ctx) => {
  const user = await getCurrentUser(ctx);
  return { user };
});

// src/app/dashboard/loader.ts (dashboard)
import { loader } from '@putnami/web';

export default loader(async (ctx) => {
  const stats = await getDashboardStats(ctx);
  return { stats };
});
```

Both loaders execute in parallel when navigating to `/dashboard`.

### One Data Request per Navigation

A client navigation, and a revalidation, load the data of every route they run in one request, however many layouts the page sits under. The router sends a `GET` to the page's path with the `.data` suffix and its query string (`/docs/guide/intro.data?tab=1`, under the mounted basename; a trailing slash is dropped, and the root page answers at `/_root.data`) and names the routes it loads in the `X-Putnami-Loader` header, each id URL-encoded and separated by commas. A navigation to a sibling page under the same layouts names the page alone; a navigation that changes a layout's params or the query, a revalidation, or a submission names every route it reloads. The request stops when the router aborts its navigation, and the client fetch timeout still fails it when it takes too long. A fetcher's `load()` sends the same request and names its own route alone.

The server matches the path to the routes the page render matches and runs each named loader under its route's own middleware, in parallel: a layout's loader under its layouts' middleware, a page's under its layouts' and its own. A route its middleware refuses, a layout's `.secure()` among them, answers that refusal and its loader never runs; the other routes answer their data. The answer is a JSON object keyed by route id, each entry the response that route's own request answered (`{ status, headers, body }`); the router reads each one as it read a loader's own endpoint before, so a failed route renders its error boundary and the others render. A redirect any route answers is followed, and each route's `Set-Cookie` goes on the answer itself. A route the path does not match, or that has no loader, has no entry. A layout has no endpoint of its own.

The answer is `Cache-Control: private, no-store`, whatever a route's middleware makes of its own entry, with `Vary: X-Putnami-Loader`: it holds the data of the user it serves, and no browser, proxy or CDN keeps it. A route that fails with a server error gives the answer its status, for the request's log line and metrics, and the client still reads every route's entry. Each route runs in a context of its own, with the params of its own match, so `useContext()` in its loader reads what its middleware set. A `.data` path answers route data whether or not it names routes: without the header, every matched route answers. `<basename>/_root.data` is the root page; under any other path, `_root` is a segment of its own. A link with `prefetch` loads the target's route modules and sends no data request.

## Actions

Actions handle form submissions and mutations. They work similarly to loaders but are triggered by POST requests.

### Basic Action

```typescript
// src/app/posts/action.ts
import { action } from '@putnami/web';
import { json } from '@putnami/application';

export default action(async (ctx) => {
  const { title, content } = (await ctx.body<{ title: string; content: string }>()) ?? {};

  const post = await createPost({ title, content });

  return json({ post }, { status: 201 });
});
```

Use in a form:

```tsx
// src/app/posts/page.tsx
import { Form, useActionData } from '@putnami/web';

interface ActionResult {
  post: Post;
  ok: boolean;
  status: number;
}

export default function NewPostPage() {
  const result = useActionData<ActionResult>();

  if (result?.ok) {
    return <div>Post created: {result.post.title}</div>;
  }

  return (
    <Form method="post">
      <input name="title" required />
      <textarea name="content" required />
      <button type="submit">Create Post</button>
    </Form>
  );
}
```

### Action Return Types

Actions can return different types:

```typescript
import { action } from '@putnami/web';
import { json, redirect } from '@putnami/application';

export default action(async (ctx) => {
  const form = await ctx.body();

  // Option 1: Return JSON data (wrapped with ok and status)
  return { message: 'Success', ok: true, status: 200 };

  // Option 2: Return HttpResponse
  return json({ message: 'Success' }, { status: 200 });

  // Option 3: Return Response
  return new Response(JSON.stringify({ message: 'Success' }), {
    status: 200,
    headers: { 'Content-Type': 'application/json' },
  });

  // Option 4: Redirect
  return redirect('/posts');

  // Option 5: Return nothing (204 No Content)
  await deletePost(id);
  return undefined; // Results in 204 status
});
```

### Validation in Actions

```typescript
import { action } from '@putnami/web';
import { json } from '@putnami/application';

export default action(async (ctx) => {
  const email = (await ctx.body<{ email?: string }>())?.email;

  // Validate
  if (!email || !isValidEmail(email)) {
    return json(
      { error: 'Invalid email', ok: false },
      { status: 400 }
    );
  }

  // Process
  await subscribeEmail(email);

  return { message: 'Subscribed!', ok: true, status: 200 };
});
```

### Error Handling in Actions

```typescript
import { action } from '@putnami/web';
import { json } from '@putnami/application';
import { HttpException } from '@putnami/runtime';

export default action(async (ctx) => {
  try {
    await processForm(await ctx.body());
    return { message: 'Success', ok: true, status: 200 };
  } catch (error) {
    if (error instanceof HttpException) {
      return json(
        { error: error.message },
        { status: error.getStatus() }
      );
    }
    throw error; // Re-throw to be caught by error boundary
  }
});
```

## Advanced Patterns

### Conditional Data Loading

```typescript
import { loader } from '@putnami/web';
import { redirect } from '@putnami/application';

export default loader(async (ctx) => {
  const user = await getCurrentUser(ctx);

  if (!user) {
    return redirect('/login');
  }

  // Load user-specific data
  const data = await getUserData(user.id);
  return { user, data };
});
```

The redirect works on a full page load and during client navigation. On a full
page load, the server answers the redirect. During client navigation, the router
follows it in the app: it renders the target page, or loads it as a new document
when it is on another origin, outside the app's basename, or a path the app has
no page for, such as a server-only `/login`. A redirect that a route middleware
answers is followed the same way. A redirect the loader throws, as `redirect()`
does, an `HttpResponse` or a web `Response`, keeps every header it carries, a
`Set-Cookie` included: the full page load answers them with the redirect, and
the data request with the answer the client follows. Return loader
data, and throw a redirect.

### Data Revalidation

Use `useRevalidator` to manually revalidate data:

```tsx
import { useRevalidator } from '@putnami/web';

export default function PostsPage() {
  const revalidator = useRevalidator();
  const { posts } = useLoaderData<{ posts: Post[] }>();

  return (
    <div>
      <button onClick={() => revalidator.revalidate()}>
        Refresh Posts
      </button>
      {/* Render posts */}
    </div>
  );
}
```

### Optimistic Updates

Use `useFetcher` for optimistic updates:

```tsx
import { useFetcher } from '@putnami/web';

export default function LikeButton({ postId }: { postId: string }) {
  const fetcher = useFetcher();
  const optimistic = fetcher.formData ? true : false;

  return (
    <fetcher.Form method="post" action={`/posts/${postId}/like`}>
      <button type="submit" disabled={optimistic}>
        {optimistic ? 'Liking...' : 'Like'}
      </button>
    </fetcher.Form>
  );
}
```

### Database Queries

Example with a database:

```typescript
import { loader } from '@putnami/web';
import { db } from '../lib/db';

export default loader(async (ctx) => {
  const posts = await db.post.findMany({
    where: { published: true },
    orderBy: [{ createdAt: 'desc' }, { id: 'asc' }],
    take: 10,
  });

  return { posts };
});
```

### API Integration

```typescript
import { loader } from '@putnami/web';
import { HttpException } from '@putnami/runtime';

export default loader(async (ctx) => {
  const response = await fetch('https://api.example.com/data', {
    headers: {
      'Authorization': `Bearer ${getToken(ctx)}`,
    },
  });

  if (!response.ok) {
    throw new HttpException('API error', response.status);
  }

  const data = await response.json();
  return { data };
});
```

### Caching

Putnami provides two caching mechanisms:

1. **HTTP Cache Headers** - Browser/CDN caching via `Cache-Control` and `ETag`, for pages and layouts
2. **Server-Side Cache** - In-memory and disk-based caching with TTL, for loaders and pages

A loader's own HTTP cache options no longer cache anything: see below.

#### Server-Side Cache (TTL)

Add server-side caching to loaders and pages using the `ttl` option. The cache is automatically isolated by build version, ensuring fresh data after deployments. A loader's `ttl` caches its result where the route data request of a client navigation runs it; a full page load runs the loader itself.

```typescript
import { loader } from '@putnami/web';

// Cache loader results server-side for 30 days
export default loader()
  .cache({ ttl: 60 * 60 * 24 * 30 * 1000 }) // 30 days in ms
  .handle(async (ctx) => {
    return { posts: await fetchPosts() };
  });
```

Cache keys are auto-generated from the route, its parameters and its query string. A loader's default key ends with the id of the route that owns it, so a layout's loader and its index page's loader, which answer one URL, cache apart; a custom key is used as given. A page's default key also carries a fingerprint of the signed-in user. On the default layered storage, a page rendered for a signed-in user, whatever its key, stays in the memory layer and is not written to disk, while a page rendered for no user is also kept on disk and survives a restart; a storage of one layer, such as `DiskCacheStorage` alone, stores every page alike. Use a custom key generator for more control:

```typescript
export default loader()
  .params({ id: Uuid })
  .cache({
    ttl: 60000,
    key: (ctx) => `user:${ctx.params['id']}`
  })
  .handle(async (ctx) => {
    return { user: await getUser(ctx.params.id) };
  });
```

#### HTTP Cache Headers

A loader's HTTP cache options, `maxAge`, `privateMaxAge`, `sMaxAge`, `staleWhileRevalidate`, `etag` and `cacheControl`, no longer cache a client navigation, and nothing else reads them: the route data request answers several routes at once, for one user, and is always `private, no-store` (see [One Data Request per Navigation](#one-data-request-per-navigation)). Cache a loader's result on the server with `ttl`, and a page's HTML with the page's or layout's own `.cache()` below.

#### Page and Layout Cache

Pages and layouts support the same caching options:

```tsx
// page.tsx — server + HTTP cache
import { page } from '@putnami/web';

export default page()
  .cache({ ttl: 3600000, maxAge: 3600 })
  .render(() => <CachedPage />);

// layout.tsx — cache all pages in this layout
import { layout, Outlet } from '@putnami/web';

export default layout()
  .cache({ maxAge: 60, sMaxAge: 300, staleWhileRevalidate: 3600 })
  .render(function CachedLayout() {
    return <Outlet />;
  });
```

An SSR page carries
a fresh nonce in every response: `etag: true` hashes a body that differs each
time, so it never answers with a 304, and an `etag` function that ignores the
body answers with a 304 whose CSP header names a nonce the stored page does
not carry, which blocks its scripts.

A page that renders the visitor's CSRF token (`<CsrfInput />`) is sent
`private`, whatever its `maxAge` or `sMaxAge`: a CDN would serve one visitor's
token to every other visitor. Keep forms out of pages a CDN should store.

#### Cache Options Reference

| Option                 | Description                                        |
| ---------------------- | -------------------------------------------------- |
| `ttl`                  | Server-side cache TTL in milliseconds              |
| `key`                  | Custom cache key generator `(ctx) => string`       |
| `maxAge`               | Sets `public, max-age=<value>` (seconds); pages and layouts only, as every HTTP option below |
| `privateMaxAge`        | Sets `private, max-age=<value>` (seconds)          |
| `sMaxAge`              | Appends `s-maxage=<value>` for CDN (seconds)       |
| `staleWhileRevalidate` | Appends `stale-while-revalidate=<value>`           |
| `etag`                 | `true` for auto MD5 ETag, or `(body) => string`    |
| `cacheControl`         | Raw `Cache-Control` string (overrides shorthands)  |

#### Cache Eviction in Actions

Actions can automatically evict cache entries after successful execution:

```typescript
import { action } from '@putnami/web';

export default action()
  .evict('loader:/posts/*') // Evict all post loaders
  .handle(async (ctx) => {
    await createPost(await ctx.body());
    return { ok: true };
  });
```

An action that ends with `redirect()` is successful, so its patterns are evicted before the redirect leaves. A failed action evicts nothing: it throws an error, or it returns or throws a response with a 4xx or 5xx status.

Eviction patterns support globs and can be dynamic:

```typescript
export default action()
  .evict(
    'loader:/posts/*',                    // Static pattern
    () => `user:${getCurrentUserId()}`    // Dynamic pattern
  )
  .handle(async (ctx) => {
    // ... mutation logic
  });
```

#### Manual Cache Operations

For advanced use cases, use the cache API directly:

```typescript
import { cache, evictCache, clearCache } from '@putnami/web';

// Fetch with caching
const data = await cache('custom')
  .ttl(60000)
  .for('myKey')
  .fetch(() => expensiveOperation());

// Manual eviction
await evictCache('custom:*');

// Clear all caches
await clearCache();
```

## Best Practices

1. **Return serializable data** - Loaders should return JSON-serializable data
2. **Handle errors gracefully** - Use error boundaries and proper error responses
3. **Type your return values** - Use TypeScript interfaces for better type safety
4. **Keep loaders focused** - Each loader should have a single responsibility
5. **Use parallel loading** - Leverage nested loaders for parallel data fetching
6. **Validate in actions** - Always validate form data in actions
7. **Return appropriate status codes** - Use correct HTTP status codes
8. **Consider caching** - Cache expensive operations when appropriate

## Common Patterns

### Authentication Check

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

### Pagination

```typescript
import { loader } from '@putnami/web';

export default loader(async (ctx) => {
  const url = new URL(ctx.req.url);
  const page = parseInt(url.searchParams.get('page') || '1', 10);
  const limit = 20;
  const offset = (page - 1) * limit;

  const [posts, total] = await Promise.all([
    getPosts({ limit, offset }),
    getPostCount(),
  ]);

  return {
    posts,
    pagination: {
      page,
      limit,
      total,
      totalPages: Math.ceil(total / limit),
    },
  };
});
```

### Search

```typescript
import { loader } from '@putnami/web';

export default loader(async (ctx) => {
  const url = new URL(ctx.req.url);
  const query = url.searchParams.get('q') || '';

  const results = query
    ? await searchPosts(query)
    : await getRecentPosts();

  return { results, query };
});
```

## Next Steps

- Learn about [Forms & Actions](forms-and-actions.md) for form handling patterns
- Explore [Advanced Patterns](advanced-patterns.md) for complex scenarios
- Check [Troubleshooting](troubleshooting.md) for common data loading issues
