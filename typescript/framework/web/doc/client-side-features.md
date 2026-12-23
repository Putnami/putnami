# Client-side Features

This guide covers client-side features including hydration, hooks, navigation, and performance optimization.

## Hydration Process

Hydration is the process of making server-rendered HTML interactive on the client. `@putnami/web` handles this automatically.

### How Hydration Works

```mermaid
sequenceDiagram
    participant Server
    participant Client
    participant React

    Server->>Client: HTML + Hydration Data
    Client->>React: Load Hydration Script
    React->>React: Match Routes
    React->>React: Preload Lazy Routes
    React->>React: Hydrate Components
    React->>Client: Interactive App
```

### Module preloads

A server-rendered page lists in its `<head>` the client modules its hydration
loads, each as a `<link rel="modulepreload">`: the hydration script and the
chunks it imports, then the chunk of each route the URL matches (layouts, then
the page) and the chunks that chunk imports. The browser downloads them with
the HTML, so hydration does not wait for the hydration script to run before it
requests the page's chunk. The build derives the list from the client bundle;
there is nothing to configure. A page served by the development server lists
none.

The page also imports those route chunks in a module script placed before the
hydration script, so hydration finds the matched routes' modules without an
`import()`. The root attaches before the document's `load` event, and a click
right after `load`, such as a browser test's first action after
`page.goto()`, reaches its handler: React replays an event that lands before
the tree finished hydrating. A page served by the development server loads its
routes through `import()` and may still hydrate after `load`.

### Hydration Data

The server embeds hydration data in the HTML:

```html
<script>
  window.__staticRouterHydrationData = {
    loaderData: { /* loader results */ },
    actionData: { /* action results */ },
    errors: { /* errors */ }
  };
</script>
```

This data is used to hydrate the React app without re-fetching data.

### Preventing Hydration Mismatches

To avoid hydration mismatches:

1. **Don't use browser-only APIs during render:**
   ```tsx
   // ❌ Bad
   export default function Page() {
     const width = window.innerWidth; // Error: window not available on server
     return <div>{width}</div>;
   }

   // ✅ Good
   export default function Page() {
     const [width, setWidth] = useState(0);
     useEffect(() => {
       setWidth(window.innerWidth);
     }, []);
     return <div>{width}</div>;
   }
   ```

2. **Use consistent rendering:**
   ```tsx
   // ❌ Bad - different output on server vs client
   export default function Page() {
     return <div>{Math.random()}</div>;
   }

   // ✅ Good - consistent output
   export default function Page() {
     const [value] = useState(() => Math.random());
     return <div>{value}</div>;
   }
   ```

3. **Handle date/time carefully:**
   ```tsx
   // ❌ Bad
   export default function Page() {
     return <div>{new Date().toLocaleString()}</div>;
   }

   // ✅ Good
   export default function Page() {
     const [time, setTime] = useState('');
     useEffect(() => {
       setTime(new Date().toLocaleString());
     }, []);
     return <div>{time || 'Loading...'}</div>;
   }
   ```

## Hooks Reference

### Data Hooks

#### `useLoaderData<T>()`

Access loader data for the current route:

```tsx
import { useLoaderData } from '@putnami/web';

interface PageData {
  user: { name: string };
}

export default function Page() {
  const { user } = useLoaderData<PageData>();
  return <h1>Hello, {user.name}</h1>;
}
```

#### `useActionData<T>()`

Access action result data:

```tsx
import { useActionData } from '@putnami/web';

interface ActionResult {
  message: string;
  ok: boolean;
  status: number;
}

export default function FormPage() {
  const result = useActionData<ActionResult>();
  return result?.ok ? <p>{result.message}</p> : <Form />;
}
```

#### `useRouteLoaderData<T>(routeId)`

Access loader data from a parent route by its route ID: `root-layout` for the root layout, `root-<folders>-layout` for a folder's (see [Data Sharing Between Routes](file-based-routing.md#data-sharing-between-routes)):

```tsx
import { useRouteLoaderData } from '@putnami/web';

export default function ChildPage() {
  const rootData = useRouteLoaderData<{ user: User }>('root-layout');
  return <div>User: {rootData.user.name}</div>;
}
```

