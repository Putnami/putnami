# ADR 0016 — A test run keys on the JavaScript its dependencies emit

- **Status**: accepted
- **Scope**: `@putnami/typescript` (`typescript/extension`): the `build-emit`
  task (`internal/emit`) and the dependencies of `test-run` in the `test`
  pipeline
- **Applies**: the artifact input of [CLI ADR 0043](../../../../tooling/cli/doc/adr/0043-a-cross-project-carrier-task-keys-only-on-what-it-reads.md),
  as amended for artifact inputs

## Context

A TypeScript package exports its `src/*.ts`, and Bun runs a dependent's tests
against those sources. Bun strips types and comments before it executes a
module. Yet `test-run` folded the keys of `^tsc`, `^tsc-auto` and its own
`generate`, and those keys read every file of each dependency. A type-only or
comment-only edit in a library therefore reran every dependent's tests.

Measured on this repository: after an edit in `@putnami/runtime`, which has 28
direct TypeScript dependents, `putnami test --tag ts` reran 29 `test-run`
tasks, 132 to 142 task-seconds, whether the edit was to a body, a type, a
comment or an export. Of the last 600 commits on `main`, 80 touch a library's
`src/` outside tests. In 5 of them, every touched file emits the same
JavaScript.

## Decision

1. **`build-emit` writes the emit manifest of the project's dependency
   closure, the project included.** The manifest has one entry per file that
   Git does not ignore, less the dependency files decision 5 leaves out, plus
   each member's `.gen` tree minus its build stamp (`.gen/version.json`). The
   stamp names the run's version and commit, so every run writes other bytes;
   the scheduler rewrites it after each restore, and no cache key reads it. `generate-result.json` no longer records the
   project's content hash, for the same reason. The `.gen` paths that
   `generate` cedes to other tasks (the excludes of its `gen` output, such as
   `build-infra`'s `.gen/requirements.json` and `.gen/infra/runtime.json`) are
   left out too, whichever listing names them: those tasks write them in no
   order `build-emit` waits for, so two runs of one tree would otherwise write
   two manifests.
   - A TypeScript module (`.ts`, `.mts`, `.cts`, `.tsx`) is keyed on the
     SHA-256 of the JavaScript that `Bun.Transpiler` emits for it. The
     transpiler gets the compiler options of the tsconfig that governs the
     module, as Bun picks it: the nearest `tsconfig.json`, with its `extends`
     chain merged.
   - Any other file is keyed on its bytes: a tsconfig, a `package.json`, a
     `.sql` file, a JavaScript module.
   - A declaration file (`.d.ts`, `.d.mts`, `.d.cts`) gets no entry, because
     Bun never runs one, unless `BUN_OPTIONS` holds an argument other than the
     kept flags of decision 2: `--conditions` can resolve an export to one.
   - The task's key reads the closure's files, its own files, the workspace's
     `bunfig.toml` and `tsconfig*.json`, the `runner` parameter, the
     `BUN_OPTIONS` environment variable, and its `generate`. It reads each
     closure member's own files and nothing else of the workspace: a `git:`
     pattern's `**` also matches `..`, so its project and closure inputs
     exclude `../**`.
2. **Every narrowing falls back to bytes.** A narrowing that cannot be shown
   to hold keys on bytes, which costs a rerun and never a stale verdict:
   - A module that does not transpile is keyed on its bytes.
   - So is a module whose tsconfig chain reaches a package (`extends:
     "@tsconfig/bun"`), or a config the task's key does not read. Such a
     config is anywhere other than a closure member or the workspace root.
     At the workspace root, the key reads the `tsconfig*.json` files by
     exact name: a config a case-insensitive file system opens under
     another spelling, such as `TSConfig.json` for `tsconfig.json`, is one
     the key does not read.
   - When a config that governs a closure module sets
     `emitDecoratorMetadata`, every module of the manifest is keyed on its
     bytes. tsc then writes each decorated signature's types into the
     JavaScript, resolving them across files, so a type-only edit in one file
     can change what a library tsc compiles runs, which Bun's per-file
     transpile does not show.
   - So is a module whose search for its nearest `tsconfig.json` leaves its
     closure member below the workspace root. The key does not read whether a
     directory between the member and the root holds one, so adding one there
     would change what Bun emits without moving the key.
   - When a `bunfig.toml` of the workspace or of the project itself declares
     a `preload`, every module of the manifest is keyed on its bytes. The same
     applies when `BUN_OPTIONS` holds an argument other than `--smol`,
     `--silent`, or `--define` (or `-d`) with its value after `=`: a preload
     (`--preload`, `-r`, `--require`, `--import`), a bunfig (`--config`) whose
     preload the key does not read, a `--tsconfig-override` under which
     `emitDecoratorMetadata` reads types the transpiler strips, or
     `--conditions`, under which Bun can run a declaration file the manifest
     leaves out. The flags kept act on how Bun runs the emitted JavaScript,
     never on the source text. The same applies when a closure module names
     `Bun.plugin` or imports `plugin` from `bun`, whether Bun transpiles that
     module or runs it as it is (`.js`, `.mjs`, `.cjs`, `.jsx`). In each case,
     code can transform modules before Bun runs them, so what runs is no
     longer only what the transpiler emits. The manifest records the mode and
     the reason. A preload's own file is keyed where a key already reads it:
     the project's sources and tests, a closure member, or a package the
     lockfile pins.
   - A dependency's `bunfig.toml` does not count: Bun reads the `bunfig.toml`
     of the directory it starts in, the project's, and no other. With the
     pinned Bun 1.4.5, a test run in one directory does not run the `preload`
     of a sibling directory whose module it imports, nor that of its parent.
     Until 2026-12-01 a dependency's preload counted too: the one of
     `@putnami/ui`, a test setup, keyed every module of
     `typescript/doc-examples` and `putnami.dev` on its bytes, so a comment in
     `@putnami/runtime` reran their tests (42 s and 11 s on a 4 vCPU machine).
     A plugin that such a preload registers from a TypeScript or JavaScript
     module of the closure still keys the manifest on bytes. The workspace root's
     `bunfig.toml` still counts, although Bun did not read it either: a
     conservative fallback, since no test here needs the narrowing.
   - So is every module of a project whose tests run under Vitest or Jest:
     their transforms (ts-jest with its type diagnostics, Babel, Vite plugins)
     are not Bun's, and may read what Bun strips. `build-emit` resolves the
     runner as `test-run` does, from the `runner` parameter, else the
     project's `package.json` test script, else Bun, and only Bun narrows.
3. **`test-run` folds artifacts, not its dependencies' keys.** Its key folds
   these digests through the artifact input of CLI ADR 0043:
   - the manifest of its project's `emit` step;
   - the `.gen` directory of its own `generate`;
   - the `outDir` of `^tsc` and `^tsc-auto`, which is empty for a package that
     Bun compiles.

   It keeps its own sources and tests as direct inputs, and reads
   `BUN_OPTIONS`, which reaches the Bun process it starts. Both tasks read
   that variable, each for what it decides. `build-emit` alone cannot see a
   flag it keeps (`--define`), which changes what runs while its manifest
   stays the same. `test-run` alone cannot see that a preload makes the emit
   narrowing unsound: the manifest would hold through an edit the preload's
   plugin reads. The keys read that variable by name, not the machine's whole
   environment. A change that leaves every emitted module and every other
   closure file byte-identical reruns no dependent test. A change that alters
   emitted JavaScript reruns every dependent it reaches, and so does a change
   to a file read at run time, to a config or to a manifest.
4. **Type-checking keeps the sources.** `test-types` and `build-tsc` still
   fold their dependencies' keys. A declaration a dependent type-checks
   against still reruns that type-check.

5. **A dependency's file that no test reaches leaves the manifest.** A
   dependent's tests reach a dependency only by importing its modules or by
   reading a file whose path some code spells. A closure member other than
   the project loses the files of these classes, unless a file the manifest
   holds names them:
   - a test module (`*.test.*` or `*.spec.*` with a JavaScript or
     TypeScript extension), a file under the member's
     top-level `test/` or `tests/`, or under any `__tests__/`;
   - `putnami.features.json`, and the top-level `features/`, `specs/` and
     `decisions/`;
   - Markdown (`.md`).

   The project's own files all stay, and so does every `.gen` file, and so
   does the nearest `package.json` of each held module, in its directory or
   above it within its member: Bun resolves the module's `#name` imports
   through that file's `imports` map, and its `type` field says how a `.js`
   module runs. Its literals are then read, so the targets of its `imports`
   join too. One that Git lists but the disk lacks is held as absent, and
   the search goes on above it, as Bun's does. When the member holds no
   `package.json` on the module's path, Bun reads one the key does not, and
   every file of the closure is held. A file is named when a string literal of a held module, JSON file (a
   `package.json`'s exports included) or `bunfig.toml`, a target of a held
   tsconfig's `compilerOptions.paths`, a literal of the workspace root's
   `bunfig.toml`, or a `paths` target of its tsconfigs, designates it. A tsconfig's `include` and
   `exclude` say what tsc checks, not what a test loads, and are not read.
   Literals are read in three passes, all literals, quoted strings alone and
   one-line template literals alone, so a lone backquote on an earlier line
   hides no quoted string or one-line template literal; a part over 4,096 bytes is text, not a path.
   - a relative literal, or a subpath of a closure member's package name,
     that resolves to the file, to the file without its extension (an
     import that omits it or spells `.js`), or to a directory below the
     member's root that holds it: `import '../test/helpers'`,
     `import t from '../doc/t.md' with {type: 'text'}`,
     `new URL('../specs/a.json', import.meta.url)`, `'lib/test/helpers'`;
   - a path of two segments or more that ends like the file or a directory
     holding it, such as `'specs/a.json'` or an absolute path, and the part
     of a relative path after its dot segments, since a read resolves it
     from the working directory (`Bun.file('../lib/specs/a.json')`);
   - the part after a dot segment of a path appended to a computed
     directory, even one segment (`import.meta.dir + '/../specs'`);
   - a single segment with a dot that is the file's name (`'README.md'`);
   - a glob that matches it: relative globs from the literal's directory,
     where every `*` crosses directories, as in `paths` and `exports`
     patterns, which over-keeps a few files a one-level glob would not
     reach; a `paths` target is a path even when it holds only dots and
     wildcards (`"../*"`); other globs match on any tail of the path.

   A named file joins the held files, and its own literals are read in turn
   until no file joins. The rule reads only what a literal spells, never
   the import graph. What it does not read is a computed path: a single
   word (`'test'`, `'/features'`), a dot-only path (`'..'`), a member's root,
   and a glob that starts with `**`, each of which only a computed join
   completes. A test that reads a dependency's file through such a path
   declares it in its project's `test.filePatterns`, which `test-run`'s key
   reads, as `doc-examples` and `templates/proof` do here.
   `ManifestVersion` moves to 2.

   A `paths` alias or a `baseUrl` lets a module name a file that no literal
   spells. Bun resolves it with the config of the importing module: the
   nearest `tsconfig.json`, else `jsconfig.json`, from its directory up, with
   its whole `extends` chain. Only a held module runs, so when the config of
   a held module declares either, or its chain cannot be read within the
   key, every file of the closure is held. The search reads the closure's
   members and the workspace root, whose `tsconfig.json` and `jsconfig.json`
   the key of `build-emit` reads under any letter case. Bun goes on up to the
   file system's root, but the key reads neither a directory between a member
   and the workspace root nor one above the root, and a config created there
   would change what Bun resolves without moving the key. So a search that
   would look there holds every file too: one that leaves its member below
   the root without finding a config, or reaches a root that holds neither
   config. Listing those directories in the key instead cost about 285 ms per
   collection, unmemoized. An `extends` whose file does not exist is read as
   empty, as Bun reads it, when Git would list that file in the member. No
   config here declares either alias, and every TypeScript project here holds
   its own `tsconfig.json` under a root that holds one, so none triggers the
   fallback.

   A `BUN_OPTIONS` argument other than the kept flags of decision 2 holds
   every file as well, declaration files included: a preload can run a file
   no literal names, a `--tsconfig-override` brings aliases the search does
   not read, and `--conditions` can resolve an export to a declaration file.
   No run here sets one.

   Two costs are kept, since each reruns and never serves a stale verdict:
   outside Git, the walk of a member also lists its build outputs, such as
   `dist/`, which no `.gitignore` excludes there; and a dependency's tests
   that write into its own `.gen`, as `@putnami/application`'s write about
   ten files there (`custom-api.proto`, `custom-openapi.json`, `schema/*`),
   add files to its dependents' manifests until its `generate` runs again.

   ```mermaid
   flowchart TD
     F["closure file"] --> P{"of the project,<br/>or a .gen file?"}
     P -- yes --> H["held"]
     P -- no --> C{"test, features, specs,<br/>decisions or Markdown?"}
     C -- no --> H
     C -- yes --> N{"named by a literal<br/>of a held file?"}
     N -- yes --> H
     N -- no --> X["left out"]
     H -. "its literals name more files" .-> N
   ```

6. **The test environment relays what `generate` wrote, not its key.**
   `test-env-up` is keyless, and `test-run` folds what reaches it (CLI
   ADR 0043 and 0097). Its step waited for `generate` and so relayed
   `generate`'s key, which folds `^generate` and reads every source of the
   closure: a comment-only edit in `@putnami/runtime` reran the tests of every
   project that plans the step (`@putnami/database`, `@putnami/analytics`,
   `typescript/doc-examples`, `typescript/bench/dx`, `putnami.dev`), whatever
   the emit manifest said. The step now binds `generate`'s declared `gen`
   output as an artifact, as Go's step binds `describe`'s (go/extension
   ADR 0017). It still waits for `generate`, which reconciles the committed
   `infra/requirements.json`, and its task keys those files through its own
   `requirements` closure input when it starts.

## Consequences

- **Measured gain.** After a type-only or comment-only edit in
  `@putnami/runtime`, `putnami test --tag ts` runs 1 `test-run` (runtime's own
  tests) instead of 29. `test-types` still reruns: 30 tasks, about 235
  task-seconds.
- **No declaration cutoff.** The declarations tsc emits for
  `@putnami/runtime` hold through a body-only or comment-only edit. Keying
  `test-types` on them would still need two things this decision does not
  give:
  - a fold of the declarations of the whole closure, not only of the direct
    dependencies, since a re-export carries a transitive type;
  - a verdict scoped to the project's own files, since a dependent's check
    also reports errors located in its dependencies' sources.

  The amendment below measures it and does not pursue it.
- **Source positions are not keyed.** The emitted JavaScript keeps no line or
  column, so an edit that shifts lines in a dependency does not rerun its
  dependents. Such an edit changes only the positions that a dependency's
  stack trace reports. A test whose verdict reads those positions is outside
  this rule.
- **No-code edits.** With decision 5, a test-file edit in
  `@putnami/web` reruns no dependent's test, where decisions 1 to 4 alone
  reran five. Over the last 960 commits of main, the estimate of dependent
  test runs, against the key before this ADR, moves from +26 % to −11 %.
  `build-emit` still reruns on such an edit, because its key reads every
  closure file; its manifest, which `test-run` folds, does not move. A
  `putnami.features.json` stays held while a closure module names that file
  (`@putnami/application` reads it), so its edits still rerun dependents.
- **Cost of `build-emit`.** One Bun process per project. It hashes every
  closure file and transpiles every closure module: on `@putnami/application`,
  1,789 files and 589 modules take 519 ms. With decision 5, the largest
  closure here, `putnami.dev`'s 4,198 files, takes 2.5 s without the
  transpile, listing and literal reading included, in under 150 MB.
- **How another extension adopts this.** An extension whose tests execute
  transformed sources adopts the cut the same way:
  - it writes a manifest of what runs;
  - it folds that manifest as an artifact;
  - it keys on bytes wherever the transformation is not its own to reproduce.

## Amendment, 2026-12-01: the declaration cutoff is not pursued

Measured at `0cfe03a7` on a Linux x86_64 container with 4 vCPU, after a warm
`./putnamiw test --all`: a body-only edit of `getDescriptionFrom` in
`typescript/framework/runtime/src/error/error.utils.ts`, unique each round,
then `./putnamiw test --impacted --baseline HEAD`, three rounds of 191 to
196 s of wall. Each reran 16 `test-types` tasks, 7.7 to 9.0 task-seconds in
all, against 330 to 378 task-seconds of test steps. The 30 tasks and about
235 task-seconds under Consequences came from another selection,
`--tag ts` after a type-only or comment-only edit, and this record does not
say which type checker ran them. Here it was `bun check`, which the type
checker chooses by default from Bun 1.4.4 on (`internal/build/typecheck.go`):
no project sets `type-checker`, and a `tsc` type check was not measured. A cutoff on the
declarations would save a few task-seconds and no wall, for a fold over the
whole closure and a verdict scoped to the project's own files, so it is not
pursued.
