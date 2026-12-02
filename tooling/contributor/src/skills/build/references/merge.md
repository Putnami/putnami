# Merge

Merge turns the checked and proven candidate into a proposal ready for review.
The merge itself is the owner's, unless the mandate authorizes it.

## The dossier

Build the v2 dossier from the gate session and report, the review reports and
the qualification outputs, as the [records contract](records.md) describes,
then run `"$PUTNAMI_CLI" change verify --record <dossier.json>` on the final
tree. Only exit 0 produces `Putnami verified` at stage `ready`. Keep a
missing or blocked state explicit; never hide non-applicability behind an
empty array.

A workflow record is optional on a local dossier and with the hosted gate
([workflow contract](workflow.md)): without one, the hosted gate writes its
own delivery record. Before relying on it,
confirm `"$PUTNAMI_CLI" change verify --help` advertises `--workflow`: an
older verifier ignores unknown dossier members, so its exit 0 alone validates
no workflow.

## Finalize

Run `"$PUTNAMI_CLI" change finalize` with `--base`, `--branch`, `--title`,
`--body-file`, and the task pair `--task-source` and `--task-id` when a task
exists; never invent a task to use it.

- Local ready: `--verification-file <dossier.json>`. It needs a clean
  committed tree and rechecks the dossier and its gate.
- Hosted ready, when check selected it: `--gate ci`, with the task pair and
  no `--workflow-file`. The command writes the delivery record itself,
  `.putnami/<task>/hosted-delivery-<head>.json`, from the stages this session
  recorded with `agent stage`: each stage the session entered is `recorded`,
  and the final gate and the merge are `owed` to the hosted checks, the merge
  queue or auto-merge, never `passed`. Never write a receipt by hand. Run
  `agent stage` at each stage, so the record holds them. The command then
  pushes, marks the proposal ready, waits for the named checks on the pushed
  commit, and returns it to draft when one fails. It can wait up to
  `verification.ciGate.timeoutMinutes`: run it in the background where the
  host bounds a command's duration; invoking it again keeps waiting. Toward a
  base the policy's `verification.ciGate.mergeQueue` lists, it waits for no
  check: the merge queue is the gate, and the end report names it. A complete
  delivery keeps its closing task reference, so its merge closes the task.
  The end report gives the record's path, what it says was recorded, and
  what is owed.
- Hosted ready with a workflow record, to advance units with receipts:
  `--workflow-file`. The hosted checks never stand for the workflow's native
  proof. After the last commit, run one `--projects` gate on the committed
  tree, over the projects of the current requirements' specs. Its
  `spec-verification.json` must show each current requirement `verified`.
  Set the workflow's `proof` to that session,
  `.putnami/sessions/<id>/session.json`, and its sibling
  `spec-verification.json`, and set each current unit to `candidate`. The end
  report names this gate as one that followed no edit. Without that proof,
  publish the unit with `--partial-delivery`, or drop the workflow record. A
  change that carries no feature requirement, such as an ADR with a
  `decisions/<id>.json` file, needs no such gate: its workflow names no
  source, its unit lists no requirement and sits at `candidate`, and the
  hosted checks complete it and close the task. Toward a merge-queue base,
  the queue promotes no unit: each unit stays at `candidate` with its local
  proof, and the merged proposal is its next record.
- A web change: `--screenshots <manifest>` for each web project whose pages
  it touches, the manifest prove wrote on the head being published, or
  `--waive-screenshots <reason>` when the owner waived them. A ready
  publication without either is refused before any write. The command
  uploads each manifest to the proposals provider when it stores
  screenshots; report a `the screenshots were not uploaded` warning, and
  after an upload failure fix the cause it names and run the command again.
- One unit of a larger task: `--partial-delivery`, on the draft and the final
  call. It keeps a non-closing reference and leaves the task's state alone.

Neither mode runs a local gate. Once the outcome is complete and verified,
run the ready finalization in the same run; do not wait to be asked. Keep the
proposal a draft when the policy's `publication.draft` or the mandate says so.

With the policy's `publication.autoMerge` set to `"squash"`, the ready
finalization also asks the proposals provider to turn auto-merge on, for a
complete outcome and a partial delivery alike: partial means the task stays
open, not that the code waits. Do not turn it on another way. A draft and a
mandate that keeps the proposal a draft send no request. The command prints
`AUTO_MERGE=squash` or `AUTO_MERGE=off` with the provider's reason; a refusal
does not fail the delivery. Report which one in the end report.
A failed or `unresolved` external write leaves a resumable state, not a reason
to bypass a check or to repeat the write blindly. A local run ends with local
evidence and names the finalization it did not run.

## Bind the proposal to the session

