# Run a Next.js app with Putnami

`@putnami/next` turns a Next.js app into a Putnami project whose build, lint
and test run the app's own scripts. The app keeps working while you move it to
a Putnami TypeScript project, route by route, with the `migrate-from-next`
skill the extension ships.

## Adopt it

At the root of the repository, where the app's `next.config` lies:

```bash
putnami init --from next
```

`init` writes a workspace that declares `@putnami/next`, installs it, opts the
workspace into its agent content, and runs `putnami projects sync`. It also
declares the Putnami registry for the `@putnami` npm scope under `registries`,
as `putnami init` does for a TypeScript workspace: the framework packages the
Putnami project depends on install from there on every channel, while
npmjs.org carries only promoted releases. In a
workspace that already exists, `putnami init --from next` previews what it
would declare, and `--apply` writes it; opt into the skill with
`extension:@putnami/next` in `agentArtifacts`.

Each directory that holds a `next.config.js`, `.mjs`, `.cjs`, `.ts` or `.mts`
and a `package.json` that depends on `next` becomes an application project,
named by its package name.

The workspace root is never a project, so `init --from next` first moves an
app that sits at the root of the repository under `apps/<name>`, `<name>` being
its package name without a scope; a rerun with `--apply` does the same. It
moves every root entry but the repository's own files (Git, CI and editor
settings, `README.md`, the license), the lockfiles, the package manager's
workspace files and patches, the toolchain pins, the code owners and
Renovate, changesets and Git hook settings, the `putnami.*` files and what Putnami
and the agent hosts write, the `migration/` folder that holds the migration's
notes (init names it; an app that uses a `migration/` folder of its own moves
it by hand), and the directories that hold a `package.json`, a
`putnami.json` or a `putnami.extension.json` at any depth: another package or
project of the repository. An app that is also the root of a pnpm workspace
moves the same way: its other packages stay where they are, and
`apps/<name>` is added at the end of the `packages` of `pnpm-workspace.yaml`
unless one of its patterns, such as `**` or `apps/*`, already holds it. The
new root `package.json` keeps the app's `devDependencies`, whose tools pnpm puts
on those packages' scripts, and init names the packages that stay. The root
tool configs the packages may have read, such as the ESLint, Prettier, Biome
and Stylelint configs, `turbo.json` and `tsconfig.base.json`, move with the app,
which reads them relative to its own directory: init names them, so the
packages get their own or a shared config package. A package whose `tsconfig`
extends a root file the app takes with it, such as `../../tsconfig.json`,
stops init: move the shared options to a package of the workspace, such as
`packages/tsconfig` with a `package.json`, which stays where it is, and extend
it from both first.
A pattern that excludes `apps/<name>`, such as `!apps/**`, also stops it. An app
that is the root of an npm or Yarn workspace is not moved, since its
`package.json` lists the members: move it by hand. The app's `.gitignore` gets
every pattern the root `.gitignore` anchors at the root, such as `/.next/`,
`/node_modules` or `/test-results/`, which would no longer reach what moved. It then writes a root
`package.json` with the app's `type`, `packageManager`, `engines`, `overrides`,
`resolutions` and `pnpm` settings, and lists `apps/<name>` as the workspace's
member: in its `workspaces`, or under pnpm in the `packages` of
`pnpm-workspace.yaml`. Under Yarn, an app without a `version` gains
`"version": "0.0.0"`, which Yarn classic requires of a member. A
`pnpm-workspace.yaml` in a form the move does not edit, such as one with a
directive, a flow mapping or `packages` as a flow list, stops init and asks you to move the app by hand. In a workspace that already declares `@putnami/next`, a
rerun of `init --from next` without `--apply` reports the move and writes
nothing. A Playwright or Cypress suite stays at the root with its config, so
it survives the app's removal at the end of a migration: every config, such as
`playwright.config.ts` and a `playwright.api.config.ts` a script names with
`-c`, the directory each Playwright config names as its `testDir`, and
`cypress/` beside a Cypress config. A `testDir` in a root folder that holds
only suites keeps that folder whole; one in a folder the app takes, which holds
other files of the app, such as `tests/e2e` beside `tests/unit`, leaves for a root folder of
its own, `e2e`, and its config's paths follow. A relative path a suite file
imports from the app, such as `../../src/lib/crypto`, and a path a config
names into the app, such as a `globalSetup`, are rewritten to their place in
`apps/<name>`. A `.env` file the suite names, such as the `.env.local` a
config loads with `dotenv`, stays at the root, and the app gets a copy. The scripts that only run the suite move from the app's
`package.json` to the root one, which also gets the runner and each package the
suite imports, and a script that runs each other script of the app in the app,
so a web server command such as `pnpm dev` still starts it. The app's own
`test` task then runs nothing when its test script was the suite's. The move
names the other `.env` files, which leave with the app, the files that stay
at the root and name a folder the app takes, such as a CI workflow. A path
of the app into a workspace package that stays, such as `./packages/**` in a
script of its `package.json`, a path of its `tsconfig.json`, a script that
writes into `packages/` or an import, is rewritten from the app's place,
`../../packages/**`. The move names the files it rewrote, and those that still
name such a folder, such as a `Dockerfile`, to edit by hand. It stops, with the step to take, on what
it cannot tell apart: a `testDir` it cannot read, in a folder that stays at
the root, such as a package of the workspace, or with no free root folder to
leave for, a script that runs the suite beside other commands, and a hook of
such a script.
Run the package manager's install at the root afterwards, and commit
the move alone. When
`apps/<name>` exists, init stops and asks you to move the app by hand.

