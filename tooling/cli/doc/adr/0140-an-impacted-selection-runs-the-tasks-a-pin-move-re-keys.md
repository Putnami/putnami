# ADR 0140 — An impacted selection runs the tasks a pin move re-keys

- **Status**: accepted
- **Date**: 2026-11-29
- **Scope**: `@putnami/cli` (`internal/workspace`: the impacted selection;
  `internal/jobs/cachekey`: the installed implementation digest;
  `internal/extension`: admitting an archive without installing it),
  `@putnami/cli-model` (`workspace`: the `extension-pin` seed)

## Context

`--impacted` maps the changed files onto the tasks that read them
([ADR 0044](0044-selection-is-task-level.md)). The key of a
task also names the implementation of the extension that runs it: for an
installed extension, the digest of its tree without the runtime's executables
and the digest of the executable the task runs
([ADR 0139](0139-an-installed-task-keys-on-the-runtime-entry-it-runs-without-its-version.md)).

A pin move changes that implementation and no project file. The only changed
path is `putnami.lock.json`, which only the tasks that declare it as an input
read. On Putnami Cloud's pin-bump commit (`@putnami/go` and
`@putnami/typescript` 0.5.1 to 0.6.0), `--impacted` planned 555 tasks over 139
projects against 1,705 for `--all`, and left out every build and test step the
new extensions re-key: `agency-api:build~@putnami/go~describe` keys on
`sha256:6abf5f49…` at the base and `sha256:b48bebfb…` at the bump. Only a full
run found 36 stale route inventories and 16 `tsconfig.json` files with a
removed option.

The rule that must hold is the one of ADR 0139: a task whose key moved runs,
or is served under its new key, before the change merges; a task whose key did
not move need not run.

## Decision

### A pin move seeds the tasks whose implementation digest moved

```mermaid
flowchart TD
  diff["diff changes putnami.lock.json"] --> pins["extension entries:<br/>base lock vs tree lock"]
  pins -->|"version, manifest hash or<br/>this platform's archive digest moved"| ext["moved installed extension E"]
  ext --> head["tree side: E as installed"]
  ext --> base["base side: archive under the base digest<br/>in the artifact store, or downloaded<br/>and verified, never linked"]
  head --> cmp["per runtime entry a task runs:<br/>ADR 0139 digest, base vs tree"]
  base --> cmp
  cmp -->|"moved"| seed["extension-pin seed: the tasks of E<br/>on that entry, where a command of E<br/>that declares them may run"]
  cmp -->|"unchanged"| none["no seed"]
  cmp -->|"main executable moved,<br/>E answers the workspace probe"| whole["every task of each project<br/>E describes"]
  base -->|"cannot be read"| wide["every task of E,<br/>where it may run"]
  seed --> walk["dependent closure, as a changed file's claim"]
  whole --> walk
  wide --> walk
```

When the diff changes the workspace lock, the selection reads the extension
entries of the lock at the diff base and in the tree. An entry moves when its
version, its manifest hash or its archive digest for this platform differs.
For each moved extension the run loaded as installed:

- **The tree side** is the installed tree the run keys on.
- **The base side** is the archive the base lock pins for this platform: the
  artifact-store entry under that digest, or, when the store lacks it, the
  archive downloaded from the base pin and verified against that digest before
  it is admitted. Admitting it never repoints the workspace's link to the
  extension: the install stays the tree's.
- **The comparison** is ADR 0139's digest. For each runtime entry a task of
  the extension runs (the main executable, or a named entry), the selection
  derives the entry digest on both sides with the tree's runtime declaration.
  That declaration is the base's too whenever the comparison can say
  "unchanged": the tree digest covers both manifests, version aside.
- **The seed** is the tasks of the extension whose entry digest moved, in each
  project where a command of the extension that declares them may be planned.
  It is a seed of its own kind, `extension-pin`, whose `Via` names the
  extension, closed under the tasks of the project that depend on them, and
  it propagates through dependency and contract edges exactly as a changed
  file's claim on those tasks does.
- **The probe.** Every key of a project carries its metadata digest, which
  holds the answers of the workspace probe, and the main executable answers
  it. When that executable may have moved (the comparison says every task, or
  names the main executable) for an extension whose tree or base declares a
  workspace provider, each project it describes is seeded whole: one that
  carries its metadata block, names it among its extensions or dependencies,
  or may run one of its tasks, as a project of an extension declared for the
  whole workspace does where its activation files are. Every task of such a
  project runs, another extension's included. A move confined to another
  runtime entry, such as the Go codegen entry, keeps the seed per task.
