# Build

The build command compiles TypeScript projects through a 5-phase pipeline: **generate**, **transpile**, **types**, **compile**, and **infra**. The first four are independently cacheable and can be run selectively; **infra** aggregates a workload's deployability requirements at the end of the build and is cached on the files it reads.

## Overview

- Generates code artifacts and version metadata before compilation
- Transpiles TypeScript to JavaScript using Bun's bundler, or compiles a
  library whose build script runs `tsc` alone with that `tsc` (see
  [A library built with tsc](#a-library-built-with-tsc))
- Produces TypeScript declaration files (`.d.ts`) using `tsc`
- Optionally compiles the production executable, for this machine or for other platforms
- Caches each phase independently with content-hash-based cache keys
- Batches each producer phase across projects that are ready at the same time, so one `putnami-ts` process handles several projects and amortizes extension startup; every project keeps its own cache entry, outputs, and terminal row

## Usage

### Basic Usage

```bash
# Default build: generate + transpile + types
putnami build .
```

This runs the three default phases and writes their output under `.putnami/out/<project path>/~build/` at the workspace root, where `<project path>` is the project's directory relative to the root (see [Output Layout](#output-layout)).

### Common Patterns

```bash
# Build the production executable for this machine (generate + compile):
# .putnami/out/<project path>/~build/compile/serve.bundled-<os>-<arch>
putnami build . --compile

# Type-check, then the production executable
putnami build . --types --compile

# Fast local build (transpile only, no type declarations)
putnami build . --transpile

# Bundle everything into the output (no externals)
putnami build . --bundle bundled

# Build for Node.js target instead of Bun
putnami build . --target node
```

A compile ends by naming each executable it wrote, from the workspace root, and
the directory to start it from:

```text
Compiled .putnami/out/apps/web/~build/compile/serve.bundled-linux-x64
Start it from apps/web, its project root. It serves the copy of its public files beside it, in .gen/public: move them together.
```

The compile copies the project's client files, `.gen/public`, beside the
executable, which serves that copy: a later `putnami build`, `test` or
`generate` of the project leaves a running executable's pages working. The next
`--compile` replaces the copy with the executable: to keep one running through
it, start it from a copy of the `compile/` folder. An
executable moved without its `.gen/public` serves the one of its project root,
the working directory unless `PUTNAMI_PROJECT_ROOT` names one, and answers 404
for each file that is not there, with one warning that names the folder it
looked in. `PUTNAMI_ASSETS_DIR` names another folder before both.

### Advanced Usage

```bash
# Run only specific phases
putnami build . --transpile              # Transpile only
putnami build . --types                  # Types only
putnami build . --compile                # Compile only
putnami build . --transpile --types      # Transpile + types (no generate)

# Cross-compile for another platform
putnami build . --compile --compile-target bun-linux-x64

# Compile the four-target distribution matrix
putnami build . --compile --compile-target all

# Clear generated files before building
putnami build . --clear
```

## Pipeline

```text
generate ──→ transpile ──→ types ──→ infra
         └──→ compile  (parallel with transpile/types)
tsc / tsc-auto ──────────────────→ infra   (a library built with tsc)
```

### Phase Selection Logic

- **No phase flags set**: generate + transpile + types run (compile is opt-in)
- **Any phase flag set** (`--transpile`, `--types`, `--compile`): only the selected phases run
- Generate always runs unless only downstream phases are selected

### Phase 1: Generate

Prepares the `.gen/` directory with generated code, version metadata, and pre-build hook outputs.

Steps:

1. **Content hash** — computes SHA256 of all `src/` TypeScript files (first 12 chars)
2. **Prepare `.gen/`** — creates the `.gen/` directory, and clears it first with `--clear`
3. **Copy assets** — copies files declared in `putnami.json` `options.generate.assets` (or legacy `.putnamirc.json`), an array of `{ "from", "to" }` objects: `from` starts at the workspace root with a leading `/`, at the project otherwise; `to` names the copy under `.gen/`. A value of another shape, a source outside the workspace once its symbolic links are resolved (a link inside the workspace to a file outside it included) and a destination outside `.gen/` fail the generate with the shape the option takes. A missing source is skipped with a warning; a copy that fails, such as a symlink to a directory inside a directory asset, fails the generate
4. **Pre-build hooks** — discovers and runs hooks from dependencies that declare `preBuild` in their `putnami.extension.json`. Hooks can register exports and assets. They run in ascending `hooks.preBuild.order`, ties broken by extension name — see [hook order](#pre-build-hook-order). Each `log` event a hook emits joins the task's event stream at its level once the hook returns, a failed hook's included, and under the member project in a batched generate; `trace` becomes `debug`. Run with `--verbose` or `--output jsonl` to see them. When the `@putnami/application` the hooks reach (the project's own dependency, or the one a hook's package resolves) ships `putnami-generate` and declares the runner protocol this extension reads (`putnami.generateRunnerProtocol` in its `package.json`, 1), the hooks run through it (`--hooks-only --jsonl`), the same command a project without the CLI runs (see the application's `doc/generate.md`), and their logs join the stream once the last hook returns. Otherwise the task runs them one by one, before any of them has run through the command, and warns once, naming the release and the protocol it declares. Both report the outcomes the shared corpus `typescript/framework/application/test/fixtures/hook-runner-parity.json` pins. A dependency of `package.json` that no `node_modules` holds, from the project up to the workspace root, fails the generate before any hook runs: run `putnami install`. The cache key names the dependencies, not whether they are installed, so a generate that skipped their hooks would cache an incomplete `.gen/`, without `schema/`, under the key of a complete one.
5. **HTTP route inventory** — merges application and web framework facts into `.gen/schema/http-routes.json`, which the step after bundled serve commits to `schema/http-routes.json` — see [committed route inventory](#committed-route-inventory)
6. **Infra requirements sync** — reconciles the committed `<project>/infra/requirements.json` from the `.gen/infra/*.json` scratch fragments the hooks just wrote — see [infra requirements ordering](#infra-requirements-ordering)
7. **Version info** — writes/updates `.gen/version.json` with the `contentHash` field
8. **Bundled serve** — if any hook registered `*-loader` exports, generates a bundled serve entrypoint that registers server-side loaders and starts the app

#### Infra requirements ordering

`build-generate` is the **only** task that writes the committed
`<project>/infra/requirements.json`. It brackets the pre-build hooks:

1. Before the hooks run, it deletes every `<project>/.gen/infra/*.json` scratch
   fragment, so a producer removed from the source cannot leave a requirement
   behind.
2. Each hook writes its own fragment slug — `@putnami/application` writes
   `secrets.json`, the database, migration, storage and event producers write
   theirs.
3. After the **last** hook returns, one sync merges every fragment into the
   committed manifest, deterministically and sorted. When no fragment declares a
   resource, a stale committed manifest is deleted.

The converged producer set exists only at step 3, and it exists there because
`@putnami/application`'s hook activates the workload's **complete** config
registry before it emits `secrets.json`: it imports the generated `*-loader`
modules (which is what runs a route handler's `configToken()` calls) and walks
the plugin tree for `ConfigContributor` blocks. The walk used to be missing, so
the committed manifest dropped every secret a **dependency** declared while
`schema/config.json` listed it — see
`typescript/framework/application/bin/_activate-config.ts`.

The walk is skipped, with a warning naming the cause and the remedy, when the
discovered app predates it. A workload that bundles its own copy of
`@putnami/application` hands the hook an app from a sibling module realm, and
that shape is supported by design — so this step degrades rather than failing a
build that has no way to satisfy it.

`config-extract` never reconciles the committed manifest. It rewrites
`.gen/infra/secrets.json` from the same activated registry, so it can only
reproduce the bytes `build-generate` already committed; `putnami build` does not
schedule it at all.

This is where TypeScript diverges from Go. The Go extension defers this sync to
its `describe` phase, because its `build-generate` sees only the statically
derived fragments while the runtime-derived ones land later. TypeScript has no
such split: the pre-build hook runs `Application.build()` on the same plugin tree
the runtime composes, so what the hooks emit **is** the converged set.

Manifests carry secret **names** only, never values. A secret is named by its
config key (`integrations.stripe.apiKey`), the key the application reads it at.

The scheduler caches the generated `.gen/` tree as the generate task output and restores it in place on cache hits.

#### Feature evidence and the source binding

The `@putnami/application` pre-build hook writes the project's feature
evidence to `.gen/schema/feature-evidence/typescript-framework.json` when the
project maps a native feature to a proof. The evidence names the project's
source binding: the `source-v1` digest the scheduler stamps into
`.gen/version.json`. The binding covers every project file, test files, specs
and `putnami.features.json` included. The generate key reads `src/`, `bin/`,
`putnami.extension.json`, `package.json` and the workspace configuration of the
project, and the `public/` folder and the `src/**/*.css` stylesheets of every
project in its dependency closure, the project itself included. A library's
stylesheet therefore moves the key of every workload whose client bundle holds
it, under `serve` and `run` too, which plan no generate of a library. A
`staticFiles` scan root in a library's
`public/` therefore moves the key of every workload that stages it, and the
plugin refuses a scan root outside every project's `public/` (see
[static files](../../framework/application/doc/static-files.md#where-a-static-folder-lives)).
Hook code and manifest edits move the producer's generate key, and the
`^generate` dependencies carry that change to each consumer. A custom hook
whose implementation lives elsewhere declares those paths through the existing
`filePatterns` option.

So `build-generate` declares `cache.sourceBound`. An edit outside the key, such
as a test file, keeps the generate key and every key that folds it. The CLI
stores the generate entry at a key that also binds the binding, so the first
run after the edit executes that project's generate once per mode it uses
(`build`, `test`, `serve`), and stores a second entry. A later run at either
tree hits its own entry, and the restore of `.gen/` brings back the evidence
of that binding. Transpile, types, test and the other dependents keep their
keys and their hits. A project without feature evidence follows the same
rule. See [Source-bound tasks](../../../tooling/doc/03-jobs-&-caching.md#source-bound-tasks).

`build-generate` also rewrites committed files the binding covers:
`schema/openapi.json`, `schema/http-routes.json` and `infra/requirements.json`.
An execution that changes one of them moves its own project's
binding after the hook wrote the evidence, and the CLI settles that entry
([caching](../../../tooling/doc/03-jobs-&-caching.md#caching)).

#### Pre-build hook order

Every `preBuild` hook for a project writes into the same `.gen/` tree, so a hook
only sees what the hooks before it produced. The sequence is therefore fixed by
the manifests, never by discovery order: hooks run in ascending
`hooks.preBuild.order` (default `0`), ties broken by extension name in byte
order.

| Extension | `order` | Why |
|-----------|---------|-----|
| `@putnami/web` (and other generators) | `0` | Producer: writes generated sources such as the React server loaders. |
| `@putnami/application` | `100` | Finalizer: imports the workload entry point — which may import a generated module — and emits `schema/capabilities.json` describing the finished tree. |

Inverting this pair breaks the build: on a fresh tree
`@putnami/application`'s entry-point import fails against loaders that do not
exist yet, the hook reports no capability manifest, and step 8 fails with
`generated server loaders require schema/capabilities.json`. A warm `.gen/`
hides it, which is why it only ever reproduced on cold CI checkouts.

#### Pre-build hook environment

The extension runs each hook in the project directory with these variables set:

| Variable | Value |
|----------|-------|
| `PUTNAMI_PROJECT_ROOT` | Absolute path of the project being built. |
| `PUTNAMI_WORKSPACE_ROOT` | Absolute path of the workspace root. |
| `PUTNAMI_PREBUILD_CONTEXT` | `true`: the process runs as a pre-build hook, not as the workload. |

`runHookCommand` from `@putnami/utils` sets the same three variables from the
hook context it reads, so a hook sees them whichever way it was launched.

A generate or config-extract hook runs with `NODE_ENV=development`, whatever
your shell sets, so it reads the `local` configuration environment. The
inherited `APP_ENV`, `ENV`, `K_SERVICE` and `CONFIG_DATA`, the host platform
identity variables and the job variables do not reach it.

The scheduler stamps v2 source provenance, and the framework writes a
protocol-v2 activation manifest from it. A persisted protocol-v1 manifest of a
dependency is still read through the same v1/v2 activation projection, keeping
this ordering and loader set unchanged.

The route inventory uses `putnami.http-routes.v1`. It includes typed API
endpoints, file-system pages and actions, bounded hashed-asset prefixes, and
exact root public files. Build hooks contribute fragments independently; the
extension canonicalizes them after every hook, so hook order cannot change the
artifact or its digest. Unsupported catch-alls and ambiguous static behavior
fail with an `http_routes.*` diagnostic rather than producing a broad `/*`
route.

#### Committed route inventory

`build-generate` commits the route inventory to `<project>/schema/http-routes.json`,
the path the Go extension commits, so a consumer reads what a TypeScript
application serves from the repository without running a build. The hooks are
its only authors: the task commits the aggregate without its `digest`, which
stays in `.gen/schema/http-routes.json` for package and deploy and which a
reader derives from the routes, so two pull
requests that change different routes do not conflict on the file. It runs
after bundled serve, so a generate that fails changes no committed inventory.

Every pre-build hook reports its route evaluation as `data.httpRoutes` in its
summary: `{"v":1,"state":"complete"}` once it has evaluated its own
framework-declared route contribution, or
`{"v":1,"state":"unavailable","reason":"<text>"}` when it could not. No other
member is accepted, and only an unavailable evaluation carries a reason, which
must not be blank. The evaluation does not depend on the summary `status`, and
the hook runner adds no default, so a hook that omits it fails the run. The
first-party hooks set it with `completeHttpRoutesEvaluation()` and
`unavailableHttpRoutesEvaluation(reason)` from
`@putnami/application/http-routes`. Other hook kinds, such as `configExtract`,
do not report it.

| The run | The committed `schema/http-routes.json` |
|---------|-----------------------------------------|
| Every hook reported a complete evaluation and the aggregate validated | Becomes the committed form of `.gen/schema/http-routes.json`: the same bytes without the `digest` member. The copy is staged in a temporary file and renamed into place, and it is skipped when the bytes already match, so a warm build leaves the file and its mtime alone. |
| Every hook reported a complete evaluation and the fragments hold no route, such as one fragment with `routes: []` | Becomes the known-empty canonical inventory, with `routes: []`. |
| Every hook reported a complete evaluation and none wrote a fragment, including a project that declares no pre-build hook, with or without Bun, and one whose dependencies are plain packages without `putnami.extension.json` | Is removed: nothing produces it any more. |
| A hook failed, including the `@putnami/application` hook when the `app()` factory throws | Stays as it stands; the generate fails with `GENERATE_FAILED` and the hook's error. |
| A hook reported its routes unavailable, or returned no `data.httpRoutes` or a malformed one | Stays as it stands, and is not created; the generate fails with `HTTP_ROUTES_UNAVAILABLE`, which names each such hook and its cause. |
| Discovery could not read or parse `package.json` or an installed dependency's `putnami.extension.json`, including a JSON `null` where discovery needs an object | Stays as it stands, and is not created; the generate fails with `HTTP_ROUTES_UNAVAILABLE`, which names the cause. |
| Bun is not resolvable and the project declares a pre-build hook | Stays as it stands; the generate fails with `GENERATE_FAILED`, which names the hooks. |
| Hook discovery or the aggregate failed | Stays as it stands; the generate fails. |

A failed hook, a missing, malformed or unavailable route evaluation, an
incomplete discovery and a missing Bun fail the run before it aggregates the
route fragments, advertises the inventory, reconciles `infra/requirements.json`,
promotes contracts or writes its generate result; an invalid aggregate fails it
before the reconciliation. Such a run reports no exports or assets and keeps the
committed route inventory and infra requirements as they stand. The run reads
every hook's evaluation before it fails, so one diagnostic lists every hook to
fix. Fragments a hook wrote under `.gen` before such a failure are not
evidence: the next run clears them before its hooks run.

A complete evaluation covers the routes the hook's framework declares at build
time. Routes an application registers only at runtime, such as OAuth routes
added while the application warms up, are not in the inventory.

To upgrade, update each package that contributes a pre-build hook together with
`@putnami/typescript`: a hook built before the evaluation existed fails the run
with `HTTP_ROUTES_UNAVAILABLE`, naming the hook. Adapt a custom hook to return
`{"v":1,"state":"complete"}` as `data.httpRoutes` once it has evaluated its
routes, or the unavailable form with a reason when it could not.

The inventory is committed for every project and reads no project option, so
the task's cache key needs no extra input. The declared `httpRoutes` output
carries `drift: "fail"`: when the regenerated, removed or restored inventory
differs from the committed one, the task fails with `generated-output-drift`,
and the worktree holds the new inventory to commit. The first build of a
project nobody committed yet, such as the first `putnami serve` after
`putnami init`, reports nothing. Once Git tracks the project, a missing
inventory warns and asks for the commit, and fails in CI.

The committed contract `schema/openapi.json` follows the same rule. On a
developer's machine, a `putnami build`, `test` or `lint` warns on the drift
of either file instead: it passes with the refreshed files and asks for their
commit, so a build after a route change passes the first time. When the run
selects a client whose `generatedFrom` names the project, the drift of the
contract still fails, and in text output the command runs once more: the
client is generated from the new contract and its consumers type-checked in
the same command. `putnami serve` warns on any drift, serves the refreshed
files and asks for their commit. In CI, in a `publish` or `deploy` run, or
with `--fail-on-drift`, the drift fails the run.

A consumer tells pages from actions with the rule the protocol states: a
`file-route` route with methods `GET` and `HEAD` is a page, and a `file-route`
route with method `POST` at the same path is that page's action — see
[`protocols/http-routes`](../../../protocols/http-routes/README.md#pages-and-actions).

### Phase 2: Transpile

Invokes `bun build` to transpile TypeScript to JavaScript.

**Entrypoint resolution** (in order):

1. All paths from `package.json` `exports` field (all conditions)
2. `src/main.ts`
3. `src/index.ts`
4. `src/lib.ts`

Plus every existing `bin` target, so published executables ship as `.js`.
Entrypoints are ordered deterministically (export key, then condition, in byte
order) because that ordering drives bun's chunk layout.

**TSConfig**: the transpile step and the node-target check pass Bun no
tsconfig. Bun reads the `tsconfig.json` nearest each module it builds, up the
directory tree, so a nested directory and a linked dependency build under
their own, and no module is built from a tsconfig. The transpile never reads a
`tsconfig.app.json` or a `tsconfig.lib.json`: settings the transpile needs
belong in `tsconfig.json`.

#### Build graph partition

Resolved entrypoints are partitioned by export condition and each partition is
a **separate `bun build` invocation**:

| Graph | Entrypoints | Target |
|-------|-------------|--------|
| `server` | Everything reached through a non-browser condition (`default`, `node`, `bun`, ...), the `src/main.ts`/`src/index.ts`/`src/lib.ts` fallbacks, and every `bin` target | `--target` (default `bun`) |
| `browser` | Entrypoints reached **only** through a browser-family condition (`browser`, `react-native`) | always `browser` |

This is the publication boundary between browser and server code. `--splitting`
emits shared chunks across the entrypoints of *one* invocation, so a package
whose server entry and browser entry both import the same client module would
otherwise get a shared chunk that the browser entry imports and that also
carries server-only code — the failure mode a shared browser/server graph produces.
Splitting the invocations removes that channel structurally; per-module
`browser` mappings and hand-written browser stubs cannot.

Rules:

- A package with no browser-family condition produces exactly **one**
  invocation, identical to the single-graph behaviour — no extra process for
  the common case.
- An entrypoint reachable from *both* a browser and a non-browser condition
  stays on the server graph. It is never silently relocated and never built
  twice.
- `react-native` entries join the browser graph: bun has no react-native
  target, and it is the only isolated non-server graph the bundler offers.
- The browser graph is built with `--target browser`, so bun applies browser
  resolution: the `browser` export condition of bundled dependencies **and**
  the package's own top-level `browser` field mapping.
- Both invocations share `--root <project>` and `--outdir`, so emitted entry
  paths land exactly where the published `exports` expect them
  (`src/index.js`, `src/index.browser.js`). Chunk filenames are content-hashed,
  so the two graphs can only agree on a name when the bytes are identical.
- A failure names the graph it came from
  (`Transpile failed [browser graph]: ...`); a server-graph failure short-circuits
  before the browser graph runs.

**Builder environment**: every invocation passes `--env=disable`, so the
output does not depend on the machine that built it:

- JSX compiles to the production automatic runtime (`jsx`/`jsxs` from
  `react/jsx-runtime`). Without the flag, Bun emits `jsxDEV` from
  `react/jsx-dev-runtime` when `NODE_ENV` is not `production` or the project
  has a `bunfig.toml`, and a production consumer bundle resolves `jsxDEV` to
  `undefined`.
- `process.env` reads, `NODE_ENV` included, stay runtime reads. The consumer's
  environment, or its bundler's define, decides their value.

**External resolution**: dependencies and peerDependencies are marked as external unless `--bundle bundled` is set. Both graphs use the same external set, so consumers still resolve dependency conditions themselves.

**No lazy chunk loads**: since Bun 1.4.5, `--splitting` writes a lazy
`require('./x')` of a source module as its own chunk, loaded with
`import.meta.require("./x-<hash>.js")`. `bun build --compile` never embeds an
`import.meta.require` target, so an executable compiled against that library
fails at startup with `Cannot find module`. The transpile phase fails when
its output holds an `import.meta.require` of a relative path, with one
diagnostic per chunk that names the output file, the chunk and the source
module whose `require()` produced it:

```text
Transpile emitted a lazy chunk load: index-js9j0sc9.js calls import.meta.require("./console.sink-fknm05eg.js"), the chunk of a require() of "console.sink" in the source. ...
```

Replace that `require()` with a static import. When the `require()` avoided
an import cycle, break the cycle instead. Requires of a package or a `node:`
builtin are not affected.

A chunk whose every module lies under `node_modules`, such as the
`supports-color` that `debug` probes with `try { require('supports-color') } catch {}`,
is an installed package that the `require()` loads lazily, often from a
dependency's source the project cannot change: the diagnostic names the
packages the chunk holds and says to add the one that `require()` names to the
dependencies in `package.json`, which keeps it external and the `require()` as
written. A build with `--bundle bundled` keeps no dependency external, so
there the `require()` has to go, or the build mode.

**Stylesheets**: when an entry's module graph imports CSS, CSS Modules and
plain stylesheets alike, Bun writes each CSS Module's class names into the
JavaScript and all the CSS into one stylesheet, which its metafile names as
the entry's `cssBundle`: `[dir]/[name].css` beside the entry, or the
stylesheet of an earlier entry of the same graph whose CSS is identical. The
entry does not load it, so a consumer's bundler would never see the styles.
After each graph, the transpile phase gives each such entry a side-effect
import of its stylesheet, relative to the entry:

```js nocheck
export{o as Button};
import "./index.css";

//# debugId=…
```

The import goes after the last line of code and before the trailing `//#`
comments, so the `// @bun` pragma or a `#!` line stays first, no mapped line
moves and every source map stays valid. An import declaration is hoisted: the
stylesheet still loads before the module body runs. A stylesheet of the
output that the metafile neither assigns to an entry nor lists as an entry of
its own, a stylesheet the package exports, fails the transpile instead of
shipping CSS nothing loads, and so does any stylesheet of a graph for which
Bun wrote no metafile. Bun derives a CSS Module's class names from its path relative
to the project, so two builds of the same sources write the same bytes.

#### Node.js target

Bun runs the code it builds for itself, so a build for Node.js is only correct
when nothing it loads needs Bun. With `--target node`, the transpile phase
reads the module graph of the server graph, the dependencies included, and
fails with `typescript.bun_api_on_node` on every module that, outside a
`typeof Bun` guard:

- references the `Bun` global, or reads a member of `globalThis.Bun` without
  optional chaining, or
- imports `bun` or a `bun:` module, such as `bun:sqlite`, statically or
  through `import()` or `require()`.

Each diagnostic names the module, the positions of its `Bun` references, and
the shortest import chain from an entrypoint that reaches it. A module of the
project carries its file and position; a dependency is named in the message,
by its path from the project:

```text
../runtime/src/config/config-source.ts references the Bun global at 8:38, which Node.js
does not provide; reached by src/index.ts -> src/registry.ts -> ../runtime/src/index.ts
-> ../runtime/src/config/index.ts -> ../runtime/src/config/config-source.ts
```

A guard is a `typeof Bun` test that shows Bun present where the code runs:
`typeof Bun` compared with `'undefined'` (absent) or another type name
(present), its negation, and the `&&` and `||` of such tests. The operand of
`typeof` itself, the branch of an `if`, a conditional or a logical expression
that the test selects when Bun is present, and the statements after an
`if (typeof Bun === 'undefined')` whose branch leaves the block are guarded. A
reference in the branch where Bun is absent is not. `typeof Bun.serve` reads a member of Bun
and is not a guard. `globalThis.Bun?.` reads the global without needing it,
which is how `@putnami/utils` falls back from `Bun.escapeHTML`; a truthiness
test such as `if (globalThis.Bun)` is not read as a guard, so write
`typeof Bun !== 'undefined'`. A binding named `Bun` that the module declares, other than
an ambient `declare`, shadows the global.

The check reads every module the graph imports, whether or not the bundler
keeps its code, because an unbundled Node.js consumer loads each of them.
`import type` and type-only exports are not imports. A value import from `bun`
counts even when only its types are used: write it `import type`.

The graph comes from a `bun build --target node --metafile` into a temporary
directory, so it resolves the `node` export conditions, the tsconfig paths and
the workspace links exactly as the build does. A bare package that does not
resolve at build time, such as an optional peer that is not installed, stays
external and is not read: the consumer that installs it loads it. Each
JavaScript or TypeScript module is parsed with the `typescript` package the
project resolves; without one, the check fails and asks for `putnami install`.
Any other failure to read the graph, such as an unresolved relative import,
fails the build: the check never reports a graph it did not read as loadable.

The `@putnami/*` framework packages whose server exports load on Node.js, the
list a test computes with the same check:

<!-- node-loadable:start -->
- `@putnami/cli-protocol`
- `@putnami/codehost-protocol`
- `@putnami/ui`
<!-- node-loadable:end -->

Every other framework package reaches a Bun API from its server exports:
`@putnami/runtime` parses configuration with `Bun.YAML`, the server entry of
`@putnami/utils` reads and writes files with `Bun.file` and `Bun.write`, `@putnami/application`
imports `bun`, and `@putnami/spectest` imports `bun:test`. A node build that
imports one of them fails.

Output is written to `lib/` of the command output directory.

#### The Node runtime

A project whose workload runs on Node declares it in its `putnami.json`:

```json
{
  "options": { "@putnami/typescript": { "runtime": "node" } }
}
```

`runtime` is `bun` (the default) or `node`; any other value fails the job with
`typescript.invalid_runtime`. Bun still builds the project. On `node`:

- the transpile phase targets Node unless the command names `--target`, so
  the [Node.js target](#nodejs-target) check runs on every build, after
  `tsc` for a [library built with tsc](#a-library-built-with-tsc);
- the compile phase writes a Node bundle instead of Bun executables (see
  [Phase 4](#phase-4-compile));
- `serve`, `run` and `package --docker` start and ship that bundle with
  `node` (see [Serve](05-serve.md#on-the-node-runtime),
  [Run](06-run.md#on-the-node-runtime) and
  [Package](07-package.md#node-images)).

The `@putnami/nx` and `@putnami/turbo` import modes declare `node` for an
imported package whose `start` script runs `node`, or whose Nx `serve` target
runs `@nx/js:node`.

### A library built with tsc

A library whose `package.json` `build` script runs `tsc` alone keeps that
`tsc` and gains Putnami's cache: Putnami runs the script's command into the
`outDir` its `tsconfig` names, where the packages that depend on it resolve
its `main` and `exports`, instead of transpiling with Bun.

The `compiler` parameter chooses, in `options["@putnami/typescript"].compiler`
of the project's `putnami.json` or with `--compiler`:

| Value | Compiler |
|---|---|
| `auto` (default) | `tsc` when the `build` script runs `tsc` alone, Bun otherwise |
| `tsc` | `tsc`: the `build` script's command, or `tsc -p tsconfig.lib.json`, else `tsconfig.json`, when the project has no `build` script |
| `bun` | Bun's transpile and types steps, whatever the script runs |

A script runs `tsc` alone when it is `tsc`, `tsc -b` or `tsc --build` with
at most one config, or `tsc -p` or `tsc --project` with one config, plus at
most `--pretty` and `--verbose`, with no shell operator, environment
assignment or other argument. `tsc && cp README.md dist`, `tsc --watch` or a
bundler (`tsup`, `vite`, `webpack`, `rollup`, `esbuild`) is not: under `auto`
such a project compiles with Bun, and an explicit `tsc` fails naming the
script. Set the option in `options["@putnami/typescript"]`, not
`options["@putnami/typescript:build"]`: `test`, `serve`, `run` and `package`
read it too.

With `tsc`:

- The `tsc` and `tsc-auto` steps run `build-tsc` in place of `transpile` and
  `types`. `tsc-auto` is planned only for a project whose `package.json`
  contains `tsc`, so a Bun project keeps its plan.
- Bun runs the compiler of the workspace's `typescript` package, the first
  `node_modules/typescript/bin/tsc` from the project up to the workspace
  root, so no `node` is needed and nothing is downloaded. A missing one
  fails with `typescript-tsc-missing`.
- The build declares the `outDir`, and the `declarationDir` and
  `.tsbuildinfo` when they lie outside it (a config beside a `rootDir` of
  `src` writes `tsconfig.tsbuildinfo` next to itself), as its outputs. It
  empties them before `tsc` starts, a cache hit restores them in place, and
  every job of a project that depends on the library runs after it.
- `serve`, `run` and `package` plan the same steps, and the project's own
  `compile`, `serve` and `run` jobs run after them, so a package never loads
  a stale or missing `outDir`.
- On the `node` runtime, the build runs the node-target check after `tsc`,
  as after a Bun transpile: a module that needs a Bun API fails the build
  with `typescript.bun_api_on_node`.
- `tsc -b` on a config that declares `references` runs as `tsc -p` on that
  config. Putnami builds or restores each referenced project first, in
  dependency order; a restored file keeps the time it was stored, so `tsc -b`
  would find the reference older than its sources and rebuild it in another
  project's directory.
- The key reads the project's files Git does not ignore, the top-level JSON
  and `tsconfig` files of each project it depends on, such as a shared
  configuration package, the root `tsconfig` files and lockfiles, and each
  dependency's `tsc` key. `putnami test` plans the same step for each project
  it tests, so a run that tests a library and its dependent runs the
  dependent's tests after the library's `tsc`. A run that tests the dependent
  alone, such as when the library has no tests, reads the `outDir` an earlier
  build left: build first.
- The npm packager, `putnami package --npm`, refuses the project
  (`typescript-tsc-package-unsupported`): its compiled code is in its
  `outDir`, not in the output the packager packs.

The build refuses, before `tsc` runs, a config Putnami cannot own the emit
of. The two Git checks apply in a Git work tree, which the build's key needs
anyway:

| Code | Cause |
|---|---|
| `typescript-tsc-unsupported-script` | An explicit `tsc` with a `build` script that does not run `tsc` alone |
| `typescript-tsc-outdir` | No `outDir`, an `outFile`, `noEmit`, or an output outside the project or equal to it |
| `typescript-tsc-output-not-ignored` | An output that holds a file Git does not ignore: add it to `.gitignore`, or the emitted files key their own build |
| `typescript-tsc-tracked-output` | An output that holds a file Git tracks, which emptying it would delete |
| `typescript-tsc-config` | The config the command names does not exist |

The two Git checks read the project's candidate cut, the one its `git:` key
reads, from its job context through the `candidateFiles` runtime input, and
start no Git: an output that holds a path the index tracks is refused as
tracked, and one that holds an untracked path is refused as one Git does not
ignore. An output below a path the cut lists as one entry, a symbolic link,
a submodule or a nested repository, is refused the same way, and one below
any symbolic link, an ignored one included, fails as `typescript-tsc-outdir`,
since emptying it would delete, through the link, files Git tracks or files
outside the project.
An output the build has not created holds nothing, so an output Git
does not ignore is refused by the first build whose key holds the files tsc
emitted into it: a build can succeed in a fresh checkout, then fails from the
next build that reads the emitted files, in the same run or the next one, and
names a file. Adding a path under
the project to the index, or removing one, moves the key. A project inside a
repository nested in the workspace's, such as a submodule, and a CLI that
writes no cut, are checked with Git: the tracked files listed and one
`git check-ignore` for every output, which also tells a work tree from a
directory outside every repository.

### Phase 3: Types

Invokes `tsc` to type-check the project and, for every project but an application, to generate its TypeScript declaration files (`.d.ts` + `.d.ts.map`). Nothing imports an application, so a project of type `application`, declared in its `putnami.json` or under `putnami.type` in its `package.json`, is only type-checked: `tsc` runs with `--noEmit`, `types/` stays empty, and no error that only a declaration raises, such as TS2742 on an inferred type tsc cannot name, fails its build. A project with no type keeps its declarations, since it may be a library.

`tsc` starts through `bun x tsc`. On a host with a `node` on `PATH`, Bun runs `tsc` with that `node`, which type-checks faster and with less memory than Bun. On a host without one, Bun runs `tsc` itself. The build never needs Node.js, and Putnami never installs it.

When the project has a tsconfig (see the resolution below), `tsc` judges the code as that tsconfig says: its strictness, `lib`, `types`, module system and every other compiler option apply. The step adds only `--skipLibCheck true`, plain diagnostics, and the emit: `--declaration --emitDeclarationOnly --declarationMap --noEmit false`, rooted at the project, for a project that emits declarations, so a tsconfig written for a bundler that sets `noEmit` still gets them; `--noEmit` for an application, with `--declaration false --declarationMap false --emitDeclarationOnly false --composite false --declarationDir null`, and `--isolatedDeclarations false` when its tsconfig turns that option on, since `tsc` still reports declaration errors under `--noEmit` when a config it inherits, such as the extension's default, turns `declaration` on.

A project with no tsconfig gets the extension's defaults:
- `--strict true --target esnext --module esnext`
- `--moduleResolution bundler --jsx react-jsx`
- `--types bun --lib ESNext,DOM`

Every diagnostic `tsc` prints is reported, each with its whole message: the indented lines that explain it, such as why two types are incompatible, follow its first line, with their nesting.

Source files are discovered from `src/` and `bin/` directories (excluding `.d.ts` and test files).

**TSConfig resolution** (in order), for the types phase and the type-check:

1. `tsconfig.app.json` in project
2. `tsconfig.lib.json` in project
3. `tsconfig.json` in project
4. `tsconfig.json` in the project's parent directory

When the project has a tsconfig, tsc runs with a temporary config that extends it and includes only `src/`, `bin/` and `.gen/`, without test files; `putnami test` type-checks those (see [Test](./03-test.md#type-check)). It also includes the declaration files the `include` of that tsconfig names: a `.d.ts` entry, and the `.d.ts` files below a folder entry, even above the project, such as a `../../types` folder that adds a global to `Window`; a folder that holds the project adds nothing. The cache key reads the project's declaration files; one outside the project must be declared in `options["@putnami/typescript"].filePatterns` (see [Declared file inputs](../../../tooling/doc/01-workspace.md#declared-file-inputs)), the file itself or its folder followed by `/**`, or the step fails and prints the line to add. That config lives in the task's cache directory, never in the project, because a project directory can hold another task's declared output, such as a generated client's `src/`, which the client's own `client-generate` writes. It resolves as it would from the project directory: its paths are absolute, `${configDir}` in the extends chain means the project directory, and type roots are the chain's own or the `node_modules/@types` directories of the project and its ancestors. A `tsconfig.types.*.json` an earlier release left in the project is removed.

Output is written to `types/` of the command output directory.

### Phase 4: Compile

Compiles standalone executables with `bun-compile.ts`, the compile script of
`@putnami/application`, which `putnami-build` runs too. The script calls
`Bun.build` and writes the executable `bun build --compile --env=disable`
writes, with one plugin. `bun build` loads no plugin.

**React exports.** In a Bun bundle, an ES module reads a CommonJS module
through one getter per export, on every call: each JSX element is one. The
plugin gives each ES module that imports `react`, `react-dom` or
`react-router`, or a subpath of one, the exports as plain values, read once
when the module runs. `bun run` gives an ES module the same values, so the
executable reads what `bun run` reads:

- **Assigned later:** an export that the CommonJS module assigns after it ran
  is not seen. These modules assign their exports once.
- **`require()`:** a module that requires the specifier keeps the module itself.
- **`__esModule`:** a module that sets `__esModule` and its own `default`
  keeps Bun's import.
- **Other packages** keep Bun's getters.

On a table of 1000 rows, the plugin removes 4000 getter calls per render.

**Bytecode.** When the Bun that runs the compile is 1.4.5 or later, the
executable carries the bundle's precompiled bytecode (`--bytecode
--format=esm`), so it starts without parsing its bundle: on a 6.5 MB server
bundle, the time to the listening port drops from 143 ms to 58 ms, and the
executable grows by about 12 MB. Bun 1.4.5 writes bytecode that is
byte-identical across compiles of the same inputs, where Bun 1.4.0 does not; an
earlier Bun compiles without bytecode, so an image that content-addresses its
executable keeps its digest, unless the project turns `compileSplitting` on
(below). The phase reads the version from `bun --version`
before it compiles, and fails when it cannot read it.

**The start check.** Once the executable this machine runs is compiled from
the bundled serve entry, the phase starts it once, from an empty directory,
with `PUTNAMI_START_CHECK=1`: its start guard exits with status 0 once the
modules its start path imports have evaluated and the application's config
definitions are active, before it migrates or listens; pages, loaders and
actions load on their first request. An executable that exits with a failure
first fails the phase with its last 40 output lines, and names
`compileSplitting` when they read as a module evaluated out of order. An
executable this machine cannot run, and one still running after 30 seconds,
pass with a warning. Another target, and another entry, such as a tool's `bin`,
are not started. `compileStartCheck: false`, or `--compile-start-check=false`,
skips the check.

**Splitting, on request.** With a Bun older than 1.5.0, an executable can fail
at startup where `bun run` starts, with `undefined is not a constructor`, when
one module imports a package through a subpath, such as `zod/v4`, and a module
loaded through `import()` imports it through its root, such as `zod`: Bun's
bundle then evaluates the first module before the package. A project hit by it sets
`compileSplitting` in its `putnami.json`, and the compile splits the code as
`bun build --splitting` does; the executable stays one file, which embeds its
chunks:

```json
{
  "options": { "@putnami/typescript": { "compileSplitting": true } }
}
```

It is off by default: a split executable is not byte-identical across
compiles when a module loaded through `import()` imports CSS, so an image that
content-addresses it gets a new digest on each build. Without it, load such a
package on first use, with `import()` in the handler, rather than when the
module loads.

**Entrypoint resolution** (in order):

1. `bundled-serve` from generate result (when the build reported a capability manifest)
2. `./serve` export from `package.json`
3. `bin` field from `package.json`
4. `main` field from `package.json`

For an application built on `@putnami/application`, the build loads
`package.json#main`, calls `Application.build()` and records the capability
manifest, so its binary runs `.gen/src/serve.bundled.ts`. That file:

1. embeds the project's `conf/.env.yaml` and every `conf/.env.<env>.yaml`,
   except the machine-local overrides `conf/.env.local.yaml` and
   `conf/.env.prod.yaml` that a workspace's `.gitignore` ignores, and never a
   `conf/.secrets.*` file;
2. imports `package.json#main` (`src/main.ts` by default) first, so its static
   activation runs before any generated module reads config;
3. registers the generated server modules;
4. runs the project's serve entry, the file under `src/` the `./serve` export
   names, else `src/serve.ts`: the entry `putnami serve` runs. A project with
   neither gets `bootstrapServe(app)` on the `app` that `main` exports. A
   serve entry that starts no `Application` is logged as a warning.

So the binary, its image and `putnami serve` run one entry and read the same
base and environment files, `putnami.port` included, from any working
directory; a `PORT` variable, which an image sets, still outranks it. The
config `putnami serve` merges from dependencies into `.gen/conf` for the local
and test environments is not embedded, and on the Node runtime the bundle
reads no YAML config. Each embedded file ranks
just below its on-disk copy, so a `conf/` the binary finds in its project
still wins. The compile reads `NODE_ENV` and `APP_ENV` when the binary runs
(`--env=disable`): an image's `NODE_ENV=production` selects
`conf/.env.production.yaml` and runs the framework in production mode, with no
development error pages, no response validation and the disk-backed cache,
which falls back to memory when the working directory is not writable. The conf files are inputs of `build-generate`, so
an edit to one rebuilds the binary. Bun runs the compile with
`NODE_ENV=production` whatever the builder's environment, so JSX compiles to
`jsx` and `jsxs` from `react/jsx-runtime`, which every `NODE_ENV` provides,
while `process.env` reads stay run-time reads: a compile in development would
emit `jsxDEV` calls, which `react/jsx-dev-runtime` does not provide under
`NODE_ENV=production`.

**Targets.** `putnami build --compile` compiles one executable, for the
machine that runs the build: `<name>-<os>-<arch>`, such as
`serve.bundled-linux-x64` on a Linux x64 host, the file `putnami-build` of
`@putnami/application` writes for the same machine. The task's cache key holds
the host platform (the `hostPlatform` runtime input), so an executable compiled
on one platform never answers a build on another. On a musl host, such as
Alpine, name the musl target: `--compile-target bun-linux-x64-musl`.

`--compile-target <target>` compiles one other target, and
`--compile-target all` the distribution matrix:

| Target | Output |
|--------|--------|
| `bun-linux-x64` | `<name>-linux-x64` |
| `bun-linux-arm64` | `<name>-linux-arm64` |
| `bun-darwin-x64` | `<name>-darwin-x64` |
| `bun-darwin-arm64` | `<name>-darwin-arm64` |

Windows support is suspended, so the matrix leaves Windows out:
`--compile-target bun-windows-x64` still builds `<name>-windows-x64.exe`.

The matrix is **not** what a channel-bound compile produces: under
`package --docker` this phase compiles exactly the image's target (see
[Package](./07-package.md#platform-mapping)), because an image carries one
executable. The `package` pipeline binds `docker` on its compile step, so a
project that declares the channel in `publish` alone compiles the image's
target too. `compile-target`, `docker`, `platform`, `compile-splitting` and
`compile-start-check` are plan-time parameters of the phase's cache key, and the host is in it too, so an image or an explicit
target compiled on another platform is compiled again.

Output is written to `compile/` of the command output directory. For a web
application `web` that `putnami init` created at `web/`, from the workspace
root, on a Linux x64 host:

```bash
putnami build --projects web --types --compile
cd web   # the project's directory
NODE_ENV=production PORT=8080 ../.putnami/out/web/~build/compile/serve.bundled-linux-x64
```

A web application serves its client files from the copy the compile writes
beside the executable, `compile/.gen/public`, wherever it starts. The Node
bundle below has no such copy: it serves `.gen/public` under the directory it
starts from.

On the [Node runtime](#the-node-runtime), the phase writes a Node bundle in
place of the executables: `bun build --target node --format esm` of the same
entrypoint, with the project's own modules and the workspace projects it
imports bundled, every installed package that the project or one of those
workspace projects depends on left as an import, and
a linked source map (`--sourcemap=linked`, which `node --enable-source-maps`
reads). `compile/` then holds the bundle under the entrypoint's path
with a `.js` extension, a `package.json` that makes its `.js` files ES modules,
and `putnami-node.json`, which names the module node starts.

Bun runs from a temporary directory under `compile/`, not from the
project. Bun writes each executable to a temporary file in its working
directory before it renames the file, so the project source tree never holds
that file. The entrypoint still resolves against the project. `Bun.build`
does not read a `bunfig.toml`, so the compile script reads the project's and
applies its build keys as `bun build --config` does: `define`, `loader`,
`external`, `jsx`, `jsxImportSource`, `jsxFactory`, `jsxFragment` and
`macros = false`. It refuses a table of macros, `[bundle] entryPoints` and
`[bundle] packages`, which it cannot apply.

### Phase 5: Infra (workloads only)

Emits the workload's deployability manifest at `<project>/.gen/requirements.json`:

1. Merges the committed `infra/requirements.json` of every project in the
   workload's dependency closure (the closure arrives on the job context).
2. Applies `<workload>/infra/overrides.json`.
3. Resolves the runtime block — an authored `<workload>/infra/runtime.json` wins
   and the run removes its stale defaults sidecar; otherwise framework defaults
   are synthesized into `<workload>/.gen/infra/runtime.json`.
4. Turns HTTP/2 **off** in that block unless the block states it: the
   synthesized defaults, and an authored `infra/runtime.json` that says nothing
   about `protocols.http2`, get `"http2": false`, stated explicitly because the
   deploy target may default a service to HTTP/2. An authored
   `infra/runtime.json` that states `protocols.http2` keeps its value (see
   [Turning HTTP/2 on](#turning-http2-on)). This is the TypeScript extension's
   own statement since an earlier migration; the CLI used to infer it from a
   project's tags.
5. Writes the manifest atomically.

Findings (a malformed contribution, a merge conflict, an unused override) are
reported as task warnings and never fail the build. A failed write or removal
fails it. The phase is not planned for a library, unless the library holds a `.gen/requirements.json` or a
`.gen/infra/runtime.json` an earlier workload build left, which its run clears.
Generate stays planned for every project: it stamps the sources' content hash
into `.gen/version.json`, which `getBuildInfo()` reads, and its result feeds
`transpile`, `types` and `compile`.

The phase is cached. Its key holds every file it reads: the committed
`infra/requirements.json` of every project in the closure, with that project's
path, and the workload's `infra/runtime.json` and `infra/overrides.json`. A
change to a dependency's requirements, or a project that joins or leaves the
closure, moves the key. The key also moves with the project type and with the
extension's code, which holds the runtime defaults and the HTTP/2 rule. No
commit, ref or checkout path reaches the key. Both files declare `emptied`:
the engine removes them before the phase executes and on a cache hit of an
entry that records them absent. A library and a workload that declares nothing
report a skip, which is cached as the manifest's absence, so an unchanged
library runs no aggregation on the next build and a hit never leaves a
manifest an earlier run wrote. A cache hit restores `.gen/requirements.json`
and, without an authored runtime, `.gen/infra/runtime.json`, and removes
whichever the entry records absent. A cache hit does not repeat the findings.

The `package` command's `deployment` step writes the same aggregate, under the
same HTTP/2 hook, as the workload's deployment declaration (see
[Package → Deployment Channel](./07-package.md#deployment-channel)).

### Turning HTTP/2 on

A TypeScript server accepts cleartext HTTP/2 with prior knowledge on the same
port as HTTP/1.1, and serves Connect client and bidirectional streams only over
HTTP/2. Deployment still defaults to HTTP/1.1 between the deploy target and the
container. A workload turns HTTP/2 on in its own `infra/runtime.json`.

An authored `infra/runtime.json` replaces the framework runtime defaults
entirely; nothing merges it with them. A workload that has none starts from the
generated `.gen/infra/runtime.json`: copy it to `infra/runtime.json` and set
`protocols.http2` to `true`, so the scaling ceiling and the ingress visibility
stay stated:

```json
{
  "ingress": { "public": false },
  "scaling": { "max": 1, "concurrency": 500 },
  "protocols": { "http2": true }
}
```

The value reaches `.gen/requirements.json` and the deployment declaration as
written; `"http2": false` is kept the same way.

The server must accept HTTP/2: the workload runs an `@putnami/application`
release whose `http()` accepts cleartext HTTP/2, and does not
call `http({ http2: false })`. Otherwise the deploy target sends HTTP/2 with
prior knowledge to a server that speaks HTTP/1.1 only, and every request fails.

With HTTP/2 on, Connect client and bidirectional streams reach the workload
from callers that open Connect over HTTP/2, such as `ConnectTransport.duplex()`
or a Go Connect client.

Bun does not carry WebSockets over HTTP/2. If the deploy target's ingress sends
every request to the container over HTTP/2 once `http2` is on, a workload that
opts in can lose its WebSocket transport. Generated TypeScript clients carry
client and bidirectional streams over WebSocket with no Connect fallback, so
those streams then fail too.

The default stays off until a deployment test shows the WebSocket transport
survives.
To run that test:

1. Take a sample workload that serves a unary RPC, a bidirectional Connect
   stream and a WebSocket stream, such as
   `typescript/samples/10-service-to-service`, which has no
   `infra/runtime.json`. Build it once, copy its `.gen/infra/runtime.json` to
   `infra/runtime.json`, then set `"ingress": {"public": true}` (or the access
   the test needs) and `"protocols": {"http2": true}`.
2. Build it again and check that the runtime block of `.gen/requirements.json`
   is the whole authored block, with `ingress`, `scaling` and
   `"protocols": {"http2": true}`, then deploy it to a non-production
   environment.
3. Through the public ingress, call the unary RPC, open the bidirectional
   Connect stream and exchange a few messages, and open the WebSocket stream
   and exchange a few messages.
4. Record each of the three results with the deploy target and the Bun
   version. If all three work, the default can turn on; if the WebSocket
   stream fails, it stays off.

## Environment

The extension's manifest catalogs every environment variable its tools read,
and a cached task receives only those its catalog lets through, so no output
depends on a value its key does not read.

A setting that changes what a tool produces is written in the workspace
configuration, and the key of every task that runs the tool reads it:

```json
{
  "options": {
    "@putnami/typescript": {
      "environment": {
        "ESLINT_USE_FLAT_CONFIG": "true"
      }
    }
  }
}
```

`options["@putnami/typescript"].environment` holds `ESLINT_USE_FLAT_CONFIG`,
which the ESLint tasks read, and `BABEL_ENV`, which the test run reads. A
different value of one of them in your shell stops the run with a diagnostic
that names the line to write; an equal value passes. Package manager layout
settings live in `.yarnrc.yml` and `.npmrc` (see
[Workspace Install](./08-workspace-install.md#package-manager-settings)).

`NODE_OPTIONS`, `BUN_OPTIONS`, `NODE_PATH` and `BUN_INSTALL` are machine
values, set per machine: they reach the tasks, their digest is in the key of
every cached task of the extension, and they never stop a run. The project's
own `bunfig.toml` and the `.env`, `.env.local`, `.env.test`, `.env.development`
and `.env.production` files Bun loads from the project directory are inputs of
every task that starts Bun or Node, ignored ones included. `NODE_ENV`,
`APP_ENV`, `ENV`, `K_SERVICE`, `CONFIG_DATA` and `CI` never reach a cached
task.

## Output Layout

Every step of one command shares a single output directory,
`.putnami/out/<project path>/~<command>/` at the workspace root, and each step
owns an exact subpath of it. `<project path>` is the project's directory
relative to the root, such as `apps/web`, not its name:

```text
.putnami/out/<project path>/~build/
├── lib/                    # Transpiled JavaScript — owned by the transpile step
│   ├── *.js
│   ├── *.js.map
│   └── ...
├── types/                  # TypeScript declarations — owned by the types step
│   ├── *.d.ts
│   ├── *.d.ts.map
│   └── ...
└── compile/                # Standalone executables — owned by the compile step
    └── serve.bundled-linux-x64   # the host's; --compile-target all writes four
```

## Declared Outputs

The manifest states each task's filesystem footprint (the v3 task contract), so
the cache captures a declaration instead of guessing from a directory snapshot.
Every output has exactly one owning task:

| Task | Owns | Root |
|------|------|------|
| `build-generate` | `.gen/` minus `.gen/deployment.json`, `.gen/requirements.json`, `.gen/infra/runtime.json`, `.gen/layers/` and `.gen/site-content/`, `schema/capabilities.json`, `schema/openapi.json` (with `drift: "fail"`: a committed spec that differs from the one `openapi()` regenerates fails the task with `generated-output-drift` — commit the regenerated spec), `schema/http-routes.json` (with `drift: "fail"`: a committed route inventory that differs from the one the hooks regenerate fails the task with `generated-output-drift` — commit the regenerated inventory; see [committed route inventory](#committed-route-inventory)) | project dir |
| `build-transpile` | `lib/` | per-command output dir |
| `build-types` | `types/` | per-command output dir |
| `build-compile` | `compile/` | per-command output dir |
| `build-tsc` | The `outDir` of the compiled config, and its `declarationDir` and `.tsbuildinfo` outside it, through the `outDir`, `declarationDir` and `buildInfo` ports; the projects that depend on it read the `outDir` and `declarationDir` | project dir |
| `test-run` | `lcov.info`, `results.junit.xml` | per-command output dir |
| `package-npm` | `npm/` | per-command output dir |
| `package-docker` | `docker/` | per-command output dir |
| `build-infra` | `.gen/requirements.json`, `.gen/infra/runtime.json` (both emptied: a run that writes none is cached as their absence) | project dir |
| `package-deployment` | `.gen/deployment.json` (emptied: a run that writes none is cached as its absence) | project dir |
| `config-extract-exec` | `schema/config.json`, `schema/config.jsonschema.json` | project dir |

Each declared output above may legitimately be absent after a successful run — a project with no entrypoint
transpiles to nothing, coverage is only instrumented under `--enforce-coverage`,
a project with no config blocks emits no schema, a project whose hooks complete
without a route fragment commits no route inventory, and a workload that authors
`infra/runtime.json` gets no runtime defaults file.

`build-generate` is the single producer of `<project>/.gen` — anything else
that writes inside `.gen` (such as the `config-extract` fallback location)
writes into generate-owned territory rather than claiming a slice of it. The
exceptions are the files later steps write after generate's snapshot:
`build-generate` cedes `.gen/deployment.json` to `package-deployment` (see
[Package → Deployment Channel](./07-package.md#deployment-channel)), and
`.gen/requirements.json` and `.gen/infra/runtime.json` to `build-infra`. It
also cedes `.gen/layers/` to `cloud-image-layers` and `.gen/site-content/` to
`cloud-site-content-generate`, both of `@putnami/cloud`, which declare them. `build-generate` still deletes `.gen/infra/` fragments at the start of every
run, the runtime defaults file with them, and `build-infra` writes it again
after generate.

Every packaging task declares everything it writes, including the channel record
it leaves inside its own output directory, which is what keeps `package` under
ordinary declared capture.

## API Reference

### Flags

#### Phase Control

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--transpile` | `boolean` | `false` | Run only the transpile phase |
| `--types` | `boolean` | `false` | Run only the types phase |
| `--compile` | `boolean` | `false` | Run only the compile phase |

When no phase flag is set, generate + transpile + types run by default. Setting any phase flag switches to selective mode.

#### Compiler

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--compiler` | `string` | `auto` | `auto`, `bun` or `tsc`; `test` and `package` take it too (see [A library built with tsc](#a-library-built-with-tsc)) |

#### Transpile Options

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--target` | `string` | the runtime | Build target platform: `bun`, `node`, or `browser`. Without it, the project's [runtime](#the-node-runtime): `bun` unless it declares `node`. A `node` build fails when its graph reaches a Bun API (see [Node.js target](#nodejs-target)) |
| `--bundle` | `string` | `none` | Bundle mode. `none`: externalize deps. `bundled`: inline everything. `local`: externalize only non-workspace deps |
| `--sourcemap` | `string` | `external` | Sourcemap generation: `external` (separate `.map` files), `inline` (embedded), or `none` |
| `--minify` | `boolean` | `true` | Minify output JavaScript |
| `--splitting` | `boolean` | `true` | Enable code splitting (produces ESM with shared chunks) |

#### Compile Options

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--compile-target` | `string` | the host's | Build for another platform (e.g., `bun-linux-x64`), or `all` for the four-target distribution matrix |
| `--compile-splitting` | `boolean` | `false` | Split the executable's code, also `options["@putnami/typescript"].compileSplitting` (see [Phase 4](#phase-4-compile)) |
| `--compile-start-check` | `boolean` | `true` | Start the executable once after it compiles, also `options["@putnami/typescript"].compileStartCheck` (see [Phase 4](#phase-4-compile)) |

#### Output Controls

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--clear` | `boolean` | `false` | Clear `.gen/` directory before generating |

## Boundaries

- **Scope**: Compiling TypeScript projects into distributable JavaScript, type declarations, and standalone executables
- **Out of scope**: Publishing (see [Package](./07-package.md)), running tests (see [Test](./03-test.md)), code quality (see [Lint](./04-lint.md))
- **Dependencies**: Requires Bun runtime. Uses `tsc` from `node_modules` for type generation, and to compile a library built with `tsc`.
- **Extension points**: Pre-build hooks allow dependencies to inject generated code and register exports. Configure via `putnami.extension.json` `hooks.preBuild`.
