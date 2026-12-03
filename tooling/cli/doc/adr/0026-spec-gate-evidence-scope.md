# ADR 0026 — The spec gate's evidence scope

- **Status**: accepted. The producer rule of §2 and the `test` plan of §7 are
  superseded by
  [ADR 0072](0072-the-spec-gate-and-task-scopes-follow-declared-outputs-and-command-kinds.md):
  a producer is a task that declares the file, under a command of
  the verification or criteria kind, whatever the command is called.
- **Amended**: 2026-10-23, §1, §2, §4 and §7: on a local miss, the gate
  reads a report task's entry from the remote cache the run executes with,
  within a time bound, and fetches it into the local store only.
- **Amended**: 2026-10-23, §5: a narrowed run with no cache to read warns on
  every unresolved check, and this repository's contributor CI is such a run.
- **Amended**: 2026-11-26, §5: contributor CI is such a run only on demand
  with scope `impacted`; its nightly run selects every project
- **Amended**: 2026-10-27, §2, by
  [ADR 0095](0095-a-feature-authority-project-attests-for-the-spec-owner.md): a
  project whose `featureAuthority.owner` names a feature the owner declares is
  also a candidate.
- **Amended**: 2026-11-14, §8: the scope also bounds the session's own
  observations, so a proof from outside it is rejected on any selection.
- **Amended**: 2026-12-03, §9: outside CI and a hosted run, a requirement whose only
  unresolved checks only other hosts run is set apart as `unsupported-host`
  and warned.
- **Scope**: `@putnami/cli` spec gate (`internal/specgate`, the observation
  recovery in `internal/engine`) and the verification record of
  `protocols/features`

## Context

A `spectest.Proves(t, feature, requirement, check)` call lives where the code
it protects lives, so a project's requirement is routinely attested by another
project's test suite. Under a narrowed selection (`--impacted`, `--projects`)
the planner schedules those projects only as prerequisites (`test~generate`,
`config-merge`). Their `test~test` never runs, no observation report exists,
and a gate that reads only in-session observations fails `enforce` on a run
that regressed nothing.

## Decision

### 1. A cached observation is admissible evidence for an unselected project

A `test~test` cache entry holds the project's captured
`putnami-feature-verification.json` as a declared output. When the in-session
join leaves a requirement unresolved, the gate reads that entry from the local
store, else from the remote cache the run executes with. This adds no
trust assumption: `restoreReservedDeclaredArtifactEvents` already restores the
same artifact on a warm hit for a selected project.

The cache key closes the argument:

| Attester | Selection | Evidence |
|---|---|---|
| changed | `--impacted` selects it | its `test~test` runs: fresh observation |
| unchanged | not selected | its key did not move: the entry matches these inputs |

A session that also publishes keeps this table true: the release-set plan
narrows the publish alone, never the gate's own selection.

### 2. Candidates: the transitive dependency closure plus direct dependents

A **dependency** can attest because the owner's tests execute it; depth is
unbounded because the closure is exactly what one test process runs. A
**direct dependent** can attest because it is the concrete producer of the
contract the owner defines (in this repository, `tooling/sdd-extension` for
`protocols/architecture`, and `openapi`, `proto`, `grpc` for
`go/framework/api`). Beyond one hop a dependent exercises the contract only
through the layer between, which is already a candidate. The direct set is
bounded by fan-in (31 at most here), not by depth.

- **A project leaves the set only when its report producer ran.** The producer
  is the `test` job whose declaration names the report as a command-output
  file. `ProducesVerificationReport` in `cli-model/jobs` is the only copy of
  that rule, and the cache lookup uses it too. Prerequisite jobs such as
  `test~generate` carry command `test` but run no tests. A `test` pipeline with
  no v3 declaration has no producer, so its project reads as consulted and
  silent.
- **Silence is an answer.** An entry whose report output is recorded empty ran
  for these inputs and observed nothing. Only a candidate with no cache entry,
  an uncacheable test task, a remote lookup that failed or ran out of time, or
  `--no-cache` is unconsulted. Only the task that declares the report is asked,
  and the remote cache only on a local miss; other `test` steps are ignored.
- **An exhausted scope blocks.** When the candidate set is empty, or every
  candidate answered and none reported the check, the requirement stays
  `missing` and blocks: no test proves it. The group carries a
  `features.unobserved_requirement` warning saying the scope was exhausted and
  the fix is a `spectest.Proves` call.

