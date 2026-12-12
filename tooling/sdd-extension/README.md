# @putnami/sdd

Specification-driven development — features, specs, architecture and contracts —
as a standalone Putnami extension.

**Status: extracted.** This project owns the whole SDD surface: the four
engines, the two validation jobs the DAG and CI run, the four interactive
and command groups. The CLI has no copy —
`putnami features|specs|architecture|contracts` do not exist in a workspace that
does not declare this extension.

Support status: **experimental** — no compatibility promise yet. See
[`putnami.support.json`](../../putnami.support.json).

## Documentation

| Page | What it covers |
|---|---|
| [doc/01-getting-started.md](doc/01-getting-started.md) | Declaring the extension, per-project activation, first run |
| [doc/02-validation-jobs.md](doc/02-validation-jobs.md) | `validate` and `validate-workspace`, the caching policy, the wire |
| [doc/03-commands.md](doc/03-commands.md) | The sixteen interactive subcommands |
| [doc/05-parity.md](doc/05-parity.md) | How parity with the replaced surface is proven |

Why SDD is a standalone extension is in
[ADR sdd-as-a-standalone-extension](../cli/doc/adr/sdd-as-a-standalone-extension.md).
This README stays the implementer's map of the tree; the pages above are the
user's.

## Why it is an extension

SDD is an optional part of the Putnami DX, and it was compiled into the CLI. As
an extension it costs nothing in a workspace that does not use it, its
validation joins the job DAG the standard way — manifest-declared tasks, no
planner special case — and its semantics stay where they belong, in
`protocols/architecture` and `protocols/spec`.

## Layout

| Path | What it is |
|------|------------|
| `putnami.extension.json` | The manifest. Authored by the extension SDK's builder and pinned by `manifest_contract_test.go`. |
| `cmd/putnami-sdd/` | The single executable every task and subcommand runs. `main.go` answers the runtime handshake, then routes: one leading argument is a job, two are a command path. |
| `bin/prepare` | Builds the executable into the prepared-runtime directory the CLI hands it. |
| `manifest_contract_test.go` | The manifest's conformance harness: the protocol's own validation, plus the one-author rule. |
| `internal/sdd/` | The four SDD engines: what a features, specs, architecture or contracts run DECIDES. Copied from `tooling/cli/internal/commands/sdd`, minus its command and rendering layer. |
| `internal/features/` | The feature and spec engine: discovery, aggregation, evidence freshness, snapshot deltas. Copied from `tooling/cli/internal/features`; only its imports differ. |
| `internal/gitread/` | Immutable Git history reads over the `git` binary, for the revision reader, for source bindings, and for the commit messages the breaking-marker step reads. Copied from `tooling/cli/internal/git`, narrowed to what the engine calls. |
| `internal/wsview/` | The extension's read-only view of workspace membership, and the adapter that builds it from the job context. |
| `cmd/putnami-sdd/validate.go` | The job bodies `validate` and `validate-workspace` run. Each builds the view its wire context entitles it to, calls ONE engine builder, and publishes the diagnostics. |
| `cmd/putnami-sdd/interactive.go` | The sixteen interactive subcommands: argument arity, selection refusals, output-mode resolution, and the result envelope. |
| `cmd/putnami-sdd/render_*.go`, `labels.go` | The human rendering, ported verbatim from the CLI's command layer. |
| `manifest_groups_test.go` | The four command groups, authored — and the assertions that hold the manifest to the inventory table. |
| `doc/` | The user-facing pages listed above. |

"Copied from" above is provenance, not a live twin: the CLI paths it names were
deleted with the vertical, and this package is now the only implementation. The
one exception is `internal/gitread`, which core still has a narrower version of
for its own callers — `ResolveCommit`, `HeadSHA`, `ResolveBaselineDetailed` and
`ProjectSourceBindingMeasured`. Those four must stay byte-compatible with the
copies here, because a source binding computed on one side is compared with one
recorded on the other. The record one worktree path contributes to a source
binding is shared instead of copied: both sides read it through the extension
SDK's `sourcebinding` package.
| `putnami.features.json`, `specs/` | This extension's own authored feature and its spec — it validates itself, through the same jobs it contributes. |

