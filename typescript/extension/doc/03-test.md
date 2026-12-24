# Test

The test command discovers and runs a project's tests with its test runner: Bun's built-in runner by default, or the project's Vitest or Jest. Every runner produces the same JUnit XML report and optional LCOV coverage output.

## Overview

- Discovers test files by glob pattern (`*.test.ts`, `*.spec.ts`, and `.tsx`/`.js`/`.jsx` variants)
- Skips automatically if no test files are found
- Runs a generate phase before testing (to ensure generated code is up to date)
- Type-checks every TypeScript file of the project, tests included, in a `types` step beside the test run
- Produces JUnit XML reports for CI integration
- Supports LCOV coverage reporting
- Extracts detailed failure information including assertion details

## Usage

### Basic Usage

```bash
putnami test .
```

### Common Patterns

```bash
# Watch mode — re-runs on file changes
putnami test . --watch

# Generate coverage report (validation cadence)
putnami test . --enforce-coverage

# Fail when line coverage is below 80% (validation cadence — pass --enforce-coverage)
putnami test . --enforce-coverage --coverage-threshold 80

# Run a specific test by name
putnami test . --test "my test name"

# Increase timeout for slow tests
putnami test . --timeout 30000

# Stop after first failure
putnami test . --bail 1

# Show Bun's complete transcript in normal output
putnami test . --test-verbose
```

### Advanced Usage

```bash
# Filter tests by regex pattern (the filter -t names)
putnami test . --test-name-pattern "auth.*login"

# The same filter for the browser tests too
putnami test web --e2e -t "sign in"

# Run only tests marked with test.only()
putnami test . --only

# Update snapshot files
putnami test . --update-snapshots

# Re-run each test file 3 times (flake detection)
putnami test . --rerun-each 3

# Run tests concurrently
putnami test . --concurrent
```

## Test runner

A project keeps the runner it already uses. Its runner is, in order:

1. the `runner` parameter of the test command, `bun`, `vitest` or `jest`: `--runner` on the command line, or `runner` in the test layer of the project's `putnami.json`;
2. the runner its `package.json` `test` script runs: the first command that starts `vitest`, `jest` or `bun test`, also after `npx`, `pnpm exec`, `dotenv --` or an environment assignment, through `node <path to the runner's entry>`, and into another script it runs with `npm run`, `bun run`, `pnpm` or `yarn`;
3. Bun.

```json
{
  "options": {
    "@putnami/typescript:test": { "runner": "vitest" }
  }
}
```

`options.test.runner` sets it as well. The parameter is an input of the test task's cache key.

Vitest and Jest run the JavaScript entry the `bin` field of their package names, from `node_modules` of the project or of a directory above it up to the workspace root, with the `node` on `PATH`. Add the runner to the project's `devDependencies` and run `putnami install`. Without `node`, the test task fails and names it: install Node.js, or choose `bun`. A Bun project needs no `node`.

On Node, a test imports a route, a page or a component that imports `@putnami/application` or `@putnami/web`: their entries read no Bun API when they load. A Bun API the test calls through them, such as serving, building or generating an application, still needs Bun: run that test with the `bun` runner.

The runner keeps reading its own configuration. Its configuration and setup files (`vitest.config.*`, `vite.config.*`, `vitest.setup.*`, `jest.config.*`, `jest.setup.*`, `babel.config.*`, `tsconfig*.json`), the project's `src/` and `test/` sources and every `__tests__` directory are inputs of the task's cache key. A test file is a `*.test.*` or `*.spec.*` file, or, as Jest's default `testMatch` reads it, any `.ts`, `.tsx`, `.js` or `.jsx` file under a `__tests__` directory. A test elsewhere, in `tests/` for example, runs, but an edit to it does not invalidate the cached result: keep tests in `src/`, `test/` or `__tests__/`. Putnami passes only the flags that place the reports and select what you asked for:

| Runner | Command | Reports |
|---|---|---|
| Bun | `bun test` | `--reporter=junit`, and `--coverage-reporter=lcov` with coverage |
| Vitest | `node <vitest entry> run` | its `junit` reporter, and with coverage its `lcovonly` coverage reporter |
| Jest | `node <jest entry> --json --testLocationInResults` | its JSON result, which the task converts to JUnit, so no reporter package is needed; with coverage its `lcovonly` coverage reporter |

