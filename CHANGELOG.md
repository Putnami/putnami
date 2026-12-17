# Changelog

## 0.7.1 — 2026-12-17

Every version line moves to 0.7.1: the `putnami` CLI and its extensions, the Go,
TypeScript and Python frameworks, the protocols, the sites, the `cloud` and
`intelligence` lines, the integrations and the seven language stacks. The
`intelligence` line changes nothing. Each line's own changelog lists its
commits. Run `putnami upgrade`, then `putnami install`.

This release restores two promises 0.7.0 broke without a word: a shell setting
that contradicts the workspace configuration stops the run, and a task whose
cache key cannot be computed fails. A run that passed in 0.7.0 only because a
task ran without the cache, and without the configured setting, now fails: the
first two items below say
what to do.

### What you have to change

- **A shell setting that contradicts the workspace configuration stops the
  run.** A run whose shell sets a setting a task reads, such as
  `GOFLAGS=-tags=x` or `GOEXPERIMENT`, to another value than
  `options["@putnami/go"].environment` configures now stops before it runs a
  task, exits non-zero and prints, once per run, what to do instead, as the
  [Go extension guide](go/extension/doc/build.md#settings-the-go-tools-read)
  promises. In 0.7.0, the tasks that read such a setting ran without the
  cache, did not receive the shell's value, printed nothing and exited 0, so a
  run that passed that way now fails. What to do:
  - For a setting under `options["<extension>"].environment`, such as
    `GOFLAGS`: write the value there, in `putnami.workspace.json` or the
    project's `putnami.json`, or unset the variable. A shell value equal to the
    configured one passes.
  - For a setting the extension reads from a committed file, such as `GOOS`,
    `GOARCH`, `CGO_ENABLED` or `GOPROXY` for Go, or `RUSTFLAGS` for Rust:
    write the entry the diagnostic names, such as `options["@putnami/go"].cgo`
    or `registries.go.proxy`, and unset the variable. Such a variable stops
    the run whatever its value, so a CI that exports `CGO_ENABLED=0` unsets it
    and sets `options["@putnami/go"].cgo` instead.
  - For a `putnami` run started from a task of another run, such as an
    integration test that runs `putnami build` on a fixture: the outer run
    hands its tasks settings such as `CGO_ENABLED=1` under `--race`, so start
    the inner run without them, for example
    `env -u CGO_ENABLED putnami build`. The diagnostic of such a run prints
    `env -u <variable> … putnami <command>` with the variables it refused.

  It stops for every task that reads the setting through its cache key or
  receives the configured settings, cached or not. A workspace install
  receives them, so a contradicting shell setting, such as `CGO_ENABLED` or
  `GOPROXY` for Go or `RUSTFLAGS` for Rust, now stops every workspace install,
  whichever command starts it. A command that installs, such as
  `putnami install`, `putnami init` or `putnami deps install`, fails. The
  install a command makes on its own, when the workspace is out of date, does
  not complete, and prints the diagnostic as its own run: on a developer
  machine the command goes on without it, and the command's run may print the
  diagnostic again; on a hosted run the command fails, whatever it is. A
  hosted run's dependency fetch fails too. A task whose identity a cached
  task's key folds is refused as well. A task that keeps the shell's
  environment and whose identity no key folds, such as serve, run, publish, or
  the Go extension's `deps-edit`, `deps-upgrade` and `project-setup` tasks,
  which edit modules, reads the shell's value and is not refused for itself.
  Under each line, the diagnostic names the projects whose tasks read the
  setting and the value they run with, with the file it comes from; projects
  that run it with another value, or with a value from another file, get a
  line each. No shell setting enters a cache key.

- **A task whose key cannot be computed fails instead of running without the
  cache.** In 0.7.0, a key that failed for any reason other than an input
  selector or a contradicting shell setting ran its task without the cache,
  printed nothing and could exit 0. Now:
  - An `options["<extension>"].environment` member that names a variable the
    extension does not let the workspace configure, or holds no string,
    stops the run before any task runs, exits non-zero and names the option,
    the file that holds it and the projects whose tasks read it. In 0.7.0, its
    cached tasks ran without the cache and without the value. Remove the
    member, or write the setting where the diagnostic says. The value of an
    `environment` flag, for an extension that catalogs no setting, is not
    such a member.
  - A source, directory, extra file or machine file the key cannot read, or
    a Git repository it cannot read, fails the task before it runs, with the
    path and the error. A directory the running user cannot list under a
    project's patterns, which 0.7.0 left out of the key, now fails the task:
    leave it out of the patterns. A task whose key reads the identity of an
    uncached dependency that cannot be computed fails too. Such a task is
    never executed unkeyed nor served from the cache.
  - What stays tolerated: a file listed then removed, or replaced by a
    directory, before its read keys as unreadable; a socket, pipe or device
    holds no content and is left out of the key, which moves the key of a
    tree that holds one once; a path through a file, or a loop of links a
    pattern names, is absent. A link to a directory in the workspace, under
    an extra-file directory or as the extra path itself, now keys the files
    it holds, which moves such a key once; a link to a directory that holds
    it or the walk, or out of the workspace, keys by where it leads.
    Where Git manages no root, a `git:` input, the change history, or a Git
    read without a git program runs its task without the cache, as in 0.7.0,
    and the run now says so once. Each task whose key reads that task's key
    now runs without the cache too: in 0.7.0 it left the key out of its own
    and could be served a result built on other inputs.

- **The Go lint tools move to golangci-lint v2.16.0 and staticcheck
  v0.8.2.** They run `gosec` rules the 0.7.0 tools did not, such as G122 (a file walk that reads, writes, changes
  the mode of or removes what it walks, outside an `os.Root` over the walked
  tree), G602 (a slice access the analyzer cannot prove in range) and G118 (a
  context whose cancellation is lost), so `putnami lint` of a Go project can
  report findings it did not report in 0.7.0. Fix them in code, as this
  repository did, or exclude a rule in the project's lint configuration. The
  shared `.golangci.yml` no longer names a Go version: golangci-lint lints the
  language version of each module. An existing `go.work` keeps its Go pin.

- **The lock records every platform's extension digest.** `putnami.lock.json`
  recorded each extension's archive digest only for the machines that
  installed it, so a teammate or a CI runner on another platform installed
  that extension unverified. An install that writes the lock,
  `putnami extensions update` and `putnami upgrade` now record the digest of
  every platform the registry publishes (`linux/amd64`, `linux/arm64`,
  `darwin/amd64`, `darwin/arm64`) at the locked version. A lock written before
  0.7.1 completes on its next write: run `putnami extensions update` once and
  commit the lock. Like any update, it also moves an extension that follows a
  channel, `latest` or a range. A plain `putnami install` never rewrites the
  lock only to add a platform. A platform the registry does not answer for is
  left out with a warning, `extensions.platform_unpublished` or
  `extensions.platform_unresolved`, also in `workspaceWarnings` under
  `--output=json|jsonl`. No cache key and no `--impacted` pin moves.

- **A `putnami-dev` entry must start a Putnami application.** The dev server
  no longer picks a port for its child: the child binds the port you chose, or
  port 0, and the dev server serves the port the child announces with its
  `putnami.ready` record. An entry that calls `Bun.serve` itself announces
  nothing, so its first cycle fails after 60 seconds. A port you chose that
  something else answers on fails the start as `port N is in use by another
  process`, instead of serving that process. `putnami-dev --port 0` serves on a
  port the system picks and prints `serving on port N`. The `putnami.ready`
  record is written whatever the log level, in Go and TypeScript, so a service
  at `warn` still prints its listening and ready lines.

### What changes for you

- **Each request has one id, its W3C trace id, and access records follow the
  status.** The Go and TypeScript servers take the trace id of a valid
  `traceparent`, else of `X-Cloud-Trace-Context`, else a new one, and answer
  with a `traceresponse` header; each record written in the request carries
  `trace_id` and `span_id`. `RequestID()` and `trace()` echo an incoming
  `X-Request-Id`, else the trace id, and log another incoming value as
  `request_id`. The access record of a request is written at `debug` for
  1xx to 3xx and for 499, at `info` for the other 4xx and at `error` for 5xx:
  a service at `info` now logs its 4xx answers. `logger.access.levels` sets a
  level, or `off`, per class (`4xx`) or code (`404`), `logger.access.routes`
  per route, and `logger.levels` per named logger; all three reload with
  `logger.level`. An OTLP export directive can steer them for its `ttl` with
  `log-access` and `log-level-lower`, the second only when
  `logger.directiveMayAddRecords` is `true`. `http({ traceResponse: false })`
  in TypeScript, or `TraceResponse.Disabled` in Go, takes no id at entry and
  writes no `traceresponse`. A static native route of the TypeScript server
  answers as Bun serves it, with its ETag and without `traceresponse`.

- **An ISR page renders once after a revalidation, however many requests ask
  for it at the same time.** In 0.7.0, a request whose cache read answered a
  miss after the page was rendered and stored, such as a read from the disk
  cache under load, rendered the page a second time: 64 concurrent requests
  after `revalidateTag()` rendered it twice. `cache().fetch()` of
  `@putnami/application` now shares one read and one load per key in the
  process, so concurrent callers of a key never run its loader twice. Each
  instance of a service still renders the page once.

- **A TypeScript server answers a request that closes its connection before
  it reads its body.** With `Connection: close`, an answer sent before the body
  was read, by a handler, a validator, the body bound or the gRPC bound, was
  lost to a reset on macOS. The server now reads and drops the rest of such a
  body, for 500 ms at most, before it answers; GET and HEAD pay nothing. The Go
  server already kept the answer.

- **A Go config block typed from another module lists its fields.** A block
  such as `config.Config[http.ServerConfig]("server")` listed no field, and its
  JSON Schema refused every member. The extractor now reads the type where the
  go command finds its package, under the workspace's `go.work`, `replace`,
  vendor directory or module cache; a package it cannot locate fails the
  extraction, and a standard library type stays opaque. An object field whose
  type no extractor reads renders as an open object, in Go and TypeScript,
  instead of a closed empty one.

- **`putnami package --docker-load` loads the image on a cache hit too.** The
  load is its own uncached `package-docker-load` step after the image step, in
  each stack that packages an image; in TypeScript and Go,
  `--image --docker-load` now loads too.

- **New Go projects pin Go 1.27.5.** The `go-server` and `go-library`
  templates keep the language version 1.25.7 and add `toolchain go1.27.5`, and
  `project-setup` writes a missing `go.work` from that toolchain, so a new
  workspace runs Go 1.27.5. Go's own `encoding/json` allocates half as much
  there: the check route of the CPU bench costs 36 % less CPU.

- **`@putnami/database` stops a cancelled statement whose cancels were lost.**
  On a loaded host, PostgreSQL could drop both cancels of a statement that had
  not started, and the statement ran to its end. Once the driver gives a
  statement up, the pool now cancels its backend from another connection with
  `pg_cancel_backend`, checking the backend's start time so that a later
  backend with the same process id is never cancelled.

### Also in this release

- An unchanged run is faster. A run computes each task's environment identity
  once instead of three times, and weighs each task's reads once, in parallel;
  a cache hit rewrites its 64-byte `lastused` stamp in place instead of
  through a rename. On this repository, an unchanged run in the machine
  process went from 6.3–7.5 s to 5.2–5.9 s, one answered from memory from
  3.7–4.1 s to 2.9–3.0 s, and one in its own process from 8.1–9.8 s to
  7.3–8.7 s. No key changes: a store written by 0.7.0 serves every task.
- The machine process holds a run whose only writes are rewrites of the build
  stamps it already had, and keeps a held plan when only toolchain pins of the
  lock move, resolving the moved toolchains again and keying only their tasks.
- Concurrent lookups of one input digest compute it once, so the files a run
  reads no longer depend on how its tasks were scheduled.
- A workspace under a linked directory, such as `/var` on macOS, which leads to
  `/private/var`, expands `owners:workspace` beside a `git:` input, keeps the
  key of a region under the link, and finds a linked extension.
- The Go caching page says that a Go test keys a file outside its package's
  sources, embedded files and `testdata` only when the project lists it in
  `options.test.filePatterns`; without it, an edit of that file replays the
  cached verdict.
- Tests, benches, samples, the dev server and the stack `serve` jobs no longer
  reserve a port and release it for a child: servers bind port 0 and announce
  the port they took. On Linux, a stack `serve` job reports ready only when its
  own process tree holds the port, and reports `stacks.port_taken` once when
  another process does. Extension tests that need an address nothing answers
  hold one with `go.putnami.dev/sdk/extension/porttest`. A stack that packages
  an image registers `go.putnami.dev/sdk/extension/imageload` as its
  `package-docker-load` job.
- On putnami.dev, the byline of each post links its author's name to the
  author's LinkedIn profile, and the genesis post is rewritten in full
  paragraphs.

Rollback: `putnami pin 0.7.0` in a workspace, or
`putnami upgrade --version 0.7.0` for the machine-wide CLI.

## 0.7.0 — 2026-12-15

Every version line moves to 0.7.0: the `putnami` CLI and its extensions, the Go,
TypeScript and Python frameworks, the protocols, the sites, the `cloud` and
`intelligence` lines, the integrations and the seven language stacks. The
`intelligence` line changes only the replaces of its Go module. Each line's
own changelog lists its commits.

- **An unchanged run executes no task again.** With the machine process, it is
  answered from memory, right after a cold run or a change too: no plan, no
  key, no file read, no Git call. Without it, the run after a cold run keys and
  reads nothing. An unchanged `validate` is answered from memory, and the Go
  tidy check records the skips its key explains.
- **A change runs only what it reaches.** After an edit, a run keys and runs
  only the tasks the changed paths reach. Without the machine process, an edit
  to a configuration file still keys every task, and runs only those it reaches.
  An edit inside a nested project reaches only the enclosing tasks that read
  it, and a moved extension pin only the tasks that read it. Evidence tasks
  are keyed on what they read: an edit re-runs only the evidence tasks that
  read it, except `features-validate`, still keyed on the whole repository,
  and `specs-validate`, on every Markdown and `.feature` file. `--impacted`
  selects the tasks a toolchain pin move re-keys. One worktree's background
  work no longer slows another's run. With the machine process, an edit to a
  Go or TypeScript source asks only that language's probe again, and an edit
  to a project's `putnami.json` reads that file again alone, plans again only
  the projects it reaches and keys only the tasks it reaches;
  `putnami machine status` names the projects it planned again. An edit to
  another `putnami.*` file, to a scope's `putnami.json` or a project's
  `includes`, to `.gitignore` or to an extension's source, a project added or
  removed, or an edit that moves a language's answer, such as a Go import of
  another workspace module, still plans the run again. A plan computes each
  project's dependency closure once, which shortens a cold plan of a large
  workspace.
- **A compiled TypeScript route pays only for what it uses.** The build
  compiles each route into one plain TypeScript function, each line naming the
  option that emitted it, and the server serves it by default. An option of
  `http()` or `sql()` that is off leaves no code and no allocation on the
  request path. Bun's route table answers HEAD, OPTIONS and 405 and keeps
  overlapping patterns, wildcards and rewrites; input validators compile at
  build; a request builds no dependency-injection scope when no provider is
  request-scoped; a `get` or an equality `find` reads each row in place.
  `platform()`'s `/livez` answers from a response built at start, a HEAD runs
  its route's compiled HEAD, Bun's table answers a wrong method when the
  origin guard needs only the request's headers, and an Accept that chooses
  JSON, such as `application/json, text/plain, */*`, gets the native JSON
  answer. `Repository.save` sends its INSERT in the turn of the call, a saved
  entity is checked by one compiled check, and a query string that needs no
  decoding is parsed in place. The generated routes answer as the compiled
  routes do.
- `@putnami/web` runs on a router of its own, without React Router, and a
  client navigation loads all its data in one request. Pages are compressed
  with Brotli or gzip, React is one client file cached across deploys, and a
  hydrated page carries only the framework parts it uses.
- `@putnami/analytics` without a database counts the referrer host and the
  campaign of each page view, and on Putnami Cloud forwards accepted events to
  the platform. A pre-rendered page counts under its own path.
- A run of checks ends with a summary of at most ten lines in plain words, and
  `putnami context pack --files <paths>` prints only the checks that apply to
  those files.

On macOS, which has no file watcher, the machine process does not settle a run
or hold a changed tree.

### Security

- **A compressed page no longer exposes the CSRF token.** Every page a client
  loaded carried the same token, which, in HTML that `@putnami/web` now
  compresses, is the condition of a BREACH attack. A page now renders the
  token masked anew for each response, from the page cache too.
  `CsrfMiddleware` accepts a masked value or the raw cookie token, and answers
  403 to a tampered mask; the cookie and its signed form do not change. The
  `_csrf` cookie is `SameSite=Strict` by default, so the exposure concerned
  mainly an application that sets `sameSite: 'Lax'` or `'None'`, and a
  same-site attacker. `useCsrfToken()` returns the masked value during SSR: a
  test that compares a rendered `_csrf` value with the cookie posts it
  instead.

- **`go.putnami.dev/keyringstore` keeps each store to its own keyring.**
  From go/v0.2.0 through go/v0.6.2, when several keyrings share one table, a
  store's `Save` could rewrite, and its `Rotate` retire, a key of another
  keyring with the same `kid`. No key material was disclosed, and a
  deployment with one keyring per table was not affected. A store now reads
  and writes only its own keyring's rows: a `Save` that meets another
  keyring's `kid` fails with `ErrKeyInOtherKeyring` and writes nothing.

### What you have to change

Run `putnami upgrade`, then `putnami install`. Upgrade the CLI and the
extensions together, `@putnami/contributor` included: the language extensions,
`@putnami/sdd` and `@putnami/cloud` of this release declare the environment
their tools read at CLI contract 40, and none of them loads in an older CLI.

#### Every workspace

- **A cached task receives a closed environment.** A cached task, the
  dependency fetch and install, and a producer another task binds receive the
  machine's base variables (the user, the home, the temporary directories,
  the terminal, `PATH`, the proxies and trust stores, `PUTNAMI_*`), the
  machine values and locations their extension names, the settings you write,
  `TZ=UTC` and `LANG=C.UTF-8`, whatever their extension declares. Registry
  credentials reach only a task that reaches the network, and no closed task
  receives `CI`. `putnami serve`, `run`, `publish` and hooks keep your shell's
  environment. Write a setting that changes what a tool produces in
  `options["<extension>"].environment` of `putnami.workspace.json` or a
  project's `putnami.json`, or in the tool's own file where it has one: a run
  whose shell sets it to another value stops and names the line to write. A
  machine value, such as `NODE_OPTIONS` or `MAVEN_OPTS`, passes and enters the
  key. A variable a task reads that its extension does not name goes in the
  task's `envInputs`, keyed by value, or `capabilities`, keyed by presence.
  `putnami doctor --environment` lists, for each project, what each catalog
  makes of your shell's variables, with the line to write for each
  contradicting setting. The first run after the upgrade misses the cache
  once.
