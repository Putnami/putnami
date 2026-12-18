# putnami.dev

The official Putnami website: the public documentation, the CLI install script,
the published JSON Schemas, and the generated public support catalog.

## Development

```bash
# Serve locally with hot reload
putnami serve putnami.dev
```

Open the local URL `putnami serve` prints.

## Deployment

```bash
putnami deploy putnami.dev
```

The committed `infra/runtime.json` declares the Putnami Cloud runtime and
public custom domain access used by `putnami deploy` planning. During build,
TypeScript/Bun runtime compatibility adds `runtime.protocols.http2: false` to
the aggregated deploy manifest, so the platform keeps speaking HTTP/1.1 to the
container. The server also accepts cleartext HTTP/2 with prior knowledge; a
workload can turn end-to-end HTTP/2 on by stating `"protocols": {"http2": true}`
in its own `infra/runtime.json`, which this site does not do.
The project package options set the Docker container port to 8080, which the
runtime receives as `PORT`.

The committed `infra/requirements.json` asks for no database. The site
composes no `sql()`, so `@putnami/analytics` counts its page views and actions
in the OTel metrics the platform collects, and stores nothing. The `analytics`
database the site wrote to before is no longer read or swept: delete it with
the deploy that drops its requirement, so its rows do not outlive the
retention the earlier notice promised.

One value must exist in the control plane before the first deploy with
collection on: **`analytics.secret`**, any string of 32 characters or more. It
appears as a sensitive key of the published `schema/config.json`, so it is set
where secrets are set, never in `conf/`. The plugin refuses to start without
it — it keys the server's page-view ids — so a revision that cannot read it
never takes traffic.

## Where the published content comes from

Nothing under `public/docs` is committed. Every documentation page reaching the
build has exactly one source of truth, and four different mechanisms put it
there:

| Published under | Source of truth | Mechanism |
|---|---|---|
| `/docs/00-…06-`, `/docs/09-frameworks/index.md`, `/docs/13-labs/**` (except the copies below) | `sites/putnami.dev/doc/` | `putnami.json` `generate.assets` copy |
| `/docs/13-labs/01-spec-driven-development` | `tooling/sdd-extension/doc/` | `putnami.json` `generate.assets` copy |
| `/docs/08-tooling-&-workspace` | `tooling/doc/` | `putnami.json` `generate.assets` copy |
| `/docs/13-labs/03-observe` | `tooling/observe/doc/` | `putnami.json` `generate.assets` copy |
| `/docs/09-frameworks/0{1,2,3}-*` | `{typescript,go,python}/doc/framework/` | `putnami.json` `generate.assets` copy |
| `/docs/10-support` | `putnami.support.json` (workspace root) | `src/plugins/support-catalog.plugin.ts` |
| `/docs/13-labs/index.md`, `/docs/13-labs/04-languages/index.md` | `putnami.support.json` (workspace root), through the lists in `src/lib/tools.ts` | `src/plugins/support-catalog.plugin.ts` |
| `/docs/13-labs/04-languages/<language>.md` | `<language>/extension/doc/01-<language>.md`, one page per stack extension | `putnami.json` `generate.assets` copy |
| `/docs/13-labs/05-monorepo-tools/<tool>.md` | `integrations/<tool>/doc/01-<tool>.md`, one page per monorepo tool integration | `putnami.json` `generate.assets` copy |
| `/docs/platform` | `cloud/doc-contents-platform` bundle (published by the Cloud workspace), pinned by `content.lock.json` | `src/plugins/content-bundle.plugin.ts` |
| `/schemas/…` | `protocols/*/schemas/*.json` | `src/plugins/schemas.plugin.ts` |
| `/install.sh`, `/install-commands.txt`, `/install.ps1`, `/LICENSE.md` | `tooling/cli/scripts/install.sh`, `tooling/cli/scripts/install-commands.txt`, `tooling/cli/scripts/install-suspended.ps1`, `LICENSE.md` | `putnami.json` `generate.assets` copy |

