# Changelog

## 0.6.2 — 2026-12-07

Every version line moves to 0.6.2. Only the TypeScript line changes: two
changes make a server-rendered `@putnami/web` page cost less CPU. Each line's
own changelog lists its commits. This release breaks nothing: run
`putnami upgrade`, then `putnami install`.

### What changes for you

- **A compiled `@putnami/web` app uses less CPU per page.** On the SSR bench
  app, on one CPU, a page costs 3 % less CPU with no table, 6 % less with a
  table of 100 rows and 7 % less with a table of 1000 rows. The pages it sends
  are the same.
- **`putnami build --compile` and `putnami package` compile with `Bun.build`.**
  An ES module that imports `react`, `react-dom` or `react-router` reads their
  exports as values, read once, as under `bun run`. Until 0.6.2, it read them
  through one getter per call. A module that patches these packages' exports
  after they load no longer changes what other modules read, as under
  `bun run`.
- **The compile applies the build keys of `bunfig.toml`** that
  `bun build --config` applies: `define`, `loader`, `external`, `jsx*` and
  `macros = false`. It stops with an error on a table of macros,
  `[bundle] entryPoints` or `[bundle] packages`.

### Also in this release

- An SSR page spends 3.7 to 4.7 µs less in its fixed work: the CSP nonces come
  from a pool of random bytes, with no byte in two nonces; the static router of
  a request is a plain object over the router of its route tree; and the abort
  listener takes no options object.

Rollback: `putnami pin 0.6.1` in a workspace, or
`putnami upgrade --version 0.6.1` for the machine-wide CLI.

## 0.6.1 — 2026-12-06

Every version line moves to 0.6.1: the `putnami` CLI and its extensions, the Go,
TypeScript and Python frameworks, the protocols, the sites, the `cloud` and
`intelligence` lines, the integrations and the seven language stacks. Each
line's own changelog lists its commits. This release breaks nothing: run
`putnami upgrade`, then `putnami install`.

### Security

- **A page no longer hands one visitor's CSRF token to another.** A page served
  from the page cache (`page().cache({ ttl })`) carries the token of its own
  visitor. A page that renders the token, with `<CsrfInput />`, is sent
  `Cache-Control: private` whatever its `maxAge` or `sMaxAge`, so no CDN or
  proxy stores it. Until 0.6.1, every visitor of such a page could read the
  token of the visitor whose request filled the cache, and a form posted
  without JavaScript got a 403.

### What changes for you

- A page with a form and `maxAge` or `sMaxAge` is no longer stored by a CDN. It
  is sent `private`, with `no-cache` when it sets no `maxAge`. Keep forms out of
  the pages a CDN should store.
- `@putnami/web`, the compression middleware of the Go and TypeScript servers,
  and their gRPC and Connect handlers send gzip only to a client whose
  `Accept-Encoding` accepts it, and each negotiated answer carries
  `Vary: Accept-Encoding`.

### Also in this release

- The Go and TypeScript frameworks trace every SQL query and transaction,
  outbound HTTP call, storage operation and event publish, under span
  conventions both languages share. A span is recorded only inside a sampled
  trace.
- `putnami cloud packages mirrors add` and `rotate-credential` take
  `--credential-expires-at` and `--trigger`.
- The workload token logs a retry only when it schedules one.

Rollback: `putnami pin 0.6.0` in a workspace, or
`putnami upgrade --version 0.6.0` for the machine-wide CLI.

## 0.6.0 — 2026-12-04

Every version line moves to 0.6.0: the `putnami` CLI and its extensions, the Go,
TypeScript and Python frameworks, the protocols, the sites, the `cloud` and
`intelligence` lines, the integrations and the seven language stacks. Each
line's own changelog lists its commits.

- `putnami serve` starts the whole system: each selected project with the
  projects it runs with and the providers its clients call, at a stable address
  behind one front proxy per worktree. An edit reloads the open page.
- The first run is three commands: install, `putnami init webapp`,
  `putnami serve webapp`. A new `typescript-web-database` starter adds a table
  and a form.
- TypeScript runs with Bun alone: `bun create @putnami`, `bun dev`,
  `bun run build` and `bun test` work without the Putnami CLI.
- TypeScript applications gain Standard Schema validators, typed error statuses
  with RFC 9457 problem details, typed signed cookies, validated file uploads,
  cron jobs that run once across replicas, and CSS, CSS Modules and Tailwind
  compiled at build time.
