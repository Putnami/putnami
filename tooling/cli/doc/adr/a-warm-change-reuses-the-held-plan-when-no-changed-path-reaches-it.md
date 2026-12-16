# A warm change reuses the held plan when no changed path reaches it

## Decision

A machine worker that holds a run, and serves the same request on a tree
where only worktree files changed, hands App.Run and the engine what the held
run loaded and planned, with the changed paths. Each takes it only when no
changed path can move what it read; otherwise it loads and plans as any run
does. The scheduler then keys and looks up only the tasks the change reaches,
as it already did, and answers the others from the held run.

Phases 1 to 3 (load, runtime synchronization, probe, selection, plan) read,
inside the worktree:

| Read | How a changed path reaches it |
|---|---|
| The workspace configuration, the extension manifests | its name starts with `putnami.` |
| The lock | its change moves more than toolchain pins for this host (below) |
| A project's configuration | it is the project's `putnami.json`: the project is read again alone (below) |
| Git's ignore and attributes rules, through Git | it is `.gitignore` or `.gitattributes` |
| A contract binding's document | it is `schema/openapi.json` |
| The probe's metadata inputs | the probe's snapshot records it, or one of its globs matches it, and the probe, answered again, answers otherwise |
| A step's activation files and contents | an activation answer read it, or listed its directory and that directory's stat moved |
| A discovered extension's sources, and the local module replacements of one whose runtime is prepared from them | it lies under one of those directories, as declared or, through a directory link, as resolved |
| Any directory listing, a project's includes | it is no regular file: a directory, a link, a removed entry, which may have been a link a project's includes name |
| Git, for the selection | the selection reads the change: `--impacted`, a bare command |

A file written in place in a listed directory moves no listing, so it reaches
no activation answer unless the answer read it. A
language provider declares its sources as metadata inputs (`**/*.go`,
`**/*.ts`): a change of one makes the probe answer again, starting one
process per provider whose inputs moved, as any run's probe does, and the held
plan is taken only when the workspace identity, each project's metadata
digest and each provider's answer are the held ones. The version snapshot is
read again on every changed tree: its dirty hash folds the change, and the
versions a key embeds are resolved from it. A held run whose activation
answers read the tree without a witness, or whose probe left no snapshot, is
weighed with nothing, and every changed tree loads and plans; an answer that
read nothing, such as a gate a project's type answers, has nothing to
witness. Git's refs,
index and configuration lie outside the worktree; the worker witnesses them,
and a move there computes the run whole, as before.

```mermaid
flowchart TD
  journal["the worker's journal: only worktree paths changed"] --> dispatch{"App.Run: a changed path is configuration,<br/>a contract, an extension source, or no regular file?"}
  dispatch -->|"no"| heldDispatch["take the held dispatch"]
  dispatch -->|"yes"| load["load the configuration, discover extensions"]
  heldDispatch --> engine{"engine: the same as above, or a probe input,<br/>an activation read, a selection that reads the change?"}
  load --> engine
  engine -->|"no"| heldPlan["take the held load and plan,<br/>read the version snapshot again"]
  engine -->|"yes"| plan["load and plan"]
  heldPlan --> scheduler["scheduler: key and look up the reached tasks,<br/>answer the others from the held run"]
  plan --> scheduler
```

The run that took the held plan executes the tasks the change reaches with
it, so it leaves the worker nothing of its phases to hold: what a later run
reuses was never touched by an execution. The worker settles the run, as it
settles any run that executed tasks, and holds the settling run's phases. It
serves one run at a time, so no other run reads the held values while one
executes on them.

The run that takes the held plan hands the worker the plan's fingerprint: the
workspace identity, and each job's key, dependencies, ordering, definition,
extension runtime digest and project metadata digest. The worker keeps it,
whether or not it keeps the run, until the next request. The settling run
that follows loads and plans the tree itself; when the fingerprint of its plan
differs, a read this table does not name moved the plan, and the worker
withdraws everything it holds, as when a sampled input digest differs, and
`putnami machine status` names it. The check runs only when a settling run
follows the run that took the held plan: a request that arrives first drops
the fingerprint unchecked. The comparison of each counted run with a run in
its own process holds the table in the tests.

