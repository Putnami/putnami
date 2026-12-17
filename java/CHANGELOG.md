# Changelog — java

## 0.7.1 — 2026-12-17

### Fixes

- fix(stacks): --docker-load loads the image on a cache hit too (2118a25)

## 0.7.0 — 2026-12-15

### Breaking

- feat(stacks)!: Java, .NET, Dart, Swift and Python declare the environment their tools read (202cb77)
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
- docs: align the site and the docs with the 0.6 release (3c5c494)

## 0.6.2 — 2026-12-07

No conventional commits since the previous release of java.

## 0.6.1 — 2026-12-06

No conventional commits since the previous release of java.

## 0.6.0 — 2026-12-04

### Features

- feat(http-routes): the committed route inventory derives its digest (4826142)
- feat(extension): a toolchain probe declares how its binary names itself (5f24485)

### Performance

- perf(cli): a pin bump keeps the keys of the tasks whose handler did not change (dafa4dc)
- perf: every tool a job starts honors its CPU budget (9c3e269)
- perf: sdd, python, clientgen and rust jobs read the tree from their context (cf5cfda)

## 0.5.0 — 2026-11-24

### Features

- feat(features): a root may hold one file per feature, and a requirement text may be an array of sentences (0ee3222)
- feat(stacks,integrations): shared core helpers, one command surface, pinned SDKs and the Android SDK opt-in (de53a45)
- feat(putnami.dev): publish the stack and monorepo tool references (f59d1d8)
- feat(java): build a Gradle or Maven project on a blank machine (3f27e83)
- feat(cli): putnami init declares and detects every language (6377670)
- feat(java): filter the tests and check the documentation links (e91d41d)
- feat(stacks): @putnami/dart runs Dart and Flutter packages as Putnami tasks (9feea7b)
- feat(stacks): @putnami/java runs Java and Kotlin with Gradle and Maven components (b67430d)

### Fixes

- fix: specs, ADRs and docs say what the code does, and the projects set aside are declared (b3178a1)
- fix(cli): a command output directory never holds another project's outputs (27565d9)
- fix(extensions): package --port declares no default, so the extensions' flags stay compatible (86fb618)
- fix(stacks): every stack extension packages a lowercase image name (0c64bd1)
- fix(extension-sdk): publish --docker honors --docker-registry (5fc22d4)
- fix(python,java): plan the image package step of a release-set member (2b2042d)

### Other

- test(java,rust): resolve the fixture roots so the stub-tool tests pass on macOS (9ca8c37)
- build(stacks): publish the stack extensions and tool integrations as archives (886d834)
