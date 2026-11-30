# Well-Known Verbs and Command Traits

Command names in `putnami.extension.json` are free-form. A command carries
**traits** — the machine-readable orchestration hints the CLI consults instead
of matching command names — that it declares itself, or that the verb it runs
under takes from a [verb vocabulary](#declaring-a-verb-vocabulary). The
extension that declares a verb owns its default traits: `@putnami/dev`
declares the development verbs, such as `build`, `test` and `publish`. The
protocol keeps a registry of the lifecycle verbs only.

## Why traits exist

Before traits, verb semantics lived as hardcoded name checks inside the
orchestrator: `test` was special-cased as a heavy job, `serve`/`run`
were skipped for libraries, and `publish`/`package` had publish channels
injected. A new extension (or a fourth language) had to hope its command
names hit the right special cases. Traits make those semantics
declarative.

Traits describe the **command**, never the workload it runs against.
`publish`/`deploy` once carried a `preflight: config-schema` trait that
made core walk a project's imports and infra markers to decide whether
an artifact core does not own had to exist first; contract 3 deleted it.
A task that needs another task's output declares a typed input port
instead — see [Typed producer requirements](#typed-producer-requirements).

## The verb registry

The registry lists the lifecycle verbs, the commands a language extension
declares to prepare a workspace or a project's config. It lists no development
verb and carries no default trait.

| Verb | Semantics | Default traits |
| --- | --- | --- |
| `workspace-fetch` | Download ecosystem dependencies for the workspace without running any of their code. Runs before every `workspace-install` on a hosted run. | — |
| `workspace-install` | Install ecosystem dependencies for the workspace. | — |
| `deps-upgrade` | Upgrade framework and tooling dependencies. | — |
| `config-extract` | Extract the project's config schema manifest. | — |
| `config-merge` | Merge config defaults from workspace dependencies. | — |

Every other verb carries zero traits unless the manifest, or a loaded [verb
vocabulary](#declaring-a-verb-vocabulary), declares them.

## Declaring traits

```json
{
  "commands": {
    "cloud-release": {
      "description": "Release to the cloud registry",
      "traits": { "sideEffects": "registry" },
      "run": [{ "id": "release", "task": "release" }]
    }
  }
}
```

A declared `traits` object **replaces the verb's default traits**
wholesale. Fields are not merged, and `sideEffects` is no exception: a
declaration that names none declares none. The replacement covers the [command
kind](#command-kinds) fields too: a `serve` command that declares
`requiresRunnable` must also declare `"workload": "serve"`, or it has no
workload. Per-step heaviness uses
`heavy` on the pipeline step:

```json
{ "id": "golangci-lint", "task": "golangci-lint", "heavy": true }
```

| Trait | Effect in the orchestrator |
| --- | --- |
| `heavy` | Worker tuning leaves the command's jobs CPU/memory headroom. |
| `requiresRunnable` | The command is skipped for `library` projects. |
| `injectPublishChannels` | The project's `publish: [...]` channels are auto-activated as boolean params. The publish task that serves a channel says so in its own [`declares.publishChannels`](02-commands-and-tasks.md#publish-channels). |
| `sideEffects` | `registry` or `cloud`: what the command mutates outside the workspace. Any side effect refuses a root Git does not manage and keeps the command's jobs on a task-scoped `--impacted` project; `registry` raises remote cache trust to at least `ci`. A command that declares no `sideEffects` has none. |

### Command kinds

Contract 11 adds four traits that say what the host reads from a command's
results and how the command runs, and two fields of a task's `batchable`
policy. The table gives the meaning each takes.

| Trait | Value | Meaning |
| --- | --- | --- |
| `kind` | `verification` | The command runs the project's verification. Its jobs produce the verification report and coverage, and a session that names it carries the spec gate. |
| `kind` | `criteria` | The command checks the project or the workspace against its criteria. A task scope keeps it when the scope names a task of a command that declares a kind, and its declared `spec-criteria.json` output is the criteria projection. |
| `kind` | `diagnostics` | The command's result is a tally of errors and warnings. |
| `kind` | `files` | The command's result is a count of produced files. |
| `workload` | `serve` | The command streams a workload until it is interrupted. |
| `workload` | `once` | The command streams a workload once and forwards its exit code. |
| `rewritesSources` | `true` | The command rewrites the source tree. A task's `declares.mutatesSources` is a different field and keeps its cache meaning. |
| `consumesReleaseSet` | `true` | The command binds a release set and an environment. |

A command without `kind` reports its status only. A command may declare a kind
and a workload together. No verb in the [verb registry](#the-verb-registry)
gives a kind, a workload or an effect: a [verb
vocabulary](#declaring-a-verb-vocabulary) declares them, as `@putnami/dev`
does for the development verbs.

A batchable task may describe its shared invocation
([batchable tasks](02-commands-and-tasks.md#batchable-tasks)):

| Field | Value | Meaning |
| --- | --- | --- |
| `batchable.kind` | `verification` or `diagnostics` | The per-project tally the batch scheduler rebuilds from the shared invocation's result. |
| `batchable.phase` | Lowercase letters, digits and hyphens, starting with a letter | The phase name of each project's rebuilt run. |

```json
{
  "commands": {
    "check": {
      "traits": { "kind": "diagnostics" },
      "run": [{ "id": "check", "task": "check" }]
    }
  },
  "tasks": {
    "check": {
      "kind": "command",
      "command": "acme-check",
      "batchable": { "tool": "acme-check", "kind": "diagnostics", "phase": "check" }
    }
  }
}
```

Strict validation refuses a value outside each vocabulary (see
[validation](04-validation.md#command-kinds-and-batch-policy)). A manifest that
declares any of the six fields requires CLI contract 11
(`CommandKindContract`) wherever it loads from, and the Go archive and npm
packagers stamp it 11. A CLI below 11 refuses it with "requires a newer
putnami" instead of planning a declared kind or workload as a plain command.

### Gated capability transport is not server authorization

Runner-scoped transport is explicitly enabled by a non-empty
`PUTNAMI_CLOUD_CAPABILITY_AFTER`. Only in that mode, the CLI captures and
removes both it and `PUTNAMI_CLOUD_TOKEN` from the process environment before
extension setup, discovery, hooks, runtime preparation, workspace probes,
cache providers, and jobs. The token stays in memory. It is never a task
parameter, plan or job context member, cache-key input, session field, or
output value. Runtime events and terminal results are redacted in memory before
they reach live renderers, session projection, or local/remote cache conversion;
the bearer is never registered in a persisted secrets list. A bearer found in
a JSON object key is removed rather than renamed (renaming could overwrite a
different member), and the protected result fails with
`sensitive.leak_detected`. A token without AFTER retains the historical ambient behavior
used by local Mac `publish` and `upgrade`. Once a non-empty AFTER contract is
captured, any manifest-owned copy of `PUTNAMI_CLOUD_TOKEN` is removed too; an
AFTER-only, half-configured runner therefore fails closed.

The framework-owned release-set coordinator is the sole pre-plan transport
exception. For both hosted CI and the historical token-only Mac path, it invokes
the current Putnami executable with fixed
`cloud release-set {resolve,put,advance}` protocol argv, not repository-selected
argv. Its explicit child environment is rebuilt from the scrubbed parent
environment with the exact captured bearer plus an internal marker bound to the
already resolved provider identity; AFTER stays removed. The nested CLI captures
and removes both values immediately. For `advance`, it also captures the private
`PUTNAMI_RELEASE_SET_PUBLICATIONS_FILE` path created by the framework and removes
that path from the ambient environment. This happens before pin handling, artifact installation,
bootstrap, hooks, discovery children, or runtime preparation. It parses the raw
fixed argv without workspace aliases, skips artifact/bootstrap mutation, and
grants the bearer only to the freshly discovered interactive job whose extension
name, version, and flat command exactly match the resolved reserved provider.
The publication path is reintroduced only for that exact granted provider job;
ordinary jobs receive neither it nor the bearer. The marker and AFTER never
reach that provider job. A missing or changed owner,
non-interactive binding, different command, non-absolute request path, or any
extra argv fails closed.
`resolve` may run before planning to pin the immutable channel head; `put` and
`advance` run only in the finalizer after global success and are not called for
dry-run. This exception does not grant a manifest job or hook the bearer and
does not reintroduce it into the parent process environment. Token-only local
publish/upgrade jobs outside this reserved child keep their ambient compatibility.

When the credential provider negotiates `publication-v1`, the coordinator
starts no nested CLI. The provider resolves, opens and releases over its own
session, each publication job packs into an outbox with no registry or cloud
credential, and the provider uploads each member over the same session with a
credential it holds itself
([CLI ADR 0076](../../../tooling/cli/doc/adr/0076-publication-uploads-leave-the-engine.md)).

The trusted runner must separately set `PUTNAMI_CLOUD_CAPABILITY_AFTER` to a
comma-separated command list. The production release runner uses
`lint,test,build,validate,validate-workspace`. This is runner-image control
data: the CLI captures it at the same boundary, never delivers it to a job, and
ignores a manifest job's attempt to define it.

After the final plan exists, the engine creates an in-memory authorization that
manifests cannot represent. Every `registry` or `cloud` job must have **all
planned leaf jobs of every listed command** as transitive `dependsOn`
predecessors — except a **release-set member publication**, which flows from
its own `package` chain; for it, the AFTER leaves gate the release-set stamp
(the same-session barrier, or the finalizer) instead (CLI ADR 0023). `runOn:
finally` steps are coordinator work, so they are excluded from the leaf set and
can neither prove nor block a gate. `serializeAfter` ordering does not count.
The scheduler grants the token only after those leaves **and every other
transitive functional predecessor of the protected job** have terminal
`success` results; a member publication needs only its own predecessors.
Missing commands or leaves, cycles, and any failed/skipped/canceled functional
predecessor all fail closed; `--continue-on-error` never carries a grant past
a failed predecessor. Direct job runners and adapters
receive no grant. Modes which execute no child (`--plan` and ordinary dry-run
previews) construct no authorization and therefore cannot grant a token.

This is still capability transport, not a sandbox or the final authorization
boundary. Repositories control manifests, including traits, commands, and DAG
edges. CI must supply only a run-, workspace-, and resource-qualified
capability with the minimum server-enforced scopes. Under the current tenancy
invariant, one repository is one workspace and one CI client: the issuer binds
that client to the exact repository and workspace server-side; neither an
environment variable nor repository manifest chooses the workspace. The
capability also binds the run and source SHA. Its expiry must cover the
authoritative CI deadline plus operational margin; the CLI deliberately treats
the capability value as opaque and does not assume OAuth, `dcr1`, or another
credential format, nor guess a shorter TTL. The issuer must support
terminal/cancel revocation through token introspection or `jti`. Never put a
broad human token in CI. Server authorization remains authoritative even if a
repository forges plausible gate jobs or edges.

## Declaring a verb vocabulary

An extension can give meaning to verbs that other extensions run. Its
`verbs` section lists those verbs in the order help shows them:

```json
{
  "name": "@acme/dev",
  "verbs": [
    {
      "name": "build",
      "description": "Compile sources into runnable or distributable outputs.",
      "aliases": ["b"],
      "related": ["test", "package"]
    },
    {
      "name": "publish",
      "description": "Push packaged artifacts to registries.",
      "traits": { "injectPublishChannels": true, "sideEffects": "registry" }
    }
  ]
}
```

| Field | Required | Meaning |
| --- | --- | --- |
| `name` | yes | The command name: lowercase letters, digits and hyphens, starting with a letter. |
| `description` | yes | The one-line description that help and completion show. |
| `aliases` | no | Short names that resolve to the verb. |
| `traits` | no | The default traits of every job of the verb whose command declares none. |
| `related` | no | The commands `putnami help <verb>` suggests, in order. |
| `supervisor` | no | A command of the same manifest, other than the verb, that runs the verb typed alone. See [A verb's supervisor](#a-verbs-supervisor). |

A vocabulary adds no job. The jobs of a verb stay the commands each extension
declares under that name, so a vocabulary changes a plan only through the
default traits of its verbs. The one thing a vocabulary runs is a verb's
supervisor, and only for the verb typed alone.

The CLI reads the vocabularies of the loaded extensions:

- **Merge.** The vocabularies merge in extension-name order, each in its
  declared order. The first declaration of a verb wins whole: its
  description, aliases, traits and related commands. A second vocabulary
  that declares the same verb draws a warning that names both extensions.
- **Help.** Help lists the merged verbs first, then the core's job commands
  the vocabulary does not name. Inside a workspace, help lists a verb only
  when a loaded extension declares a command of that name, as it does for
  every job command. `putnami help <verb>` suggests the verb's `related`
  commands instead of the core's.
- **Aliases.** A command name resolves through the vocabulary's aliases
  first, then the core's built-in aliases, then the workspace's. A workspace
  alias of the same name hides a vocabulary alias, with a warning. A
  workspace alias named like a built-in alias never applies, so it hides
  nothing. The CLI drops an alias that an earlier verb claimed, or that
  names a verb, a command or command group of a loaded extension, or a
  command of the core catalog, such as `help` or `deploy`. `putnami impact-plan` resolves the same
  aliases. A provider process, the CLI an extension starts, resolves no
  vocabulary alias, as it resolves no workspace alias.
- **Completion.** Completion offers the merged verbs with their
  descriptions, and their aliases.
- **Default traits.** A job whose command declares no `traits` takes its
  verb's `traits`. When the verb declares none, the job has zero traits. A
  command's own `traits` replace the verb's wholesale, side effects included.
  A vocabulary gives a verb any valid side effect, or none: the
  [verb registry](#the-verb-registry) lists no development verb, so it
  constrains none.

Without a loaded vocabulary, help, aliases, completion and traits come from
the core alone, as before.

### A verb's supervisor

A verb may name its `supervisor`: a command of the extension that declares the
verb, which runs the verb's invocation
([ADR 0023](adr/0023-a-verb-may-name-its-supervisor.md)). `@putnami/dev`'s
`serve` verb names `serve-up`, which starts the whole system.

```json
{
  "name": "@acme/dev",
  "verbs": [
    { "name": "serve", "description": "Serve the system.", "supervisor": "serve-up" }
  ],
  "commands": {
    "serve-up": { "traits": { "workload": "serve" }, "run": [{ "id": "up", "task": "serve-up" }] }
  }
}
```

- **Its declarer's.** The verb's declarer is the first vocabulary that declares
  it, in extension-name order, so a verb has at most one supervisor. A later
  vocabulary's supervisor for the same verb never applies.
- **The verb typed alone.** `putnami <verb>`, with its flags and its
  selection, runs the supervisor's command once, as the CLI runs an
  interactive subcommand of a group: in the workspace root, uncached,
  inheriting the terminal, with the job context of an interactive launch.
  The flags it accepts are the supervisor's own and those of every job of the
  verb; any other is a usage error. The preview flags follow the interactive
  rules: `--plan` is refused, and `--dry-run` reaches the supervisor only when
  its own command declares a `dry-run` flag, whatever the verb's jobs
  declare. `--impacted`, whatever the preview flags, a placement off this
  machine (`--where`) and a selection that matches no project are refused.
  The resolved deployment profile (`dev` unless `--profile` names another)
  reaches the supervisor as the `profile` param, for the member runs it
  starts.
- **No relaunch.** The launch sets `PUTNAMI_SUPERVISOR` to the verb in the
  supervisor's environment, no planned job carries it, and a run of that verb
  that inherits it without `--serve-env` is refused, so a supervisor never
  starts itself again.
- **Everything else plans the verb.** The verb combined with other commands
  (`build,serve`), a supervised member run (`--serve-env`) and a workspace
  that disables the declarer or its supervisor command plan the verb's jobs
  through the engine, as without a supervisor. A member run a supervisor
  starts is such a run.
- **What it supervises.** The launch's job context carries `supervisor`: the
  verb and the `serveable`, `selected` and `excluded` project ids the CLI
  resolved, and each generated client among `workspaceProjects` names its
  `boundProvider` (see the [job protocol](../../job/README.md)).

Strict validation refuses a supervisor that is not a command name
(`invalid-verb-supervisor`), and one that names the verb itself or no command
of the manifest (`unknown-verb-supervisor`). A manifest whose verb names a
supervisor requires CLI contract 33 (`VerbSupervisorContract`) wherever it
loads from; the packagers stamp it 33, and a CLI below 33 refuses it with
"requires 33 for a verb that names its supervisor". A workspace whose loaded
vocabulary names no supervisor runs every verb as before.

Strict validation checks the section when it is present:

| Rule | Code |
| --- | --- |
| The section lists at least one verb. | `empty-verbs` |
| Each verb has a name and a description. | `required-field` |
| A name is lowercase letters, digits and hyphens, starting with a letter. | `invalid-verb-name` |
| A name appears once. | `duplicate-verb` |
| An alias is letters, digits and hyphens, starting with a letter. | `invalid-verb-alias` |
| An alias appears once, and names no verb, command or command group of the manifest. | `duplicate-verb-alias` |
| `traits.sideEffects` is `registry` or `cloud`. | `invalid-enum` |
| `traits.kind` is `verification`, `criteria`, `diagnostics` or `files`, and `traits.workload` is `serve` or `once`. | `invalid-enum` |
| A related command is a path of lowercase words, other than the verb itself, and appears once. | `invalid-verb-related` |
| A supervisor is a command name, other than the verb, of a command the manifest declares. | `invalid-verb-supervisor`, `unknown-verb-supervisor` |

A manifest that declares only a vocabulary is complete: it needs no command,
provider or agent content. Declaring `verbs` requires CLI contract 9
(`VerbVocabularyContract`) wherever the manifest loads from, because its
default traits change how other extensions' jobs are planned. A CLI below 9
refuses the manifest with "requires a newer putnami". The Go archive and npm
packagers validate the vocabulary and stamp the manifest 9, a vocabulary-only
manifest included (see [validation](04-validation.md)). A vocabulary whose
traits declare a [command kind](#command-kinds), a workload or an effect
requires contract 11 instead, and the packagers stamp 11.

## Typed producer requirements

A command whose task needs an artifact another task produces states it
on the **task**, not as a trait:

```json
{
  "tasks": {
    "cloud-publish-config": {
      "inputs": {
        "schema": { "from": "task" }
      }
    }
  }
}
```

A `from: "task"` port that is not `optional` is a hard requirement. The
consuming pipeline step must bind it to a producing step with `with`,
and that producer must survive into the plan; otherwise planning fails
with both identities — the consumer job key, its extension and task, the
port name, and the producer step that is missing. `"optional": true`
means the consuming task handles absence itself (a workload with no
config blocks, a project that produces no schema).

This is what replaced the `preflight: config-schema` trait: core never
inspects a workload's sources to guess whether an artifact is required,
because the manifest says so.

## Standard flag vocabulary

These flags converged across the language extensions by imitation; they
are now the canonical names and types. An extension implementing the
matching behavior must use these names so workflows transfer across
languages:

| Flag | Type | Verbs | Meaning |
| --- | --- | --- | --- |
| `--fix` | boolean | `lint`, `format` | Apply fixes instead of only reporting findings. |
| `--coverage` | boolean | `test` | Collect coverage and emit the coverage payload/artifacts. |
| `--coverage-threshold` | number | `test` | Fail the job when coverage falls below this percentage; implies `--coverage`. |
| `--timeout` | number (ms) | `test` | Per-test timeout. |
| `--update-snapshots` | boolean | `test` | Refresh recorded snapshot files. |

Per-verb outputs are equally standardized — see the runtime protocol's
typed payloads (`protocols/runtime/schemas/payloads.json`):
test/coverage/lint summaries in result data, per-issue lint
diagnostics, binaries as `binary` artifacts.

## The `deploy` contract

No extension implements `deploy` yet; this is its specification so the
first implementation conforms instead of defining the convention by
accident:

- **Inputs.** The workload's aggregated infra manifest
  (`.gen/requirements.json`, see `protocol/infra`) and the version
  metadata from the job context (`protocol/job`). `deploy` consumes the
  aggregated manifest — it must not re-derive requirements from source.
- **Ordering.** Depends on `!publish` so deploy waits for every publish job in
  the current session. `publish` itself is the release gate and depends on
  `!lint`, `!test`, `!build`, and `!package`.
- **Schema dependency.** A deploy task that needs the workload's
  extracted config schema declares it as a typed `from: "task"` input
  port and binds it to the producing step. Core does not inspect the
  workload to decide whether the artifact is required.
- **Side effects.** `cloud`. Never cached; re-running converges, it
  does not duplicate.
- **Readiness.** A deploy is complete when the workload's operational
  endpoints (see `protocol/platform`) report ready: poll `/readyz`
  until 200 or a timeout, and report failure with the envelope's
  failing checks.
- **Output.** Emit one `artifact` event per deployed unit (kind
  `deployment`) and a `result` whose data carries the environment,
  workload, and version deployed.
