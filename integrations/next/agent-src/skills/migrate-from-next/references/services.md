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
- `redirects`, `rewrites`, `headers`: a middleware that answers the
  redirect, calls the target or sets the headers.
- `output`, `transpilePackages`, `serverExternalPackages`, `experimental`,
  `poweredByHeader`, `logging`, `typescript`, `eslint`: dropped.

## Content Security Policy

Pages get a nonce-based CSP that blocks inline scripts other than the
framework's, third-party script hosts and foreign images. Next.js sent
none by default. Set the page policy with `react({ securityHeaders: {
contentSecurityPolicy } })` in `main.ts`: the default plus the hosts the app
loads and the hash of each inline script a library injects.
