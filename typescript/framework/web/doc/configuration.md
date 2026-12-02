# Configuration

Complete reference for configuring `@putnami/web` to match your project's needs.

## Configuration Options

The React plugin accepts configuration through the `react()` function:

```typescript
import { react } from '@putnami/web';

export const app = () => application().use(
  react({
    scanFolder: 'app',
    autoScan: true,
    // ... other options
  })
);
```

The options of `react()`, such as `csrf`, `securityHeaders`, `ssrTimeout` or
`page`, reach the application that serves the pages. The generate step, which
writes the routes and builds the client, does not run `react()`: it reads the
folders it scans (`scanPath`, `scanRoots`) from `putnami.json`, as
[Configuration File](#configuration-file) shows, and the folder it writes to
(`publicFolder`) from the configuration files, as
[Shared Configuration](#shared-configuration) shows. Every option can also be set
under `putnami.react` (`putnami` for the shared ones) in a configuration file
or in `CONFIG_DATA`; a value set there takes precedence over the one given to
`react()`.

`react()` logs a warning for an option it does not apply; see
[Options with no effect](#options-with-no-effect).

## Configuration Reference

### `scanFolder`

**Type:** `string`
**Default:** `'app'`

The folder name, next to your entry point, where the server looks for the
routes the generate step wrote. The generate step does not read it: it scans
`src/app`, or the `scanPath` or `scanRoots` set under
`options["@putnami/web:generate"].react` in `putnami.json`. To keep the pages
in another folder, set `scanPath` there and give `react()` a `scanPath` that
names the same folder.

```typescript
react({
  scanPath: '/absolute/path/to/project/src/routes', // the folder the scanPath of putnami.json names
})
```

### `scanPath`

**Type:** `string | undefined`
**Default:** `undefined`

Explicit path to scan for routes. A relative path resolves against the
directory the server starts in; an absolute one does not depend on it. If not
provided, the plugin auto-detects based on `scanFolder` and your entry point.
The generate step reads its own `scanPath` from `putnami.json`, relative to
the project: both must name the same folder.

```typescript
react({
  scanPath: '/absolute/path/to/routes',
})
```

### `scanRoots`

**Type:** `Array<{ path: string; routePrefix?: string }> | undefined`  
**Default:** `undefined`

Scan multiple route roots and optionally mount each root under a URL prefix.

This is useful for module-owned UI folders such as `src/projects/web` and `src/tasks/web`.

```typescript
react({
  scanRoots: [
    { path: 'src/app' },
    { path: 'src/projects/web', routePrefix: '/projects' },
    { path: 'src/tasks/web', routePrefix: '/tasks' },
  ],
})
```

If `routePrefix` is omitted and the folder name is `web` (or `(web)`), the parent folder name is used as prefix.

### `autoScan`

**Type:** `boolean`
**Default:** `true`

Automatically scan for routes on startup. Set to `false` to disable automatic scanning.

```typescript
react({
  autoScan: false, // Disable automatic route scanning
})
```

### `ssrTimeout`

**Type:** `number`
**Default:** `3000`

Timeout in milliseconds for SSR rendering. If rendering takes longer, the request is aborted. The render also stops when its request ends: the client left or the request passed the HTTP plugin's `requestTimeoutMs`.

```typescript
react({
  ssrTimeout: 5000, // 5 second timeout
})
```

### `crawlerUserAgents`

**Type:** `string`
**Default:** a pattern of search crawlers and link-preview agents: `bot` (Googlebot, bingbot, Twitterbot, Slackbot, Discordbot...), `crawl`, `spider`, `facebookexternalhit`, `whatsapp/`, `iframely`, `cardyb` and a few more. Lighthouse and the in-app browsers of chat applications stream like any browser.

A page response streams: a browser receives the document head and the React shell as soon as the shell is ready, and each Suspense boundary arrives when its data resolves. A request whose `User-Agent` matches this pattern, case-insensitive, waits for every boundary instead, so its `<head>` holds every title, meta tag and style the page sets: crawlers and link previews read the head without running JavaScript. An empty string streams every request. A page whose HTML one cache serves to every caller (a `cache({ ttl })`, or a `Cache-Control` a shared cache may store, through `maxAge`, `sMaxAge` or a raw `max-age`, on the page or a layout) waits for every boundary for every request.

```typescript
react({
  crawlerUserAgents: 'googlebot|bingbot|slackbot', // only these wait for the whole page
})
```

### `clientFetchTimeout`

**Type:** `number`
**Default:** `30000`

Timeout in milliseconds for client-side loader and action data fetches. The value is
serialized to the browser during SSR, so navigations against slow backends can be tuned
without forking the framework.

```typescript
react({
  clientFetchTimeout: 10000, // abort client data fetches after 10s
})
```

### `moduleCacheSize`

**Type:** `number`
**Default:** `500`

Maximum number of entries in the server-side module and page-data LRU caches before the
least-recently-used entry is evicted. Increase it for large route tables.

```typescript
react({
  moduleCacheSize: 2000, // retain more lazily-loaded route modules
})
```

### `csrf`

**Type:** `boolean`
**Default:** `true`

Validate CSRF tokens on `action()` POST endpoints (double-submit cookie). Page GETs
issue a `_csrf` cookie; action POSTs must echo the token back — via the
`X-CSRF-Token` header (sent automatically by the client action handler) or a
`_csrf` form field (`<CsrfInput />`) — or they are rejected with `403`.

Set to `false` only when CSRF is handled elsewhere (e.g. a reverse proxy or your
own `CsrfMiddleware`).

```typescript
react({
  csrf: false, // Disable built-in CSRF validation for action() POSTs
})
```

When the root HTTP plugin already enables token-based CSRF, React routes reuse
that single configured middleware. Its `CsrfOptions` remain authoritative:

```typescript
application()
  .use(http({ csrf: { sameSite: 'Lax', cookieMaxAge: 3600 } }))
  .use(react());
```

Do not set `react({ csrf: false })` merely to avoid duplicate middleware. That
option marks React routes as CSRF-exempt, including from the root HTTP
middleware; reserve it for applications whose protection is enforced outside
the Putnami request pipeline.

### `isDevelopment`

**Type:** `boolean`
**Default:** the development rule of `@putnami/runtime` (`shouldExposeErrorStack()`): `NODE_ENV` neither `production` nor `prod`, no `K_SERVICE`, and `PUTNAMI_DEV_ERRORS` not `false`

Whether the app is in development mode. Affects error messages and debugging.

```typescript
react({
  isDevelopment: process.env.NODE_ENV === 'development',
})
```

### `page`

**Type:** `({ children }: { children?: ReactNode }) => ReactElement | undefined`
**Default:** `undefined`

Custom HTML page wrapper component. Overrides the default HTML template of
the pages rendered per request. A `.static()` page renders the framework's own
document, built at build time without `react()`: its head comes from the
document helpers (`Meta`, `Style`, `Favicon`, `HeaderLink`) the page and its
layouts render.

```typescript nocheck
react({
  page: ({ children }) => (
    <html lang="en">
      <head>
        <meta charSet="utf-8" />
        <title>My App</title>
      </head>
      <body>
        <div id="root">{children}</div>
      </body>
    </html>
  ),
})
```

### `notFound`

**Type:** `({ children }: { children?: ReactNode }) => ReactElement | undefined`
**Default:** `undefined`

Custom HTML template for 404 pages.

```typescript nocheck
react({
  notFound: ({ children }) => (
    <html>
      <head>
        <title>404 - Not Found</title>
      </head>
      <body>
        <div id="root">{children}</div>
      </body>
    </html>
  ),
})
```

## Environment-Based Configuration

Use environment variables and conditions for different environments:

```typescript
// src/main.ts
import { react } from '@putnami/web';

const isProduction = process.env.NODE_ENV === 'production';

export const app = () => application().use(
  react({
    isDevelopment: !isProduction,
    ssrTimeout: isProduction ? 3000 : 10000, // Longer timeout in dev
  })
);
```

### Shared Configuration

The `publicFolder`, `assetsDir`, `port` and `skipLoading` settings belong to `PutnamiConfig` from `@putnami/application`. They live under the `putnami:` YAML path of a configuration file (not under `putnami.react:`), which the generate step, the client build and the server all read. `react()`, `putnami.json` and `package.json#putnami` do not set them, and `PUTNAMI_ASSETS_DIR` sets `assetsDir` too:

```yaml
putnami:
  publicFolder: assets    # shared: affects static files and React
  skipLoading: true       # shared: skip loading generated routes
  react:
    scanFolder: app       # react-specific
    ssrTimeout: 5000      # react-specific
```

Set them there, not in `react()` nor in `putnami.json`: the generate step, the
client build and the server all read them from the configuration files, so the
prerendered pages, the client scripts and the route manifest land in the folder
the server serves. `react({ publicFolder })` takes no effect and logs a warning
when it names another folder; `react({ port })`, `react({ skipLoading })` and
the same keys in `putnami.json` or `package.json#putnami` take no effect and log
a warning.

## Configuration File

The pre-build generator reads its React settings from `putnami.json`, nested
under `react`:

```json
{
  "options": {
    "@putnami/web:generate": {
      "react": {
        "scanRoots": [
          { "path": "src/app" },
          { "path": "src/projects/web", "routePrefix": "/projects" }
        ]
      }
    }
  }
}
```

A known React-only option at the hook-block root is rejected before route
scanning or artifact writes. For example,
`options["@putnami/web:generate"].scanRoots` reports the corrected path
`options["@putnami/web:generate"].react.scanRoots`; it is not silently ignored.

Legacy `package.json#putnami` configuration remains supported, including its
historical flat React keys:

```json
{
  "putnami": {
    "scanFolder": "app",
    "autoScan": true,
    "ssrTimeout": 3000
  }
}
```

Nested `package.json#putnami.react` is also accepted. When both files configure
the same React setting, nested
`putnami.json#options["@putnami/web:generate"].react` wins. A `putnami:`
setting such as `publicFolder` in either file takes no effect and logs a
warning: set it as [Shared Configuration](#shared-configuration) shows.

## Custom HTML Templates

### Default Template

The default template is minimal. Customize it with the `page` option:

```typescript nocheck
import { react } from '@putnami/web';

export const app = () => application().use(
  react({
    page: ({ children }) => (
      <html lang="en">
        <head>
          <meta charSet="utf-8" />
          <meta name="viewport" content="width=device-width, initial-scale=1" />
          <link rel="icon" href="/favicon.ico" />
          <title>My App</title>
        </head>
        <body>
          <div id="root">{children}</div>
        </body>
      </html>
    ),
  })
);
```

### Using Document Helpers in Template

```typescript nocheck
import { documentHelper } from '@putnami/web';

react({
  page: ({ children }) => {
    const doc = documentHelper();

    return (
      <html lang={doc.lang}>
        <head>
          <meta charSet="utf-8" />
          <title>{doc.title}</title>
          {doc.headHtml && <div dangerouslySetInnerHTML={{ __html: doc.headHtml }} />}
        </head>
        <body>
          <div id="root">{children}</div>
        </body>
      </html>
    );
  },
})
```

## Options with no effect

The production client build is always minified, split into chunks and built
without source maps, and its scripts are written under `react/` in
`.gen/<publicFolder>/`.
`react()` still accepts the options earlier versions of this page showed, and
logs a warning for each one it is given:

| Option | What happens instead |
|---|---|
| `minify`, `sourcemap`, `splitting` | The production client build is minified, split, and has no source maps. Remove the option. |
| `buildEnable` | The generate step always builds the client. Remove the option. |
| `scriptsFolder` | The client scripts are written under `react/` in `.gen/<publicFolder>/`. Remove the option. |
| `publicFolder` | The pages are served from the folder the generate step wrote: set it as [Shared Configuration](#shared-configuration) shows. |
| `assetsDir` | The server reads it under `putnami:` in a configuration file, or from `PUTNAMI_ASSETS_DIR`. |
| `port`, `skipLoading` | The server reads them under `putnami:` in a configuration file. |

## Advanced Configuration

### Custom Route Generation

If you need custom route generation, you can disable auto-scanning and manually configure routes:

```typescript
import { ReactApplication } from '@putnami/web';

const reactApp = new ReactApplication();

// Manually configure routes
reactApp.reactPage('/', { page: HomePage, loader: homeLoader });
reactApp.reactLayout('/dashboard', DashboardLayout);

// Then use the HTTP plugin
export const app = () => application().use(reactApp.getHttpPlugin());
```

### Multiple Scan Paths

You can't directly configure multiple scan paths, but you can organize your routes:

```
src/
├── app/          # Main app routes
│   └── page.tsx
└── admin/         # Admin routes (if needed, use route groups)
    └── (admin)/
        └── page.tsx
```

### Custom Public Folder

The generate step writes the client scripts and the prerendered pages under
`.gen/<publicFolder>/`, and the server serves them from the same folder. Set it
under `putnami:` in a configuration file, which the three of them read, not in
`react()`:

```yaml
putnami:
  publicFolder: assets
```

This creates:
```
.gen/
└── assets/
    └── react/
        └── hydrate.main.js
```

## Troubleshooting Configuration

### Routes Not Found

If routes aren't being found:

1. Check that the pages are under `src/app`, or under the folder the `scanPath` of both `putnami.json` and `react()` names
2. Verify `autoScan` is `true`
3. Check that files follow naming conventions (`page.tsx`, `layout.tsx`, etc.)

### Build Issues

If client bundles aren't building:

1. Check for TypeScript errors
2. Verify `publicFolder` is accessible

### SSR Timeout

If you're getting SSR timeouts:

1. Increase `ssrTimeout`
2. Optimize slow loaders
3. Add loading states for slow operations

## Best Practices

1. **Use environment-based config** - Different settings for dev/prod
2. **Keep defaults when possible** - Only override what you need
3. **Test configuration changes** - Verify routes and builds work
4. **Document custom config** - Note any non-standard settings
5. **Use TypeScript** - Get type safety for configuration options

## Next Steps

- Learn about [File-based Routing](file-based-routing.md) for route structure
- Explore [Advanced Patterns](advanced-patterns.md) for complex setups
- Check [Troubleshooting](troubleshooting.md) for configuration issues