### 3. The lookup is lazy

Recovery runs only for a group the in-session join left unresolved. A fully
verified run does no extra planning, keying, or hashing and never touches the
store.

### 4. Nothing is restored into the working tree

The report is read in place from the entry's `files/` directory. An entry only
the remote cache holds is fetched into the local store, never further. A file
under `.putnami/out` would make a project that never ran look like it did. A
restored observation must still name a regular file of the project that
published the entry. The report reference records the digest of the bytes
read and is marked `restored`, so an auditor can tell produced evidence from
recovered evidence.

### 5. Unresolvable evidence warns; it never sanctions

A check can stay unresolved because no source existed: no planned test and no
cache entry (empty store, cold remote, `--no-cache`). The requirement then
resolves to `unobserved`, which `GroupBlocks` does not block on, and the run
warns, naming the unconsulted projects and why.

- A requirement qualifies only when every check is satisfied or missing with
  reason `check-not-observed`. A skipped, failed, stale, duplicated, or
  unreadable check rests on an observation that arrived, and keeps blocking.
- The trigger is that some candidate could not be consulted. The gate cannot
  know which project attests a check without an observation naming it.

The cost: in a run with an unreachable candidate, a requirement that has no
test is warned instead of blocked. In every warm or non-narrowed run the
unconsulted set is empty and the gate keeps full strength. A narrowed run with
no cache to read, under `--no-cache` or with an empty store and the remote
cache off, warns on every unresolved check.

A run on demand of this repository's contributor CI with scope `impacted` is
such a run: it starts from an empty store and turns the remote cache off. Its
nightly run and its default run on demand select every project, so they are
not narrowed. A task scope keeps a project's criteria jobs
and drops the tests it does not name
([ADR 0044](0044-selection-is-task-level.md) §5). So when a change reaches a
project only for its criteria jobs, contributor CI runs none of that
project's tests. Each of its requirements that no planned test answers
resolves to `unobserved` and warns: contributor CI neither verifies it nor
blocks it, whether the test that proves it passes, fails, or does not exist.
Putnami CI reads the remote cache, so it judges the report an earlier run
with the same inputs recorded.

When the session's own work failed or was canceled, both scope messages
(unconsulted and exhausted) are silenced by the guard that suppresses the
sanction. A canceled `test~test` makes attested requirements look unobserved,
and advice to add a `spectest.Proves` call would be confident and wrong. The
failing job already explains the absence.

### 6. The record's protocol version does not bump

`unobserved` is a new value of an existing string field and `restored` is an
additive `omitempty` boolean, so the shape is unchanged. An older reader keeps
parsing; a bump would make it refuse the whole record. The closed vocabulary is
`features.ValidRequirementVerificationStates`, enforced by the record's strict
reader.

### 7. Layering

`internal/specgate` is the policy half: when to ask, which projects may be
asked, what an answer means. The engine owns the cache half behind the
`specgate.ObservationRecovery` interface, reusing the run's planner, params,
`store.CacheManager`, and remote cache. It keys one `test` plan over the
whole candidate set: a cache key mixes declared inputs and upstream keys, never
the selection.

### 8. The scope bounds in-session evidence too

The candidate set of §2, plus the owner itself, is the owner's evidence scope.
An observation the session's own reports carry counts for a feature only when
the reporting project is in the scope of the project that owns that feature.
Without this rule, a proof from outside the scope resolves the requirement
only when the selection happens to plan both projects, and a narrowed run that
plans only the owner fails on a change that regressed nothing.

An observation from outside the scope grants no support. The owner's group
carries a `features.invalid_observation` error per rejected observation. It names the
check, the reporting project, the owner, the proof file and the three fixes:
move the `spectest.Proves` call into the scope, add a dependency edge between
the two projects, or declare the reporter's `featureAuthority`. The error, not
the missing requirement, is what blocks: it blocks under `enforce` even when
an unconsulted candidate would turn the missing requirement into `unobserved`.
The project's failure repeats every error finding of its blocked groups, as it
repeats duplicated checks, so the run says what blocked; under `report` the run
prints the finding as a warning.

The rejection fires whenever the session carries both the owner's projection
and the reporter's observation, which every unnarrowed run does. A run that
plans only the owner cannot see the stray proof, and its exhausted or
unconsulted scope says so as before. Recovered observations need no check:
they come from candidates only. The finding reuses an existing code, so the
record's vocabulary is unchanged.

