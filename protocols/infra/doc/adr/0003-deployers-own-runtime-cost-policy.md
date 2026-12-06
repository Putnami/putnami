# ADR 0003 — Deployers own runtime cost policy

## Decision

The runtime `scaling` block of a workload carries only workload-owned capacity
ceilings: `max` and `concurrency`. Minimum residency and billing or
CPU-allocation posture are deployer-owned and absent from the Go types and the
JSON schema. The strict readers reject `min`, `billing`, `requestBased`,
`cpuIdle` and `cpuAlwaysAllocated`, and name the reason through
`infra.RemovedRuntimeFields` instead of a bare unknown field. A serverless
deployer enforces scale-to-zero and request-based execution without accepting
an override from a workload manifest.

## Why

A workload knows its capacity; a deployer knows its platform, cost model and
operational safeguards. A workload field for minimum residency or billing
posture would let application code impose a fixed cost and change architecture
without control-plane review.

## What would reopen it

A deployer that cannot classify a workload without a cost hint only the
workload knows, which would be a reviewed deployer-side input, never a workload
field.
