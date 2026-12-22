# Vercel and Next.js services

| Before | After |
|---|---|
| `@vercel/blob` `put()` | A public `Bucket` of `@putnami/storage`, below |
| `@vercel/functions` `geolocation`, `ipAddress` | A module that reads `x-forwarded-for` and the same geo headers |
| `@vercel/functions` `waitUntil`, `after()` of `next/server` | Call the function and let the promise run |
| `@vercel/analytics`, `@vercel/speed-insights` | Dropped, or the vendor's framework-free script |
| `@vercel/otel`, `instrumentation.ts` | Putnami's telemetry, on when `OTEL_EXPORTER_OTLP_ENDPOINT` is set |
| `instrumentation-client.ts` | A module the root layout imports in an effect |
| `botid` | Dropped: no counterpart; say so |
| `@vercel/kv`, `@upstash/*`, `redis`, Drizzle, Prisma | Unchanged: they are plain clients |
| `next/font/google`, `next/font/local` | A stylesheet `@font-face`; dropped when no CSS rule reads the font's variables |
| `next/dynamic` | `React.lazy` and `<Suspense>`; `ssr: false` renders after hydration |
| `import "server-only"` | Removed: it throws outside a React server build |

## Storage

Declare a public bucket, `Bucket("files", { public: true, ... })`, add
`storagePlugin()` and `storageServer()` in `main.ts`, and write with
`storage("files").put(key, bytes, { contentType })`. `url(key)` answers a
same-origin path under `/_storage/`. Keep the answer shape the client
reads (`url`, `pathname`, `contentType`). Vercel Blob suffixed names at
random: use `<uuid>/<name>` keys when names may collide. In development,
`storage: { backend: file, dataDir: .data/storage }` in `conf/.env.yaml`.

## Build-time database migrations

What the build script ran before `next build` runs before the server
starts: in the `migrate()` hook of a plugin, or in the command that starts
the executable. A migrations folder read from the working directory is read
from the project folder.

## next.config keys

- `images`: no optimizer; `<img>` loads any source, and the page CSP
  decides which.
- `reactCompiler`: Bun's build runs no Babel plugin; the app runs without
  the compiler.
- `basePath`, `assetPrefix`: drop them with the base path unless the app
  must live under a prefix.
- `env`: see the client `process.env` row of [mapping.md](mapping.md).
- `rewrites`: `http().rewrite((req, path) => newPath)` in `main.ts`, which
  serves a path from another route before matching, the query kept; return
  `undefined` to leave a path as it is.
- `redirects`: a middleware that answers `redirect(destination)` for the
  source paths; `headers`: a middleware that sets them on the answer
  `next()` returns ([middleware.md](middleware.md)).
- `output`, `transpilePackages`, `serverExternalPackages`, `experimental`,
  `poweredByHeader`, `logging`, `typescript`, `eslint`: dropped.

## Files no route reaches

The plan lists the files of the app that no entry reaches, by kind; `migrate`
carries none unless named. Port each, or drop it on purpose:

- `public/`: move the folder to the project (a link to the app's folder is
  not staged) and add `staticFiles()` to `main.ts`; `migrate` copies a file
  of it that code imports to the same place.
- `instrumentation.ts`: call its `register()` before the server starts. A
  `middleware.ts` or `proxy.ts` a `Dockerfile` or a script copies in place
  runs at runtime: port it as the middleware.
- Code no entry imports: a script, dead code or a module a test alone uses.
  `putnami next migrate <file>` copies it; delete it when nothing uses it.

## Runtime reads at load

The build loads the route modules to type them: a module that reads
`process.env` or makes a database client outside any function fails the
build when the variable is unset. The plan names each such module. Read the
value on first use, behind a function or a getter:

```ts
let client: PrismaClient | undefined;
export const prisma = () => (client ??= new PrismaClient());
```

## Content Security Policy

Pages get a nonce-based CSP that blocks inline scripts other than the
framework's, third-party script hosts and foreign images. Next.js sent
none by default. Set the page policy with `react({ securityHeaders: {
contentSecurityPolicy } })` in `main.ts`: the default plus the hosts the app
loads and the hash of each inline script a library injects. The plan lists
the hosts of the elements the app renders with a literal `src`, the image
hosts of `next.config`, and the packages known to inject an inline script
or `data:` fonts, with a suggested policy.
