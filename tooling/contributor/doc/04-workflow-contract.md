# Workflow records and handoffs

`build` coordinates an authorized outcome. `spec`, `design`, `review` and
`check` are focused interventions within its one contribution loop; `design`
covers a prototype and an ADR. The workflow source is in `src/skills/`; both hosts receive the same
content through the contributor extension. The exact v1 field contract is
[workflow.md](../src/skills/build/references/workflow.md), and the native CLI
command is described in the [CLI commands](../../cli/doc/03-commands.md).

Start with the requested observable outcome and acceptance. Native feature
declarations and specs supply requirement IDs and expected verification
checks. The local workflow JSON is an ignored projection that references
those exact Git-tracked versions, refuses symlinked refs, and partitions their
requirements into current, later
and excluded work. Excluding an outcome-changing requirement needs its actual
mandate or scope-decision reference. For example, a first export unit may cap
data size, but the requested large-data export remains a later requirement;
completing the first unit cannot complete the whole outcome.

The map has useful delivery units, milestone context and cycles. A unit states
its observable result, boundary, projects, covered requirements, dependencies,
required delivery stage and actual receipt. A milestone tracks coordination;
it is not a receipt. Unresolved unit decisions block its ready claim. The
next cycle names native provider task refs as opaque `{source,id}` pairs with
an optional paired revision and actual `tasks get` receipt, or an exact local
task record `{version:1,id,inputs:[ref],nextResult}`; a display string cannot
substitute for that identity. It also
names inputs, expected
inspectable result, environment and proof entrypoint. Later cycles remain
proportionate. A settled small fix reuses current intent and design, with a
reason when a new prototype or ADR has no role. The canonical stage inventory
still records `intent`, `spec`, `design`, `prototype`, `review`, `adr`,
`candidate` and `handoff` **for each unit**, each with a nonempty
`entryCondition` stating its observable starting prerequisite, exact inputs,
expected output, exit criteria and a supported result or explicit
non-applicability reason. A
current unit reaches ready only after each of its stages passes or is
not applicable, with candidate passed. Later units may retain pending stages.

Material specs, designs, prototypes and ADRs receive independent challenge of
their exact source and context versions. The reviewer writes an original
versioned report with stable findings, scenarios, consequences and
corrections. Later correction and re-review, counterevidence, or an
authorized deferral is appended as a resolution; changing an index digest
alone cannot renew an old opinion. Preserve historical examined artifact and
context bytes under immutable versioned paths. When an examined path changes
in place, a `challenge.snapshots` entry pairs the old exact ref with a copy at
a distinct path and identical digest. Later independent reviewer reports
belong in `challenge.revisions`; the latest binds the current source and
context, and a fixed finding requires a later review of different artifact
bytes. Stable earlier findings remain in the chain. Unrelated edits leave an artifact opinion
current when its examined inputs are unchanged. Any covered edit changes the
whole-tree candidate binding and invalidates its review/gate proof.

A prototype answers one material question within an effort ceiling. Its
record points at inputs, inspectable assets and instructions, observations,
simulations, assumptions, conclusion and remaining uncertainty. Simulated
behavior stays labeled. A reused implementation from the experiment goes
through ordinary review and the gate. The handoff names the mandate, unit,
native scopes, receiver and responsibility, exact inputs, expected output,
acceptance, original unresolved finding IDs and next action. Repository or
provider versioned refs travel across hosts; ignored local assets must be
transferred or reported unavailable to the dependent stage. Resume reconciles
the current provider revision, tree and producer refs instead of replaying a
conversation.
For the handoff unit, its `handoff.inputs` includes every exact next-cycle
provider receipt and local task record ref; a provider task without a receipt
is only a planning reference, not a transferred task body.

[Verify local evidence](05-change-verify.md) specifies the dossier and the
workflow record. Check `putnami change verify --help` for `--workflow` before
relying on a new record. `change verify --workflow <file>` can validate and project planning
progress, including pending work; it never grants the ready stamp. An optional
exact `workflow` ref on the v2 dossier makes the native verifier require
complete current requirements from the actual producer session and its
`spec-verification.json` report, in addition to the existing dossier's
candidate review, gate, qualification and acceptance. Older CLIs can ignore
an unknown dossier member, so a successful old `--record` call is not workflow
proof. Missing, duplicate, unknown, skipped, failed and stale native checks
remain incomplete. A source-level candidate result does not establish merge,
package publication, deployment or adoption; each later stage needs its own
actual receipt.

`putnami change finalize --partial-delivery` publishes a partial unit with
a non-closing parent reference. It rejects closing directives in caller
title, the fully normalized proposal body and branch commits before a write,
and skips the parent task's delivered transition.
The normal closing template and transition are for the complete mandated
outcome only. Native finalization still enforces proof, gate, English,
proposal read-back and comment controls in both modes. Build publishes its
own proposal unless the run is local; merge, release and deployment remain
bounded by the invocation's authority.
Provider label inheritance that relies on a closing task reference may not
run for a partial proposal; read back the actual proposal labels and report
their state rather than claiming the parent's labels transferred.

These records provide traceable local coordination, not a trusted authorship
service. The CLI checks structure and bindings; independent reviewers judge
semantic scope coverage and material decisions. A local checkpoint that was
not transferred cannot promise another workspace a working asset.

Hosted publication with a parent task and no `--workflow-file` writes its own
delivery record ([ADR 0019](adr/0019-the-hosted-gate-writes-its-delivery-record.md)):
the stages the session recorded, and the final gate and the merge as owed to
the hosted checks, the merge queue or auto-merge, never as passed. It advances
no unit and produces no workflow receipt. Pass the exact `--workflow-file` to
advance units with receipts.
Native preflight checks whether the outcome can complete after eligible current
units reach ready; partial delivery preserves pending later obligations. Exact
policy-named checks on the same full HEAD produce a `hostedWorkflowReceipt`
for each eligible unit: a current unit at `candidate` whose native checks
pass. A partial delivery whose valid workflow has no eligible unit, for example
a unit still at `building`, still publishes with its non-closing task
reference. It names no ready unit and produces no receipt, and the unit keeps
its stage. The hosted checks never stand for a unit's native proof.

A change that carries no feature requirement, such as an ADR with a
`decisions/<id>.json` file, names no source, and its unit lists no requirement. That unit
is current: it passes every final check of a current unit (stage at least
`candidate`, no unresolved decision, no stage blocker, its required receipt)
and needs no producer proof. The hosted checks advance it to ready, and a
complete delivery closes the task. Such a unit is only for a change that
touches no file a feature's checks cover: a change to the implementation of a
declared requirement lists that requirement and supplies its proof. When the
verifier knows the change's base, it refuses the whole record if the change
edits a native spec, an external spec a feature manifest names, or a feature
manifest; fold such a unit into the unit whose requirements it serves. A unit
whose changed files no project owns, such as a root-only change, names the
workspace root as its project, `{id: "/", manifest: ref}` of
`putnami.workspace.json`; a unit with no project scope is refused with the
changed files no project owns. The
external specs it checks are those the manifest at the workspace root and the
manifests at project roots, beside a tracked `putnami.json`, name.
Keep its original workflow file immutable and append a new stage-ready revision
using the native publisher result as the receipt. Native replay checks the
original inputs and provider status; a rewritten original or stale tree fails.