- **The test database mode is `--infra`:** `auto` by default, `require` on CI.
  Test code reads `PUTNAMI_TEST_DB_MODE`, not `CI`.
- **A test run that skipped suites because their database did not answer is
  not cached:** the next run executes it again once the database answers. The
  Go extension's warning now carries the code `service-unavailable` instead of
  `TEST_DATABASE_DID_NOT_ANSWER`; a script that filtered on the old code reads
  the new one.
- **`putnami lint` no longer checks documentation links, and refuses
  `--docs-links`.** The one link check is `docs-links-validate` of
  `@putnami/sdd`, which `putnami validate` runs once for the whole workspace,
  keyed on the documents it reads. Remove `--docs-links` from scripts and CI,
  and add `@putnami/sdd` to a workspace that has no link check left.
  `"options": { "lint": { "docs-links": false } }` still takes a project out
  of `docs-links-validate`. The Go, TypeScript, Python, Java, .NET, Dart, PHP,
  Swift, Rust and Ruby extensions drop their `lint-docs` task, and the .NET,
  Java, PHP, Ruby, Rust and Swift stack extensions drop their
  `checks-documentation-links` requirement.

- **`putnami validate` refuses version pins that disagree.** In every
  workspace that loads a language extension, `@putnami/dev` checks that each
  Putnami version pin names one version, in `putnami.workspace.json`,
  `putnami.lock.json`, every `package.json`, `go.work` and the `go.mod` files
  it uses. A pin at two versions fails with `dev.version_pins_disagree`,
  naming each place, and a file that holds pins and does not parse with
  `dev.version_pins_unreadable`. Move pins with `putnami upgrade`: the
  failure names the step for each kind of pin.
