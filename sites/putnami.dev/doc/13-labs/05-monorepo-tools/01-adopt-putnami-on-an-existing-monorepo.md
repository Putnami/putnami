# Adopt Putnami on an existing monorepo

You will put Putnami's runner, impact selection and verdict on a repository
that a monorepo tool already describes, without rewriting its build. One
command reads the tool's packages and their dependencies and turns each
package into a Putnami project; `putnami lint,test,build --impacted` then runs
what a change affects.

Putnami adopts a tool in one of two modes:

- **Delegate**: a build system with its own hermetic cache keeps it. Putnami
  runs the tool on each affected package and reads its reports, and caches
  nothing for those tasks.
- **Import**: Putnami's runner and cache take over each task a Putnami
  extension runs with the same tool, and every other task keeps running
  through the tool.

In both modes a task keeps the build order its tool declared. With Rush,
Turborepo and moon, the sync writes that order in each project's
`putnami.json`, under `commands.<task>.dependsOn`: a delegated `rush test
--only` waits for `rush build --to`, and a task that moved waits for the
builds the tool ran before it, such as Turborepo's `dependsOn: ["^build"]` or
a moon task's `deps`, even when those builds stay on the tool.

An import never changes the tool that checks the code, whatever the monorepo
tool:

- A project whose language has a Putnami extension moves to that extension.
  A project in any other language stays on the tool.
- A `build`, `test` or `lint` target moves to Putnami only when the extension
  runs the same tool as the target. For TypeScript, that is a script that
  runs `bun build` or `tsc` alone, `bun test`, Vitest or Jest, Biome or a bare
  `eslint`, with no other command chained to it. A Vitest or Jest suite keeps
  its runner and configuration, and an ESLint lint its configuration; a test
  script whose arguments pick another configuration or a subset of the suite
  stays on the tool, since the extension would drop them.
- Every other target, such as a webpack build, a Mocha test or an ESLint with
  arguments, keeps running as the repository defines it, through the tool.
  The sync lists it as not mapped, with its reason, and rewrites no script.
- A target that moves does what it did. A test moves with `types: false` in
  `options["@putnami/typescript:test"]`, since its script type-checked
  nothing. A lint whose script passes no write flag moves with `fix: false`
  in `options["@putnami/typescript:lint"]`: it checks and rewrites no file,
  and when it runs Biome in a repository with no Biome configuration, the
  sync writes a root `biome.json` that sets nothing, so the lint keeps
  Biome's defaults. A `bun build` moves only when Putnami's Bun build writes the
  entries `package.json` names: entries under `src/`, or a `main` the import
  rewrites as described below. A published package, or one whose `exports`
  name a build output, keeps its build on the tool.
- `putnami lint --impacted` lints the projects a change touches, not their
  dependents: the TypeScript lint reads only the project's own files. The
  sync says so when a lint moves.
- Putnami installs the dependencies with the repository's package manager and
  its lockfile.
- An imported TypeScript project whose build moves to the Bun build, and that
  the repository does not publish, gains `"exports": { ".": "./src/index.ts" }`
  when its `main` names a build output, since that build writes nothing in the
  project. A project with no `tsconfig*.json` gets a `tsconfig.json` that
  extends the root's. The sync lists each file it rewrites.
- `putnami validate` fails with `<tool>.sync_stale` in both modes when a
  `putnami.json` no longer matches the tool's graph or the scripts.
- A `putnami.json` the sync writes passes the repository's formatter: a new
  file is indented as the `package.json` beside it and writes a short array on
  one line, as Biome and Prettier do. Once the formatter has rewritten the
  file, the sync keeps that layout: a new dependency changes one line, and a
  sync with nothing to change writes nothing.

Each tool's section below gives how a kept target runs.

| Tool | Mode | Command |
|---|---|---|
| Pants | Delegate | `putnami init --from pants` |
| Bazel | Delegate | `putnami init --from bazel` |
| Nx | Import or delegate, asked | `putnami init --from nx` |
| moon | Import or delegate, asked | `putnami init --from moon` |
| Turborepo | Import or delegate, asked | `putnami init --from turbo` |
| Rush | Import or delegate, asked | `putnami init --from rush` |

## Pants

Pants keeps its cache and its remote execution: each Putnami task runs
`pants` on one package directory.

### Before you start

- `@putnami/pants` is not published yet: until its first release,
  `putnami init --from pants` stops at the extension install.
