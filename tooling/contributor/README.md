# `@putnami/contributor`

The contributor workflows for agent hosts, shipped as one extension:
specify, design, build, verify, review independently, repair, and publish
under an authorized mandate. It replaces the separately declared
`@putnami/agent-workflows` and `@putnami/maintainer-workflows` artifacts, which
its manifest names in `agentContent.supersedes`, with one implementation that
each repository configures.

The manifest declares an `agentContent` contribution, which the CLI builds
and materializes for Claude Code (`.claude/skills`, `.claude/agents`) and Codex
(`.agents/skills`, `.codex/agents`) under the extension's own version. It also
declares a compiled runtime, `compiled/putnami-contributor`, which serves
`putnami change language`, `change verify`, `change finalize`,
`change estimate`, `epic plan`, `epic status`, `agent hook`, `agent attach`,
`agent stage`, `agent ask` and `agent reply`
([ADR 0004](doc/adr/0004-the-contributor-extension-ships-a-compiled-executable.md),
[ADR 0005](doc/adr/0005-the-contributor-executable-serves-the-change-noun.md),
[ADR 0006](doc/adr/0006-the-contributor-executable-serves-change-finalize.md)).
For a path declaration, the host builds the runtime from `cmd/` with the Go
release `putnami.lock.json` pins, the first time a command needs it.

## Use it

`putnami extensions install @putnami/contributor` declares the extension and
opts into its content in `putnami.workspace.json`. Declaring the extension
alone activates nothing:

```json
{
  "extensions": ["@putnami/contributor"],
  "agentArtifacts": ["extension:@putnami/contributor"]
}
```

This repository declares it by path (`/tooling/contributor`) and runs exactly
the content it distributes; `./putnamiw context generate` rebuilds the host
copies from `src/`. Bind the providers the workflows reach
([collaboration providers](../cli/doc/25-collaboration-providers.md)), and
state the repository's conventions in its [policy](doc/02-repository-policy.md).

## What it contains

| Skill | What it does | Invocation |
|---|---|---|
| `build` | Deliver an authorized outcome through the contribution loop, from talk to merge | implicit |
| `spec` | Define outcome and acceptance in native feature/spec sources | implicit |
| `design` | Resolve a material technical choice, with a bounded prototype or an ADR when it needs one | implicit |
| `review` | Independently challenge a material artifact or frozen candidate | implicit |
| `check` | Run the gate, applicable local proof, the documentation audit and the language rule | implicit |
| `context` | Answer what a change touches, from the workspace or, without one, from `putnami observe`, and why its CI failed, from `putnami cloud ci` | implicit |
| `epic` | Plan several issues in waves under one envelope and launch one `build` session per issue, without coding | explicit only |
| `content-bump` | Refresh a pinned-content lock the policy declares | explicit only |

### Without a workspace

`build`, `check`, `context`, `design` and `spec` also install in the user
scope, for a repository with no `putnami.workspace.json`:

```bash
putnami extensions install --user @putnami/contributor
putnami extensions install --user @putnami/observe
putnami extensions install --user @putnami/cloud
```

The first command writes those skills to `~/.claude/skills` and
`~/.agents/skills` (`agentContent.userScope`,
[CLI ADR 0085](../cli/doc/adr/0085-a-user-scope-install-writes-the-skills-its-extension-names.md)).
In such a repository, `context` answers what a change touches from
`putnami observe --output=json`, and `spec` writes the Spec Kit, OpenSpec,
Kiro or Gherkin spec the repository keeps, which `putnami observe` then reads.
`context` also answers why a CI failed from `putnami cloud ci`, for a person
signed in to Putnami Cloud: the same commands read Putnami CI, GitHub Actions
and GitLab CI.
`build`, `check` and `design` say in one line that they need a workspace, and
stop. Inside a workspace, each one follows the workspace's own copy of the
skill: Claude Code prefers a personal skill to a project skill of the same
name, so the user-scope copy defers.

The former `plan`, `execute`, `fix`, `code-review`, `adr`,
`prototype`, four `putnami-*` aliases and `fix-loop` entries are removed. This intentional breaking change
is documented in the [migration guide](doc/03-entry-point-migration.md).
`build` handles named tasks and coordinated units only within its mandate;
it does not select backlog work. It publishes its own proposal by default
([ADR 0003](doc/adr/0003-build-publishes-its-proposal-by-default.md)), and
`--local` keeps a run local. `--push-only` pushes the branch and opens no
proposal: a cloud child of an epic runs it, and the epic session publishes
its proposal
([ADR 0011](doc/adr/0011-the-epic-session-publishes-a-cloud-child.md)).
When the outcome changes a declaration, the first
checkpoint holds the declarations only
([ADR 0008](doc/adr/0008-build-pushes-its-intent-before-its-code.md)).