- **Remote execution is retired:** the CLI refuses `--where` and
  `putnami sessions inspect --run`, and no longer starts an extension's
  `runner-provider` command. Drop `--where` from every invocation, and inspect
  a session by its id.
- **A CLI or extension archive download takes its credential from the
  credential provider only,** the pinned CLI's included, and otherwise goes
  out anonymous. To download a private archive, run `putnami cloud login`,
  then pass `--providers install` or set `PUTNAMI_PROVIDERS=install`.
- **`putnami cloud deploy publish-v2` is renamed
  `putnami cloud deploy publish`;** the old name stays a hidden alias through
  0.7. Rename it in scripts, CI and runbooks.
- **A core command refuses a selection flag it does not read.** `--all`,
  `--impacted`, `--projects`, `--tag`, `--exclude-tag`, `--baseline` and
  `--no-cache` fail on a command that ignored them, such as
  `putnami telemetry on --impacted`: remove the flag, it had no effect.
  `putnami help <command>` lists the flags each command takes.
- **Unread CLI flags are removed.** For `putnami cloud login --workspace`, run
  `putnami cloud setup --workspace <id>`. Drop
  `putnami cloud config --app-version`. Drop `putnami package --binary-name`
  and `options.package.binary-name`: the entrypoint names the binary, and
  `options.publish.binary-name` stays. Pass `--docker-registry` to
  `putnami publish`, not to `putnami package`.