- **The runtime of an in-workspace extension.** A pin moves no file such an
  extension prepares its runtime from. A pin seed's tasks do not count toward
  that runtime, and a project only pins seeded is no seed to the runtime
  comparison of [ADR 0103](0103-an-unchanged-extension-runtime-reaches-no-consumer.md):
  when its runtime compares unchanged, its consumer edge is cut; when it
  cannot be compared, the edge fires. A file the change edits in the
  extension makes it a seed again, never cut.

An extension added by the change has no base side; it seeds every task of
the extension where it may run, and every project it describes when it
declares a workspace provider. One whose base archive or base lock cannot be
read (no digest for this platform, a failed download, a run a runner provider
executes on another platform) has no comparison: it may have declared a
provider at the base, so it seeds every project it describes whole. An extension the change removes runs
no task. A workspace-local extension is not a pin: its runtime moves with its
files, which [ADR 0103](0103-an-unchanged-extension-runtime-reaches-no-consumer.md) already compares.

### Why it is sound

The digest compared is the one the key carries, derived the same way from the
same bytes, so a task left out has the same key at the base and in the tree.
The other parts of a key that an extension's pin moves are covered: a
manifest change moves the tree digest, which re-keys every task of the
extension, and the probe's answers re-key the projects it describes, which
the probe rule selects whole. A comparison that cannot be made selects wide,
so a failure costs runs, never a stale gate.

### The base digest comes from the base lock, not a plan of the base tree

The base lock names the archive, and the archive is all the digest reads. A
plan of the base tree would load and plan the whole base workspace to read the
same two digests per extension, and it still needs the base archive on disk.
Measured at `ccd41da0` on a 4-core Linux container, `./putnamiw
lint,test,build,validate --all --dry-run`, which plans this repository's
1,759 tasks, takes 3.9 s, 4.1 s and 4.0 s on three warm runs. The lock
comparison reads one file at the base and digests at most two archives per
moved pin, and the store records each archive's digests after its first read
(ADR 0139).

## Consequences

- A pin bump's impacted gate runs the build and test steps the bump re-keys,
  where only a full run caught them before. On a fixture workspace of three Go
  and three TypeScript projects whose pins move from `latest` (0.5.0) to
  `canary` (`@putnami/go` 0.6.0 at `819c8a9b`, the CLI commit of Putnami
  Cloud's bump), `lint,test,build,validate --impacted --dry-run` plans 41 of
  the 70 tasks of `--all` before this change, none of the 29 Go tasks among
  them, and all 70 after it: each moved archive changed files beside its
  executables.
- A pin move whose handlers are byte for byte the same, the case ADR 0139
  made keep its keys, selects nothing more.
- The first selection against a base whose archive this machine never
  installed downloads it once; later selections read the store.
- Toolchain pins stay a gap this decision does not close: a task that runs
  a toolchain keys on the lock's entry for it (`CacheToolchainVersion`), so a
  lock change that moves only a toolchain pin re-keys tasks `--impacted` does
  not select. Selecting them, by the toolchains each task declares, is a
  follow-up of its own. The CLI pin is out of this decision.
- A project the moved probe stopped answering for, and that runs none of
  the extension's tasks, is not found: the base's answers are not on record.
  Comparing the probe answers of the two archives would close it, and
  narrow the whole seeds to the projects whose answer moved.
- A bump that also moves a toolchain pin re-keys what that toolchain builds,
  such as the runtime of an in-workspace extension a Go toolchain compiles;
  that falls in the toolchain gap above.
- Until the main executable leaves the codegen out (ADR 0139), a Go release
  moves the main executable, so a `@putnami/go` bump selects every project it
  describes whole. The selection narrows to the codegen tasks once a release
  moves only that entry.
- A runner-executed request selects every task of each moved extension, as it
  compares no runtime (ADR 0103).

## Rejected alternatives

- **Selecting every task of a moved extension.** It is sound, but it re-runs
  every task of an extension whose handlers did not change. ADR 0139 measured
  that cost on Putnami Cloud's repository (140 projects, 1,919 tasks, 8 pin
  bumps): keying every task of a moved extension, the first run of a bump hit
  0.08 of the cache, against 0.52 for its neighbours. Selecting them all would
  run those misses in every bump's impacted gate.
- **A plan of the base tree.** See above: the cost of a whole second plan for
  two digests per extension.
- **Selecting per project whatever moved.** A `@putnami/go` release that
  moves only its codegen entry would select every TypeScript task of every
  mixed project, though no key of them moved; the seed names tasks unless the
  probe's answers may have moved.