- A Go server refuses cross-origin state-changing requests and sets security
  headers by default, as the TypeScript server does.
- Go and TypeScript workloads export their logs over OTLP and carry the workload
  token that Putnami Cloud Config issues.
- One machine process keeps every worktree warm, and concurrent worktrees share
  their work. The machine process is on by default, except in CI;
  `putnami machine off` turns it off.
- A release set records, for each image, the framework versions it was built
  with.

### What you have to change

Run `putnami upgrade`, then `putnami install`. Upgrade the CLI and the
extensions together: the Go extension of this release needs CLI contract 34
and does not load in an older CLI.

#### Every workspace

- **`putnami compose` is removed.** Run `putnami serve <project>`. With no
  project, `putnami serve` now serves the whole workspace, not the impacted
  projects. Write the projects before any boolean flag of `putnami serve`.
- **CLI telemetry now records CI runs and runs under a coding agent, and sends
  no device ID.** The first run that records on a machine prints one notice.
  To turn it off, run `putnami telemetry off`, or set `DO_NOT_TRACK=1` or
  `PUTNAMI_TELEMETRY=off`.
- **An environment named `production` uses the `prod` Config member.** The CLI
  publishes no `-config-production` member. Move the values of
  `conf/env.production.yaml` and `conf/.env.production.yaml` to
  `conf/env.prod.yaml` and `conf/.env.prod.yaml`. The CLI warns while the
  `production` files exist.

#### TypeScript

- **A route parameter arrives percent-decoded.** Remove a `decodeURIComponent`
  you apply to `ctx.params` values. An escape that does not decode, and a
  catch-all, stay as written.
- **`ctx.params` is always defined,** for loaders, actions, endpoints and
  WebSocket handlers. Code that builds a request context itself, such as a test
  mock, must set `params`. Never mutate it: it can be a shared frozen object.
- **`MinLength(n)` and `MaxLength(n)` count characters (Unicode code points),
  not UTF-16 code units.** An emoji counts once. Check a bound that relied on
  the old count.
- **A client generated from an operation that declares a 3xx redirect returns a
  status-discriminated result.** Read `.data` on the 2xx variant instead of the
  body. The result union gains the redirect variant, with its `location`.
- **`@putnami/analytics` without a database counts page views and actions in
  OTel metrics.** `createNoopSink()` is now `createMetricsSink(deps)`. A
  `SqlPlugin` still selects the Postgres sink.

#### Go

- **A server refuses a cross-origin request with any method but GET, HEAD and
  OPTIONS, with 403.** A front end on another origin that relied on a wildcard
  `CORS` must name its origin in `ServerConfig.OriginGuard.TrustedOrigins`, the
  server's `CORS`, or the endpoint's `.Cors`. Every answer carries security headers. To opt out, set
  `ServerConfig.OriginGuard.Disabled` or `ServerConfig.SecurityHeaders.Disabled`.
- **A middleware is `func(ctx *Context, next Handler) *Response`.** Give `next`
  the type `http.Handler` and call `next(ctx)` where the code called `next()`.
- **`ctx.Params` is a method.** Read `ctx.Param(name)`, collect
  `maps.Collect(ctx.Params())`, and set with `ctx.SetParam(name, value)`.
- **`resp.Headers` is `resp.Header()`.** Call `resp.Header()` where the code read
  `resp.Headers`.

#### Putnami Cloud and extension authors

- **`cliusage` drops `AttrDeviceID` and `IsDeviceID`.** Remove the references.
  Deploy the telemetry receiver of this release before you ship this CLI: an
  older receiver drops records with no `device.id`.

Rollback: `putnami pin 0.5.0` in a workspace, or
`putnami upgrade --version 0.5.0` for the machine-wide CLI.

## 0.5.0 — 2026-11-24

Every version line moves to 0.5.0: the `putnami` CLI and its extensions, the Go,
TypeScript and Python frameworks, the protocols, the sites, and the `cloud` and
`intelligence` lines. The `integrations`, `rust`, `java`, `swift`, `dart`,
`dotnet`, `ruby` and `php` lines are tagged for the first time. Each line's own
changelog lists its commits.

- `putnami init --from bazel|moon|nx|pants|rush|turbo` turns a repository of that
  tool into a workspace. The six integrations are on the stable channel for the
  first time and stay `experimental`.