- **The remote cache accepts `http` only on a loopback host:**
  `PUTNAMI_ALLOW_INSECURE_CACHE` is gone. Serve a remote cache over `https`.
  `PUTNAMI_CACHE_TOKEN_SOURCE` is gone too: a metadata audience in
  `.putnami/cache.json` still selects a machine identity.
- **`@putnami/cloud` reads the link that `putnami cloud setup` writes, and
  nothing else.** `.putnami/cloud-link.json` is no longer read or written, and
  a `cache.json` written with `--for-cache` fails: run `putnami cloud setup`.
  A `workspace_name` or `environment` written by hand into
  `options["@putnami/cloud"].workspace` is ignored. A command that defaults an
  environment uses `prod`: pass `--env` for another one. A project at the
  workspace root is named explicitly.
- **`putnami cloud deploy --output` writes `projects[]` for a single target
  too:** read the target from that list.
- **`putnami cloud packages copy` and `retag` refuse a registry that does not
  advertise `copy/v1` or `tag-digest/v1`:** use crane or skopeo there.
- **A migration bundle is published from `<project>/.gen/migration-bundle`
  only,** the one the build writes.
- **A report stream of `job:*` records at version 1 counts as malformed:** send
  session records, `protocolVersion` 2.

#### Go

- **Go tools no longer read the Go settings of your shell.** Write `GOFLAGS`,
  `CGO_*`, `CC`, `GODEBUG` and the other settings in
  `options["@putnami/go"].environment`; `GOOS`, `GOARCH` and `CGO_ENABLED` in
  the shell are refused, use `platforms` and `cgo`. Go runs with
  `GOENV=off`: values written with `go env -w` no longer apply.
- **`GO_REGISTRY_URL` is gone, and an inherited `GOPROXY` is no longer
  repaired.** Write the module origin in `registries.go.origin`, the proxy
  chain in `registries.go.proxy`, private module patterns in
  `registries.go.private` and the checksum database in
  `registries.go.sumdb`. `GOPROXY`, `GOPRIVATE`, `GONOPROXY`, `GONOSUMDB` and
  `GOSUMDB` in the shell are refused.
- **The build's tidy check runs offline:** run `putnami install` first on a
  fresh machine.

- **`cache.BreakEvenParams`, `DefaultBreakEven`, `WorthRemoteCaching` and
  `EligibleForRemote` are removed.** Replace `EligibleForRemote(key, p)` with
  `!cache.SideEffectingTask(key.Task)`, and `WorthRemoteCaching(...)` with
  `true`.
- **`cli.Result` is now the current result, version 2, and the version-1
  result is `cli.ResultV1`.** The names stay, but their meaning changes, so
  rename in this order. First the version-1 names: `cli.Result` becomes
  `cli.ResultV1`, and `cli.ResultSchemaID` becomes `cli.ResultV1SchemaID`. Then
  the version-2 names lose their suffix: `ResultV2`, `NewResultV2`,
  `WriteResultV2` and `ResultV2SchemaID` become `Result`, `NewResult`,
  `WriteResult` and `ResultSchemaID`. The wire schemas do not change.
- **A Go workload built by a CLI that stamps no `sourceRoot` fails
  `describe`:** build it with this CLI.
- **`go.putnami.dev/cloud/runtime` builds its sources through `config.Load`
  and its blank import:** `NewRemoteConfigSource` and the other hand-built
  constructors are unexported. `NewWorkloadTokens` is removed and
  `MetadataServerReachable` is unexported.
