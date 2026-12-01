# ADR 0142 — A run that stops only on drift runs again outside CI

- **Status**: accepted
- **Date**: 2026-12-01
- **Amends**: [ADR 0034](0034-a-declared-output-polices-its-own-drift.md)
  (its consequence "the next run is green")
- **Scope**: `@putnami/cli` (`internal/cli` terminal adapter, global flag
  `--fail-on-drift`), requirement `generated-output-drift-refresh` of feature
  `cli/job-planning-execution`

## Context

A provider's committed contract, `schema/openapi.json`, is a declared output
with `drift: "fail"`: the build that writes it compares the bytes with the
ones present before, and fails on a difference with the contract written
([ADR 0034](0034-a-declared-output-polices-its-own-drift.md)). A generated
client reads that contract as the workspace load found it, and its key folds
that digest ([ADR 0087](0087-a-fresh-worktree-restores-its-generated-clients.md)
decision 3): no job orders a client after its provider, and "the next command
loads the new contract and generates from it".

So after a change to a provider's endpoints, a developer or an agent runs two
builds: the first refreshes the contract and stops on its drift, the second
regenerates the client and type-checks its consumer
(`typescript/bench/dx`, iteration `client-add-field`). An agent spends turns
reading the failure and running the build again.

## Decision

**1. Outside CI, the terminal adapter runs the next command itself.** When a
job run of the terminal ends failed, and every task that failed, failed with
`generated-output-drift`, the CLI prints the outputs the run refreshed, with
the clients whose `generatedFrom` names a provider whose contract is among
them, and runs the same command line once more. The second run loads the
workspace again, so it reads the refreshed contract as committed bytes, and
the clients and their consumers are planned against it. Its result is the
command's result. It runs at most once: a second run that drifts fails as any
run does.

**2. CI, a hosted run and `--fail-on-drift` keep the failure.** CI is a
non-blank `CI` variable, and a hosted run holds the run credential: the
`cachekey.InCI() || runcredential.Hosted()` that already makes a first
generation fail ([ADR 0084](0084-a-first-generation-warns-outside-ci.md)).
`--fail-on-drift` is a global job flag that asks for the same outcome on a
developer's machine. Each keeps today's failure, with the same diagnostic, so
an uncommitted contract change cannot merge.

**3. The verdict does not change.** The scheduler still fails the task on
drift, and still writes the refreshed bytes. Only the adapter's reaction to a
drift-only failure changes. The reference, the verdict and the second run
reach no cache key: the second run keys its tasks on the tree it loads, as a
run typed by hand would.

**4. Only a text run of a command without effects, and only a drift-only
failure.** A machine-readable run (`--output json`, `jsonl`,
`cloud-logging`) prints one document or stream on stdout, which a second run
would break; its caller keeps the retry. A command with side effects outside
the workspace (`publish`, `deploy`), a run that planned a task with registry
or cloud effects, and a workload command (`serve`, a once workload) do not run
again: a second run would publish, deploy or serve a contract no commit holds.
A run where another task failed for another reason, an interrupted run, and a
watch, plan or dry run stop as they do today. The note names only the clients
the run planned, since the second run plans the same selection.

## Consequences

- One `putnami build`, `test` or `lint` after a change to a provider's
  endpoints refreshes its contract, regenerates the clients generated from it
  and checks their consumers. The output shows the drift diagnostic of the
  first run, the line naming the refreshed outputs and the clients, and the
  second run.
- The refreshed contract stays uncommitted in the worktree; the drift
  diagnostic still says to commit it, and the pull request's CI fails until it
  is committed.
- The workspace's before and after hooks run once per run, so twice for a
  command that runs again.
- The second run pays a workspace load and a plan; its unchanged tasks are
  cache hits.
- One build holds only when the drift is the run's first failure. The contract
  edge orders no job (ADR 0087), so a consumer that fails first cancels the
  provider's generation under fail-fast, and the run stops as before.
- A drift-only run whose after hook also fails still runs again: the second
  run's after hook decides the exit code.

## Alternatives rejected

- **Turn `fail` into a warning outside CI and order clients after their
  provider.** A client's key folds the contract digest read at load, and ADR
  0087 decision 3 removed the order from the contract edge so a provider may
  depend on its own client. Re-keying a client in the middle of a run would
  undo both.
- **Reuse a task flag such as `--fix=false`.** `fix` is a task flag; a run
  whose tasks declare none refuses it as undeclared, so it cannot be the
  switch of an engine behavior.
