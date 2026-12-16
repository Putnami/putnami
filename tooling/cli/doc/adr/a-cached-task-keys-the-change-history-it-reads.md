# A cached task keys the change history it reads

## Decision

From CLI contract 36, a cached task may declare the `changeHistory` runtime
input. The CLI reads the history since the run's impacted baseline once per
run: the baseline, whether the clone is shallow, the merge base, every commit
of `baseline..HEAD` with its message, and the workspace config at the merge
base. The task's key holds the SHA-256 of that history, and its job context
carries the same history. A run that does not select by impact, or a task that
reads no selection, keys `none`, and its job reads no history. A history the
CLI cannot read is the key's error, so the task fails before it runs,
with Git's error; where Git manages no root, the task runs uncached and reads
Git itself. An uncached task keys nothing of it, as before.

A machine worker answers a held plan only when each such task reads the
history of the same baseline as the held run. Git's state, which the history
is a function of for a given baseline, is witnessed outside the worktree:
`HEAD`, the refs, the packed refs, the shallow file, the packs and, in a
reftable repository, `reftable/tables.list`, which every ref update rewrites
while `HEAD` and `refs/` stay as they are. The baseline of a bare run
is not: it comes from the successful-run markers under `.putnami`, which the
worktree's journal leaves out.

```mermaid
flowchart TD
  sel["run's selection"] -->|"not impacted"| none["key: changeHistory=none<br/>context: no history"]
  sel -->|"impacted, baseline B"| read["read the history since B once<br/>(merge base, commits, config at the merge base)"]
  read -->|"Git fails"| failed["key error: the task fails unexecuted"]
  read -->|"no Git root"| uncached["the task runs uncached"]
  read -->|"read"| key["key: SHA-256 of the history<br/>context: the same history"]
  key --> held{"machine worker:<br/>same B as the held run?"}
  held -->|"yes, Git's witnesses hold"| answer["answered from memory"]
  held -->|"no"| compute["the plan runs, keyed as any run"]
```

`@putnami/sdd` caches `breaking-marker-validate` and
`feature-coverage-ratchet-validate` under this key; the ratchet also keys
`putnami.workspace.json`, which holds the current debt lists.

## Why

Both steps were uncached because no key named the history they read, so
every `validate` and `validate-workspace` executed them, and a machine worker
never held such a run: on the scale bench with `@putnami/sdd`, an unchanged
`validate --all` took 397 ms with a warm worker and executed 2 tasks, against
144 ms answered from memory once both are keyed. A commit, another baseline,
another impacted base, a fetched or a shallow history each move the history
or the baseline, so each re-keys, and a run without the machine process gives
the same keys.

The rung raises a floor. A reader below 36 validates the tree-fact rule only
in strict validation (packaging, `extensions validate`), not when it loads a
manifest. It would load a cached task that declares `changeHistory`, key it
without the history and hand its job none, so the job would read Git itself
and the entry would replay a verdict on a range the key never named: a stale
hit. So an `@putnami/sdd` stamped 36 refuses to load under a CLI below 36, and
a workspace that moves its `@putnami/sdd` pin past that release moves its CLI
pin with it.

## What would reopen it

A task whose verdict reads more of Git than the history describes, such as
the tree at the merge base beyond the workspace config, needs that in the
history first. A history too large to read once per run, measured on a real
repository, would call for keying the commit range instead of its content.