### Navigation Hooks

#### `useNavigate()`

Programmatic navigation:

```tsx
import { useNavigate } from '@putnami/web';

export default function Page() {
  const navigate = useNavigate();

  const handleClick = () => {
    navigate('/dashboard');
  };

  return <button onClick={handleClick}>Go to Dashboard</button>;
}
```

With state:

```tsx
navigate('/dashboard', { state: { from: 'home' } });
```

#### `useNavigation()`

Access navigation state:

```tsx
import { useNavigation } from '@putnami/web';

export default function Page() {
  const navigation = useNavigation();

  return (
    <div>
      {navigation.state === 'loading' && <Spinner />}
      {navigation.state === 'submitting' && <Submitting />}
      {/* Content */}
    </div>
  );
}
```

States:
- `idle` - No navigation in progress
- `loading` - Loading data for a route
- `submitting` - Submitting a form

#### `useLocation()`

Access current location:

```tsx
import { useLocation } from '@putnami/web';

export default function Page() {
  const location = useLocation();

  return (
    <div>
      <p>Path: {location.pathname}</p>
      <p>Search: {location.search}</p>
      <p>Hash: {location.hash}</p>
      <p>State: {JSON.stringify(location.state)}</p>
    </div>
  );
}
```

#### `useParams()`

Access route parameters:

```tsx
import { useParams } from '@putnami/web';

// Route: /posts/[id]
export default function PostPage() {
  const { id } = useParams();
  return <div>Post ID: {id}</div>;
}
```

#### `useSearchParams()`

Access and update URL search parameters:

```tsx
import { useSearchParams } from '@putnami/web';

export default function SearchPage() {
  const [searchParams, setSearchParams] = useSearchParams();
  const query = searchParams.get('q') || '';

  const handleSearch = (newQuery: string) => {
    setSearchParams({ q: newQuery });
  };

  return (
    <input
      value={query}
      onChange={(e) => handleSearch(e.target.value)}
    />
  );
}
```

### Form Hooks

#### `useFetcher()`

Fetch data or submit without navigation. `fetcher.submit` submits programmatically; `defaultShouldRevalidate: false` keeps the page's loaders from running again after the action:

```tsx
import { useFetcher } from '@putnami/web';

export default function Page() {
  const fetcher = useFetcher();

  const handleSubmit = () => {
    const formData = new FormData();
    formData.set('name', 'John');
    fetcher.submit(formData, { method: 'post', defaultShouldRevalidate: false });
  };

  return <button onClick={handleSubmit}>Submit</button>;
}
```

A form bound to a fetcher:

```tsx
import { useFetcher } from '@putnami/web';

export default function LikeButton({ postId }: { postId: string }) {
  const fetcher = useFetcher();

  return (
    <fetcher.Form method="post" action={`/posts/${postId}/like`}>
      <button type="submit" disabled={fetcher.state === 'submitting'}>
        {fetcher.state === 'submitting' ? 'Liking...' : 'Like'}
      </button>
    </fetcher.Form>
  );
}
```

#### `useRevalidator()`

Manually revalidate data:

```tsx
import { useRevalidator } from '@putnami/web';

export default function Page() {
  const revalidator = useRevalidator();

  return (
    <button onClick={() => revalidator.revalidate()}>
      Refresh Data
    </button>
  );
}
```

### Other Hooks

#### `Outlet`

Render child route content. `<Outlet />` takes no props; share data with child routes through a React context around it, or read a layout's loader data with `useRouteLoaderData`:

```tsx
import { Outlet } from '@putnami/web';

export default function Layout() {
  return (
    <div>
      <nav>Navigation</nav>
      <main>
        <Outlet /> {/* Child routes render here */}
      </main>
    </div>
  );
}
```

#### `useMatch(pattern)`

Check if current route matches a pattern:

```tsx
import { useMatch } from '@putnami/web';

export default function NavLink({ to }: { to: string }) {
  const match = useMatch(to);
  return (
    <a href={to} className={match ? 'active' : ''}>
      Link
    </a>
  );
}
```

## Navigation Patterns

### Link Component

Use the `Link` component for client-side navigation:

```tsx
import { Link } from '@putnami/web';

export default function Navigation() {
  return (
    <nav>
      <Link to="/">Home</Link>
      <Link to="/about">About</Link>
      <Link to="/posts/123">Post 123</Link>
    </nav>
  );
}
```

### Prefetching

The `Link` component supports prefetching:

```tsx nocheck
import { Link } from '@putnami/web';

// Prefetch on hover/focus
<Link to="/dashboard" prefetch="intent">
  Dashboard
</Link>

// Always prefetch
<Link to="/dashboard" prefetch="render">
  Dashboard
</Link>

// Never prefetch
<Link to="/dashboard" prefetch="none">
  Dashboard
</Link>
```

A prefetch downloads the route's code and requests no data: the loaders run on
the click, in the navigation's one data request, so a loader that redirects
takes effect on the click, not on the hover.

### Programmatic Navigation

```tsx
import { useNavigate } from '@putnami/web';

export default function Page() {
  const navigate = useNavigate();

  const handleAction = async () => {
    await saveData();
    navigate('/success', { replace: true });
  };

  return <button onClick={handleAction}>Save</button>;
}
```

### Navigation with State

```tsx
navigate('/dashboard', {
  state: { from: 'home', timestamp: Date.now() },
  replace: false, // Use replace: true to replace history entry
});
```

Access state in the destination:

```tsx
import { useLocation } from '@putnami/web';

export default function Dashboard() {
  const location = useLocation();
  const from = location.state?.from;
  return <div>Navigated from: {from}</div>;
}
```

### Scroll Position

A client navigation scrolls as a full page load does. A new location scrolls to
the top, or to the element whose `id` matches its hash. Back and forward restore
the position the page had. Pass `preventScrollReset` to keep the current position:

```tsx
<Link to="?tab=2" preventScrollReset>Next tab</Link>
```

A plain link to an in-page `#id`, such as `<a href="#install">`, keeps the
browser's scroll to its target. Back and forward between entries that differ
only by their fragment restore the position each entry had and keep the loaded
data: no loader runs. A route that must reload on such a step returns `true`
from its `shouldRevalidate`; it receives `defaultShouldRevalidate: false` for
that step.

### Screen Readers and Focus

A client navigation loads no document, so a screen reader hears nothing of it by
itself. When the path changes, by a link, `navigate`, a redirect, or back and
forward, `@putnami/web` does two things:

| What | How |
|------|-----|
| Announces the page | The live region the server renders after the root says the new `document.title`. When the title did not change, it says the page's `h1`, else its path. |
| Moves the focus | To the target of the URL's fragment, else the page's `h1`, else its `main` landmark, else the root. The focus shows no outline and does not scroll. |

An error page is announced and focused as a page; its `h2` serves when it has no
`h1`. A page that suspends without a new title or `h1` gets the focus on its
landmark at once. It is announced, and its `h1` focused, when they show. After
2 seconds without either, its path is announced. What shows once the page is
announced changes nothing: keep the title or the `h1` out of the `Suspense`.

The first render, a change of
the query or the fragment alone, a revalidation and a fetcher submission
announce nothing and leave the focus where it is.

The rest is yours:

- **Title and heading**: give each page a `<Title>` of its own, and one `h1`
  inside `main`. They are what the reader hears.
- **Another focus target**: focus it as the page mounts, with `autoFocus` or in
  an effect. The framework keeps the focus the page placed.
- **Tabs and side panels with their own path**: pass `preventScrollReset`. The
  page is announced, and the focus stays on the link, as the scroll does.
- **A control of the layout that navigates**, such as a `select` that calls
  `navigate`: pass `preventScrollReset` too, or the focus leaves the control for
  the new `h1`. A submission that renders its page without a redirect keeps the
  focus by itself, while the control that submitted stays in the page.
- **Query changes** (filters, sort, pagination): announce the result in a live
  region of the page, such as `<p role="status">12 results</p>`.

## Navigation events

The browser router announces every client-side route change on the DOM. Use it
when code outside the React tree — a plugin, a script tag, a third-party widget —
must react to navigation.

