# @putnami/typescript

TypeScript extension for the Putnami workspace. Provides build, test, lint,
serve, run, package, workspace-fetch and workspace-install jobs for TypeScript projects, using
Bun as the runtime and bundler and Biome as the formatter and linter. It is
implemented as a Go binary (`putnami-ts`) that the v3 extension manifest
declares as `{extensionRuntime}`.

## Contract before code

`@putnami/typescript` is classified `stable` in the workspace
`putnami.support.json`. Before changing behaviour here, read what the change is
allowed to move:

| Artifact | Holds |
| -------- | ----- |
| [`specs/typescript-project-toolchain.json`](specs/typescript-project-toolchain.json) | The observable requirements, each protected by named tests |

## Build pipeline

```text
generate ──→ transpile ──→ types
         └──→ compile
tsc / tsc-auto              (a library whose build script runs tsc alone)
```

`build-tsc` compiles such a library with its own `tsc` into the `outDir` its
`tsconfig` names, a `pathFrom` output its dependents read.
It empties that output itself, since the engine empties no `pathFrom` output,
and runs `tsc -b` on a config with references as `tsc -p`. The rule of what
"runs tsc alone" is lives in the SDK's `tscscript` package, which the Nx and
Turborepo imports read too: change it there, never in a copy.
`serve`, `run` and `package` plan the same tsc steps: every step that loads or
bundles a project depends on its own and its dependencies' `tsc` and
`tsc-auto`. On the `node` runtime `build-tsc` runs the node-target check after
`tsc`, as the transpile does.

Each phase caches independently and can be batched across projects. Batching is
an execution strategy only: every batched phase writes each project's artifacts
into that project's own output directory — including the type-checker's
incremental build-info state — and attributes each failure to the project that
produced it. A `*Batch_EqualsSolo` test is the guard; a new phase is not
batchable until it has one.

## Invariants that are easy to break

- **Per-project output isolation.** Two projects sharing an output or
  build-info directory make declarations depend on execution order.
- **Failure isolation.** One project's compile error must not suppress a
  sibling's output, and every failure path must emit a diagnostic.
- **Catalog seeding is additive.** Never overwrite an existing catalog entry,
  never seed a non-`@putnami/*` package, and always preserve the root
  manifest's top-level key order when rewriting it — the order is recovered
  from the original bytes and threaded through the write.
- **Prove loadability.** A staged package that does not load under its claimed
  CLI contract is not shipped, a claim newer than the packager's is rejected,
  and a stale lower claim is ratcheted up.
- **Tests are type-checked by `test~types`, not by `build~types`.** The types
  phase reads `src`, `bin` and `.gen` only, to keep declaration builds fast;
  `test~types` runs `tsc --noEmit` over every project file, dot-directories
  included and dot-named files left out, with the same compiler options: the
  project's tsconfig as is (`projectCompilerFlags`), or the Bun defaults
  (`tscCompilerFlags`) when no tsconfig resolves. Keep the two flag sets
  shared. An application (`type: application`) is checked with `--noEmit`
  and emits no declaration. The test
  `type-checker` parameter chooses `tsc` or `bun check`, which runs on the
  same scratch tsconfig and flags (`bunCheckArgs`); unset, it is `bun check`
  on a Bun that supports it (1.4.4 or later) and `tsc` otherwise
  (`ResolveTypeChecker`). It is never inferred from the project.
- **`putnami test <project> --e2e` runs the project's Playwright suite.** The
  `test-e2e` task (`internal/e2e`) makes the run a fresh database on the test
  server (`provision()` in a process group of its own, dropped when its stdin
  closes), serves the project on a free port with it, runs the project's own
  `playwright test` with `BASE_URL` and `NODE_PATH`, reports its tests as they
  end with a reporter of its own (`PW_TEST_REPORTER`), then stops both. `-t`
  filters it, and `--e2e-config` names another Playwright config. Never cached; off by default, so the gate starts no browser.
- **Test files run in parallel.** `bun test --parallel` takes the CPU budget, up
  to 8 processes (`testjob.defaultWorkers`), each file with its own globals and
  modules. A project with a test file that can reach a database without
  `provision()` runs its files in turn (`testjob.SharedDatabaseFile`).
- **`catalog:` has one reader.** `internal/catalog` is it. Install, upgrade and
  the npm publisher all resolve specifiers through that package.

## Skip guard

Lint refuses a focused test (`.only(`, `['only'](`, `fit(`), a `.skip(` or
`xit(` outside a guard, and a guard (`if`, `case`, `&&`, a ternary, `skipIf`)
whose condition names CI or flakiness. An uncalled `test.skip` that is
assigned, returned or chosen by a condition counts as a skip. Fix the test, or
guard the skip with `skipIf(<platform or dependency check>)`. A skip that
stays on purpose carries `// putnami:allow-skip <reason>` on its line or just
above; lint reports it as a warning. See
[doc/04-lint.md](doc/04-lint.md#skip-guard).

Lint checks no documentation link; the workspace's link check is
`@putnami/sdd`'s `docs-links-validate`. See
[doc/04-lint.md](doc/04-lint.md#documentation-links).

## API compatibility

`validate` compares what the entry points of a package's `package.json` export
with the last release of its version line. It runs for a project that
`putnami.support.json` lists as stable, or for every project when the workspace
has no catalog. A removed entry point, export or member, a changed kind or a
reduced visibility fails unless a commit since that release that touches the project
declares a breaking change (`feat!:` or a `BREAKING CHANGE:` footer). A change
of written type, such as a signature, is a warning: the check cannot tell
whether it breaks importers, so you decide and add the marker when it does.
Commit a deliberate break with the marker, and put the marker in the pull
request title too when the branch is squash-merged. Do not work around the
check. See [doc/11-validate.md](doc/11-validate.md).

## Import boundaries

A package's public surface is its `package.json` `exports`. `validate` and
`lint` fail an
import of another workspace project that names a subpath it does not export (a
project without `exports` exports its root alone), a project neither the
project graph nor a `workspace:` specifier of the importer's `package.json`
declares, or a relative path into another project's directory. Fix it by importing what the package exports,
adding the dependency with `putnami deps add`, or exporting the subpath from
the library. A deliberate crossing, such as a white-box test, carries
`// putnami:allow-import <reason>` on its line or just above, and is reported
as a warning. See [doc/11-validate.md](doc/11-validate.md#import-boundaries).

## Serve and run

Serve resolves its entrypoint from the project's `"./serve"` export unless one
is passed explicitly, and reports a user-facing error when there is no package
manifest or no such export — it never guesses a file. A served or run child
forwards its own exit code; an interrupt terminates the whole child process
group and reports 130, escalating to SIGKILL after the grace period.

## Templates

| Template | Description |
| -------- | ----------- |
| `typescript-library` | Library with a public entry point and a test that imports through it |
| `typescript-server` | HTTP server with file-based API routing and declared query/body input |
| `typescript-web` | React SSR app: file-routed pages, layout, error and not-found boundaries, a loader/action pair, one island |
| `typescript-web-database` | React SSR app with Postgres tables and no examples: `src/items/` and `src/tags/` each hold a table, its migration and its service, thin pages that call them, a test on an isolated database |

They live in `typescript/templates/` and are packaged by `@putnami/scaffold`,
not by this extension. Each declares its own feature and spec; the contract they
are held to is in
`tooling/scaffold/internal/packaging/committed_templates_test.go`.

## Reference sample

`typescript/samples/03-web/` is the fullest example of the web surface;
`typescript/samples/02-rest-api/` of the API surface.