- **`go.putnami.dev/protocol/runner` no longer exports
  `ProviderCommandName`:** use the literal `"runner-provider"` where a caller
  still needs the name. The module stays published.

#### TypeScript

- **`ESLINT_USE_FLAT_CONFIG` and `BABEL_ENV` go in
  `options["@putnami/typescript"].environment`;** a different shell value
  stops the run and names the line. Package manager layout settings in the
  shell (`YARN_NODE_LINKER`, `npm_config_node_linker` and the others) are
  refused: write them in `.yarnrc.yml` or `.npmrc`. `NODE_OPTIONS`,
  `BUN_OPTIONS`, `NODE_PATH` and `BUN_INSTALL` are machine values: a
  different value runs the tasks again and never stops a run. A task that
  starts Bun or Node keys on the project's `bunfig.toml` and `.env` files,
  ignored ones included. Generate and config-extract hooks run under
  `NODE_ENV=development` without the inherited deployment variables. The web
  client build and the analytics build run the Bun that runs them, and the
  client formatter the installed Biome, whatever `BUN_PATH` and
  `BIOME_BINARY` say.
- **`@putnami/web` runs on its own router and no longer depends on
  `react-router`.** Import `Link`, `Form`, the hooks and their types
  (`Location`, `To`, `Params`, `RouteObject` and the rest) from
  `@putnami/web`: a `Link` imported from `react-router` throws under the
  framework's router. `useSubmit`, `useOutlet`, `useOutletContext`,
  `useBlocker`, `useBeforeUnload`, `useNavigationType`, `useResolvedPath`,
  `useFormAction`, `useLinkClickHandler` and `useRoutes` are gone; the
  migration guide of `@putnami/web` names each replacement. A submission sends
  form fields only: a JSON or text submission is refused, so post a `FormData`
  and parse it in the action. `fetcher.reset()`, `viewTransition`, `flushSync`
  and `history.state.idx` are gone. An application that imports
  `react-router` itself declares it as its own dependency.
- **A client navigation loads its data in one request,** a GET to the page's
  path with the `.data` suffix (`/_root.data` for the root page), answered by
  route id. The loader endpoints `<path>.json` and `<layout path>-layout.json`,
  `pageLoaderHandler()` and `layoutLoaderHandler()` are gone: a client that
  fetched an endpoint reads its route's entry of the `.data` answer. That
  answer is `Cache-Control: private, no-store`, so a loader's HTTP cache
  options (`maxAge`, `etag`, `cacheControl`) no longer cache a client
  navigation; its `ttl` still caches on the server. A `Link` with `prefetch`
  loads the route modules only. A path ending in `.data` belongs to the page
  it names: move an application route such as `/export.data` that sits beside
  a page `/export`.
- **Rebuild each `@putnami/web` application, and commit its regenerated
  `schema/http-routes.json`.** The hydration payload and the generated client
  change, and the route inventory lists the new `/react-vendor/` prefix.
- **A `get`, a `findOne` or an equality `find` selects the schema's columns
  by name.** A table that lacks a column of the schema now fails such a find
  with SQLSTATE `42703`, where it returned the entity without that field: run
  the migration that adds a column before the code whose schema reads it. A
  column the table has and the schema lacks is no longer read. A find with an
  operator, `$or` or `$and`, and a `sql` query, still select `*`.
- **`ValidateResult.errors` is a `readonly ValidationError[]`,** and so are
  the lists that `validateEntity` and `validateFullEntity` (`@putnami/database`)
  and `validateDocument` and `validateFullDocument` (`@putnami/document`)
  return. A valid input shares one frozen empty array: copy it before adding
  to it, `const errors = [...result.errors]`.
- **`Repository` has a `sql` member,** a synchronous tag that runs on the
  request's transaction, or else on the pool. A subclass that declares its own
  `sql` no longer type-checks: rename that member.
- **With `CI` set, `putnami lint` writes no TypeScript source.** `--fix`
  defaults to `false` there, for Biome and ESLint alike: a formatting drift or
  a fixable finding fails the task and names
  `putnami lint --fix --projects <project>`. Run it and commit the result.
- **`putnami build` and `putnami generate` run each plugin's `warmup()`, with
  `owner.building` set,** to write the generated routes. A plugin of your own
  that reaches a broker, a database or an exporter in `warmup()` leaves that
  connection to `start()` while `owner.building` is true.
- **A named import of a name React does not export, such as `findDOMNode`,
  fails the build** instead of binding `undefined`.

- **`react()` no longer takes the fourteen options it ignored:** `minify`,
  `sourcemap`, `splitting`, `buildEnable`, `scriptsFolder`, `publicFolder`,
  `assetsDir`, `port`, `skipLoading`, `scanPath`, `scanRoots`, `scanFolder`,
  `autoScan` and `vendorChunk`. TypeScript rejects them in a `react({...})`
  call, and `ReactIgnoredOptions` is gone. Set them under `putnami:` or
  `putnami.react:` in a configuration file.
- **A client credential binding no longer accepts the source
  `forwarded-user-token`:** write `forwarded-user`.
- **`@putnami/ui` no longer uses Emotion.** Every component is a static CSS
  Module on the theme's CSS variables; the component and theme APIs stay.
  `styled`, `css`, `keyframes`, `Global` and the `@emotion/*` packages are
  gone, `Box` loses its `css` prop, and a numeric `Box` length is in px. A
  published `@putnami/ui` imports its stylesheet: Bun and bundlers load it,
  an unbundled import on bare Node does not. The migration is in
  `doc/11-styling.md` of `@putnami/ui`.
- **`putnami build` refuses `--fast`, `--release`, `--skip-package-json`,
  `--skip-artifacts`, `--version-suffix` and `--publish-config-access`** on a
  TypeScript project: none was read. Drop them; for a build without type
  declarations, use `putnami build --transpile`. The first `build-generate`
  run after the upgrade misses the cache once.
- **A repeated form field keeps every value.** `tag=a&tag=b` used to keep
  `b` only. Without a schema, `ctx.body()` now reads a repeated name as the
  list of its values. A field declared `ArrayOf(String)` reads `['a', 'b']`. A
  field declared with a single-value schema, such as `String`, answers 400 with
  `body.tag must be a single value`. Declare a repeated field `ArrayOf`. A
  hidden input beside a checkbox of the same name declared `Boolean` now
  answers 400: keep the checkbox alone, declared `Optional(Boolean)`.