## A lock change is weighed by what it moves

A changed `putnami.lock.json` is compared with the lock the held run planned
on, which the worker read when it decided that run, as this host reads both
(`lockfile.CompareForHost`): every entry without the archives and
integrities of other platforms.

| The change | What the run does |
|---|---|
| Other platforms' archives and integrities only | nothing this host reads moved: the run takes the held dispatch and plan, and the scheduler keys only the tasks whose inputs read the lock |
| Toolchain pins, at most | the run takes the held dispatch and plan, and resolves again, on the held extensions, the toolchains whose identity moved (`toolchain.MovedRuntimeToolchains`), before any key; the scheduler keys the tasks whose toolchain moved, which their held witness names, and the tasks that fold their keys |
| Any other lock difference, an extension, CLI or template pin, the format version, an agent artifact or a later section included; a toolchain an extension runtime is prepared with; a workspace whose CLI is built from source | the run loads and plans, as for any configuration file |

The implicit install a lock change starts before the run dispatches runs
aside from the held run: its engine runs take no position among the held
run's. When it adds a toolchain to the Putnami home, the witnesses of the
home's toolchain store move: the toolchains directory, and the directory
of the toolchain's identity, which a release of an identity already there
moves alone. With a lock change that moves toolchain pins at most, the worker
tolerates them, and the engine resolves every task
toolchain of the held extensions again, since one the held run found
unavailable may resolve now.

## A changed project configuration plans only what it reaches

A changed `putnami.json` of a project loads that project again and plans
again only the projects the change reaches; the rest of the held plan is
spliced in, and the result is the plan a cold run computes of the same tree,
byte for byte: the same jobs in the same order, with the same dependencies,
ordering edges, shared executions, artifact relations, invocation producers,
selections and identities.

### The plan as units and assembly

`planner.Plan` is two layers today, interleaved:

- **Units.** For one project, one command and one job definition: matching
  (`matchJobs`: the project's type, disabled jobs, publish channel, extension
  membership and activation probes), parameters (`mergeCommandParams`: the
  workspace's command defaults, the project's options, the manifest's flag
  defaults) and expansion (`expandJob`: the pipeline's steps after their
  conditions and activation gates, with the project's closure roots for a
  `closureFiles` gate). A unit reads the project, its configuration, its
  transitive dependencies' paths, the workspace's project roots, the changed
  files a selection owns, and the tree through activation probes; nothing of
  any other project's configuration.