- Pants is on `PATH`, at the version `pants.toml` states in
  `GLOBAL.pants_version`.
- `pants.toml` lies at the root of the repository, which becomes the
  workspace root.

### Turn the repository into a workspace

At the repository root:

```bash
putnami init --from pants
```

`init` declares `@putnami/pants`, installs it, and synchronizes the projects.
The sync runs `pants list ::`, then `pants peek` on the listed targets, 1000 at
a time, and writes, in each package's `putnami.json`, the extension and the
packages it depends on:

```json
{
  "$schema": "https://putnami.dev/schemas/putnami-project.json",
  "extensions": ["@putnami/pants"],
  "dependencies": ["/3rdparty/python", "/src/python/pricing"]
}
```

A package is a directory whose `BUILD` file declares a first-party target.
`3rdparty/python`, which only declares requirements, joins the workspace as a
bare member that runs nothing; each package that uses its requirements depends
on it. A package with no test target also gets
`"disable": { "jobs": ["test"] }`. Commit the files: they are the package
graph Putnami selects on. Run `putnami projects sync` again after a change to
the dependencies between packages.

In a CI without Pants on the machine that syncs, write the export first and
the sync reads it instead:

```bash
pants peek :: > pants-graph.json
putnami projects sync
```

### Run what a change affects

```bash
putnami test --impacted
```

After a change to `src/python/pricing`, Putnami runs `pricing` and the
packages that depend on it, `api` here, each with one command at the root:

```text
pants --test-report --test-use-coverage --coverage-py-report=["xml"] test src/python/pricing:
pants --test-report --test-use-coverage --coverage-py-report=["xml"] test src/python/api:
```

A change to `api` alone runs `api` alone: Putnami never runs Pants on the
packages a changed package depends on.

Each task reads the JUnit reports under `dist/test/reports/` and the coverage
report `dist/coverage/python/coverage.xml` into its test and coverage summary,
and its result records `delegatedTo: pants`. `putnami lint` runs `pants lint`
and `putnami build` runs `pants package` the same way. Putnami stores no cache
entry for them: a package Pants has cached returns as fast as Pants does.

A change to third-party requirements or to a resolve lockfile runs the
packages that depend on them, wherever those files lie.

An `import` can change the edges with no change to a `BUILD` file, because
Pants infers them. `putnami validate` fails with `pants.sync_stale` when the
edges no longer match Pants: run `putnami projects sync` and commit the result.

### When the repository is not Python

The shipped test command reads Python coverage. Without the Python backend,
override the test task and its reports in each package's `putnami.json`:

```json
{
  "options": {
    "@putnami/pants": {
      "tasks": {
        "test": {
          "steps": [["pants", "--test-report", "test", "{component}:"]],
          "reports": { "junit": ["{root}/dist/test/reports/*.xml"], "coverage": [] }
        }
      }
    }
  }
}
```

## Bazel

Bazel keeps its cache and its remote execution: each Putnami task runs
`bazel` on one package.

### Before you start

- `@putnami/bazel` is not published yet: until its first release,
  `putnami init --from bazel` stops at the extension install.
- Bazel is on `PATH`, at the version `.bazelversion` states. Without
  `.bazelversion`, each task warns that the version is not pinned.
- `MODULE.bazel`, `WORKSPACE` or `WORKSPACE.bazel` lies at the root of the
  repository, which becomes the workspace root.

### Turn the repository into a workspace

At the repository root:

```bash
putnami init --from bazel
```

`init` declares `@putnami/bazel`, installs it, and synchronizes the projects.
The sync runs `bazel query //...` and writes, in each package's
`putnami.json`, the extension and the packages it depends on:

```json
{
  "$schema": "https://putnami.dev/schemas/putnami-project.json",
  "extensions": ["@putnami/bazel"],
  "dependencies": ["/pricing"]
}
```

A package is a directory whose `BUILD` or `BUILD.bazel` file declares a rule
the query lists. Any other directory with a `BUILD` file, the root included,
joins the workspace as a bare member that runs nothing. A package with no
test rule also gets `"disable": { "jobs": ["test"] }`. Add `/bazel-*` to
`.gitignore`, then commit the files: they are the package graph Putnami
selects on. Run `putnami projects sync` again after a
change to the dependencies between packages.

In a CI without Bazel on the machine that syncs, write the export first and
the sync reads it instead:

```bash
bazel query 'deps(//...)' --output=streamed_jsonproto > bazel-graph.json
putnami projects sync
```

