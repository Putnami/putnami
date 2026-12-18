# `go.putnami.dev/protocol/ci`

The versioned contract for a workspace's source-controlled `putnami.ci.json`,
for the ImpactPlan document `putnami impact-plan` emits (see
[The impact plan](#the-impact-plan)), and for the ChangePlan admission document
a consumer derives from it (see [The change plan](#the-change-plan)). The file is discovered beside
`putnami.workspace.json`. Version 3 is the only version this package reads:
earlier documents are migrated by hand.

A version 3 document declares CI intent and optional review guidance:

```json
{
  "$schema": "https://putnami.dev/schemas/putnami-ci.json",
  "version": 3,
  "commands": ["lint", "test", "build", "validate", { "name": "audit", "failOnError": false }],
  "flags": ["--enforce-coverage"],
  "runner": { "timeoutMinutes": 45 },
  "distribution": {
    "namespace": "putnami",
    "visibility": "internal",
    "registries": { "npm": { "mirror": { "to": "https://registry.npmjs.org" } } },
    "channels": { "canary": { "visibility": "internal" }, "latest": { "visibility": "public", "protected": true } },
    "versions": { "stable": "public", "prerelease": "internal" },
    "members": [{ "select": "tag:public-lib", "visibility": "public" }]
  },
  "rules": [
    { "branches": "main", "publish": ["canary"] },
    { "tags": "wip/*", "publish": false },
    { "pullRequests": true, "publish": ["pr-{number}"], "retain": "while-open" }
  ],
  "envs": { "staging": { "channel": "canary" } }
}
```

- `commands` names the canonical framework graph roots every run executes, in
  the order the CLI runs them, as one invocation
  `putnami lint,test,build,validate --impacted --enforce-coverage`. An entry is
  a bare name when it blocks, which is the default, or an object
  `{ "name", "failOnError": false }`: the command runs, its errors are reported
  as warnings, and the run passes.
- `flags` is appended verbatim to that invocation; each command takes the flags
  it declares.
- `runner` carries what the runner needs to configure itself and nothing else.
  Its content is open and owned by the runner implementation, so this package
  preserves it and only re-serializes it with sorted keys.
- `distribution` is what the repository declares to its release-set provider:
  its `namespace`, the visibility inheritance chain
  (`visibility` > `registries.<eco>.visibility` > `channels.<c>.visibility` >
  `versions.{stable,prerelease}` > the publish `--visibility` > `members[]`;
  a project's own `putnami.json` `distribution.visibility`, or its scope's,
  fills the member link too, wins over `members[]`, and must agree with a
  `members[]` rule that selects the same project),
  `channels.<c>.protected` for a channel no rule may target, and
  `registries.<eco>.mirror.to`, the external target the backend copies `public`
  members to. Validation requires an HTTPS URL or native registry destination,
  at most 2048 bytes, without credentials, query strings or fragments.
  `memberAttribution: true` opts the repository into recording each member's
  source `project` and artifact `kind` on the sets it publishes
  (`protocols/distribution` ADR member-attribution-project-and-kind). It is off by default: every consumer of
  a set decodes it strictly, so the extensions the workspace pins and its
  release-set provider must know the two fields before a publisher emits them.
  `memberSourceTree: true` opts the repository into recording, on each member
  it republishes from a clean checkout, the `sourceTree` it was built from
  (`protocols/distribution` ADR member-attribution-project-and-kind). It is off by default for the same
  reason.
  `memberFrameworks: true` opts the repository into recording, on each image
  member it republishes, the `frameworks` its project resolved: each
  `go.putnami.dev/` module of its `go.mod` and each installed `@putnami/`
  package (`protocols/distribution` ADR member-attribution-project-and-kind). It is off by default for the
  same reason.
- `rules` is an ordered first-match list. A rule selects exactly one trigger —
  `branches`, `tags`, or `pullRequests: true` — and lists in `publish` the
  channels a green run advances, in `--impacted` mode. A tag publishes by
  convention without a rule; a `tags` rule with `publish: false` opts out. A
  branch or a pull request with no rule runs the commands only. `{number}` is
  the sole channel placeholder, allowed once and only on a `pullRequests` rule.
  `retain` declares how long those channels live (see below); without it the
  rule declares no lifetime. `baseline` names one channel the publish measures
  impact against and never advances (see below); without it a first publish
  into a channel that has no head republishes every member.
- `envs` declares the environments that follow a channel: when the channel
  moves, the environment synchronizes its workloads on the named set under its
  `constraints` (`approval: manual` is the one every implementation supports),
  its `rollout`, and its ordered `workloads` selection rules. An environment
  without a `channel` only reacts to the command a person or an agent types.
  A workload rule may set `domains`: in that environment, they replace the
  custom hosts of the artifact, both `runtime.ingress.domains` and the
  singular `runtime.ingress.domain`; `[]` drops both, for no custom domain,
  and an absent member keeps them. The release-set provider applies the
  override at deploy: the CLI hands it in the deploy target of each workload,
  and the provider serves it. A domain is a lowercase DNS host name whose last
  label starts with a letter, so an IP address is refused.
  One environment owns a host that workload rules set: a document where two
  environments, or two rules of one environment, set the same host is refused
  with `ci.domain_owner`, and the message names the host and both owners. The
  artifact's own domains are not in this document, so two environments that
  select the same workloads and set no `domains` are not refused:
  `putnami cloud ci validate` warns with `ci.inherited_domains_shared`,
  comparing selectors as written. One artifact thus runs in several
  environments, each with its own hosts:

```json
"envs": {
  "prod": {
    "channel": "latest",
    "workloads": [{ "select": ["sites/putnami.dev"] }]
  },
  "staging": {
    "channel": "canary",
    "workloads": [{ "select": ["sites/putnami.dev"], "domains": [] }]
  }
}
```

  An environment's `access` says who reaches its hosts: `public`, the default,
  or `members`, the members of the workspace only, its variant instances
  included. The provider enforces it; any other value is refused with
  `ci.invalid_access`. Its `variants` route other channels beside the main
  one. A variant's `channel` is a portable channel name or a prefix followed by
  one trailing `*`, as in `pr-*`: each channel that matches is one variant
  instance, named by its channel, and the instance goes away when its channel
  is deleted, as a `retain: while-open` channel is when its pull request
  closes. A bare `*`, a `*` anywhere else, a prefix outside the portable
  alphabet, and a variant that can match a channel another variant, the main
  channel or a workload rule of its environment follows are refused
  (`ci.invalid_channel`, `ci.variant_overlap`). `routing` stays
  provider-owned; a provider may route a variant instance by host, as in
  `{"by": "host"}`. A variant instance claims no custom domain, neither those
  the environment's workload rules set nor those of the artifact: those hosts
  stay with the main channel, and the one-owner rule counts no variant.
  `public` is the default access, so an explicit `"access": "public"` has the
  canonical form and digest of an absent one. The overlap rule is new: a
  version 3 document that was valid before it, with a variant on its
  environment's channel or a workload rule's channel, or with two variants on
  one channel, is now refused with `ci.variant_overlap`; give the variant a
  channel of its own. The main channel below
  serves all of its traffic, and each pull request gets its own instance
  beside it:

```json
"dev": {
  "channel": "canary",
  "access": "members",
  "variants": {
    "pull-requests": { "channel": "pr-*", "routing": { "by": "host" } }
  },
  "workloads": [{ "select": ["sites/putnami.dev"], "domains": [] }]
}
```
- `review` is an optional closed profile with `enabled`, `fallbackEngine`
  (`codex` or `claude-code`), one to six distinct `focus` areas
  (`correctness`, `security`, `architecture`, `performance`,
  `maintainability`, `tests`), and zero to 32 ordered `instructions`.
  An instruction has 1–2,000 Unicode characters, no control characters, and no
  surrounding whitespace. All four properties are required when the profile
  is present; omission requests no review and explicit `enabled: false`
  disables that intent. The review plane must load it from the target revision.
  Credentials, image choices, commands, MCP policy and approval authority
  remain server-controlled and cannot be added to this object.

```json
"review": {
  "enabled": true,
  "fallbackEngine": "codex",
  "focus": ["correctness", "security"],
  "instructions": ["Check workspace isolation and concurrency."]
}
```

Review guidance does not change CI triggers or gate execution and does not
require a release-set provider. Its presence requests no enrollment: the
review plane still grants repository and engine access independently.

Globs and selectors are authored as one string or an array of strings; both
forms decode to the same value, and the canonical document writes the single
value back as a bare string.

The document names no job and no event envelope: the execution plane owns the
envelope, configuration, secrets, and authorization, and the DAG is one
invocation. That is what makes the native runner DAG-native without imposing a
workflow.

The package owns the JSON Schema, strict parser, field-addressable diagnostics,
normalization and SHA-256 digest, slash-aware glob matcher, command-reference
validation, and safe local explanation. The explanation lists, for each
environment a published channel reaches, the workload rules that set domains,
and, for each published channel, the variant instances it makes, with their
environment, variant and access.

Parsing rejects documents over 256 KiB, duplicate object keys, unknown fields,
unsupported versions, invalid globs, duplicate triggers, rules that select no
trigger or more than one, a rule that targets a protected channel, channel
names outside the portable alphabet `^[a-z0-9][a-z0-9._-]{0,63}$`, unknown
visibility levels and rollout strategies, non-ascending rollout steps, an
`approval` constraint that is not `manual`, a `retain` that is neither
`while-open` on a pull-request rule nor a whole number of days in `1d`..`365d`,
a `while-open` on a channel that carries no `{number}` and that several pull
requests would therefore share, a `retain` on a rule that publishes no channel,
a `baseline` that is not a portable channel name, that carries `{number}`, that
names a channel the same rule advances, or that sits on a rule publishing no
channel, an invalid namespace, an
unrecognized selector, a domain that is not a lowercase DNS host name or that
one rule repeats, a host that two workload rules set, an `access` other than
`public` or `members`, a variant channel with a `*` other than one trailing
after a non-empty prefix, a variant that overlaps another channel of its
environment, and out-of-bound collections
(32 commands, 128 rules, 64 environments, 64 workloads per environment, 32
domains per workload rule). Canonicalization preserves order
where it is semantic — commands, flags, rules, members, workloads, rollout
steps — and sorts every map.

`HasProviderSections` reports whether the document declares `distribution` or
`envs`; the CLI turns that into `ci.provider_required` in a workspace without a
release-set provider, because without one there is no channel, no environment,
no visibility, and no grant.

Consumers should call `Parse` for a normalized document. A validating command
uses `ParseWithDiagnostics`, then `ValidateTaskReferences` with the workspace's
discovered graph jobs.

## Producers and consumers

| Role | Who |
| --- | --- |
| Producers | a human authoring `putnami.ci.json`, and `putnami cloud ci init` / `putnami cloud ci fmt` writing the canonical form; `putnami impact-plan` emitting an ImpactPlan; an extension projecting an ImpactPlan onto a ChangePlan; a CI plane writing the Verdict of a run |
| Consumers | `putnami cloud ci` (validate, fmt, explain); `putnami publish`; `putnami deploy --env`; the generated agent guidance; a CI plane that reads the document to decide what to run; a CI plane that admits a ChangePlan; an extension that reads an ImpactPlan, or projects it onto a ChangePlan; a consumer that shows, gates or records a run's Verdict |
| Owner of this contract | this project. The `putnami cloud ci` commands validate and explain; the execution plane grants trust and resources, and neither may widen the document locally |

The plane split is part of the contract, not an implementation detail. A
`runner` object is a **request** for an execution envelope, not an allocation;
a `publish` clause is a **request**, not authorization; and a `distribution`
visibility level is a **declaration**, resolved by the backend along the
inheritance chain and never computed here. Anything that decides what a request
is actually granted lives outside this module.

## Publish after a merge, deploy after a channel move

A merge into `main` arrives as a push. The first matching rule names the
channels a green run advances:

```json
{ "branches": "main", "publish": ["canary"] }
```

Place a specific rule before a catch-all such as `**`, because rule order is
semantic and first match wins. The execution plane still resolves
authorization. Publication runs
`putnami publish --impacted --channel <channel>`: the release-set coordinator
measures impact against each channel head and releases the snapshot in one call
(`protocols/distribution`, ADR immutable-release-sets-and-channel-cas).

Deploy left the rule. An environment follows a channel, and when that channel
moves the runner synchronizes the environments that follow it, honoring their
constraints; `putnami deploy --env <name>` from a laptop does the same.
`Explain` reports, for each channel a rule advances, the environments that
follow it directly or through one of their workload rules.

When a deploy must consume the exact artifact a publish produced, Delivery
authorizes it only from the single successful runtime `data.releaseSet`
outcome. It binds the deploy input to that outcome's exact
Distribution-owned `{id,digest}` pair. The authored `publish` channel remains
request intent; it is never a deploy input, and Delivery must not resolve it
again after publish. If the outcome is missing or malformed, publication was a
dry run or failure, more than one successful outcome exists, or the proposed
deploy ref differs in either field, deploy authorization fails closed.

`BindDeploymentToPublishedReleaseSet` and
`ValidateDeploymentReleaseSetBinding` encode that plane-neutral rule using
`go.putnami.dev/protocol/distribution` types directly. Neither helper performs
channel resolution, evidence persistence, authorization, or a Control handoff;
those remain provider responsibilities. Consequently, moving `canary` between
publish and deploy cannot change the ref that deploy consumes.

The immutable ref is runtime output, not source-controlled intent. The closed
`putnami.ci.json` schema deliberately rejects a `releaseSet` member anywhere in
the document; adding one would turn a completed, content-addressed fact back
into author-controlled input.

## A published channel's lifetime

A rule that publishes a channel may declare how long that channel is kept:

```json
{ "pullRequests": true, "publish": ["pr-{number}"], "retain": "while-open" }
{ "branches": "release/*", "publish": ["rc"], "retain": "30d" }
```

- `"while-open"` ties the channels to the pull request that produced them. The
  provider is expected to retract the channel head when the pull request closes
  or merges. It is refused on a `branches` or `tags` rule, where nothing closes,
  and it is refused unless every channel the rule publishes carries `{number}`:
  `while-open` names one pull request, so the channel has to belong to one.
  `{ "pullRequests": true, "publish": ["preview"], "retain": "while-open" }` is
  refused, because the first pull request to close would retract the channel
  every other open one is still publishing into. A channel several pull
  requests share takes a day count instead.
- `"<n>d"` is a whole number of days, `1d` to `365d`, counted by the provider
  from the last accepted move of the channel. After it elapses, the provider is
  expected to expire the channel head.
- Absent, the rule declares no lifetime: the channel is kept until someone
  removes it. That is the meaning every version 3 document written before this
  member had, so adding the member changed no existing digest.

Days are the only accepted duration unit, so one intent has exactly one
spelling and therefore one canonical digest; a Go duration such as `720h` is
refused with a diagnostic that says what is accepted. `retain` on a rule that
publishes no channel is refused too, because a lifetime with nothing to apply
to is an authoring mistake rather than a silent no-op. The placeholder rule is
a cross-field constraint — it reads `publish` from the same rule — so the JSON
Schema cannot express it and the Go validator owns it; the schema is
deliberately the looser of the two there.

## The head a first publish measures against

A rule that publishes into a channel nothing has published into yet may name
the channel whose head it measures impact against:

```json
{ "pullRequests": true, "publish": ["pr-{number}"], "baseline": "canary" }
```

The first run of every pull request finds `pr-{number}` empty. Without a
baseline it has nothing to compare against and republishes every member of the
workspace; with one it inherits `canary`'s records and republishes only the
members the branch actually changed, plus their dependents.

- The baseline is **read, never advanced**. It is not part of `publish`, it
  never appears in `Explanation.publish`, and nothing in this contract moves it.
  A channel that belongs to `main` therefore stays a pull request's reference
  without ever becoming a pull request's output.
- It applies **only when the first channel of `publish` has no head**. As soon
  as the pull request has published once, its own head is the baseline again,
  so the second push republishes only what changed since the first.
- It carries no `{number}`: every pull request measures against the same head.
- It must not be one of the channels the same rule advances. That channel is
  already its own baseline, so naming it twice would state two different things
  about one head.
- A **protected** channel is a valid baseline. Protection forbids advancing a
  channel (only a user moves it, with the release-set provider's channel
  command); reading its head is exactly what a first publish needs.
- A `baseline` on a rule that publishes nothing is refused, like a `retain`
  with no channel to apply to: it is an authoring mistake, not a silent no-op.

Every refusal carries the stable code `ci.invalid_baseline` on the field path
`rules[i].baseline`. `Explain` reports the baseline with the rule it matched,
and resolves nothing: which head that channel holds, and whether the
publication is authorized to read it, are remote decisions this report labels
unresolved.

Retraction and expiry name a **head**, never a release set: the sets a channel
pointed at are immutable and content-addressed, and other channels or
deployments may still reference them. Whether, when, and how a provider
retracts is the provider's part of the contract; this module validates the
declaration, carries it through canonicalization, and reports it in
`Explain`, which resolves no authority.

## The change plan

A ChangePlan is one immutable admission plan for a commit range of one
repository. A consumer derives it from an ImpactPlan with
`ChangePlanFromImpactPlan` (see [The impact plan](#the-impact-plan)); the core
CLI emits none. This package owns that document: the `ChangePlan` type, its
canonical bytes, its digest and its validation. Nothing in this module imports
the CLI. The members a ChangePlan shares with an ImpactPlan mean what they mean
there, as [The impact plan](#the-impact-plan) documents.

- `ChangePlanVersion` is `1`, the only version a consumer accepts.
- `ChangePlanCanonicalBytes` is Go's `encoding/json` encoding of
  `{"domain":"putnami/change-plan/v1", …}` followed by every member except
  `cache` and `digest`, in wire order. `ChangePlanDigestDomain` separates this
  digest from every other SHA-256 value Putnami computes.
- `RecomputeChangePlanDigest` is `sha256:` plus the lowercase hex SHA-256 of
  those bytes. It refuses a plan that is not canonical, so one plan has one
  digest.
- `ValidateChangePlan` is the admission check. It refuses an unknown version, a
  revision that is not a full commit ID of 40 or 64 lowercase hexadecimal
  characters, an unsorted list or one holding a duplicate, transitive
  dependents that differ from `ChangePlanImpact.DerivedTransitiveDependents`,
  an inconsistent cache summary, a repository URL carrying credentials, and a
  digest that is malformed or does not match.

`cache` is advisory: it is outside the digest, so warming or evicting a local
entry never changes a plan's identity.

The consumer that builds a ChangePlan owns its `repository`, and the digest
covers it, so two consumers that spell one remote differently get two digests.
Spell `repository.url` as the credential-free URL of the remote: an `https`,
`http` or `ssh` URL with no user, query, fragment or trailing slash. Write an
scp-like `git@host:org/repo.git` as `ssh://host/org/repo.git`. The corpus
fixtures use this spelling.

A consumer admits a plan only for the revision it has checked out: it rejects
a plan whose `headSHA` is not that revision, as well as every plan
`ValidateChangePlan` refuses.

Version 1 is frozen. Any change to the members, their order, their
normalization or the digest input changes the digest of every plan already
emitted, so it needs a new version and a new digest domain.
`TestChangePlanV1IdentityIsUnchanged` pins the golden fixture's digest as a
literal for that reason.

## The impact plan

`putnami impact-plan <commands> --base <commit> --output=json` emits the
impacted plan of a checked-out commit range for the commands it names, in the
structured result's `data` member. It is the document an extension reads when
it needs the changed files, the impacted projects and the planned tasks of a
change, without importing the CLI. This package owns the `ImpactPlan` type and
its validation.

An ImpactPlan holds the members of a ChangePlan that describe the change:
`generator`, `baseSHA`, `headSHA`, `changedFiles`, `impact`, `tasks` and
`cache`, with the same types and the same canonical order. It adds
`commands`, the command list it was planned for, in the requested order. It
has no `repository` and no `digest`: the document a consumer derives from it
holds both.

`commands` is the list the caller named, in its order. `impact.projects` is the
full impacted closure, `directProjects` own at least one changed path, and
`transitiveDependents` is the rest of the closure. `tasks` holds every task the
engine plans for the command list over that closure, including those of a
companion command an extension's `alsoRuns` adds to a command named. Each task
carries a typed identity, a resolved hard deadline, its declared scheduling
resources and its ordering edges, and emission fails closed for a task with no
hard deadline. Arrays are deduplicated and sorted. Environment values, source
contents, command arguments, working directories, output paths, invocation
locators and secrets never enter the document.

The command takes one positional argument, the comma-separated command list.
Aliases resolve as they do for `putnami <command>`; a command named twice, an
alias that expands to several commands, and a command no discovered extension
declares are usage errors, so a misspelled command never yields an empty plan.
`--baseline`, `--impacted`, `--projects` and `--all` are refused, because the
range selects the projects, and no repository remote is needed. It requires a
clean worktree: `--head` defaults to the checked-out `HEAD` and, when given,
must resolve to it, and `--base` must be an ancestor of it. Changed files are
the direct `base..head` commit diff, never staged or untracked files, with
rename detection disabled so a move contributes both its source and its
destination. Their paths are relative to the workspace root: a workspace that
is a subfolder of its repository lists the paths under it alone. A plan whose planning changed the checkout is refused. Without
`--output`, the command prints a short summary.

`cache.status` is `available` when every cacheable task has a key and a local
presence hint, `disabled` when the caller passed `--no-cache`, and
`unavailable` when a key would depend on ambient environment or runtime input,
key computation failed, or presence could not be checked; the static `reason`
names which, and no partial entries are emitted. Keys are emitted only when they
can be recomputed from the checked-out revision. The summary is advisory: it
never changes admission work or lets a runner skip a planned task.

- `ImpactPlanVersion` is `1`, the only version a consumer accepts.
- `ValidateImpactPlan` refuses an unknown version, an incomplete generator, a
  command list that is empty, names a command twice, or holds a name that is
  empty or contains a comma or whitespace, and every defect
  `ValidateChangePlan` refuses in the shared members.
- `ChangePlanFromImpactPlan(plan, repository)` is the one projection onto a
  ChangePlan. It copies the shared members into new lists, derives the
  transitive dependents from the closure, adds the repository and stamps the
  digest. It returns only a plan `ValidateChangePlan` accepts. A ChangePlan
  does not name its commands, so the caller chooses the command list it admits
  by the ImpactPlan it passes.

Adding the ImpactPlan changed no ChangePlan byte and no digest. See
[ADR a-change-plan-projects-an-impact-plan](doc/adr/a-change-plan-projects-an-impact-plan.md).

## The verdict

A Verdict is the one answer a CI run gives about one change. It is an unsigned
in-toto Statement v1: `_type` is `https://in-toto.io/Statement/v1`, the one
subject is the repository URL with the head commit as `gitCommit`, and
`predicateType` is `https://putnami.dev/verdict/v1`. This package owns the
`Verdict` type, its schema and its validation. It neither signs a verdict nor
verifies a signature.

Putnami Cloud's CI plane produces the Verdict and stores one per change at its
head.

A verdict is an answer about a tested tree. A run that tested no tree, such as
one canceled before its checkout, has no verdict.

| Predicate member | Meaning |
| --- | --- |
| `answer` | `passed`, `failed`, `unsupported`, `unanswered`, `canceled` or `infrastructure`: the fold of the required checks |
| `mark` | `verified` or `checked`, present only when `answer` is `passed` |
| `change` | `repository`, `reference`, `head`, `base` when the run had one, `tree`, the tree the run tested, and `testedCheckout`: `head` when that is the head's own tree, `merge` when it is the tree of the head merged into the base |
| `run` | the run's `id`, its `attempt` from 1, and its own `conclusion` code |
| `checks` | every check: `check`, `answer`, `level` (`required` or `advisory`), `phase`, and `reason` when it did not pass |
| `impact` | every impacted `project` with its `relation` and its `requirements` counts: `total`, `proven`, `missing`. A project is `touched` when a changed path claims it: the project owns the path, or reads it as a declared input. It is `reached` when the change reaches it from another impacted project, which `via` names. A project carries no counts when the producer does not know them |
| `requirements` | the sums of the projects' counts, `projectsWithout`, the projects that state no requirement, and `projectsUnknown`, the projects without counts |
| `declarations` | every declaration the change modifies: `path`, `kind`, `weakening`, true when the producer found that the change weakens it, and the `approval` when someone gave one |
| `gaps` | what keeps a passed verdict from `verified`: something missing, or something the producer does not know |
| `deploy` | the `answer` of the deploys the change triggered and the answer of each of their `channels`, when it triggered any |
| `computedAt`, `revision` | when the verdict was computed, and its revision from 1 |

- `FoldVerdictAnswers` keeps the most severe answer: `failed`,
  `infrastructure`, `canceled`, `unanswered`, then `passed`. `unsupported`
  never blocks: it is the fold of no other answer. `FoldRequiredChecks` folds
  the required checks only, so an advisory check never changes the answer.
- `VerdictMarkFor` is `verified` for a passed verdict with no gap, `checked`
  for a passed verdict with a gap, and no mark otherwise.
- Only a requirement whose state is `verified` is proven. `missing` counts
  every other state, so `proven` plus `missing` is `total`.
- A gap is `no-requirement` for a project that states no requirement,
  `unproven-requirement` for each missing requirement, as
  `feature#requirement`, or `unapproved-declaration` for a declaration
  without an approval, whether the change weakens it or not. The gaps match
  the counts and the declarations exactly.
- A producer says what it does not know with a gap, never with an empty list.
  `unknown-requirements` names a project without counts. `unknown-impact`
  means the producer does not know which projects the change reaches, and
  `unknown-declarations` that it does not know which declarations the change
  modifies: the list is then empty, and the validator refuses an entry beside
  the gap. A passed verdict with any of them is `checked`.
- The tree is the tree the run tested, so the subject holds the head commit
  and no tree. A run that tested a `merge` names its `base`.
- A project ID is `/` for the project at the workspace root, else a slash and
  the project's path, such as `/tooling/cli`. The path follows the rules of a
  declaration path: forward slashes, no empty segment, no `.` or `..`
  segment. A directory may be named `@scope`, `c++` or `.github`.
- Lists are sorted and hold no duplicate: checks by name, projects by ID,
  channels by name, and gaps by kind, project, requirement, then path.
  Declarations sort weakening first, then by path.
- `ParseVerdict` reads one verdict strictly: no duplicate key, no unknown
  member, no trailing data, and at most `MaxVerdictBytes` (4 MiB). It reads
  an optional member written as `null` or as an empty string like an absent
  one; the schema refuses both.
  `ValidateVerdict` refuses every defect above and returns the first one, in
  the order its documentation lists.

The verdict of a change, identified by its repository and reference, at its
head can be computed more than once, for example when a late answer arrives or
another run folds new evidence. `revision` counts those computations from 1,
whatever run they fold, and a higher `revision` replaces every lower one. See
[ADR a-run-carries-one-verdict](doc/adr/a-run-carries-one-verdict.md).

## The verdict policy

A verdict policy states what each gap and each declaration change costs a
change. A repository places a `putnami.verdict-policy.json` at its root, in a
scope directory or in a project directory. The policy decides what blocks a
change. It never changes the verdict: the gaps and the mark stay what the run
found. The CI plane applies it; this package parses, validates and resolves it.

```json
{
  "$schema": "https://putnami.dev/schemas/putnami-verdict-policy.json",
  "declarations": { "adr": "never", "spec": { "modeled": "when-weakening", "default-on": "always" } },
  "gaps": {
    "no-requirement": "inform",
    "unproven-requirement": { "modeled": "inform", "coded": "accept" },
    "lost-proof": { "modeled": "accept", "live-verified": "block" },
    "weakened-proof": "accept"
  }
}
```

- `declarations` maps a declaration kind to when a change to it waits for an
  approval: `always`, `when-weakening` or `never`. A change the producer could
  not judge counts as weakening.
- `gaps` maps a gap kind to what the gap costs: `inform` (listed, never
  blocks), `accept` (blocks until a person accepts it) or `block` (blocks, and
  nobody can accept it). `lost-proof` is a key of the policy only: an
  `unproven-requirement` gap whose requirement the change's base proved.
  `weakened-proof` is a key of the policy only too: a requirement the head
  still proves through a test the change edits, while the change leaves the
  requirement's declaration as it is. The verdict does not list it; the CI
  plane lists it beside the gaps, and decides what a key no file names costs.
  It takes one value, not a map by maturity.
  `unapproved-declaration` is not a key: `declarations` sets it by kind.
- A key that concerns a feature takes one value or a map by maturity:
  `unproven-requirement`, `lost-proof`, `spec` and `binding`. Each key of the
  map reads "from this maturity on", and the value of the highest maturity the
  feature reaches applies. The map holds `modeled`, so it covers every
  feature. An unknown maturity takes the strictest value of the map. The
  maturities are the order of `go.putnami.dev/protocol/features`.
- `unknown-impact` and `unknown-declarations` concern the whole change: only
  the root file sets them.
- A change to a policy file is a declaration of kind `policy`. It always waits
  for an approval: no file sets the `policy` kind.

**Resolution.** `ProjectVerdictPolicyPaths` and
`DeclarationVerdictPolicyPaths` list the files that may govern a project or a
declaration: one per directory, from its directory up to the root, nearest
first. A project is given by its directory, not its ID: an ID leaves out
grouping folders such as `(web)`. A nested project also reads the file of the
project that holds it. The
caller reads the files that exist into a `VerdictPolicyChain`, in that order.
For each key, the nearest file that names it decides: `Gap` and `Declaration`
return the value and the path of that file. When no file names the key, the
caller applies its own default.

**Loosening.** `VerdictPolicyLoosens` reports a new version of a file that can
make a change cost less: a key it removes, a value that costs less at some
maturity, or a key it adds below the strictest value, since that key now
overrides the files above it.

**Parsing.** `ParseVerdictPolicy` reads one file strictly: no duplicate key,
no unknown member, no trailing data, and at most `MaxVerdictPolicyBytes`
(64 KiB). `ValidateVerdictPolicy` reports every defect with a stable code. It
does not check that the directory is the root, a scope or a project: the
workspace knows them, the protocol does not. See
[ADR a-verdict-policy-states-what-a-gap-costs](doc/adr/a-verdict-policy-states-what-a-gap-costs.md).

## Schema and fixtures

- Schema: [`schemas/putnami-ci.json`](schemas/putnami-ci.json)
  (`$id` `https://putnami.dev/schemas/putnami-ci.json`), embedded in the package
  and returned by `Schema()`; the root is closed (`additionalProperties: false`).
- Valid corpus: [`fixtures/valid`](fixtures/valid) — `workspace.json`
  exercising CI members, `commands-only.json` (the shape a workspace without
  a release-set provider authors), `envs-only.json`, `review.json`,
  `pull-request-lifetime.json`, the declared-lifetime conformance case, and
  `pull-request-baseline.json`, the declared-baseline one.
- Invalid corpus: [`fixtures/invalid`](fixtures/invalid) — a version 2
  document, a leftover `gate`, a `deploy` clause on a rule, an unknown field, a
  rule that targets a protected channel, a non-portable channel name, a rule
  with two triggers, a rule with none, an unrecognized selector, non-ascending
  rollout steps, a `distribution` without a namespace, a `retain` spelled as a
  Go duration, a `retain` on a rule that publishes nothing, a `while-open`
  on a channel several pull requests would share, a `baseline` the same rule
  advances, a `baseline` carrying `{number}`, and a `baseline` on a rule that
  publishes nothing, each rejected by `Parse` with the stable code
  `TestInvalidFixturesReportStableCodes` pins.
- ChangePlan conformance corpus:
  [`fixtures/change-plan`](fixtures/change-plan). `expectations.json` indexes
  it: the digest of every `valid/*` plan, the exact canonical bytes of
  `golden.json`, and the refusal `ValidateChangePlan` returns for every
  `invalid/*` plan. `golden.json` exercises every member, including a path
  that Go's encoder escapes; `golden-cache-disabled.json` shows the cache is
  outside the digest; `sha256-no-tasks.json` uses 64-character object IDs and
  empty lists. Each invalid plan carries one defect — an unknown version, a
  short or uppercase SHA, unsorted changed files or tasks, a duplicate changed
  file or project, a wrong digest — and, except for the wrong digest, the
  digest of its own canonical bytes, so the defect is the only reason it is
  refused. Every fixture is the exact indented encoding of the plan it holds.
  The protocol tests run this corpus. The CLI tests run its valid plans: the
  CLI rebuilds the ImpactPlan of each one from its planner data, and its
  projection must be the same bytes.
- ImpactPlan conformance corpus:
  [`fixtures/impact-plan`](fixtures/impact-plan). `expectations.json` maps
  every `valid/*` plan to the `fixtures/change-plan/valid` plan its projection
  must equal byte for byte, and every `invalid/*` plan to the refusal
  `ValidateImpactPlan` returns. Each valid plan is its change-plan counterpart
  without `repository` and `digest`, with a command list added. Each invalid
  plan carries one defect: no command, a command named twice, a command
  holding a comma, an incomplete generator, partial transitive dependents, a
  short SHA, an unknown version, or unsorted tasks. The CLI tests rebuild each
  valid plan from its planner data and must emit the same bytes.
- Verdict schema: [`schemas/putnami-verdict.json`](schemas/putnami-verdict.json)
  (`$id` `https://putnami.dev/schemas/putnami-verdict.json`), embedded in the
  package and returned by `VerdictSchema()`. Every object is closed. It
  states the shape, the vocabularies, the mark of a passed verdict, and the
  empty list beside an `unknown-impact` or an `unknown-declarations` gap. It
  does not state the folds, the sums, the match between gaps and lists, or
  the order of a list: `ValidateVerdict` checks those.
  `TestVerdictSchemaNamesTheGoMembers` and
  `TestVerdictSchemaMatchesTheGoVocabulary` pin it to the Go types.
- Verdict policy schema:
  [`schemas/putnami-verdict-policy.json`](schemas/putnami-verdict-policy.json)
  (`$id` `https://putnami.dev/schemas/putnami-verdict-policy.json`), embedded
  in the package and returned by `VerdictPolicySchema()`. Every object is
  closed. It does not state that only the root file sets `unknown-impact` and
  `unknown-declarations`: `ValidateVerdictPolicy` checks it.
  `TestVerdictPolicySchemaTracksTheGoVocabulary` pins it to the Go validator.
- Verdict conformance corpus: [`fixtures/verdict`](fixtures/verdict).
  `expectations.json` maps every `valid/*` verdict to its answer and mark, and
  every `invalid/*` verdict to the refusal `ParseVerdict` returns. The valid
  verdicts cover every answer, both marks, every gap kind, both tested
  checkouts and a project at the workspace root, and each one is the exact
  indented encoding of the verdict it holds. Each invalid verdict carries one
  defect.

## Versioning and compatibility

The wire version is the required integer `version` member.

- **Versions 1 and 2** are not read. There is no migration command and no
  legacy reader: the three repositories that authored those documents migrated
  them by hand, and a document that declares an older version is rejected with
  `ci.unknown_version`.
- **Version 3** is the contract this package defines. The schema pins
  `version` to the exact constant `3`, and
  `TestSchemaVersionMatchesContractVersion` asserts that constant equals the Go
  `Version` constant, so the two cannot drift.

Within version 3, a change is **additive** only if an existing valid document
stays valid and keeps the same meaning and the same canonical digest. Adding an
optional member qualifies. Removing a member, making an optional member
required, or changing normalization or the digest input needs a new `version`.

The optional `review` profile and the optional rule members `retain` and
`baseline` are additive under that rule: a document that declares none of them
produces exactly the previous canonical bytes and digest. Consumers that use it
must pin a release that includes this member; older closed readers reject it.

Because the root is closed, an unknown member is rejected rather than ignored:
a typo in a CI document is reported, not silently dropped.

A Verdict has no `version` member: its predicate type carries the version, and
a later version is a new predicate type.

**Cross-implementation parity is claimed by nothing.** This Go package is the
only implementation; there is no TypeScript or Python parser of
`putnami.ci.json`.

## Support status

- **Subject**: `go.putnami.dev/protocol/ci`, kind `protocol`.
- **Status**: `preview`, recorded in the workspace-root
  [`putnami.support.json`](../../putnami.support.json) — the only reviewed
  authority for support status (contract:
  [`protocols/support/README.md`](../support/README.md)).
- **Owner**: this project (`protocols/ci`). It owns the schema, the parser and
  the digest; `putnami cloud ci` is a consumer of that authority.
- **Evidence for `preview` rather than `stable`**: the version token is pinned
  in both directions — the schema's `version` const against the Go `Version`
  constant by `TestSchemaVersionMatchesContractVersion` — the schema root is
  asserted closed by `TestSchemaIsEmbeddedAndClosed`, the canonical digest is
  asserted deterministic and order-sensitive by
  `TestCanonicalDigestAndFormatAreStable`, and every `fixtures/invalid/*` is
  asserted rejected by `TestInvalidFixturesFail` with a stable code
  (`TestInvalidFixturesReportStableCodes`). What is missing for `stable` is a
  second reader: **six** valid fixtures and **seventeen** invalid ones is a
  corpus, but no second implementation (the native runner reads the document
  through this module) validates the same files. That is the concrete work
  that would earn `stable`.
- **`default` and `parity`**: no claim is recorded on either axis. Omission is
  not a denial — see the support vocabulary.

## Feature and spec

The module owns the feature of its contract, `ci/ci-contract`, specified in
[`specs/ci-contract.json`](specs/ci-contract.json). The tests here prove the
document, its validation, canonical form and explanation, the deploy binding,
the ChangePlan, the ImpactPlan and its projection, the Verdict and the verdict
policy, with their fixture corpora. Two implementations prove the rest in their own tests. The
CLI (`tooling/cli`) proves that `putnami impact-plan` reproduces the ImpactPlan
corpus, projects onto the ChangePlan corpus and never emits a plan the
protocol refuses; two of those checks moved here from the CLI's
`cli/impact-plan`, which keeps the command and its output. The Cloud extension
(`cloud/extension`) proves that `putnami cloud ci validate`, `fmt` and
`explain` resolve the commands and the provider, write the canonical form and
name the matched rule. The CLI's `cli/ci-document` keeps how the generated
agent guidance and cache verify read the document's commands.

This module records its shape in
[ADR commands-rules-environments-distribution](doc/adr/commands-rules-environments-distribution.md), which
replaced `gate` with `commands`, moved deploy off the branch rule, and gave
`distribution` a home, the ImpactPlan as
the document a ChangePlan projects in
[ADR a-change-plan-projects-an-impact-plan](doc/adr/a-change-plan-projects-an-impact-plan.md), and the
one verdict of a run in
[ADR a-run-carries-one-verdict](doc/adr/a-run-carries-one-verdict.md),
which also counts a verdict's revisions per change at its head.
Anything not settled there is enforced by the schema and
the tests rather than by a separate record. When a further decision becomes
contested — the first candidate is whether the canonical digest is part of the
public contract or an implementation detail — it gets a record under
`doc/adr/` following
[`protocols/features/doc/adr/TEMPLATE.md`](../features/doc/adr/TEMPLATE.md).
