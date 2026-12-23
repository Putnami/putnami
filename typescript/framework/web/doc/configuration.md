# Configuration

Complete reference for configuring `@putnami/web` to match your project's needs.

## Configuration Options

The React plugin accepts configuration through the `react()` function:

```typescript
import { react } from '@putnami/web';

export const app = () => application().use(
  react({
    ssrTimeout: 5000,
    // ... other options
  })
);
```

The options of `react()`, such as `csrf`, `securityHeaders`, `ssrTimeout` or
`page`, reach the application that serves the pages. The generate step, which
writes the routes and builds the client, does not run `react()`: it reads the
pages folder (`scanPath`, `scanRoots`) from the configuration files, as
[Pages Folder](#pages-folder) shows, and the folder it writes to
(`publicFolder`) from them too, as
[Shared Configuration](#shared-configuration) shows. Every option can also be set
under `putnami.react` (`putnami` for the shared ones) in a configuration file
or in `CONFIG_DATA`; a value set there takes precedence over the one given to
`react()`.

`react()` does not take the settings that only the configuration files hold:
the shared `putnami:` settings (`publicFolder`, `assetsDir`, `port`,
`skipLoading`), the pages folder (`scanPath`, `scanRoots`), `vendorChunk` and
`public`.
TypeScript rejects them in a `react({...})` call.

## Configuration Reference

### Pages Folder

The pages live in `src/app` unless a configuration file names another folder
under `putnami.react:`. The generate step and the server both read it there,
so the server loads the routes from the folder the generate step wrote them
from. Set it nowhere else: `react()` does not take `scanPath` nor `scanRoots`,
and the same keys in `putnami.json` or `package.json#putnami` take no effect
and log a warning.

#### `scanPath`

**Type:** `string | undefined`
**Default:** `src/app`

The folder that holds the pages, relative to the project root.

```yaml
# conf/.env.yaml
putnami:
  react:
    scanPath: src/routes
```

The folder can lie outside the project, such as the `src/app` folder of a
workspace library:

```yaml
# conf/.env.yaml
putnami:
  react:
    scanPath: ../../libs/site/src/app
```

Its route module is still generated under the project's `.gen/`, in
`.gen/@external/`, so it resolves `@putnami/web` from the project and the
server loads it and serves the pages.

The extension's inputs stop at the project directory, so the project declares
a pages folder outside it, whether `scanPath` or a `scanRoots` entry names it.
The build cache key then covers it, and `putnami serve` rebuilds on an edit
there:

```json
{
  "options": {
    "@putnami/typescript": { "filePatterns": ["../../libs/site/src/app/**"] }
  }
}
```

A command of the CLI, such as `putnami build`, `putnami serve` or
`putnami test`, refuses an outside folder that no `filePatterns` of the
`@putnami/typescript` layer names whole, and prints the line to add; a
pattern of a command layer such as `options.build`, or one that names a
folder above, does not count, since the generate step does not key on it.
It refuses a folder outside the workspace, declared or not: no cache key
reads it. A run without the CLI, such as `putnami-generate`, keys and watches
nothing, so it refuses neither. A page there that imports `@putnami/web` must
resolve the project's copy of the package: the generate step names the first
page whose import resolves another copy, or none, and the fix is to add
`@putnami/web` to the dependencies of the package that holds the folder.

#### `scanRoots`

**Type:** `Array<{ path: string; routePrefix?: string }> | undefined`
**Default:** `undefined`

Several folders of pages, each mounted under an optional URL prefix. This is
useful for module-owned UI folders such as `src/projects/web` and
`src/tasks/web`.

```yaml
# conf/.env.yaml
putnami:
  react:
    scanRoots:
      - path: src/app
      - path: src/projects/web
        routePrefix: /projects
      - path: src/tasks/web
        routePrefix: /tasks
```

If `routePrefix` is omitted and the folder name is `web` (or `(web)`), the parent folder name is used as prefix.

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
`_csrf` form field (`<CsrfInput />`, which renders the token masked anew for
each response) — or they are rejected with `403`.

A page served from the page cache (`page().cache({ ttl })`) carries the token
of each visitor: the cache stores a marker in place of the token, and each
response gets the token of its own cookie. A prerendered static page carries no
token.

A page that renders the token is sent `private`, whatever its `maxAge` or
`sMaxAge`, so no CDN or proxy serves one visitor's token to the others: `public`
and `s-maxage` are dropped, and `no-cache` is added when no `max-age` remains. A
page that renders no token keeps its shared `Cache-Control`.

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

### `securityHeaders`

**Type:** `boolean | SecurityHeadersOptions`
**Default:** `true`

The security headers: `Content-Security-Policy`, `X-Content-Type-Options`,
`X-Frame-Options`, `Referrer-Policy`, `Permissions-Policy`,
`Strict-Transport-Security` (over HTTPS) and `X-XSS-Protection`. `true` sends
the defaults on the pages, `false` sends none. An object takes the options of
`http({ securityHeaders })` and hands them to the server: they set the headers
of every response the application sends, API answers included, as if
`http()` had been given them. Each header the object names takes its value, a
header set to `false` is omitted, and the others keep their default.

The framework renders inline scripts in every page: the hydration data, the
hydration bootstrap, the scripts React streams. A page rendered on request
stamps each one with a nonce drawn for that request, and the headers add
`'nonce-<value>'` to the `script-src` of the policy. A prerendered page carries
no nonce; the headers add the hashes of its head scripts instead, as
[Rendering Modes](rendering-modes.md) describes. A strict policy therefore
needs no `'unsafe-inline'`:

```typescript
import { application } from '@putnami/application';
import { react } from '@putnami/web';

const contentSecurityPolicy = [
  "default-src 'self'",
  "script-src 'self'",
  "style-src 'self' 'unsafe-inline'",
  "img-src 'self' data:",
  "connect-src 'self'",
  "object-src 'none'",
  "frame-ancestors 'none'",
  "base-uri 'self'",
  "form-action 'self'",
].join('; ');

export const app = () => application().use(react({ securityHeaders: { contentSecurityPolicy } }));
```

A page of this application rendered on request answers with a policy whose
`script-src` reads `'self' 'nonce-…'`, and each of its `<script>` tags carries
`nonce="…"` with the same value. A script your own markup renders inline is
blocked, unless `<Script>` writes it, which stamps the nonce: load it from a
file under `'self'`, or list the `'sha256-…'` hash the browser's console prints
in `script-src`, as for the inline script a library renders. Keep `frame-ancestors` in
the policy: it replaces the `frame-ancestors 'none'` policy JSON answers carry
by default.

In development, the server log warns when the policy refuses a stylesheet,
font, icon or script the page's head names, such as a `<Style href>` on another
origin: one block per route, with a line per origin that names the directive to
extend. `putnami serve` sets it apart from the request lines. A refused
stylesheet loads its own fonts and images once it is allowed: they need
`font-src` and `img-src`, and only the browser's console reports them, like an
image or an inline script of the page body. A script the head writes with the request's nonce runs whatever its
origin, so only scripts without it are checked. The check reads the policy
these options set: a policy a middleware of your own sets on the response is
not checked. A production server checks nothing.

Set the headers in one place. When `http({ securityHeaders })` sets a header
too, its value wins; `http({ securityHeaders: false })` turns every header off.
When two `react()` plugins set the same header, the first one registered wins.
A configuration file sets only `true` or `false`, as
`putnami.react.securityHeaders`: `false` there turns the headers of the pages
off, and `true` keeps the object given to `react()`.

### `compression`

**Type:** `boolean`
**Default:** `true`

Compress page HTML for a request whose `Accept-Encoding` accepts it: Brotli
when the request accepts `br`, gzip when it accepts gzip and not Brotli, the
plain HTML otherwise. Every HTML page answer, its `304` included, carries
`Vary: Accept-Encoding`, so a cache in front keeps one answer per coding; a
redirect or a route data answer on a page route is left as it is.

- A rendered page compresses as it streams, at the levels that cost the least
  CPU for their bytes (Brotli 2, gzip 3). A document rendered in one go is
  compressed in one call; a page with a pending Suspense boundary sends its
  compressed shell first and each boundary as it resolves. The page a form
  posted without JavaScript answers is compressed the same way.
- A pre-rendered page (`.static()`, SSG or ISR) is compressed once per document
  and coding, at higher levels (Brotli 9, gzip 6), and served from memory
  afterwards. An SSG page keeps its bytes with the build's file it serves. An
  ISR or live-cached page keeps them in a table of its route, by cache key and
  locale, that holds the first 1,024 documents the route serves and replaces
  an entry when its document changes; it releases no entry when the cache
  drops one. A cached page past that bound, and a path the build did not
  write, rendered for its request, are compressed for each request at the
  per-request levels.
- A string or byte body under 1 KiB is sent as it is; a streamed page is
  always compressed.
- A coded answer carries the weak ETag of its coding: `W/"<tag>-br"` or
  `W/"<tag>-gzip"` for a page whose ETag is `"<tag>"`, as RFC 9110 asks of
  another representation. An `If-None-Match` that names it, weak or strong, in
  a list or as `*`, gets a `304`; the tag of another coding gets the page.

`bench/html-compression` measures the cost per page size: on a 4-vCPU Xeon,
Brotli 2 compresses a 40 KB page to 3.7 KB in about 90 µs.

Set to `false` to send pages plain, for example when a reverse proxy or a CDN
compresses them, or to leave per-request work out of a profile:

```typescript
react({
  compression: false, // Send page HTML uncompressed
})
```

Client scripts and stylesheets do not depend on it: the build writes them
gzipped (see [Styling](./styling.md)).

### `vendorChunk`

**Type:** `boolean`
**Default:** `true`

Build React into one client file of its own, `react-vendor/react.<hash>.js`,
named by a hash of its bytes alone. The hydration bundle and the islands bundle
both import it, and every page that loads client JavaScript preloads it with
`<link rel="modulepreload">`. The file is served, like every client script,
with `Cache-Control: public, max-age=31536000, immutable`.

React changes far less often than the application. Without its own file, React
sits inside `hydrate.main.<hash>.js`, whose name changes with any page edit,
so each deploy makes every returning visitor download React again; the islands
bundle also carries a copy of its own. With it, a deploy that leaves React
unchanged keeps the file's URL, and the browser keeps it in its cache.

What it changes, measured on the `03-web` sample in Chromium with the CPU
slowed four times; the sizes are the gzip bytes the browser downloaded:

| Visit | React in each bundle | React in its own file |
|---|---|---|
| Returning, after a deploy of the application | 84.9 KB downloaded | 18 KB downloaded |
| A page with islands, then a hydrated page | 154 KB downloaded | 92 KB downloaded, hydrated ~35 ms sooner on a 40 ms, 10 Mbit/s link |
| First, with an empty cache | 84.9 KB, one script and its chunks | 89.3 KB, one request more, hydrated 15 to 20 ms later on that link |

A first visit pays about 4.4 KB gzip and one request. The file holds every
client export of React, where a bundle drops those it does not use, and each
bundle carries a short module, about 800 bytes, that lists those exports. The
route manifest counts the file in the client JavaScript budget of each route
that loads client JavaScript: on `03-web`, a hydrated route's budget grows by
about 3.8 KB and the islands route's by about 4.9 KB.

Benchmarks that load each page once, with an empty cache, see only that cost:
the `web` benchmark's `client_js_bytes` is about 4.4 KB higher with this default
than without it. The default favours the visitor who comes back, the common
case, over a score that measures only the first visit.

The React file exports every name of React's production and development
builds, so an import of a development-only name such as `act` still builds. A
named import of a name React does not export at all, such as `findDOMNode`,
which React 19 removed, fails the build with a message that names it; with
React in each bundle, that import built and bound `undefined`. Import the
module as a namespace, update the package that imports it, or set this
option to `false`.

The client build reads the setting; `react()` cannot change it, and warns when
it is given. Set it to `false` to keep React in each bundle, for example for a
site whose visits are mostly first visits:

```json
{
  "options": {
    "@putnami/web:generate": {
      "react": {
        "vendorChunk": false
      }
    }
  }
}
```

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

### Environment variables in client code

The browser has no `process`. Of the `process.env` reads, a client bundle replaces `process.env.NODE_ENV`, with its value at build time, and the public settings the configuration declares:

| Bundle | `process.env.NODE_ENV` |
|---|---|
| The production client build | `"production"` |
| The development client of `putnami-dev`, served by Bun's dev server | The dev server's own `NODE_ENV`, `"development"` when it is unset |

A library that reads `process.env.NODE_ENV`, such as React or a state library, runs unchanged, and the code it guards with `process.env.NODE_ENV !== 'production'` drops out of the production bundle.

#### `public`

**Type:** `Record<string, string> | undefined`

The public settings: values client code reads as `process.env.<name>`, in a component or at the top of a module, which no loader can serve. Declare them under `putnami.react.public` in `conf/.env.yaml`:

```yaml
# conf/.env.yaml
putnami:
  react:
    public:
      basePath: /docs
      cloudMode: "on"
```

```typescript
// src/config.ts, imported by pages and client code
export const basePath = process.env.basePath ?? '';
```

- The production client build inlines each value where the code reads it as `process.env.<name>`: the bundle holds `"/docs"`, not a `process` read. `conf/.env.yaml` is an input of the build, so a changed value builds again. Write the read in that form: a destructuring of `process.env` stays a `process` read, which throws in the browser, and the build warns of it. So does `process.env?.basePath` on a Bun older than 1.5.0; Bun 1.5.0 and later inline it as they do `process.env.basePath`.
- Under `putnami-dev`, the client entry imports a generated module before any other module: it sets the values in `process.env`, with `process.browser` set to `true`, as the browser builds of Node packages expect.
- On the server, the generated application imports the same module first: the render reads the value the client reads, which the module sets in `process.env`, a prerendered page included. A module the server loads before the generated application, such as the serve entry or a service it imports, reads the environment as it is: read a public value in modules the pages import.

The trade-off: a value is the build's. Changing it, or serving another value per environment, takes a new build, and the server keeps the build's value even when its own environment differs. A value read per request, or one that must change without a build, comes from a loader's data, which the server reads from its configuration.

The block is read from `conf/.env.yaml` alone, as written, since the build's cache key holds that file: the block in another configuration file, such as `conf/.env.local.yaml` or `conf/.env.production.yaml`, in `putnami.json`, or a value that reads a variable (`${BASE_PATH}`) fails the build. A name is an identifier, such as `basePath`, and a value is a string, as an environment variable is. `NODE_ENV` is the build's own, and a name the server's environment also sets, such as `PORT`, takes the public value on the server. Only the names the block lists reach the bundle: a server value, such as `process.env.API_KEY`, stays out of it. `react()` does not take the block.

Any other `process.env` read, such as `process.env.API_URL` or `process.env.PLAYWRIGHT`, stays as written and throws `process is not defined` in the browser. The build of the pages' client bundle warns of each such read it keeps (`web.client-env-read`; an island bundle is not scanned), with the variable, the file, the line and the fix: declare the value public, or read it in a loader. A read is reported when the bundle still reads the variable, in a module of the project whose code is in the bundle, other than `NODE_ENV`, that no `typeof process` test guards, on its line or as the block that line opens.

### Shared Configuration

The `publicFolder`, `assetsDir`, `port` and `skipLoading` settings belong to `PutnamiConfig` from `@putnami/application`. They live under the `putnami:` YAML path of a configuration file (not under `putnami.react:`), which the generate step, the client build and the server all read. `react()`, `putnami.json` and `package.json#putnami` do not set them, and `PUTNAMI_ASSETS_DIR` sets `assetsDir` too:

```yaml
putnami:
  publicFolder: assets    # shared: affects static files and React
  skipLoading: true       # shared: skip loading generated routes
  react:
    scanPath: src/routes  # react-specific: the pages folder
    ssrTimeout: 5000      # react-specific
```

Set them there, not in `react()` nor in `putnami.json`: the generate step, the
client build and the server all read them from the configuration files, so the
prerendered pages, the client scripts and the route manifest land in the folder
the server serves. `react()` does not take them, and the same keys in
`putnami.json` or `package.json#putnami` take no effect and log a warning.

## Configuration File

The pre-build generator reads its other React settings from `putnami.json`,
nested under `react`:

```json
{
  "options": {
    "@putnami/web:generate": {
      "react": {
        "ssrTimeout": 5000
      }
    }
  }
}
```

A known React-only option at the hook-block root is rejected before route
scanning or artifact writes. For example,
`options["@putnami/web:generate"].ssrTimeout` reports the corrected path
`options["@putnami/web:generate"].react.ssrTimeout`; it is not silently ignored.

Legacy `package.json#putnami` configuration remains supported, including its
historical flat React keys:

```json
{
  "putnami": {
    "ssrTimeout": 3000
  }
}
```

Nested `package.json#putnami.react` is also accepted. When both files configure
the same React setting, nested
`putnami.json#options["@putnami/web:generate"].react` wins. A `putnami:`
setting such as `publicFolder`, or the pages folder (`scanPath`, `scanRoots`),
in either file takes no effect and logs a warning: set it as
[Shared Configuration](#shared-configuration) and [Pages Folder](#pages-folder)
show.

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
The generate step logs a warning for each of these keys it is given in
`putnami.json` or `package.json#putnami`:

| Option | What happens instead |
|---|---|
| `minify`, `sourcemap`, `splitting` | The production client build is minified, split, and has no source maps. Remove the option. |
| `buildEnable` | The generate step always builds the client. Remove the option. |
| `scriptsFolder` | The client scripts are written under `react/` in `.gen/<publicFolder>/`. Remove the option. |
| `publicFolder` | The pages are served from the folder the generate step wrote: set it as [Shared Configuration](#shared-configuration) shows. |
| `assetsDir` | The server reads it under `putnami:` in a configuration file, or from `PUTNAMI_ASSETS_DIR`. |
| `port`, `skipLoading` | The server reads them under `putnami:` in a configuration file. |
| `scanPath`, `scanRoots` | The generate step and the server read them under `putnami.react:` in a configuration file: see [Pages Folder](#pages-folder). |
| `scanFolder`, `autoScan` | The pages folder is `scanPath` or `scanRoots` under `putnami.react:` in a configuration file. Remove the option; the server warns about it under `putnami.react:` in a configuration file too. |

The client build runs in a Bun process of its own, started from the Bun that
runs the build: `BUN_PATH` is not read, so the build cannot run a Bun other
than the one its task keys.

The translation catalog sync runs under `NODE_ENV=development`, whatever your
shell sets, and its key reads the project's `bunfig.toml` and the `.env`,
`.env.local` and `.env.development` files Bun loads.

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

1. Check that the pages are under `src/app`, or under the folder `putnami.react.scanPath` (or `scanRoots`) names in a configuration file
2. Check that files follow naming conventions (`page.tsx`, `layout.tsx`, etc.)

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
