# Lint

The lint command formats and lints TypeScript code using [Biome](https://biomejs.dev/), or lints it with the project's own [ESLint](https://eslint.org/) configuration when the project chooses ESLint (see [Choosing the linter](#choosing-the-linter)). The no-fix (read-only) path runs a single `biome check` pass that combines formatting and linting in one file scan; the fix (writer) path runs the format and lint phases separately so auto-fix behavior is preserved exactly.

## Overview

- Formats code with Biome, and sorts its imports
- Lints code with Biome (correctness, complexity, performance, security, style rules)
- Auto-fixes issues by default outside CI (`--fix`), with safe fixes only, and names each file it rewrote; unsafe fixes take `--unsafe-fixes`
- Writes no source when the `CI` environment variable is set: `--fix` then defaults to `false`, and a failure that reports a fix names `putnami lint --fix --projects <project>`, which applies it
- On a failure, prints every error, and says how many other diagnostics it left out
- Holds the import boundaries between workspace projects, as `validate` does: a deep or undeclared import of another project fails `lint` too (`--imports false` turns it off; see [Import boundaries](11-validate.md#import-boundaries))
- Ships a zero-config Biome preset with sensible defaults
- Supports project-level and workspace-level config overrides

## Usage

### Basic Usage

```bash
# Format and lint with auto-fix (the default outside CI)
putnami lint .
```

### Common Patterns

```bash
# Check only — report issues without fixing (the default when CI is set)
putnami lint . --fix false

# Apply the fixes with CI set
putnami lint . --fix

# Also apply Biome's unsafe fixes, which can change what the code means
putnami lint . --unsafe-fixes

# Show more warnings: errors are always shown
putnami lint . --max-diagnostics 100

# Show all severity levels (including info)
putnami lint . --diagnostic-level info
```

## Choosing the linter

Each project lints with one linter, Biome or ESLint, chosen in this order:

1. **The option** `options["@putnami/typescript"].lint.linter` in the project's `putnami.json`, `biome` or `eslint`:

   ```json
   { "options": { "@putnami/typescript": { "lint": { "linter": "eslint" } } } }
   ```

   Another value fails lint with `typescript.lint_linter_unknown`.
2. **The `lint` script** of the project's `package.json`: ESLint when its first command runs `eslint`, plainly, by a `node_modules/.bin` path, or through `npx`, `bunx`, `pnpm exec`, `yarn` or `npm exec`.
3. **Biome** otherwise.

A configuration file never chooses: an `eslint.config.js` alone leaves a project on Biome. `putnami deps install` writes a root `biome.json` only when a project lints with Biome, so a workspace whose projects all lint with ESLint, or keep their lint on another tool, gets none. The `lint` script only names the linter: its arguments do not run, so a flag such as `--max-warnings 0` belongs in the ESLint configuration. An ESLint lint whose script carries arguments other than `.`, or chains another command, reports a `typescript.lint_script_arguments_ignored` warning that names them.

## ESLint

A project that lints with ESLint keeps its ESLint release, configuration and plugins, under Putnami's runner and cache:

- **Runner**: the nearest `node_modules/.bin/eslint`, from the project up to the workspace root; an `eslint` on `PATH` is never used. ESLint runs on the `node` on `PATH`, and lint fails with a message that names Node when there is none, or names ESLint when no `node_modules/.bin/eslint` exists.
- **Files**: ESLint runs from the project directory over `.`, so it resolves the flat (`eslint.config.*`) or legacy (`.eslintrc*`) configuration that applies there and its own ignores. A nested project, Putnami's `.gen` and `.putnami` directories and the schema files a build commits are passed as `--ignore-pattern` and never linted.
- **Diagnostics**: the `--format json` result becomes diagnostics with the workspace-relative file, the line, the column and the rule. A message ESLint reports without a rule, such as a parsing error, has the category `eslint`. `--diagnostic-level error` passes `--quiet`, and `--max-diagnostics` caps the warnings shown.
- **Fixes**: `--fix` (the default outside CI) passes ESLint's `--fix` and reports what remains; `--fix false`, the default when `CI` is set, only reports, and a failure on a message that carries a fix names `putnami lint --fix --projects <project>`. The format phase runs no formatter: Prettier, or any other formatter, stays the project's own.
- **Cache**: the lint tasks key `eslint.config.{js,mjs,cjs,ts,mts,cts}`, `.eslintrc`, `.eslintrc.{js,cjs,json,yaml,yml}` and `.eslintignore`, in the project and at the workspace root, besides the project's sources, which include the `.vue`, `.svelte`, `.astro`, `.md`, `.mdx`, `.yml` and `.yaml` files ESLint plugins lint. A configuration in a directory between the project and the workspace root, or a file a configuration imports from outside the project, is not keyed: keep the configuration in the project or at the root. An `eslint.config.*` in a directory above the workspace root, which ESLint's search can reach, is a machine file: its content is in the key of every lint task.
- **Settings**: `ESLINT_USE_FLAT_CONFIG` is a setting of the ESLint tasks, written in `options["@putnami/typescript"].environment`; a different value in your shell stops the run and names the line to write.
- **Batching**: in a batch, the Biome projects share one Biome invocation and the ESLint projects run their own ESLint in parallel, up to the task's CPU budget; each result belongs to its project, and an ESLint that cannot start fails its project alone.

The skip guard runs the same way for both linters.

## Pipeline

```text
--fix false (no-fix, read-only):   check (format + lint, one scan)
--fix true  (writer):              format ──→ check
```

### No-fix path (read-only)

`putnami lint . --fix false` — the default when the `CI` environment variable
is set, so a CI run writes no source — runs a single `biome check` invocation that applies both the formatter and the linter in one
scan of the project source files. This replaces the earlier two-phase pipeline
(`biome format` followed by `biome lint`), which scanned and parsed the same
files twice. Collapsing to one pass is iso-functional — the same formatting and
lint rules are enforced — while roughly halving the per-job I/O and parse cost.

Unsorted imports do not fail this pass (`--enforce-assist=false`): Biome reports
them at info level, which the default `warn` diagnostic level leaves out. The
fix path sorts them.

A failed read-only lint that reports a fix the fix path applies — a format
drift, unsorted imports, a Biome safe fix, or an ESLint message that carries a fix — ends with an
info diagnostic naming the command that applies it,
`putnami lint --fix --projects <project>`; commit what it writes. A failure
with nothing the fix path fixes, such as a rule with an unsafe fix only, names
no command. The pass reads every diagnostic Biome
reports, so a fix past the `--max-diagnostics` shown still counts.

Every error is shown, since an error is what fails the lint. The warnings and
infos fill what is left of `--max-diagnostics`, in Biome's order, and a last
line counts the ones left out and names the value that shows them all:

```text
4 diagnostics left out (4 warnings): --max-diagnostics 14 shows every one
```

A lint that only checks leaves out of Biome's targets what Putnami writes at
the project root: `putnami.json`, `.gen`, `.putnami`, and a `tsconfig.json`
that only extends the workspace root's, as an import writes it. The
repository's Biome configuration never formatted those files, and a lint that
writes nothing cannot bring them to it; the fix path formats `putnami.json` and
that `tsconfig.json`. No lint gives Biome the `.gen` and `.putnami` of a project
root, and neither the Biome nor the ESLint tasks key them: other tasks write
them, and a lint that
rewrote them would move their outputs after they ran, so the next run of the
unchanged workspace would run again. The workspace's `.gitignore` lists `.gen`,
as `putnami init` writes it. For the same reason, no lint, Biome or ESLint,
reads or rewrites the files a build commits into the project at their default
place: `schema/http-routes.json`, `schema/capabilities.json`,
`schema/openapi.json`, `schema/config.json` and `schema/config.jsonschema.json`.
The build writes them in its own layout, and a lint that formatted them with
another rule set would rewrite them after every build. An import
from Nx, Turborepo, Rush or moon writes `fix: false` in
`options["@putnami/typescript:lint"]` of each project whose lint script it
moves and that passes no write flag, so that the moved lint only checks, as
the script did.

### Fix path (writer)

`putnami lint .` (`--fix true`, the default outside CI) keeps the format and
lint phases separate:

1. **Format** — `biome check --write --linter-enabled=false` formats the files
   and applies the assist actions the configuration turns on. The built-in
   configuration turns on `organizeImports`, which sorts the imports and
   exports of each block, without moving any across a side-effect import such
   as `import './setup'`. To keep the order you write, set
   `"assist": { "actions": { "source": { "organizeImports": "off" } } }`, or
   `"assist": { "enabled": false }`, in `biome.json`.
2. **Check** — `biome lint --write` applies the safe lint fixes, which never
   change what the code means. Biome's unsafe fixes can: the one for
   `noNonNullAssertion` turns `match![1]` into `match?.[1]`, whose type
   includes `undefined`, and a call that type-checked no longer does. They
   apply only with `--unsafe-fixes` (`biome lint --write --unsafe`). An ESLint
   project's `--fix` has no unsafe class and ignores the flag.

Each phase names the files it rewrote, whatever `--max-diagnostics` says, in
a summary that every output mode prints, even when the lint passes, and in a
batch of several projects as in a run of one. It names the first 500 and
counts the others:

```text
lint --fix rewrote 1 file in web; review the change and commit it:
  packages/web/src/index.ts
```

Biome reports how many files it wrote, not which, so the phase compares the
size and modification time of the files it gives Biome before and after the
run. It does not watch `node_modules`, `.git` or `.putnami`, nor follow a
symbolic link, and a run that Biome does not finish, such as one that times
out, names nothing. An ESLint project's names come from ESLint's own report
of the files it fixed.

In one run, the tasks that read the project's sources, such as `test` and
`build`, run after this writer path, so `putnami lint,test,build` checks the
tree it leaves.

All lint phases key their cache on every project file type Biome can rewrite,
not only `src/`. This includes tests and project-root files, so a cache result
cannot let another worktree skip a required fix outside `src/`.

### Skip guard

A focused test can stop other tests from running, and a test skipped for no
reason, or because it is flaky or fails on CI, hides a failure. The skip guard
refuses both. It runs in the read-only `check` pass and in the writer's
`check` phase, never in the format phase, over the project's test files
(`*.test.*`, `*_test.*`, `*.spec.*`, `*_spec.*` with a `ts`, `tsx`, `js`,
`jsx`, `mts`, `cts`, `mjs` or `cjs` extension).

| Form | Result |
|------|--------|
| `.only(`, such as `test.only(`, `test['only'](` or `describe.each(cases).only(`, and `fit(` or `fdescribe(` | error |
| `.skip(` outside a guard, such as `it.skip(` at the top of a suite or `const later = test.skip`, and `xit(`, `xtest(` or `xdescribe(` | error |
| `.skipIf(`, `.if(`, or a guarding `if`, `case`, `&&` or ternary whose condition names CI or flakiness, at any depth, such as `describe.skipIf(!!process.env.CI)`, `process.env.CI && test.skip(`, `(isFlaky ? test.skip : test)(` or a `describe` inside `if (isCI)` | error |
| `.skipIf(<condition>)` or `.if(<condition>)` with any other condition, such as a platform (`process.platform`) or dependency check | allowed |
| `.skip(` inside an `if` block, a `switch`, a ternary, or after `&&`, when the condition does not name CI or flakiness | allowed |
| `.skip(` in the `else` branch of any condition, the second branch of a ternary, or after `\|\|` or `??`: the skip runs when the condition is false, as in Go | allowed |
| `.skip(` or `.only(` on something that is not a test API, such as a query builder's `qb.skip(20)` | allowed |

The guard walks out from each skip through every condition that holds it,
not only the nearest one: `isCI && (onWin && test.skip(...))` and
`if (isCI) { describe('a', () => { it.skip(...) }) }` are refused. A case
label counts for every statement of its clause and for the clauses that fall
through into it, up to a `break`, `return`, `throw` or `continue` that
always runs. The guard reads tokens, not a syntax tree: a case clause
that ends only in both branches of an if-else, or inside a try block, reads
as falling through into the next clause.

The guard does not judge what a condition checks: any condition that does not
name CI or flakiness counts as a guard. A `.skip(` or `.only(` is a test API
when its chain starts at `test`, `it`, `describe`, `suite`, `bench`,
`context`, `specify` or a name ending in `Test`, or when the call registers a
named case (a string name followed by a body). A string key reads the same
member: `test['skip']` is `test.skip`, and `test.skip?.(`, `test.skip!(` and
`test.skip<Ctx>(` are calls. An uncalled `test.skip` or `test.only` that is handed on to
register tests (assigned, returned, or chosen by a condition, as in
`const later = test.skip`) is the API itself, so the guard reads it too. An
argument such as `expect(test.skip)`, an assignment to `test.skip`, and
`typeof test.skip` are not read.

The test name is not a skip reason, so only the condition is read for CI or
flakiness. The guard reads tokens, not types: comments, strings, template
literals and regular expressions never match. It does not parse JSX text, so
an apostrophe in JSX text reads as a string to the end of its line. It skips
`node_modules`, `dist`, `out`, `vendor`, dot directories and nested projects,
and reads every other test file under the project, whether or not git ignores
it: those are the files the lint's key holds, since the key's file walk
follows no ignore rule either. So the guard starts no git, and building the
project into `dist` or `out` does not move the lint's key; an output directory
of another name is in the key, and the guard reads the test files compiled
into it.

A skip or focus that stays on purpose carries a reviewed exception, on the same
line or on a comment line of its own just above:

```ts
// putnami:allow-skip this case proves that specTest.skip registers a skipped case
specTest.skip('direct skipped case', binding, () => {});
```

The lint reports each reviewed exception as a warning, so the review stays
visible. An exception without a reason is an error.

The built-in Biome preset turns Biome's `noSkippedTests` rule off. That rule
warns on every skip, guarded or not, and its fix removes `.skip` when lint
writes, which turns a platform-guarded skip into a test that runs everywhere.
The skip guard replaces it. The writing pass also skips `noSkippedTests` and
`noFocusedTests`, so a workspace `biome.json` written before this change, or a
workspace where Biome turns `noFocusedTests` on for a test framework
dependency, never has `.skip` or `.only` removed. To drop the remaining
read-only warnings in such a workspace, set
`"linter": { "rules": { "suspicious": { "noSkippedTests": "off" } } }` in its
`biome.json`.

To turn the guard off for a workspace, set the option in `putnami.workspace.json`:

```json
{ "options": { "@putnami/typescript:lint": { "skip-guard": false } } }
```

The same key in a project's `putnami.json` turns it off for that project.

### Documentation links

`lint` checks no documentation link. The workspace's link check is
`@putnami/sdd`'s `docs-links-validate`, one task for the whole workspace, run
by `putnami validate`; it is keyed on the documents it reads, so an edit to a
source file does not rerun it. See
[Validation jobs](../../../tooling/sdd-extension/doc/02-validation-jobs.md).
The rule itself is documented in the
[extension SDK](../../../tooling/extension-sdk/docslinks/README.md).

### Nested projects

A subdirectory that holds its own `putnami.json` is a nested project, and
linting its parent never reads or rewrites it, within the limits below. When a project contains nested
projects, Putnami gives Biome the project's other files and directories instead
of the project root, still in one invocation; a project without nested
projects is passed as its root. Each nested project is linted by its own
extension, so a Go client generated under `clients/go` keeps the formatting of
its own toolchain. The scan for nested projects enters hidden directories but
skips the directories the cache key never reads (`node_modules`, `.git`,
`.putnami`, `out`, `dist` and `vendor`), which Biome receives whole. It does not
follow a symbolic link: Biome receives the link and may follow it. A
subdirectory the scan cannot read is passed to Biome whole, as before.

### Source mutation is declared, not inferred

The split between the read-only pass and the writer phases is stated in the
manifest rather than discovered after a job runs: the two writer tasks
(`lint-format`, `lint-check`) declare `mutatesSources` together with the
project-scoped `sources` write resource the planner serializes conflicting jobs
on, and the read-only task (`lint-all`) declares neither. None of the three
produces output files. That declaration is what lets the planner and the cache
know *before* a job runs that its inputs may not survive it.

After each successful writer phase, Putnami recomputes its keyed project-source
digest. An already-clean phase keeps the same digest and becomes a normal warm
cache hit; a phase that changed keyed sources is marked non-restorable, so
another worktree cannot receive green without applying the edits.

### Multi-project batching

When several selected projects use the same Biome configuration and become
ready together, Putnami sends their roots through one Biome invocation. The
read-only path performs one combined check for the group; the writer path
performs one format invocation for the group, waits for it to finish, then
performs one lint-fix invocation for the group.

Diagnostics and outcomes are attributed back to their project paths, and the
configured `--max-diagnostics` limit is applied independently to each project.
Cache lookups and entries also remain independent, so a warm project can hit
while a changed peer runs in the same dispatch. Projects that resolve different
configuration files, and extensions without the batchable task trait, continue
to run separately.

## Configuration Resolution

Biome configuration is resolved in this order:

1. **Project root** — `biome.json`, else `biome.jsonc`, in the project root
2. **Workspace root** — `biome.json`, else `biome.jsonc`, in the workspace root
3. **Extension default** — `config/biome.json` in the installed TypeScript extension

The first file found wins; in one directory, `biome.json` wins over `biome.jsonc`, as in Biome itself. To customize, place a `biome.json` or a `biome.jsonc` in your project or workspace root. A project migrated with its own `biome.jsonc` keeps linting with it.

A project file that declares `"root": false` is nested in the workspace's: Biome runs with the workspace configuration, finds the project's file itself and applies it to the project, so the workspace's `.gitignore` still holds. Its `extends` may be `"//"`, the workspace configuration whatever its name.

When a project lints with Biome, `putnami deps install` materializes a workspace `biome.json` with the rules shipped by the resolved TypeScript extension when the workspace root holds neither a `biome.json` nor a `biome.jsonc`, and marks it as the workspace-root configuration. It keeps the shipped file's layout, which is Biome's own, so the workspace's `biome check .` passes it unchanged. It preserves an existing workspace configuration byte-for-byte, writes no `biome.json` beside a `biome.jsonc`, and stops with an explicit error if the installed extension default cannot be read, so every project resolves one stable workspace configuration.

### Folders left out by default

A Biome lint, fixing or checking, never gives Biome the `public/` folder at a project root: the project serves those files as they are, such as a vendored stylesheet that must stay byte-identical to its upstream copy, so they are neither reported nor rewritten. A project opts in when the configuration it lints with names `public` in an entry of its `files.includes` that is no exclusion, such as `"files": { "includes": ["**", "public/**"] }` in its own `biome.json`; a configuration that only overrides rules does not opt in. Biome also never reads `.gen`, `.putnami`, a nested project or the files a build commits (see [No-fix path](#no-fix-path-read-only)). An ESLint lint keeps its own ignores.

## Biome Resolution

A Biome lint needs Bun and no Node.js on the host; only an [ESLint](#eslint) lint runs on Node. It looks in the nearest `node_modules`, from the project up to the workspace root, and starts the first of:

1. **The native executable** of the platform package installed for the host: `@biomejs/cli-<os>-<arch>/biome`, and the `-musl` package on a musl host. A hoisted install and an isolated install are both read.
2. **The launcher** in `node_modules/.bin`, when no platform package is installed for the host. The launcher is a JavaScript file: lint runs it with the Bun the task uses, never with a `node` from `PATH`.

Without a `node_modules` entry, lint starts the `biome` found on `PATH`.

### Default Configuration

The extension ships a comprehensive Biome config that covers TypeScript, JSON, CSS, HTML, and GraphQL. Key settings:

**Formatter:**
- 2-space indentation, 120-char line width, LF line endings
- Single quotes, trailing commas, semicolons always
- Import ordering: Bun → Node → packages → aliases → paths
- JSON that a tool writes keeps every array expanded: `package.json`, `schema/openapi.json`, `schema/http-routes.json`, `specs.baseline.json` and `*.golden.json`, so lint leaves the bytes their writers emit

**Linter rules (highlights):**

| Category | Key Rules |
|----------|-----------|
| Correctness | `noUnusedImports` (error), `noUnusedVariables` (error); `useUniqueElementIds` off, since a server-rendered form gives its fields static ids for `htmlFor`, `aria-describedby` and tests; a workspace whose `biome.json` was written before keeps its own setting |
| Complexity | `noExcessiveCognitiveComplexity` max 15 (warn), `noExcessiveLinesPerFunction` max 100 (warn) |
| Performance | `noAccumulatingSpread` (warn), `noAwaitInLoops` (warn) |
| Suspicious | `noConsole` (error), `noExplicitAny` (warn) |
| Style | `useFilenamingConvention` camelCase/PascalCase/kebab-case (warn) |

**Test file overrides:**
- `noExcessiveLinesPerFunction` is disabled for `*.test.ts` and `*.spec.ts` files

### Custom Configuration

To override the defaults, create a `biome.json` in your project root. It extends the workspace `biome.json`, the root configuration, so it declares `"root": false`: Biome refuses a second root configuration.

```json
{
  "$schema": "https://biomejs.dev/schemas/2.5.15/schema.json",
  "root": false,
  "extends": "//",
  "linter": {
    "rules": {
      "suspicious": {
        "noConsole": "off"
      }
    }
  }
}
```

## API Reference

### Flags

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--fix` | `boolean` | `true`; `false` when `CI` is set | Auto-fix issues. When `true`, runs the format + lint writer phases, which also sort the imports; when `false`, runs a single read-only `biome check` pass that writes no source and, on a failure that reports a fix, names `putnami lint --fix --projects <project>` |
| `--unsafe-fixes` | `boolean` | `false` | With `--fix`, also apply Biome's unsafe fixes, which can change what the code means |
| `--max-diagnostics` | `number` | `10` | Diagnostics to show, every error included even past this number; a last line counts the others left out |
| `--diagnostic-level` | `string` | `warn` | Minimum severity to report: `error`, `warn`, or `info` |
| `--skip-guard` | `boolean` | `true` | Refuse a focused test and a test skip without a guard. See [Skip guard](#skip-guard) |

### Output

The pass emits structured diagnostics with:
- File path, line number, and column
- Severity (error, warning, info)
- Rule category and description
- Summary counts (errors, warnings, changed/unchanged/skipped files)

## Boundaries

- **Scope**: Formatting and linting TypeScript, JavaScript, JSON, CSS, HTML, and GraphQL files within a project
- **Out of scope**: Type checking (see [Build](./02-build.md) types phase), custom Biome plugins. Test rules other than the [skip guard](#skip-guard) come from Biome overrides
- **Dependencies**: Bun, and Biome resolved from `node_modules` (walks up the directory tree) or `PATH`; see [Biome Resolution](#biome-resolution). Node.js is needed only by a project that lints with [ESLint](#eslint), which also needs `eslint` in `node_modules/.bin`
- **Extension points**: Override Biome configuration by placing `biome.json` or `biome.jsonc` in project root or workspace root. Use `extends` to inherit the default config.