- **Assembly.** Everything that orders, joins or numbers units across the
  plan: the order jobs are appended in (commands, then projects in selection
  order, then the fixpoint's emitters in rounds), the upstream, command and
  session emitters, session prerequisites and their bound parameters, edge
  resolution (`^`, `/`, `*`, `!`), artifact producers and consumers, shared
  executions and their global `shared-N` numbering by sorted identity, write
  serialization in a global topological order, the validators, and the
  identities.

Units hold the planner's reads of the tree and almost all of its per-project
work. Assembly reads no file: its inputs are the units, the workspace graph
and the selection.

### What the incremental plan recomputes

The held run keeps, with its plan, the units it computed (`planner.Units`),
keyed by what each read: the project's digest, its configuration included,
the extension and job definition, the command parameters, the closure roots,
the root set's digest, the owned changed files and the effective commands of
the selection. The activation answers a unit read are not in its key: they
are the held run's (`ActivationReads`), and a changed path that reaches one
plans the whole run, as before. On a changed project configuration:

1. **Load.** The project's configuration is read again into a new `*Project`
   (`workspace.ReloadProjects`); the held projects are copied, never mutated,
   since held jobs point at them. App.Run's dispatch and extension discovery
   read no project's own `putnami.json` outside an extension's directory, so
   both are the held ones. The workspace is rebuilt from the held projects
   and the new ones: indexes, graph, contract bindings, the global checks
   (identifiers, names, cycles) and the scope index, all in memory, with no
   other file read.
2. **Probe.** A project configuration is not a metadata input any provider
   declares, and a cold run probes every provider again when one changes: a
   provider, such as Go's, reads a project's `putnami.json` itself. The probe
   is asked again (`reprobed`), and the merged view is adopted into the new
   workspace. A provider answer that moved for another project widens the
   reach to it.
3. **Reach.** The reached projects are the changed ones, and, when a reached
   project's identity moved (name, type, tags, extensions, dependencies,
   publish, runs-with: what other projects' units and the graph read of it),
   its dependents and every project whose configuration names it by name or
   tag. A unit is recomputed when its project is reached or when any of its
   keys moved; every other unit is the held one.
4. **Assembly.** Assembly runs again over the units, the held ones and the
   recomputed ones, in the cold order. It is linear in the plan's jobs, reads
   no file, and is what makes the result the cold plan: the append order, the
   global `shared-N` numbering and the write serialization's topological
   order are functions of the whole plan, and computing them again from the
   same units gives the same plan by construction.

Assembly is not made incremental pass by pass. Each of its global passes
(append order, shared-execution numbering, serialization order, `*` and `!`
references, session prerequisites) depends on every job, so an incremental
version of each would recompute the same function with more state to keep
sound. Its cost is measured against the units' on this repository and on a
large fixture, and reported with each slice.

### What the scheduler keys

The scheduler answers from the held record each task of the reloaded plan the
change does not reach, as it does on any changed tree, and keys and looks up
the others (`scheduler.ReloadedPlan`, `held_partial.go`). The plan may differ
from the held one where the change reaches it, so its tasks are matched to
the held ones by key, not by position. A task is reached when:

- its project's units were computed again, which is every project whose
  configuration, as the plan reads it, moved;
- the record holds no task of its key, or one with other dependencies, another
  baseline, or another definition, step or artifact inputs;
- its key reads a changed configuration, as any changed path a key reads;
- its project's metadata digest moved, or its dependency closure's identity
  did: each project it depends on, transitively, by ID, path and metadata
  digest;
- it keys on the Git candidate cut, and the membership it folds moved: the
  membership encodes every project's configuration;
- or a task it depends on is computed (`computeDependents`, as before).

The workspace's identity digest is not weighed on such a plan: a key folds the
workspace only through its project's metadata digest, the files of its
closure, the keys of its dependencies and, for a task that keys on the Git
candidate cut, the membership, and each of them is weighed above for every
task. Every other changed tree is weighed against the
held plan whole, by position and with the workspace's identity, as before; a
change the units do not account for (the workspace's configuration, a scope,
a project added or removed) plans the whole run and keys every task. The test
with the Go and TypeScript extensions holds that every task answered from
memory has the key a run in its own process computes, and that every task
whose key moved is keyed.

### What plans the whole run again

| Change | Why the held units cannot answer |
|---|---|
| `putnami.workspace.json`, the lock, an extension manifest, `putnami.support.json`, `putnami.ci.json` | they define the extension set, the job definitions, the command defaults and the membership every unit reads |
| A scope's `putnami.json`, or a project's that other projects inherit as a scope | every inheriting project's identity and the scope index move |
| A change of `includes`, `activate` or `line` | the membership, the project roots' digest and every activation key move |
| A provider answer that moves the graph | the graph every unit's closure and every upstream emission read moves |
| A held run whose activation answers were not witnessed | a unit's reads are unknown |

The fallback is the cold plan itself, and the run records why
(`MemoryDecision.Replanned`).

### What holds it

- A differential test plans a corpus of configuration edits, each both
  incrementally from the held plan and cold, and compares a canonical render
  of the two plans that holds every field assembly and units set, in plan
  order: task options, dependencies added and removed, projects added and
  removed, a nested project, shared executions, a cycle introduced and
  removed. A randomized version applies random sequences of such edits. A
  difference fails the test.
- The settling run's plan fingerprint stays the guard in a worker.
- The incremental plan is measured, time and file reads, against a cold
  plan of the same tree.

## Why

A leaf change already keyed only the tasks it reached, yet still cost
about as much as before: every run on a changed tree loaded the workspace
twice (App.Run's dispatch and the engine) and planned again. On the counts
fixture, a run after one leaf file changed now loads no workspace and plans
nothing, keys and looks up the 3 tasks the change reaches, answers the 6
others, and its file index answers or reads only what those 3 keys read
(`TestAChangedLeafRunWorksOnlyOnWhatItReaches`). A run in its own process
gives the same tasks, keys and exit code, so the machine process decides no
key: phases 1 to 3 read the same files, and none of them moved.

Through the Go and TypeScript extensions, an edit of a Go or TypeScript
source asks the probe of that language's provider alone again, which answers
the same; the run loads and plans nothing, and keys and looks up the tasks of
the changed project and the tasks whose key reads the repository's Git
candidates, which any change reaches. An import of another workspace module
that go.work resolves moves the Go provider's answer, and the run loads and
plans again (`TestAWarmChangeOfAGoOrTypeScriptSourceWorksOnlyOnWhatItReaches`).
`putnami machine status` names the providers the probe asked again.
The run that executes the TypeScript build removes the project's `dist` and
writes it again; the watcher enters no `dist`, so the removal breaks the
journal of that run alone, and the unchanged run after it is held: the one
after that writes nothing in the worktree and is answered from memory.

## The work that stays outside what the change reaches

| Work | Where | Why it stays |
|---|---|---|
| The version snapshot, `git status` and `git diff HEAD` | engine, before the hooks | its dirty hash folds the change, and a version-aware task's key and every report name it |
| The run's versions, from the tags and the history | engine, on first use | they fold the snapshot; a held value would name the held tree |
| One stat per changed path, and of a listed directory around it | engine and App.Run | the stat is what says a path is a regular file written in place |
| The probe of each provider whose metadata inputs the change moved | engine | a language provider's answer, such as a module's dependencies, follows its sources |
| The reach of the change, over every planned task, in memory | scheduler | each task is weighed to know whether the change reaches it; it reads no file |
| The identity of each answered task's extension and project | scheduler | an extension's implementation outside the worktree is witnessed by no journal |
| The toolchain settings of the plan | engine | they follow the environment and toolchain files no witness sees |
| One stat per answered entry, and one last-use stamp | scheduler | another session's collection may have removed an entry |
| One session record per planned task | report | the session names every task of the run |
| The settling run, in the background | worker | the run executed with the held values, which the worker then no longer holds untouched |

On a change of a project's configuration, read again alone, these stay too:

| Work | Where | Why it stays |
|---|---|---|
| The workspace index, one read | engine, load | the recorded provider view every load adopts before its checks; the probe may have rewritten it since the held run |
| A copy of every held project, and the workspace rebuilt from them in memory: indexes, graph, contract bindings, checks, the recorded view adopted | engine, load | a project's identity, its dependency edges and the name and cycle checks are functions of every project and of the view |
| The probe, as any run's | engine | a provider may read a project's configuration itself and answer otherwise for any project |
| The selection, in memory | engine | it reads the workspace the changed configuration moved |
| The digest of every project and of every unit's key | planner | a unit is taken only while what it read is the same |
| Assembly, over every unit | planner | its passes (append order, shared-execution numbering, serialization order, `*` and `!` references, session prerequisites) depend on every job |
| The definition and closure of every task, matched by key | scheduler | each is weighed to know whether the change reaches it; it reads no file |
| The tasks that key on the Git candidate cut | scheduler | the membership they fold encodes every project's configuration |

## What would reopen it

A phase that reads a worktree file none of the rows of the first table
names: it needs a row, with the check that holds it, before a held plan is
reused across a change of that file. A settling run that withdraws the held
run for a differing plan is that miss, found after the run that took it.
A worktree reached through a directory link names every changed path outside
the workspace root the engine resolves, so every such change plans again.
