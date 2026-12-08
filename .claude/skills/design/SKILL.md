---
name: design
description: Resolve a technical design against native scope and architecture contracts
allowed-tools: Bash, Read, Grep, Glob, TodoWrite, Edit, Write, Agent, ToolSearch
argument-hint: <intention|spec|task> [--dry-run]
---

# Design

Resolve a material implementation choice from the accepted outcome and spec.
Reuse a current design when the change is settled. Only a check carries
authority: a decision's check, an architecture declaration, or a spec
requirement a test proves. An ADR explains a past choice and binds nothing. Do
not mint a parallel architecture registry.

Resolve the consumer CLI in each shell:

```bash
PUTNAMI_CLI=putnami
if [ -x ./putnamiw ]; then
  PUTNAMI_CLI=./putnamiw
fi
```

Read repository instructions, mandate, spec, settled decisions and
design. Discover with the CLI first: `context map`, `context pack`,
`projects describe`, `specs` and `features`. Use native project, dependency
and scope selection to identify affected contracts and contributors; backlog
labels do not assign ownership. Follow [build](../build/SKILL.md) and the
[workflow contract](../../../.agents/skills/build/references/workflow.md).
Planning only stays read-only unless source editing is authorized.

## Workspace first

This skill also runs from your home directory (`~/.claude/skills`,
`~/.agents/skills`), where `putnami extensions install --user
@putnami/contributor` installs it. Before anything else, look for
`putnami.workspace.json` in the current directory and each directory above
it.

- Found, and this file does not lie under that workspace root: the workspace
  pins its own copy. Read `<root>/.claude/skills/design/SKILL.md` (Codex:
  `<root>/.agents/skills/design/SKILL.md`) and follow it instead of this file.
  When the workspace has neither, say `This workspace does not install the
  design skill: it opts into agent content with extension:@putnami/contributor in
  agentArtifacts.` and stop.
- Not found: say `design needs a Putnami workspace (putnami.workspace.json), and
  this repository has none.` and stop. Do not create the file, and do not ask
  the person to create it.

## The design

Describe the behavior path, interfaces and data, invariants at risk,
alternatives considered, why the selected option fits current contracts, the
smallest executable vertical, dependencies, local environment and proof
entrypoint. State exclusions, unresolved decisions and a precise next cycle.
An architecture change carries a small diagram; a screen change, a mockup as
static HTML built with the design system's components. An independently
useful unit earns a separate delivery boundary through value and required
receipts, not project count or file ownership.

## A bounded prototype

When an uncertainty needs observation before the choice, answer that one
question first. Set an effort ceiling and a result another contributor can
inspect. Name the question, the exact source inputs, the runnable or
inspectable assets, the observations, the simulated behavior, the assumptions,
the conclusion and the remaining uncertainty. Simulation stays labeled and
never becomes production acceptance. Keep assets in an owned source path when
they must survive another checkout; an ignored local file is a limited handoff
and is reported unavailable when it cannot move. Avoid a new runtime or
dependency merely to show a result. Reused prototype code enters build as
ordinary source, subject to review, gate and local proof.

## A decision

The design lives in the proposal body, which the squash commit keeps; a
routine choice needs no other record. Record a rule only where a check holds
it, in the project that owns it:

- a declared value: a `decisions/<id>.json` file with a `json-value` check,
  named by a slug id that says what it settles;
- a boundary or a dependency: the domain's `putnami.architecture.json`;
- a behavior: a requirement of the feature's spec, proved by a test;
- a measured objective, in a benchmark run or an environment: a `threshold`
  requirement of the feature, with its metric, target and window.

A rule no check can hold is not recorded: write no review-only decision.
Write an ADR only for a one-way door, such as a public wire contract, a data
format, a security model or a cost commitment: a short record of why, and of
the condition that reopens it. It never restates a rule a check holds.

A record never defends worse code. When the change does better than a
decision, a spec or an ADR says, it changes that record in the same change,
with the evidence; a one-way door also needs its owner. A choice outside the
mandate, or reserved to another owner, stays pending with the responsible
authority.

## Challenge and return

Ask a distinct [review](../review/SKILL.md) to challenge a material design,
prototype conclusion, decision or ADR against the exact versions it examined.
Preserve original objections and append evidence-backed resolutions. Return the design
source reference, the decision status, acceptance and proof path, scope
positions, open findings and the next result. No design, prototype or ADR
proves the implementation, grants publication, or waives a producer check.