```ts
import { onNavigation } from '@putnami/web';

const stop = onNavigation((detail) => {
  // detail.route is the file-route pattern, not the concrete URL
  console.log(detail.previous, '->', detail.route);
});

// Later
stop();
```

The event name is `putnami:navigation`, so a plain DOM listener works too:

```ts nocheck
window.addEventListener('putnami:navigation', (event) => {
  const detail = event.detail;
});
```

The detail carries:

| Field | Value |
|-------|-------|
| `pathname` | Location pathname, for example `/tasks/7` |
| `search` | Query string including `?`, or `''` |
| `hash` | Fragment including `#`, or `''` |
| `route` | Matched leaf route pattern in file-route form (`/tasks/[id]`, `/docs/[...rest]`), or `__unknown__` when nothing matched |
| `previous` | Pathname before this navigation, `undefined` on the first dispatch |

Two rules make the stream easy to consume:

- **The initial page load dispatches nothing.** The server already rendered that
  view. The tracker is primed with the hydration location, so the first event you
  receive is a real client-side move.
- **One event per move.** The router notifies on every state transition; only a
  settled navigation (`navigation.state === 'idle'`) to a different
  `pathname + search` dispatches.

`onNavigation` is safe to call on the server: it subscribes to nothing and
returns a no-op unsubscribe.

## Client-side Data Fetching

### Using `useFetch`

For client-side only data fetching:

```tsx
import { useFetch } from '@putnami/web';

export default function Page() {
  const { data, loading, error, refetch } = useFetch<Data>(
    '/api/data'
  );

  if (loading) return <div>Loading...</div>;
  if (error) return <div>Error: {error.message}</div>;

  return (
    <div>
      <pre>{JSON.stringify(data, null, 2)}</pre>
      <button onClick={refetch}>Refresh</button>
    </div>
  );
}
```

Requests are bounded by the same configurable client timeout as the framework's
loader/action fetches (`PutnamiReactConfig.clientFetchTimeout`, default 30s). A
request that exceeds the timeout is aborted and reported through `error` instead
of leaving the hook in `loading: true` forever.

### Using `useFetcher` for Background Updates

```tsx
import { useFetcher } from '@putnami/web';

export default function LiveData() {
  const fetcher = useFetcher();

  useEffect(() => {
    const interval = setInterval(() => {
      fetcher.load('/api/live-data');
    }, 5000);

    return () => clearInterval(interval);
  }, [fetcher]);

  return (
    <div>
      {fetcher.data && <div>{fetcher.data.value}</div>}
    </div>
  );
}
```

## Performance Optimization

### Code Splitting

Routes are automatically code-split. Use lazy loading for heavy components:

```tsx
import { lazy, Suspense } from 'react';

const HeavyComponent = lazy(() => import('./HeavyComponent'));

export default function Page() {
  return (
    <Suspense fallback={<div>Loading...</div>}>
      <HeavyComponent />
    </Suspense>
  );
}
```

### Prefetching Strategy

Prefetch critical routes:

```tsx nocheck
import { Link } from '@putnami/web';

// Prefetch on hover (recommended for most links)
<Link to="/dashboard" prefetch="intent">Dashboard</Link>

// Prefetch immediately (for critical routes)
<Link to="/checkout" prefetch="render">Checkout</Link>
```

### Memoization

Memoize expensive computations:

```tsx
import { useMemo } from 'react';

export default function Page({ items }: { items: Item[] }) {
  const sortedItems = useMemo(() => {
    return items.sort((a, b) => a.name.localeCompare(b.name));
  }, [items]);

  return <List items={sortedItems} />;
}
```

### Virtual Scrolling

For long lists, use virtual scrolling:

```tsx
import { useVirtualizer } from '@tanstack/react-virtual';

export default function LongList({ items }: { items: Item[] }) {
  const parentRef = useRef<HTMLDivElement>(null);

  const virtualizer = useVirtualizer({
    count: items.length,
    getScrollElement: () => parentRef.current,
    estimateSize: () => 50,
  });

  return (
    <div ref={parentRef} style={{ height: '400px', overflow: 'auto' }}>
      {virtualizer.getVirtualItems().map((virtualItem) => (
        <div key={virtualItem.key} style={{ height: virtualItem.size }}>
          {items[virtualItem.index].name}
        </div>
      ))}
    </div>
  );
}
```