Do not commit `bazel-graph.json`: while it lies at the root, the sync and
`putnami validate` read it and never ask Bazel, so a stale file hides a new
edge. Write it in the same CI job, before the sync and the gate.

### Run what a change affects

```bash
putnami test --impacted
```

After a change to `pricing`, Putnami runs `pricing` and the packages that
depend on it, `api` here, each with one command at the root:

```text
bazel test --instrumentation_filter=^// --build_event_json_file=<output>/build-events.json //pricing:all
bazel test --instrumentation_filter=^// --build_event_json_file=<output>/build-events.json //api:all
```

A change to `api` alone runs `api` alone: Putnami never runs Bazel on the
packages a changed package depends on. A change to `MODULE.bazel`, its
lockfile, `.bazelrc` or `.bazelversion` runs every package.

Each task copies the `test.xml` and `coverage.dat` of each test run the
build-event file lists into its own output, and reads them into its test and
coverage summary. It never removes a Bazel output, so a test Bazel has cached
returns as fast as Bazel does. Its result records `delegatedTo: bazel`, and
Putnami stores no cache entry for it. `putnami build` runs `bazel build` the
same way. Every command passes the same `--instrumentation_filter`, so Bazel
keeps its analysis cache from one command to the next. Bazel declares no lint
convention, so a Bazel package has no lint task.

`putnami validate` fails with `bazel.sync_stale` when the edges no longer
match Bazel: run `putnami projects sync` and commit the result.

## Nx

Nx adopts in the mode you pick. In a terminal, `putnami init --from nx` asks,
with **Import** preselected; in CI or from an agent it imports unless you pass
`--mode delegate`.

- **Import**: a TypeScript project's `build`, `test` and `lint` whose script
  runs only `bun build`, `bun test`, `vitest`, `jest` or Biome, a lint that
  runs a bare `eslint` or `eslint .`, a test target of the `@nx/vite:test` or
  `@nx/jest:jest` executor, and an `@nx/eslint:lint` target with no option but
  `lintFilePatterns` of the project root, run as `@putnami/typescript` tasks,
  under Putnami's runner and cache. A Vitest or Jest test keeps its runner and
  its configuration, and an ESLint lint target writes
  `options["@putnami/typescript"].lint.linter: "eslint"`, so the project keeps
  its ESLint configuration. So does a `build` whose script runs `tsc` alone:
  Putnami compiles it with that `tsc`, into its `outDir`, and an `@nx/js:tsc`
  build whose options repeat its `tsconfig` (`outputPath` its `outDir`,
  `rootDir` its `rootDir`, no `assets`, `generatePackageJson` `false`). Every
  other target, another `@nx/js:tsc` or an `@nx/webpack:webpack` build, an
  ESLint with `--max-warnings` or a lint chained with `prettier` for example,
  keeps running through Nx, listed with its reason, so no target changes the
  tool that checks it. Move such ESLint arguments to the ESLint configuration,
  then rerun `putnami projects sync`. An ESLint `--flag` cannot move: ESLint
  reads it from its command line or the `ESLINT_FLAGS` environment variable
  only, and the sync says so.
- **Delegate**: you keep Nx and its cache, local or Nx Cloud. Each task runs
  `nx run <project>:<target>` on one affected project, and Putnami caches
  nothing for it.

### Before you start

- `@putnami/nx` is not published yet: until its first release,
  `putnami init --from nx` stops at the extension install.
- `nx.json` lies at the root of the repository, which becomes the workspace
  root, and Nx is installed in `node_modules`: each task runs
  `npx --no nx`, which never downloads one.
- In import mode, the package manager the repository declares, in the
  `packageManager` field of the root `package.json` or by its root lockfile,
  is on `PATH`: npm, or pnpm or Yarn through Corepack or a global install.
  Putnami installs with it and keeps its lockfile; Bun runs the tasks Putnami
  takes over.

### Turn the repository into a workspace

At the repository root:

```bash
putnami init --from nx --mode delegate
```

`init` declares `@putnami/nx`, records the mode in `putnami.workspace.json`,
installs the extension and synchronizes the projects. In import mode, the
sync declares `@putnami/typescript` only when a target moves to it, and
`init` then installs it; when no target moves, `init` installs nothing more,
leaves the lockfile as it was, and says that `--mode delegate` gives the
same result. The sync reads `graph.json` when the root holds
one (`nx graph --file=graph.json`), else `nx.json`, each `project.json` and
each workspace `package.json`, and writes in each project's `putnami.json`
the extension, the projects it depends on, and the jobs it disables:

