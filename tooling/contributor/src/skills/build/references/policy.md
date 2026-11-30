# Repository policy

Repository-specific conventions live in one block of the workspace
configuration, `options["@putnami/contributor"]` in `putnami.workspace.json`.
Every member is optional; an absent member takes the default below. The block
holds conventions, never credentials, host permissions or provider settings:
provider settings (a repository name, a state-to-label mapping) belong to the
provider's binding in `options.collaboration`.

Read it once per run from the workspace root:

```bash
jq '.options["@putnami/contributor"] // {}' putnami.workspace.json
```

| Member | Default | Used by | Meaning |
|---|---|---|---|
| `version` | `1` | all | Policy format. Another value stops the workflow with a clear message. |
| `tasks.source` | none | build | The task provider's source for an explicitly named task ID; otherwise pass the full `{source,id}` reference. |
| `proposals.source` | none | review | The proposal provider's source for an explicitly named proposal ID; otherwise pass its full reference. |
| `tasks.profileLabel` | none | build | Label pattern with `{profile}`: a named task carrying a matching label selects that workflow profile. |
| `tasks.claimAssignees` | `[]` | build | Assignees set for a named task claim when the mandate authorizes claim and the provider offers `assign`. |
| `states.claimed` | `in_progress` | build | Semantic state an explicitly authorized task claim moves to. |
| `states.delivered` | `in_progress` | change finalize | Semantic state a task moves to once its complete-outcome proposal is published. |
| `profiles` | `{"default": {"review": {"runs": "agent", "agent": "reviewer"}}}` | build | Workflow profiles, by name; see below. |
| `verification.language` | none | check, change finalize | `en` runs the English-only detector on everything a change publishes; absent, no language rule is enforced. |
| `verification.documentation` | `[]` | check | Documentation roots a user-facing change must update, besides each project's `doc/`. |
| `verification.ciGate.checks` | `[]` | build, change finalize | Names of the hosted checks that stand for the gate. Empty, build runs the gate locally before finalization. |
| `verification.ciGate.load` | `0.7` | build | Load ratio (one-minute load average divided by CPUs) above which build selects the hosted gate. |
| `verification.ciGate.timeoutMinutes` | `60` | change finalize | How long the command waits for the hosted checks before it stops; invoking it again keeps waiting. |
| `verification.ciGate.pollSeconds` | `30` | change finalize | Interval between two reads of the hosted checks. |
| `verification.ciGate.mergeQueue` | `[]` | change finalize | Base branches that merge through a merge queue: `--gate ci` toward one of them waits for no check on the head and takes the queue as its gate, so auto-merge can enter the proposal into it. |
| `publication.draft` | `false` | change finalize | Keep proposals as drafts at finalization. Every proposal opens as a draft (`--draft`) whatever this says. |
| `publication.autoMerge` | `false` | change finalize | `"squash"` or `false`. With `"squash"`, a ready publication asks the proposals provider to turn auto-merge on once its gate passed, whether the delivery is complete or partial: the repository's rules then merge it, or enter it into the merge queue. A partial delivery keeps its non-closing task reference and leaves the task's state alone. Never for a draft. A refusal is reported and leaves the proposal ready. |
| `publication.bodyMaxBytes` | none | change finalize | Largest proposal body the command publishes; the body becomes the squash commit message. Absent, only the contract's 65536 bytes apply. |
| `publication.taskReference` | none | change finalize | Line that links a complete outcome's proposal to its task, with `{url}` replaced by the task URL or `{id}` by the task reference id (for example a closing keyword the provider understands). `{id}` needs the proposals binding to be bound to the task's provider and to locate the same place as the tasks binding, on any code host; otherwise use `{url}`. The command adds it to the commit message and proposal body only for normal delivery; `--partial-delivery` uses a non-closing parent reference and skips the delivered transition. |
| `estimate` | the committed table | change estimate | Coefficients that size a change plan: `files` buckets, `endpointFiles`, `screenFiles` and `sizeMinutes`. Each member set replaces the default one whole. |
| `epic.sessions` | `3` | epic | Child sessions an epic plan's envelope runs at once, 1 to 20. |
| `epic.launch` | `local` | epic | Launch target of an epic's children: `local`, a local workspace the owner opens, or `cloud`, a cloud session whose branch the epic session publishes. |
| `integrations.contentBump` | none | content-bump | `{"lock", "command", "projects", "reference"}` of a pinned-content lock the `content-bump` workflow refreshes. Without it, that workflow reports that it is not configured. |

Stored `tasks.backlog`, `tasks.filters`, `tasks.rank` and `tasks.planLabels`
values do not cause `build` to select backlog work or create tasks. They may
remain in older workspace policy until its owner removes them; this extension
does not consume them.

## Workflow profiles

A workflow profile says where each stage of the loop runs. Its keys are the
loop stages, `talk` to `merge`, and `review`, the review within check. Each
value is an object:

| Member | Default | Meaning |
|---|---|---|
| `runs` | `main`, and `agent` for `review` | `main` runs the stage in the main session; `agent` runs it in a separate agent. Review always runs in a separate agent. |
| `agent` | `reviewer` for `review`, `fix-standard` for `code` | Worker profile of the separate agent. A code slice whose contract names a heavy risk goes to `fix-heavy`. |
| `model` | the worker's metadata | Host model the separate agent runs on. |
| `effort` | the worker's metadata | Host reasoning effort of the separate agent. |

A stage the profile does not name runs in the main session; `model` and
`effort` apply only to a separate agent, since a main session does not change
model mid-run. `--profile` selects a profile, then a task label matching
`tasks.profileLabel`, then `default`. A run names its profile in its reports.

```json
{
  "profiles": {
    "default": { "review": { "runs": "agent", "agent": "reviewer" } },
    "lighter-code": {
      "code": { "runs": "agent", "agent": "fix-standard", "model": "<host model>", "effort": "high" },
      "review": { "runs": "agent", "agent": "reviewer" }
    }
  }
}
```

## Worker profiles and models

A worker profile is a host-agnostic body (`.claude/agents/<name>.md`,
`.codex/agents/<name>.toml`) with host metadata. The profiles this extension
ships, `fix-standard`, `fix-heavy` and `reviewer`, carry a reference host
model in that metadata. A repository that needs other models names them in a
workflow profile, or ships its own worker profiles and names them there,
instead of editing the shipped files; a locally edited shipped file is kept
and reported by the next install, never overwritten. Host permissions, model
access and credentials stay with the workspace and the host.

## What the policy cannot do

It cannot grant authority: publication, merge and deployment still need the
current mandate and the repository's normal controls. `publication.autoMerge`
acts only inside a publication the mandate already authorized, and leaves the
merge to the repository's rules. It cannot change a
provider's behavior: a state that has no label on the provider side, or a
capability the provider lacks, is reported as the provider answers it.