## Security Context

When a user is authenticated, the SSR renderer serializes a minimal security context (roles and scopes — never tokens or PII) into the HTML. The client can use this for conditional rendering (e.g. hiding admin links) without making extra API calls.

**This is a UX convenience only** — the server always enforces access rules via `SecurityMiddleware`.

### `useSecurityContext()`

Access the current user's security context inside React components:

```tsx nocheck
import { useSecurityContext } from '@putnami/web';

function AdminNav() {
  const { authenticated, roles } = useSecurityContext();
  if (!roles.includes('admin')) return null;
  return <nav>Admin Menu</nav>;
}
```

### `getSecurityContext()`

Access the security context outside React components (e.g. in route loaders):

```typescript nocheck
import { getSecurityContext } from '@putnami/web';

export async function loader() {
  const { authenticated } = getSecurityContext();
  if (!authenticated) throw redirect('/login');
  return fetchData();
}
```

### `checkAccess(ctx, requirement)`

Check whether a security context satisfies a declarative requirement. Uses the same AND/OR semantics as the server-side `SecurityMiddleware`:

- `roles` / `scopes` — user must have **all**
- `rolesAny` / `scopesAny` — user must have **at least one**

```typescript nocheck
import { checkAccess, useSecurityContext } from '@putnami/web';

function ProtectedSection() {
  const ctx = useSecurityContext();
  const allowed = checkAccess(ctx, { authenticated: true, roles: ['editor'] });
  if (!allowed) return null;
  return <EditorPanel />;
}
```

### Types

```typescript
interface ClientSecurityContext {
  readonly authenticated: boolean;
  readonly roles: readonly string[];
  readonly scopes: readonly string[];
}

interface ClientSecurityRequirement {
  readonly authenticated: boolean;
  readonly roles?: readonly string[];
  readonly rolesAny?: readonly string[];
  readonly scopes?: readonly string[];
  readonly scopesAny?: readonly string[];
}
```

## State Management

### Local State

Use React's built-in state:

```tsx
import { useState } from 'react';

export default function Counter() {
  const [count, setCount] = useState(0);
  return (
    <button onClick={() => setCount(count + 1)}>
      Count: {count}
    </button>
  );
}
```

### Shared State with Context

```tsx
import { createContext, useContext, useState } from 'react';

const ThemeContext = createContext<{
  theme: string;
  setTheme: (theme: string) => void;
}>({ theme: 'light', setTheme: () => {} });

export function ThemeProvider({ children }: { children: React.ReactNode }) {
  const [theme, setTheme] = useState('light');
  return (
    <ThemeContext.Provider value={{ theme, setTheme }}>
      {children}
    </ThemeContext.Provider>
  );
}

export function useTheme() {
  return useContext(ThemeContext);
}
```

### URL as State

Use URL search params for shareable state:

```tsx
import { useSearchParams } from '@putnami/web';

export default function FilterPage() {
  const [searchParams, setSearchParams] = useSearchParams();
  const filter = searchParams.get('filter') || 'all';

  const setFilter = (newFilter: string) => {
    setSearchParams({ filter: newFilter });
  };

  return (
    <select value={filter} onChange={(e) => setFilter(e.target.value)}>
      <option value="all">All</option>
      <option value="active">Active</option>
    </select>
  );
}
```

## Best Practices

1. **Use loaders for initial data** - Fetch data on the server when possible
2. **Use client-side fetching for updates** - Use `useFetcher` for background updates
3. **Prefetch critical routes** - Use `prefetch="intent"` for important links
4. **Handle loading states** - Show loading indicators during navigation
5. **Optimize re-renders** - Use `useMemo` and `useCallback` appropriately
6. **Avoid hydration mismatches** - Ensure server and client render the same HTML
7. **Use URL for shareable state** - Put filter/search state in URL params

## Next Steps

- Learn about [Document Management](document-management.md) for SEO and meta tags
- Explore [Advanced Patterns](advanced-patterns.md) for complex scenarios
- Check [Troubleshooting](troubleshooting.md) for common client-side issues