A directory whose `putnami.json` names other extensions is left to them: a
project you create for the migrated app is not adopted.

## What each command runs

| Command | Runs |
|---|---|
| `putnami build` | The app's `build` script |
| `putnami lint` | The app's `lint` script |
| `putnami test` | The app's `test` script |

Each runs in the app's directory with its package manager: the
`packageManager` field of the nearest `package.json` that has one, else the
manager of the nearest lockfile (`pnpm-lock.yaml`, `yarn.lock`, `bun.lock`,
`package-lock.json`), looking up to the workspace root, else npm. Before it,
the task checks that `node` runs. The package manager resolves `next` as the
script would, from the app's own `node_modules` or a hoisted one: install the
app's dependencies with its package manager first. The build, lint and test
of one app never run at once, since each writes its `.next` folder: `putnami
build,test` runs them one after the other.

An app without one of the scripts runs nothing for that command, and the sync
disables it in the app's `putnami.json`. An app with none of the three is no
project. Putnami caches no result: Next.js
keeps its own cache, and the task always runs.

## The sync and validate

`putnami projects sync` writes in each app's `putnami.json` the extension, the
`next` tag, `disable.jobs` for each missing script, and, for an app below the
workspace root, the root lockfile as a file that selects it.
When an app goes, such as once its Next.js config is deleted at the end of a
migration, the sync removes the extension, the tag, the jobs and the file
patterns from its `putnami.json`. A `package.json` that cannot be read beside a
Next.js config fails the sync, naming the file.
`putnami validate` fails with `next.sync_stale` when a sync would change one,
such as after a script is added: run `putnami projects sync` and commit the
result.

## Plan and migrate

Both commands run with Bun: the version the root `package.json` pins in its
`packageManager`, installed by Putnami or on `PATH`, else the one on `PATH`,
else the newest Putnami installed for `@putnami/typescript`, which the Putnami
project you migrate to declares. They read the app with the TypeScript it
resolves and install none, so install its dependencies first. `--app` names the app when the workspace
holds several. `--app`, `--to` and `--md` name paths inside the workspace, and
`--to` names the directory of a Putnami project, which holds a `putnami.json`.

```bash
putnami next plan --to apps/web --md migration-plan.md
putnami next migrate /api/history --to apps/web
putnami next migrate /api/history --to apps/web --apply
putnami next migrate src/app --to apps/web --apply
putnami next migrate route --to apps/web --apply
putnami next migrate --rest --to apps/web --apply
putnami next plan --ported 'app/(auth)/auth.ts'
```

`putnami next plan` writes `.putnami/next/plan.json`, and the Markdown `--md`
names: each route handler with its methods, page, layout, server action,
middleware, auth module and shared module of the app, with its path in the
project, the rule of the skill's mapping that ports it and whether it is
ported, in the order to port them, routes under a hidden directory such as
`.well-known` included, with the number of app modules each pulls, the
heaviest named, since migrating it first copies most of the app; then what has no counterpart, such as the Pages
Router, a parallel route or the `images` key of the config `next.config`
exports; then the `next.config` keys that have one, such as `rewrites`,
which `http().rewrite()` serves, and the `env` values the client reads,
which go under `putnami.react.public`; then the headers Putnami sends that
Next.js did not, the origin guard and the 1 MiB body limit it applies, and what the app's build script ran beside `next build`; then the files of the app no entry
reaches, by kind: `public/`, tests, database migrations, `instrumentation.ts`,
config files, and code nothing imports. Its guided steps name each module
that reads `process.env` or makes a database client, such as a Prisma
client, outside any function or in one it calls there, which fails the build when a variable is unset.
It lists the sources the default page policy refuses: the hosts of the
elements the app renders with a literal `src`, the image hosts of
`next.config`, and the inline script of `next-themes` or the `data:` fonts of
KaTeX, with a suggested policy; and the runner of the app's tests, which
`putnami test` follows from the project's `test` script. When no page, route handler, Pages
Router source or generated `sitemap`, `robots` or `manifest` is left on
Next.js, it says so. An entry ported by hand, such as the auth module, is
recorded with `--ported`, a file, a directory or a URL path, in
`next-ported.json` beside the app; the plan then reads it ported by hand.