## Engine, not command

`internal/sdd` stops at `Build<Something>Result`: it returns the report a run
produced and the classified error the run failed with, and it never writes a
byte to stdout. Argument parsing, positional arity, human output and the
ResultV2 envelope live in `cmd/putnami-sdd`.

The split is why the CLI and the DAG jobs cannot answer differently — they call
one builder — and it is also why the engines take a workspace value rather than
a path: an extension has no loader, so membership arrives on the wire and is
passed in.

## The interactive surface

Four groups, sixteen subcommands, all `interactive: true`:

| Group | Subcommands | Positionals | Selection flags |
|---|---|---|---|
| `features` | `list` `validate` `snapshot` `inspect` `diff` | `[query]`, none, none, `<feature-id>`, `<base> <head>` | honored, honored, honored, **refused**, **refused** |
| `specs` | `list` `validate` `verify` `baseline` `inspect` `init` | none, none, none, none, `<feature-id>`, `<feature-id>` | honored, honored, honored, **refused**, **refused**, **refused** |
| `architecture` | `validate` `snapshot` `inspect` | none, none, `<domain-id>` | global `--baseline` |
| `contracts` | `generate` `check` | none (`--project <selector>`) | `--projects` |

`interactive` is the one deliberate scheduler bypass, and every one of
the sixteen needs it: the CLI spawns the process with the terminal's own stdout
and parses nothing, so what the binary writes IS the command's output. A
subcommand that lost the flag would be planned instead, the live renderer would
own stdout, and the result envelope would be swallowed as job chatter — silently.

Three things about that path are easy to get wrong, and all three are pinned by
tests:

- **The output mode is a param, not a flag.** `--output` is a reserved global a
  manifest may not declare and the CLI consumes before dispatch, so the resolved
  mode arrives as `params["output"]`.
- **Selection arrives resolved.** The CLI resolves `--projects/--impacted/…`
  against the workspace it loaded and publishes the answer as `selection`.
  Nothing here re-resolves it. Three raw flags cannot be read back out of a
  resolved answer — `--projects`' original spelling, `--all`, and a standalone
  `--baseline` — and the CLI forwards exactly those three as params.
- **Error texts are contract.** Positional-arity messages and the
  selection refusal are verbatim from the handlers they replace; a paraphrase
  breaks a script that matched on them.

### Parity, measured

The extraction's acceptance is that `@putnami/sdd` writes the bytes the built-in
command wrote. While core still had its implementation it was measured against a
LIVE ORACLE: `tooling/cli/internal/cli/sdd_extraction_parity_test.go` ran every
subcommand twice over one fixture workspace — once through
`App.runStructuredCommand`, once through the real interactive extension path
with a freshly compiled binary — and compared stdout, stderr and the exit code.
Byte for byte, with no normalization.

Removing core removes the oracle, so those answers were RECORDED from core
first, at the parent of the removal commit: 74 fixtures under
`tooling/cli/internal/cli/testdata/sdd-parity`, with no `-update` flag, because
the only implementation that could rewrite them is the one under test. Full
account in [doc/05-parity.md](doc/05-parity.md).

One adaptation was needed to reach byte parity, and it is not cosmetic. A
built-in structured command's payload is CAPTURED as JSON and decoded into
`map[string]any` before the CLI re-encodes it, so its keys come out
alphabetical; a Go struct encodes in declaration order. `capturedPayload`
reproduces that round trip for a SUCCESS envelope. A FAILURE envelope must not
be round-tripped — core passes the attached value straight through — and the
asymmetry is core's, not a choice made here.

### What parity does not cover

Three differences are the CLI's, not this extension's, and cannot be reproduced
from inside a subprocess the CLI never reaches:

- `putnami features nonexistent` is answered by the CLI's extension dispatcher
  before this binary runs, so the message is its ("unknown subcommand", with the
  subcommands listed alphabetically) and the exit code is 1 rather than the
  built-in's 2.