- **In `@putnami/cli-protocol`, `Result` is now the current result, version 2,
  and the version-1 result is `ResultV1`.** The names stay, but their meaning
  changes, so rename in this order. First the version-1 names: `Result`,
  `isResult`, `RESULT_SCHEMA_ID`, `ResultStatus` and `RESULT_STATUS` become
  `ResultV1`, `isResultV1`, `RESULT_V1_SCHEMA_ID`, `ResultStatusV1` and
  `RESULT_STATUS_V1`. Then the version-2 names lose their suffix: `ResultV2`,
  `ResultStatusV2`, `RESULT_STATUS_V2`, `DiagnosticV2` and
  `RESULT_V2_SCHEMA_ID` become `Result`, `ResultStatus`, `RESULT_STATUS`,
  `Diagnostic` and `RESULT_SCHEMA_ID`. `ResultErrorV2` merges into
  `ResultError`. `isResultV1` refuses a document that carries
  `protocolVersion`, whatever its value. The wire schemas do not change.
- **A job emitter of `@putnami/runtime` writes runtime events at version 2**
  when `PUTNAMI_RUNTIME_EVENTS` is absent or names version 1: read version 2.
- **`@putnami/cloud/runtime` no longer exports its internal plumbing:** import
  its reset hooks from `@putnami/cloud/runtime/testing`.

#### Python

- **The lint runs a pinned Ruff 0.17.6,** installed from hash-verified wheels
  only. Your user `uv.toml` no longer applies; the workspace `uv.toml` does.
  A uv setting in the `[tool.uv]` table of `pyproject.toml` (`resolution`,
  `prerelease`, a `[tool.uv.pip]` table) fails lint, test and package with
  the line to move into `uv.toml`. `UV_PYTHON` in the shell is refused:
  write `.python-version`.

#### Java

- **Maven options go in `.mvn/maven.config`:** a `MAVEN_ARGS` that differs is
  refused. `MAVEN_OPTS`, `GRADLE_OPTS`, `JAVA_OPTS`, `JAVA_TOOL_OPTIONS`,
  `JDK_JAVA_OPTIONS` and `_JAVA_OPTIONS` are machine values. The `mvn` script
  no longer reads `~/.mavenrc`.
- **Gradle runs with a workspace user home, `.putnami/gradle`,** so
  `~/.gradle/gradle.properties` and init scripts no longer apply, and
  Gradle's JDK auto-detection and auto-download are off: the JDK is the one
  `JAVA_HOME` names. Put repository credentials in
  `ORG_GRADLE_PROJECT_<name>Username` and `ORG_GRADLE_PROJECT_<name>Password`,
  or declare the variables your `settings.xml` reads as capabilities.
  `~/.m2/settings.xml` keys Java tasks, without its servers.

#### .NET

- **MSBuild no longer reads properties from your shell.** Write
  `Configuration`, `TreatWarningsAsErrors` and the other properties in
  `Directory.Build.props`; a shell value that differs is refused.
  `DOTNET_ROLL_FORWARD`, `DOTNET_ENVIRONMENT` and `ASPNETCORE_ENVIRONMENT` go
  in `options["@putnami/dotnet"].environment`.

#### Rust, Ruby and PHP

- **Rust build settings in the shell are refused:** write `RUSTFLAGS`,
  `RUSTC_WRAPPER`, `CARGO_PROFILE_*`, `CARGO_TARGET_<triple>_*`, `CC`,
  `CFLAGS` and the others in `.cargo/config.toml` (`[build]`, `[profile]`,
  `[target]`, `[env]`). `~/.cargo/config.toml` and `~/.rustup/settings.toml`
  key Rust tasks. Putnami owns `target/` at the stack root.
- **Bundler settings in the shell are refused:** write `BUNDLE_WITHOUT`,
  `BUNDLE_GEMFILE` and the others in `.bundle/config`. `RAILS_ENV`,
  `RACK_ENV`, `RUBYLIB` and `RUBOCOP_OPTS` go in
  `options["@putnami/ruby"].environment`; `RUBYOPT` is a machine value.
- **Composer always installs into `vendor/` with dev dependencies.**
  `XDEBUG_MODE` and `APP_ENV` go in `options["@putnami/php"].environment`.

#### Dart and Swift

- `DART_VM_OPTIONS` is a machine value. Swift build settings in the shell go
  in `options["@putnami/swift"].environment`, and Swift keys read the host
  platform.

#### Spec-driven development (`@putnami/sdd`, experimental)

- **A project's decisions are checked by its own `validate`,** in
  `project-decisions-validate`. `validate-workspace` now fails on a decision
  registry in a project that does not run `@putnami/sdd` with `validate`
  enabled, and on a project decision whose glob reaches a file of a nested
  project. Add `@putnami/sdd` to that project's extensions or move the
  registry, and keep each glob inside its project.
- **A native spec over 500 words fails validation** with
  `features.spec_too_long`, counted across its outcomes, non-goals and
  requirement texts. Shorten it, or list it in `specs.length-allowance.json`
  at the workspace root with its current count as its ceiling.
- **`validate` warns on each review-only decision**
  (`sdd.review_only_decision`), and a later minor refuses them. Give each one
  a check, a `json-value` check, an architecture declaration, a requirement a
  test proves or a `threshold`, or delete it.

#### Extension authors

- **An extension declares the environment its tools read** (contract 40):
  each name it reads is a setting, a machine value, a source, a location or a
  credential, and its cached tasks receive only those. The cached tasks of an
  extension without a catalog are closed too: they receive the machine base,
  their `env` inputs, the project's `envInputs` and `capabilities`, `TZ=UTC`
  and `LANG=C.UTF-8`, and still the project's registry entries and their
  flags with a `ciDefault`, which their key now folds. Declare a catalog for
  any other variable your tools read. An extension whose cached tasks run a
  container engine classes its address, context and certificate variables
  `machine` and its client configuration `credential`, or its tasks lose
  them. A successful result that carries a diagnostic with the code
  `service-unavailable` is stored in no cache (contract 40). The
  site-content generator of `@putnami/cloud` receives the machine base and
  the variables its project lists in `options["@putnami/cloud:build"].envInputs`
  or `capabilities`. `@putnami/scaffold` runs a runtime the CLI prepares, and
  no longer compiles its binary at task time. The shell extension sample
  shows a catalog.
