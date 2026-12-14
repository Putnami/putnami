# Caching

The CLI provides transparent caching for job results and output artifacts. When a job is re-run with identical inputs, the cached result is restored instantly without re-executing the subprocess.

## Cache Architecture

```
~/.putnami/store/<repo-id>/      # machine-global, shared by every worktree of a repo
├── blobs/{hash[0:2]}/{hash}/    # Content-addressed cache entries (the Action Cache)
│   ├── meta.json                # Entry metadata
│   ├── result.json              # Cached job result
│   ├── manifest.json            # Per-file CAS digests for the entry's outputs
│   ├── files/                   # Output artifacts (hardlinks into cas/)
│   └── lastused                 # Last-hit timestamp (drives GC recency)
├── cas/{digest[0:2]}/{digest}   # Raw, deduplicated file bytes (content-addressed)
├── leases/{hash[0:2]}/{hash}.lease # Transient compute/restore ownership + heartbeat
├── tmp/                         # Staging area for atomic writes
└── .lock                        # Advisory lock: publishers/leases (shared) vs GC (exclusive)
```

The cache is content-addressed: each entry is identified by a SHA-256 hash of all inputs that affect the job outcome. Identical bytes across entries (and across worktrees) are stored once in `cas/` and hardlinked into each entry's `files/` tree.

### Store Location & Sharing

The store is **machine-global and per-repo**, not per-workspace. Agentic tools create many git worktrees of the same repo; keying the store by the repo's git common dir (which every worktree of a repo agrees on) lets all worktrees share one store. The first build in any worktree warms the cache for every sibling, and because remote-cache hits materialize into this local store, a remote blob is downloaded **once per machine** rather than once per worktree.

Resolution order for the store root:

1. `PUTNAMI_STORE_DIR` — used verbatim (inherited into nested `putnami` like other `PUTNAMI_*` vars, so a parent run and its children share one store).
2. `~/.putnami/store/<repo-id>` — `repo-id` hashes `git rev-parse --git-common-dir`; non-git checkouts fall back to a hash of the workspace root (still under the global location).
3. `<workspace>/.putnami/store` — last resort when `$HOME` is unavailable.

> **`cacheRoot` is not the store.** The mutable scratch directory handed to jobs/install hooks as `cacheRoot` (and `PUTNAMI_CACHE_ROOT` / the `{cacheRoot}` template var) is `<workspace>/.putnami/cache` — deliberately **per-workspace**. It holds arbitrary non-content-addressed scratch such as job-context temp files. Core leases protect it from reclamation, but do not serialize concurrent writers. A cache with its own cross-process safety contract may opt into a dedicated shared root; the Go compiler/module cache does so below.

### Workspace scratch retention

Scratch is disposable and belongs to a **30-day generation**. The next idle job
execution, install hook, or `putnami cache gc` in that workspace deletes the
whole expired generation. This includes orphaned slots left by deleted, moved,
or renamed projects, without core knowing an extension's directory layout.
An existing scratch root without a generation stamp gets its first 30-day
window when the updated CLI observes it. Expiry also clears still-useful
incremental state; the next use rebuilds it.

There is **no hard byte quota**. Its size is bounded by what installed
extensions write during one generation, plus any deferral while consumers are
active. For example, `go-describe/<project-path>/host-binary` holds one host
binary (about 20 MB) per described project path seen in that window: twelve
paths are about 240 MB, and renames can add slots until expiry. Temporary job
contexts and task-capture directories are normally removed by their owner;
generation expiry also recovers abandoned ones. Unused worktrees are not
scanned by other worktrees and retain their files until used again or removed.

The permanent `<workspace>/.putnami/cache.lock` and `cache-generation` stamp
live outside the reclaimed root. Runs hold a shared lease across all tasks and
output capture; subprocesses inherit a separate lease descriptor, so even a
detached child retains protection after its parent exits. Reaping takes an
exclusive lock without waiting for active consumers, including nested CLI
runs. A continuously running consumer postpones expiry until the root is idle.
Concurrent consumers must use this CLI's lease contract; old CLI versions and
direct writes outside Putnami do not participate.

Normal use does no recursive scan. An expiry pass uses confined, non-symlink-
following deletion with bounded directory buffers; total work scales with the
number of entries and has no hard time budget. Deletion errors warn and leave
the generation expired for retry; an unavailable consumer lock fails execution
closed. Reaping is disabled on platforms without cross-process file locks.
The shared CAS, machine-global extension caches, and per-project pre-build hook
caches outside this root keep their existing lifetimes.

## Cache Key Computation

A cache key is a SHA-256 hash composed of:

```
v9                          ← format version (for compatibility)
+ extension name            ← e.g., "@putnami/typescript"
+ extension version         ← only when the extension has no implementation digest (see below)
+ implementation digest     ← what the extension runs; empty when it has none
+ toolchain                 ← the CLI's Go runtime, each declared runtime toolchain's lock identity, and the answer of each one's settings command
+ runtime identity          ← declared runtime inputs such as hostPlatform or releaseBaseline, absent when none
+ OS class                  ← "windows" on Windows, absent elsewhere
+ source state              ← "unmanaged" where Git does not manage the workspace root, absent inside a repository
+ emptied outputs           ← ids of the outputs emptied before the task executes (a required directory, an optional one under the command-output directory, or an optional project or workspace directory or file that declares emptied), absent when none
+ task name                 ← e.g., "build~transpile"
+ task contract digest      ← the task's declaration in the manifest
+ project name              ← e.g., "my-app"
+ project metadata digest   ← provider-owned project metadata
+ publish version           ← full version incl. commit suffix, only for version-bearing tasks (see Version-Aware Tasks)
+ task params hash          ← resolved task inputs plus owning-command flags
+ file content hash         ← SHA-256 of source files matching patterns
+ generate assets hash      ← path and content of each generate asset the project declares, absent when none
+ env vars hash             ← values of declared environment variables
+ upstream hashes           ← cache hashes from dependency tasks
```