- `putnami features` with no subcommand prints the group's subcommand listing
  instead of the built-in's "unknown subcommand" error.
- An undeclared flag is a usage error with exit code 2 for both, and the message
  is the dispatcher's (`` flag --x is not declared by `features inspect` ``)
  rather than the built-in's.

One more is narrower: a selection-rejecting subcommand given an INVALID selector
(`putnami features inspect X --projects nope`) now reports the selector's own
failure, because the CLI resolves the selection before dispatch. A valid
selector still gets the verbatim refusal.

## The manifest has one author

The committed `putnami.extension.json` must be exactly the document
`authoredManifest` in `manifest_contract_test.go` produces through
`go.putnami.dev/sdk/extension/manifest`. Edit the Go authoring code and the
JSON together; the test compares both in the protocol's canonical form and
fails on any difference.

Two members are set outside the builder, and the test says so where it does it:
`runtime` (the SDK builder has no method for the runtime lifecycle primitive
yet) and `cliContract`.

## The runtime is prepared, not shipped

`runtime.prepare` runs `bin/prepare`, which compiles `./cmd/putnami-sdd` into
`compiled/putnami-sdd` under the directory the CLI passes as `--output`. Two
details of that script are load-bearing:

- It builds to `compiled/putnami-sdd.tmp.$$` and `mv`s the result into place.
  Overwriting a running binary in place fails with `ETXTBSY` on macOS; `rename(2)`
  is atomic and does not. Do not simplify it to a direct `go build -o`.
- It runs with `GOWORK=off` and a scrubbed environment, so the artifact depends
  on this module's own `go.mod` and nothing ambient.

The prepare declaration lists `bin/prepare` among its own `inputs`. The artifact
digest is taken over that list, so without it an edit to the build script would
leave the previously built binary in place.

## Running it by hand

```bash
# The identity handshake core uses after preparing the runtime.
go run ./cmd/putnami-sdd __putnami runtime-info

# What the extension sees on the job-context wire, through the CLI.
putnami sdd-selfcheck
```

`sdd-selfcheck` is an internal command. It reports the extension identity, the
job-context protocol version and the resolved `selection` block — the member
every later SDD verdict depends on, because a validator told it ran over three
projects cannot otherwise tell a deliberate `--projects` narrowing from a
whole-workspace run of a three-project tree.

## External specs

A manifest version 3 entry can name a spec another tool wrote:
`"spec": {"format": "openspec", "path": "openspec/specs/invoice-export"}`. List
the format in `options.sdd.specFormats`, in the project or the workspace. The
default is empty, and a project's list replaces the workspace's.

- A format the project did not opt into fails `specs validate` in every mode.
- A format with no shipped reader fails and says so.
- A feature with a native and an external spec fails `specs validate`.
- In `enforce`, a positional requirement such as `FR-001` needs an anchor on the
  line above it: `<!-- putnami:id <segment-id> -->`, or the tag
  `@putnami-id:<segment-id>` in a Gherkin file.
- A `speckit` reference names a feature directory, such as
  `specs/001-invoice-export`, or its `spec.md`. The reader takes `SC-xxx` items
  as outcomes, `Out of Scope` items as non-goals and `FR-xxx` items as
  requirements. It does not use `plan.md`, `tasks.md`, `research.md`,
  `data-model.md` or `contracts/`.
- A Spec Kit user story belongs to no requirement, so its scenarios are compared
  with every check the feature's requirements declare. An anchor above a
  scenario names its check. A mismatch is a warning.
- A `[NEEDS CLARIFICATION]` marker is a warning, and an error in `enforce`.
- A `kiro` reference names a spec directory, such as
  `.kiro/specs/invoice-export`, or its `requirements.md`. Each Introduction
  paragraph becomes an outcome, and each acceptance criterion becomes one
  requirement. The reader does not use a user story, `design.md`, `tasks.md` or
  `.kiro/steering/`.