- Language stacks for Rust, Java and Kotlin, Swift, Dart, .NET, Ruby and PHP are on
  the stable channel for the first time and stay `experimental`.
- `@putnami/observe` and the evidence document are `preview`. Observe reads more
  build tools and CI systems, uploads without a secret from GitHub Actions and
  GitLab CI, and analyzes recent history on a laptop.
- `@putnami/gitlab-collaboration` is a `preview` tasks and proposals provider.
- A feature can read its requirements from GitHub Spec Kit, OpenSpec, Kiro and
  Gherkin files.
- TypeScript: npm, pnpm and yarn installs, Vitest and Jest suites, ESLint, Node
  services, and `putnami deps add|remove`.
- `@putnami/cloud` hosts the `putnami agency` commands and the hosted memory and
  missions providers. This repository no longer loads `@putnami/intelligence`.

### What you have to change

Run `putnami upgrade`, then `putnami install`. Upgrade the CLI and the extensions
together: an extension of this release does not load in an older CLI.

#### Every workspace

- **A lock below format 4 is no longer read.** Delete `putnami.lock.json`, run
  `putnami install`, review the versions it records, and commit it.
- **An undeclared flag exits 2.**
- **`PUTNAMI_UNSAFE_UPDATE`, `PUTNAMI_CACHE_COMMAND` and
  `PUTNAMI_HTTP_RETRY_BACKOFF` are gone.** Remove them.
- **`putnami package` exits 2 on a project you name with no package channel on.**
  Set `options.package.<channel>` or pass its flag.
- **Git holds no generated client.** Remove the committed client files and
  `client.putnami.json`, and name the provider in `generatedFrom`. The
  `clientgen`, `clientgen-sync` and `clientgen-adopt` commands are gone.

#### TypeScript

- **`@putnami/database` runs on `Bun.SQL`.** `cursor`, `forEach`, `describe`,
  COPY, `typed`, `subscribe`, `largeObject` and the `unsafe()` options are gone.
  `sql([...])` is always an `IN` list. JSON keys come back as stored, and pgvector
  and enum arrays read as text.
- **`DatabaseSessionStore` implements `AsyncSessionStore`,** without its process
  cache. A store with a row per session loads it once per request.
- **A static folder other than `public/` fails the build.** Move it under the
  `public/` the error names, or copy it into `.gen/public` with
  `options.generate.assets`.
- **`flushIntervalS` is ignored.** Set `metricIntervalS` and `spanBatchDelayS`.
- **`http.{METHOD}.{route}.*` and `http.error.*` metrics are gone.** Read
  `http.server.request_count` and `http.server.duration`, and filter on
  `http.status_code`. `HistogramAggregate` gains a required `bucketCounts`.
- **An endpoint that returns `undefined` answers 204, a malformed JSON body 400,
  and an endpoint asked for a type it cannot serialize 406.**
- **`clientGenerator()` takes no options.**
- **A spread of the request context (`{ ...ctx }`) no longer copies its
  accessors.** Pass the context itself, or read the values first.

#### Go

- **`Config.TraceSampleRate` and `SampleRate()` are gone.** Set
  `Config.TraceSampling`. Unset, it samples by the trace budget, not every trace.
- **`api.ClientsOptions` keeps only `ThirdParty`.**
- **`Severities`, `CycloneDXVersions` and `SPDXVersions` of
  `go.putnami.dev/evidence/readers` are functions.** Call them.
- **Exports of `go.putnami.dev/cli/model` and `go.putnami.dev/sdk/extension` are
  gone,** and `oci.PushContent` has a new signature.

#### Services in both languages

- **Access lines with a 2xx, 4xx or 499 status log at DEBUG.** Count
  `http.server.request_count` instead, or set `logger.level` to `debug`.
- **A service exports a bounded set of traces.** Set
  `telemetry.traces.budget`, `.ratio` and `.floorPerMinute`. TypeScript records
  only sampled spans.
- **Metrics leave every 60 s instead of 10 s.** Adjust alerts that expect 10 s.

#### Putnami Cloud, observe and extension authors

- **`putnami cloud login` asks for `agency.read` and `agency.audit`.** No
  `intelligence.*` scope remains. Sign in again, and bind missions and memory to
  `@putnami/cloud`.