- **`EvaluateRequirement` and `EvaluateSpecRequirements` move from
  `go.putnami.dev/protocol/features` to `go.putnami.dev/protocol/evidence`,**
  with the same signatures. Go code that calls them, such as an extension
  that evaluates requirement observations itself, imports
  `go.putnami.dev/protocol/evidence` instead; the types they take and return
  stay in `features`. `evidence` also gains `FindingVerdict` and
  `UnprovenRequirements`, the spec gate's reduction of findings and of
  unproven requirements, and `Corpus` and `Replay`, the cases it replays.
- **A task's `project` and `closure` file patterns stop at the root of each
  nested project,** unless a pattern names that root. A task that reads below
  nested roots declares `"nestedProjects": true` on that input; an input
  selector that answers a file below an undeclared root fails the task.
- **A task can declare what it reads and rewrites beyond its sources**
  (contract 39). `declares.dependencies` lists the packages a task reads whose
  content a lockfile verifies, each with its `ecosystem` (`go`, `npm`), the
  `input` port that lists the lockfile, and the `lockfile`: a changed lockfile
  re-keys exactly the tasks whose ports key it. `declares.mutatesSourcesUnder`
  names the boolean `params` input, such as `fix`, under which a task that
  mutates sources writes them. `declares.rewrites` lists the files of its
  project a task rewrites in place, such as the `go.mod` and `go.sum` of
  `go mod tidy`, and excludes `mutatesSources`: the CLI reuses only a result
  that left them unchanged and serializes the project's tasks that may
  rewrite one of them, without ordering the project's readers after them, so
  use it for named files that other steps of the project depend on. A task
  that declares one of the three is keyed once anew. The Go and TypeScript
  extensions of this release declare their lockfile-verified modules and
  packages, the files tidy rewrites, and the `fix` under which golangci-lint
  and Biome write.
- **A test can prove a requirement check.** An evidence fragment of kind
  `proof`, in the `putnami-evidence.jsonl` of a task's command output, carries
  what an observation of a verification report carries, and names the test
  that proved as its `subject`. The spec gate reads the proofs of every
  verification task that declares that file beside the verification reports,
  from the cache too on a narrowed run. A check observed twice, by a report
  and a proof or by any two sources, is a duplicate: the gate names it, and
  it leaves the requirement missing, which fails the run in `enforce` mode.
  The Java, .NET, PHP, Ruby, Rust, Swift and Dart extensions write a proof
  for each check of the project's own requirements that a passed JUnit or TRX
  case is named after, read as words: `testIssuesAnInvoice` and
  `issues an invoice` both prove `issues-an-invoice`. A name that is a check
  of two requirements proves neither, with a `stacks.ambiguous_check_name`
  warning, and the test task runs again when `putnami.features.json` or
  `features/*.json` changes. Putnami Cloud reduces proofs with the same code
  and replays the same corpus, so the verdict of a change and the local spec
  gate name the same unproven requirements.
- **This CLI reads contracts 35 to 40, and still loads the extensions it
  loaded before.** `extensionPins: "none"` (35) and `nestedProjects` (38)
  raise no floor: an older CLI drops them and keys more. Nor do the members
  of 39: an older CLI drops them and runs the task as before. A cached task
  that reads the `changeHistory` runtime input needs contract 36, and a task
  that declares `cache.recordsSkips`, which never records a skip marked
  `host-unsupported`, needs 37: a manifest that uses either does not load in a
  0.6 CLI. A manifest that declares an environment catalog needs 40.

- **`extension.VerbSpec.LongRunning` is removed:** declare the workload
  `"serve"` on the command instead.
- **`putnami cloud publish-provider` is removed:** drop any call to it.
  Publishing takes its credential from `--providers publish` or the
  registry's native credentials.
- **An extension manifest refuses `cache.restoreMode`:** it decided nothing.
  Delete it from the `cache` block of each task.
- **Dead exports of the published tooling modules are unexported.** In
  `go.putnami.dev/sdk/extension`: write `"putnami-spectest"` for
  `specreport.ProofFormat`, read `DATABASE_BINDINGS` for
  `dbtestenv.EnvServeBindings`, call `dbtestenv.BindingMode` for
  `RequiresTestDatabase`, and read `ServeResult.Databases` for
  `ServeDatabaseName`. Call `docslinks.CheckProject` for `CheckProjectFrom`.
  In `go.putnami.dev/protocol/oci`: build plans with `oci.NewImagePlan`, and
  use `oci.LayerKindFiles` or `LayerKindTarball`. In
  `go.putnami.dev/tooling/stacks`: pass `FailOnMissingToolchain` or
  `WarnOnMissingToolchain` for `MissingToolchain`. In
  `go.putnami.dev/tooling/observe`: call `Detection.ReadDeclared` for
  `maven.ReadDeclaredVersions`. The other unexported names have no
  replacement. The tooling changelog lists each pull request.

### What changes for you

- **Docker reaches a cached task as the machine's:** `DOCKER_HOST`,
  `DOCKER_CONTEXT`, `DOCKER_CERT_PATH` and `DOCKER_TLS_VERIFY`, and the
  `TESTCONTAINERS_*` variables of the stacks that run Testcontainers, pass as
  machine values and enter the key; `DOCKER_CONFIG` reaches only a task that
  reaches the network.
- **A machine file keys a task by its content, not its path,** so two
  checkouts on two machines key alike.
- **The registry configuration of a source whose lockfile verifies no
  bytes** (Ruby, PHP, Maven, Gradle without locking, NuGet without
  `packages.lock.json`) is in the key of the tasks that resolve.
- **Page HTML is compressed,** with Brotli or gzip as the request's
  `Accept-Encoding` allows, `Vary: Accept-Encoding` and one ETag per coding.
  `react({ compression: false })` sends pages plain.
- **React is one client file,** `/react-vendor/react.<hash>.js`, which every
  page that loads client JavaScript preloads and a deploy that leaves React
  unchanged keeps cached.
  `options["@putnami/web:generate"].react.vendorChunk: false` keeps React in
  each bundle.
- **A page cached for a signed-in user stays in memory,** never on disk.
- **A built application serves the routes its build generated,**
  `.gen/src/http/routes.gen.ts`; `http({ routes: false })` serves the compiled
  routes instead. Endpoint input checks compile at build; with
  `api({ aot: false })` they compile at start, as before.
- **`platform()`'s probes answer HEAD as GET without a body, OPTIONS with 204
  and a write with 405 and `Allow`,** where they answered 404. `platform()`
  refuses a prefix that is not plain path segments.
- **`app.stop()` closes its connections once nothing has been in flight for
  40 ms,** instead of waiting up to 8 s on a kept-alive connection. A request
  that reaches such a connection after that is closed unanswered.
