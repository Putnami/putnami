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
| The workspace and project configuration, the extension manifests, the lock | its name starts with `putnami.` |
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

A changed configuration file loads and plans the whole run again. Planning
only what such a change reaches is not delivered here: the plan of one
project reads the configuration of the scopes above it and of the projects it
depends on, which no record names yet.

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

## What would reopen it

A phase that reads a worktree file none of the rows of the first table
names: it needs a row, with the check that holds it, before a held plan is
reused across a change of that file. A settling run that withdraws the held
run for a differing plan is that miss, found after the run that took it.
A worktree reached through a directory link names every changed path outside
the workspace root the engine resolves, so every such change plans again.