- A Kiro criterion takes the anchor above it, else an ID from its position, such
  as `requirement-2-3`. In `enforce`, each criterion needs its own anchor.
- A criterion in no EARS form stays a requirement, with a warning at its line.
  EARS is a sentence template such as `WHEN <trigger> THE <system> SHALL
  <response>`.
- A localized Kiro file fails with an error at line 1: the reader recognizes
  only the English `Introduction` and `Requirement N` headings.
- A `gherkin` reference names a `.feature` file, or a directory whose `.feature`
  files it reads in path order. Each paragraph of a `Feature:` description
  becomes an outcome, else the Feature name. Each `Rule:` becomes a
  requirement. So does a Feature with no rule, or with scenarios outside its
  rules. Steps, `Background:` and `Examples:` project nothing.
- A Gherkin scenario belongs to its Rule, else its Feature, and is compared with
  that requirement's declared checks. Its check is its `@putnami-check:<id>`
  tag, else its normalized name. The ID of a Rule, or of a Feature that is a
  requirement, is its `@putnami-id:<id>` tag, else its normalized name. A tag
  may share its line with other tags.
- A `# language:` header reads the file in that language, such as
  `# language: fr`.

## The validation jobs

Two commands, because their SUBJECTS differ and one command carries one
activation:

| Command | Scope | Steps | Cached? |
|---|---|---|---|
| `validate` | one project, activated by `putnami.features.json`, `features/*.json`, `specs/*.json`, `decisions.json` or `decisions/*.json` | `specs-validate`, `project-decisions-validate` | yes: specs on their documents, the project's decisions on what the `decisions:project` selector lists |
| `validate-workspace` | the workspace, once | `architecture-validate`, `specs-ratchet-validate`, `decisions-validate`, `recipes-validate`, `codeowners-sync`, `docs-links-validate`, `breaking-marker-validate`, `agent-attribution-validate`, `feature-coverage-validate`, `feature-coverage-ratchet-validate`, `verdict-policy-validate`, `features-validate` | yes: architecture, ratchet and verdict policies on their documents, verdict policies also on the listing of the candidate cut; decisions and recipes on what the `decisions:workspace` and `recipes:workspace` selectors list; CODEOWNERS, docs links, feature coverage and features on the Git candidate cut. The agent attribution is keyed on the squash message and `putnami.workspace.json`. Every cached step but features declares `extensionPins: none`: it keys `putnami.workspace.json` and `putnami.lock.json` without the extension pins, so moving a pin replays it. The breaking marker and the feature-coverage ratchet are keyed on the change history since the impacted baseline, the marker also on the squash message |

Both are in the canonical gate:

```bash
putnami lint,test,build,validate --impacted --enforce-coverage
```

The automatic architecture step resolves only the committed workspace
`options.sdd.verification.architecture`: `enforce` blocks on coherent findings,
`report` preserves the typed report and emits its findings as warnings without
blocking, and `off` skips evaluation while reporting mode and provenance.
Structural/config/provider-view errors remain blocking. This repository pins
`enforce`; the shared default for a workspace with no policy is `report`.

A project is validated only when it **declares this extension**. Activation is
two conditions — the command's `activationFiles` must match, and the project's
`extensions` array must name the provider — and the second is the workspace's
opt-in, which is what lets an unused workspace pay nothing. It is also the one
silent way to escape the gate, so `workspace_adoption_test.go` asserts that
every project in THIS repository which authors a feature manifest or a spec
declares `/tooling/sdd-extension`.

### What each task's key reads

A task may be cacheable only when its declared inputs COVER what it reads.

- `specs-validate` REPORTS ON one project and READS the workspace's authored
  identities, because a spec is keyed by a feature id and "one spec per feature"
  is a workspace-wide guarantee. The key follows the read set, not the
  ownership: two project ports name what the task reports on, and a workspace
  port (`**/putnami.features.json`, `**/features/*.json`, `**/specs/*.json`) names the identity tier
  it resolves against. A key that stopped at the project would let a sibling's
  manifest change this verdict silently. Two more workspace ports name the
  external specs it reads and the support catalog, `putnami.support.json`, its
  completeness assessment reads.