A `generate.assets` source that no longer exists is not silently dropped. The
nineteen sources another domain owns are declared imports of the `public-docs`
domain (`putnami.architecture.json`), and the build enforces them as DARC
snapshots — see [Documentation sources are contracts](#documentation-sources-are-contracts)
below. The copies the site itself owns (`sites/putnami.dev/doc/`) and the four
non-documentation copies (`install.sh`, `install-commands.txt`, `install.ps1`,
`LICENSE.md`) still only produce the extension's `generate asset source not
found, skipping` warning. Treat that warning as a broken page; `test/docs-sources.test.ts` fails
on it.

The support page is written from the reviewed catalog on every build, so a
package or protocol status can only change by changing `putnami.support.json`.
The site keeps no second list; `src/lib/tools.ts` names the catalog subject for
each documented surface, each language and each monorepo tool, and never
restates its status. The languages page is written the same way: a language
whose extension the catalog does not classify shows no reviewed status, and a
reviewed entry shows up on the next build.

A stack or tool reference is copied as one file, without the files beside it in
its repository, so it links a published page by its `/docs/…` route and
anything else by its full URL; `test/docs-links.test.ts` fails on a relative
link in a page copied that way.

Generated output lands only in `.gen/public/…`. Mirroring a docs section into
the source `public/docs` makes the static-files plugin and the public-surface plugin
declare the same route and fails the build with `http_routes.duplicate_route`.

### Documentation sources are contracts

Nineteen of the copies above publish documentation another domain owns. Each
one is governed by a declared import of the `public-docs` domain in
`putnami.architecture.json`, and `src/lib/darc/` turns that declaration into the
build's configuration:

| Import | Source root | Section |
|---|---|---|
| `public-docs.workspace-documentation.v1` | `/tooling/doc` | `08-tooling-&-workspace` |
| `public-docs.observe-documentation.v1` | `/tooling/observe/doc` | `13-labs/03-observe` |
| `public-docs.method-documentation.v1` | `/tooling/sdd-extension/doc` | `13-labs/01-spec-driven-development` |
| `public-docs.typescript-framework-documentation.v1` | `/typescript/doc/framework` | `09-frameworks/01-typescript` |
| `public-docs.go-framework-documentation.v1` | `/go/doc/framework` | `09-frameworks/02-go` |
| `public-docs.python-surface-documentation.v1` | `/python/doc/framework` | `09-frameworks/03-python` |
| `public-docs.stack-documentation.v1` | `/<language>/extension/doc/01-<language>.md`, for `dart`, `dotnet`, `java`, `php`, `ruby`, `rust` and `swift` | `13-labs/04-languages/<language>.md` |
| `public-docs.monorepo-tool-documentation.v1` | `/integrations/<tool>/doc/01-<tool>.md`, for `bazel`, `moon`, `nx`, `pants`, `rush` and `turbo` | `13-labs/05-monorepo-tools/<tool>.md` |

Each is a `snapshot`: `src/plugins/docs-prerender.plugin.ts` observes the source
into the import's `Snapshot`, then publishes the file inventory
`Snapshot.latest()` hands back. Because the import declares
`onMissing: fail-closed`, a source that is gone was never attached and `latest()`
throws `DarcError('missing')` — the build fails instead of the section quietly
disappearing.

A source root names a directory or one markdown file. A version is the tree's
identity: a SHA-256 over the carrier name
(`putnami.documentation-tree.v1`) followed by the sorted `(relative path,
SHA-256 of contents)` pairs of its markdown files. Same tree in, same version
out, cold build or warm. Re-attaching a version with different content is
refused (`DarcError('immutable')`). `maxStaleness: 720h` with
`onStale: use-stale` is the deployment half: a container serving a month-old
copy keeps serving it and stamps the record `stale` rather than refusing.

The stack and monorepo tool references are one import per section rather than
one per extension, because one producer export covers each set: the `stacks`
domain (`tooling/stacks/putnami.architecture.json`) owns the reference page of
every stack extension and every tool integration, and maps no project yet. The
import's snapshot holds its copies as one set, whose paths are relative to the
workspace root, so each member's root is part of the version. The set is
attached only when every member was read: one deleted reference fails every
section of the set with `DarcError('missing')`, as a deleted tree does. A new
stack extension or tool integration joins its set by a `generate.assets` copy
and a name in `src/lib/darc/documentation-contracts.ts`, with no new contract.

The ninth contract, `public-docs.application-runtime.v1`, is a `reference` on the
TypeScript framework runtime the site is built on. Nothing is copied, so the only
promise is minimization: the import names one fact, and asking for another throws
`DarcError('fact-not-imported')`.

The tenth contract, `public-docs.protocol-contracts.v1`, is a `reference` on the
`site-content-bundle/v1` contract that `/protocols/sitecontent` owns. The site
implements that contract in `src/lib/content/`, and its tests prove the
protocol's requirements. It names one fact, `wire_contract_definitions`.

`src/main.ts` registers all ten through `DarcPlugin`, which contributes one
`domainAccess` row per contract to the capability manifest.
`putnami architecture validate` joins those rows to the declarations. A row is
evidence, never authority — emitting one cannot create a cross-domain permission.

## Blog: the Putnami Journal

`/blog` is the Putnami Journal: notes on engineering, AI agents and building
Putnami. A post is one Markdown file in `blog/`, named by its slug:
`blog/<slug>.md` is published at `/blog/<slug>`, an address that never moves.
It opens with a front matter of exactly four keys:

```md
---
title: The boring half of moving fast
description: Why I am building Putnami, twelve years after writing its first line of code.
author: Fabien Dumay
date: 2026-10-01
---
```

`description` is the post's subtitle and its description for search engines,
link previews and the feed; `date` is the publication day. Every file in `blog/`
is published: a draft stays out of the folder until its text, evidence and links
are ready. To publish a post, add its file, then import it and add its entry to
`POST_SOURCES` in `src/lib/blog/posts.server.ts`: the import puts the text into
the server build, and the container ships no `blog/` folder. Its author must
have a bio and a LinkedIn in `AUTHORS` of `src/lib/blog/journal.ts`. Then run
`bun run cards:draw` in this folder and commit the card it draws.

The build fails on a post it cannot publish whole: a missing key, an unknown
key, a line that is not `key: value`, a date that is not a real day, an author
without a bio, or the loss of the genesis post, which the journal home links as
"Why Putnami exists". `test/blog.test.ts` fails when the folder and
`POST_SOURCES` disagree, and the page tests follow every link inside a post, so
a moved page fails them.

- The journal home lists every post newest first by publication day, with its
  date, its reading time (230 words a minute) and its description, and links
  "Why Putnami exists" and the RSS feed.
- A post reads in the journal's own layout: the product header, its search and
  its call to action give way to a masthead, "Putnami Journal", that links back
  to `/blog` with a discreet "All articles". The title, subtitle, author and day
  open the post; its column stays readable, and its tables, diagrams and images
  may grow past it up to 64rem. The post ends with its share links, up to two
  other posts, its author's bio and LinkedIn, and links to putnami.dev, the docs
  and GitHub; the site footer follows. Each post declares a `BlogPosting`
  (JSON-LD).
- The share links (`src/lib/blog/share.ts`) are plain addresses of the compose
  pages of LinkedIn, X, Bluesky and Hacker News, which carry the post's address,
  and its title where the page takes one (LinkedIn reads it from the post's
  `og:title`), and open in a new tab: the page loads nothing from these
  networks.
  The Copy link button is an island
  (`src/app/blog/[slug]/copy-link.island.tsx`), hydrated once it scrolls into
  view.
- A post's link preview shows its own card, `public/assets/blog/<slug>/card.png`:
  a 1200 by 630 PNG with the Putnami logo, "/ Journal", and the post's title,
  author and date (`src/lib/blog/card.ts`). `scripts/post-cards.ts` draws it
  with `Bun.WebView` (WebKit on macOS, an installed Chrome elsewhere), so the
  build needs no browser, and stamps it with those facts in a PNG text chunk.
  `test/post-card.test.ts` fails on a missing, wrongly sized or stale card and
  names the command that draws it again. The page declares the card's text
  alternative and size, and the post's publication date.
- `/blog/rss.xml` is the RSS 2.0 feed of every post, newest first. The journal
  home and every post announce it with a `<link rel="alternate">`.

The journal stays English, like the docs (`/blog/**` is in the i18n `exclude`
list), and the site header and footer link it next to GitHub, outside the
product surfaces. A post reaches `putnami.dev` when a person moves the `site`
channel, which the site's `prod` follows (see [Environments](#environments)).

## Endpoints

| Path | Description |
|------|-------------|
| `/` | Landing page |
| `/docs` | Documentation hub |
| `/docs/support` | Generated public support catalog |
| `/blog` | The Putnami Journal: every post, newest first. English only: `/fr/blog` redirects here |
| `/blog/<slug>` | One post, rendered at build time from `blog/<slug>.md`. An unknown slug answers 404 |
| `/blog/rss.xml` | The journal's RSS 2.0 feed (`src/api/blog/rss.xml/get.ts`) |
| `/install.sh` | Install script (`curl -fsSL https://putnami.dev/install.sh \| bash`) |
| `/install.sh?run=<command>` | The same script with `<command>` set in its one `RUN_COMMAND_DEFAULT=""` line (`src/plugins/installer-run.plugin.ts`); a `run` value that is not one `^[a-z][a-z0-9-]{0,63}$` is a 400 |
| `/install-commands.txt` | Command map the installers read for `?run=`: which extension provides each command. Unsigned, trusted as far as `install.sh` or `install.ps1` from the same origin |
| `/install.ps1` | The Windows notice: Windows support is suspended, so the script installs nothing, requests nothing, and fails with that reason |
| `/install.ps1?run=<command>` | The same notice with `<command>` set in its one `$RunCommandDefault = ''` line, which changes nothing (`src/plugins/installer-run.plugin.ts`); a `run` value that is not one `^[a-z][a-z0-9-]{0,63}$` is a 400 |
| `/dl/:artifact` | Binary resolver redirect (302) using query params (`version`, `target`, `platform`) |
| `/llms.txt`, `/doc-markdown` | Agent-facing documentation index, whose links are each page's raw markdown, and the raw markdown itself |
| `/llms-full.txt` | Every page of the TypeScript framework section as raw markdown, in one file |
| `/release.json` | The Putnami version the CLI's `latest` channel points at, shown in the footer |
| `/privacy` | What the site measures, how visitors are counted, and how to object |
| `/analytics/analytics.<hash>.js` | Browser tracker bundle, a build output of `@putnami/analytics` |
| `/_putnami/analytics/events` | Tracker ingest (`POST`, CSRF-exempt, rate-limited) |

## Public route surface

The build emits a canonical `putnami.http-routes.v1` inventory of everything
this workload serves at `schema/http-routes.json`, without its digest, and the
build artifact with its digest at `.gen/schema/http-routes.json`. Putnami Cloud consumes it to generate a default-deny edge
allowlist, so it must stay a *complete* description of the served surface.

This workload enables that policy explicitly with
`@putnami/cloud.deploy.enforceHttpRoutes: true` in `putnami.json`. The provider
compacts routes into method-aware prefixes, so exact documentation routes that
the public `/docs/` prefix already admits are not repeated in the provider URL
map.

```bash
# Regenerate the artifact
putnami build --projects putnami.dev

# Inspect it
jq '.routes[] | "\(.match) \(.path) \(.methods|join(",")) public=\(.publicEdge)"' \
  .gen/schema/http-routes.json
```

Canonicalization makes the bytes and `digest` a pure function of the route
facts — fragment and route order cannot change them. The docs static-path
callback materializes lock-pinned content bundles before it enumerates pages,
so the first build from a cold `.gen` emits the same per-page `exact` routes
and digest as every later build. The application generate hook repeats that
idempotent materialization later to register the generated files as assets.

Route facts are merged from per-emitter fragments under
`.gen/http-routes.d/` and canonicalized by the TypeScript extension:

| Fragment | Emitter | Contributes |
|----------|---------|-------------|
| `web.json` | `@putnami/web` | file-routes from `src/app/` (`/`, `/docs`, the enumerated `/docs/[...page]` expansion, each localized page under `/fr`, and each built `/fr/docs` redirect to the English docs) plus the hashed client-bundle prefixes `/react/`, `/react-islands/` and `/react-vendor/` |
| `application.json` | `@putnami/application` | typed API routes from `src/api/`, and the static mounts/files found in the source `public/` folder (`/favicon.ico`, `/robots.txt`, `/assets/`, `/fonts/`, `/schemas/`). The search index is written after that scan, only under `.gen/public/search/`, so it is not one of them |
| `application.json` | `src/plugins/public-surface.plugin.ts` | everything no framework emitter can see: the `putnami.json` `generate.assets` copies (`/install.sh`, `/install-commands.txt`, `/install.ps1`, `/LICENSE.md`, `/docs/`), the SSG mirror `/static/`, the `/fr/docs/` prefix that lets any French docs path reach its redirect to the English page, and the routes registered at warmup (`/search/index.json`, `/api/content/refresh`, `/_/livez`, `/_/healthz`, `/_/readyz`, `/_/version`) |

Two entries are `publicEdge: false` — represented so a validator can prove no
public prefix admits them, but denied at the edge:

- `/_/livez`, `/_/healthz`, `/_/readyz`, and `/_/version` — operational platform endpoints, not site content.
- `/static/` — the `@putnami/web` SSG/ISR prerender output. The SSR reads it
  from disk; every byte is a duplicate of a page already served at its
  canonical URL, so it must not be a second public URL space.

### Fallback behavior is documented, not routed

The app renders a styled 404 page for any unmatched path, and
`/docs/[...page]` renders one for any unmatched path under `/docs/`. That
fallback is a **rendering** decision and is deliberately *not* encoded as a
route: there is no root `/` prefix and no `{rest...}` catch-all in the
inventory, because either would hand the edge an allow-everything matcher.
The inventory uses bounded prefixes (`/assets/`, `/docs/`, `/fonts/`,
`/react/`, `/react-islands/`, `/react-vendor/`, `/schemas/`, `/static/`) and
enumerated exact files, so unknown paths are rejected at the edge and never
reach the 404 renderer.

### Real-client probe matrix

Expected disposition of a request arriving at the public edge once the
inventory is enforced. `test/http-routes.test.ts` asserts this table and the
emitted artifact agree, so it cannot drift.

| Path | Method | Disposition | Admitted by |
|------|--------|-------------|-------------|
| `/` | GET | allow | `exact /` |
| `/` | HEAD | allow | `exact /` |
| `/` | POST | reject | — |
| `/docs` | GET | allow | `exact /docs` |
| `/docs` | DELETE | reject | — |
| `/docs/getting-started` | GET | allow | `prefix /docs/` |
| `/docs/frameworks/go/caching` | GET | allow | `prefix /docs/` |
| `/docs/01-getting-started/index.md` | GET | allow | `prefix /docs/` |
| `/docs2` | GET | reject | — |
| `/install.sh` | GET | allow | `exact /install.sh` |
| `/install.sh` | PUT | reject | — |
| `/install-commands.txt` | GET | allow | `exact /install-commands.txt` |
| `/install-commands.txt` | POST | reject | — |
| `/install.ps1` | GET | allow | `exact /install.ps1` |
| `/install.ps1` | PUT | reject | — |
| `/LICENSE.md` | GET | allow | `exact /LICENSE.md` |
| `/llms.txt` | GET | allow | `exact /llms.txt` |
| `/llms.txt` | PATCH | reject | — |
| `/llms-full.txt` | GET | allow | `exact /llms-full.txt` |
| `/sitemap.xml` | GET | allow | `exact /sitemap.xml` |
| `/doc-markdown` | GET | allow | `exact /doc-markdown` |
| `/release.json` | GET | allow | `exact /release.json` |
| `/release.json` | POST | reject | — |
| `/dl/putnami` | GET | allow | `template /dl/{artifact}` |
| `/dl` | GET | reject | — |
| `/robots.txt` | GET | allow | `exact /robots.txt` |
| `/favicon.ico` | GET | allow | `exact /favicon.ico` |
| `/assets/putnami-logo.svg` | GET | allow | `prefix /assets/` |
| `/assets` | GET | reject | — |
| `/fonts/inter-latin.woff2` | GET | allow | `prefix /fonts/` |
| `/schemas/putnami-project.json` | GET | allow | `prefix /schemas/` |
| `/search/index.json` | GET | allow | `exact /search/index.json` |
| `/react/chunk.abc12345.js` | GET | allow | `prefix /react/` |
| `/react-islands/islands.abc12345.js` | GET | allow | `prefix /react-islands/` |
| `/react-vendor/react.abc123456789.js` | GET | allow | `prefix /react-vendor/` |
| `/api/content/refresh` | POST | allow | `exact /api/content/refresh` |
| `/api/content/refresh` | GET | reject | — |
| `/_/livez` | GET | reject | — |
| `/_/healthz` | GET | reject | — |
| `/_/readyz` | GET | reject | — |
| `/_/version` | GET | reject | — |
| `/static/index.html` | GET | reject | — |
| `/.env` | GET | reject | — |
| `/.git/config` | GET | reject | — |
| `/.aws/credentials` | GET | reject | — |
| `/wp-admin` | GET | reject | — |
| `/wp-login.php` | GET | reject | — |
| `/admin` | GET | reject | — |
| `/phpmyadmin` | GET | reject | — |
| `/index.php` | GET | reject | — |
| `/actuator/health` | GET | reject | — |
| `/server-status` | GET | reject | — |
| `/%2E%2E%2Fetc%2Fpasswd` | GET | reject | — |

`allow` means the edge forwards the request; the app still applies its own
status codes and the `POST /api/content/refresh` OIDC guard, which fails
closed with a 401.

## Audience measurement

The site measures its own audience with `@putnami/analytics`: cookieless,
with no third party and no database. It composes no `sql()`, so the plugin
counts page views by route, referrer type and host, UTM source and campaign,
device type and status class, and declared actions by name, in the OTel
metrics the application exports (`analytics.page_views`, `analytics.actions`),
and keeps no event. The privacy notice names each of those attributes, and
`test/privacy.test.ts` fails when the sink emits one it does not name. `conf/.env.yaml` keeps it **off** everywhere and
`conf/env.prod.yaml` (the `prod` environment the platform deploys to) turns it
on, so `putnami serve` needs no key.

Every page here is `page().static()`, which is the case the package had listed
as a non-goal: pre-rendered HTML is produced at build time, with no request, so
the renderer writes no tracker into it. The page-view middleware now injects it
into the response instead, carrying that request's own page-view id.

`src/analytics.ts` is the whole action vocabulary. `/privacy` names every entry
of it in plain language, and `test/privacy.test.ts` fails if the two drift or
if the site tracks a name it never declared.

## Environments

`prod`, `staging` and `dev` run one artifact: the build is the same, and the
environment's `conf/env.<name>.yaml` is the only difference between them.

- **prod** follows the `site` channel, claims `putnami.dev`, and is unchanged:
  `app.indexable` keeps its default `true`, so pages carry no `X-Robots-Tag`
  and `/robots.txt` is `public/robots.txt`; audience measurement is on.
  `site` is protected and only `prod` follows it, for this site and
  `sites/telemetry.putnami.dev` together, so the sites reach prod without a
  framework release, and `latest` keeps naming the released framework. The
  whole environment follows `site` because Control deploys no environment
  whose workloads follow different channels. Promote what staging runs, or
  roll back to an earlier snapshot:

  ```bash
  putnami cloud channels set site --from canary
  putnami cloud channels set site --from rs_<64 hex>
  ```

  The docs pages are built from the framework docs of the same snapshot, so a
  promotion from `canary` can document a change that `latest` does not carry
  yet.
- **staging** follows the `canary` channel and admits workspace members only
  (`putnami.ci.json`: `access: members`). It claims no custom domain
  (`domains: []`). `conf/env.staging.yaml` sets `app.indexable: false` and
  `analytics.enabled: false`: every response the site answers carries
  `X-Robots-Tag: noindex, nofollow`, `/robots.txt` disallows every path
  (`src/plugins/index-policy.plugin.ts`), and no page view is counted.
- **dev** follows the `canary` channel too, and serves each pull request's
  build as a preview beside it: the `pr-*` variant of `putnami.ci.json` deploys
  the pull request's channel, `pr-<n>`, as a revision tagged `pr-<n>` at 0 %
  of the traffic, on its own platform host. Dev admits workspace members only
  and claims no custom domain. `conf/env.dev.yaml` keeps it off the index and
  unmeasured, as staging. Set no secret on dev: Putnami Cloud boots a tagged
  TypeScript revision only from an inline configuration, which it prepares only
  for an environment whose secret store holds none, so a secret set on dev
  makes every preview deploy fail.

## Structure

```
src/
├── main.ts      # App definition (http + react + static + search index + analytics)
├── analytics.ts # The declared action vocabulary, and all of it
├── app/         # Website routes (React pages)
│   └── blog/    # /blog and /blog/[slug]
├── api/         # API routes (e.g. llms.txt)
├── components/  # Shared UI components
└── lib/
    ├── blog/    # Post parsing, the registry of every post, the journal and its feed
    ├── darc/    # The public-docs domain's declared imports, as components
    └── …        # Markdown/docs/search utilities
blog/            # One Markdown file per post
public/
├── docs/        # Built documentation content
├── install.sh   # CLI install script
├── install-commands.txt # Command map for install.sh?run=<command> and install.ps1?run=<command>
├── install.ps1  # The Windows notice: Windows support is suspended
└── search-index.json
```