- **With no request-scoped provider, requests share one dependency-injection
  scope:** resolving a dependency after the response succeeds instead of
  raising `ContainerClosedError`. `Repository.count` and `Repository.save`
  are sent at once, as a find is: a count may run before an unawaited write
  called just before it, and a save outside a transaction is sent in the
  order it is called.
- **An endpoint's `.inject()` map is read once, when its handler is built:** a
  token added to the map afterwards is not resolved.
- **On Putnami Cloud, `@putnami/analytics` without a database forwards each
  accepted event to the platform,** with the visitor as a daily hash and no
  user id, properties, cookie id or referrer path.
  `analytics({ platform: false })` turns it off.
- **The machine process settles in the background a run it could not hold,**
  so that the next run is answered from memory; `PUTNAMI_MACHINE_SETTLE=off`
  turns it off. Without the machine process, a run keeps its keys in
  `.putnami/kept-keys/`. The first run after the upgrade re-keys the tasks of
  a project that encloses another project, so it may run them again.
- **The first run after the upgrade runs the Go and TypeScript tasks again:**
  their keys change once, with what the two extensions now declare. With
  `--fix`, a Go project's `go mod tidy` and `golangci-lint` no longer run at
  the same time, since both may write `go.mod`, and a tidy result is reused
  only when it left `go.mod` and `go.sum` unchanged. A local run with
  `--fix` no longer reads the whole tree again after each Go project's tidy.

- **A loader error renders in place of its route, on the server as on the
  client:** on a full page load and a pre-rendered page, a 404 renders the
  nearest not-found page, else the nearest error page, and any other error
  the nearest error page, inside every layout above the route. The server
  HTML now hydrates in place.
- **A mistyped command names its closest commands:** `putnami tset` is a
  usage error that prints `Try: putnami test`, and under `--output=json` a
  failure envelope whose `error.next` carries it.
- **A Go test run that may skip a database suite runs with `-count 1`**
  unless `--count` is set, so Go's own test cache never replays the skip, and
  a run with a `service-unavailable` result records no successful-run marker.
- **`RotateSpec` takes an optional scope,** `ScopeColumn` and `ScopeValue` in
  Go, `scopeColumn` and `scopeValue` in TypeScript, which confines a rotation
  to the rows of one keyring or tenant.
- **`@putnami/ui` components take every color from the theme's CSS
  variables,** in both modes and under a palette that redefines them. New:
  `Skeleton`, `SkeletonText`, `EmptyState`, `VisuallyHidden`, `ButtonLink`
  and `Alert` `actions`. Alerts gain a 1px tint border, and `link` buttons
  are underlined at rest.

### Also in this release

- TypeScript: `cache(name).memoryOnly()`, `maskCsrfToken(token)` and
  `appendVary` in `@putnami/application`, `compileSchema(schema)` in
  `@putnami/utils`, and `prerenderedPath(ctx)` in `@putnami/web`. An
  application without locales drops the locale code from its client bundle.
  `analytics.page_views` carries `referrer_host` and `utm_campaign`.
- `putnami cloud deploy publish --rotate-database-password <project>`
  rotates a workload's database password, and `putnami cloud env status`
  prints each workload's platform host and the DNS record each custom domain
  needs. A workload declares its runtime identity, `workspace` or `dedicated`,
  in `runtime.security.identity` of `infra/runtime.json`.
  `options["@putnami/go"].entrypointTags` adds build tags to the entrypoint's
  build alone.
- A requirement listed in a `specs.baseline.json` no longer reports missing
  evidence. A workspace that declares `options.sdd.requirementEvidence.debt`
  fails `validate` on a requirement without evidence outside that list. A
  `threshold` requirement that an environment measures reads `unobserved`,
  with a warning, until that environment reports it.
- Fixes in TypeScript: a client navigation aborts the loader fetch of the
  navigation it replaces and drops the head tags no mounted route renders.
  Routes that share a parameter position under different names each read it
  under their own name, and a parameter matches only its own segment. Every
  compiled route answers 413 to a body over `maxBodySizeBytes`. Closed request
  scopes no longer stay in memory, and expired in-memory cache entries are
  swept. An analytics `datasource` with no binding falls back to the one
  `sql({ datasource })` declares. A catch-all route reads the rest of the
  path in `params['*']` even where another route's parameter shares its
  position. Merging an API or React application plugin into the root plugin
  keeps the catch-all and suffixed-parameter routes of both, such as
  `/[p].json/*`, and shares no router: a route added to one afterwards no
  longer reaches the other.
- Other fixes: publishing a Config member stores only the values the
  committed files set, so a schema default no longer overrides an option given
  in code. `--impacted` selects the tasks of an enclosing project that read a
  file of a nested project. A machine supervisor whose socket is gone stops
  with its workers. A run event over 8 MiB no longer stops the delivery of the
  run's events: it is sent as an omission that names the record. A failing
  `git` no longer drops a Go main package from coverage. On Linux, a
  TypeScript build that removes and writes its `dist` again no longer keeps
  the machine process from holding every later run: the unchanged run after
  the build is held, and the one after that is answered from memory. A run
  shorter than a millisecond keeps its critical path in the scheduler report
  and `session.json`, and of two chains that round to the same millisecond,
  the longer is named. `putnami projects sync` writes a module-local
  `replace` only for a module that the `go.mod` requires or that the
  packages, tests and tools `go mod tidy` loads import, and removes one it
  wrote earlier once nothing reaches its module, so the architecture check no
  longer reads it as an undeclared edge. An SSE continuation reopens on a
  connection of its own, so a provider receives each reopening once. A run
  that stops after it loads the workspace and before its tasks run, such as
  one whose release-set channel the provider refuses, still records and
  reports a session whose failed step carries what it wrote on stderr, so a
  hosted run's verdict names the cause instead of a missing session.
  `putnami init` and `putnami projects sync` skip a directory that holds its
  own `.git`, such as a submodule. A bare job command on a branch of a
  repository with no trunk branch selects every project, instead of failing.
  A local `putnami serve` warns on a drift of a committed generated output and
  serves; CI, hosted runs and `--fail-on-drift` still fail on it.
- On npmjs.org, the `latest` dist-tag of the `@putnami/*` packages follows the
  `latest` channel, and the `stable` channel moves with each release.

Rollback: `putnami pin 0.6.2` in a workspace, or
`putnami upgrade --version 0.6.2` for the machine-wide CLI.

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
