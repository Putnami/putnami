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

Migrations the build script ran before `next build` run before the server
starts: in the `migrate()` hook of a plugin, or in the command that starts
the executable. A migrations folder read from the working directory is read
from the project folder.

## Steps before the build

What the build script ran before `next build` to produce code or assets, such
as `prisma generate` or a bundle of its own, is a command of the workspace that
the project's `build` depends on. Declare it once in a local extension, with
the files each step reads and writes, so Putnami caches it, restores its
outputs and runs it again when an input changes:

```json
// extensions/app-steps/putnami.extension.json
{
  "name": "app/steps",
  "cliContract": 14,
  "commands": {
    "app-generate": {
      "description": "Run what the app's build script ran before next build.",
      "run": [{ "id": "generate-db", "task": "generate-db" }]
    }
  },
  "tasks": {
    "generate-db": {
      "description": "Generate the database client.",
      "kind": "command",
      "command": "sh",
      "args": ["-c", "bun run generate:db:client"],
      "cwd": "{projectRoot}",
      "inputs": { "schema": { "from": "project", "files": ["prisma/**", "package.json"] } },
      "declares": {
        "outputs": {
          "client": { "kind": "directory", "root": "project", "path": "src/generated", "description": "The generated client." }
        }
      },
      "cache": { "enabled": true }
    }
  }
}
```

Add `"/extensions/app-steps"` to the `extensions` of `putnami.workspace.json`
and of the project's `putnami.json`, and make the commands that need the
outputs wait for it, in the project's `putnami.json`:

```json
{
  "commands": {
    "build": { "dependsOn": ["app-generate"] },
    "test": { "dependsOn": ["app-generate"] },
    "serve": { "dependsOn": ["app-generate"] }
  }
}
```

A step that must run every time, such as a check of the environment, sets
`"cache": { "enabled": false }`. One step waits for another of the same command
with `dependsOn` in `run`.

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

The plan lists the files of the app that no entry reaches, by kind. The
ambient declarations (`*.d.ts`) go with the first move. `putnami next migrate
--rest` carries the others at once, once the routes and pages have moved. A
file keeps its path in the project: `src/` under `src/`, and beside it
`scripts/`, `prisma/`, `public/`, the configs and the `Dockerfile`; in an app
that keeps its code at its root, that code goes under `src/`, and a folder or a
file at the root that is none of it, such as a test setup a config names, keeps
its path. It leaves out what git ignores, and lists by name, with the reason,
each file it does not carry: a route or a page still on Next.js, the
settings of the host that ran it, `.env` files, documents, the request
configuration of `next-intl`. A file whose counterpart holds other code is
named too, never overwritten. Then read what it carried:

- `public/`: add `staticFiles()` to `main.ts`.
- A path a config or a script writes from the root of the app, such as
  `./lib/db/schema.ts` in `drizzle.config.ts`, when that code lies under `src/`
  in the project: `migrate` lists each, edit it.
- A `Dockerfile`, a compose file and a CI workflow still build and start the
  Next.js app: point them at `putnami build` and at the executable.
- A script the project already names, `build`, `dev` or `test`, keeps the
  project's command: `migrate` lists the app's, and the scripts a package
  manager runs by itself, such as `postinstall`.
- `instrumentation.ts`: call its `register()` before the server starts. A
  `middleware.ts` or `proxy.ts` a `Dockerfile` or a script copies in place
  runs at runtime: port it as the middleware.
- Code no entry imports: a script, dead code or a module a test alone uses.
  Delete it when nothing uses it.

## Runtime reads at load

The build loads the route modules to type them: a module that reads
`process.env` or makes a database client outside any function, or in a
function it calls there, fails the build when the variable is unset. The plan
names each such module. A check that must run when the server starts, such as
a required secret, belongs in what starts it: the build also starts the
executable once, with `PUTNAMI_START_CHECK` set and none of the runtime
variables, so skip the check there. Read the
value on first use, behind a function or a getter:

```ts
let client: PrismaClient | undefined;
export const prisma = () => (client ??= new PrismaClient());
```

## Security headers

Putnami sends security headers on every answer, those of an API and of a
preflight included: `X-Frame-Options: DENY`, a `Permissions-Policy`,
`Strict-Transport-Security`, a `Content-Security-Policy` with `frame-ancestors
'none'` and others. Next.js sent none. An app that others embed, or whose `next.config` set headers of its own,
gives its own values, or `false` to send none, in `main.ts`:

```ts
http().useSecurityHeaders({ frameOptions: false, permissionsPolicy: false })
```

`frame-ancestors` is part of the page policy: give the whole policy, with the
origins that may embed the app, to `react()` as the next section says. A policy
given to `useSecurityHeaders()` replaces that of the pages, their nonce
included, so leave it out there.

## Requests Putnami refuses

Two defaults of `http()` that Next.js did not have:

- The origin guard answers 403 to a `POST`, `PUT`, `PATCH` or `DELETE` a
  browser sends from another site, such as a tracker or a widget others embed,
  or an API that answers CORS. Trust the origins,
  `http({ originGuard: { trustedOrigins: ['https://admin.example.com'] } })`;
  when any site may call and no route reads a cookie, turn it off with
  `originGuard: false`.
- A request body over 1 MiB answers 413. Raise the limit where it is needed,
  `endpoint().maxBodySize(bytes)` on an upload, or for every route with
  `http({ maxBodySizeBytes })`.

## Content Security Policy

Pages get a nonce-based CSP that blocks inline scripts other than the
framework's, third-party script hosts and foreign images. Next.js sent
none by default. Set the page policy with `react({ securityHeaders: {
contentSecurityPolicy } })` in `main.ts`: the default plus the hosts the app
loads and the hash of each inline script a library injects. The plan lists
the hosts of the elements the app renders with a literal `src`, the image
hosts of `next.config`, and the packages known to inject an inline script
or `data:` fonts, with a suggested policy.