```json
{
  "$schema": "https://putnami.dev/schemas/putnami-project.json",
  "extensions": ["@putnami/nx"],
  "dependencies": ["/packages/pricing"],
  "disable": { "jobs": ["lint"] }
}
```

A project with no `lint` target has `lint` disabled. In import mode a
TypeScript project's `extensions` also names `@putnami/typescript`, and its
`disable.jobs` names the extension that does not run each target:
`@putnami/nx:test` when a `bun test`, `vitest` or `jest` test moves to
`@putnami/typescript`, `@putnami/typescript:build` when a
`@nx/webpack:webpack` build keeps running through Nx. A Vitest or Jest test
also records its runner in `options["@putnami/typescript:test"].runner`. The
sync owns these entries. The output lists each target Putnami does not run
itself, such as `serve`, `e2e` or a `mocha` test, with the reason.

A repository that names its targets by variant, such as `test:lib` and
`test:eslint`, has no `test` and no `lint` target, so both tasks are
disabled. Map each name to `build`, `test` or `lint` in
`options["@putnami/nx"].targets` of `putnami.workspace.json`, then run
`putnami projects sync`: the task runs the mapped targets through `nx run`
on each project that has them, in both modes
([Map a named target to a task](/docs/labs/monorepo-tools/nx#map-a-named-target-to-a-task)).

```json
{
  "options": {
    "@putnami/nx": {
      "targets": { "test:lib": "test", "test:eslint": "lint" }
    }
  }
}
```

A Node service keeps running on Node. In import mode, a TypeScript project
whose `start` script runs `node`, or whose `serve` target runs the
`@nx/js:node` executor, gets `"runtime": "node"` under
`options["@putnami/typescript"]`: `putnami serve` and `putnami run` start it
with `node --enable-source-maps` on a Node bundle Bun builds, and
`putnami package . --docker` ships that bundle and its production dependencies
on a distroless Node image of the major `engines.node`, `.nvmrc` or
`.node-version` declares.

In import mode, `@putnami/typescript`'s workspace install keeps the
repository's package manager: it lists the projects where that manager reads
its members, `pnpm-workspace.yaml` for pnpm and the root `package.json`
`workspaces` otherwise, and runs that manager's install, which keeps
`pnpm-lock.yaml`, `yarn.lock` or `package-lock.json` as the repository's lock.
It writes no `bun.lock`. The member list becomes the exact project paths, so
every workspace package of the repository is a Putnami project.

### Switch mode, or see what a sync would change

Rerun `init` in the workspace. It shows the diff of each `putnami.json` and
the mode change, and writes nothing:

```bash
putnami init --from nx --mode import
```

`--apply` records the mode, installs `@putnami/typescript` when import needs
it, and synchronizes:

```bash
putnami init --from nx --mode import --apply
```

Back to delegate mode with no import list, `--apply` also removes from the
workspace each extension the import's sync declared, `@putnami/typescript` here,
once no `putnami.json` names it. The same holds for every tool, moon's
language extensions included.

### Move one project at a time

A large repository can stay in delegate mode and import its TypeScript
projects one at a time. First make the project's scripts run what
`@putnami/typescript` runs, `bun build` and `bun test` for example, then add
it to the import list:

```bash
putnami init --from nx --import /packages/pricing
```

`init` prints the entry it adds to `options["@putnami/nx"].import` and shows
the diff of each `putnami.json`, and of the workspace config when the sync
declares `@putnami/typescript` for a target that moves, writing nothing. `--apply` records the list and synchronizes:

```bash
putnami init --from nx --import /packages/pricing --apply
```

```json
{
  "options": {
    "@putnami/nx": { "mode": "delegate", "import": ["/packages/pricing"] }
  }
}
```

`pricing` now runs on `@putnami/typescript` with Putnami's cache, as import
mode runs it; `api` still runs `nx run`, and its results record
`delegatedTo: nx`. An entry is a project path or a glob, such as
`/packages/*`, matched within each path segment. `init` only adds entries:
to move a project back to Nx, remove its entry from the list and run
`putnami projects sync`. An entry that selects no project is reported as
`nx.import_unmatched`, and `putnami validate` fails with `nx.sync_stale`
until the `putnami.json` files match the list.

### Run what a change affects

```bash
putnami test --impacted
```

In delegate mode, after a change to `packages/pricing`, Putnami runs
`pricing` and the projects that depend on it, `api` here, at the root:

```text
npx --no nx run @demo/pricing:test --outputStyle=static
npx --no nx run @demo/api:test --outputStyle=static
```

Nx's `dependsOn` runs the upstream targets, and Nx's cache answers them. A
change to `api` alone runs `api` alone. The test task reads the JUnit and
Cobertura or LCOV files the project's jest or vitest configuration names,
`jest-junit`'s `outputDirectory` and `coverageDirectory` for example; without
them its result is the exit code alone. Each result records `delegatedTo: nx`.

Nx infers edges from imports, so `putnami validate` fails with
`nx.sync_stale` when a project's `putnami.json` no longer matches Nx's graph:
run `putnami projects sync` and commit the result.

## moon

moon offers both modes. Delegate keeps moon and its cache, local and remote:
each Putnami task runs `moon run` on one project. Import moves each project
whose language has a Putnami extension (TypeScript, Go, Python, PHP, Ruby or
Rust) to that extension, under Putnami's cache, for each task that extension
runs with the same tool. Every other task, and every project in another
language, keeps running through moon, so no Putnami cache sits over moon's.

### Before you start

- `@putnami/moon` is not published yet: until its first release,
  `putnami init --from moon` stops at the extension install.
- `.moon/workspace.yml` lies at the root of the repository, which becomes the
  workspace root.
- In delegate mode, moon is on `PATH`, at the version `.prototools` pins.
  Without a pin, each task warns that the version is not pinned.
- In import mode, the package manager the repository declares, in the
  `packageManager` field of the root `package.json` or by its root lockfile,
  is on `PATH`: npm, or pnpm or Yarn through Corepack or a global install.
  Putnami installs with it and keeps its lockfile; Bun runs the tasks Putnami
  takes over.

### Turn the repository into a workspace

At the repository root:

```bash
putnami init --from moon --mode delegate
```

`init` declares `@putnami/moon` with the mode under
`options["@putnami/moon"].mode`, installs it, and synchronizes the projects.
The sync reads `moon-graph.json` at the root when the CI wrote it, else
`.moon/workspace.yml` and each `moon.yml`, with the tasks each project
inherits from `.moon/tasks.yml` and `.moon/tasks/*.yml`. It writes, in each
project's `putnami.json`, the tag `moon`, the extension, and the projects it
depends on:

```json
{
  "$schema": "https://putnami.dev/schemas/putnami-project.json",
  "tags": ["moon"],
  "extensions": ["@putnami/moon"],
  "dependencies": ["/packages/pricing"]
}
```

`putnami lint`, `putnami test` and `putnami build` run the moon task named
`lint`, `test` or `build`, else the first one tagged that way. A project with
no such task has that command in `disable.jobs`. The sync lists every other
task, such as `api:dev`: it keeps running through moon.

In import mode, `putnami init --from moon` writes the language extension in
the `putnami.json` of a project whose language has one, declares the
extension in the workspace and installs it; a project in a language with no
Putnami extension stays on `@putnami/moon`. The sync reads what each moon
task runs, its `script`, else its `command` and `args`, and moves the task
only when the extension runs the same tool:

| Language | Tools the extension runs |
|---|---|
| TypeScript | `bun build` or `tsc` alone, the `build` script of `package.json` for `tsc`; `bun test`, Vitest or Jest without an argument that picks a configuration or a subset; Biome or a bare `eslint` |
| Go | `go build`, `go test` |
| Rust | `cargo build`; `cargo nextest` or `cargo llvm-cov nextest` |
| Python | `pytest` |
| Ruby | `rspec`, `rubocop` |
| PHP | `phpunit`, `phpstan` |

The extension drops the task's own arguments, so a task that selects build
tags, a release profile, a package or a subset of the suite, such as
`go test -tags integration ./...` or `cargo build --release`, stays on moon.
A Go, Rust or Python lint stays on moon, since the extension's lint checks
more than the task did, and so does a `cargo test`, since the Rust extension tests with
nextest, which runs no doctest. A project that keeps a task, such as a
`go vet` lint or a Mocha test, names
`@putnami/moon` beside its language extension, and `disable.jobs` names the
extension that does not run each command: `@putnami/moon:test` for a test
that moved, `@putnami/go:lint` for a lint that stays. The kept task runs
`moon run <project>:<task>`, and the sync lists it with its reason. A
TypeScript project records the test runner, `bun`, `vitest` or `jest`, and the ESLint linter
of the tasks that moved. `@putnami/typescript`'s workspace install then lists
the projects where the repository's package manager reads its members and
installs with that manager, which keeps its lockfile; it writes no
`bun.lock`.

Commit the files: they are the project graph Putnami selects on. Run
`init --from moon` again later to see what the sync would change, and
`--apply` to write it:

```bash
putnami init --from moon           # prints the diff, writes nothing
putnami init --from moon --apply   # writes it
```

### Run what a change affects

```bash
putnami test --impacted
```

In delegate mode, after a change to `pricing`, Putnami runs `pricing` and the
projects that depend on it, `api` here, each with one command at the root:

```text
moon run pricing:unit
moon run api:test
```

A change to `api` alone runs `api` alone. Each result records
`delegatedTo: moon`, and Putnami stores no cache entry for it: moon's cache
decides what reruns.

A delegated test reads the JUnit and coverage reports the project names
under `options["@putnami/moon"].tasks.test.reports` in its `putnami.json`;
without them its result is moon's exit code alone, and `init` lists the
project.

moon infers edges from manifests and task inputs, so an edit can change them:
`putnami validate` fails with `moon.sync_stale` when a `putnami.json` no
longer matches moon's project graph. Run `putnami projects sync` and commit
the result.

## Turborepo

Turborepo adopts in either mode:

- **Import**: a TypeScript package's task whose script runs only
  `bun build`, `bun test`, `vitest`, `jest` or `biome`, or a bare `eslint` or
  `eslint .` lint, runs the `@putnami/typescript` task, with Putnami's cache; a
  Vitest or Jest test keeps its runner and its configuration, an `eslint`
  lint script keeps ESLint and the package's configuration, and a `build`
  script that runs `tsc` alone compiles with that `tsc` into its `outDir`.
  Every other task, such as a bundler build, another `tsc` script, an ESLint
  with arguments, or a lint chained with `prettier`, keeps running through
  Turborepo: moving it would change the tool that checks the code. Once a task
  moves, the sync also declares `@putnami/typescript`, whose setup adds its devDependencies to the root `package.json`, lists the
  packages where the repository's package manager reads its members, writes a
  root `tsconfig.json` only when a moved task reads it and a root `biome.json`
  only when a Biome lint moves, and installs
  with that manager, which keeps its lockfile. When a package's `build` moves to
  `@putnami/typescript`, a package that depends on it and still builds through
  Turborepo builds it again through `^build`.
- **Delegate**: every package runs through Turborepo, which keeps its cache,
  local and remote.

### Before you start

- `@putnami/turbo` is not published yet: until its first release,
  `putnami init --from turbo` stops at the extension install.
- `turbo.json` lies at the root of the repository, which becomes the
  workspace root, beside the npm, pnpm or yarn workspace that lists the
  packages.
- In delegate mode, the repository's install has put `turbo` in
  `node_modules/.bin`, as a root `devDependencies` entry does, or `turbo` is
  on `PATH`.
- In import mode, the package manager the repository declares, in the
  `packageManager` field of the root `package.json` or by its root lockfile,
  is on `PATH`: npm, or pnpm or Yarn through Corepack or a global install.
  Putnami installs with it and keeps its lockfile; Bun runs the tasks Putnami
  takes over.

### Turn the repository into a workspace

At the repository root:

```bash
putnami init --from turbo
```

In a terminal, `init` asks the mode:

```text
  How should Putnami adopt this turbo repository?
    1) import    Putnami's runner and cache take over the targets it can map (default)
    2) delegate  turbo keeps running each target, with its cache
  Mode [1]:
```

`init` declares `@putnami/turbo`, records the mode in `putnami.workspace.json`,
installs the extension and synchronizes the projects. In import mode, the
sync declares `@putnami/typescript` only when a task moves to it, and `init`
then installs it; when no task moves, `init` installs nothing more, leaves
the lockfile as it was, and says that `--mode delegate` gives the same
result. The sync reads the package manifests and
`turbo.json`, and writes in each package's `putnami.json` the extension that
runs it and the packages it depends on. In delegate mode, a package of the
demo reads:

```json
{
  "$schema": "https://putnami.dev/schemas/putnami-project.json",
  "extensions": ["@putnami/turbo"],
  "dependencies": ["/packages/pricing"],
  "tags": ["turbo"],
  "disable": { "jobs": ["lint"] }
}
```

A package with no `build`, `lint` or `test` task, that is no script of that
name or no task of that name in `turbo.json`, has it disabled. The sync then
lists what it does not map, which keeps running through Turborepo; in delegate
mode:

```text
Not mapped, kept on Turborepo:
  dev: no Putnami task maps it: it keeps running through Turborepo, with turbo run dev
Test result from the exit code alone, no JUnit report named: apps/api, packages/pricing
```

A TypeScript package that is imported and whose `start` script runs `node`
gets `"runtime": "node"` under `options["@putnami/typescript"]`, so
`putnami serve`, `run` and `package --docker` run it on Node, as for Nx above.

Commit the files. Run `putnami projects sync` again after a change to the
dependencies between packages: `putnami validate` fails with `turbo.sync_stale` until the files
match the package manifests.

### Run what a change affects in delegate mode

```bash
putnami test --impacted
```

After a change to `packages/pricing`, Putnami runs `pricing` and the packages
that depend on it, each with one command at the root:

```text
turbo run test --filter=@demo/pricing
turbo run test --filter=@demo/api
```

Turborepo's `dependsOn` runs the upstream tasks, such as `^build`, and its
cache answers them. Putnami stores no cache entry for these tasks, and each
result records `delegatedTo: turbo`. A change to `api` alone runs `api`
alone. A change to the root lockfile, `pnpm-workspace.yaml` or `.npmrc`
runs every package, since Turborepo hashes them into each one.

A delegated test task's result is the exit code of `turbo run test`. To read
the test and coverage summary, name the reports the package writes in its
`putnami.json`:

```json
{
  "options": {
    "@putnami/turbo": {
      "tasks": {
        "test": {
          "reports": {
            "junit": ["reports/junit.xml"],
            "coverage": [{ "format": "lcov", "paths": ["reports/coverage/lcov.info"] }]
          }
        }
      }
    }
  }
}
```

### Change the mode

Run `init` again with the other mode; without `--mode`, a rerun keeps the recorded one. It prints the change to the workspace
config and the diff of each `putnami.json`, and writes nothing:

```bash
putnami init --from turbo --mode delegate
```

Add `--apply` to write it, install an extension the mode needs, and
synchronize the projects. A switch to delegate mode with no import list then
removes `@putnami/typescript` from the workspace once no `putnami.json` names
it.

### Move one project at a time

A delegated repository can import its TypeScript packages one at a time.
Make the package's scripts run what `@putnami/typescript` runs, `bun build`
and `bun test` for example, then add it to the import list:

```bash
putnami init --from turbo --import /packages/pricing
```

`init` prints the entry it adds to `options["@putnami/turbo"].import` and
shows the diff of each `putnami.json`, and of the workspace config when the
sync declares `@putnami/typescript` for a task that moves, writing nothing. `--apply` records the list and
synchronizes:

```bash
putnami init --from turbo --import /packages/pricing --apply
```

`pricing`'s `putnami.json` then names `@putnami/turbo` and
`@putnami/typescript`, and its tasks run with Putnami's cache, as import mode
runs them. Every other package still runs `turbo run`, with
`delegatedTo: turbo`. An entry is a package path or a glob, such as
`/packages/*`. `init` only adds entries: to move a package back to
Turborepo, remove its entry from the list and run `putnami projects sync`.
An entry that selects no package is reported as `turbo.import_unmatched`,
and `putnami validate` fails with `turbo.sync_stale` until the
`putnami.json` files match the list.

## Rush

Rush offers both modes. Import hands the projects to Putnami's TypeScript
extension, which takes over each script it runs with the same tool; delegate
keeps Rush and its build cache.

### Before you start

- `@putnami/rush` is not published yet: until its first release,
  `putnami init --from rush` stops at the extension install.
- `rush.json` lies at the root of the repository, which becomes the workspace
  root.
- For delegate mode, and in import mode for a script Putnami keeps on Rush,
  `rush` is on `PATH`, at the `rushVersion` of `rush.json`.

### Turn the repository into a workspace

At the repository root:

```bash
putnami init --from rush --mode import
```

or

```bash
putnami init --from rush --mode delegate
```

`init` records the mode under `options["@putnami/rush"].mode` of
`putnami.workspace.json`, declares the extensions of the mode, installs them,
and synchronizes the projects. The sync reads `rush.json` and each project's
`package.json`, and writes each project's `putnami.json` with the projects it
depends on:

```json
{
  "$schema": "https://putnami.dev/schemas/putnami-project.json",
  "extensions": ["@putnami/rush"],
  "dependencies": ["/libs/pricing"]
}
```

In import mode the extension is `@putnami/typescript`, and the TypeScript
install writes the root `package.json` with the projects as `workspaces` and
installs them with Bun, since a Rush root declares no package manager of its
own: Rush's lockfile and `rush install` are no longer used. A root
`package.json` that declares `packageManager`, or a root lockfile, selects that
manager instead.

A `build`, `test` or `lint` script moves to `@putnami/typescript` only when
it runs a tool that extension runs: a Jest `test` runs Jest, an `eslint .`
lint runs ESLint, a `tsc` build runs `tsc`. A script that runs another tool,
such as `mocha` or `webpack`, keeps running as the repository wrote it, with
`rushx <script>` in the project's directory: the project names
`@putnami/rush` beside `@putnami/typescript`, `disable.jobs` names the
extension that does not run each task, and the sync lists the script with its
reason. A project with no script of a task has that task disabled.

A project whose build moves to the Bun build and whose `main` names Rush's
build output, such as `lib/index.js`, gains
`"exports": { ".": "./src/index.ts" }`, and a project with no
`tsconfig*.json` gets a `tsconfig.json` that extends the root's, so Putnami
builds the project from its sources. A project `rush.json` publishes keeps its
build-output entry for its consumers, so its `bun build` stays on Rush, run
with `rushx build`, and the sync lists it with its reason.

The sync writes nothing it cannot map. It warns, with the reason, about each
`command-line.json` command other than `build`, `test` and `lint`, which keeps
running through Rush, and in import mode about each project script other than
those three, which `rushx` still runs.

Commit the files. Run `putnami init --from rush` again later to see what a
sync would change, and `putnami init --from rush --apply` to write it.

### Run what a change affects in import mode

```bash
putnami lint,test,build --impacted
```

Putnami's TypeScript tasks run each script they take over with its own tool,
and Putnami's cache stores their results. A script kept on Rush runs
`rushx <script>`, and its result records `delegatedTo: rush`.

`putnami validate` fails with `rush.sync_stale` when a `putnami.json` no
longer matches `rush.json`, the project manifests or their scripts.

### Run what a change affects in delegate mode

```bash
putnami build --impacted
```

After a change to `libs/pricing`, Putnami runs `@demo/pricing` and the projects
that depend on it, `@demo/api` here, each with one command at the root:

```text
rush build --to @demo/pricing
rush build --to @demo/api
```

A project it depends on runs no task of its own. Each result records
`delegatedTo: rush`, and Putnami stores no cache entry. `rush build --to`
also builds the projects upstream of the one it names, so turn Rush's build
cache on in `common/config/rush/build-cache.json`: without it, the sync warns
that each build reruns them.

`putnami test` and `putnami lint` run `rush test` and `rush lint --only
<package>` when `command-line.json` declares a bulk or phased command of that
name; otherwise the sync disables them. `--only` runs on that project alone:
a lint or a test never reaches the projects it depends on. Rush has no report convention, so the
test task reads the JUnit and coverage files a project names under
`options["@putnami/rush"].tasks.test.reports` of its `putnami.json`; without
them its result is the exit code, and the sync names those projects.

`putnami validate` fails with `rush.sync_stale` when the edges no longer match
`rush.json` and the project manifests: run `putnami projects sync` and commit
the result.

## Next

- [Run a Pants repository with Putnami](/docs/labs/monorepo-tools/pants):
  every command, the version check, what the sync owns.
- [Run a Bazel workspace with Putnami](/docs/labs/monorepo-tools/bazel):
  every command, the version check, what the sync owns.
- [Run a Nx repository with Putnami](/docs/labs/monorepo-tools/nx):
  both modes, what the sync owns, which targets import maps.
- [Run a moon workspace with Putnami](/docs/labs/monorepo-tools/moon):
  the two modes, task matching, reports, what the sync owns.
- [Run a Turborepo repository with Putnami](/docs/labs/monorepo-tools/turbo):
  the two modes, what the sync owns, the test reports.
- [Adopt a Rush repository](/docs/labs/monorepo-tools/rush):
  both modes, what the sync writes, the test reports.
- [Observe a change in your CI](/docs/labs/observe/observe-a-change-in-your-ci): the
  report on a pull request, before you adopt anything.
