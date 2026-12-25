# Build, Test & Lint

The fast feedback loop for TypeScript projects is `build`, `test`, and `lint`. All three commands run inside the Putnami project graph, so dependency order and cache reuse stay consistent across the workspace.

## Build

Build compiles TypeScript packages for distribution with Bun and TypeScript declaration output.

Default build phases:

1. `generate` - pre-build hooks and generated artifacts
2. `transpile` - JavaScript package output in `lib/`
3. `types` - declaration output in `types/`

Each lands under `.putnami/out/<project path>/~build/` at the workspace root,
where `<project path>` is the project's directory relative to the root.

`compile` is opt-in and creates the production executable, for the machine that
runs the build, at `.putnami/out/<project path>/~build/compile/<entry>-<os>-<arch>`,
such as `serve.bundled-linux-x64`.

```bash
putnami build .
putnami build . --types --compile                   # type-check, then the executable
putnami build . --compile --compile-target bun-linux-x64
putnami build . --compile --compile-target all      # the four-target matrix
```

### The start check

Before `--compile` reports success, it starts the executable it built for this
machine once, with `PUTNAMI_START_CHECK=1`: the modules its start path imports
evaluate, the application's config definitions are checked, and the executable
exits before it migrates or listens. Pages, loaders and actions load on their
first request, so the check does not evaluate them. An executable that crashes
there fails the build with its output. A crash `putnami serve` does not show,
such as `undefined is not a constructor`, can come from the bundle of a Bun
older than 1.5.0, which evaluates a package out of order when one module
imports it through a subpath (`zod/v4`) and a module loaded through `import()`
through its root (`zod`). Set `compileSplitting` in the project's
`putnami.json`:

```json
{ "options": { "@putnami/typescript": { "compileSplitting": true } } }
```

A split executable is not byte-identical across builds when a module loaded
through `import()` imports CSS. Without it, load that package with `import()`
on first use. A module that needs a run-time variable while it loads fails the
check too: read it when a request runs, or set `compileStartCheck` to `false`
to skip the check. An executable this machine cannot run, and one that does not
reach its start guard within 30 seconds, pass with a warning.

Common options:

- `--generate`, `--transpile`, `--types`, `--compile` to select phases
- `--target <bun|browser|node>`
- `--bundle <standalone|local|none>`
- `--sourcemap <inline|external|none>`
- `--minify <boolean>`
- `--clear` to wipe the output folder first

## Test

Tests run through Bun's test runner.

```bash
putnami test .
putnami test . --coverage
```

Behavior:

- discovers `**/*.{test,spec}.{ts,tsx,js,jsx}`
- returns `SKIP` when no tests are found
- produces JUnit output
- can produce LCOV coverage
- type-checks every TypeScript file of the project, tests included, and every file they import

Bun strips types when it runs a test, so the `test~types` step type-checks the project, dot-directories such as `.gen` included: with `bun check` when the Bun that runs it supports it (1.4.4 or later), and with `tsc --noEmit` otherwise, on the same tsconfig and compiler options. Setting `type-checker` to `tsc` or `bun` in `options["@putnami/typescript:test"]` chooses one; only that parameter chooses, never an import or a script. `bun check` checks with the TypeScript 7 that Bun embeds; a `baseUrl` in the tsconfig chain stops it before it checks, and so do `moduleResolution` `node` or `node10` and `target` `es5` when the runner is Vitest or Jest, where `tsc` accepts them: remove those options or keep `tsc` there. It uses the tsconfig and the compiler options of `build~types`. A type error in a test fails `putnami test`. `node_modules`, `dist`, `.putnami` and nested projects stay out; the `include` and `exclude` of the tsconfig do not change what it checks, and a file outside the project enters the check when a checked file imports it. A Playwright suite beside the app shows both: see [Browser tests with Playwright](/docs/frameworks/typescript/testing#browser-tests-with-playwright).

Useful options:

- `--timeout <ms>`
- `--coverage`
- `--coverage-threshold <pct>`
- `--test-name-pattern <regex>`
- `--update-snapshots`
- `--pass-with-no-tests <boolean>`
- `--type-checker <tsc|bun>`

## Lint

Lint uses Biome for format and static checks.

```bash
putnami lint .
putnami lint . --fix false
putnami lint . --unsafe-fixes
```

`putnami lint .` fixes what it can by default, with safe fixes only: they never change what the code means. Biome's unsafe fixes can, so they apply only with `--unsafe-fixes`; an ESLint project has no unsafe class and ignores the flag. `--fix false` only reports, the canonical CI target. The phases are in the [lint reference](https://github.com/putnami/putnami/blob/main/typescript/extension/doc/04-lint.md).

Config resolution:

1. project `biome.json`
2. workspace root `biome.json`
3. built-in config from `@putnami/typescript`

Lint also refuses a test that hides a failure: `.only(` (and `fit(`), a
`.skip(` outside a guard (and `xit(`), and a `.skipIf(`, `.if(`, `if`,
`case`, `&&` or ternary whose condition names flakiness or CI. A string key,
`test['only'](`, counts as `.only(`. Any other condition, in
`skipIf(<condition>)`, an `if`, an `&&` or a ternary, counts as a guard. A skip that stays on purpose carries
`// putnami:allow-skip <reason>` on its line or on a comment line just above,
and lint reports it as a warning. Set
`"@putnami/typescript:lint": { "skip-guard": false }` under `options` in
`putnami.workspace.json` to turn the guard off.

Lint checks no documentation link. The workspace's link check is
`@putnami/sdd`'s `docs-links-validate`, run by `putnami validate`.
