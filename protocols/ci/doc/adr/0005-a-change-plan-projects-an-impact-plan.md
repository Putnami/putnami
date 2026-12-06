# ADR 0005 — A change plan is a projection of an impact plan

## Decision

`putnami impact-plan <commands> --base <commit>` emits the ImpactPlan, the
document an extension reads: the changed files, the impacted projects and the
tasks the engine plans for the command list the caller names. It names no
repository and carries no digest, so it needs no remote.

A ChangePlan, the admission document a runner checks by digest, is derived
from it with `ChangePlanFromImpactPlan(plan, repository)`, which adds the
repository and the transitive dependents and stamps the digest. ChangePlan
version 1, its bytes and its digest do not change. Both documents have a
version and a corpus; `fixtures/impact-plan` pairs each valid plan with the
ChangePlan its projection must equal.

## Why

An extension cannot import the CLI's internal packages, and the structured
output of a command does not tie it to the engine's Go types. Runners admit
ChangePlans by digest, so a new member on the ChangePlan would change the bytes
of every version 1 plan and need a version every runner learns first. One
projection function means the two documents cannot disagree about one range.

## What would reopen it

A consumer that needs a ChangePlan member the ImpactPlan cannot carry, which
opens ChangePlan version 2.