- `architecture-validate` reads the workspace's ARC declarations, capability
  evidence, debt artifacts, and `putnami.workspace.json` for its adoption
  policy. The workspace file is a declared cache input, so a mode change cannot
  restore a verdict keyed under another policy.
- `specs-ratchet-validate` keys on the manifests, specs, options and every
  committed `specs.baseline.json` — both sides of its shrink-only comparison
  are committed files its patterns name.
- `verdict-policy-validate` keys on every `putnami.verdict-policy.json`, with
  patterns that spell out the file name, and on `putnami.workspace.json` and
  every `putnami.json`, which place the root, the scopes and the projects, and
  on the listing of the candidate cut it reads from its job context. See
  [the validation jobs](doc/02-validation-jobs.md#verdict-policy-validate--cached-on-the-policy-and-layout-files).
- `decisions-validate` and `project-decisions-validate` read the files the
  globs a repository authors in its decisions name. Each is keyed on what its
  input selector, `decisions:workspace` or `decisions:project`, lists: the
  registries and every file a glob matches on the disk, beside the listing of
  the Git candidate cut, which decides the candidates among them. An edit
  to a file no glob names replays the verdict. See
  [the validation jobs](doc/02-validation-jobs.md#decisions-validate-and-project-decisions-validate--cached-on-what-their-globs-name).
- `recipes-validate` reads the files the recipe indexes name. It is keyed on
  what the `recipes:workspace` selector lists, the indexes, the files their
  recipes show inline and, when a recipe names an `AI.md` under
  `node_modules/`, the `package.json` files outside `node_modules`, `vendor`
  and dot directories that may publish it, beside the
  listing of the Git candidate cut and the workspace membership. An edit to a
  file no index names replays the verdict. See
  [the validation jobs](doc/02-validation-jobs.md#recipes-validate--cached-on-what-its-indexes-name).
- `docs-links-validate`, `feature-coverage-validate` and `codeowners-sync`
  read the Git candidate cut and are keyed on what they read, beside the
  listing of the cut: the documents and the files their anchors name, which
  the `docs:workspace` selector lists; every feature manifest and spec, with
  the external specs the manifests name, which the `specs:workspace` selector
  lists, and the workspace membership with each project's configuration,
  where `feature-coverage-validate` reads each `featureAuthority`; and every
  `putnami.json`, `specs.baseline.json` and `CODEOWNERS`, which
  `codeowners-sync`'s `git:` patterns name. An edit to a README or a source
  file a step does not read replays its verdict. See
  [the validation jobs](doc/02-validation-jobs.md#docs-links-validate-feature-coverage-validate-and-codeowners-sync--cached-on-what-they-read).
- `features-validate` runs once, as a step of `validate-workspace`, and
  validates every project `validate` activates on, each as its own task did
  before. It reads the same Git candidate cut: the feature manifests and
  evidence at every root, the capability manifests evidence reaches, and every
  file a source binding hashes. A binding records each bound file's bytes or
  link text and its executable bit, and the `git:` key holds the bit too. A
  submodule or an unmerged path produces no key, so the
  task then runs uncached rather than replay a verdict about another commit.
  Every project is read at the tree base version `0.0.0`, the version the CLI
  gives a task the cache can serve, and nothing it
  writes names a commit or a baseline ref. Two runs on one tree share one
  entry, whatever the commit, the ref or the checkout. The key on the whole cut
  is an interim, until an evidence collector keys
  each check on the files it reads. The task states each finding as an
  evidence fragment in `putnami-evidence.jsonl`, located at the file it names,
  and succeeds whatever they say: the CLI fails a run on the error findings of
  the projects it selected, and prints their warnings. It declares
  `selection: none`, so the CLI keys it on no selected project and one entry
  serves every selection. Across runs it evaluates again only the projects
  whose reads moved, from a memo under the job's `cacheRoot` that never
  changes what it writes.
- `breaking-marker-validate` is cached under a key that holds the proposed
  squash message in `PUTNAMI_PROPOSAL_MESSAGE` and the commits since the run's
  impacted baseline, which the CLI reads once per run and hands the step. A
  new commit, another baseline or another message runs it again. See
  [the validation jobs](doc/02-validation-jobs.md#breaking-marker-validate--keyed-by-the-message-and-the-history).
- `agent-attribution-validate` is cached under a key that holds the proposed
  squash message and the workspace option it reads. It reads the message in
  `PUTNAMI_PROPOSAL_MESSAGE` when `options.sdd.agentAttribution` is
  `"forbid"`; its `env` input hashes the message into the key, and its
  `workspaceConfig` input holds `putnami.workspace.json`. A changed message or
  option runs the step again. See
  [the validation jobs](doc/02-validation-jobs.md#agent-attribution-validate--keyed-by-the-message-and-the-option).
- `feature-coverage-ratchet-validate` is cached under a key that holds the
  change history since the run's impacted baseline, with the feature-coverage
  and requirement-evidence debt lists at the merge base, and
  `putnami.workspace.json`, which holds the current lists. See
  [the validation jobs](doc/02-validation-jobs.md#feature-coverage-ratchet-validate--keyed-by-the-history-and-the-lists).

### The decision gate

A project's `validate` proves its own decision registry, in the
`project-decisions-validate` step, and `validate-workspace` proves the one at
the workspace root, for decisions every project follows, in the
`decisions-validate` step. A registry is a `decisions/` directory with one
`<id>.json` file per decision, or one `decisions.json`; a scope that holds both
fails. A project registry's globs and `adr` link are relative to its directory,
so it judges only its own files, and `--projects` and `--impacted` select its
step like any other. `decisions-validate` also reads every project registry for
what belongs to no single project: ids are unique across all registries,
ignoring case, every `adr` link resolves, and the project of each registry runs
`@putnami/sdd`, since no other task would prove it.

Each entry states a settled value with a stable id, the date it was settled and
who settled it, and carries either a `json-value` check or the `reviewOnly`
mark. A violation fails naming the decision — id, statement, settled date and
registry — so the way out is to change the decision, not the code:

```
decision scale-to-zero "serverless workloads scale to zero when idle" is violated by app/infra/requirements.json: scaling.minInstances = 1
Settled 2026-09-03 by fdumay. To change it, change the decision in decisions/scale-to-zero.json, not the code.
```

A decision binds through its check. A `reviewOnly` decision passes with one
`sdd.review_only_decision` warning that names the ways out: a `json-value`
check (`validate` proves a declared value), an architecture declaration
(`validate` proves a boundary), a spec requirement a test proves (the
project's tests prove a behavior), a `threshold` requirement (a benchmark run
or an environment's telemetry proves a measured objective), or deletion. A
later minor refuses the mark.

An absent registry is adoption, never a failure; an unusable one fails closed
rather than enforcing the entries that happened to parse. There is **no
verification-mode knob**: `architecture` has one because a workspace adopts a
graph gradually, while a decision a repository wrote down and dated is either
held or re-decided. The wire and the check semantics live in
`protocols/features`.

### The recipe gate

`recipes-validate` reads every committed `typescript/samples/recipes.json`,
`go/samples/recipes.json` and `python/samples/recipes.json`. Each recipe maps
one intention to the sample that demonstrates it, the framework primitives it
uses, the hand-rolled shapes it replaces, and the version it was recorded at.
A recipe whose `sample` is not a directory in this worktree fails with
`sdd.recipe_sample_missing`, naming the sample; a second recipe for one
intention, an unknown member, or a field that is empty or longer than one line
fails with `sdd.invalid_recipe_index`. A recipe may also list `files`, shown
inline from its sample, and `references`, the `AI.md` paths it rests on; a
file outside the sample or longer than 60 lines fails with
`sdd.recipe_file_invalid`, and a reference to an `AI.md` that no workspace
project publishes fails with `sdd.recipe_reference_missing`. An absent index is adoption. A sample
directory exists when it holds a tracked or unignored file, and the task's key
holds the listing of those files beside what the `recipes:workspace` selector
lists, so emptying, renaming or deleting a sample directory moves the key, and
an edit to a file no index names does not. `putnami context generate` renders the indexes
into the `build` skill's `references/recipes.md`.

### The verdict policy gate

A `putnami.verdict-policy.json` file states what a gap and a declaration change
cost in a verdict
([ADR a-verdict-policy-states-what-a-gap-costs of the ci protocol](../../protocols/ci/doc/adr/a-verdict-policy-states-what-a-gap-costs.md)).
`verdict-policy-validate` checks every such file of the workspace:

- The ci protocol's strict parser checks the content. An unknown kind, value,
  key or maturity, a map by maturity that does not hold `modeled`, and a map
  on a key that concerns no feature fail with the protocol's code, such as
  `ci.verdict_policy_kind`, naming the file and the member.
- The step checks the place. A file sits at the workspace root, in a project
  directory, or in a scope directory: a directory above a project whose
  `putnami.json` is a scope manifest. A file in any other directory fails with
  `sdd.verdict_policy_location`.
- A file the step cannot read, such as a symbolic link, fails with
  `sdd.verdict_policy_unreadable`.
- A workspace without a policy file passes.

Inside a Git work tree the step reads the candidate cut, so an ignored file is
never read.

### The feature-coverage gate

`feature-coverage-validate` asks every project of the workspace which outcome
its code serves. A project answers with a feature in its own
`putnami.features.json` or `features/*.json`, a spec under its own `specs/`,
or a reviewed
`featureAuthority` in its `putnami.json`: an `owner` that names an authored
feature, `none` with the reason it has no feature, `dependents: true` for a
library whose dependents carry its specs, or `provider` with the project id a
generated client comes from. A project that gives no answer fails with
`sdd.uncovered_project`, unless the committed debt list
`options.sdd.featureCoverage.debt` in `putnami.workspace.json` names it. An
`owner` that names no authored feature covers nothing. So does `dependents`
when no project that depends on it, directly or not, declares a feature or
hosts a spec, and `provider` when the id names no member or a member that
does not pass on its own answer. A debt entry whose project answers, or that
names no project, fails. The list only shrinks:
`feature-coverage-ratchet-validate` reads it at the merge base of the run's
impacted baseline and `HEAD`, and fails each new entry with
`sdd.grown_coverage_debt`. A workspace without
`options.sdd.featureCoverage` has not adopted the gate and passes with a note.
The task reads the manifests and specs through the Git candidate cut and is
cached on the input `git:**`. See
[the validation jobs](doc/02-validation-jobs.md).

A requirement states no missing or stale evidence finding when a project's
`specs.baseline.json` lists it, except a threshold measured over a rolling
window: the spec gate judges its checks where tests run. With `options.sdd.requirementEvidence.debt` declared in
`putnami.workspace.json`, `features-validate` fails each other requirement the
list does not name, each contradicted one, and each entry whose requirement is
proved or undeclared; the ratchet fails a new entry with
`sdd.grown_evidence_debt`. See
[the requirement-evidence gate](doc/02-validation-jobs.md#the-requirement-evidence-gate).

### CODEOWNERS

`codeowners-sync` writes `.github/CODEOWNERS` from the owners each
`putnami.json` declares, next to the code they own:

| File | `options.sdd.owners` gives |
|---|---|
| `putnami.workspace.json` | The catch-all rule, `* <owners>` |
| A scope or project `putnami.json` | A rule for its directory, `/<path>/ <owners>` |

```json
{ "name": "@acme/billing", "options": { "sdd": { "owners": ["@acme/billing-team"] } } }
```

An owner is `@user`, `@org/team`, or an email address. A directory rule comes
after the rules of the directories above it, and CODEOWNERS applies the last
matching rule, so a project that declares nothing belongs to the nearest
declaration above it. A workspace with one maintainer declares the catch-all
only and gets `* @maintainer`. When the workspace commits a `specs.baseline.json`,
the files the spec gate reads (`**/specs.baseline.json`, `**/specs/*.json`,
`**/putnami.features.json`, `**/features/*.json` and `putnami.workspace.json`)
close the file with the workspace owners, so they keep that review inside a
team's directory.

The step rewrites the committed file only when it differs, so the file follows
the declarations without a command of its own. On CI, the rule that fails a
run whose gate changed the tree reports a stale or missing committed file. An
invalid owner fails with `sdd.invalid_owners`, and so do owners in a root
`putnami.json`, which belong in `putnami.workspace.json`. A directory
declaration without a catch-all fails with `sdd.codeowners_no_default`. A
`putnami.json` the step cannot read or parse fails with
`sdd.codeowners_read_failed`, and an `options.sdd` that is not an object fails
with `sdd.invalid_owners`, whether or not the workspace declares owners: either
file may hide a declaration. No failure writes the file. A workspace that
declares no owners is not adopted, and its `CODEOWNERS`, if any, stays as
written. The task reads the Git candidate cut and is cached on the input
`git:**`, which also holds the file it rewrites. The CLI never replays a run
that rewrote `CODEOWNERS`: the next run is keyed on the new bytes, and only a
run that left the tree unchanged is replayed.

### The job path never reads git history

`architecture-validate` evaluates the current worktree and does not compare
against the frozen adoption baseline. The comparison resolves a commit — which
ref `origin/HEAD` names, what the branch forked from — and none of that is in
the task's key, so a restored verdict would depend on state the key does not
name. Dropping it makes the check **stricter**, never laxer: nothing is excused
as known debt. Shrink-only ratcheting stays with the interactive
`putnami architecture validate --baseline REF`.

Interactive architecture validate/snapshot/inspect remain explicit requests
and are unchanged when the automatic mode is `off`.

## Boundaries

The extension binary may not import `go.putnami.dev/tooling/cli/internal/...`,
may not `replace` into `tooling/cli`, and may not exec `putnami` at run time.
Everything it knows about the workspace arrives on a wire: the job-context
document for a job or an interactive subcommand.

That boundary costs something, and `internal/wsview` is where you see it. The
CLI engines read a workspace the loader resolved: every project, with its
version, its edges and its manifest. Each shortfall is a gap in `protocols/job`
to close, never a fact to re-derive here — two derivations of the same project
identity is how a validator and the orchestrator start disagreeing about what
the workspace contains.

Five are closed:

| The engine wants | The wire member that carries it |
|---|---|
| Both path forms of every selected project | `selectedProjects`, written by the planned AND the interactive path |
| Each project's resolved version | `ProjectRef.version` — a package-root source selector keys on name **and** version |
| Every workspace project | `workspaceProjects`, the complete membership, on every job's document |
| Resolved direct dependency edges | `ProjectRef.dependencies`, published inside `workspaceProjects` |
| The job's own `publish` / `options` | `project.publish` and `project.options`, already on every document |

The last three were closed by measurement, not by inspection. Given only
`selectedProjects`, `architecture validate` reported `observedEdges: 0` over a
workspace with one undeclared cross-domain dependency (a false pass), and a
narrowed run reported `architecture.unknown_project` for a real member (a false
violation). Given no membership at all, a project-scoped spec verdict read zero
documents and returned `valid: true` over a project whose manifest and spec were
both broken — and given ONLY its own project, it reported
`go/templates/go-library`'s real parent relation, authored in `tooling/scaffold`,
as dangling. `internal/sdd/{architecture,specs}_wire_test.go` pin all of them as
verdict-parity assertions against a loader-built view.

One limitation remains on the JOB wire and fails closed rather than quietly:

| The engine wants | Consequence today |
|---|---|
| Loader warning codes | The view raises `workspace.provider_view_unavailable` itself when a workspace-scoped job receives no membership, so `architecture validate` refuses instead of reporting a subset as the whole. |