Workers: `fix-standard`, `fix-heavy` and `reviewer`, each one body for both
hosts with host metadata beside it. A workflow profile in the repository
policy says which stage each one runs; the default profile runs only review in
`reviewer`.

The portable helpers are commands, not scripts. `putnami change finalize`,
which this extension's executable serves, publishes a draft or a verified
ready proposal, reads it back, and applies the named task's delivered
transition. A partial delivery uses `--partial-delivery` to keep a non-closing
parent reference and skip that transition. It consumes current producer proof
and never runs or retries a local gate; `--gate ci` explicitly selects hosted
checks ([Publish a proposal](doc/06-change-finalize.md)).
`putnami change language text|files|commits|tasks`, which this
extension's executable serves, enforces the configured language rule. A file
given to `text` resolves against the directory you typed the command in;
the pathspecs of `files` are relative to the workspace root. The
core's `putnami doctor --machine` reports load for hosted-gate admission, and
`putnami tree fingerprint` supplies tree identity.
Host session limits remain the host runtime's responsibility.
The active audit integration retains `check/scripts/english-only.sh` as a
thin relay to the native language command; it carries no separate evaluator.

`putnami change estimate` reads a change plan, `.putnami/<issue>/plan.json`
by default, checks it against the plan format, and sizes it S, M or L with a
token and a duration range ([Estimate a change plan](doc/07-change-estimate.md)).
`putnami epic plan` checks an epic plan, `.putnami/<epic>/epic.json`, sizes
each issue and orders the issues in waves; `putnami epic status` reads each
issue's task, proposal and sessions and names the issues that may launch now
([Run an epic](doc/08-epic.md),
[ADR 0010](doc/adr/0010-an-epic-session-runs-issues-in-waves.md)).
`putnami change screenshots` captures the pages a change touches in a web
project, before and after, desktop and mobile, light and dark, and
`putnami change finalize` asks for them on a ready web change, and sends
them to the proposals provider when it stores screenshots
([Capture the screens of a change](doc/09-change-screenshots.md),
[ADR 0014](doc/adr/0014-screenshots-are-the-proof-of-a-web-change.md),
[ADR 0015](doc/adr/0015-finalize-uploads-its-screenshots-through-the-proposals-contract.md)).

The build skill's dossier and workflow checker is `putnami change verify`,
which this extension's executable serves. Its standalone `--workflow` validates a local progress
projection. An optional workflow ref on the v2 dossier adds native
requirement/producer completeness to the existing ready check. Only the
dossier can compute `Putnami verified` for the declared local scope.

## Agent sessions

The manifest declares host hooks for Claude Code and Codex
([ADR 0007](doc/adr/0007-the-contributor-declares-agent-session-hooks.md)).
The core writes them into `.claude/settings.json` and `.codex/hooks.json`, and
into the user's own `~/.claude/settings.json` and `~/.codex/hooks.json`, when
the workspace opts into this extension's content and binds the `missions`
contract ([CLI ADR 0098](../cli/doc/adr/0098-host-hooks-reach-every-session.md)).
Each hook runs `putnami host-hook agent hook`: the relay serves the event from
the workspace of its `cwd`, in a repository where you ran Putnami,
and the executable serves `agent hook`. When both
files run the same event, the first hook claims it and the second does
nothing ([ADR 0016](doc/adr/0016-an-event-two-hook-sources-send-is-handled-once.md));
a request takes no claim, since recording it twice changes nothing:

- At session start, the agent receives its mission sheet and the owner's
  waiting messages.
- A plan change is kept locally, and syncs during the turn when the last
  sync is at least a minute old, or the provider's pace when it is longer
  ([ADR 0018](doc/adr/0018-a-plan-change-syncs-within-the-turn.md)). An
  asked decision and a recorded reply, which `putnami agent ask` and
  `putnami agent reply` record, are kept locally.
- At the end of a turn, one sync publishes the state, the plan, the delivered
  messages, the decisions and the `[ack <id>] <reply>` lines of the last
  message. A waiting message continues the turn once.
- A message counts as delivered once the hook wrote it. A hook the host
  stops before that leaves the message for the next hook.
- Claude Code waits up to 10 minutes after a turn for the owner's next
  message; Codex waits up to 180 seconds for the answer to a decision the
  session asked.