- **`putnami observe --publish` needs `--upload`.** A third-party evidence
  reporter must accept `--output=json`.
- **The Go tooling writes runtime events at protocol 2, and a cache provider must
  speak provider RPC 2.** The `cacheHit` and `coalesced` wire fields are gone.
- **`@putnami/cloud` requires CLI contract 24.**
- **The CLI no longer reads the whole-output (format 1) cache entries a 0.4.0 or
  older CLI wrote.** Such an entry is a cache miss, so the first run after the
  upgrade may rebuild its tasks. Garbage collection evicts the entries.

Rollback: `putnami pin 0.4.0` in a workspace, or
`putnami upgrade --version 0.4.0` for the machine-wide CLI.

## 0.4.0 — 2026-11-04

Every version line moves to 0.4.0: the `putnami` CLI and its extensions, the Go,
TypeScript and Python frameworks, the protocols and the sites. The `cloud` and
`intelligence` lines publish for the first time. Each line's own changelog lists
its commits.

- `@putnami/observe` is on the stable channel and stays `experimental`. In a
  repository that keeps its own CI and has no Putnami workspace, `putnami
  observe` reports the changed components, the tests and the changed-line
  coverage, and the dependency changes with their licences and known
  vulnerabilities. It reads Nx, npm, pnpm, yarn, Go, Composer and Python
  repositories. `--publish` posts a commit status and a summary note on the pull
  or merge request. `--upload` sends the evidence to Putnami Cloud.
- `@putnami/web` localizes an application: locale routes, typed messages,
  per-namespace catalogs, translated paths, locale domains, a localized sitemap,
  and `putnami i18n` to keep the catalogs in step with the messages.
- `@putnami/jira-collaboration` and `@putnami/linear-collaboration` are new tasks
  providers over Jira Cloud and Linear, both `preview`.
- `putnami projects owner|deps|why`, `putnami context map|pack` and
  `putnami <verb> --impacted --dry-run` answer what the MCP server answered.
  Putnami no longer serves one.
- A new project's first `build` or `serve` succeeds. A generated output with
  nothing committed yet is a warning that says to commit it, and a failure when
  `CI` is set.
- `putnami test` type-checks every TypeScript file of a project, tests included.
  On a change, it runs `go test -race` on the Go packages the change touches.
- The contributor workflows run one `build` loop. Workflow profiles replace
  tiers, `putnami change estimate` sizes a plan, and `epic` runs the issues of
  one outcome in waves.
- Go: the framework's 401, 403, 404 and 500 answers carry the canonical error
  envelope, a caller that leaves answers 499 below ERROR, a route can declare its
  own write timeout, and `go.putnami.dev/events` publishes to Google Cloud
  Pub/Sub with the framework alone.
- `@putnami/web`: client navigation follows links, scroll and redirects as a page
  load does.
- A task's cache key no longer changes with the commit or the checkout directory.
  `build` and `test` share one generate and one describe per Go project.

### What you have to change

Run `putnami upgrade`, then `putnami install`. Upgrade the CLI and the extensions
together: a Go, TypeScript or Python extension of this release does not load in
an older CLI, and an older collaboration provider loses its binding.

#### Every workspace

- **The CLI writes lock format 5.** Only `putnami install` rewrites a lock below
  5 that pins toolchains. Run it once and commit `putnami.lock.json`.
- **Only `putnami.workspace.json` marks a workspace root.** A `package.json` with
  `workspaces` no longer does. Run `putnami init` there.
- **Extensions no longer load from `package.json` `devDependencies` or
  `node_modules`.** Declare them under `extensions` in `putnami.workspace.json`,
  then run `putnami extensions install`.
- **`build`, `test`, `lint`, `serve`, `run`, `format`, `package`, `publish`,
  `deploy`, `generate`, `validate`, their aliases, `version`, `compose` and
  `qualify` exist only where a loaded extension declares them.** Elsewhere they
  exit 2. The language extensions bring `@putnami/dev`. A hosted run refuses
  `version`, `compose` and `qualify`.
- **A flag goes after the full command.** `putnami -v projects list`,
  `putnami projects -v describe web` and `putnami help -v projects` exit 2.
- **A core command refuses a job-only flag it does not read.** For example,
  `putnami install --plan` exits 2. A bare `--` is refused for every built-in
  command.