### 9. A check only other hosts run is set apart on this host

A proving test that compiles only on some hosts (the Linux job-control tests of
`cli/job-planning-execution`) leaves its checks unobserved on every other host,
and §5 does not apply: the reporting project was consulted. A stand-in test
with the negated build constraint calls `spectest.ProvenOnlyOn`, which reports
the check `unsupported-host` with the GOOS or GOOS/GOARCH hosts that run it.

- The pure evaluator keeps such a check `missing`, reason
  `check-unsupported-host`, and the record echoes its hosts.
- Outside CI and a hosted run, the collector compares the hosts with
  the CLI's own `GOOS/GOARCH`. A requirement whose only unresolved checks are
  such checks, none naming this host, resolves to `unsupported-host`, carries a
  `features.unsupported_host_requirement` warning, and does not block. Such a
  requirement does not start the recovery of §1 either.
- On a host a check names, the check stays missing and blocks. The stand-in also
  fails its own test there, so the build constraints cannot drift apart
  silently.
- A CI run or a hosted run sets nothing apart: a check its host cannot run
  blocks there as missing. A run is in CI when any variable a CI service sets
  is non-blank (`CI`, `TF_BUILD`, `JENKINS_URL`, ..., the list the machine
  process reads), `CI=false` included, and hosted when it holds a run
  credential; a doubtful run fails closed. The required gate therefore has to run on a host that proves the
  check, which keeps the exemption from turning into a permanent excuse when
  no CI host can run the test.
- Any other observation of the same check from the same project, a pass, a
  failure, a skip or a measurement, beats the stand-in in the project's report.
- A requirement that mixes an unsupported-host check with a check nobody
  reported is neither `unobserved` nor `unsupported-host`: it stays missing
  and blocks, since neither rule explains all its gaps.

The host stated by the observation is a fact, not a verdict: the gate decides
from its own host and from whether it runs in CI. The contributor workflow
proof replays the state where the evaluator's own verdict has only
unsupported-host gaps and the group carries the warning, as it does for
`unobserved`; the CI rule is the run's to apply, not the replay's.

## Rejected alternatives

- **Widen the plan by dependency.** A narrowed run would cost a full run.
- **An authored `attestedBy` on the criterion.** It duplicates what the
  `spectest.Proves` call already states; two declarations of one fact rot.
- **The whole workspace, or all transitive dependents, as candidates.** A cache
  key per project, and no attester the direct set misses.
- **Reading `spectest.Proves` calls from source at `validate`.** It needs a
  parser per test language, and states again what the observation already
  carries: its feature and its reporting project.
- **Excusing an exhausted scope.** It turns "nobody wrote the test" into a
  warning on the run best placed to prove it.
- **Reading build constraints at the gate.** It ties the gate to Go's build
  tags and to a parser per language; the stand-in states the same fact on the
  wire every language already writes.
- **Declaring the hosts on the authored criterion.** It moves a fact of the
  test's build into the feature declaration, a second copy that rots like
  `attestedBy`.

## Consequences

- Recovery costs time only on a run the gate would otherwise fail: the
  `protocols/architecture` case keys 31 candidates, about 4 s.
- The DARC import `cli.verification-observations.v1` stays `fail-closed`: a
  consulted source that did not report sanctions, an absent source warns.
- `putnami specs verify` renders the `unobserved` count, the
  `unsupported-host` count when there is one, and marks restored references.
- An attester two or more hops above its contract needs a new decision with its
  own bound.
- A change that adds a proof outside its scope passes a run that selects only
  the reporting project, and fails the next run that also selects the owner,
  which every unnarrowed run does.

## How this is proven

The production proof is this repository:

```
./putnamiw test --projects @putnami/sdd --enforce-coverage            # prime the attester
./putnamiw test,validate --projects go.putnami.dev/protocol/architecture --enforce-coverage
./putnamiw test --projects go.putnami.dev/openapi,go.putnami.dev/proto,go.putnami.dev/grpc --enforce-coverage
./putnamiw test,validate --projects go.putnami.dev/api --enforce-coverage
```

`tooling/cli/internal/cli/e2e/specgate/spec_gate_matrix_test.go` is a harness
for the states this repository cannot produce on demand: an attester reporting
a check failed, and an entry recording the report empty. Its fixture `test`
command has the real extensions' shape: an uncacheable `generate` step waiting
on `^generate` before the step that writes the report.