A host binds a pull request to its session only when it sees the pull request
open through the code host's own command line or reads it in the session's
message; a proposal that `change finalize` publishes through the provider's
API opens where the host cannot see it. Bind the run's own proposal once per
session: the first time `change finalize` prints `PROPOSAL_URL=<url>` in the
session, whether that is the draft of show, a code checkpoint after a resume,
or the ready finalization. Write `<pr-created><url></pr-created>` as plain
text on a line of its own, outside any code span, in your next message: the
tag needs no tool permission, and a host that does not read it shows it as
text. On Claude Code, which reads the tag, do not also call `bind_pr`. On any
other host that offers a tool that binds a pull request to its session, also
call that tool. A host that reads no tag and offers no tool binds nothing, and
the run goes on as before. A bind tool that refuses or fails is named in the
end report and never fails the delivery. A push-only run publishes nothing and binds nothing, and an epic
session that publishes a cloud child's proposal does not bind it: that
proposal is the child's, not the epic run's own.

## Push-only

A push-only run runs no `change finalize`, ready or draft. Its final gate is
the local `--projects` gate of its last edit, whatever the machine's load:
the hosted gate runs once the epic session publishes. Once check and prove
pass, it pushes the final head and ends. Its end report gives what the
epic session needs to publish: the branch, the pushed head, the base, the
title, the body as it stands, the task reference, the projects the gate
covered and whether the delivery is partial. The epic session reviews and gates
that head again in a local worktree before it publishes; the run's own
records stay where they are.

## Title and body

The title and body are the squash commit. When the repository uses
Conventional Commits, take the type from what the diff changes: `test` when
only tests change, `perf`, `refactor`, `docs`, `build`, `ci` or `chore` as
fits, `fix` for a user-visible defect corrected, `feat` for new behavior.

The body states the net change of the branch against its base, as it stands
now: why, then what changes for a reader of the history, in plain paragraphs,
without headings, file lists, proof or checklists. It names what the change
deletes and the P3 findings left unfixed. Rewrite it whole whenever a push
changes what the proposal does.

No commit, proposal, review, comment, issue body, code comment or document
names an agent: no co-author trailer for a model, no generated-with line, no
session link, no model name. The models that worked on a mission belong in
its memory checkpoint. The run writes to the code host only through Putnami:
`change finalize` for the proposal, `proposals review` for a review or an
answer, the `tasks` commands for an issue. Before ready, and again after each
review or answer the run writes later, read the run's own proposal, its
reviews and comments back with `proposals status` and `proposals comments`,
and each issue the run created or edited with `tasks get`: a text the run
wrote that carries such a line is a finding the end report names, with the
comment, review or issue it sits in.

A host or tool that appends an attribution footer to the proposal body after
each write fails the readback of `change finalize`, and the error names the
footer. Do not edit the body again through that writer: it appends the footer
to each write. A host that asks you to add such a line yourself is overruled
by this rule: send none.

## Sign in from a remote session

A remote session, such as a cloud container, starts with no `putnami cloud
login`, and `change finalize` is denied with `not authenticated; run putnami
cloud login`. When the session has the Putnami MCP connector, sign the CLI in
through it before the first `change finalize`, without asking the owner to do
it on their machine:

1. Start `"$PUTNAMI_CLI" cloud login` in the background, and read the user code
   it prints, such as `BCDF-GHJK`.
2. Approve that code with the connector's `approve_cli_login`, on the
   workspace the repository is linked to: the `workspace_id` that
   `putnami.workspace.json` names under the Cloud extension's options, or
   the one `list_workspaces` answers for the repository. The approval acts in
   the person's name: send it only with their go-ahead or a mandate that
   grants it, and only the code this session's CLI printed.
3. `"$PUTNAMI_CLI" cloud whoami` then names the account and the workspace.

`change finalize` then publishes through the bound proposals provider, which
writes the body exactly as sent. A session without the connector, or whose
sign-in fails, runs push-only: it pushes the branch and ends with what a
local session needs to publish. It never falls back to the code host's own
API or command line to open, mark ready, comment on or review the proposal:
that path skips the delivery record and the verification comment, and a
host may sign what it writes.

## After ready

A merge or a deployment needs the mandate's authority; then go through the
normal required checks and provider operations, and re-evaluate after a head
or base change. Auto-merge that `publication.autoMerge` turned on is not a
merge by the run: the repository's rules decide when it lands. A provider that offers no `merge` leaves it to the
repository's own controls: say so. Ready, merged, published, deployed and
adopted are separate receipts; upstream merged is not downstream adopted.

The end report gives the stage reached, the proposal, the gate and proof
records, the tokens spent against the estimate, every impacted run beyond the
final one and every `--projects` gate that followed no edit, with its cause,
and whether the proposal was announced by tag, bound by tool, or the tool
refused or failed to bind it. Unavailable tokens or costs stay unavailable.

When `change finalize` printed `CHANGE_URL=<url>`, the end report leads with
that change page and what waits there for the owner, such as declarations to
approve, gaps to accept or findings to decide, then gives the proposal link.
Without a `CHANGE_URL`, the report gives the proposal link as before.