`putnami next migrate` takes a file of the app, a directory of it, or the URL
of a page or route handler, such as `/`, `/api/history` or `/chat/:id`, or
`route` or `page`, for every entry of that kind, unless the app holds a file or
a folder of that name. One run moves all it names, and reads the app once: name
the app directory, such as `src/app`, to move everything. A page of a parallel
slot, an intercepting route and a route under a hidden directory stay, and are
listed under "Not carried"; a run that names nothing else fails. A
layout is named by its file, and so is a file no entry reaches that is code,
a test or a file of `public/`, which it copies. With `--rest` in place of a
name, it copies every file no route or page reaches, once those have moved:
tests, scripts, database files, `public/` and tool configs, but those git
ignores. Each keeps the path it had in the app; in an app that keeps its code at
its root, a file beside that code goes under `src/` with it. It adds to the project's `package.json`
the scripts the project lacks that do not run Next.js, and the packages whose
commands they run, and names each file it leaves, with the reason, such as
`vercel.json` or a `.env` file. It writes the paths of the app's Biome config as
they are in the project, leaves out the folders a build generates, and drops a
preset for Next.js. It points the imports of the end-to-end suite at the root
that name the app's code at the project's copy, and lists the other lines that
name the app's directory. The first move of any kind also takes the app's
ambient declarations (`*.d.ts`) and, in the project's `package.json`, its
`"type"`, and turns off in the project's `tsconfig.json` the strictness flags
the app has off, but those the file sets. A file the project's template wrote and nobody edited, such as
`src/app/not-found.tsx`, gives way to the app's. A route handler or a page moves: it leaves the Next.js app, a route handler
under `/api` under `src/api/` without its route groups and its leading `api`
segment, one outside `/api` under `src/routes/`, which a second `api({
scanPath })` serves without prefix, a page under `src/app/`. The other files
of its folder, its tests and contracts included, move with it when no file
left in the app imports them, and are copied otherwise. Every other entry, a
shared, auth or server action module, the middleware or a layout, is copied,
since the routes left on Next.js still use it: a module of `app/api/` under
`src/api/`, any other module of `app/` and a layout under `src/app/` with
their paths, a file of `public/` under the project's `public/`, any other
file of the app under `src/`. A module thus has one counterpart, whichever
move copies it. The plan then reads it ported, and its Next.js copy is
deleted at the end of the migration. Migrate also copies the app modules they
import that the project lacks, and leaves a module outside the app where it
is. It rewrites the imports the move breaks, static and dynamic: a relative
import, an import through the app's alias whose target lands elsewhere, such
as `@/app/api/chat/schema`, which becomes `@/api/chat/schema`, an import of a
file an earlier migrate moved, and an import in the project of a file this
one moves. An import of a moved route's method names its handler, `import {
handlePOST as POST }`; a namespace import reads the handlers,
`send.handlePOST`, and a dynamic import resolves to the module with each
method bound to its handler. A module's tests, `<name>.test.ts` beside it or
in `__tests__/`, are copied with it, and the modules a test mocks are rewritten
as its imports are. It lists the files left in the app that
import a moved file. It adds to the project's `package.json` each package the code it writes
imports that the app's `package.json` declares, at the version installed for
the app, which its lockfile resolved, with its `@types/` package; a package
the project has keeps its version, and a package whose import is a guided
step, such as `next` or `next-auth`, is not added. A package the app installs
under the name of a Node.js builtin, such as `punycode`, is added too: the
client build prefers it to the builtin. Run `putnami install`
after it.
It maps in the project's `tsconfig.json` each alias of the app the code it
writes imports through, on the same directory under `./src/`: `@/*` on
`./src/*` when the app maps it on `./*`. An alias the project maps already
stays as it is. It runs these codemods on what it writes:

| Codemod | What it does |
|---|---|
| `route-handlers` | Each exported handler, one of a local export list included, becomes an endpoint that calls it with the request, and with the route params as its signature types them, a promise or an object; the handler stays exported as `handle<METHOD>`; `NextResponse` and `NextRequest` become `Response` and `Request`; route segment config goes |
| `pages` | The default export of a page, `error.tsx` or `not-found.tsx` becomes `page()`, `error()` or `notFound().render()`; awaited `params` and `searchParams` read with hooks, with their declared types; a layout that reads only `children` becomes `layout().render()` with `<Outlet />`; a `metadata` export that holds only a title becomes `withTitle()`, the title composed with the title template of the nearest layout above it that gives a title, in its `metadata` or in the literal its `generateMetadata` returns; route segment config goes |
| `next-imports` | `next/link` becomes `Link` of `@putnami/web`, `href`, `prefetch` and `scroll` written as its `to`, `prefetch` and `preventScrollReset`, or, in a module that passes the component or its props on or gives it an `href` that may be an object, `src/lib/link.tsx`, which takes the props of `next/link`; `next/image` an `<img>`, `next/form` a `<form>`, `next/script` `Script`; the hooks of `next/navigation` come from `src/lib/navigation.ts`; a module that calls `history.pushState` or `replaceState` imports `src/lib/history.ts`, which makes the router follow the call as a back or forward step; each `src/lib/` module is written once |
| `next-intl` | `next-intl` becomes `use-intl`, its core, at the same version, and `NextIntlClientProvider` its `IntlProvider` |
| `client-env` | A `process.env` read of a module a page, a layout or a `"use client"` module reaches is guarded, but for a `NEXT_PUBLIC_*` or `env` value of `next.config`, which goes under `putnami.react.public` |
| `fetch-cache` | `fetch(url, { next: { revalidate } })` becomes `fetchWithRevalidate(url, seconds)` |
| `server-only` | `import "server-only"` goes |
| `react-types` | `useRef<T>()` gets an initial value |

The endpoint `route-handlers` writes returns the handler's `Response`, which
only an `@putnami/application` from `0.7.2` on, the canary builds from
`0.7.2-20261218102647` included, sends as it is; an older release answers it as
JSON. So before it moves a route handler, migrate reads the
`@putnami/application` installed for the project, from its `node_modules` up to
the workspace root's, and stops, writing nothing, when there is none or it is
older: run `putnami install`, or `putnami upgrade --deps` with the channel that
carries the release, then migrate again.

`--codemod` runs only the ones it names: repeat it, or separate the names
with commas. Without `--apply`, the command prints the moves and the diff and
writes nothing; with it, it writes only into the project, but for the suite's
imports, and deletes only the files it moved. It ends with what it did, then what is left by hand, each line
with the reference of the skill that ports it: a layout to wrap, the middleware
to register, a `metadata` export to render, among others. A step is listed
once, in the run that writes the file, and not at all when the project settles
it already: a value `conf/.env.yaml` declares under `putnami.react.public`, or
a scan root `main.ts` serves.

## Migrate the app

The `migrate-from-next` skill gives the order of work: write characterization
tests against the Next.js app first, create the Putnami project, plan, port
each entry with `putnami next migrate`, carry the other files with `--rest`, then run the same tests against the
Putnami app. Its references map
each Next.js construct to its Putnami counterpart for the current release, and
list what has none.

### Serve both apps during the move

A moved route leaves the Next.js app, so between the first move and the last
neither app serves every URL. A temporary middleware of the Putnami app
forwards to the Next.js app each request no Putnami route matches but the
catch-all not-found page, so the
characterization tests run against one origin throughout:

```typescript
// src/lib/next-bridge.ts: temporary, until the Next.js app is gone
import { HttpResponse, type HttpMiddleware } from '@putnami/application';

const nextApp = process.env['NEXT_BRIDGE_URL'];

export const nextBridge: HttpMiddleware = async (ctx, next) => {
  const answer = await next();
  // no route matched, or only the catch-all not-found page did
  const unmatched = answer === undefined || (answer.status === 404 && (ctx.route ?? '').endsWith('*'));
  if (!nextApp || !unmatched) return answer;
  const url = new URL(ctx.req.url);
  const forwarded = await fetch(new URL(url.pathname + url.search, nextApp), {
    method: ctx.req.method,
    headers: ctx.req.headers,
    body: ['GET', 'HEAD'].includes(ctx.req.method) ? undefined : await ctx.req.arrayBuffer(),
    redirect: 'manual',
  });
  return HttpResponse.from(forwarded);
};
```

Register it first in `main.ts` with `http().use(nextBridge)`, start the
Next.js app with `next start` on another port, and set `NEXT_BRIDGE_URL` to
its origin. `HttpResponse.from()` answers the Next.js status, headers and
body, a stream included.

When no route is left on Next.js, delete the Next.js files, the copied
entries included, the bridge middleware and `next-ported.json`, and remove
the extension with `putnami extensions remove @putnami/next`.