`--test`, `--test-name-pattern`, `--bail`, `--update-snapshots` and `--pass-with-no-tests` reach every runner. The per-test `--timeout` reaches Bun alone: a Vitest or Jest project sets its `testTimeout` in its configuration. `--concurrent`, `--parallel`, `--only`, `--todo` and `--rerun-each` are Bun options.

Vitest instruments coverage through a provider package: with coverage on and neither `@vitest/coverage-v8` nor `@vitest/coverage-istanbul` installed, the run reports no coverage and says so, and `--coverage-threshold` fails for lack of data. Jest needs no extra package.

The summary, the test cases and `--enforce-coverage` read the reports the same way whatever the runner. The `types` step checks a Vitest or Jest project with its own compiler options, its strictness, module system and `types` included, where the runner's globals are declared, as it does any project with a tsconfig; without a tsconfig, a Vitest or Jest project still leaves out the Bun defaults of `build~types`.

## Execution Flow

```text
generate ──→ emit ──→ discover ──→ run ──→ parse
         └──→ types
```

1. **Generate** — runs the build generate phase to ensure `.gen/` is current. It writes the same `.gen/` tree as the `generate` step of `build`, so in a run such as `putnami lint,test,build` the planner orders the two: one never starts while the other, or a step that reads its output, still runs
   - **Emit** — writes the emit manifest of the project's dependency closure (`emit-manifest.json`): each TypeScript module keyed on the JavaScript Bun emits for it, every other file on its bytes. A dependency's test files, `putnami.features.json`, `features/`, `specs/`, `decisions/` and Markdown are left out unless a module, a JSON file, a `bunfig.toml` or a tsconfig's `paths` of the closure names them, as `import '../test/helpers'`, `new URL('../specs/a.json', import.meta.url)` or a `with { type: 'text' }` import do; the project's own files all stay, and so does the nearest `package.json` of each held module, through whose `imports` map Bun resolves its `#name` imports. Every file of the closure stays when the project of a held module holds no `package.json` on its path, when the `tsconfig.json` or `jsconfig.json` of a held module declares `paths` or `baseUrl`, when its project holds no such config and the search would look between the project and the workspace root or above a root that holds neither, and under a `BUN_OPTIONS` argument other than the kept flags below, declaration files included. A test that reaches such a file only through a computed path, such as a directory walk or a join of single words, declares it in `options.test.filePatterns`, which the test run's key reads. It leaves out each `.gen` tree's build stamp and the `.gen` files other tasks write, such as `build-infra`'s `.gen/requirements.json`, and its key reads the files of the closure's projects only. The test run's key folds this manifest, not its dependencies' sources, so a type-only or comment-only change in a dependency reruns no dependent test; a change to the emitted JavaScript, to a file read at run time or to a config still does. A module that no `tsconfig.json` of its project governs keys on its bytes unless the project sits directly under the workspace root, since the key does not read the directories between them. A `preload` in the project's own `bunfig.toml`, or in the workspace root's, a `BUN_OPTIONS` that holds an argument other than `--smol`, `--silent` or `--define=<value>` (such as a preload, a `--config`, a `--tsconfig-override` or `--conditions`), or a Bun plugin that a TypeScript or JavaScript module of the closure registers, can transform modules and keys every module on its bytes; a dependency's `bunfig.toml` does not, since Bun reads only the one of the directory it starts in, and so does a project whose [test runner](#test-runner) is Vitest or Jest, whose transforms are not Bun's
2. **Discover** — scans the project for test files matching `**/*.{test,spec}.{ts,tsx,js,jsx}` (excludes `node_modules`, `.gen`, and `dist` directories)
3. **Run** — executes the project's [test runner](#test-runner) with the configured options
4. **Parse** — reads JUnit XML and optional LCOV output, extracts failures and metrics

If no test files are found, the command returns `SKIP` (exit 0) unless `--pass-with-no-tests` is `false`.