- **`putnami init` installs less.** It writes no root `package.json`: the
  TypeScript install creates it, so a Go-only or Python-only workspace has none.
  It no longer installs `@putnami/contributor`. To add the skills and agents, run
  `putnami extensions install @putnami/contributor`.
- **Workspace map.** `build` no longer writes `.putnami/context-map/`, and
  `PUTNAMI_CONTEXT_MAP` is gone. `context map` and `context pack` print their
  result and write no file. `context map --print` and `context pack --check` are
  gone. `context pack` takes languages from the workspace providers, so a project
  with only a `setup.py` no longer reports `python`.
- **Without a `putnami.ci.json`, the generated agent gate is `lint,test,build`.**
  To keep `validate`, declare it in that file.

Commands that moved. The old spellings exit 2, with no alias.

| Old | New | Served by |
|---|---|---|
| `putnami channel set\|status` | `putnami cloud channels set\|status` | `@putnami/cloud` |
| `putnami ci init\|validate\|fmt\|explain` | `putnami cloud ci …` | `@putnami/cloud` |
| `putnami infra plan` | `putnami cloud infra plan` | `@putnami/cloud` |
| `putnami change-plan` | `putnami impact-plan <commands> --base <commit>` | core |
| `putnami version list\|use` | `putnami cli list\|use` | core |
| `putnami dev extension validate` | `putnami extensions validate` | core |
| `putnami dev template validate\|test\|package` | `putnami templates validate\|test\|package` | core |
| `putnami tree verify` | `putnami change verify` | `@putnami/contributor` |
| `putnami proposals finalize` | `putnami change finalize` | `@putnami/contributor` |
| `putnami contributor language` | `putnami change language` | `@putnami/contributor` |
| `putnami contributor machine-load` | `putnami doctor --machine` | core |
| `putnami migrate agent-content` | Removed. To add the skills and agents, run `putnami extensions install @putnami/contributor`. | `@putnami/contributor` |

#### Agents

- **`putnami mcp` and `putnami mcp install` are gone.** Agents use the CLI:
  `putnami projects owner|deps|why`, `putnami context map|pack`,
  `putnami <verb> --impacted --dry-run`.
- **An explicit `putnami install` or `upgrade` removes the `putnami` entry from
  `.mcp.json`** when it is the one Putnami wrote, and keeps a changed one with a
  warning. The CLI installer removes the user-scope Claude Code and Codex
  registration it wrote.
- **The result vocabulary drops `mcpResult` and `sessionFile.agent`,** and the
  report `origin` value `mcp` becomes `ephemeral`.
- **`@putnami/contributor`:** `build` replaces `plan`, `execute`, `fix`,
  `code-review`, `fix-loop` and the `putnami-*` skills. `design` replaces `adr`
  and `prototype`. In the contributor policy, `profiles` and `tasks.profileLabel`
  replace `tasks.tiers` and `workers`.

#### TypeScript

- **A type error in a test now fails `putnami test`.** Fix the error.
- **`putnami lint --config-path` is gone.** Place a `biome.json` in the project
  or the workspace root.
- **Commit the route inventories.** Upgrade the TypeScript extension and your
  `preBuild` hook providers together. A custom hook must report complete route
  evaluation.

#### Go

- **The race step needs a C compiler on Linux and Windows.** Install one, or pass
  `--no-race-changed`.
- **A file committed under `.gen/clientgen` or `.gen/schema` fails the build.**
  `git mv` it to `clientgen.json` or `schema/openapi.json`.
- **gRPC registrars must only register services:** the build reads the inventory
  without opening a listener.
- **`ParseLineTag` leaves `go.putnami.dev/protocol/workspace`.** Use
  `linetag.Version` of the extension SDK with the line's pattern.

#### Putnami Cloud and publishing

- **Nine `putnami cloud` aliases are gone.**

  | Old | New |
  |---|---|
  | `cloud tokens` | `cloud token create\|list\|revoke` |
  | `cloud distribution` | `cloud packages namespaces\|grants\|mirrors` |
  | `cloud oci` | `cloud packages copy\|retag\|revert` |
  | `cloud publish-archives` | `cloud packages publish` |
  | `cloud track` | `cloud channels follow` |
  | `cloud report` | `cloud ci report` |
  | `cloud validate-config` | `cloud config validate` |
  | `cloud publish-config` | `cloud config publish` |
  | `cloud publish-migration` | `cloud db migrations publish` |

