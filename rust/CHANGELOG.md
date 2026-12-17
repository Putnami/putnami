# Changelog — rust

## 0.7.1 — 2026-12-17

### Fixes

- fix(go): key every file a Go test reads in its test task (a372b7a)
- fix(stacks): --docker-load loads the image on a cache hit too (2118a25)

## 0.7.0 — 2026-12-15

### Breaking

- feat(stacks)!: Rust, Ruby and PHP declare the environment their tools read (c0fa8ea)
- perf(sdd,stacks)!: evidence tasks are keyed on what they read (5688768)

### Features

- feat(stacks): a passed JUnit or TRX case proves the check it is named after (9c024ea)
- feat(contributor): only a check carries authority, and every project keeps only checked rules (1c44302)

### Fixes

- fix(go): sync writes only the module-local replaces tidy reads (92af3fc)

### Performance

- perf(cli): an edit inside a nested project reaches only the enclosing tasks that read it (7a6ff11)
- perf(extension): a moved extension pin re-keys only the tasks that read it (5022edc)

### Other

- docs(specs): the language extension specs read in two minutes (30a17c5)
- docs(extensions): the language extension specs read faster (5939257)
- docs: align the site and the docs with the 0.6 release (3c5c494)

## 0.6.2 — 2026-12-07

No conventional commits since the previous release of rust.

## 0.6.1 — 2026-12-06

No conventional commits since the previous release of rust.

## 0.6.0 — 2026-12-04

### Features

- feat(extension): a toolchain probe declares how its binary names itself (5f24485)

### Performance

- perf(cli): a pin bump keeps the keys of the tasks whose handler did not change (dafa4dc)
- perf: every tool a job starts honors its CPU budget (9c3e269)
- perf: sdd, python, clientgen and rust jobs read the tree from their context (cf5cfda)
- perf(cli): the scheduler computes a job's batch key once (1475337)

### Other

- chore: Windows support is suspended until users ask for it (dd910a1)

## 0.5.0 — 2026-11-24

### Features

- feat(features): a root may hold one file per feature, and a requirement text may be an array of sentences (0ee3222)
- feat(stacks,integrations): shared core helpers, one command surface, pinned SDKs and the Android SDK opt-in (de53a45)
- feat(putnami.dev): publish the stack and monorepo tool references (f59d1d8)
- feat(cli): putnami init declares and detects every language (6377670)
- feat(rust): fetch, install and upgrade crates, run cargo offline, filter tests and check doc links (38d64ce)
- feat(rust): run, serve, package and publish a crate (fd82747)
- feat(stacks): @putnami/dart runs Dart and Flutter packages as Putnami tasks (9feea7b)
- feat(stacks): @putnami/java runs Java and Kotlin with Gradle and Maven components (b67430d)
- feat(php): add the workspace, serve, run, upgrade, package and publish commands (8646ee6)
- feat(stacks): @putnami/rust covers a typical Rust repository with no override (5802aab)
- feat(stacks): a shared stack core, and @putnami/rust runs Cargo crates as Putnami tasks (26f9803)

### Fixes

- fix: specs, ADRs and docs say what the code does, and the projects set aside are declared (b3178a1)
- fix(cli): a command output directory never holds another project's outputs (27565d9)
- fix(extensions): package --port declares no default, so the extensions' flags stay compatible (86fb618)
- fix(stacks): every stack extension packages a lowercase image name (0c64bd1)

### Other

- test(extensions): an image test never runs the developer's Docker credential helper (540e9a4)
- test(java,rust): resolve the fixture roots so the stub-tool tests pass on macOS (9ca8c37)
- build(stacks): publish the stack extensions and tool integrations as archives (886d834)
- docs: correct the adoption and stack-core docs after the review (53a767a)