The `generate`, `tsc` and `tsc-auto` steps of `test` declare `commandLayerInputs: false`: a project's `options.test.filePatterns` and `options.test.envInputs` key and select the steps that run the tests, not the generation and compilation they share with `build`. A dependent's tests therefore do not run again when a file only this project's tests read changes. Declare an input the generation reads in the extension layer (`options."@putnami/typescript"`), which still reaches every step.

## Parallel test files

The test files of a Bun suite run in parallel, with `bun test --parallel=<n>`. By default `<n>` is the task's CPU budget, up to 8, so a project that runs beside others takes fewer processes and one that runs alone takes more. Each process holds the modules of the file it runs, 200 to 250 MB for a web application with a database, and, for a database suite, the two connections the test binding allows.

Each file runs with its own globals and modules, on a budget of one CPU too: a file that relies on what another file imported, registered or mocked fails everywhere, not only on a machine with more cores.

`provision()` of `@putnami/database` gives each file that calls it its own database, or its own schemas on a server `PUTNAMI_TEST_PG_URL` names, so those suites run in parallel. A suite with a file that reaches the database without `provision()` cannot be isolated: its files run one after the other, in one process, and the task's log names the file that decides it.

The rule applies to a project that declares a database in `infra/requirements.json`, or depends on `@putnami/database`, `@putnami/analytics`, `pg` or `postgres`. It reads each test file with the local modules it imports, at any depth, and those `bunfig.toml` preloads. The file reaches the database when one of them imports one of those packages, Bun's `SQL` client, or `@putnami/application/testing`, which starts the application, `import type` apart. A package the project does not declare, such as an alias, another package of the workspace, or a module that does not resolve counts as reaching it, since the rule does not read them. When one of the modules imports `provision`, the file has a database of its own.

A test file that shares something else, such as a port or a path, is not detected: set `"parallel": "false"` in `options["@putnami/typescript:test"]` of the project's `putnami.json`. An explicit `parallel`, on the command line or in the options, always stands: `true`, `false`, or a number of processes. `putnami test --parallel=false` runs the files in turn once, to compare.

## Type-check

Bun strips types when it runs a test, and `build~types` reads only `src/`, `bin/` and `.gen/`. The `test~types` step is the one that type-checks the rest: it runs `tsc --noEmit` over every `.ts`, `.tsx`, `.mts` and `.cts` file of the project, tests, fixtures, benchmarks and dot-directories such as `.gen/` or `.storybook/` included. A dot-named file, such as the generated `.react-client.gen.tsx` the browser bundle reads, stays out, as in `build~types`. A type error, or a `@ts-expect-error` that no longer marks an error, fails `putnami test`.

- It runs after `generate`, beside the test run, so a test that imports `.gen/` is checked against the current generated code.
- It runs after `client-generate` in every project the project depends on: `putnami test --projects <consumer>` regenerates a generated client whose provider's contract changed, even a client with no test file of its own, and the contract change moves the check's cache key, so a failure stored against the previous client does not replay.
- It uses the tsconfig `build~types` resolves and the same compiler options, so a test is judged the way a source file is. It emits nothing, and turns declarations off as the check of an application does, so a `declaration` that a base config turns on raises no error that only a declaration raises, such as TS2742.
- It reads every TypeScript file of the project whatever the `include` of its `tsconfig.json`, and the files they import, wherever they lie, and the declaration files that `include` names, as `build~types` does. The `exclude` of the project's `tsconfig.json` leaves a project file out, such as a root `playwright.config.ts` that imports a config outside the workspace, but never a test file (a `.test` or `.spec` file, or a file under `__tests__`), which an `exclude` written for a build often lists; the `exclude` of a `tsconfig.app.json`, `tsconfig.lib.json` or an extended config is not read. A file a checked file imports is checked even when excluded. When a diagnostic is in a file the `include` of `tsconfig.json` does not list, the failure says so first, and names that `exclude` for a project file, for a file the `exclude` cannot remove, the importing file to add to that `exclude`, or says that a test file is always checked.
- It leaves out `node_modules`, `dist`, `.putnami`, `out`, `vendor`, `bower_components`, `jspm_packages`, and every nested project: a subdirectory with its own `putnami.json` is checked by its own `test`. A change to a nested project's files still re-runs the parent's check, since the task's cache inputs cover the whole project tree.
- It keeps `tsc`'s incremental build info in the extension's cache scratch, so a warm run re-checks only what changed. `putnami cache clean` removes it.
- It caches like the test run: an unchanged project replays its verdict.
- `--types false` skips it. An import from Nx, Turborepo, Rush or moon writes `types: false` in `options["@putnami/typescript:test"]` of each project whose test script it moves: that script type-checked nothing, so the moved test does not either.