- **`--skip-publish-doc` is gone.** To leave docs out of a run, do not select the
  docs project.
- **A hosted publish needs a credential provider that serves `uploader-v1`.**
  Upgrade `@putnami/cloud`.
- **A publish fails when no planned task serves a declared channel.** A publish
  task declares its channels in `declares.publishChannels`.

#### Extension and template authors

- **Providers replace the `tools` section.** An extension that declares `tools`
  moves to `providers`, which needs CLI contract 19. An extension with other
  tools loses them: the extension tool contract is gone. Update
  `@putnami/github-collaboration`, `@putnami/local-collaboration`,
  `@putnami/memory-store` and `@putnami/intelligence`.
- **A manifest names its extension.** A manifest without `name` fails
  `putnami extensions validate` and packaging.
- **The core no longer reads command names.** Declare `kind`, `workload`,
  `rewritesSources`, `consumesReleaseSet` and side effects at contract 11, or
  load `@putnami/dev`. Without them, a third-party `test`, `validate`, `serve`,
  `run`, `publish` or `deploy` loses its spec gate, watch, release-set or
  dry-run behavior.
- **Toolchains:** the Go, TypeScript and Python extensions require CLI contract
  13. A third-party extension lists its pins in `runtime.resolves` and answers
  `__putnami toolchain-resolve`.
- **Input selectors:** a manifest that lists or names one must be stamped contract
  14. Run `putnami extensions update`.
- **Install inputs:** the lockfiles of an extension that declares no
  `installInputs` no longer trigger the first-use install.
- **Go steps:** `projects create` and `deps add|remove` run the extension's
  `project-setup` and `deps-edit` jobs.
- **`@putnami/go` requires CLI contract 16.** The `from: "command"` input binding
  is gone.
- **A template that declares `workspaceDevDependencies` is refused** by
  `templates validate` and `templates test`. Delete the field.

Rollback: `putnami pin 0.3.0` in a workspace, or
`putnami upgrade --version 0.3.0` for the machine-wide CLI.

## 0.3.0 — 2026-10-02

The `putnami` CLI, its extensions, the Go and TypeScript frameworks and the
sites move to 0.3.0. The protocols and Python lines move to 0.2.1. Each line's
own changelog lists its commits.

- The documented first-use path runs on a machine that holds only Bash, `curl`,
  `tar` and a SHA-256 tool. The TypeScript extension installs its pinned Bun and
  the Go extension its pinned Go under `~/.putnami/toolchains/`, once per
  machine. Lint no longer needs Node.js.
- A workspace that Git does not manage serves, tests and builds. `version`,
  `publish`, `deploy`, `--impacted` and `--baseline` refuse there with one line
  that names git.
- `putnami init` resolves the extensions, the template and the starter's
  dependencies on one channel: `--channel`, `PUTNAMI_CHANNEL`, or the channel
  the CLI was installed from.
- Go: the health, platform and push-delivery events plugins mount their routes
  on the application's HTTP server. The go-server starter answers 200 on
  `/_/health`.
- `@putnami/web`: server pages hydrate without React error 418, and pages
  above 12,800 bytes hydrate under the default content security policy.

### What you have to change

- **Go, an application that adds its own `/_/health` route** while it keeps the
  health plugin stops at configure on a duplicate route. Remove your route, or
  remove the plugin.
- **Go, an application with route plugins and zero or several HTTP server
  plugins** stops at configure with an error that names `RegisterOn`. Call
  `RegisterOn(server)` on each route plugin before configure.
- **The Go extension no longer installs Go per workspace.** The link
  `.putnami/extensions/@putnami-go/bin/go` is gone; Go lives under
  `~/.putnami/toolchains/go/go-<version>/`. Update any script that called the
  old path.

Rollback: `putnami pin 0.2.0` in a workspace, or
`putnami upgrade --version 0.2.0` for the machine-wide CLI.

## 0.2.0 — 2026-10-01

First public release. Every version line starts at 0.2.0: the `putnami` CLI and
its language extensions, the protocols, the Go and TypeScript frameworks, and
the project templates.

- [Install the CLI](tooling/cli/doc/22-installing-the-cli.md)
- [Release contract](RELEASE.md): supported platforms, channels, and
  compatibility before 1.0
