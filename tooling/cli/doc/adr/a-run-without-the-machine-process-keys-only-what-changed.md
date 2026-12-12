# A run without the machine process keys only what changed

## Decision

A run in its own process, in CI, on a cold machine or with the machine process
off, keeps the keys it computed for the run after it, in
`.putnami/kept-keys/<plan digest>`, one file per plan, the eight written last.
Each holds, for every task the run looked up, its key and its context, and the
stats of the worktree's files the run took when it started, before it keyed
anything.

The next run of the same plan takes the stats again and weighs the paths that
moved, appeared or went away against its plan, as a run a machine worker
serves weighs its journal (`held_partial.go`): a task whose key reads one of
them, whose dependency it keys, or which a task it executes before may write a
file of, is keyed. Every other task is looked up at its kept key once its
context, derived again with no file read, equals the kept one. The context is
the key's derivation with the contents of the files folded as the patterns,
roots and paths that select them (`cachekey.ComputeJobContextKey`): the
dependencies' keys and artifact digests, the parameters, the environment
variables the key names, the versions, the toolchain, the extension's
implementation and the tree facts read from Git. A kept key is then the key
the run would compute, the same derivation over the same files, and the task
is looked up, served, restored or executed as at a key it computed.

```mermaid
flowchart TD
  start["run starts: stats of the worktree"] --> kept{"kept plan of the same digest,<br/>same executable?"}
  kept -->|"no"| all["every task keyed"]
  kept -->|"yes"| diff["paths that moved since its stats,<br/>those it took within the margin"]
  diff -->|"a Putnami or Git rules file, or more than 256"| all
  diff --> reach["reach: keys that read a path,<br/>their dependents, later readers of a writer"]
  reach -->|"reached"| key["keyed"]
  reach -->|"not reached"| ctx{"context derived again<br/>equals the kept one?"}
  ctx -->|"yes"| lookup["looked up at the kept key"]
  ctx -->|"no"| key
  key --> save["kept for the next run,<br/>with this run's stats"]
  lookup --> save
```

What the stats do not witness keys every task, or the task it concerns: a
stat taken less than the file index's margin after the file's times, which
could hide a rewrite of the same size in that tick, or on another device than
the clock; a directory the machine watcher does not enter either
(`node_modules`, `out`, `dist`, `vendor`, `.git`) and every symbolic link,
whose target can change while its stat stays, which reach every task whose key
reads at or below them; a task whose key reads outside the worktree's root,
such as a generate asset from elsewhere; a Putnami configuration or Git rules
file, and a changed path no key reads, which may move what the run loaded, as
a machine worker weighs it; a change wider than 256 paths; and a task keyed on
the Git candidate cut, whose candidates Git's configuration outside the
worktree moves. The build stamps every run writes before it keys anything are
weighed by what their keys read of them: the plan keeps each stamp's digests
as its run wrote it, and a stamp whose digests moved since, whichever run
rewrote it, reaches the keys that read it. A remote cache's negotiation, which
asks for every key before any task runs, takes the same kept keys
(`cachekey.WithKeptKeys`); a run a machine worker serves weighs the worker's
journal instead.

## Why

Without the machine process, every run keyed every task, so a change to one
leaf file of a workspace keyed all of it. With it, a change keyed only what it
reaches, and a run without it must do the same, with the same keys and
results. On a workspace of five projects of three tasks
each, an edit of one project's file keys its three tasks, and an unchanged run
keys none; the precompute that keys every task in full finds every task at the
key the run looked it up at
(`TestWithoutTheMachineProcessAChangeKeysOnlyWhatItReaches`).

The witness is the stats of the worktree, not the stats of what each key read:
a key reads its files through patterns, input selectors, closures, generate
assets and configuration layers, and a witness of each would need every reader
to report what it read. The stats of the worktree cover every file any of them
reads, and the reach the machine worker already uses says which keys a path
moves. The walk costs a stat per file outside the directories the watcher does
not enter: on this repository, 14,172 files in 57 to 92 ms on a 4-core Linux
container, and each kept plan holds about 1.3 MB. A tree that writes more
than 256 files, or a file no key reads, between two runs keys every task of
the next one, as a machine worker's run on a changed tree does: slower, never
stale.

The stats are taken before the run keys anything, not after it ends. A file a
task writes after another task's key read it is then a change the next run
weighs, never a stat recorded after the key that does not match what it read.
The run right after a run that wrote its outputs into the worktree keys again
the tasks that read them; the unchanged run after it keys none
(`TestTheRunAfterAColdRunDoesTheWorkOfARunInARow`).

## What would reopen it

A workspace whose walk costs more than the keys it saves, measured on a real
repository; a reader of a key input outside the worktree that the context does
not fold; or a CI whose workspace starts empty, which keeps nothing between
runs unless `.putnami/kept-keys` is kept with the checkout.