### Checking with `bun check`

The step runs Bun's own checker, `bun check`, when the Bun that runs it supports it (1.4.4 or later), and `tsc` otherwise. The `type-checker` parameter chooses one or the other:

```json
{
  "options": {
    "@putnami/typescript:test": {
      "type-checker": "tsc"
    }
  }
}
```

`--type-checker tsc` does the same for one run, and `bun` asks for `bun check` whatever the default. Nothing else sets it: an import, a dependency or a script never switches a project's checker. The Bun release is part of the step's cache key, so the default it picks is too.

- `bun check` reads the same scratch tsconfig and the same compiler options as `tsc`, with `--no-pretty --all`: one line per error, every error shown. Its diagnostics are reported the way `tsc`'s are, and a type error or an unused `@ts-expect-error` fails `putnami test` the same way.
- `--no-script` keeps a `check` script of the project's `package.json` from running in its place.
- It keeps no incremental build info: a cache miss checks the whole project again, which `bun check` does in a fraction of the time `tsc` takes.
- It checks with the TypeScript version Bun embeds, TypeScript 7 in Bun 1.4, not the `typescript` package the workspace installs. A project whose code relies on a behavior TypeScript 7 changed can get different diagnostics.
- TypeScript 7 removed some tsconfig options that `tsc` 6 with `--ignoreDeprecations 6.0` still accepts. A `baseUrl` in the tsconfig chain stops `bun check` with TS5102 before it checks anything, on every project. `moduleResolution` `node` or `node10` and `target` `es5` stop it with TS5108 only when the runner is Vitest or Jest, whose check keeps the project's own compiler options; otherwise the step's own flags override them. Remove those options, or keep `tsc` for that project.
- It uses one thread per CPU core, and Putnami runs several projects at once, so many projects that opt in can compete for the CPU.
- It needs Bun 1.4.4 or later: the step reads the version of the Bun that runs it, which is not always the pinned one. On an older Bun, whose `bun check` would run a `check` script instead of type-checking, the default is `tsc`, and `type-checker` set to `bun` fails the step.
- Any value other than `tsc` and `bun` fails the step and names the choices.

## End-to-end suite

`--e2e` adds an `e2e` step, the `test-e2e` task, to a project with a Playwright config at its root (`playwright.config.ts`, `.js`, `.mjs`, `.cjs`, `.mts` or `.cts`):

```bash
putnami test web --e2e
```

