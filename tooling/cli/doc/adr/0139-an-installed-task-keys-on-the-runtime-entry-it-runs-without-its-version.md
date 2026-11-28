# ADR 0139 — An installed task keys on the runtime entry it runs, without its version

- **Status**: accepted
- **Date**: 2026-11-28
- **Amends**: [ADR 0133](0133-a-task-keys-on-the-runtime-entry-it-runs.md),
  whose consequence "published extensions keep their tree digest" this
  replaces
- **Scope**: `@putnami/cli` (`internal/jobs/cachekey`: the installed
  implementation digest), `@putnami/extension-sdk` (`runtimeinfo`), the
  extension runtimes this repository publishes, `@putnami/repository-checks`

## Context

Every key names the implementation of the extension that runs its task
([10-caching.md](../10-caching.md#extension-implementation)). An installed
extension is named by the digest of its installed tree, without the version
metadata of its manifests. That digest moves when any byte of the archive
moves, and two things move bytes at every release even when no handler
changed:

- Most extension runtimes published here link their version
  (`options["@putnami/go"].version-var`) and build with Go's default
  `buildvcs`, which stamps the commit. Built at one commit with
  `-trimpath`, the `@putnami/sdd` runtime has two hashes for 0.6.1 and 0.6.2
  when stamped, and one hash for both when it reads its version from its
  manifest and builds with `-buildvcs=false`. Only `@putnami/go` and
  `@putnami/typescript` were built that way.
- The tree digest covers every executable of the runtime, so a release that
  changes one runtime entry, such as the Go codegen entry, re-keys every task
  of the extension. ADR 0133 narrowed that for workspace-local extensions only.

Workspaces move all `@putnami/*` pins together. On Putnami Cloud's repository
(140 projects, 1,919 tasks, 8 pin bumps), the first run of a bump hits 0.08
of the cache, against 0.52 for its neighbours.

## Decision

### An installed task keys on the executable it runs

```mermaid
flowchart LR
  tree["installed tree"] --> rest["every file except the runtime's executables,<br/>manifest versions removed"]
  tree --> exe["executables: main and each runtime entry"]
  exe --> run["SHA-256 of the executable the task runs<br/>(its runtimeEntry, or main)"]
  exe --> hook["SHA-256 of main, when a hook runs it"]
  rest --> key["implementation digest"]
  run --> key
  hook --> key
```

For an installed extension that declares a runtime, the implementation digest
of a task is:

- the installed-tree digest of every file but the runtime's executables: the
  main executable and each `runtime.entries` executable, at their declared
  paths with the platform's executable suffix. It still removes the version
  metadata of the two manifests;
- the SHA-256 of the executable the task runs: its `runtimeEntry`, or the main
  executable;
- the SHA-256 of the main executable too when a lifecycle hook of the
  extension runs it, as in ADR 0133.

Only a runtime that declares `compiledInputs` sets another entry's executable
apart from a task: that declaration is the author's statement, under ADR
0133, that a task runs its own executable and no other. Without it, every
executable of the runtime stays in every task's key, since a task could run
another entry by path.

An extension without a runtime, or whose declared executable is missing from
its tree, keys on every file, as before.

The CLI derives these digests from the installed bytes and records them in
one record beside the artifact-store entry, per archive digest, under a new
schema tag. A later run reads the record; a tree outside the store is digested
again on each run, as before.

### Why it is sound

It is ADR 0133's rule applied to the installed tree: what a task runs is
exactly its executable's bytes, and everything it can read beside them from
`{extensionRoot}`, such as a lint configuration, a prepare script or a
template, is a file of the tree and stays in the key. Another entry's
executable leaves it only under `compiledInputs`, which states the task does
not run it.

The version leaves the key, as it already did for the installed tree. A task
whose output records the version of the extension that produced it replays
the version of the run that filled the entry. No cached first-party task
records it; a task that must should declare its own input for it.

### An extension runtime does not link its version

A runtime that needs its version reads it from the manifest it is installed
under, at run time (`runtimeinfo.ExecutableVersion`). Every extension runtime
of this repository does, and builds with `buildvcs: false`, so its bytes move
only when its code does. A repository check holds every extension project
here to both. A third-party extension that keeps stamping its version still
works; it only re-keys its tasks at each release.

## Consequences

- A pin bump re-keys only the tasks whose executable, or a file of their
  extension tree other than an executable, changed. An extension that did not
  change keeps every key.
- A release that changes only the codegen entry of `@putnami/go` re-keys only
  the tasks that run it once the packaged main executable leaves the codegen
  out. Today the archive builds `compiled/putnami-go` without the
  `putnami_runtime_main` tag, so the main executable links the codegen too and
  such a release still re-keys every task of the extension. Building it with
  the tag is a packaging change of its own.
- Documentation inside an archive (`README.md`, `AI.md`, `doc/`, `specs/`,
  `framework-docs/`) is still a file of the tree: a release that changes it
  re-keys every task of the extension. Narrowing that needs a declaration of
  the archive paths no task reads, a separate decision.
- The first run after this change misses every task of an installed extension
  once, because the digest changes schema.
- The bytes hashed are the bytes the tree digest already hashed, once per
  archive.

## Rejected alternatives

- **The archive publishes each entry's digest.** The CLI already reads every
  byte of the installed tree once per archive to digest it, so a published
  digest saves no work. It adds a manifest member, a contract rung, and a
  claim the CLI would have to check against the bytes.
- **Keying on the executable alone.** Tasks read files beside it from
  `{extensionRoot}` (`config/.golangci.yml`, `config/biome.json`,
  `bin/prepare`); leaving them out serves a stale result when one changes.
- **Dropping `version-var` alone.** The default `buildvcs` stamps the commit
  (`vcs.revision`), so the bytes still move at every release.
