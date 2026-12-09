# An impacted selection runs the tasks a toolchain pin move re-keys

## Decision

When the diff changes `putnami.lock.json`, `--impacted` compares, for each
loaded extension, the identity of each runtime toolchain it declares as the
base lock pins it and as the tree's lock pins it. That identity is the one a
task key holds: the declaration, the pinned version, this platform with its
integrity, and the executable of a provisioned candidate. Each task that
declares an alias whose identity moved, through its own `toolchains` or its
runtime's `runToolchains`, is seeded under a `toolchain-pin` claim where its
command may run, with the tasks of its project that depend on it. An
in-workspace extension prepared with a moved toolchain is seeded with every
task, since its implementation digest holds the toolchain.

```mermaid
flowchart TD
  diff["diff changes putnami.lock.json"] --> locks["toolchain entries:<br/>base lock vs tree lock"]
  locks --> ext["each loaded extension E,<br/>each alias A it declares"]
  ext --> id["identity of A on this platform,<br/>from each lock, no probe"]
  id -->|"moved"| tasks["tasks of E that declare A,<br/>where their command may run"]
  id -->|"moved, A prepares the runtime<br/>of an in-workspace E"| every["every task of E"]
  id -->|"unchanged"| none["no seed"]
  locks -->|"a lock does not parse"| wide["every alias of E counts as moved"]
  tasks --> walk["dependent closure, as a changed file's claim"]
  every --> walk
  wide --> tasks
```

A base without a lock pins nothing. A request a runner provider executes
keys on the runner's platform, so there an alias moves when its lock entry
differs at all. The comparison reads the two locks and the loaded manifests,
never a toolchain probe: a run through the machine process selects what a
run in its own process selects.

## Why

Before this, only the tasks that declare the lock as an input read a
toolchain pin move, so `--impacted` left out every task whose key the move
re-keyed, and only a full run found what the new toolchain broke. The
identity compared is the one the key derives from the same lock entry, so a
task left out keeps its key, and a lock that cannot be read selects wide: a
failure costs runs, never a stale gate.

Selecting every task that declares any toolchain on any lock change is
sound, but re-runs tasks whose keys did not move. Measured on this
repository at `bc6cdb63` on a 4-core Linux container: a PHP pin move plans,
under `lint,test,build,validate --impacted --dry-run`, 212 jobs over 47
projects, 10 of them selected, against 1,811 jobs over 166 projects for
`--all`. Planning the base tree instead of reading its lock costs a second
plan of the workspace to read one entry per toolchain.

## What would reopen it

A key that reads a toolchain fact the lock does not hold, such as the answer
of a probe, or a toolchain a task uses without declaring it.