- For a project whose closure declares a database in `infra/requirements.json`, it makes a fresh database for each datasource on the test server, with `provision()` of `@putnami/database`, which applies the project's migration bundle, and drops it once the suite ends: passed, failed, or interrupted. The server is the one `test-env-up` resolved, or `DATABASE_TEST_BINDINGS` names. The provisioner runs in a process group of its own and drops the database when the step's pipe to it closes, however the step ends; a drop that fails is a warning. Without a binding, as on CI, where `test-env-up` only consumes one the pipeline supplies, a project whose closure declares a database gets one on the local test server the step starts itself: a Docker container, else the PostgreSQL installed on the machine, or the server `PUTNAMI_TEST_PG_URL` names. So the run needs no database configuration. `--infra skip` and `--infra-down` ask for none, and a local `--infra require` run without a binding fails the step, naming `DATABASE_TEST_BINDINGS`. A project without a database gets none.
- It starts the project's serve entrypoint with Bun, as `putnami serve --no-watch` does, on a free port of `127.0.0.1`, with that database as `DATABASE_BINDINGS`, and waits up to 120 seconds for the port to answer. A project on the `node` runtime fails the step.
- It runs the project's own `node_modules/.bin/playwright test` (`playwright.exe` or `playwright.cmd` on Windows), which needs `node` on `PATH`, found in the project or in a directory above it up to the workspace root, from the project directory, with `BASE_URL` set to the served address, `NODE_PATH` set to the `node_modules` that holds `@playwright/test`, so a suite outside the workspace imports it, `--output` under `.putnami/out/e2e/<project>/`, and, for a config that uses the `html` reporter, `PLAYWRIGHT_HTML_REPORT` there too, with `PLAYWRIGHT_HTML_OPEN=never`.
- It reports the suite while it runs: a line names the config and the results folder, `.putnami/out/e2e/<project>/test-results`, as Playwright starts; the task's row counts the tests done, `12/43`; each failed attempt prints on a line of its own, with its file, its title and the first line of its error; and, as tests end, a line gives the tests done and failed at most every 30 seconds.
- `-t` (`--test-name-pattern`) selects the browser tests by name, as it selects the unit tests of the same run. Playwright reads it as its `--grep`: it ignores case, and matches the config's project and the file name too. Each step passes when the filter matches none of its tests.
- `--e2e-config <file>` runs another Playwright config of the project than the default one, for a second suite: `putnami test web --e2e --e2e-config playwright.smoke.config.ts`. The project keeps a default config, which makes the step run, and a name that matches no file fails it.
- It stops the server when the suite ends. A failing suite fails the step, which shows the end of Playwright's output.
- Its line gives the tests passed, failed and skipped, as the unit tests' line does: `41/43 passed, 1 failed, 1 skipped`. A test that passed on a retry counts as passed and is also counted as `flaky`; a test the run never reached counts as skipped. A reporter the step adds beside those of the config, through `PW_TEST_REPORTER`, follows them, so the config's reporters keep running.
- It is never cached: the suite can lie outside the workspace and the browsers outside any key.
- Without `@playwright/test` installed, it fails and names `putnami deps add @playwright/test --dev --projects <project>`.

The config reads the address with `use: { baseURL: process.env['BASE_URL'] }` and declares no `webServer`.

## Test File Conventions

Test files must match one of these patterns:

- `*.test.ts` / `*.test.tsx`
- `*.spec.ts` / `*.spec.tsx`
- `*.test.js` / `*.test.jsx`
- `*.spec.js` / `*.spec.jsx`

Place tests in a `test/` directory or colocate them with source files. Both patterns are discovered.

## Output

### Structured outcome and transcript

The default output is summary-first. TypeScript reports one deterministic recap
such as `20/22 passed, 1 failed, 1 skipped, 85.2% coverage`; the same counts live
in `result.data.testSummary` for machine clients. Every non-empty Bun output line
is still emitted as a `debug` log event, including successful test detail. A
runtime-event session recorder can therefore retain the complete transcript
without copying it into the result or the diagnostics. `--test-verbose` promotes
the same lines to `info`; it does not add Bun arguments or change structured
counts, coverage verdicts, job status, or exit code. Normal machine output
suppresses the debug transcript and reports those omitted records and bytes;
the complete sanitized transcript is retained in the session's `events.jsonl`
artifact.

Failure diagnostics are a bounded causal view of that transcript. At most 16
are emitted, including an accounting diagnostic when more exist, and each
message is at most 1,024 bytes of valid UTF-8. The omitted count is recorded as
`testSummary.failureDetailsTruncated`; the complete transcript remains in the
debug event stream and the session artifact. Transcript logs are deliberately
absent from action-cache entries: a warm cache hit replays the structured
summary and verdict, but not the transcript, so `--test-verbose` exposes full
detail only when the test task executes.

### JUnit XML

A JUnit report is written to the output directory for CI consumption. It contains test suite names, individual test results, and failure details.

### Test cases

`result.data.testCases` lists one entry per test case of the JUnit report:

| Field | Value |
|-------|-------|
| `name` | The names of the enclosing `describe` blocks, then the test name, joined by ` > ` |
| `suite` | The workspace-relative test file |
| `status` | `passed`, `failed` or `skipped` |
| `durationMs` | The run time Bun reports |
| `output` | For a failed test, the failure message and stack; for a skipped test, its skip message |
| `file`, `line` | The workspace-relative file and the line Bun reports for the test |

The list keeps at most 1,000 entries and at most 1 MiB of encoded entries:
failed first, then skipped, then the tests that observe a declared check
through `specTest` or `observeMeasurement`, then the slowest passed tests.
Passed tests under 10 ms come last, in run order. In a batch, the members share
8 MiB equally, since their entries travel in one result line.
`result.data.testCasesDropped` counts the entries left out, including a test
whose file lies outside the workspace, and
`result.data.testCasesDroppedDurationMs` sums their run time. The CLI turns each entry into one
`test:case` record of the session stream.

### Spec proofs

A test that protects a declared executable-spec check binds itself
with `specTest` from `@putnami/runtime/spectest`. The job provisions a fresh
fragment directory per run (`PUTNAMI_SPEC_FRAGMENTS`), and after `bun test`
returns — on failing runs too — the fragments are merged, validated, and
written as proofs in `putnami-evidence.jsonl`, one file per project under
batching as well, empty when no test bound a check. A proof carries an
observation only; core recomputes every verdict against the authored
criterion, and a check with no proof resolves as missing evidence. Without the adapter, `specTest` is inert
and registers the test unchanged.

A **threshold** check is measured rather than judged. Register it with
`observeMeasurement` and return the aggregate the body observed:

```ts
import { observeMeasurement } from '@putnami/runtime/spectest';

observeMeasurement('flush stays under budget', { feature: 'ts/logger', requirement: 'flush-latency', check: 'flush-benchmark' }, async () => {
  const elapsed = await measureFlush();
  expect(elapsed).toBeLessThan(50);
  return { name: 'logger.flush.duration', aggregation: 'p95', value: elapsed, unit: 'ms' };
});
```

The helper publishes the aggregate with the invocation window the body
covered, and nothing else: the fragment carries no verdict, so core recomputes
the threshold result from the target authored in `putnami.features.json`. A
body that throws publishes **nothing** — a measurement fragment has no verdict
field to carry that rejection, so its absence is the honest report, and core
resolves it as missing.

### Coverage (LCOV)

When coverage is collected (the validation cadence — pass `--enforce-coverage`), an LCOV report is written to the output directory. Coverage is computed for project source files only — external dependencies (paths starting with `..`) are excluded. The summary includes:

- Line coverage percentage and counts
- Function coverage percentage and counts

### Coverage Threshold

`--coverage-threshold <pct>` fails the test job when line coverage drops below
the given percentage. The gate is off by default (`0`) and accepts an integer or
decimal. It is enforced only in the validation cadence — pass `--enforce-coverage`;
a configured threshold no longer turns coverage on by itself, so the inner loop
(`putnami test`) stays instrumentation-free. `--enforce-coverage` is distinct from
the per-project `coverage` policy and never overrides a project's `coverage: false`
opt-out. If the threshold is set and coverage is collected but no coverage data is
produced, the job fails rather than passing silently.

It can be shared at the workspace, language, or project level via the standard
option-merging rules (more specific scopes win):

```jsonc
// putnami.workspace.json — applies to every project's test job
{
  "options": {
    "test": { "coverage-threshold": 80 },                  // all languages
    "@putnami/typescript:test": { "coverage-threshold": 85 } // TypeScript only
  }
}
```

```jsonc
// <project>/putnami.json — applies to this project only
{
  "options": {
    "test": { "coverage-threshold": 90 }
  }
}
```

### Failure Details

Failed tests include extracted assertion details from the Bun test output:

- Expected vs. received values
- Assertion type and location
- Stack traces

Unhandled errors between tests (module-level crashes) are extracted and reported as diagnostics with file and line information.

## API Reference