- When a Claude Code session ends, one sync publishes the `ended` state.
- Every sync carries the session's token usage, counted from the host's
  transcript: for Claude Code, the session and its subagents; for Codex, the
  session's own thread.
- A Claude Code session that has a web address sends it as `sessionUrl`, so
  the mission can link to the conversation: `https://claude.ai/code/<id>`,
  from `CLAUDE_CODE_REMOTE_SESSION_ID` in a cloud session, where a `cse_`
  prefix becomes `session_`, else from `CLAUDE_CODE_BRIDGE_SESSION_ID` while
  Remote Control is connected. A sync sends it when it changes, and an empty
  one once when it is gone, as when Remote Control disconnects
  ([collaboration ADR 0012](../../protocols/collaboration/doc/adr/0012-a-sync-carries-the-sessions-web-address.md)).
  A Codex session sends none.
- A Claude Code session sends the person's last request as `lastPrompt`, so
  the mission shows the question next to the agent's last message. A hook at
  `UserPromptSubmit`, which Claude Code runs in the background, keeps the
  request, cut at 4096 characters, in place of the one before; the next sync
  sends it once, and again to a mission the session moves to. An empty request sends nothing, and a message the hook
  delivered is not taken for the person's request
  ([collaboration ADR 0013](../../protocols/collaboration/doc/adr/0013-a-sync-carries-the-persons-last-request.md)).
  The CLI sends it only to a missions provider that declares the member, as
  `@putnami/cloud` does. A Codex session sends none.

A session reports to `branch:<branch>` until `putnami agent attach --issue <n>`
makes `issue-<n>` the mission of the checkout's branch. Each Stop and each
`agent stage` reads the checkout's branch again, so a session that started on
a detached HEAD and then checked out a branch reports to that branch's mission
from its next sync; a detached HEAD read after a branch, such as during a
rebase, keeps that branch unless an issue is declared for the detached HEAD.
A session that reports to no mission, such as one on a
detached HEAD without a declared issue or one whose origin names no
repository, says why in `hook.log` once, until the reason changes, so
`putnami doctor` shows it as the last hook line, and `agent stage` prints the
same reason.
`putnami agent stage <talk|declare|show|code|check|prove|validate|merge>`
records the loop stage of the current session and syncs it when the session
reports to a mission; every later sync carries it. It also keeps the stages
the session entered, with when, which `change finalize --gate ci` writes in
its delivery record
([ADR 0019](doc/adr/0019-the-hosted-gate-writes-its-delivery-record.md)). Once it read the
transcript, it also prints the tokens the session spent so far. When it
finds no session, it exits 1 and says why: the workspace binds no
`missions` provider or does not opt into this extension's agent content, so it
has no session hooks, headless or not; the host file holds no hook yet; or the
host did not run the hooks for the session it names.
`putnami agent ask --input <file|->` asks the owner a decision through
`missions.ask` for the session's mission, and the next sync binds the decision
to the session; the input is a `missions.ask` document without its `mission`.
`putnami agent reply --message <id> --reply <text>` records a reply through
`missions.reply`, and the session's next Stop then sends no `[ack <id>]` line
for that message. A hook never fails a turn: a failure leaves one line in
`hook.log` under `<Putnami home>/contributor/sessions`, which names the
workspace root, and `putnami doctor` reports the workspace's last one from
the last day. The session counts the syncs that failed since the last one
that succeeded, with the last reason, and the next sync that succeeds
carries them as `missedSyncs`, so a missions provider that declares the
member shows on the mission how many updates it missed and why. When the
SessionStart sync fails, the sheet quotes the cause the provider gave and the
action that fixes it: `putnami cloud login` for a sign-in refusal, a later
sync for a timeout, else the missions binding and `putnami doctor`. After 3
syncs in a row fail in a workspace that binds missions, the next SessionStart
or Stop says so once in the session's context, so the agent can tell the
person; with nothing else to say, that Stop continues the turn once. When the
missions provider refuses the SessionStart sync for want of a signed-in
session, the hook also shows the user one line, as the host's system message:
reporting is off, run `putnami cloud login`. A checkout that binds a retired
extension, such as `@putnami/intelligence`, is told so at every SessionStart,
in the context and as the system message, with its successor in place of the
sign-in advice.

Codex needs three things from the workspace before these hooks report a
session:

- Trust. Codex runs project hooks only in a trusted project, after you
  review them with `/hooks`.
- The plan tool. Since Codex 0.152, `update_plan` is off by default, and
  without it no Codex plan reaches the mission. Turn it on in
  `.codex/config.toml`:

  ```toml
  [tools.update_plan]
  enabled = true
  ```

