# A forced write order splits no unit

## Context

A shared execution runs one task once for several commands
(`plan_shared.go`): its first member by key leads, the others follow and
capture what the leader wrote. Together they are a unit. A follower captures
the tree as its leader left it only when no task that writes what the unit
reads or writes runs between two of its members. When one does, the unit is
split, and the follower reports a result of a tree its leader did not see.

`serializeWriteResources` orders the plan in two stages:

1. Each resource group serializes its writers in blocks, and its readers join
   the block of the writer they derive from. The readers of a project's
   sources that derive from no writer join the block of the leading fixers
   (the writers of `source-fixes`).
2. A post-pass forces an order on each pair of units of one project that
   rewrite its sources two ways: one may rewrite any source it reads
   (`mutatesSources` or the `sources` resource), the other names the files it
   rewrites (`declares.rewrites`, such as `build-tidy`).

Both stages split units:

- In stage 1, a member of a reader unit derived from no writer while another
  member, ordered after a fix by its own order-only edge, joined the fixers'
  block. The fix ran between the check and its follower: the follower/fixer
  split.
- In stage 2, when the members of a pair already reached each other both
  ways, the post-pass fell back to the leaders' order and skipped each edge
  that would close a cycle. The pair stayed partly ordered, and the edges it
  did add could lift a member of a third unit past a writer. In the probed
  case of the review that found it, j02 rewrites go.sum (followers j02~f1, j02~f2),
  j05 writes the sources (follower j05~f1) and j06 rewrites go.mod. The
  final order ran j05, then j06, then j05~f1
  (`TestSerializeWithSharedExecutions_TheProbedCaseSplitsNoUnit`).

Evidence: 20,000 random plans per row
(`TestSerializeWithSharedExecutions_ARandomPlanSplitsNoUnit`, seed 20261212,
the rows sparse, dense, two projects). On main, a plan that keeps its shared
executions holds a split unit 465, 712 and 600 times.

## Decision

A plan that keeps its shared executions has no split unit. A unit is split
when a job that follows no other writes what the unit reads or writes, or
rewrites its project's sources the other way, and runs after one member and
before another. Three rules hold this:

1. **A reader unit joins one block.** In each resource group, the members of
   a unit that read the resource take one block: the latest block a member
   takes, lowered to the block before the first writer that derives from a
   member, and never before the block of a writer a member derives from
   (`joinUnitBlocks`). A member moved to a later block waits directly for
   each writer up to it. When no block is left, the members keep their own.
2. **A forced pair refuses an edge that would lift a member of a unit.** For
   each pair of units that rewrite one project's sources two ways, walked in
   topological order, the order the plan already gives is tried first, then
   the other one (`unitOrder.force`). An order is taken whole or not at all.
   It is refused when one of its edges would close a cycle, or when its edges
   would split a unit that was not split before them: a third unit, or one of
   the pair's own. An edge the plan already implies through another job is
   still added, so a pass that removes that job keeps the pair ordered.
3. **A split that remains drops the shared executions.** When both orders of
   a pair are refused, or stage 1 left a unit split, `serializeWriteResources`
   reports false. `serializeWithSharedExecutions` then orders the plan without
   shared executions, the fallback it already uses for a cycle, with the same
   `plan.shared_executions_dropped` warning. Without followers, every unit is
   one job: no unit can be split, and each pair takes the order the plan
   already gives it.

```mermaid
flowchart TD
  groups["stage 1: each resource group orders its writers in blocks"] --> join["the readers of one unit join one block"]
  join --> pairs["stage 2: for each pair that rewrites one project's sources two ways"]
  pairs --> tryPlan{"the plan's order: no cycle,<br/>no new split?"}
  tryPlan -->|"yes"| take["add every edge of that order"]
  tryPlan -->|"no"| tryOther{"the other order: no cycle,<br/>no new split?"}
  tryOther -->|"yes"| take
  tryOther -->|"no"| refused["the pair is refused"]
  take --> next["next pair"]
  refused --> next
  next --> check{"a pair refused,<br/>or a unit split?"}
  check -->|"no"| keep["the plan keeps its shared executions"]
  check -->|"yes"| drop["order the plan without shared executions,<br/>warn plan.shared_executions_dropped"]
```

With these rules, on the same 20,000 random plans per row, no plan keeps a
split unit or a cycle. The plans that drop their shared executions are 1,762,
3,906 and 3,407, against 1,842, 3,999 and 3,528 on main, where only a cycle
dropped them. Ordering the pairs never closes a cycle
(`TestOrderRewriterUnits_ARandomPlanClosesNoCycleAndSplitsNoUnit`). This
repository's own plan for `lint,test,build,validate --all` (1,827 jobs,
11,129 edges) is the same on main and under these rules, and it keeps every
shared execution.

## Rejected options

- **Walk the pairs whose members reach each other in at most one direction
  first, then the pairs already split.** The review that found the split measured this
  mitigation: it took its probe from 4 splits to 1, with 0 cycles. It changes
  which pairs get their edges first, but it still adds the edges of a pair
  that cannot be ordered whole, so a split remains possible.
- **Refuse the edges of a forced pair, and drop the shared executions on any
  other split, without rule 1.** Every split of stage 1 then drops the shared
  executions: 2,305, 4,704 and 4,119 plans per 20,000, against 1,762, 3,906
  and 3,407 with rule 1. The run repeats work that sharing saves, for splits
  that a block chosen per unit avoids.
- **Drop only the shared execution that is split.** It needs a second fallback
  beside the one for cycles, and a second warning, for plans that no shipped
  manifest reaches: only `build-tidy` declares `rewrites`, and it is not
  shareable.

## Consequences

- No follower captures a tree its leader did not, in any plan that keeps its
  shared executions.
- A plan whose ordering would split a unit runs without shared executions.
  Its results are the same, and the run repeats the work that sharing would
  have saved.
- The edges of a plan without followers are unchanged: rule 1 moves only the
  readers of a unit with followers, and a pair of single jobs takes the order
  the plan already gives it. An unchanged run still executes no task
  ([an unchanged run of a go.work workspace executes no
  task](an-unchanged-run-of-a-go-work-workspace-executes-no-task.md)): these
  edges order execution only and enter no cache key.