### Flags

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--timeout` | `number` | `5000` | Per-test timeout in milliseconds |
| `--timeout-budget` | `number` | `600000` | Wall-clock timeout for the test subprocess in milliseconds |
| `--update-snapshots` | `boolean` | `false` | Update snapshot files instead of comparing |
| `--rerun-each` | `number` | — | Re-run each test file N times; raise `--timeout-budget` to cover N runs of the suite |
| `--only` | `boolean` | — | Only run tests marked with `test.only()` |
| `--todo` | `boolean` | — | Include tests marked with `test.todo()` |
| `--enforce-coverage` | `boolean` | `false` | Validation/CI cadence switch: collect an LCOV report and enforce each project's `coverage-threshold`. The inner loop (no `--enforce-coverage`) skips instrumentation. Distinct from `--coverage`, so it never overrides a project's `coverage: false` opt-out |
| `--coverage` | `boolean` | `true` | Per-project coverage policy. Set `false` (typically in project config) to opt a project out of coverage entirely — authoritative, honored even under `--enforce-coverage` |
| `--coverage-threshold` | `number` | `0` | Minimum required line coverage percentage; fails the job when coverage is below it (`0` disables the gate). Enforced only in the validation cadence (pass `--enforce-coverage`); a configured threshold no longer turns coverage on by itself. Configurable per workspace, language, or project. |
| `--bail` | `number` | — | Exit after N test failures |
| `--test-name-pattern` | `string` | — | Run the tests whose name matches this regex: the filter `--test` names. Bun receives it as `-t`, Vitest and Jest as `--testNamePattern`, and Playwright, under `--e2e`, as `--grep` |
| `--test` / `-t` | `string` | — | Run the tests whose name matches this regex. Given with `--test-name-pattern`, the same value is one filter, and a different value fails the task, naming both flags |
| `--concurrent` | `string` | — | Treat all tests as concurrent |
| `--parallel` | `string` | `true`; `false` for a suite that shares its database | Run the test files in parallel processes: `true`, a number of processes, or `false` (see [Parallel test files](#parallel-test-files)). Bun only |
| `--pass-with-no-tests` | `boolean` | `true` | Pass if no test files are found |
| `--types` | `boolean` | `true` | Type-check every TypeScript file of the project, tests included, in the `types` step |
| `--type-checker` | `string` | `bun` on Bun 1.4.4 or later, else `tsc` | Checker of the `types` step: `tsc`, or `bun` for `bun check` (see [Checking with `bun check`](#checking-with-bun-check)) |
| `--e2e` | `boolean` | `false` | Also run the project's Playwright suite against the project served on a free port (see [End-to-end suite](#end-to-end-suite)) |
| `--e2e-config` | `string` | — | The Playwright config `--e2e` runs in place of the default one, relative to the project's root |
| `--test-verbose` | `boolean` | `false` | Show the complete Bun transcript at info level; changes visibility only, never the invocation or verdict |
| `--require-test-db` | `boolean` | `false` | Put the `require` mode on the database test binding `test-env-up` provisions, so a suite whose test database does not answer fails instead of skipping. A binding provisioned on CI carries it already. The run still starts the local test database it may start: a Docker container, or the PostgreSQL installed on the machine when no Docker daemon answers |
| `--infra` | `string` | `auto`; `require` on CI | How `test-env-up` provisions the test database of a project that declares one in `infra/requirements.json`: `auto` starts a local server, `require` consumes the binding the environment supplies and fails without one, `skip` provisions nothing. On CI, the `e2e` step of `--e2e` starts a local server itself when no binding is supplied; a local `require` run without one fails that step. The `test.infra` option sets it too. It is a parameter of `test-env-up` and of the test run, both of which key on it, as on `--require-test-db` |
| `--infra-down` | `boolean` | `false` | Stop every test database server this workspace started, and provision none for this run. It acts in the `auto` mode, which a CI run resolves only when asked, through a selected project whose closure declares a database in `infra/requirements.json`; elsewhere it does nothing, except that the `e2e` step then starts no test server of its own. That project's tests run under keys of their own, since their keys fold the test environment's inputs; every other task keeps its cache entry |

### Activation

The test command activates only when the project contains files matching `**/*.test.ts`, `**/*.spec.ts`, `**/*.test.tsx`, `**/*.spec.tsx` or `**/__tests__/**`, or a Playwright config at its root.

### Test process environment

The `bun test` subprocess inherits the extension's environment **minus the host
platform identity block**: `K_SERVICE`, `K_REVISION`, `K_CONFIGURATION`, the
`CLOUD_RUN_*`, `GAE_*` and `AWS_LAMBDA_*` families, and the rest of the list in
[`hostenv`](../../../tooling/extension-sdk/doc/06-hostenv.md).

Those variables describe the machine that launched the harness — a CI worker
that is itself a Cloud Run service, say — not the code under test. Application
code that treats `K_SERVICE` as the production signal
(`allowEphemeral = config.allowEphemeralSigningKey && !process.env.K_SERVICE`)
would otherwise refuse test-only behavior inside a test, failing deterministically
on that host and nowhere else.

On a hosted run, `PUTNAMI_OFFLINE_DEPENDENCIES` and `PUTNAMI_JOB_CREDENTIAL_FD`
are removed too. They describe the job to the extension, and your tests are not
jobs of the run.

Credentials are **not** scrubbed. `GOOGLE_APPLICATION_CREDENTIALS`, the AWS
credential variables, `GOOGLE_CLOUD_PROJECT` and `DATABASE_TEST_BINDINGS` all
survive, so an integration test that talks to a real backend still can. The
scrub applies to the inherited environment only: `FORCE_COLOR=1` and the
resolved database binding are set afterwards and still win.

A cached test task runs in the closed environment the CLI gives it: `TZ=UTC`,
`LANG=C.UTF-8`, the machine variables the extension's catalog names, the
settings the workspace configures, and nothing else of your shell. A variable a
test reads reaches it through the task's `envInputs`, whose value is in the
key, or through a capability the project declares in
`options.test.capabilities`, which the key reads by presence only, as a
credential the test needs does. `BABEL_ENV` is a setting: write it in
`options["@putnami/typescript"].environment`; a different value in your shell
stops the run and names the line to write. `NODE_OPTIONS`, `BUN_OPTIONS` and
`NODE_PATH` are machine values: they reach the test run, and their digest is
in its key, so a different value runs the tests again and never stops the run.
The `.env`, `.env.local`, `.env.test`, `.env.development` and `.env.production`
files Bun loads from the project key the test run, ignored ones included, and
so does the project's `bunfig.toml`.
`DOCKER_HOST`, `DOCKER_CONTEXT`, `DOCKER_CERT_PATH`, `DOCKER_TLS_VERIFY` and
the `TESTCONTAINERS_*` variables are machine values too, so the test database
and the containers a test starts reach your Docker daemon. `DOCKER_CONFIG`, which
locates registry credentials, reaches only a task that declares the network
effect.

`BUN_OPTIONS` reaches `bun test` too, and the test run's key and the emit
step's key read it by name: a flag such as `--define` changes what runs, and
any argument other than `--smol`, `--silent` or `--define=<value>`, such as a
preload, makes the emit manifest key every module on its bytes and hold every
file of the closure, declaration files included.

A test that needs to assert production-guard behaviour should set the variable
itself (`process.env.K_SERVICE = 'x'` inside the test), which is both explicit
and portable.

### Batching

`test-run` is `batchable`: when the scheduler resolves to a single worker it may
group several ready test suites of the same effective configuration into one
extension process, which runs each project's `bun test` in turn (an
extension-loop). This amortizes the extension-process startup while each project
keeps its own suite run, its own captured output directory (coverage, JUnit),
its own coverage-threshold evaluation, and its own pass/fail and cache identity.
A failing or crashing suite is isolated to that project and never fails a
batch-mate. See [Orchestration](../../../tooling/doc/03-jobs-&-caching.md#orchestration) for the scheduler
mechanics.

## Boundaries

- **Scope**: Discovering and running tests, producing reports (JUnit, LCOV)
- **Out of scope**: Test file generation, mocking frameworks, test environment setup. Use Bun's built-in test utilities (`bun:test`) for assertions and mocks.
- **Dependencies**: Requires Bun runtime with `bun:test` support
- **Extension points**: None. Test configuration is controlled through CLI flags and the configuration of the project's test runner.