Apart from a build stamp that a generate asset copies into the output, no input
names the commit, the branch, the checkout directory or the base version of the
project's release line. Two runs on one tree compute the same key, whatever
tags their checkouts hold, except for a task that declares the release
baseline (see [Release Baseline](#release-baseline)). A pull request and the
commit its squash merge puts on the main branch share their entries, and so do
two checkouts of one commit in two directories. Otherwise the commit reaches a key
only through the publish version, for a task that opts in (see
[Version-Aware Tasks](#version-aware-tasks)). A task the cache can serve reads
a line's version only when its key carries it. Every other cached task reads
base version `0.0.0` and no commit in its job context, and the build stamp's
`capabilityPackages` name every package at `0.0.0`.

### Release Baseline

A task whose verdict compares the working tree with its version line's last
release, such as the Go `validate-api` check, declares the `releaseBaseline`
runtime input. Before the task runs, the CLI reads the project's baseline from
git and adds it to the key:

- the repository state: no work tree, no commit, a shallow clone, no release
  of the line, or tagged;
- the line's tag pattern, and for an untagged line whether the repository has
  a tag of another line;
- the tag of the line's last release, which is its highest release tag that
  HEAD reaches, and the tree that tag holds at the project
  directory;
- whether a commit since that tag that touches the project declares a breaking
  change.

The baseline names no commit HEAD reaches. A branch and its squash merge share
the key when they hold one tree and declare the same break. A new tag, other
content at the tag, a changed breaking marker or a shallow clone moves it, and
so does a squash title that adds or drops the breaking marker (`!` or a
`BREAKING CHANGE:` footer): the verdict reads that marker. A git failure leaves
the task without a key, so it runs uncached. One run reads each project's
baseline once, so a tag created during the run is seen by the next run.
What does not depend on the project, the repository's state, HEAD and its
tags, is read once per run for every project its work tree holds.

A run records each tagged or untagged baseline it reads in the input record's
`release-baseline` table, keyed by the project directory, the tag pattern and
the witness of the commits the baseline names: HEAD's commit, every tag with
the object it peels to, the tags HEAD reaches, the repository state (a full clone, the work tree's
prefix), the absence of replace refs, grafts and reftables, Git's whole
configuration reading and the `GIT_` variables, `HOME` and `XDG_CONFIG_HOME`.
Git names its objects by their content, so the tree a tag's commit holds and
the commits since it never change: the next run whose witness is the same
answers each baseline from the record, with no `rev-parse`, `ls-tree` or `log`
of its own. Any other witness reads the baselines again, as above, and a
baseline read is written only when the witness, taken again when the run
saves the record, has not moved. A shallow
clone, a repository without a commit and a directory outside every work tree
record nothing, and neither does a history that `GIT_REPLACE_REF_BASE`,
`GIT_NO_REPLACE_OBJECTS` or `GIT_GRAFT_FILE` may rewrite. The record has the
file index's envelope: another CLI executable, or a damaged file, starts with
an empty record, concurrent runs merge into it under a lock, and an entry no
run used in its last 32 saves is dropped.

Declaring the input requires CLI contract 7.

### Tree Facts

A task that reads what Git says about the tree declares the fact as a runtime
input, and receives it in its job context's `tree` member instead of asking
Git:

- `trackedFiles`: the paths the Git index tracks at or below the task's
  directory;
- `ignoredDirectories`: the directories Git ignores entirely at or below it;
- `repository`: the repository state, `unmanaged`, `no-commit`, `shallow` or
  `complete`;
- `releaseBaseline`: the baseline above;
- `releaseBaselineFiles`: beside `releaseBaseline`, the directory that holds
  the project as the line's last tag holds it. It adds nothing to the key, which
  already holds the tag's object at the project;
- `candidateFiles`: the candidate cut a `git:` input enumerates, with each
  path's index mode, at or below the task's directory and, when a closure input
  holds a `git:` pattern, each member of its dependency closure;
- `workspaceCandidateFiles`: the workspace's cut, for a project task with a
  workspace `git:**` input, written once per run to a file the context names
  with the SHA-256 the key holds;
- `changeHistory`: the history since the run's impacted baseline: the
  baseline, whether the clone is shallow, the merge base, the commits and the
  workspace config at the merge base. A cached task's key holds its digest,
  "none" in a run that did not select by impact (contract 36); an uncached
  task's holds nothing of it. A machine worker answers a held plan only when
  each such task reads the history of the same baseline: a bare run reads its
  baseline from the successful-run markers, which no witness sees
  ([ADR](adr/a-cached-task-keys-the-change-history-it-reads.md)).

The task's directory is its project's directory, or the workspace for a
workspace task. The CLI reads each fact once per run, adds the value to the
task's key, and writes the same value to the context, so a cached verdict
never reads a fact its key does not hold: adding a tracked file or an ignored
directory under the project moves the key, a change elsewhere does not. A task
that declares no fact gets none. The files of a version line's last tag are
extracted once per tag commit for the projects that declare
`releaseBaselineFiles`, and removed when the run ends.

### Extension Implementation

Every key names the implementation of the extension that runs the task, in
one of three ways:

| Extension | Key carries |
|-----------|-------------|
| Workspace-local, with a prepared runtime | The prepared-runtime digest (see [Artifact Store](#artifact-store-binaries)), or, when the runtime declares `compiledInputs`, the runtime entry digest below |
| Installed: lock-pinned or per-worktree install | The content digest of the installed tree, without version metadata and without the runtime's executables, and the SHA-256 of the executable the task runs |
| Workspace-local without a prepared runtime, or local outside the workspace | The extension version |

A runtime that declares `compiledInputs` (protocol: runtime entries and
compiled inputs) keys each task on what that task runs: the runtime
declaration, every prepare input that is not compiled, and the SHA-256 of the
executable the task runs, its `runtimeEntry` or the main executable. The main
executable is folded too when a lifecycle hook of the extension runs it. An
edit of compiled sources re-keys only the tasks whose executable it changes,
and an edit that builds the same bytes, such as a comment that moves no line,
re-keys none; a comment that shifts lines changes the bytes. The Go extension
runs `build-generate` and `build-describe` from a codegen entry, so an edit of
its code generator re-keys them, and the tasks that fold their keys through a
dependency edge, but leaves tidy, config merge, lint and the API check alone. A key
computed before the runtime is synchronized keys on the prepared-runtime
digest.

When the key carries a digest, it does not carry the version, so two builds of
an extension that differ only in the version they stamp share their entries.
Every framework build stamps a new version, so moving between canary builds of
an unchanged extension keeps the cache warm.

An installed extension that declares a runtime keys each task the same way:
the installed-tree digest below, taken without the runtime's executables (the
main executable and each `runtime.entries` executable, at their declared paths
with the platform's executable suffix), and the SHA-256 of the executable the
task runs, its `runtimeEntry` or the main executable, with the main executable
too when a lifecycle hook runs it. Another entry's executable leaves a task's
key only when the runtime declares `compiledInputs`; otherwise every task keys
on every executable. A task whose executable is missing from the tree keys on
every executable the tree holds. A release that only stamps a new version
keeps every key; any other change to the tree, such as a configuration file
or a document, re-keys every task of the extension.

The installed-tree digest reads every regular file (path, executable bit and
bytes), every symbolic link (path and target), and every other file, such as a
named pipe (path and type), in the installed directory. It removes the version
an extension build stamps from the two files the extension protocol defines,
each re-encoded as canonical JSON:

- the top-level `version` of `putnami.extension.json`, and its
  `agentContent.manifestSha256`, which binds the agent-content manifest bytes
  that carry the version;
- the top-level `version` of the agent-content manifest
  (`<agentContent.path>/putnami.agent-artifact.json`).

A file among these that is not one JSON object is hashed as raw bytes. A
version in any other file, such as a package manifest, is the extension's own
content. Any other change to the tree, such as a runtime binary, a
configuration file or an executable bit, moves the digest and misses the cache.

The digest does not decide which files a task reads, so documentation counts
like any other file. Any byte of the installed archive moves the digest,
including `README.md`, `AI.md`, the `doc/` and `specs/` trees, and the
framework docs the Go extension bundles under `framework-docs/`. A build that
changes only documentation misses the cache for every task of the extension.

A runtime binary that embeds its version or its commit moves the digest at
every build. Every extension runtime of the Putnami repository is built
without a version variable and with `buildvcs: false`, and reads its version
from the manifest at run time (`runtimeinfo.ExecutableVersion`), so its bytes
change only when its sources do.

Two key fields differ between platforms as a side effect of what they
identify:

- The implementation digest reads the binaries of the installed platform, so
  it differs on each platform for an extension that ships platform
  executables.
- The toolchain field differs on each platform for a task that uses a runtime
  toolchain: its own, or one the extension's runtime declares for every task,
  as the Go and TypeScript extensions do.

Only a task with neither shares its entries between a developer machine and
CI on another platform. A task whose output depends on the platform still
declares the `hostPlatform` runtime input, because neither field is that
declaration.

A runtime toolchain pin keys the task through the toolchain field, whatever
the implementation digest.

A runtime toolchain that declares `settings` also keys the task on the answer
of that command, which the CLI runs once per run with the environment the
toolchain's jobs receive: the Go toolchain's `go env` answers the `GOFLAGS`,
`GOOS`, `GOARCH`, `CGO_ENABLED` and other variables `go` uses, from the
environment or from Go's environment file. A refusal keys like an answer; a
command that does not answer keys the task apart from every other run. The
answer is the machine's own, so a task that keys on it shares an entry with
another machine only when both answer the same.

### Task Parameters

The primary cache inputs are parameters the task declares with an input port
such as `"target": {"from": "params"}`. The key uses the value the task
actually receives after workspace defaults, project options, and CLI flags are
merged. Kebab-case declarations and their supported camelCase spelling resolve
to the same canonical cache input.

Flags defined by the task's owning command are also included as a conservative
safety boundary for older or third-party task contracts that omit a consumed
parameter. This can make sibling steps of one command miss together, but it
prevents an unsafe hit when a valid flag such as `test --race` changes behavior.

Parameters carried only by a parent command do not invalidate its dependency
tasks. For example, `publish --channel latest` can reuse an otherwise-identical
build task because `channel` is neither a declared input nor a flag of the
`build` command, while changing its `target`, `minify`, or `sourcemap` input
still produces a miss. Operational parameters such as project selection,
output formatting, and parallelism likewise stay outside task keys unless the
task contract or its owning command defines them. A workspace task's key is
the exception: it holds the projects the run selected, unless the task
declares `selection: none` (see Failure replay below).

### File Content Hashing

File hashing algorithm:

1. **Collect files** — Match project input globs against the project directory and `from: "workspace"` input globs against the workspace root.
2. **Sort** — Sort file paths lexicographically for determinism.
3. **Deduplicate** — Remove duplicate paths.
4. **Hash** — For each file: write the relative path, then the SHA-256 of its contents.

A file's SHA-256 is read through the machine-local file index
(`.putnami/file-index`): a file whose stat (device, inode, mode, owner, size,
modification and status-change times) equals the stat recorded with its digest
is not read again. An entry is recorded only for a regular file on a local
filesystem whose times are more than two seconds older than the filesystem clock
read before the run read any file, so a rewrite in the same timestamp tick is
read. An index written by another CLI executable, or damaged, is empty. A
generate asset (`ExtraFiles`) is streamed into its key and does not go through
the index. The index also keeps the bytes of each configuration file a run
parses (`putnami.workspace.json`, the scope and project `putnami.json`) and of
each file an activation gate searches, at most 64 KiB each, under the same
rule, so an unchanged run opens none of them. The CLI reads them through the
index read-only before it knows whether its run may write, and a run that
records reads those again to record them.

A whole input digest survives the run the same way, in the machine-local
input record (`.putnami/input-record`): a digest is kept with the stats of
the files it selected and of every path its collection read to select them
(each directory a walk or a glob listed, each path it found absent, the
index, ignore files, configuration files and untracked directories of an
in-process Git read for a `git:` pattern, and the basis an extension's answer
names for an input selector). The next run answers the digest without
collecting it while every one of those stats holds, under the same two-second
rule and on the same filesystems. The cache key itself is still composed by
every run and does not change. A digest with no complete witness (one that
reads through a symbolic link, the empty pattern set, a glob before the last
segment, a cut Git listed, a selector whose extension names no answer
identity) is collected every run.

A run without the machine process keeps the keys themselves for the run
after it, in `.putnami/kept-keys/` (one file per plan, the eight written
last), with each key's context and the stats of the worktree it took before
it keyed anything. The next run of the same plan keys only the tasks the
paths that moved since reach, as a machine worker's run on a changed tree
does, and looks every other task up at its kept key once its context, the
key's derivation with no file read, holds: the dependencies' keys, the
parameters, the environment variables, the versions, the toolchain and the
extension's implementation. A stat within the two-second margin or on
another device, a directory the snapshot does not enter (`node_modules`,
`out`, `dist`, `vendor`, `.git`), a symbolic link, a key that reads outside
the worktree, a Putnami configuration or Git rules file, a changed path no
key reads, a change of more than 256 paths and a key on the Git candidate
cut key every task they concern; a build stamp is weighed by the digests its
readers take of it, kept with the plan. A remote cache's negotiation
takes the same kept keys
(`doc/adr/a-run-without-the-machine-process-keys-only-what-changed.md`).

When no patterns are specified, all non-hidden, non-ignored files in the project are hashed (excluding `node_modules/`, `.putnami/`, `out/`, and dotfiles).

A `putnami.verdict-policy.json` file, wherever it sits, is read by the CI
plane and by no build, so a key leaves it out unless a pattern names it in its
last segment. `**/putnami.verdict-policy.json` and
`git:putnami.verdict-policy.json` key it. `**/*.json`, `**`, `git:**`, an empty
pattern list, a generate asset directory and an extension's
`runtime.prepare.inputs` do not. Adding, editing or removing one therefore
moves only the keys of the tasks whose patterns name it. A file an input
selector lists is keyed whatever its name, because the extension read it.

A `from: "project"` task input, or a task's `cache.key.files`, can name an
input selector, `<scheme>:<name>`, that the extension declaring the task lists
in `runtime.inputSelectors`; project or CLI `filePatterns` cannot name one.
The core expands no selector itself. It asks the extension through the
input-resolve call of
[section 7 of the workspace protocol](../../../protocols/workspace/README.md#7-input-resolve-v1),
keeps each answer while the digest of its basis holds, and hashes the relative
path and exact bytes of every file the answer lists, an ignored file included.
The basis digest takes each selected file's SHA-256 through the file index, so
an unchanged run reads the answer's record and no file the index holds.
A failed call, a rejected or error answer, an unlisted selector, a listed file
that cannot be read, or a selection that combines a selector with `git:`
patterns Git cannot enumerate fails the task before cache restore or
execution, including when caching is disabled; other cache errors keep the
normal unkeyed fallback. A listed file that no longer exists when the key
stats or reads it was removed after the extension listed it, as a write
through a temporary file and a rename removes one: the list is stale, so the
core asks for it again, a bounded number of times, and the key hashes a list
every file of which was there. It never hashes a list less the file that vanished,
and a file the last answer still lists and that is still missing fails the
task. A portable run binds each listed file and refuses one
that Git ignores beneath `.gen`, `node_modules`, `.putnami` or a declared
generated output, naming its task and path. Change impact and planned-write
reach read the listed files and the paths the basis selects. Change impact
reads a selector only in a project the planner may run the command that names
it in: one that uses the command's extension and, when the command names
activation files, holds one of them. A workspace-once command runs on every
impacted run, so its selector reads in no project. A text file in a Go
project is then read by no Dart selector, even though Dart cannot answer for
that project. The Go
extension's `go-embed:build` and `go-embed:test` are described in
[its build documentation](../../../go/extension/doc/build.md#input-resolution-for-goembed).

For a declared input other than a listed file, a selected file that cannot be
read — a permission-restricted source, or a file
replaced mid-run by an editor's atomic save or a concurrent generator — still
contributes its relative path plus an `__unreadable__` marker instead of its
contents. Its key therefore differs both from the key for the same tree with the
file readable and from the key for a tree that does not contain the file at all,
so an entry built without the file is never served as a hit for a tree that has
it. A file that is intermittently unreadable produces a miss on the runs where
it cannot be read, which is the correct answer: those runs are not the same
input.

A generate asset (`options.generate.assets[].from`) is an input of every task
of the project that declares it. A file asset contributes its bytes. A
directory asset contributes every file beneath it, each under its
directory-relative path. An asset under the workspace root is named by its
workspace-relative path, so the checkout directory does not reach the key. An
asset outside the workspace root is named by its absolute path, so its key is
specific to the machine layout. A build stamp (`.gen/version.json`) inside a
directory asset contributes every field but `buildTime`: the asset copies the
stamp into the task's output, so the key follows the commit that copy names.

### Extension pins are keyed only by the tasks that read them

The workspace root's `putnami.workspace.json` pins an extension with the
constraint of its `extensions` entry, and `putnami.lock.json` pins the build
with its `extensions` entry. A task that declares `extensionPins: "none"`
reads no pin: its key holds both files without those values, whatever
pattern selects them (a name, a glob, a workspace pattern or a `git:` cut).
Every other byte stays in the key, layout and extension names included, and
the build the task runs reaches its key through its implementation digest. A
file an input selector lists, a nested `putnami.workspace.json`, and a file
whose `extensions` member has a shape the projection does not know keep every
byte. A task that also reads the project graph of its job context, whose types
and edges the other extensions' builds report, declares a `git:` input, which
keys the workspace membership (see [Git candidate inputs](#git-candidate-inputs)).
A task that does not declare it keys every byte, so moving a pin re-keys it.
CLI contract 35 reads the member and raises no floor: an older CLI keys every
byte. See
[the ADR](adr/a-task-that-reads-no-extension-pin-keeps-its-key-across-a-pin-move.md).

Measured on a probe workspace that pins `@putnami/sdd` and `@putnami/cloud`:
moving one pin moves the file-input digest of 2 of the 106 cached tasks of the
first-party manifests, the two that read a pin, against 25 when both files are
keyed whole.

### A project config is hashed through the reading task's scope

`putnami.json` is one file addressed to several readers. A task that reads it
as configuration hashes it semantically rather than byte for byte. That task's
key reads:

| Part of the file | In the key | Why |
|---|---|---|
| identity, `dependencies`, `disable`, everything outside `options` and `tasks` | yes | it decides what the task builds |
| `options.<cmd>`, and any namespace that is not spelled like an extension (`sdd`) | yes | the hasher cannot attribute it to one extension, and a dropped input serves a stale result |
| `options.<this ext>`, `options.<this ext>:<cmd>`, and the same by path reference | yes | this extension's own settings |
| `options.<other ext>`, `options.<other ext>:<cmd>` | **no** | that block is another extension's input; this task cannot read it |
| a bare namespace another manifest declares under `optionNamespaces` (`sdd`) | **no** | the manifest that reads it says so; one nobody declares, or two declare, stays |
| `tasks` | no | CPU weight and deadlines are execution-only |

Two kinds of task read the file as text instead. Their key holds every byte of
it, `tasks` and layout included:

- A task that rewrites its sources (see
  [Source-writing fix tasks](#source-writing-fix-tasks)), whatever pattern
  selects the config. A formatter can change only the layout of a config, and
  the semantic reading hides that edit.
- A task whose pattern selects the config with a glob in its last segment:
  `**/*.json`, `*.json`, `templates/app/**`. Such a pattern selects files by
  type or by directory, as a linter or a template copier does. A pattern that
  names the file (`putnami.json`, `**/putnami.json`, `../putnami.json`) keeps
  the semantic reading. When both kinds select one config, it is read as text.

The raw digest is tagged, so a config whose bytes equal the canonical JSON of
its semantic reading still keys differently under the two readings. A task
that declares no pattern hashes its whole project tree, and that walk keeps the
semantic reading.

An extension layer is recognized by spelling: a package name (`@putnami/cloud`)
or a workspace path reference (`/typescript/extension`), bare or with a
`:<command>` suffix. Anything else stays in the key. A hasher with no task in
hand — `cache verify`, any caller that does not know whose key it is building —
keeps the whole file, which is the wider of the two projections and never the
wrong one.

Measured on this repository: adding a `@putnami/cloud` deploy block to
`go/framework/http` re-ran 30 cacheable tasks across six projects before the
scope and 0 after it. Changing `options.sdd` cost the same 30 until
`@putnami/sdd` declared that namespace in its manifest
(`optionNamespaces`, see the [manifest reference](../../../protocols/extension/doc/01-manifest.md#option-namespaces));
a namespace no manifest declares still re-runs everything, because attributing
it by convention would be a guess.

Scoping is about a file's CONTENT. Adding or removing a project-config file
still moves the key, because the set of files an input selects is part of the
key by construction.

### A project's patterns stop at the roots of nested projects

A task's `from: "project"` and `from: "closure"` patterns, and the project's
`filePatterns`, stop at the root of every workspace project nested in the
project they read: `**/*.go` in a workload does not read the client module
generated inside it, so an edit there keys and selects that client's tasks
alone. A pattern whose literal prefix names a nested root, such as
`clients/ts/src/**`, reads below it, and so does every pattern of a task whose
input declares `"nestedProjects": true`. An input selector that answers a file
below a nested root for a task that declares neither fails the task before it
runs, naming the file. A workspace-once job reads the workspace, in which no
project is nested. See
[a project pattern stops at the roots of nested projects](adr/a-project-pattern-stops-at-nested-project-roots.md).

### A project's declared inputs are per command, never per task

`options.<command>.filePatterns` in a project manifest folds into the key of
**every** task of that command, so a document declared for one test is an input
of the whole suite. The one exception is a pipeline step that declares
`commandLayerInputs: false`: it takes no `filePatterns` and no `envInputs` from
the command layers (`options.<command>`, `options.<extension>:<command>`), only
from the extension layer. The TypeScript and Go `test` steps that prepare the
project — `generate`, `tsc` and `tsc-auto`, and `config-merge`, `generate` and
`describe` — declare it, so a test fixture keys and selects the steps that run
the tests, and no dependent's tests through `^generate`. That is why the gates reading this repository's own
documents — the public-cut scan, the release plan and its recorded verdict, and
the governance record in
[`tooling/repository-checks`](../../repository-checks/README.md), and the
contributor recipe in
[`tooling/cli-document-set`](../../cli-document-set/README.md) — live outside
`@putnami/cli`: editing `CONTRIBUTING.md` now re-runs small suites instead of
the CLI's whole test task. The CLI's own tests that read this repository's
manifests, decisions, templates, agent content and extension sources mark
themselves with `repotest.Require`: they skip in the CLI's suite, and
[`tooling/cli-repository`](../../cli-repository/README.md) runs them, keyed on
those files, so a one-line `putnami.json` change re-runs them and not the
CLI's whole suite.

A pattern that reaches outside the project must be spelled the way
`filepath.Rel` produces it, because `collectFiles` matches the cleaned relative
path: a sibling under `tooling/` is `../sibling/**`, and
`../../tooling/sibling/**` selects nothing at all.
`TestDeclaredFilePatternsAreInTheFormTheCacheKeyMatches` fails on the second
spelling.

### Git candidate inputs

A `git:` pattern enumerates what `git ls-files -z --cached --others
--exclude-standard` lists in the containing repository (the engine reads the
index and the untracked files itself and asks Git only for a state its reader
does not read),
then applies the same
project-relative matching and exclusions. `git:**` covers every candidate,
including files outside the project's directory. It never walks ignored local
directories. Missing tracked files are absent from the candidate; additions,
edits, a change of the executable bit, renames and deletions change the key.
Staging unchanged bytes does not. When every `git:` pattern of an input has a
literal segment before its first wildcard, Git lists only the candidates below
those segments; that listing selects the same files, so the key does not move.
A pattern with no such segment, such as `git:**`, lists the whole repository.

A run computes each candidate digest once and keeps it until a write of the run
can move it. A write under the workspace's `.putnami`, where command outputs
live, keeps it when Git excludes that directory as a whole and lists nothing
below it: the write adds no candidate and changes none. Where Git does not
exclude `.putnami`, a file written there is a candidate, and the digest is
computed again.

A write drops a memoized input digest only when it can move it: when a file
the digest read lies at or under a written path, or when a file the write left
there could be selected by the digest's patterns, an exclusion and the
directories a recursive walk skips included. A digest that lists its
candidates from the run's cut, such as a workspace `git:**`, waits for the next
read of the cut instead, and stays when that read lists the same candidates.
A digest whose selection the names alone do not decide, an input selector or a
file read through a link, is dropped by every write its region reaches.

Candidate inputs hash raw file bytes and symlink target text, with separate
file-type markers, and each regular file's executable bit as a source binding
reads it: from the file's permission bits, or on Windows, which stores no bit,
from the mode the index records for a tracked file. They do not follow symlinks
or normalize project-config task tuning or the fields of the version stamp: a
repository scanner can read those bytes. When ordinary and Git patterns select
the same file, the raw candidate digest wins. Git enumeration errors,
unsupported non-regular candidate files, a selected unmerged candidate and a
candidate Git lists as a directory (a submodule or a nested repository) prevent
key computation. Ordinary patterns keep their existing behavior; adding
`git:**` does not filter files an ordinary pattern separately selects.

A task that declares a `git:` input, from the project, the workspace or the
dependency closure, also keys on the workspace membership its job context
carries: each project's identity, path, configuration, extensions, type,
`runsWith` list, dependency edges and, for a generated client, its bound
provider (`boundProvider`), without the line's base version or the absolute
path. The release that added `boundProvider` re-keyed such tasks once, in a
workspace with a client bound to a provider. Such a
task judges the workspace from that membership, and user config or a scope
manifest Git ignores can change it without changing a candidate.

An extension manifest whose task declares a `git:` input requires CLI contract
7: a CLI before it keys a candidate's bytes without its executable bit and
without the membership. An older CLI refuses the manifest instead of replaying a
verdict across a `chmod` or a membership change.

The document gates declare `git:**` instead of a fixed list of repository
documents, so the public-cut scanner and its cache key cover the same tree.

### Environment Variable Hashing

When a task declares `cache.key.env` (or uses `env` input ports), the values of those environment variables are included:

```
SHA-256(name1=value1\0 + name2=value2\0 + ...)
```

Variable names are sorted for determinism. The values are read from the
environment the task's process receives before its job context is added: the
inherited environment, the manifest's literal values that name no template
variable, the CLI's directory and the task's toolchains on PATH, and the
offline signal of a hosted run. A literal value that names a template variable
is held by the task contract digest.

### The environment a catalog names

An extension that declares an environment catalog (contract 40) keys its
cached tasks on:

- the value configured in `options["<extension>"].environment` for each
  setting a task reads through a `setting` port, the project's layer over the
  workspace's; a name the catalog does not declare as a configurable setting
  fails the key, naming the catalog, or the native file and entry to write;
- the project's effective `registries.<ecosystem>` entry for each `registries`
  port, so a mirror change re-keys only the tasks that resolve through it;
- every machine variable of the catalog the task receives, by value;
- every machine file that exists, by its content without the parts its
  exclusions name, never by its path;
- the real path of every PATH program the catalog names;
- the catalog's own digest.

A path under the workspace root or the home, in a machine variable or a PATH
program, is keyed as `{workspaceRoot}/...` or `{home}/...`, so two checkouts
of one tree and two users share their keys; a system path keys as itself.

A project lists `capabilities` in an option layer (`options.test.capabilities`
in the workspace or the project): the key folds which of them are present,
never their values. `envInputs` is read in the workspace's option layers as in
the project's. A task whose extension declares no catalog, and that reads no
setting, registry entry or capability, is closed like every cached task. Its
key also folds what it receives as parameters without declaring them: the
project's effective registry entry of each ecosystem and the value of each
flag with a `ciDefault`. A task that receives neither keeps its key; one that
receives them changes its key once.

`putnami doctor --environment` lists, for each selected project, the inherited
variables its extensions' catalogs class, with the line to write for a setting
that contradicts the configuration, the machine files that exist, and each
unlocked source: an ecosystem whose catalog declares that its lockfiles verify
no bytes, or whose lockfiles the project lacks. The registry configuration of
an unlocked source is in the key of the tasks that resolve. It also names each
extension the project applies that declares no catalog, whose closed tasks
receive no variable of their own.

The context of a kept key holds the same identity, and a machine worker's held
answer compares it, so a machine file or a PATH program that moved outside the
worktree is never served from a record.

### The closed environment

A key reads only what the task receives, because a closed task receives
nothing else. The CLI closes the environment of every cached task, of
`workspace-fetch` and `workspace-install`, and of a task that produces an
invocation-scoped output another task binds (such as `test-env-up`), whatever
its extension declares; the protocol's catalog section lists what such a task
receives. A task of an extension without a catalog receives the machine base,
its `env` inputs, the project's `envInputs` and `capabilities`, the empty
credential locations when it declares no network effect, `TZ=UTC` and
`LANG=C.UTF-8`. A container engine's variables (its address, context,
certificates and client configuration) are no part of the machine base: an
extension whose closed tasks reach a container engine classes them in its
catalog. Serve, run, publish and hooks keep the inherited environment. The key
and the process build that environment through one function, so an
undeclared variable neither reaches the task nor moves its key: a run
after its change executes nothing.

An inherited setting that contradicts the configured value fails the key with
the line to write (`options["<extension>"].environment.NAME`, or the native
file and entry); an equal value passes, and a machine variable is never
refused. A toolchain's settings probe runs with what a closed task of its
extension receives that names no task or project. An extension
runtime is built without the Go settings that change a binary, and with
`GOENV=off`.

The test database mode is the `infra` parameter (`auto`, and `require` on CI
through its `ciDefault`), which the test tasks key; no task reads `CI` to
decide it.

### Upstream Hash Propagation

When task B depends on task A (via `^` or explicit pipeline dependency), A's cache hash is included in B's key. This means:

- If A's source changes → A gets a new hash → B also gets a new hash → both re-execute.
- If A's source is unchanged → A has the same hash → B's key is unchanged → B hits cache.

The propagation is exactly as precise as A's declared inputs. A task that
carries a `^` edge is where an over-wide declaration stops being local: every
file in A's key is a file that re-keys B, and B's own dependents after it. Go's
`build-describe` is that carrier — every dependent reaches its dependencies
through `^describe`, a dependent's `compile` sits behind its own `describe`, and
its `test-exec` and `test-env` fold what that `describe` writes, not its key —
so while it declared `**/*.go`, one edited `_test.go` in a library re-ran 12
cacheable tasks across four projects on a warm cache. It
declares `["**/*.go", "!**/*_test.go"]`, like `build-compile` and
`build-generate`; the same edit now re-runs the owning project's `test` alone.
`test-exec` keeps the test sources, because it runs them. The folded value
stays the upstream *key* rather than an output digest or a closure digest,
except on an edge that declares an artifact input.

A file wrongly excluded from a key serves a stale result; a file wrongly
included costs a rebuild. Narrow a declaration only against the action's own
code, never against an assumption about what it probably reads.

A declaration should not reach into the `.gen` tree another task writes during
the run: the key computed before any task runs then differs from the key the
task computes when it starts, and the task misses the entry the run looked up
for it. The Go source inputs leave out `.gen`, where `build-describe` stages a
generated client that no Go source task compiles. The `client-generate` keys
of `@putnami/clientgen` read no file under `.gen`: they hash the committed
generation contract `clientgen.json`, the committed `schema/openapi.json` and
the client project's own files, which no task writes. A key may leave out bytes
another task writes only when a key it folds fixes them: the TypeScript
`build-generate` owns `.gen` as a required output, and the Go `build-describe`
declares its trees `emptied`.

### Artifact inputs

A task input port that declares `fold: "artifact"` folds, on the edge to the
producer its step binds, the digest of the bound output instead of the
producer's key (CLI contract 32). The step names the producer with
`fromStep` (a step of the same command and project, or `^step` for that step in
every direct dependency that runs it) and the output port with `output`, which
names the producer's declared output whose id is the port or whose `pathFrom`
names it. The binding is an edge, so the step need not list it in `dependsOn`;
a `dependsOn` edge to a producer the step binds no artifact of folds its key as
before.

- **The digest.** A file output is its bytes. A directory output is the sorted
  list of its files' relative paths, executable bits and content digests,
  without the subpaths it cedes or preserves and without the coverage shards a
  capture leaves out. No other permission bit is folded: the umask of the
  machine that wrote a file decides it. The producer's output port may name
  subpaths of a directory artifact that its digest leaves out
  (`artifactExcludes`): bytes the output holds that no consumer's verdict
  reads, which are still captured and restored with it. Go's `build-describe`
  leaves `feature-evidence` out of its `schema` artifact, since the evidence
  names the project's source binding, which every file of the project moves.
  An output that holds nothing, missing or empty, has one fixed empty digest.
- **The build stamp is part of no digest.** `.gen/version.json` under the
  project root is left out of every artifact, on an execution and on a hit.
  The scheduler rewrites it at the current identity after every restore, so a
  cached verdict already replays against another stamp, and no cache key folds
  it: a task whose output embeds the version folds the version itself
  (`cache.versionAware`). Folding it would move the key of every consumer of a
  `.gen` directory on every run.
- **The fold.** A binding of a step of the same project folds that producer's
  digest. A `^step` binding folds the sorted list of each producer's project
  and digest, so the order of the dependencies does not move it. An `optional`
  port with no producer in the plan folds a fixed absent value; a required one
  fails planning.
- **A producer that published nothing.** A producer whose digest is not
  published folds its key instead. One that published neither, such as a
  skipped step whose digest could not be read, folds a value no other run
  shares, so its consumer's key matches no stored entry.
- **A consumer whose cache is off.** It publishes no key, and a dependent
  folds what it stands for instead: an invocation producer's action, or what
  reaches a keyless step of the dependent's own project. On an
  edge where it binds an artifact, that is the digest too, and the producer's
  key only while the digest is not published. Go's `test-env` binds the
  outputs of `describe` the test step binds, so no key of `describe` reaches
  the test step.
- **Publication.** When a producer's result is published, it publishes the
  digest of each output a planned consumer binds into the run's dependency
  hash map, at `<producer job key>\x00artifact\x00<output port>`, before any
  dependent starts. An execution digests the files the task left, and so does
  a skip the task reports itself, whether its result is cached or not: a
  consumer keys on the bytes it reads. A hit reads
  the digest from the paths, modes and content digests its entry's manifest
  recorded at capture, and reads no file; an entry whose manifest does not
  list the output's files is answered from the restored files. Restores stay
  eager, and a producer whose artifact a consumer binds is never served
  status-only.
- **Before the producers ran.** `PrecomputeKeys` (the remote negotiation,
  `--dry-run`, `--impacted`, a key trace, the spec gate's recovery of an
  unselected project's report) looks a producer's entry up in the local store
  at the producer's precomputed key, and folds the digest that entry recorded,
  the one its hit would publish. A source-bound producer (`cache.sourceBound`,
  Go's `build-describe`) is looked up where its own lookup reads it: at its
  key bound to its project's current source binding. So a consumer's
  precomputed key is the key it executes under whenever its producers hit
  locally, and a recovery at that key finds the consumer's entry. A producer without a local entry, and every key
  recorded or compared across machines, which reads no store
  (`PrecomputeKeys` with `RevisionOnly` for an impact plan's cache keys, a selection
  fingerprint), fold the producer's key on that edge instead: pessimistic,
  never stale, and recomputable from the revision alone. A producer may still execute,
  so the consumer is always reported moving (`PlanKeyMovement`): the
  negotiation records no precomputed key for it, and it, and every job whose
  key folds its key, is decided on the key it computes when it starts. A digest
  that cannot be read is not published, and the consumer folds the producer's
  key.

### Outputs written earlier in the session

A run memoizes each file digest, so the steps that share a pattern set read
their files once. A task's key is computed when the task starts, and that key
is the one it is looked up, stored and shared under. When a task writes its
declared outputs — by executing, whatever its verdict, or by restoring its
entry — every memoized digest whose patterns can select a file at, under or
above one of those outputs is dropped before any task that reads them can
start. A task that reads another task's declared output is therefore keyed on
the bytes it reads, whether or not it depends on that task:

- an ordinary pattern reaches the directory named by its leading segments
  without a wildcard, so `src/**/*.ts` never reaches `.gen`, while `**/*.go`
  and an empty pattern list reach the whole project;
- an input selector reaches its project;
- a `git:` pattern that reaches a wildcard before any literal segment other
  than `..` reaches every path, because its wildcards also match `..`;
- a generate asset reaches the paths it names.

A write outside every declaration is not seen until the next run, so a file a
task produces for a later task belongs in its declared outputs. A symbolic link
on the directory a pattern reaches, or on a declared output's path, is
followed, a dangling link included: an output declared at a link's target drops
the digest of an input read through the link, and an output declared through a
link drops the digest of an input that reads its target. A link below that
directory is not followed. A task that rewrites its sources drops every digest
(see [Source-writing fix tasks](#source-writing-fix-tasks)).

The remote negotiation keys the whole plan before any task runs. When another
planned task may write a file a task reads — an output whose path a port
reports counts as its whole root — that precomputed key is only an estimate:
the provider may warm it, but the task is never looked up or stored under it.
An invocation-scoped resource is provisioned when its first consumer misses at
the key it computes when it starts, never on a precomputed key.

## Cache Lifecycle

### Lookup (on cache hit)

1. Compute the cache key hash.
2. Check if the task-owned entry exists under `blobs/`, at the address the key and the entry format give (see [Task-owned entries](#task-owned-entries-declared-outputs)).
3. Read `result.json`. A lookup decodes only its head into typed fields (status, error, the source-mutation bit) and checks the shape of the rest, so asking whether an entry is there, as the remote cache negotiation and a dry run do, builds no JSON tree. A served hit decodes the whole result (data and compact summary events) once, into the run's own copy. An entry whose result does not decode is a miss.
4. Materialize each declared output from the entry's `files/` to its real location. A destination that already holds the output (the same files, bytes, permission bits and directories, outside the subtrees it cedes) is left untouched: its bytes are compared with the manifest's digests through the file index, so an unchanged run neither reads the entry's files nor rewrites the output, and the output keeps the stat the index recorded.
   Only the outputs the restore wrote, or found holding the output but changed since the run began to read the tree, are then invalidated: the memoized input digests, the run's candidate cut and the source bindings they can move. The stamp is invalidated too when the restore's re-stamp rewrote it. A restore where nothing counts invalidates nothing; one that failed invalidates every recorded output.
5. Skip subprocess execution.

The skipped task process does not make the hit free: the CLI still computes
input digests, stamps version/capability source bindings, verifies the entry,
and materializes declared outputs. The terminal human summary reports that
local leg as `Cache: … local hit … served in …`, with `keys`, `bindings`,
`restore-verify`, and source-binding child-process counts. Machine consumers
read the same attribution from the aggregated `--output=json` run summary and
recorded `session.json`. The bounded JSONL terminal keeps only verdict-sized run
fields; it points to the complete session artifact instead of carrying this
run-level cache breakdown. `servedMs` is the union of all local cache
intervals, so parallel hits do not multiply elapsed wall. The phase breakdown
partitions that union once with stable priority `bindings`, then `keys`, then
`restoreVerify`; this gives nested source-binding work its own attribution and
leaves the enclosing restore phase only the remaining wall. The phase sum
therefore equals `servedMs`, apart from at most 2 ms lost when the three exact
phase totals are independently truncated to integer milliseconds.

Source bindings share one repository-wide Git enumeration within a scheduler
run. Previously, every distinct capability-package project spawned
`git ls-files --stage -z -- <project>` and
`git ls-files --others --exclude-standard -z -- <project>`. In the 141-task
clientgen provider build, 46 project bindings therefore spawned 92 processes
even while 131 tasks were restored locally. The measured binding cost was
2,326–3,993 ms total, or about 51–87 ms per project binding.

The scheduler now reads that enumeration once for the repository, in-process
or with those two `ls-files` commands where the reader steps aside,
and selects each exact project's entries in memory. The shared snapshot holds
only file enumeration: working bytes, deletions, executable/symlink modes and
visible gitlink commits are still read when deriving a binding. Git's ignore
rules still exclude untracked files only, and a conflicted index entry rejects
only bindings whose project contains it. Source-v1 exclusions, ordering and
hashing remain owned by the capabilities protocol. Gitlink worktree checks
retain their separately counted `rev-parse` processes.

This snapshot is run-local and invalidated with the source-binding memo after
real task execution and after a restore that wrote a source-visible output. A new file,
index update or changed ignore rule is therefore enumerated on the next
binding miss. Restoring project `.gen` outputs keeps the snapshot and bindings:
those bytes are excluded from source-v1. Workspace-rooted restores invalidate
all bindings; project-rooted restores preserve unrelated project bindings.

Fresh runs of `./putnamiw validate --projects @putnami/utils` on the same
unchanged worktree retained the 141 planned / 131 locally restored / 10 executed
task shape. The nested build spent 219–220 ms in bindings with two processes,
against 4,368–4,451 ms of executed-task CPU. The complete clientgen guard still
took 11.8–12.4 s on that machine: the nested build occupied 5.0–5.2 s and work
outside the recorded nested run another 6.8–7.3 s. The inherited five-second
guard target is therefore still unmet; batching removes the per-project Git
process cost without claiming that it eliminates the guard's other work.

### Store (on successful execution)

1. Compute the cache key hash (already done during lookup).
2. Stage each declared output under a task-owned staging root, and ingest its bytes into `cas/` and the entry's `files/`.
3. Write `result.json` with the job result and replayable summary events (`meta`, `metric`, `artifact`, `diagnostic`, `summary`).
4. Write `meta.json` with metadata (extension, task, project, timestamp), and `manifest.json` with the per-file digests.
5. All writes go to `tmp/` first, then atomically rename to `blobs/` at the entry's address.

Only a task whose manifest declares its outputs is stored. An undeclared task executes on every run.

A result that carries a diagnostic with the code `service-unavailable` is not
stored, locally or remotely: the task reports that a service its result
depends on did not answer, such as a test database whose suites it skipped.
No key reads whether a service answers, so the next run at the same key
executes the task again, and stores its result once the service answers.

### Failure replay (negative entries)

A task that **fails** is recorded too, in the local store only, under the same
cache key that would have served its success. A later run whose key is
unchanged replays that verdict instead of executing it again:

```
test~test @putnami/cli  ✗  0ms  (replayed — inputs unchanged since 14:02 (12m ago), attempt 3)
    main_test.go:12 assertion failed
    error: 1 failing test
    Nothing changed since the last failure. Fix the cause, or pass --retry-failed to run it again.
```

A replayed failure is a failure in every respect: same `failed` status, same
exit code, the original diagnostics and error logs, the same non-zero session
verdict, and the same effect on dependent tasks. It is **not** a cache hit — it
never appears in the cached count of the run summary.

**Invalidation.** A recorded failure disappears when, and only when:

| Event | Effect |
| --- | --- |
| Any keyed input changes | The key moves; the old record is unreachable |
| `--retry-failed` | The task executes; the new outcome is recorded |
| The task succeeds at the same key | The record is deleted, **under any selection and under a cache bypass** |
| `--no-cache` | The replay is suppressed, and the task executes. That alone removes nothing: only the success it may produce does |
| `--no-cache-projects` names the task's project (or an upstream one) | Same as `--no-cache`, for that task only |
| `cache clean` / `cache gc` | The record is reclaimed like any other entry |

There is **no expiry clock**. A failure that the inputs cannot explain is a
determinism bug, and an expiry would hide exactly the signal worth seeing.

**A green run clears the record, however you ran it.** A success at a key is
proof that the failure recorded there is stale, so it is deleted whatever the
run's cache policy and whatever it selected. Two consequences are worth naming,
because both used to surprise:

- **A cache bypass suppresses entries, not identity.** Under `--no-cache` or
  `--no-cache-projects` a task still computes its cache key: the run neither
  reads nor publishes anything at it, but a bypassed **success** still deletes
  the failure recorded there. Without that, the one flag a user reaches for to
  get past a stuck verdict was the single path that could not clear it.
  A bypassed **failure** is still refused — its verdict is not describable by a
  key the run declined to read, which is what the bypass means.
- **A project task keys the same under every selection.** `--projects <p>`
  and `--impacted` give the same project task the same key for the same
  inputs, so a green run under either clears what the other recorded. The
  selection decides which tasks run, never how one is keyed: the planner
  resolves a task's upstream dependencies against the workspace dependency
  **graph**, not against the selection, so the same upstream jobs are planned
  — and therefore the same upstream hashes folded — whichever way the run was
  narrowed. A project that `disable.tags` removes from an `--impacted`
  selection contributes nothing to this: its own tasks are simply not planned
  there, and a task that is not planned produces no replay line to read.
- **A workspace task keys on the selected projects, unless it reads none.** A
  task that runs once for the workspace is handed the projects the run
  selected, in `selectedProjects`, and its key holds their ids, so each
  selection gets its own entry. A task that declares `selection: none` is
  handed no `selection` and no `selectedProjects`, so it cannot read them,
  and its key holds none: one entry serves `--all`, `--impacted` and
  `--projects`.

**What is never recorded.** A verdict is recorded only when the cache key
explains it, so these are always re-executed:

- a **timeout** — a deadline depends on host load, not on the key (the result
  carries a structural `TimedOut` marker; the message is never matched). The
  CLI sets it when its own deadline fires, and the extension sets it for its
  tool's deadline, such as a `go test` binary that exceeds `-timeout`:
  `error.timedOut` on a result event, or `timedOut` on a batch item;
- a **sensitive leak** — the guard matches an invocation-scoped artifact's path
  and bytes and the process capabilities a run provisions, none of which the key
  describes;
- a **host-unsupported** failure — the extension reports that this host cannot
  run the task at all, such as a race detector run without a C compiler, with
  `error.code` `host-unsupported` on its result event. The host is not in the
  key, so the next run executes the task again and passes once the host gains
  what it lacked;
- a job **ended by job control** — on Linux, the run ended the job because one
  of its processes was stopped in the background of the run's terminal, with
  `error.code` `job-control-stopped` (see
  [A Job and the Run's Terminal](04-job-execution.md#a-job-and-the-runs-terminal)).
  The terminal is not in the key;
- a **canceled** task — the session was cut short;
- a **skipped** task — it has its own caching rule above;
- a **wrapper bail-out** that never reached the job's own logic (no `meta`
  event), such as an unavailable toolchain or an empty project;
- a failure of a **source-bound** task (`cache.sourceBound`) — it reads its
  project's whole source tree through the source binding, tests and specs
  included, and its key leaves those files out on purpose (see
  [Source-Bound Tasks](#source-bound-tasks)). The replay side refuses such a
  record too.

**Storage and isolation.** The record is a single small JSON file in its own
blob directory, with no declared outputs and no CAS blobs — a failed task's
output tree is untrusted. Its address is derived from a distinct domain, so the
remote-cache code cannot name it: **a negative entry is never published to, or
fetched from, a remote cache.** It carries the ordinary `lastUsed` sidecar, so
it counts against the store byte budget and is evicted by idle reclaim like
every other entry. Like every other entry it lives in the machine-global
per-repo store, so a sibling worktree at the same inputs replays the same
failure — and, like every other entry, it never leaves the machine.

### Task-owned entries (declared outputs)

A store can still hold **whole-output** (format 1) entries that a 0.4.0 or older
CLI wrote under the raw key. The CLI does not read them, and garbage collection
evicts them.

A task whose manifest carries a **task contract v3 `declares` block**
([07-extensions.md](07-extensions.md)) is cached in the task-owned model: the
entry holds *exactly the declared set*. Per declared output it records the id, whether
it is a file or a subtree, the root it resolves against (`project`, `workspace`,
`command-output`), the root-relative path, and whether the task produced bytes
for it at all — so an output that is legitimately empty is recorded as empty
rather than being indistinguishable from a capture that missed it.

Capture reads each output **from its real location** — the task is not run in a
sandbox — and stages it under a task-owned staging root (hardlinks, or copies
when a link is impossible) before the entry is ingested and the declaration is
validated against what was staged. The staging root is the *store's* boundary,
not the process's: it is what makes an entry independent of sibling steps. It
does **not** police writes outside the declaration, which would need
process-level isolation this workspace cannot take yet. What an earlier run left
inside a required directory output, or an optional one under the command-output
directory, never reaches the entry either, because the task starts from an
empty owned directory (see below).

A directory output may **cede** subpaths (`excludes`): staging skips them, so
the entry holds no bytes under a path the declaration says belongs to another
task. That is what lets the task which writes one subtree of an owned tree keep
it across a cache hit — `@putnami/go`'s `build-generate` owns `<project>/.gen`
and cedes `.gen/migration-bundle` to `build-describe`, which writes it after
generate has already been captured. The ceding task's restore leaves the ceded
subtree exactly as it finds it, the way an execution would: it merges into the
existing directory instead of swapping a tree over it. Each entry the output
owns is replaced in place, each one it no longer has is removed, and the ceded
subtree is never renamed, copied or linked, so its readers and its owner see
nothing happen. The owned entries change one at a time rather than all at once,
which is also what an execution does. Where the filesystem can exchange two
paths in one step (`renameat2` with `RENAME_EXCHANGE` on Linux, `renamex_np`
with `RENAME_SWAP` on macOS), an owned entry that both the old and the new tree
hold is never absent during the restore; elsewhere each owned
directory is briefly absent while it is replaced. An
output that cedes nothing is still replaced as a whole, with the same exchange
when the filesystem has it. In every case, a reader that already holds a
replaced directory sees it emptied as it is reclaimed. This also applies to a
nested pathname lookup that has traversed that directory before replacement:
resolving its next component or reading the retired inode's metadata can fail
with `ENOENT`. Atomic replacement protects the entry, not a read snapshot;
the ceded subtree stays untouched
throughout, including its nested readers. The owning task
still runs after the ceding one, because its restore or execution is what
makes the ceded path match the current sources.

**An executing task starts from an empty owned directory.** Before a task
executes, the scheduler empties each directory output whose path the
declaration states and that is required, under the command-output directory, or
an `optionalEmpty` project or workspace directory that declares `emptied`.
It removes every entry the task owns there and leaves three things in place:

- each subpath the declaration cedes (`excludes`) or preserves (`preserves`),
  exactly as a restore leaves it;
- the build stamp `.gen/version.json`, which belongs to the scheduler, not to
  the task (see [The stamp is a shared document](#the-stamp-is-a-shared-document));
- the output directory itself, with its mode. An output that does not exist
  stays absent.

An execution and a restore therefore leave the same paths untouched, and the
entry a run stores holds only what that run wrote. A file the generator stops
emitting, such as the prerendered HTML of a deleted page or the binary of a
dropped target, is gone after the next execution, and no later restore brings
it back.

A restore of an entry that records such an output empty empties it the same
way, with the same three things left in place. Of the outputs the scheduler
empties, only an optional one can be recorded empty, such as the `bin` of a run
that builds nothing, or the `.gen/schema` of a Go `build-describe` whose
producers emit no contract. The restore then leaves the tree the producing execution left, not a
binary an earlier run wrote beside a green status. The command-output directory
is detached from an earlier session's link before the emptying. When the
restore cannot empty the output, the hit is not served: the run falls back as
after any failed restore, and the task executes when no restore succeeds.

The emptying runs after the drift reference is taken and before the stamp
refresh, the `preBuild` hook and the subprocess. Each retry empties again. A
follower that adopts its leader's result executes nothing and empties nothing.
A cache hit and a coalesced waiter (a session that waits on another session's
cache lease for the same key, then restores its entry) execute nothing either,
and empty only an output their entry records empty. Each owned entry
leaves the output in one rename into a private directory, so a reader finds an
entry whole or gone. That directory is under the workspace scratch root, beside
the output when a rename cannot reach the scratch root, or inside the output
when the output is a mount of its own. When the emptying fails, the task fails
before its subprocess starts, with an error that names the output, and nothing
is stored.

**An emptied output never loses a committed file.** Before the scheduler
empties an `optionalEmpty` directory that declares `emptied`, and before a
restore writes anything for its task, it asks whether the Git index tracks a
file under the output's path, outside the kept subpaths. A run reads the index
once and answers every emptied output from that read, and reads it again when
the index file changed since: its size, its modification time or the checksum
at its end differs, as it does when a task stages a file. With
`index.skipHash`, `$GIT_DIR` set, a `GIT_CEILING_DIRECTORIES` that hides the
repository or an index it cannot read, the run reads the index at every
emptied output. A tracked
file deleted from the worktree counts. When the index tracks one, the
execution fails before its subprocess starts, with an error that names the
output, its path and the first tracked file: an emptied output
owns its path whole, so move the committed files out of it with `git mv`. For
a clientgen provider whose config lists only an in-module Go client, run
`git mv <project>/.gen/clientgen/config.json <project>/clientgen.json`; the
clientgen guard names the command for any other config. When
that file is gone from the worktree, the error says Git still tracks it and
names the `git rm --cached` that stages its removal. A hit is not served, so
the task executes and fails the same way. Outside a Git work tree the output
is emptied as before. A workspace with a Git entry at or above its root but no
git program fails the task, naming the missing program. A required or
command-output directory is emptied without the question.

A file that another task writes inside the owned region is removed with the
rest, exactly as a restore of the owner's entry removes it. A path that must
outlive the owner's execution has to be ceded by the owner. The TypeScript
`build-generate` cedes the config schema fallback `.gen/config-schema.json` and
its JSON Schema companion, which `config-extract` writes when
`options.generate.schema=false`, so a build keeps them.

A reader in another session that takes no task-output lock can see an owned
directory empty while its owner runs. A task that declares a read of the
resource the owner writes holds a shared lock on the owner's key, so it waits
for the owner's run to end. The TypeScript `run` and `serve` steps read `gen`:
a program they start never imports from a `.gen` that another session's
`generate` is emptying.

Four outputs are not emptied:

| Output | Why |
| --- | --- |
| An `optionalEmpty` project or workspace directory that does not declare `emptied` | The path can hold a file no task writes, which a run that writes nothing there reads |
| A file that does not declare `emptied` | The task replaces it whole |
| An invocation-scoped output | It lives in a private tree created for the run |
| A `pathFrom` output | Its path is known only after the task ran |

A required output is recorded present in every entry: ingest rejects a
required output that is empty. A restore of a present output removes every
owned entry the entry does not hold, which is what the emptying removes. An
optional output can be recorded empty. Under the command-output directory, the
restore of that record empties the output too, so an execution and a restore
still leave the same tree. The engine creates that directory for the command,
and each output in it has one owner. Under the project or workspace root, an
optional output can hold a committed file the task reads when it writes
nothing there, so neither an execution nor a restore empties it, unless the
output declares `emptied`. That flag states that only the task writes the path,
and the engine then treats the output as it treats an optional command-output
directory. The Go `build-describe` declares its `.gen/schema` output emptied,
and a provider commits its contract as `schema/openapi.json` outside it.

An `optionalEmpty` project or workspace file that declares `emptied` is
removed before its task executes and on a restore of an entry that records it
absent.
A run that writes no file, a deterministic skip included, is then cached as the
file's absence, and a hit never leaves a file an earlier run wrote. A
directory at the path is refused, not removed: the execution fails, and a
restore executes the task instead. A file the Git index tracks at the path is
refused as in an emptied directory; the index is read only while a file is
there. The Go and TypeScript `build-infra` and
`package-deployment` declare their manifests this way, so a library's skip is
cached.

A file that a task stops writing therefore stays in an optional project or
workspace directory that does not declare `emptied`, or in a `pathFrom`
directory, and in the entries captured from it, until the task removes it.

The key of a task with an emptied output carries an `emptiedOutputs` marker
that names those outputs. An entry stored by a CLI that emptied nothing can hold
an earlier run's files under the key of the current sources. The marker keeps
that entry at an address this CLI never asks for, so each such task misses once
after the upgrade, and so does each task that depends on one. A task with no
emptied output, including one whose directory outputs are all optional project
or workspace outputs that do not declare `emptied`, keeps its address. The selection fingerprint carries the
marker too, so the next publication republishes each release-set member whose
key moved.

**`--no-cache` never replaces a stored entry.** A bypassed run neither reads
nor publishes at its key (see
[Scoping the bypass to some projects](#scoping-the-bypass-to-some-projects)),
so a successful `--no-cache` run leaves the entry at its key as it was. The
entry of a task with an emptied output holds what its inputs produce, because
its producing run started from an empty owned directory, so no bypassed run is
needed to correct it. To drop entries you do not trust, run
`putnami cache clean`.

A CLI never sees the payload of another entry format, because the entry-format
version is part of the entry's **address**, not a field inside it:

```
address = sha256("putnami/store/entry-format\0" + <format> + "\0" + key)
```

A format-1 entry is therefore a clean MISS (never a whole-output payload
interpreted as a declared one), and a task-owned entry is invisible to older CLI
binaries running from another worktree against the same machine-global store —
which cannot be taught anything. Changing the format constant moves every
address, so a future format needs no migration code: old entries age out through
ordinary GC.

Whether a task takes this path is decided **statically**, from the declaration
and the job shape alone, never from run results — the lookup that happens before
the task runs and the store that happens after it must agree. A task without
a declaration executes and publishes no entry.

**No command is excluded.** `package` used to be: every packager also
read-merge-wrote a channel index at the root of the shared output directory, a
path no task could own, so a cache hit restored one packager's artifact and
skipped the merge — and `publish` then skipped a channel that had really been
built. The exception was an opt-in (`cache.restoreMode: all-or-nothing`) that
only the Docker candidate could make, and it left every other packaging task
executing on every run.

The fix removed the write instead of working around it. Each packager records its
channel in `<its own output>/channel.json`, and the index publishers read is
DERIVED over those records, so the record is captured and restored by the same
declaration as the artifact it describes. `<command-output>/metadata.json`
survives with a single owner — the archive packager — as the archive publication
manifest an archive uploader reads; it is a declared output like any other.
`cache.restoreMode` is accepted and ignored.

A selected `publish-docker` step reads the typed Docker candidate directly;
a sibling packager's record cannot suppress it, and publish-owned registry
evidence is never part of the package cache entry.

### Declared-output drift (committed generated bytes)

Some declared outputs are bytes the repository **commits**: a generated client,
a schema sidecar. For those, "did the task run" is not the whole question; the
question is whether the committed bytes still equal what the current inputs
generate. Only the writer can answer it, and only at the moment it writes —
anything that runs later in the session reads a tree the generator, or a cache
restore of its entry, has already rewritten.

A declared output may therefore carry `drift: "warn" | "fail"`.
The scheduler takes a digest of the output path **immediately before the task
writes it** and compares it with the bytes present afterwards, on both paths
that write:

| Path | Reference taken | Compared after |
|------|-----------------|----------------|
| executed | in `openTask`, before the preBuild hook and the subprocess | `finalizeExecutedJob` has published the entry |
| restored | in `restoreDeclaredCacheHit`, before the recorded tree is swapped in | the swap and the version restamp |

The two compare the same two things, so a cold run and a warm run reach one
verdict — which is how a fresh CI checkout holding stale committed bytes fails
from the restore path: the entry was published by the run that regenerated
them. A difference is reported as the diagnostic `generated-output-drift`,
naming the added, removed and changed paths (sorted, the list bounded, the
counts complete); under `fail` the task also fails with that code, while its
outputs stay written or restored so the worktree holds the regenerated bytes
to commit.

An output that held no bytes before the run is a **first generation**: a new
project has nothing to drift from. Outside a hosted run, when the Git index
tracks no file under the output's root, the project directory or the
workspace root for a `workspace` output, it reports nothing, under `fail` and
`warn`: the project is one nobody committed yet, as after `putnami init` on a
developer's machine or in a release smoke.
When the index tracks one, under `fail` it is a warning that says to commit
the output, and the task keeps its status; in a run with the `CI` environment
variable set, it fails.
In a hosted run, the checkout is what the repository holds, so the output is
one nobody committed and the task fails under `fail`.
The answer comes from the run's one read of the index, shared with the emptied
outputs. A workspace outside a Git work tree, or a host without `git`, counts
as untracked. Any other error of the read proves nothing: the first
generation warns, or fails in CI under `fail` with the error in the
diagnostic.

For a literal `path` the reference is that path. For a `pathFrom` output the
path is unknown before the run, so the reference is a digest of the **project
tree** — dot-directories, `node_modules` and `vendor` skipped on both sides —
and the resolved path is looked up in it afterwards; that walk is what limits
the policy to `pathFrom` outputs under the project root. Ceded subpaths
(`excludes`) are compared on neither side.

Three things never happen. The reference and the verdict are facts about the
worktree the task ran in, not about its inputs, so **neither reaches the cache
key** (`TestDriftReferenceIsNeverACacheKeyInput`). The diagnostic is appended
after the entry is published, so **it never travels in an entry** — the next
hit judges its own worktree. And a drift failure is **never recorded as a
replayable failure** (`recordableFailure`), the same rule a timeout and a
sensitive leak follow: the next run must look again. The `drift` field itself
is part of the task contract, so declaring it moves the task's key once.

### Concurrent cold misses

Worktrees sharing the machine-global store also share computation ownership for
the same missing cache key. After both local and remote lookup miss, the first
eligible requester claims a per-key lease before hooks, output preparation, or
subprocess execution. Sibling requesters wait for its atomic publish and then
restore that entry instead of running the job again.

The lease is an optimization, never a correctness dependency. A heartbeat keeps
long-running owners live; an expired or released lease lets exactly one waiter
take over, while a bounded wait, cancellation, or coordination error falls back
to normal local execution. Jobs with a known historical duration below the
lease's 200 ms coalescing floor bypass leases because coordinating them would
cost more than the duplicated work; jobs without history remain eligible so
fresh worktrees can coalesce their first cold run. The floor only decides
whether a sibling waits: a cheap job's result is cached, locally and
remotely, like any other.

The wait ceiling follows the job timeout multiplied by its configured retry
attempts (five minutes per attempt by default). Lease expiry normally wakes a
waiter earlier; the ceiling exists only so a live-but-wedged owner cannot make
coordination less reliable than independent execution.

### Concurrent sessions in one workspace

Two sessions in the same worktree can schedule the same project task with
different flags, or two tasks of one project that write and read the same
generated files. Their cache keys differ, so the lease does not coalesce
them. A task-output lock keeps them apart: a task never writes its outputs
while another session's task writes them, and never reads what another
task declares as its output while another session writes it.

Each task locks, exclusively:

- its command-output directory, `.putnami/out/<project>/~<command>`, always;
- its project, when it declares a project-rooted output (such as `.gen`);
- the workspace, when it declares a workspace-rooted output.

An executing task also takes a shared lock for each resource its definition
reads and does not write: its project for a project-scoped resource, such as
`reads: ["gen"]`, and the workspace for a workspace-scoped one. A shared lock
keeps out only the tasks that lock the same project or the workspace
exclusively, the tasks that declare an output rooted there. The `generate`
task declares `.gen`, so a build step never reads `.gen` while another
session's `generate` empties or writes it. A task that writes a resource
without declaring such an output takes no lock there: a task that writes a
workspace-scoped resource and declares no output does not protect that
resource's readers from it. The `sources` resource takes
no lock: the tasks that write it change source files, not declared outputs.
Shared locks coexist: tasks of several sessions read one project at once,
unless a task of their own session writes there when they start, and a task
that writes there waits until all of them finished.

A task holds these locks across a cache restore into its outputs, and for an
execution from the output preparation through the capture into the cache:
the version-stamp refresh, the preBuild hook, the subprocess with its
retries, and the capture. A serve-workload step is the one exception, below.
A `run` step is not one: a one-shot program keeps the locks it reads under
until its capture, after it exited.
A cache restore takes no shared lock: it writes the task's own outputs and
reads nothing another task writes. A task that adopts the result of another
command's identical task in the same run (a shared execution) executes
nothing and writes nothing: it holds the project and workspace locks an
execution of the task holds, for reading only, while it captures the outputs
the other task wrote. The other task releases its locks before this one takes
them, so another session can write the outputs in between. The task therefore
stores its entry only when it captures exactly the files, content and mode of
the other task's entry, and stores none when the other task stored none.

An executing task also locks its project for its preparation alone when the
preparation writes the project tree: the session has not yet started its
extension's preBuild hook for that project, or has not yet refreshed the
project's `.gen/version.json`. The task releases that lock before its
subprocess starts, unless its declared outputs or its reads need it, so a
long-running task such as `serve` that reads nothing another task writes
does not keep another session's preparation out of its project.

A serve-workload step, the long-running last step of a serve pipeline that
`putnami serve` starts, releases its command-output lock once its process
started. Another session can then run the finite steps of that project's
serve pipeline, such as config merge and generate, while it serves:
`putnami serve <consumer>` in a second terminal beside
`putnami serve <provider>`, when the consumer depends on the provider, or a
composition that starts the consumer after the provider. Those steps can rewrite
`.putnami/out/<project>/~serve` while the server runs; a cache hit restores
the bytes the directory already holds. A finite step of the pipeline keeps
its lock until its capture, although its command declares the serve
workload, and the serve-workload step keeps its project or workspace lock
until its capture when it declares a durable output there.

A serve-workload step keeps each lock it reads under, such as its project's
for `reads: ["gen"]`, only until its server is ready: until its process
claims readiness with the typed `ready` event of the runtime event protocol,
for a server or a workload, or 30 seconds after its first attempt's process
started when no claim comes first, retries included. A lock its preparation
also took ends there too. Its program has then loaded what it imports
statically from `.gen`, and another session's `generate` of the project runs
beside the server instead of waiting until it stops. A module the program
imports later, from a start hook or a lazily loaded route, is not covered. A
server whose program never claims readiness, such as one that does not use
the Putnami framework, keeps that lock for its first 30 seconds.

A task that needs one lock both to write and to read, or whose preparation
writes the project tree, holds that lock exclusively until its capture. A
serve-workload step whose preparation wrote the project tree and that only
reads under that lock holds it exclusively until its server is ready: other
sessions' readers of the project, such as a `putnami test`, wait for that
too. A `run` step whose preparation wrote the project tree holds it
exclusively until its capture. Such a preparation is the first execution of
the session in the project, as when every step before it was a cache hit.
Tasks of one session share one lock, held in the mode of the task that took
it first: a reader that starts while a task of its session writes joins that
exclusive lock, which then stays exclusive until the session's last task
holding it released it.

A task takes its locks in one order shared by every session, whatever their
mode: command-output directories first, then projects, then the workspace.
A task that waits for another session's command output therefore holds no
project lock meanwhile, and two top-level sessions never wait for each
other. Tasks of one session share their locks, so the lock does not change
the order within a session, with one exception: a task that needs a lock
exclusively while its own session holds it only for reading waits until
those readers finished, and the session's tasks that need the lock meanwhile
wait behind it. That wait prints nothing, and it is the only way a lock
changes mode within a session. When another session holds a lock, the task
prints one line to stderr that names that session and its tasks that hold the
lock, then waits:

```
putnami: /tooling/cli:test~test waits for session 20260925-192012-876307 (pid 4242, task /tooling/cli:test~test), which is writing .putnami/out/tooling/cli/~test
```

When several tasks of that session share the lock, the line names the first
one and counts the rest (`task /tooling/cli:test~test and 2 more`). It says
`which is reading` instead when none of those tasks writes under the lock:
they joined a writer's exclusive lock that the writer released since. The
line never names a process that is gone; it then says `another putnami
process`. A task that waits for shared locks names none of their
holders: several sessions can read at once, and a reader records nothing in
the lock file.

```
putnami: /app:build~generate waits for another putnami process, which is reading the project-rooted outputs of app
```

A writer waits until no other session reads, so readers of one project in
sessions that keep overlapping keep its writers waiting.

The wait has no time limit and ends on Ctrl-C. A task that another session
delays waits instead of failing, with one exception below. A nested session
that a task or its preBuild hook starts in the same workspace inherits the
locks the task holds at that moment, shared or not, so it never waits for
its own parent. A nested task can therefore write under a lock its parent
holds only for reading: another session's writer still waits for the parent,
but another session's reader does not wait for the nested task. A nested
session still waits for any other lock holder, and two cases never resolve
on their own. Another session can in turn wait for a lock the parent task
holds. Or the parent task reads under a shared lock, and a task of its own
session that holds a lock the nested session needs waits for the parent's
shared lock to be released. Neither progresses until one is canceled or the
parent task's own time limit expires. The parent task then fails with a
timeout; a wait line printed before names the other session, and a wait for
the parent's own session prints none.

The lock files live in `.putnami/locks/task-outputs/`. No input pattern or
declared output covers that directory. The lock is not a cache input. It is
`flock(2)` on Unix and `LockFileEx` on Windows, in shared or exclusive mode.

The version stamp a session seeds before it computes any cache key takes no
lock. The seed changes `.gen/version.json` only when the revision, the dirty
state or a source binding changed since the stamp was written. Once one
session wrote the current stamp, another session over the same worktree state
writes nothing. When a seed does write, another session that reads or
captures that `.gen` at the same moment can see the new stamp or a partial
one. A cache restore re-stamps what it restores.

### Source-writing fix tasks

A task can be keyed by an *unfixed* tree and then rewrite it — `golangci-lint
--fix`, `biome` in fix mode, TypeScript `lint --fix`.

A v3 task that declares `mutatesSources` (inseparably paired with the `sources`
write resource) uses a **clean-only status entry**. After a successful
execution, Putnami invalidates its input-digest memo and recomputes the digest
of that task's keyed source files:

- If the source digest is unchanged, the fixer made no keyed source edits. Its green
  status is reusable, so an unchanged warm `lint` can be served entirely from
  cache.
- If the source digest changed — or equality cannot be proved — the entry carries a
  cache-private mutation marker. Local, remote, and coalesced restore paths all
  reject that entry and execute the fixer in their own worktree.

The detector reads the file patterns from the same place the cache key does, so
it can never observe a narrower set than the key trusts: the task's declared key
files (or the job's `filePatterns`), the command's `filePatterns` flag, the
project's option layers, and the workspace-relative patterns. It also reads
every project config the key covers as text, as the key does, so a layout-only
rewrite of `putnami.json` counts as a source edit. A rewriter that
declares no project-relative patterns at all cannot be proven clean — its key is
blind to what it rewrites, so every result it publishes is marked, rather than
compared against a constant that never moves.

This preserves the useful part of caching without handing back a formatter's
verdict unless the same source bytes previously needed no edits. A contract-v2
task has no declaration from which to select task-owned capture and remains
uncached after the v3 cutover.

The source-rewriter task identity versions this detector separately from
ordinary task keys. An older, more conservative mutation marker therefore
cannot permanently shadow a clean result written by a newer detector.

Either way no source bytes are ever replayed out of a shared or remote entry.

Waiters that restore the owner's publish report **`coalesced`**, not `cached` or
`success`. This is a run-local outcome and is never persisted inside the cache
entry itself. It appears in live/text output, `session.json` as
`run.reuse.coalesced`, `sessions inspect`, structured output summaries, and
trace profiles as a `cache-coalesced` instant event with job-end status
`coalesced`. Ordinary warm local or remote hits remain `cached`; the process
that owned and executed the cold miss remains `success`.

A second arrangement reports the same outcome, and it is the same statement about
provenance: a **plan-level shared node**. When several commands schedule
content-identical work over one manifest task, the planner groups those nodes and
the first one to miss executes; the rest adopt its result and report `coalesced`
(see *Cross-Command Shared Executions* in
[04-job-execution.md](04-job-execution.md)). Each member still computes its own
key and publishes its own entry, so this changes what a **cold** run spends and
nothing about which addresses hold what.

### Atomic Writes & Cross-Process Safety

The store is shared by many concurrent processes (one per worktree), so writes are both atomic and **first-writer-wins**:

1. Create the entry under `tmp/{uuid}/` and ingest its files into `cas/`.
2. `os.Rename()` the directory to `blobs/{prefix}/{hash}/` — **without** removing any existing entry first.
3. If the destination already exists (a sibling published this byte-identical entry first), keep theirs and discard the staged copy.

Because entries are content-addressed, the loser of a publish race holds an identical copy, so never clobbering is safe — and it means a reader following a `.putnami/out` symlink into an entry is never yanked out from under it by a concurrent publisher.

Publishers hold the store's `.lock` in **shared** mode for the whole ingest+publish; garbage collection takes it **exclusive**, in short sections (see [Garbage Collection](#garbage-collection)). So under the GC lock no entry is mid-ingest, which is what makes the CAS orphan sweep (below) sound. The in-process mutex still serializes goroutines within a single process. On platforms without `flock(2)` the lock degrades to single-process safety (the primary worktree target is darwin/linux).

If the process crashes between steps 1 and 2, the partial entry in `tmp/` is cleaned up on the next run.

## Cache Stores

### Local Store

The default store. Writes to the machine-global per-repo store (see [Store Location & Sharing](#store-location--sharing)).

- Concurrent-safe across processes via an advisory file lock (shared for publishers, exclusive for GC), plus an in-process mutex.
- Bounded by a global byte budget enforced by [Garbage Collection](#garbage-collection).
- Recently-used entries (within the GC grace window) are never evicted, protecting in-flight readers.

### Chained Store

Combines local and remote stores:

1. **Read**: Check local first. On miss, check remote. Promote remote hits to local.
2. **Write**: Write to both stores.
3. **Prune**: Only prune local store.

### Remote Store

The CLI can share the cache across machines and CI runs through a remote build
cache server, which a cache provider extension serves and configures. See
[Remote Build Cache](#remote-build-cache) below.

## Remote Build Cache

The remote build cache shares cached results across machines and CI runs. A
build uses it only when an installed extension declares the cache provider and
that provider serves the run; the provider owns the configuration. When active,
the whole build's cache keys are negotiated
with the server in a single round trip before execution; remote hits are
restored into the local store (so a later local lookup hits without the network),
and freshly built misses are uploaded.

Cached results preserve the compact events that feed the live inline summaries:
test counts, coverage, generated file/artifact counts, warning/error counts, and
visible summary labels. Streaming logs, phases, and progress are not cached.
Remote servers advertise `action-events` before the CLI sends those events in
commit payloads; servers that support it persist and return them with hits.

The remote cache is strictly **best-effort**: any provider, negotiate, download,
or upload failure is logged and the build falls back to local behaviour. It can
only accelerate a build, never break it.

### Successful run markers for CI defaults

Remote caching also carries a separate successful-run marker used by smart bare
project selection on `main`/`master`. A fresh CI checkout often lacks the local
`.putnami/sessions/last-build.json` marker; when remote caching is active,
`putnami build` first checks the local marker, then asks the remote cache for a
same-branch, same-command-list, same-parameter marker. If the returned SHA
resolves in the local checkout, Putnami selects impacted projects vs that SHA.
If the marker is missing, stale, invalid, or the remote cache is unavailable,
the command falls back to all projects.

This marker is not derived from action-cache hits. A set of per-job cache hits
does not prove that the whole requested target passed together at one commit.
The CLI publishes the marker only after a fully successful all-project run or a
successful smart-selected full-target run, and publish failures are best-effort.
A run at a commit whose marker the provider settled, under a scope that still
holds, publishes nothing and starts no provider for it.

### Enabling and configuration

Remote caching requires an installed extension that declares the
`cache-provider` command, such as `@putnami/cloud`. The provider owns the remote
cache configuration: the core reads no configuration file and no configuration
variable, and credentials and server-specific auth stay in the provider too.
A run whose cache trust is not `none` starts the provider once, at the first
operation that needs it, and the provider answers `initialize`:

- `ready: false`: the provider has no remote cache to serve, which is the
  default. Its process stops, and the run builds locally with no notice.
- `ready: true`: the run reads and writes the remote cache, in the
  materialization mode the provider returns, or `full` when it returns none.

`@putnami/cloud` reads its own configuration: `.putnami/cache.json`, its
`PUTNAMI_CACHE_*` variables, and the default of a workspace linked to Putnami
Cloud, which uses the remote cache from its first build.

Variables the core still handles:

| Variable | Effect |
|----------|--------|
| `PUTNAMI_CACHE_TOKEN` | Passed through to the provider process for CI credential use; core never reads it. With [`--credential-fd`](03-commands.md#run-credential---credential-fd), the CLI removes it from its environment first, so no process it starts receives it, and hands the run credential to the provider through `authenticate` instead (see [Authentication](#authentication-per-user-token)). |
| `PUTNAMI_CACHE_TRUST` | Sets remote-entry trust to `ci`, `any`, or `none`. The resolved value is also exported to every job (see [Object cache](#object-cache-for-compiler-caches)). |

Local caching must be on (no `--no-cache`) for the remote cache to apply.

### Trust policy and provenance

Every provenance-aware provider hit is classified as `trusted` or `hint` from
the provider's authenticated identity. The client-supplied producer fields are
not authoritative: the provider derives and overwrites them before persistence.
Use `--cache-trust` to choose which remote entries can satisfy this run:

| Policy | Remote behavior | Default |
|--------|-----------------|---------|
| `ci` | Only `channel=trusted` can satisfy a job. Hints and channel-less legacy entries may warm verified CAS blobs, but the job always re-executes. | CI |
| `any` | Trusted, hint, and legacy entries may satisfy jobs. | Local development |
| `none` | Ignore the remote provider completely; the local store still applies. | — |

Resolution is explicit and source-aware: `--cache-trust` wins over
`PUTNAMI_CACHE_TRUST`, which wins over the command's workspace option
(`options.<command>.cache-trust`), then the environment default. For a
multi-command run, differing command options combine to the strictest policy.
A command whose jobs declare `sideEffects: registry`, which `publish` always has,
forces at least `ci` even when `any` was requested; `none` remains a stricter
opt-out. A `cloud` side effect alone, such as
`deploy`'s, does not raise the policy.

Older providers do not return a channel. Under `any` they retain their previous
behavior. Under `ci` their entries are treated as hints, so they cannot turn an
authoritative run green.

Remote successful-run markers do not carry provenance yet. Putnami therefore
uses them for bare `main`/`master` project selection only under `any`; under
`ci`, selection falls back to a local successful-run marker or all projects.

### Authentication (per-user token)

Every request carries a **per-user bearer token**; there are no shared secrets,
and the token is **never written to disk** by core. The `@putnami/cloud`
cache-provider resolves credentials lazily inside the provider process, using
its own sign-in state or inherited CI environment such as `PUTNAMI_CACHE_TOKEN`.
Core launches the provider with its inherited environment and never handles the
bearer directly.

A hosted run (`--credential-fd`) is the exception. The engine removes
`PUTNAMI_CACHE_TOKEN` from its environment, so neither the provider nor any
task inherits it, and hands the run credential to the provider over the
provider RPC: it lists the `run-credential` capability at `initialize`, and a
provider that echoes it receives the credential in one `authenticate` request
before any other op. A provider that does not echo it receives nothing. A
refused `authenticate` makes the run build locally, like a failed
`initialize`. Locally, without `--credential-fd`, nothing changes. The
[cache provider RPC](16-cache-provider-rpc.md) documents the op.

A declared provider that cannot serve the run says so once on stderr, and the
run builds locally. The causes are: a hosted run removed the provider from a
path extension, the provider fails to start, or its `initialize` handshake
fails. A workspace without a cache provider, and a provider that is not ready,
build locally with no notice, because local-only is the default there rather
than a degradation.

Provisioning the provider's configuration, such as authenticating the user and
writing `.putnami/cache.json`, is owned by the provider extension: the cloud
extension's setup and login commands.

### Materialization modes ("Build without the Bytes")

A remote hit's output bytes are fetched lazily — only when something actually
needs them. The mode tunes how much is materialized:

Concurrent worktrees coalesce an eligible remote restore before invoking their
session-private cache providers: the first process downloads the entry's missing
CAS blobs and publishes it into the machine-global store, then waiters restore
that shared entry without a second provider download. The same 200 ms
coalescing floor as computation leases lets known-cheap work restore without
waiting, while an expired lease or bounded wait falls back to a direct provider
restore so coordination cannot make the cache less reliable.

| Mode | A remote hit is restored with its files when |
|------|-----------|
| `minimal` | a planned job reads the task's files, the task declares a post-run report, or the task polices output drift. Every other hit is status only (the CI gate; the Cloud provider's default for a hosted run). |
| `toplevel` | the same, or the task belongs to a project the run selected. |
| `full` | always (local development; the default elsewhere). |

A planned job reads a task's files when it depends on it. A job the plan only
orders after the task, through write serialization or a contract client edge,
reads them when its cache key reads a file the task writes, when the task
declares an output its dependents read (`readByDependents`), when both belong
to one shared execution, or when the task is not planned. The later
job may execute and read those files, and even a later hit computes its own
cache key from the workspace, so the files must be there. An edge that only
orders the two jobs, such as the Go `infra` step after `compile`, keeps no
file.
A post-run report is the feature verification report or the executable
criteria projection, which the spec gate reads from the command output
directory after the run, the evidence fragment file `putnami-evidence.jsonl`,
which the evidence verdict reads there,
or a command-output file whose path the task reports at run time. A task that
polices drift compares the restored bytes with the committed ones, which needs
the bytes.

A status-only hit needs a provider that echoes `restore-result-only`
([`16-cache-provider-rpc.md`](16-cache-provider-rpc.md)). The provider then
returns the result and places no blob, core records the result in a local
result-only entry, and the task reports its cached status without writing the
workspace or taking its output locks. The run's cache summary counts it as a
provider hit with zero fetched bytes. A trusted hit is required: a hint hit
restored status only is a miss, because it fetched no blob to warm. With a
provider that does not echo the capability, every mode restores every hit
with its files.

A status-only hit leaves the task's output files in the workspace as they
are, so they can be absent or stale. A fresh checkout has none of them, and a
workspace that ran before can hold the bytes of another key: `bin/app` can
still hold the binary an earlier run built from another commit. This covers
the binaries and packages a task writes to the command output directory, such
as `bin/` or `lib/`, the files it generates into the project, such as
`.gen/`, and its command-output reports, such as `lcov.info`,
`results.junit.xml`, `coverage.out`, and `coverage.html`. When a tool outside
Putnami reads a task's outputs after the run, for example a CI step that ships
a binary or uploads a coverage or JUnit report, run in `full` mode, or in
`toplevel` mode with that task's project selected.

The test tasks of the Go, TypeScript, and Python extensions declare the
feature verification report, so their hits keep their files in every mode and
still download all their reports.

A result-only entry lives in the store at an address of its own and holds
one record, never a file. A later run that needs no files either is served
from it without a provider restore. A run that needs the files never reads
it: it restores the full entry from the provider, and executes the task when
that restore fails. A full local entry for the same key always wins over a
result-only one, even when its restore fails: the run then falls back to the
provider's full restore or to an execution, which rewrites every output.
Negotiation counts a key that a local result-only entry serves, and whose
files no job of the run reads, as a local hit, and does not ask the provider
for it. A run that holds such a key still starts the provider, because whether
a task's files are needed depends on the provider's echo, which arrives at
`initialize`. Garbage collection evicts result-only entries like any other
entry.

### What is and isn't cached remotely

The remote cache admits every entry a task's run publishes to the local cache, whatever its build duration or output size, unless the task has external effects. A failure record is never shared (see [Failure replay](#failure-replay-negative-entries)).

- **Tasks with external effects are never remote-cached**: their command's traits declare the registry or cloud side effect, or the task declares a registry or cloud effect, whatever the command is named. Their effect must always run.
- No duration or size rule leaves a result out: a 50 ms generation step that writes files is uploaded like a 5-minute build.
- All transfers are content-addressed and **digest-verified**; bytes that do not match their digest are rejected.

### Object cache (for compiler caches)

The task cache skips a whole task. It cannot help *inside* one: a compiler that
starts with an empty cache of its own recompiles everything a task does run, on
every fresh machine. The **object cache** is the generic surface that closes
that gap — small opaque payloads addressed by `(namespace, id)`, served by the
same cache provider over a local Unix socket, so a job process reaches it
directly instead of going through core.

Core stays language-neutral. It negotiates the socket and exports two variables
to every job it spawns:

| Variable | Meaning |
|----------|---------|
| `PUTNAMI_CACHE_OBJECT_SOCKET` | Absolute path of the provider's object-cache socket. Its **absence is the off switch**. |
| `PUTNAMI_CACHE_TRUST` | The run's resolved trust policy (`any` or `ci`), so a job filters objects by the same rule core applies to task entries. |

A job that sees the socket speaks the provider RPC on it: `object-get` to look
up a batch of ids, `object-put` to offer a batch whose bytes it staged in the
exchange directory (the socket's own parent directory). Both are best-effort,
puts are fire-and-forget, and a miss is indistinguishable from an object the
trust filter rejected. Full contract:
[`16-cache-provider-rpc.md`](16-cache-provider-rpc.md).

The two variables are **execution-only**. They never enter a cache key, a run
marker, or task parameters — the socket lives in a per-run temporary directory,
so a key that folded it in would miss on every run.

They are absent when:

- the run has no provider (the ordinary local-only build),
- `--no-cache` is set: a run that consults no cache hands its jobs none either,
- `--cache-trust none` disables the remote cache entirely.

Because a job can need the object cache when there is nothing else to warm, the
provider now starts whenever at least one planned job will execute locally, not
only when the run has remote keys to negotiate. A fully warm rebuild — every
planned job a local hit — still starts no provider at all.

Negotiation decides the plan's key movement (which files a result-only
restore may skip) only once a provider it started serves the run. When the
plan's declarations alone show such a job (a task with no cache key, one with
external effects, or one that reuses no entry), it starts the provider before it
keys anything. A provider that serves nothing — signed out, disabled — answers
`initialize` not ready, and the run then computes no key and no key movement
for it: it would warm nothing, and the run never starts it again. Without such
a job, the keys are computed and only the movement is skipped. A fully warm
rebuild that no provider serves yet starts none and decides no movement either;
should a later miss start one, that provider counts every serialization edge as a reader of files,
so it may restore files it could have skipped, never fewer. A provider that
serves the run is negotiated with as before, from the keys and the key
movement it computes for the plan. When no declared-capture key is left to
prefetch, every one being a local hit, a provider that serves the run decides no
key movement either: it counts every serialization edge, the same answer for a
later miss.

### Scoping the bypass to some projects

`--projects <p>` plans `p` **and its whole dependency closure** — a project
cannot build against unbuilt dependencies. `--no-cache` beside it therefore
recompiles that closure cold, even when the reason for the flag concerns `p`
alone.

`--no-cache-projects <selector>` is the scoped form:

```bash
putnami build --projects /services/catalog --no-cache-projects /services/catalog
```

| | `--no-cache` | `--no-cache-projects <selector>` |
| --- | --- | --- |
| Named projects' tasks | Re-executed | Re-executed |
| Their dependency closure | Re-executed | Served from cache |
| Their planned dependents | Re-executed | Re-executed (see below) |
| Everything else in the run | Re-executed | Served from cache |
| Remote cache | Not consulted at all | Consulted for the projects that keep it |
| Extensions receive `cache: false` | Yes (when typed by the user) | No — the bypass is per project, the parameter bag is per run |

Rules:

- The selector speaks the same grammar as `--projects` (project id, package
  name, path pattern, alias, group).
- Tag filters, `--exclude` and the workspace's default tag exclusions do **not**
  apply to it: it is a cache-policy target list, not the run's scope, so a
  project the workspace excludes by default stays nameable.
- A selector that matches **no** project fails the run with a usage error. The
  flag exists to take a project out of the cache; a typo that silently left it
  in would serve a cached verdict for exactly the task you asked to re-derive.
- The bypass extends to every planned task that transitively depends on a named
  project, over cache-key edges. A bypassed task re-derives its output from
  source, and that output may differ from what the entry at its key holds — so a
  dependent left cacheable would key identically and be served a verdict
  computed against the **previous** upstream content, which is exactly the
  reuse the flag exists to refuse. Write-serialization edges do not extend it —
  they never contribute to a key.
- A bypassed task is never looked up, never served (locally or remotely), never
  published, and never replays a recorded failure — and a bypassed **failure**
  records nothing. The one store write it may make is a DELETE: a bypassed
  success removes a recorded failure at its key, which is stale by the fact that
  the task just passed at those inputs. It keeps the exact key it would
  otherwise have had: the flag is execution policy, like `--max-parallel` and
  `--retry-failed`, and nothing derived from it reaches a cache key, a run
  marker, or task parameters.
- `--no-cache` subsumes it. When both are given, the run-wide flag wins.

A caller names the providers it must re-derive from source with
`build --projects <providers> --no-cache-projects <providers>`, so the
providers are rebuilt while the 90 %+ of planned tasks that are merely their
dependencies stay cached.

The bypass is whole-project, and stays that way. Narrowing it to only the
tasks that produce one output was measured and rejected: the tasks a narrowing
would restore were 2.6 s of processor time and 1.0 s of a nested run's 2.3 s
critical path, while the run's own floor, planning 141 tasks and restoring the
131 cached ones, is larger than both. A task-scoped bypass would also need a
second closure rule, over task edges rather than project edges, for the same
flag.

### Speculative prefetch

After negotiation, the CLI prefetches in the background — in parallel — the
hit-dependencies of every miss (the cached inputs a local build is about to
consume), so a job that must build finds its inputs already materialized instead
of blocking on them. A blob is fetched at most once, whether prefetch or the
job's own restore reaches it first.

## Cache Control

### Previewing what the cache serves

`putnami <verb> --dry-run` runs no task and says, for each cacheable task,
whether the local store would serve it (`HIT`), the run would execute it
(`MISS`), or its key depends on a planned task that runs first (`UNKNOWN:
depends on <task>`). It computes the run's own keys and writes nothing to
the store. See [Preview a run](03-commands.md#preview-a-run---plan-and---dry-run).

### Disabling Cache

```bash
# Skip cache for this run (entries are kept for future runs)
putnami build --no-cache

# Skip cache for these projects only; everything else in the run keeps it
putnami build --projects /services/catalog --no-cache-projects /services/catalog

# Re-run tasks whose identical failure is cached, keeping every other cache hit
putnami test --retry-failed

# Ignore only the remote provider; keep using the local store
putnami build --cache-trust=none

# Delete this repo's cached data (shared across all its worktrees)
putnami cache clean

# Delete every repo's cached data on the machine
putnami cache clean --all

# Garbage-collect the global store down to its byte budget
putnami cache gc

# Verify deterministic keys, captured artifacts, write ownership, and restores
putnami cache verify --impacted
```

Because the store is shared across all worktrees of a repo, `cache clean` clears the cache for **every worktree of the current repo**, not just the current one. It runs under the store's exclusive lock, so it waits for in-flight sibling builds to drain.

`putnami cache` with no subcommand runs none of them: it lists the subcommands
and exits with a usage error, so typing it to discover them deletes nothing.

Cache subcommands do not support `--dry-run`. Passing it returns a usage error
at parse time.

### Cache Determinism Verification

`putnami cache verify` audits the plan of the workspace's gate tasks (the
blocking commands of `putnami.ci.json` in its order, or those of the CI
protocol's default document, `lint,test,build`, that a loaded extension
declares) using the
ordinary engine, scheduler, cache-key builder, capture, and restore paths. It
does not define a second cache protocol and does not alter cache keys. The
command requires a clean worktree, creates three detached temporary worktrees,
and runs tasks serially so each task's filesystem observation has one owner:

1. Two live runs use independent empty stores. Equivalent tasks must compute
   the same key and publish the same declared-output manifest and bytes.
2. A third pristine worktree reuses the first store. Cacheable tasks must hit,
   and its final project tree must match the first live tree.
3. Each live task's workspace-tree changes must stay within the **project's**
   declared project or workspace outputs — the union over every task planned
   for that project, not the writing task's own outputs alone. That matches the
   one-owner-per-output model the manifests declare: `build-generate` is the
   single producer of `<project>/.gen` and declares that subtree whole minus
   the subpaths it cedes (to `build-describe`, `.gen/conf` to the two
   `config-merge` tasks, which declare the merged file inside it,
   `.gen/deployment.json` to `package-deployment`, and `.gen/requirements.json`
   and `.gen/infra/runtime.json` to `build-infra`, which declare them), while
   `build-describe`'s staging writes inside it and declares nothing. What the
   check still catches is a write that escapes the project's declared surface
   entirely, or one project's task writing into another project's tree. A task
   that declares `mutatesSources` may also change its own keyed source inputs —
   that licence belongs to the writer and is never inherited from a sibling.

Keys that explicitly depend on ambient environment or runtime inputs are
reported as `ambient` **when the two live runs differ**; that key difference
alone does not fail verification. Such a task's keys are still compared like
every other task's, so the summary's "N with declared ambient inputs" counts
declarations, not comparisons that were skipped. Captured-byte drift, an unreadable/missing entry,
an undeclared write, a missing hit, or a non-ephemeral live-versus-hit tree
difference is blocking. Use `--output=jsonl` for the versioned report containing
per-task check states, classified `.gen` paths, findings, and summary counts.

Every observed `.gen` path must have exactly one effective role. Putnami derives
`keyed-input` and `captured-output` roles from the existing task contracts and
treats its existing generated version and per-project infra manifests as
`ephemeral`. A project can classify a provider-owned exception in
`putnami.json` without changing cache keys or entry formats:

```json
{
  "options": {
    "cache-verify": {
      "keyed-inputs": [".gen/schema/**"],
      "captured-outputs": [".gen/client/**"],
      "ephemeral": [".gen/local-trace.json"]
    }
  }
}
```

Overrides are project-relative and must remain under `.gen`. Keep them narrow:
`ephemeral` paths are excluded from hit/live equality and accepted by the write
closure, while the other two roles remain checked against the task that owns
them. `--projects`, `--impacted`, `--filter-tag`, and `--all` select the audited
projects; with no selector, the command verifies all projects.

### Per-Task Cache Policy

Extensions control caching via the task manifest:

```json
{
  "cache": {
    "enabled": true,
    "deterministic": true,
    "key": {
      "files": ["src/**/*.ts", "tsconfig.json"],
      "env": ["NODE_ENV"]
    }
  }
}
```

Setting `"enabled": false` disables caching for that task entirely. Use this for
side-effecting tasks (e.g. `publish-*`) so a local cache hit can never skip an
external effect such as a registry upload.

A success is always cached. A skip is cached only for a task that declares
`"deterministic": true`, so its skip follows from its key, and only when the
task started before it skipped. A skip whose result carries the error code
`host-unsupported` describes the host, and it is never cached. A task that
declares `"recordsSkips": true` marks every skip its key does not explain that
way. Such a task, `@putnami/go`'s tidy check among them, needs CLI contract 37
(`RecordedSkipContract`), since an older CLI would cache the marked skip.

### Tasks a cache key cannot describe

`"enabled": false` also covers a second family: a task whose verdict depends on
something the key provably cannot name. A key that is *almost* complete is worse
than no key, because the task is then served a stored verdict that was reached
against different inputs, and it reports success for a workspace it never
examined. Three shapes recur.

**A per-run reference.** A value that is different on every run — a temporary
path, a session id — in a task's environment or params is a per-run identity:
a permanent miss for that task and every node sharing its execution. Run-level
values therefore travel on the scheduler's execution-only channel
(`jobProcessEnv`, `PUTNAMI_PARENT_SESSION_ID`) and never through the hashed job
context. The engine's own per-run references never reach a task at all: the
drift reference of "Declared-output drift" is taken and compared on the
engine's side of the task boundary (the session artifact baseline that used to
be handed to an uncacheable workspace verifier as a per-run path is gone).

**An input the task itself produces.** A cache key is computed immediately
before the job runs. A task that builds or generates one of its own inputs
mid-run therefore hashes the PREVIOUS run's bytes if it names that input in
`cache.key.files` or `cache.key.workspaceFiles`. The result is a key that does
not move when the thing it is supposed to describe changes. Name the settled
sources that derive the input, or nothing.

**An unbounded read set.** A workspace-wide verifier reads every project's
sources. A hand-written pattern list over a whole workspace cannot be shown
complete, and the first file it misses is a silently stale verdict. Such a task
reads the Git candidate cut instead, the tracked files and the untracked files
no ignore rule excludes, and keys on `git:**`, which hashes exactly that set:
its read set and its key
are then one list. `@putnami/sdd`'s `features-validate` (the `features` step of
`putnami validate-workspace`) and `@putnami/clientgen`'s
`clientgen-workspace-check` (the `clientgen-guard` task of `putnami validate`)
do this. The other `validate-workspace` checks name what they read through
input selectors, beside the listing of the cut, so an edit to a file they do
not read replays them.

### Source-Bound Tasks

A task can write outputs that embed the **source binding** of its own project:
the `source-v1` digest the scheduler stamps into `<project>/.gen/version.json`.
Go `build-describe` and TypeScript `build-generate` are two. Their feature
evidence names the binding of the tree they described. The binding covers
every project file, test files, specs and `putnami.features.json` included.
The task's key does not, because the task reads none of those files to build
its output.

Such a task declares `"sourceBound": true`:

```json
{
  "cache": {
    "enabled": true,
    "deterministic": true,
    "sourceBound": true
  }
}
```

The binding stays out of the key. Keying it would move the task's key, and the
key of every task that folds it, on an edit none of them reads. Instead the
binding is part of the entry's **store key**: the CLI stores, leases, uploads,
fetches and looks up the entry at a digest of the cache key and the binding.
The local store and the remote cache use the same store key.

1. When it stores the entry, the scheduler uses the binding the execution was
   stamped with: the one the stamp names for the project after the stamp
   refresh and the preBuild hook. An earlier task of the run, such as a lint
   fix, can move the binding after the stamp was written, so the scheduler
   rewrites the stamp from the current binding first. A follower of a shared
   execution uses its leader's binding. Every stamp write replaces the file
   whole, through a temporary file and a rename. The source-bound tasks of
   one project take turns from that rewrite to the capture of their entry: in
   one session through a per-project lock, and across sessions through the
   project's task-output key, which a source-bound task holds exclusively
   until its capture. No other source-bound task moves the stamp between the
   two.
2. When it looks up the entry, the scheduler uses the project's current
   binding. An entry is found only at the binding its outputs embed. A
   restore that writes only paths the binding excludes, such as a describe
   hit's `.gen/schema` and committed evidence, keeps the project's computed
   binding, so a warm run computes it once per project.
3. A workspace root Git does not manage uses the empty binding on both sides.
4. Inside a repository, a binding the CLI cannot compute gives no store key.
   The task executes without a lookup and stores nothing.
5. The key a hit or an execution publishes for dependents is the cache key, so
   no dependent key moves when only the binding does.
6. The failure cache neither records nor replays a source-bound failure. Its
   record lives at the cache key alone, and the cause can be a file the key
   leaves out, such as an invalid `putnami.features.json`.
7. The impact plan works from cache keys alone, so it reports a source-bound
   entry as absent; a lazy invocation producer is decided by its consumer's
   own lookup, at the store key. Remote negotiation never offers the
   task's key, and the restore fetches the remote entry on demand at its store
   key. Negotiation looks for a local entry at the store key: with one, a warm
   run starts no cache provider for the task; without one, the task may
   execute, and the provider starts as for any such task.
8. The task declares every output that embeds the binding. For Go
   `build-describe` that is `.gen/schema` and the committed
   `schema/feature-evidence/go-framework.json`, so a hit restores the
   committed evidence too.
9. An execution can move its own binding. Go `build-describe` converges
   committed sidecars the binding covers, such as `schema/http-routes.json`
   and `infra/requirements.json`. After a successful execution the scheduler
   brings the stamp to the tree the execution left. When the binding moved,
   the task executes once more, from emptied outputs, at the new binding, and
   the entry is stored at that binding. The evidence then names the tree the
   run leaves, with or without the cache, and the next run hits. A task
   settles at most once per run: when the binding moves again, the entry is
   stored at the binding its last execution read, and the run warns.

Entries stay immutable. A test-only edit stores a second entry beside the
first, the next run at the same tree hits it, and a tree that returns to the
earlier binding hits the earlier entry and gets its committed evidence back.
Two sessions at the same cache key with different bindings lease different
store keys, so neither waits on, or receives, the other's entry.

Go `build-describe` removes the committed evidence when its run wrote none,
because the app has no feature evidence or the project does not commit its
schemas. The entry then records the file absent, so no hit restores evidence
an earlier run left.

A manifest with a task that declares `sourceBound` requires CLI contract 10
(`SourceBoundCacheContract`), so an older CLI refuses the manifest instead of
storing outputs that embed a binding at the cache key alone.

### Version-Aware Tasks

Most tasks are **content-oriented**: their cache key tracks source files,
params, and upstream hashes, but not the release version — so a build does not
re-run just because the workspace release id moved.

Tasks that **stamp the publish version into their output** must opt out of that
by declaring `"versionAware": true`:

```json
{
  "cache": {
    "versionAware": true
  }
}
```

This mixes the full publish version (base semver + per-commit suffix) into the
cache key. Two runs with identical source/build inputs but a different version
suffix then **miss** and re-package with the correct version, while re-running
on the same commit still **hits**. It applies to library package artifacts —
npm packages (`package-npm`), Go modules (`package-go`), and version-stamped
archives (`package-archives`, `package-content`). Go binaries that inject the
version via `-X` ldflags get the same effect from a non-empty `version-var`
param instead. Docker packagers remain content-addressed: their image
stamp intentionally omits the publish version, SHA, and branch; manifest version
metadata is advisory, and publish resolves the session version independently.
Extension authors should not mark Docker packaging `versionAware` merely to
carry the publish version.

### The Build Stamp Is Not a Cache-Key Input

Release planning, execution and cached verification-report recovery share one
per-run version map. It combines the pre-hook tree identity with each release
line's version, resolved during planning. Later stages neither repeat the Git
history traversal nor observe a mid-run tag change that would move their cache
keys. A new run, including a watch iteration, resolves a fresh map; watch retains
its existing pre-hook tree snapshot so generated writes do not become a false
dirty suffix.

`<project>/.gen/version.json` records the revision a project was built at. The
scheduler seeds it for every planned project *before* any cache key is computed,
generation tasks own the `.gen` subtree that contains it, and packaging, publish
and deploy read it as the release identity. Two rules keep those facts from
turning every commit into a cold build:

- **Generation stays content-oriented.** Writing the project `gen` resource does
  *not* make a task version-aware. Generation output derives from declared
  content, so a new SHA on an unchanged tree must reuse it — otherwise the new
  key propagates through every downstream key that mixes it in and the whole
  compile / test / describe closure goes cold on a metadata-only commit.
- **The stamp is re-materialized after a cache hit.** A restored `.gen` subtree
  carries the *producing* run's stamp, so the scheduler rewrites
  `.gen/version.json` at the current identity immediately after the restore and
  before the hit is published — on the local, remote and coalesced legs alike. A
  deploy that reads the file therefore always sees the revision it is deploying.
  The rewrite is skipped when every identity field already matches, so an all-hit
  run keeps the build time of the run that produced its artifacts.

When a task's own input globs reach the stamp (TypeScript lint's `**/*.json`
does), the stamp is hashed as a description of the tree. Three groups of
top-level fields are left out, and no other:

- `buildTime` describes the invocation. Hashing it would let a run invalidate
  the very key it was computed under.
- `version`, `suffix`, `sha`, `branch` and `isDirty` name the commit. Hashing
  them would give one tree a different key at every commit.
- `image`, `image_digest` and `publish` name a publication of the commit. A
  Docker publish merges them into the stamp, and the scheduler carries them
  into the stamp of the next commit, so hashing them would key one tree by
  where it was last published.

Every other field stays in the key: `name`, `capabilityRoot`,
`capabilityPackages`, `contentHash`, and any field another writer merges into
the document. A task whose output embeds the commit does not list the stamp as
an input to follow it. It declares `versionAware`, or receives a `version-var`
parameter (see [Version-Aware Tasks](#version-aware-tasks)).

A workspace root Git does not manage has no source binding: no `git` program is
on `PATH`, or the root is outside every repository. The scheduler stamps each
capability package there with an empty `sourceBinding` and
`sourceBindingUnavailable: true`, and the capability producers emit their
manifest without feature evidence. The stamp is not a declared input of those
tasks, so the key itself carries the state: every task key of such a root
includes a `sourceState` marker, and an entry built in one state never serves
the other. A key computed inside a repository carries no marker and keeps its
address. A publication's selection fingerprint never carries the marker.

#### The stamp is a shared document

The scheduler owns exactly the identity fields — `name`, `version`, `suffix`,
`sha`, `branch`, `isDirty`, `buildTime`, `capabilityRoot`, `capabilityPackages`.
**Every other top-level key belongs to whoever added it and is carried through
untouched** by both the plan-time seed and the post-hit re-stamp. Extensions
depend on this: the TypeScript generator merges in `contentHash` (which the
running app reads back through `getBuildInfo()` to namespace its disk cache), and
docker publish overlays a `publish` object. Extension authors writing to the
stamp must merge into the document rather than replace it, exactly as the CLI
does — a whole-file rewrite destroys the other writers' fields, and after a
generation cache hit nothing re-runs to restore them.

An identity field the current build leaves empty is *removed* rather than
inherited, so a `suffix` from the previous commit can never linger and be read as
this build's identity.

The stamp is also the one file the emptying of an executing task's `.gen`
leaves in place (see
[Task-owned entries](#task-owned-entries-declared-outputs)). The scheduler
brings it to the run's identity once per project and session, before the first
task of that project executes, so a second task of the session that owns `.gen`
still finds it. The emptying keeps the whole document, so the fields other
writers merged into it survive, as they survive a re-stamp.

That write, too, is skipped when every identity field already matches: an
executing task keeps the stamp's bytes, `buildTime` included, as a cache hit
does. A task that runs on every run of an unchanged workspace
therefore rewrites no stamp. `buildTime` names the invocation that first
stamped the identity; its readers, a workload's `/version` answer and the
TypeScript `getBuildInfo()`, take it as information.

A restore also holds a project's `.gen` whose stamp, `<project>/.gen/version.json`,
differs from the entry's only in the fields the scheduler owns (`buildTime`,
the commit fields, `name`, `capabilityRoot`, `capabilityPackages`): the
re-stamp writes this run's values over them anyway, so an entry reused
across commits rewrites nothing. The fields other writers merged are compared.

### Watch Mode

Watch mode automatically disables the cache (`--no-cache`) to ensure fresh results on every file change.

## Garbage Collection

GC keeps disk use in check without manual pruning, on two axes — a **size budget** and a **use-based idle reclaim**:

1. **Enumerate** every entry across all per-repo stores under `~/.putnami/store`, each under its store's shared lock, summing real disk usage (the deduplicated `cas/` bytes plus per-entry metadata) and reading each entry's `lastused` (time + generation) and manifest blob digests.
2. **Idle reclaim** — drop entries not hit in the last `PUTNAMI_STORE_MAX_IDLE_BUILDS` builds (see [Build generations](#build-generations)), **regardless of budget**, so abandoned entries don't linger in an under-budget store. Entries used within the **grace period** are always spared (a live reader may still hold them).
3. **Budget eviction** — if total usage still exceeds the budget, select more victims oldest-first by `lastused`, down to a low watermark (80% of the budget). Reclaim is accounted in *deduplicated* bytes: a blob shared by several entries is credited as freed only when its **last** referencing entry is selected (digests are refcounted across entries), so shared blobs don't cause under-eviction. Grace-protected entries are skipped here too.
4. **Evict + sweep** under each store's exclusive lock: remove the selected entries, then delete every `cas/` blob not referenced by a surviving entry's manifest. The exclusive lock guarantees no blob is mid-ingest, so the surviving-manifest set fully describes the live blobs — the sweep is portable (it does not rely on hardlink counts) and also reclaims pre-existing orphans from crashes.

   Every lookup, publish and restore on a store waits while its exclusive lock is held, in every session sharing the store. GC therefore holds it in **sections of about 200 ms**, not for the whole pass. A selected entry leaves the store by one atomic rename into `tmp/`, and its tree is deleted after the lock is released. The live set comes from the manifests the enumeration already read; each section that deletes first re-reads the entries published since then, so a blob a publisher linked between two sections is kept. Measured by `BenchmarkEvictStore_ExclusiveLockHold` on a loaded laptop while evicting a tenth of the entries: a single hold used to last 0.9 s (1,000 entries, 10,000 blobs), 2.8 s (3,000 / 30,000) and 5.9 s (10,000 / 50,000). With sections, the longest single hold is 0.2 s, 0.2 s and 0.4 s, for a total of 0.2 s, 0.8 s and 3.2 s spread across the pass.

### Build generations

Each store carries a monotonic **generation** counter, bumped once per cache-using `putnami` run that touches it. Every cache hit (and freshly-built entry) records the generation it occurred in, so "idle" is measured in **builds**, not wall-clock — an idle machine (e.g. over a holiday) does *not* reap a cache that's still valued by your activity, and a busy machine reaps abandoned entries quickly. Idle reclaim only considers entries with a recorded generation; pre-existing entries from before this feature are reclaimed by the size budget alone until their next hit.

GC runs three ways:

- **`putnami cache gc`** — explicit, on demand (blocks on each store's lock as needed).
- **During a run, at batch boundaries** — each time a dispatch group finishes, the scheduler compares the projected usage with the budget: the usage recorded in `.gc-usage` plus the bytes this run has added to the CAS. The comparison reads a counter, not the disk. When the projection exceeds the budget, a pass starts in the background with idle reclaim off. It spares every entry the run has used since it started, on top of the grace window, so no job of the run loses an entry it has looked up, restored or published. The scheduler never waits for a pass and a pass never fails the run, but the run's jobs do wait for it: while it evicts, it holds the store's exclusive lock in sections of about 200 ms (step 4). It retries a busy store's lock for up to 2 s, then skips it. A pass that skipped a busy store records nothing and is retried at the next boundary, up to three times in a row, then after every further tenth of the budget of growth. A pass that finished still over budget (what is left is protected) is retried after another tenth of the budget of growth. The run waits for a pass before exiting, and the session record's `cache.storeBudget` member reports the passes, the entries evicted, the bytes freed, the stores skipped busy, and the total and longest lock hold. Skipped under `--no-cache`, and for a cache verification's temporary store.
- **Opportunistically after a build** — throttled to at most once per machine per hour, and **non-blocking**: it skips any store whose lock is currently held by a sibling build. Sibling builds wait on a store while it holds that store's exclusive lock (in sections, as above). A complete pass records the usage it measured in `.gc-usage`, beside the throttle stamp; a pass that skipped a busy store records nothing, because its measurement is missing that store. Skipped under `--no-cache`.

A run that ends with bytes no pass measured adds them to `.gc-usage`, under a lock shared with every other writer of the file, so consecutive runs within the hour see each other's growth; the next complete pass overwrites the sum with a measurement. The record is created only by a pass: a run's growth alone never becomes the machine's usage.

A pass during a run reclaims only entries the run has not touched. On a fresh disk, where every entry is the run's own, it has nothing to evict until the next run.

> **Grace must exceed your longest build.** The grace window is the only thing protecting a long-running reader in another build (for example, one whose `.putnami/out` symlink points into an entry) from eviction, because readers don't hold a lock for their whole lifetime. If a single build can run longer than `PUTNAMI_STORE_GC_GRACE` (default 1h) while the store is over budget, raise the grace (or the budget) so in-flight artifacts are never collected mid-build. A build's own in-run passes do not depend on the grace: they spare everything that build has used since it started.

| Variable | Effect | Default |
|----------|--------|---------|
| `PUTNAMI_STORE_MAX_BYTES` | Global byte budget across all per-repo stores. | 10 GiB |
| `PUTNAMI_STORE_GC_GRACE` | How recently an entry must have been used to be spared (and the in-flight-reader protection window). Accepts a Go duration (e.g. `30m`, `2h`). | 1h |
| `PUTNAMI_STORE_MAX_IDLE_BUILDS` | Evict entries not hit in this many builds, regardless of budget. `0` disables idle reclaim. | 100 |

These three GC settings are also configurable in the `store` section of `~/.putnami/config.json` / `putnami.workspace.json` (precedence: env > workspace > global > default) — see [Configuration → Build store settings](05-configuration.md#build-store-settings). The store **location** is env-only (`PUTNAMI_STORE_DIR`).

A `lastused` stamp is written on every cache hit (local or remote), and on every entry a machine worker's answer from memory serves again, so frequently-used entries naturally outlive idle ones.

## Extension-owned machine caches

Everything above is **core's** cache. The language caches below are **not**: each
is created, located and collected by the extension that owns it.

Core's whole knowledge of them is two declarations:

- **`extension.cacheRoot`** — every job context carries one stable machine-global
  directory the running extension owns, exported to subprocesses as
  `PUTNAMI_EXTENSION_CACHE_ROOT`. It defaults to
  `~/.putnami/cache/extensions/<extension>` (override the parent with
  `PUTNAMI_EXTENSION_CACHE_DIR`). Core creates it and never looks inside.
- **The shared OCI layer cache** — core resolves one directory per repository,
  `oci` under the build store, and exports it to every job as
  `PUTNAMI_OCI_CACHE_ROOT`. Unlike `PUTNAMI_EXTENSION_CACHE_ROOT`, image
  extensions and every worktree of the repository share it, and core owns it:
  `putnami cache gc` and `putnami cache clean` collect it. Extensions read the
  variable; you do not set it.
- **The reserved `cache-clean` / `cache-gc` commands** — hidden commands an
  extension declares in its manifest. `putnami cache clean` and `putnami cache
  gc` fan out to every installed extension that declares them, in name order,
  and report the bytes each reclaimed. Every extension is asked and **every**
  failure is reported: one broken extension no longer leaves the rest silently
  uncollected. `cache gc` also starts each extension's collector opportunistically
  at the end of a run, at most once per extension per hour, detached.

A new ecosystem bounds its own cache by declaring those two commands. No patch to
the CLI is involved, and core exports no per-language cache variable.

## Go compiler and module cache

> Owned by the `@putnami/go` extension.

Go's compiler cache is content-addressed and designed for concurrent processes;
downloaded module versions are immutable. Putnami therefore uses one flat cache
for every repository and worktree on the machine instead of multiplying it by
the number of worktrees:

```text
~/.putnami/cache/go/
├── build/   # GOCACHE: compiled packages for every toolchain/target/content key
├── prog/    # the GOCACHEPROG helper's compiled objects, when a cache provider serves the run
└── mod/     # GOMODCACHE: one copy of every downloaded module version
```

This root is outside the build store (`~/.putnami/store/<repo>`), so the store
budget above neither counts nor evicts it. Only the Go extension's own budget,
below, applies to it.

`./putnamiw` bootstrap builds, Go-extension jobs, and Go-backed extension
launchers all use this same root. In CI, persist `~/.putnami/cache/go`; one
restore then warms bootstrap and every Putnami job on that runner.

Existing per-worktree caches under
`.putnami/extensions/@putnami-go/cache` are not migrated or deleted
automatically because an older Putnami process may still be using them. Once no
older jobs are running, those legacy directories are safe to remove; new jobs
will not repopulate them.

The cache has a separate **10 GiB machine-wide budget**—ten concurrent
worktrees still share one 10 GiB allowance. `putnami cache gc` and the hourly
opportunistic pass after a run account for all three directories, then evict Go
build-cache files oldest-first by the recency timestamps maintained by Go, down
to an 80% low watermark. Neither runs during a run: the store's in-run passes
never touch this root. Entries touched within the grace period are protected. The immutable
module cache is preserved to avoid dependency-download churn and unsafe partial
module deletion; if modules alone exceed the budget, GC reports the excess but
does not delete them automatically.

Because only build entries are evictable, the watermark is applied to the build
cache's share of the budget — the watermark less the module bytes eviction
cannot reclaim — and never drives the build cache below a fifth of the budget.
Once modules alone approach the watermark the target is unreachable, and
deleting every compiled package on the machine would forfeit the whole cache
without bringing the total under budget.

| Variable | Effect | Default |
|----------|--------|---------|
| `PUTNAMI_GO_CACHE_DIR` | Override the shared Go cache root. | `~/.putnami/cache/go`, then `$PUTNAMI_EXTENSION_CACHE_ROOT/go` when no home directory is available |
| `PUTNAMI_GO_CACHE_MAX_BYTES` | Combined compiler/module byte budget across all repos and worktrees. | 10 GiB |
| `PUTNAMI_GO_CACHE_GC_GRACE` | How recently a compiler entry must have been used to be spared. Go duration. Any positive value is widened by one hour before it is applied (see below), so the default spares entries used within ~2h. `0` disables protection. | 1h |

Go refreshes an entry's "last used" mtime only once it is already an hour stale,
so an entry a running compile is reading can present an mtime up to an hour old.
`PUTNAMI_GO_CACHE_GC_GRACE` is therefore widened by that hour before it is
applied — a 5m grace spares entries used within ~65m. Without the margin, GC
could evict a file a concurrent `go build` has already been handed in its
`-importcfg`, which fails that build rather than merely missing the cache. Go's
own trimmer applies the same correction to its age limit.

## Bun package cache

> Owned by the `@putnami/typescript` extension.

Bun already stores downloads once per machine at `~/.bun/install/cache` and
materializes each worktree's `node_modules` with clonefiles on macOS or
hardlinks on Linux. Putnami preserves this native layout: repositories and
worktrees share downloaded bytes, while their mutable dependency trees remain
isolated. In CI, persist `~/.bun/install/cache` and reconstruct `node_modules`
with `bun install --frozen-lockfile`.

A Bun that Putnami installed under the Putnami home keeps its package cache
under its own install,
`~/.putnami/toolchains/bun/bun-<version>/install/cache`, and writes nothing to
`~/.bun`. `putnami cache gc` bounds each of those caches separately, with the
budget and grace period below: each installed release has its own 10 GiB. `PUTNAMI_BUN_CACHE_DIR` or `BUN_INSTALL_CACHE_DIR` names one
directory for every Bun.

Each package cache directory has a separate **10 GiB budget**, enforced by the
extension's `cache-gc` command — run explicitly with `putnami cache gc`, or
started for you at most once an hour in a detached process so directory walks
never sit on a foreground cache-hit path. The collector evicts the oldest
downloaded package, registry-metadata, and cached Bun-binary entries down to an
80% low watermark. Bun does not expose per-package access recency, so this is
intentionally an age-based policy with a 24-hour grace period rather than LRU.
Unknown layouts and Bun's `links/` global virtual store are accounted but
preserved.

`putnami cache clean` does **not** wipe the Bun package cache. It is
re-downloadable but expensive and shared with every other repository on the
machine, so a cold rebuild in one worktree does not cost every other checkout its
downloads; the incremental `ts-types` scratch under `.putnami/cache` is what
clean removes.

TypeScript action-cache keys hash the workspace package/lock files and the root
TypeScript/Biome configuration, so a dependency-only or root-config change cannot
restore stale build, test, or lint results. They also vary with the Bun **binary**
version: Bun produces those outputs, and a package lockfile does not name the
Bun that runs. The TypeScript extension declares Bun as the `taskRuntime`
runtime toolchain of every task, so the toolchain field of the key carries the
lock identity of that Bun alongside the Go runtime identity. A workspace with no
`putnami.lock.json` yet runs the Bun on its PATH under an unavailable identity,
so its keys do not follow that Bun until the lock pins one.

| Variable | Effect | Default |
|----------|--------|---------|
| `PUTNAMI_BUN_CACHE_DIR` | Putnami override for the shared Bun cache root; translated into `BUN_INSTALL_CACHE_DIR` by the TypeScript extension. | Bun's `BUN_INSTALL_CACHE_DIR`, then `~/.bun/install/cache`, then `$PUTNAMI_EXTENSION_CACHE_ROOT/bun` |
| `BUN_INSTALL_CACHE_DIR` | Bun's native cache-root override. | `~/.bun/install/cache` for a Bun of the machine; `install/cache` under its install for a Bun that Putnami installed |
| `PUTNAMI_BUN_CACHE_MAX_BYTES` | Package/metadata byte budget across all repos and worktrees. | 10 GiB |
| `PUTNAMI_BUN_CACHE_GC_GRACE` | How new a downloaded entry must be to be spared. Go duration. | 24h |
| `PUTNAMI_TS_CACHE_GC_GRACE` | How recently a `ts-types` scratch entry under `.putnami/cache` must have been modified to survive `putnami cache gc`. Go duration. | 336h (14 days) |

## Artifact Store (binaries)

Separate from the per-repo build cache above, the CLI keeps a **flat, machine-global, content-addressed store of binaries** — extension/template binaries, the managed Go toolchain, and the downloaded CLI — shared across **every repo and worktree on the machine**. A given `(name, version, os/arch)` artifact is byte-identical everywhere, so unlike the build cache it has **no per-repo sub-level**.

```
~/.putnami/artifacts/
├── sha256/<digest[0:2]>/<digest>/   # extracted extension/template tree; the manifest sits at the dir root
│   ├── lastused                     # recency sidecar for GC
│   └── implementationdigest         # the installed-tree digest of an extension entry, once a run computed it
├── cli/<sha256>/                    # the downloaded prebuilt CLI (content-addressed)
│   ├── putnami                      #   the CLI binary
│   └── lastused                     #   recency sidecar — GC'd by recency, like sha256/ entries
├── cli-source/<source key>/putnami  # the CLI `./putnamiw` built from a source workspace, one per source state
├── roots/<id> → <workspace root>    # GC roots: one per workspace the CLI ran in
├── tmp/                             # staging for atomic, first-writer-wins admits (and GC-demoted remnants)
├── locks/<digest>.lock              # per-digest computation ownership; pruned with its entry
└── .lock                            # advisory lock: admits (shared) vs GC (exclusive)
~/.putnami/toolchains/<id>/<id>-<ver>/      # one installed toolchain per pinned release and machine (NOT garbage-collected; see below)
~/.putnami/toolchains/go/go-<ver>.pin.json  # the entry go.dev published for that release; @putnami/go answers a pin from it with no request
```

Extension/template entries under `sha256/` are keyed by the **bare-hex SHA-256 of the download archive**. CLI entries under `cli/` are keyed by the **bare-hex SHA-256 of the executable bytes**; the launcher accepts the current raw registry binary payload and legacy gzip+tar payloads, but always verifies the extracted executable against the digest recorded in `putnami.lock.json` (`cli.integrities[os/arch]`). Each worktree keeps a stable symlink (`.putnami/bin/extensions/<name>`) pointing at the shared digest directory.

The Go-backed `@putnami/typescript`, `@putnami/go`, and `@putnami/python`
extensions declare a runtime executable in their manifests. Installed
extension archives carry that executable at the declared relative path.
Mutable local sources instead declare a `runtime.prepare` command and its
complete input patterns; extension synchronization prepares the executable
before planning and every task directly executes that resolved path. There is
no task-time wrapper, `go run`, toolchain probe, or compatibility fallback.

A local prepared-runtime key covers the extension identity and version, the
complete runtime declaration and ordered input patterns, matched file bytes and
executable modes, the transitive trees of local Go module replacements, the
host OS/architecture, and the runtime ABI. Inputs are sorted before hashing.
Each file contributes its SHA-256, read through the file index, so an
unchanged run takes one stat per runtime source and reads none.
A replacement tree is enumerated once and consumed by both the digest and the
staged source view, so the two can never disagree about what a replaced module
may contain. That enumeration excludes VCS/orchestrator state (`.git`,
`.putnami`), the scheduler-owned `.gen` output tree, and the package-manager
install directories the planner already refuses to walk — minus `vendor/` and
`dist/`, which stay because a Go module may vendor its dependencies. Those trees
are derived from a previous task invocation or from a lockfile, so including
them would make the runtime digest follow an install instead of the module's
source, and an install is also what plants the bin symlinks a staged copy cannot
resolve. A symlink inside a replaced module is hashed and staged as a link when
its target stays inside that module; a link whose target is absolute or climbs
out of it is refused by both walks, because the build is content-addressed and
must not read bytes the digest does not cover.
Preparation receives an isolated read-only-shaped source view, runs with
`GOWORK=off`, and writes only below `{runtimeOutput}`. The owner re-hashes all
inputs after preparation and refuses admission if the source changed.

Publication uses the artifact store's exclusive **per-digest** ownership lock
and atomic first-writer-wins admit. Before an executable is admitted or reused,
the CLI verifies that it is a regular non-symlink executable and runs the
bounded `__putnami runtime-info` handshake. That handshake binds extension
name/version, host platform, CLI contract, runtime protocol, and runtime ABI.
A runtime that carries no version of its own, such as the Go and TypeScript
extension runtimes, answers the version of the `putnami.extension.json` that
declares it as its executable, and an empty version when no manifest does.
Its 10-second deadline counts from the runtime's first instruction. On macOS,
the host checks a freshly written executable after the process starts and
before it runs, and that check takes seconds on a loaded machine. The CLI reads
the new process's task counters and arms the deadline once they move, so the
check is not charged to the runtime. Once the runtime runs, the deadline does
not count the time it is ready to run and waits for a CPU either: the CLI reads
that time from the kernel on macOS (`proc_pid_rusage`) and on Linux (the
`schedstat` of each thread). It counts every moment on other systems, and
after a read that fails it counts every moment since the last read that
succeeded. It reads the runtime only, not the processes the runtime
starts. A separate two-minute bound caps the check and the wait together. A
runtime that blocks before the CLI first reads its counters keeps them still,
so on macOS the CLI also reads its memory: memory that malloc or dyld
allocated proves it ran, and its deadline counts from that first reading. Only
a runtime that blocks inside its loader before that reads as held, and stops
at the bound rather than at the deadline. A runtime still running at the
deadline, or at the bound, fails with `runtime.handshake_timeout`. Its message
states how long the host held the runtime and how long the runtime waited for a
CPU; at the deadline, it also states how long the runtime ran. It names machine
load or a blocked runtime rather than a malformed build. The toolchain version probe runs under the same rules
with a 5-second deadline.
Installed archive runtimes go through the same executable and handshake checks
in place. Any prepare, validation, or identity failure stops synchronization;
the CLI never falls back to a legacy wrapper path.

The synchronized content digest is included in local task cache keys, so a
runtime source or replacement-module edit cannot restore a result produced by
older executable bytes. GC/Clean remove orphan digest-lock files only while
holding the store-exclusive lock, avoiding flock inode-split races.

An installed extension's tasks carry the content digest of its installed tree
instead (see [Extension Implementation](#extension-implementation)). An entry
under `sha256/` never changes, so the first run that computes the digest
records it in the entry's `implementationdigest` file, tagged with the digest
schema, with the SHA-256 of each runtime executable beside it, and later runs
read that file instead of hashing the tree again. A record that holds an
executable the runtime does not declare is computed again. The
record is read and written under the store's shared lock, so GC never removes
an entry while its digest is computed or recorded; when the lock is not
available within 2 seconds, the run computes the digest and records nothing. A
record of another schema, or one that cannot be read, is computed again and
replaced. Only an entry inside the store is trusted with a record: a
per-worktree install can change between runs, so each run hashes it again,
and a file named `implementationdigest` there is payload like any other file. An entry of another store, such as one a link
installed under another `PUTNAMI_ARTIFACT_DIR` names, is hashed again on each
run too, and its record is neither read nor written. The bookkeeping files any
store writes at an entry's root, `lastused` and `implementationdigest`, stay
out of its digest, so the runs that use that store do not move it.

### Zero-init worktrees

Declared extensions and templates are **materialized implicitly from the lock on every command** — a fresh git worktree resolves its toolchain with no explicit `putnami install` and no per-worktree download. On the warm path it is a single stat per artifact; when the lock pins a digest the store already holds (a sibling worktree warmed it), a fresh worktree's "install" is just a symlink swap. A missing or GC-evicted (dangling) link self-heals on the next command. `putnami install` remains the explicit, eager path that resolves `latest`, advances the lock, and runs dependency/context generation.

Resolution order for the artifact store root:

1. `PUTNAMI_ARTIFACT_DIR` — used verbatim (and scopes GC to that single root).
2. `~/.putnami/artifacts` — flat, shared across all repos.
3. `<workspace>/.putnami/artifacts` — last resort when `$HOME` is unavailable (degrades to per-worktree, unshared).

### What stays per-worktree

Only content that is genuinely repo- or branch-specific stays out of the shared store: the `.putnami/cache` build scratch, `.gen/version.json` and other generated files, and `node_modules` (left to the package manager). Installs whose **binary bytes could not be verified** — an `PUTNAMI_UNSAFE_INSTALL=1` install, or a cross-platform lock that has no digest for this OS and whose registry advertised no integrity — also stay per-worktree and are **never** admitted to the shared store, so one repo's unverified bytes can never be served to another.

### Artifact GC

The artifact store has its own collector, separate from the build store's. It **never evicts an entry a workspace links to**, whatever its age: every command registers its workspace under `roots/`, and GC keeps each entry that a registered workspace's `.putnami/bin/putnami` or `.putnami/bin/<kind>/<name>` link resolves to. A root whose workspace no longer exists is pruned, and what it alone kept then ages out normally. Every other entry — whole directories under `sha256/`, and the CLI blobs under `cli/` and `cli-source/` — is evicted by recency: **wall-clock** idle past `PUTNAMI_ARTIFACT_MAX_IDLE`, then oldest-first to get under `PUTNAMI_ARTIFACT_MAX_BYTES`, protected by a grace window and an under-lock recency re-check (a worktree that just linked a binary, or a `./putnamiw` that just touched the CLI blob, is spared). Eviction is **self-healing**: a still-needed extension/template or compiled-extension digest re-materializes on that worktree's next command, and an evicted CLI blob is re-downloaded (or, in a source workspace, rebuilt) by the next `./putnamiw`. The whole pass holds the store's exclusive lock, so it never races an in-flight install or compilation — a genuine lock-acquisition failure aborts the pass rather than deleting unprotected. It runs opportunistically after builds (throttled, non-blocking) and explicitly via `putnami cache gc`; `putnami cache clean --all` clears it.

The toolchains the CLI installs (`~/.putnami/toolchains`) are a **separate** root and are *not* reclaimed by this GC or by `cache clean` — there is typically one directory per pinned release, and deleting one in use would break a concurrent build. Reclaim one by removing its directory directly: the next `putnami install` installs it again. The Go pin record, `go/go-<ver>.pin.json`, is under 1 KiB and is not reclaimed either; after you delete it, the next answer for that release asks go.dev again.

| Variable | Effect | Default |
|----------|--------|---------|
| `PUTNAMI_ARTIFACT_DIR` | Override the store location (and scope GC to it). | `~/.putnami/artifacts` |
| `PUTNAMI_ARTIFACT_MAX_BYTES` | Byte budget for the artifact store (separate from the build store's). | 5 GiB |
| `PUTNAMI_ARTIFACT_GC_GRACE` | How recently an entry must have been used to be spared. Go duration. | 1h |
| `PUTNAMI_ARTIFACT_MAX_IDLE` | Evict entries unused longer than this wall-clock duration, regardless of budget. `0` disables idle reclaim. | 720h (30d) |

## Diagnosing Cache Issues

When results seem stale or caching isn't working as expected:

```bash
# Force re-execution to rule out stale cache
putnami build --no-cache

# Use JSONL to see cache hit/miss per job
putnami build --all --output=jsonl | grep '"cache"'

# Check what would run (shows MISS/NO-CACHE per job)
putnami build --all --plan

# Clean the cache entirely
putnami cache clean
```

### Common Cache Miss Causes

| Cause | Symptom | Fix |
|-------|---------|-----|
| File changed | Different file content hash | Expected behavior |
| Task param changed | Different task params hash | Expected behavior |
| Upstream changed | Different upstream hash | Expected behavior |
| Env var changed | Different env hash | Check `cache.key.env` |
| Wrong glob pattern | Files not included in hash | Update `cache.key.files` |
| Version bump | Different effective project version | Expected behavior |
| Extension changed | Different implementation digest, or a different version for an extension without one | Expected behavior |
| New task format | Format version changed (now `v9`) | Clean cache after CLI upgrade |
| Directory output emptied before execution | The key carries the `emptiedOutputs` marker, or the marker names one more output | Expected once after each CLI upgrade that adds an output to it |