- The hooks in a file Codex reads. In a linked git worktree, Codex 0.165
  reads project hooks from the main checkout's `.codex/hooks.json`, not the
  worktree's, and the Claude desktop app does the same with
  `.claude/settings.json`. `putnami install` also writes the hooks into the
  user's own files, which every session reads; `putnami doctor` reports a
  host whose user file lacks them.

## What it deliberately excludes

- Backend calls, tracker labels, hosted addresses and memory storage layouts:
  providers own them, and the content policy in `putnami.json` fails the build
  on them.
- Host permissions, credentials and model access: `.claude/settings.json`,
  `.codex/config.toml` and the host's own configuration stay with the
  workspace. The only exception is the hooks this extension declares, which
  the core writes and removes.
- The `audit` skill and its workers, which stay hand-authored until their owner
  ships them as a contribution of their own.

## Documentation

- [Contributor journey](doc/01-contributor-journey.md)
- [Repository policy](doc/02-repository-policy.md), with this repository's
  configuration as a reference
- [Entry-point migration and evidence limits](doc/03-entry-point-migration.md)
- [Workflow records and handoffs](doc/04-workflow-contract.md)
- [Publish a proposal](doc/06-change-finalize.md)
- [Estimate a change plan](doc/07-change-estimate.md)
- [Run an epic](doc/08-epic.md)
- [Capture the screens of a change](doc/09-change-screenshots.md)
- [ADR 0001](doc/adr/0001-one-contributor-extension.md)
- [ADR 0002](doc/adr/0002-build-and-versioned-workflow-record.md)
- [ADR 0004](doc/adr/0004-the-contributor-extension-ships-a-compiled-executable.md)
- [ADR 0006](doc/adr/0006-the-contributor-executable-serves-change-finalize.md)
- [ADR 0007](doc/adr/0007-the-contributor-declares-agent-session-hooks.md)
- [ADR 0008](doc/adr/0008-build-pushes-its-intent-before-its-code.md)
- [ADR 0009](doc/adr/0009-one-contribution-loop-from-talk-to-merge.md)
- [ADR 0010](doc/adr/0010-an-epic-session-runs-issues-in-waves.md)
- [ADR 0011](doc/adr/0011-the-epic-session-publishes-a-cloud-child.md)
- [ADR 0012](doc/adr/0012-an-authorized-ready-publication-can-turn-auto-merge-on.md)
- [ADR 0013](doc/adr/0013-a-merge-queue-can-stand-for-the-hosted-gate.md)
- [ADR 0014](doc/adr/0014-screenshots-are-the-proof-of-a-web-change.md)
- [ADR 0015](doc/adr/0015-finalize-uploads-its-screenshots-through-the-proposals-contract.md)

## Publication

From this release on, the contributor needs a CLI at contract 17 or later,
for its host hooks. An older CLI refuses the whole extension. A workspace
moves its CLI and contributor pins together.

No built-in starter declares this extension: `putnami init` installs nothing of
it. A workspace asks for it with
`putnami extensions install @putnami/contributor`, which declares it in
`extensions`, opts into it with `extension:@putnami/contributor` in
`agentArtifacts` and installs its content. The
extension is published with the framework release set (`preview`), packaged by
`@putnami/go` into one archive per platform that carries the content and the
executable. It reaches `canary` first,
and `stable` and `latest` at the next promotion. Until the channel a workspace
resolves serves it, `putnami extensions install @putnami/contributor` and
`putnami install` fail, declared or not; the
[compatibility window](doc/03-entry-point-migration.md#publication-and-compatibility-window)
states what works before publication and which CLI reads the content. The two
superseded artifacts are deleted, and no CLI from this release on installs them
([CLI ADR 0047](../cli/doc/adr/0047-extension-owned-agent-content.md)).

Hosted finalization naming a parent without `--workflow-file` writes its own
delivery record: the stages the session recorded, and the final gate and the
merge owed to the hosted checks, the merge queue or auto-merge, never passed.
A complete delivery keeps its closing task reference and closes the task at
merge. With `--workflow-file`, it needs native completion eligibility before
publication, except a partial delivery. A change
whose files no project owns, such as a root-only change, scopes its workflow
unit to the workspace root, `{id: "/", manifest}` of `putnami.workspace.json`.
A partial delivery whose workflow has no unit with passing native checks still publishes,
with no ready unit and no receipt: the hosted checks never stand for native
proof. A ready receipt records exact
required checks and the immutable original workflow; later units and decisions
stay incomplete until supported. Keep prior workflow files when appending a
ready revision so native receipt replay can validate their original inputs.
