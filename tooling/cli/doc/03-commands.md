# Commands Reference

> **The command list itself is generated, not written here.**
>
> ```bash
> putnami help                 # categorized command list with global flags
> putnami help <command>       # one command: usage, subcommands, flags, examples
> putnami help --markdown      # the full reference as Markdown
> putnami help --man           # the full reference as a man page
> ```
>
> Every command surface — help, man, Markdown, shell completion, structured
> help — is derived from a single command catalog
>. A hand-maintained
> table restating it in this file would be a second vocabulary that drifts, and
> the ones that used to live here did. This document covers what the catalog
> cannot carry: the concepts, and the behavior behind each command.

The CLI provides two categories of commands: **job commands** provided dynamically by extensions, and **structured commands** with fixed subcommand trees.

Flags go after the full command: `putnami <command> [subcommand] [options]`. The parser refuses a flag before the command word, between a command and its subcommand, built-in or from an extension, or before a word of the command that `help` describes, with a usage error that names the flag; it never runs the default subcommand, or prints the top-level help, in place of the command typed after the flag. `--help`, and `help --man` or `--markdown`, still print help or the reference.

## Job Commands

Job commands are provided by extensions and operate on workspace projects: an
extension's manifest declares which commands it serves, so the set a workspace
has depends on the extensions it installs. `build`, `test`, `lint`, `serve`,
`run`, `format`, `package`, `publish`, `deploy`, `generate` and `validate` are
the development verbs: `@putnami/dev` declares them, and the language
extensions, which depend on it, run them. The core CLI declares none of them.
Inside a workspace, `putnami help` lists the commands the workspace's loaded
extensions declare, with the aliases of their verb vocabulary, then a
`Commands (from extensions):` section with one row per command group of those
extensions and its description. A group named like a core command is not
listed, because the core answers that name first; a group named like a flat
extension command is listed once, as the group. `putnami <group>` with no
subcommand runs the group's default subcommand, and a group without one prints
its help. When the default declares positionals, a word that names none of the
group's subcommands runs the default with that word as its first argument, so
a project named like a subcommand is addressed by its id. Shell completion
offers the groups and their subcommands, the project ids after a group whose
default takes a `project`, and not the flat commands a group carries, which
fail when typed directly. Outside a workspace, `putnami`, `putnami help` and
`putnami --help` print a short start help instead, under 1.2 KB: what Putnami
is, `putnami init <project>` with its default template, `--template` with the
templates of each starter, `putnami help --all`, which prints the full help
there, and the `--credential-fd` line, whose custody level a hosted launcher
reads from a pinned CLI's help; that full help lists none of these, and says
how to add an extension. A command that no
loaded extension declares is a usage error (exit code 2) in every entry point,
help included.

Job commands support the full set of project selection and execution flags described below.

### Multi-Command Execution

Multiple commands can be run in a single invocation using comma separation:

```bash
putnami lint,test,build --impacted
```

All commands share the same project selection and execution flags. They run sequentially in the order specified. If a command fails and `--continue-on-error` is not set, subsequent commands are skipped.

A flag you write carries one value to every command of the list that declares it, and each command applies it under its own declaration: `putnami test,build --types` sets `types` to true for both (`test` type-checks, `build` runs only its type-declarations phase), while `putnami test,build` leaves each at its own default (`test` type-checks, `build` transpiles and generates declarations). Two declarations conflict only when the flag cannot be read the same way by both, because their type, accepted choices or short alias differ, never because their defaults do. The command is then refused with the commands to run apart.

Outside CI, a text run of a command without side effects or workload (so not `publish`, `deploy` or `serve`) that failed only because a committed generated output, such as a provider's `schema/openapi.json`, drifted runs the same command line once more on the refreshed files, so the selected clients generated from that contract are regenerated and their consumers checked in one command. It holds when the drift is the run's first failure. `--fail-on-drift`, machine output and CI keep the failure. See [Job execution](04-job-execution.md).

### Preview a run: `--plan` and `--dry-run`

`--plan` and `--dry-run` print the plan and run no task. `--plan` is the
pure dependency plan. A `--dry-run` table also says what the run would do
with each task on this machine's cache:

```text
  app
    build~gen                       MISS
    build~build                     UNKNOWN: depends on app build~gen  [deps: /app:build~gen]

  2 jobs  ·  1 edges  ·  1 projects
  cache: 1 miss · 1 unknown until an upstream task runs
  by command: build 2
```

- `HIT`: the local store holds the task's entry at the key the run computes,
  so the run serves it. `HIT (failure)` is a recorded failure the run replays.
- `MISS`: the store holds nothing the run would serve at that key, so the run
  executes the task.
- `UNKNOWN: depends on <task>`: something the run does first may change what
  this task's key reads, or for a source-bound task where its entry is looked
  up: a planned task that writes a file the key reads, an artifact the key
  folds or a file of a source-bound task's project, and that is not a hit
  whose restore leaves the tree as it stands; or the build stamps the run
  rewrites before it keys anything. The key is known only once that ran.
- `NO-CACHE`: the task cannot use the cache, or `--no-cache` bypasses it.

The keys are computed by the function the run uses, from the tree as it
stands, and the store is read without being written, stamped or created.
Like the plan itself, keying may ask an extension to resolve its input
selectors and read Git; it starts no task. The remote cache is not asked,
so a task a remote cache would serve reads `MISS`. A task whose dependency
fails, a replayed failure included, is labelled by its own key although the
run does not reach it. The cost is the run's key computation, a few seconds
on a plan of a few hundred tasks. Machine output (`--output json|jsonl`)
carries the plan without the cache column.

### Package with no channel on

A packaging command, one whose traits inject the publish channels and declare
no registry side effect, such as `package`, offers channels: the boolean flags
its steps are planned on (`--docker`, `--npm`, `--archives`, `--go`,
`--deployment`, `--crates`, by extension). A channel is on when its flag is
passed, when the project's `putnami.json` sets it under `options.package`
(`"options": {"package": {"docker": true}}`), or when its `publish` list names
it. An image project's `options.package.image` turns its image step on the
same way. With every such step off, the command packages nothing:

- A project that a `--projects` entry or the positional target spells (its
  name, ID or path, or `.` inside it) fails the run with exit 2, before
  anything runs, and the message names `options.package.<channel>` and the
  flags.
- A project another selection reached (`--all`, `--impacted`, a glob, an
  alias, a watch iteration) gets a `plan.package_channels_off` warning with the
  same hint, on stderr and in the envelope's `workspaceWarnings`, repeated
  after the run unless `--quiet`. The exit code is the run's own, so a
  workspace-wide gate keeps passing.

A packaging job that offers no channel, such as one that always writes its
release-set member, packages whatever its steps make, so a project it matches
is never refused.

### Publish and `--dry-run`

`putnami publish` pushes packaged artifacts to registries (`sideEffects: "registry"`); a project's declared `publish` channels auto-activate the matching steps, so `--npm`/`--go`/`--docker` flags are rarely needed.

`putnami publish --all --dry-run` is special-cased: instead of the plan-only preview `--dry-run` means everywhere else, the publish jobs **execute in their own declared dry-run mode** — each publisher prints the artifact set it would push (registry, name, version, tags) and the run ends with the aggregated `Artifacts: … (dry run)` summary. A dry run writes nothing to a registry. It reads: each publisher asks its registry whether it already holds the member at the planned version (see [Registry checks](#registry-checks)). Two guarantees make that safe:

- A task whose traits declare side effects but whose manifest does **not** declare a `dry-run` flag is excluded from the plan (loudly, with its dependents) — an extension that cannot interpret the param can never publish for real under `--dry-run`.
- The synthesized `dry-run` param is part of cache and run-marker keys, so a dry-run publish never satisfies a lookup a real publish would have written.

Side-effect-free dependencies (`package~*`) still run — dry-run output is computed from real local artifacts, and the cache makes them cheap. `--plan` remains the pure DAG preview. Only the exact single-command form opts in: a mixed list such as `putnami build,publish --dry-run` keeps preview semantics.

#### Registry checks

A registry refuses to overwrite a published version. A dry-run publish
therefore asks each target registry, with GET or HEAD requests only, whether it
already holds each member at the version the publish would write. Each request
carries the credential the real publish asks for: the host-only credential
seam carries the registry host and nothing else, so the cloud decides what the
credential grants. A public member needs no credential: when none resolves,
the request is anonymous.

When every job has ended, the CLI prints one report on standard error:

```text
putnami: publish --dry-run registry checks
  conflict    npm @acme/widget@2.0.0 at https://registry.npmjs.org: the registry already holds this version with another digest; the real publish cannot overwrite it
  unverified  go example.com/mod@v2.0.0 at https://go.example.com: the registry could not be reached: connection refused
  reused      oci acme/api@2.0.0 at registry.example.com: the registry holds the same digest sha256:…, so the publish reuses it (compared with the image the last `package` staged; re-run `package` if the source changed since)
  absent      3 member(s) are not in their registry: the publish uploads them
  warning: publish will move tag 2.0.0 of acme/worker on oci.putnami.dev from sha256:… to sha256:…
```

| State | Meaning | Dry run |
|-------|---------|---------|
| `absent` | The registry does not hold the version. | Passes. |
| `identical` (printed `reused`) | The registry holds the version with the same content digest. The publish reuses it. When the compared artifact is one the last `package` staged, the line names it. | Passes. |
| `tag-move` (printed as a warning) | The managed registry `oci.putnami.dev` holds an image's version tag at another digest. The publish moves the tag to the image it builds. On any other registry the same answer is a `conflict`, because that registry may refuse the move. | Passes. |
| `conflict` | The registry holds the version and the real publish cannot reuse it: the digest differs, the dry run has no artifact to compare, or the registry may have released the version, which the publisher refuses. The reason says which. | Fails. |
| `unverified` | The registry gave no usable answer: no network, a timeout, a 401 or 403, a server error. | Fails. |

A dry-run `package` builds no artifact for some publishers. Under a release-set
plan such a publisher compares with the artifact the last real `package` left;
with none, the conflict names the remedy: run `putnami package` for the project
without `--dry-run`, then the dry run again.

The run exits non-zero when any check is `conflict` or `unverified`, and when
a probe under a release-set plan speaks about a member the plan does not select
or at another version than the planned one. The failure names every such
member, its registry and its version, so one dry run shows every conflict of
the release. With `--output=json`, the failed row of the run also carries one
error diagnostic per such member. A dry run without network access fails as
`unverified`: it never passes without an answer.

The report also prints warnings, which do not fail the run:

- `publish will move tag …`: a `tag-move` on `oci.putnami.dev`, with the
  registry digest and the local one, or `the image this publish builds` when
  the dry run has no image.
- `not probed`: under a release-set plan, a selected member whose publisher
  reported no check, with the publisher and the publish step, or with the
  statement that the publish route is unknown.
- An `absent` answer obtained without a credential. A registry answers such a
  request for a private member as it does for a missing one. Sign in and run
  the dry run again to confirm.
- No publish step reported a check, for a publish without a plan.

A dry run without a credential reads anonymously. A private registry that
refuses the read fails the dry run as `unverified`.

`--quiet` keeps the failures and the warnings.

### Publish to a release-set channel

The release-set namespace comes from `distribution.namespace` in `putnami.ci.json`.
It can differ from the workspace name: resolve, publication and channel expectations
all use that declared provider identity. Without a declared namespace, the workspace
name remains the default. Native package coordinates keep their own declared names;
the provider still checks publication authority.

`putnami publish --channel <channel>` names the channels the release-set coordinator advances. Several are allowed: `--channel canary,staging` measures impact against the **first** head and advances every listed channel to the same snapshot in one transaction. Every name must be portable (`^[a-z0-9][a-z0-9._-]{0,63}$`), and a channel the repository declared `protected` in `putnami.ci.json` is refused before any provider call — only a user moves a protected channel, with the release-set provider's channel command.

`putnami publish --baseline-channel <channel>` names one channel the publication **reads and never advances**. It is the head impact is measured against when the first channel of `--channel` has no head yet: the first push of a pull request advances an empty `pr-7` and measures against `canary`, so it republishes what the branch changed instead of the whole workspace, and `canary` — which belongs to `main` — is not moved. As soon as the advanced channel has a head of its own, that head is the baseline again and the flag changes nothing. The name is portable like any channel, must not be one of the channels `--channel` advances, and requires both a channel to publish and `--impacted`: a publication that advances nothing falls to the legacy per-package path where no head is read, `--all` republishes everything by definition, and a tagged publish releases its whole version line. Each of those is refused rather than ignored, the way the document half refuses a `baseline` on a rule that publishes nothing. A protected channel is a valid baseline, because protection forbids advancing a channel, not reading it. The one resolve of the publication names the advanced channels plus this one, so 16 advanced channels leave no room for a baseline and the flag is refused at parse time. The rule that renders it in CI is `rules[].baseline` in `putnami.ci.json`; `--baseline` remains the global git ref `--impacted` resolves against, which a release-set publish never uses (D16).

`putnami publish --inherit-channel <channel>` names one channel the publication **reads, never advances, and inherits from** whatever the advanced channels hold. It serves a publication stacked on another one that is not released yet: commit C2 is built on C1, C1's set sits on a staging channel `stage-1`, and `canary` still holds the set of C1's parent. `--impacted --channel canary --inherit-channel stage-1` measures impact against `stage-1`'s head and inherits every unchanged member from it, so the set carries C1's artifacts for what C1 changed, and releasing C2 after C1 keeps them. Each advanced channel still moves by compare-and-swap from its own resolved head. The inherit channel comes before the first channel's own head and before `--baseline-channel`; when both are named, the baseline channel is resolved but never used. When the inherit channel has no head the publication fails with a usage error, because the set it asks to stack on does not exist. The name is portable, must not be one of the channels `--channel` advances or the `--reuse-channel`, counts toward the same bound of 16 resolved channels, and requires a channel to publish and `--impacted`: `--all` and a tagged publish are refused, like `--baseline-channel`. The session reports `selection.baselineSource` `release-set-inherit-channel`, and the plan handed to extensions names the channel as `inheritChannel`.

`putnami publish --reuse-channel <channel> --reuse-source-revision <commit>` names one more channel the publication **reads and never advances**: one whose head may already carry the artifact of a member this run selected. When it does, with the same selection fingerprint and built at that commit, the run releases that artifact instead of building and uploading it again: after a pull request publishes `pr-7`, the `main` publication of the merged tree runs `--channel canary --reuse-channel pr-7 --reuse-source-revision <final head>` and releases the pull request's artifacts into `canary`. The runner states the commit: the source revision the run of the pull request's reviewed final head recorded, which is the merge commit when the pull-request run builds one. Any other value matches no record and reuses nothing. A pull-request channel also carries records it inherited from earlier pushes, so a member is reused only when its record on the reuse head has exactly that source revision, and a record an earlier push published is built instead: only artifacts the run of the reviewed final head built are reused. The two flags go together: a reuse channel without `--reuse-source-revision`, a revision without `--reuse-channel`, or a value that is not a full 40-hex commit is a usage error before anything is packaged; the value is trimmed and lowercased like `PUTNAMI_SOURCE_REVISION`. The reuse channel never selects a member and is never the baseline: the run measures impact against `canary` exactly as without the flag, and only then looks in the reuse head for each member it selected. A member is reused when the reuse head's record has this run's fingerprint, when its version sorts strictly above the member's version in the baseline head and in every advanced channel's head, so no channel moves backwards, and when its version is this run's candidate version except for the commit-derived ordered suffix. A reused member whose recorded dependency versions are not the versions the set ends up with is built after all, and so are its dependents in turn. A reused member keeps the reuse head's version, digest, dependencies, fingerprint, platforms and frameworks, records this commit as its source revision and the tree a member this run builds records (none on a dirty checkout or without `distribution.memberSourceTree`), and plans no package or publish job. Its artifact is trusted as far as an inherited member's is, so name a reuse channel only when its writers are trusted like those of the channel you advance. The name is portable, differs from every `--channel` and from `--baseline-channel`, counts toward the same bound of 16 resolved channels, and requires a channel to publish and `--impacted`; `--all` is refused. A tagged publish checks the pair, then ignores it and prints one notice line, because the tag republishes its version line at the tag's version, which no other channel carries; a runner may pass the flag on a branch that also gets tagged. The session reports what the plan reuses under `selection.reuse`, with the reuse source revision as `sourceRevision`, which a dry run or a failed release records too ([Distribution ADR a-publication-may-reuse-a-member-another-channel-published-with-the-same-fingerprint](../../../protocols/distribution/doc/adr/a-publication-may-reuse-a-member-another-channel-published-with-the-same-fingerprint.md)).

Every selection is accepted. The coordinator, not the flag, decides which members are republished:

| Selection | What the coordinator does |
|---|---|
| `--impacted --channel <c>` | Resolves every listed head once — plus the `--baseline-channel`, `--inherit-channel` and `--reuse-channel` heads, when they are named — republishes every member whose **selection fingerprint** differs from the baseline head's record plus every member that depends on one, inherits every unchanged member from that head, and advances each **listed** channel by compare-and-swap from its own resolved ref. A member the head does not know is new and is published. |
| `--all --channel <c>` | Resolves every listed head once, republishes **every** member, and advances each channel from its own resolved ref. This is the manual full-republication lever: it never depends on what a head recorded. |
| a tagged commit | HEAD carrying a release tag of its line (the line's pattern with a `MAJOR.MINOR.PATCH` version) publishes that line as one cohort: every member of the line, at the tag's version, plus an immutable channel named after the tag in the portable encoding (`ts/v0.3.0` becomes `ts-v0.3.0`). No selection flag and no `--channel` is needed, and a dirty tree is refused. With several tags on HEAD, `--scope <line>` names the one being released. Without `--channel` there is no head to inherit from, so the set carries every member, those of other lines at their own line's version. Publish first, then push the tag by name: do not rely on a pushed tag to publish. |

An empty channel resolves to a null head: every member is selected and that channel's release expects no head, unless `--baseline-channel` names a channel that does have one, in which case the unchanged members are inherited from it and only the changed ones are republished. There is no bootstrap mode.

Impact is measured against the channel head, never against a git baseline. A member's **selection fingerprint** is derived from the deterministic execution key of its declared package step with the embedded version omitted, whether or not that task permits cache restoration: a change to the sources, to the packager (its implementation, not a version-only rebuild; see [Extension Implementation](10-caching.md#extension-implementation)), to the toolchain, to a task contract, or to any upstream task moves it, and nothing else does. The run's selection reports `baseline: <head id>` with source `release-set-head`, `release-set-baseline-channel` when that head came from `--baseline-channel` rather than from the channel being advanced, or `release-set-inherit-channel` when it came from `--inherit-channel`, so a run that follows several skipped CI builds publishes exactly the members whose recipe changed since the head it names.

Members are keyed by `(ecosystem, coordinate)`, not by project: one project yields one member per publication it actually configures, so a project can publish an npm package and an image and appear twice in the same snapshot, while a Docker-only service contributes no accidental Go or npm member. Which ecosystems exist is not a CLI constant — each installed extension declares its own profile in `putnami.extension.json`, and `oci` is declared by the extension SDK. The metadata envelope retains which extension declared each member plus its exact package and publish steps; that extension supplies the jobs even when it only `uses` a shared profile owned elsewhere. Before execution, the coordinator requires both declared steps for every selected member and removes the publish step of every sibling member the plan did not select, so reconciliation never discovers an accidental registry write after it happened. An unselected sibling's package step is local preparation: it is removed only when nothing the plan keeps still depends on it, so a build step that shares that node with another member of the same project keeps its input.

`putnami publish --visibility <internal|private|public>` fills the per-publication level of the inheritance chain. Every other level — the repository level, the level of each registry, the level a stable or pre-release version takes, and the level a member selector confers — is read from `distribution` in `putnami.ci.json` and carried to the provider as declared. A project may also state its member level in its own `putnami.json`, or inherit it from its scope, with `"distribution": {"visibility": "public"}`; that declaration wins over the `members[]` rules, and `publish` refuses a rule that disagrees with it (see [Distribution visibility](05-configuration.md#distribution-visibility)). The CLI computes no visibility; the provider resolves the chain per member and never narrows a level already resolved.

`distribution.registries.<ecosystem>.mirror.to` requests a copy to an external registry, for example `https://registry.npmjs.org` or `docker.io/putnami`. `publish` captures these destinations with the visibility policy and carries them in its single release request, even when the set is already current, but only for an ecosystem whose every member in the released set carries a release version (no prerelease part): a `canary` or pull-request publication, whose members carry prerelease versions, requests no copy, releases its channels and prints which member withheld the destination. A release of one line therefore copies nothing while another line of the same ecosystem sits at an untagged version. The provider authorizes the destinations and durably records copies of members whose stored visibility is public. Credentials belong to the provider's registry configuration; destinations cannot include credentials, a query or a fragment. Release success confirms acceptance, while external copy completion is asynchronous. Removing a destination from the policy creates no further copy intent and does not cancel work already accepted.

The channels are resolved exactly once and never again. The run's `data.releaseSet` outcome carries the exact `{id, digest}` and the head each channel now points at, with its generation. A compare-and-swap conflict on **any** channel writes nothing on any of them: the publication fails naming every head whose observed ref differs from the expectation, and re-running the publish plans against the current heads. A plan that selects nothing still releases: the provider answers `already-current` and the outcome names the unchanged heads.

A credential provider that negotiates `publication-v1` takes the release-set provider's place: it resolves and releases over its session, and it uploads every npm, Go module, OCI and Put registry member the engine sends it over `uploader-v1`; see [`--providers`](#credential-provider---providers).

Without a release-set provider, `putnami publish --all` still publishes every member to the registries the workspace declares, with git-derived versions. `--channel` is refused.

### Promote and roll back

Promotion and rollback are the same gesture: move a channel to a release set that already exists. Neither runs a publisher, a build, or a checkout. The core CLI has no command for it; the release-set provider owns the move. `putnami channel …` and `putnami ci …` exit with a usage error unless an installed extension declares that root; [Commands that left the core CLI](../../doc/02-cli.md#commands-that-left-the-core-cli) lists where each one moved. With Putnami Cloud:

```bash
putnami cloud channels set latest --from canary          # promote the head canary points at
putnami cloud channels set latest --from rs_<64 hex>     # roll back to an exact snapshot
putnami cloud channels status --wait 2m                  # poll until every registry applied its head
```

### Deploy an environment

`putnami deploy --env <name>` synchronizes a declared environment. The environment is declared once, under `envs` in `putnami.ci.json`, and names the channel it follows:

```bash
putnami deploy --env prod                    # synchronize on the head of the channel prod follows
putnami deploy --env prod --tag api          # only the workloads carrying the api tag
putnami deploy --env prod --release rs_<64 hex>   # synchronize on one exact snapshot
```

The channel is resolved once for the whole environment, so two workloads can never converge on two different reads of it. `--release <rs_id>` replaces that read with one exact immutable set.

Which workloads belong to the environment is the intersection of the run's own selection (`--projects`, `--tag`, `--impacted`) with the environment's `workloads` rules. Rules apply in declaration order, **first match wins**, and each may override the environment's channel, rollout, or constraints; a workload no rule selects is not part of the environment at all. An environment that declares no rule takes every selected project at its own values.

Each selected deploy task receives the set ref and the members of that set its own project published: its `oci` image, and the `put` configuration and migration members published beside it. The CLI carries that contract and executes none of it — the backend applies migrations forward, then the configuration, then the image switch, refuses a rollback behind migrations that are neither reversible nor compatible, and performs any progressive rollout with its hosting provider's own means.

A deploy that shares a session with a publish keeps the release barrier: every publication finishes, the set is released, and only then does the deploy run, synchronizing on the snapshot that publish just released. `--release` is therefore refused in that combined session instead of being silently ignored; use it with a deploy-only command to select an older immutable snapshot.

An environment is a state a channel is followed into, so `deploy --env` needs a release-set provider. Without one it is refused rather than deploying whatever the last build left behind.

The command's declared traits decide all of this, not its name. A command binds the release set when its loaded jobs declare the `consumesReleaseSet` trait, which `@putnami/dev` gives to `deploy`. Only such a command takes the environment, narrows strictly under `--impacted` with a `--channel`, and waits for the release barrier beside a publish. A `deploy` whose traits do not declare it runs as an ordinary command, and warns that `--env` and `--release` are undeclared unless one of its tasks declares them.

## Structured Commands

Usage lines, subcommands, flags and examples for each command below are
generated: run `putnami help <command>`. The sections here describe the
behavior that a usage line cannot state.

### `impact-plan`

Emit the impacted plan of a checked-out commit range for the commands you name:

```bash
putnami impact-plan test,build --base origin/main --output=json
```

It is the document an extension reads to learn the changed files, the impacted
projects and the planned tasks of a change without importing the CLI. It
rejects dirty trees, a non-checked-out `--head`, and a base that is not an
ancestor of HEAD, and needs no repository remote. The command list is one
positional argument, comma-separated, with aliases resolved; a command named
twice, an alias that expands to several commands, and a command that no
extension of the workspace declares are refused. A consumer that needs a
ChangePlan projects one from this document with `ChangePlanFromImpactPlan`.
See [Impact Plans](17-impact-plans.md).

### `projects`

Inspect and manage workspace projects.

```bash
putnami projects list                       # List all projects (name, path, type, tags)
putnami projects describe <name>            # Full project details
putnami projects create                     # Scaffold a new project from a template
putnami projects sync                       # Sync project references with workspace
putnami projects tag <name> <tag>           # Manage project tags
putnami projects owner <path>               # Projects that own a workspace-relative path
putnami projects deps <project>             # Dependencies, or with --dependents the dependents
putnami projects why <from> <to>            # Why a change to <from> impacts <to>
```

`projects list`, `projects describe`, `projects owner`, `projects deps` and `projects why` support `--output=jsonl` for structured output.

On a workspace with no index (`.putnami/workspace-index.json`, which is not
committed), a project without a `putnami.json` takes its name from authored
config alone, so `projects list` and `projects describe` can show a different
name than they show once the index exists. Both commands write the warning that
the engine commands write (`putnami: warning: no workspace provider view ...`) to
stderr. `--quiet` hides it. Run `putnami projects sync` to build the index.

With `--output=json` or `--output=jsonl`, the result envelope also lists each
load warning in `workspaceWarnings`, with its stable code (for example
`workspace.provider_view_unavailable`) and its message, under `--quiet` too.
The `data` payload does not change. See
[the result contract](../../../protocols/cli/doc/02-result-v2.md#workspace-load-warnings).

`projects tag`, `scopes list` and `workspace describe` write the same warning
under the same rules; `scopes list` and `workspace describe` also put it in
their envelope. `projects sync` reports the state itself and writes no separate
warning.

A `putnami.json` or `putnami.workspace.json` that `projects sync`, `init` or
an extension's sync task rewrites keeps the layout of the file it replaces: an
unchanged value keeps its bytes, members keep their order, and the file keeps
its indentation and line endings, so a formatted file that gains one
dependency changes on that line. A file whose content does not change is not
written. A new file is indented as the `package.json` beside it, or with two
spaces, writes one member per line in each object, and writes an array of
scalars that fits in 80 columns on one line, as Biome and Prettier do by
default. A changed array stays one item per line in a file that writes its
short arrays that way.

A command that runs jobs (`build`, `test`, `lint`, `validate`, `run`, …) puts
the load warnings in `workspaceWarnings` of its `--output=json` envelope too,
under `--quiet` as well: the run's envelope and the plan-only envelope of
`--plan` and `--dry-run`. `cache verify` and `impact-plan` run jobs inside
their own result and carry them too. They write each one once on stderr, unless
`--quiet`. The launch of an interactive extension subcommand writes each
warning of its load once on stderr, unless `--quiet`, and hands the warnings to
the subcommand in its job context, so `qualify` of `@putnami/dev`,
`--target <url>` and `--print-contract` included, and the supervisor of
`putnami serve` carry them in their envelope. The members of a composition
write none of them again. The
`doctor` envelope of a blocked production preflight carries them in either
structured mode. The `--output=jsonl` session stream of a run carries no result
envelope, so there the warnings are on stderr only.

`projects create <name> --template <template>` renders the template and lists
the project in the workspace config, and declares the template's extension
there unless the workspace already does, by its name or by a local path whose
manifest names it. It then runs the `project-setup` job of
the template's extension for the new project, when the extension declares one.
The job receives the directory of the project as `path` and, when the create
resolves on a channel, that channel as `putnami-channel`. For a Go
project, `@putnami/go` adds the project to `go.work`, pins the framework
release, and runs `go mod tidy`: see
[the Go extension](../../../go/extension/doc/getting-started.md#project-setup-and-dependency-edits).

Before it runs the job, `projects create` checks whether the toolchains the
extension's runtime locks resolve, such as the Go of `@putnami/go`. When one
does not, the job first runs with `stage` set to `prepare`, which only writes
the files a pin derives from, such as the `go.work` of a new Go project. The
command then runs the toolchain pins phase of `putnami install`: the
extensions answer their pins, and the CLI installs each pinned release the
machine lacks under the Putnami home. The job then runs once, and after it,
when a toolchain the extension locks gained or changed a pin, the workspace
installers run: the job rewrites the template's placeholder requirements, such
as a Go `require` at `v0.0.0`, which the installers cannot resolve before it.
A pinned toolchain that is not installed ends that run with an error that
names `putnami install`.
When the job succeeds and the installers fail, the project stays and the
command exits non-zero with the command to run next: `putnami deps install`;
`init --project` does the same.

`--channel <channel>` resolves the create on one release channel, chosen as
`putnami init` chooses it: the flag, then `PUTNAMI_CHANNEL`, then the channel
the CLI was installed from, then latest. The template install that create falls
back to, the `project-setup` job and the dependency install read that channel.
The workspace config and the lock name no channel, and a failed create names
the create to run again with the same `--channel`.
When the job fails, the project stays and the command exits non-zero with the
create command to run again with `--force`.

`projects describe` shows:
- Project name, path, type, tags
- Dependencies and dependents in the workspace graph
- Extensions and their provided jobs
- Configuration (options, build settings, publish channels)
- Exports and bin entries

`projects owner <path>` lists the projects that own a workspace-relative path:
the nearest project whose directory holds it, plus every project that claims it
as an asset. A path no project owns is reported and the command exits 0.
`--output=jsonl` prints one `{id, name, path}` object per owner.

`projects deps <project>` lists the projects the project depends on.
`--dependents` lists the projects that depend on it instead, and `--transitive`
follows the edges to the end of the graph instead of stopping at direct ones.
The project itself is never listed, and the projects come out sorted by ID.
With `--output=json` or `--output=jsonl`, each project is one record of the
result's `data`, with `id`, `name`, `path`, `direction` (`dependencies` or
`dependents`) and `transitive`. One record is `data` itself, several are an
array, and none is `[]`.

`projects why <from> <to>` answers whether a change to `<from>` impacts `<to>`.
It walks the graph `--impacted` widens with, over the same task index, and prints
the path (`a → b → c`), the kind of each edge (`dependency`, `contract` or
`extension-consumer`), and the tasks `<to>` runs when the change reaches it
task-scoped (`Tasks: all` otherwise). When `<from>` does not impact `<to>`, it
says so and exits 0; the same project on both sides is reported as such.
`--output=jsonl` prints one object with `from`, `to`, `impacted`, `path` (the
projects), `edges` (`from`, `to`, `kind`) and `taskScope`.

The three commands take a project by ID or by name and exit with a not-found
error for a project the workspace does not have.

### `scopes`

List workspace scopes — the path-keyed groupings declared by `putnami.json`
`scopes` and `includes` fields — with their projects, groups, and tags.

```bash
putnami scopes list                          # Tabular view (scope, projects, groups, tags)
putnami scopes list --output=jsonl           # Structured output (one ScopeInfo record per scope in data)
```

### Infrastructure plan

The core CLI has no `infra` command. `putnami infra …` exits with a usage error unless an installed extension declares that root. `putnami cloud infra plan [<project>]` from `@putnami/cloud` shows the aggregated infrastructure plan; [Commands that left the core CLI](../../doc/02-cli.md#commands-that-left-the-core-cli) lists the move.

### Specification-driven development — `features`, `specs`, `architecture`, `contracts`

These four command groups are **not part of the CLI**. They are provided by the
first-party `@putnami/sdd` extension, which also contributes the `validate` and
`validate-workspace` jobs. A workspace that does
not declare the extension has none of them, and a run that plans zero jobs
prints a courtesy hint that the command moved to an extension. The hint links
to [Commands that left the core CLI](../../doc/02-cli.md#commands-that-left-the-core-cli),
which names the extension.

```json
{
  "extensions": ["@putnami/sdd"]
}
```

| Group | Subcommands | Reference |
|---|---|---|
| `features` | `list` `validate` `snapshot` `inspect` `diff` | [@putnami/sdd commands](../../sdd-extension/doc/03-commands.md#features) |
| `specs` | `list` `validate` `inspect` `init` | [@putnami/sdd commands](../../sdd-extension/doc/03-commands.md#specs) |
| `architecture` | `validate` `snapshot` `inspect` | [@putnami/sdd commands](../../sdd-extension/doc/03-commands.md#architecture) |
| `contracts` | `generate` `check` | [@putnami/sdd commands](../../sdd-extension/doc/03-commands.md#contracts) |

The two validation jobs are in the canonical gate:

```bash
putnami lint,test,build,validate --impacted --enforce-coverage
```

See [ADR sdd-as-a-standalone-extension](adr/sdd-as-a-standalone-extension.md) for why this vertical
is an extension, and
[@putnami/sdd getting started](../../sdd-extension/doc/01-getting-started.md)
for how to declare it.

### `workspace`

Initialize and inspect workspaces.

```bash
putnami init                    # Create a workspace, or propose the languages the repository holds
putnami init --extension rust   # Declare a language and adopt its projects
putnami init --extension rust,java  # Declare several languages
putnami init --from pants       # Turn a Pants repository into a workspace
putnami init --from bazel       # Turn a Bazel repository into a workspace
putnami init --from nx          # Turn a Nx repository into a workspace, in the mode you pick
putnami init --from moon        # Turn a moon repository into a workspace, in the mode you pick
putnami init --from turbo       # Turn a Turborepo repository into a workspace, in the mode you pick
putnami init --from nx --import /packages/pricing --apply  # Import one project of a delegated workspace
putnami init --from rush        # Turn a Rush repository into a workspace, in the mode you pick
putnami workspace describe      # Show workspace details
```

`init` writes a `README.md`, a `.gitignore` and a `.gitattributes` with `* text=auto eol=lf` when they do not exist. When the repository has a `.gitignore`, `init`, and `init --from <tool> --apply`, append `.putnami/` and `.gen/` to it under a `# Putnami` comment unless a line already ignores them: every run writes there, and Git would otherwise report those files as changes. The README names the workspace and the commands that check a change. The `.gitattributes` gives every checkout, Windows included, LF line endings. An existing `README.md` or `.gitattributes` is left as it is, and any of the three files that is a symbolic link is left as it is, even one whose target does not exist; `putnami doctor` reports a checkout that converts line endings.

`--extension` names the languages to declare: `dart`, `dotnet`, `go`, `java`, `php`, `python`, `ruby`, `rust`, `swift` or `typescript`, or a comma-separated list of them for a repository of several languages, such as `--extension rust,java`. `ts` and `py` name `typescript` and `python`. `init` declares and installs the extension of each language, whose dependencies bring the rest. An unknown language is a usage error raised before anything is written.

When the directory holds a marker of a declared language, such as a `Cargo.toml` for `rust` or a `*.csproj` for `dotnet`, `init` adopts the repository: after the install it runs `putnami projects sync`, which records each project the extension's probe answers, then installs the extensions the sync declared, as `init --from` does. A declared language whose markers are absent is installed, and nothing is synchronized: run `putnami projects sync` once the repository holds its projects. A sync failure stops `init` and names `putnami projects sync`.

Without `--extension`, `--from` or `--project`, `init` looks for the markers of every language:

| The directory holds | `init` |
|---|---|
| The marker of a monorepo tool at its root (`nx.json`, `turbo.json`, `rush.json`, `.moon/workspace.yml`, `pants.toml`, `MODULE.bazel`, `WORKSPACE`, `WORKSPACE.bazel`) | Writes nothing and fails with a usage error that points at `putnami init --from <tool>`, whatever languages it holds |
| The markers of one or more languages, in a terminal | Lists each language with the first directory that holds one of its markers and asks which to declare, all of them preselected: Enter declares them all, and an answer lists numbers or languages. It then adopts them |
| The markers of one or more languages, without a terminal | Writes nothing and fails with a usage error that names the languages and the command to run, `putnami init --extension <languages>` |
| No marker | Declares `typescript`, as before |

Without a terminal `init` declares nothing rather than guess: declaring TypeScript in another language's repository, or running sync tasks that rewrite tracked manifests unasked, is worse than a failure that writes nothing and names the command. Detection matches file names and reads no file. It skips `.git`, `.putnami`, the directories git ignores and the directories a language's extension excludes, such as `node_modules` and `target`. The languages, their markers and their excludes come from the workspace adapter of each language extension: the CLI carries a copy generated from those manifests, so a new language extension reaches `init` with the CLI release that ships it.

`init` can also scaffold a starter project, named by its argument (`putnami init web`) or by `--project <name>`, from the starter of the first `--extension` language: `typescript-web`, `go-server` or `python-server`. `--template <name>` renders another template of that language instead, by its full name or a short name, such as `server` for `typescript-server`, `web-database` for `typescript-web-database` (a web app with one Postgres table and no examples) or `go-library`; a full name such as `go-server` declares its language without `--extension`; `putnami init --help` lists each language's templates, and a template the language does not ship is refused before anything is written. Without `--extension` it takes the TypeScript starter and looks for no language. A first language that ships no starter, such as `rust`, refuses `--project` before anything is written, and the error names the languages that have one. Use `--project-path <path>` to place that project somewhere other than the default `<project-name>` (at workspace root).

```bash
putnami init web                                      # A TypeScript React SSR starter
putnami init api --template server                    # A TypeScript HTTP API starter
putnami init api --template go-server                 # A Go server starter
putnami init --extension typescript,rust --project api --template server  # A TypeScript API starter beside the Rust crates
```

Once it created a project, `init` ends with a brief of a few KB, every path in
it from the workspace root and found on disk: the layout, the project directory
with its files and the entries of each of its folders, then the root guidance
and workspace files; the commands to run next; and an index of what to read
before you code. The index names first `putnami context pack --task <name>
--project <p>` for the task the project's template declares in its `task`,
such as `web-app` for `typescript-web` and `typescript-web-database`, or, when
it declares none its packages ship, for each task the project's `@putnami`
packages ship a `doc/build-a-<name>.md` page for, then each skill installed under
`.agents/skills` with its description, then the `AI.md` of each `@putnami`
package the project depends on, resolved as `context pack` resolves it. When
none of them is installed, it names `putnami install` instead.

`init --from <tool>` turns a repository that a monorepo tool already describes into a workspace. It runs at the repository root, which must hold one of the tool's marker files, declares and installs the tool's extension instead of a language starter, and runs `putnami projects sync`, whose extension sync task writes each package's `putnami.json`. It takes no `--project`, `--project-path`, `--template` or `--extension`: the tool's packages are the projects, and only those: a directory that holds a manifest the tool does not list, such as a test fixture's `package.json`, is no project. When two new members share a directory name, `projects sync` writes a name for each in its `putnami.json`: the name its provider reports, or its path when there is none or when that name is taken.

| Tool | Marker | Extension | What the sync writes |
|---|---|---|---|
| `pants` | `pants.toml` | `@putnami/pants` | Each package's edges from `pants peek` on the targets `pants list ::` names, read in batches, or from a `pants-graph.json` export; Pants keeps its own cache. See [Run a Pants repository with Putnami](../../../integrations/pants/doc/01-pants.md) |
| `bazel` | `MODULE.bazel`, `WORKSPACE` or `WORKSPACE.bazel` | `@putnami/bazel` | Each package's edges from `bazel query //...`, or from a `bazel-graph.json` export; Bazel keeps its own cache. See [Run a Bazel workspace with Putnami](../../../integrations/bazel/doc/01-bazel.md) |
| `nx` | `nx.json` | `@putnami/nx`, and in import mode `@putnami/typescript` when the sync declares it | Each project's edges, and which extension runs its build, test and lint, from the graph Nx resolves: its export, else `nx graph` run with the repository's Nx, else its configuration. See [Run a Nx repository with Putnami](../../../integrations/nx/doc/01-nx.md) |
| `moon` | `.moon/workspace.yml` | `@putnami/moon`, and in import mode the language extensions the sync declares | Each project's edges and the extension that runs it, from the moon project graph export, else from `moon project-graph --json` when the workspace infers tasks from scripts, else from its configuration. See [Run a moon workspace with Putnami](../../../integrations/moon/doc/01-moon.md) |
| `turbo` | `turbo.json` | `@putnami/turbo`, and in import mode `@putnami/typescript` when the sync declares it | Each package's edges from its `package.json`; in import mode, a TypeScript package's task moves to `@putnami/typescript` when that extension runs the tool its script runs, and every other task stays on Turborepo. See [Run a Turborepo repository with Putnami](../../../integrations/turbo/doc/01-turbo.md) |
| `rush` | `rush.json` | `@putnami/rush`, and in import mode `@putnami/typescript` when the sync declares it | Each Rush project's edges from `rush.json` and its `package.json`; in import mode, a script moves to `@putnami/typescript` when that extension runs its tool, and every other script keeps running with `rushx`. See [Adopt a Rush repository](../../../integrations/rush/doc/01-rush.md) |

A tool whose extension offers two modes, Nx, moon, Turborepo or Rush, adopts in the one the team picks: `import`, where Putnami's runner and cache take over each target a Putnami extension runs with the same tool and every other target keeps running through the tool, or `delegate`, where the tool keeps running each target with its cache. In a terminal `init` asks, with `import` preselected; without one it imports. `--mode import|delegate` skips the question. `init` records the mode in the workspace options of the tool's extension, `options["@putnami/nx"].mode`, which its sync task reads. Bazel and Pants adopt in `delegate` alone. An import sync declares a language extension only when a target moves to it, `@putnami/typescript` for Nx, Turborepo and Rush or the language extensions moon's projects map to, and `init` installs them after the sync. An import that moves no target installs nothing beside the tool's extension, leaves the lockfile as it was, and says that `--mode delegate` gives the same result.

Rerun in a workspace that exists, `init --from <tool>` runs the workspace sync tasks as a dry run in the mode it resolves (`--mode`, else the recorded one), with the extensions `--apply` would declare in their `declaredExtensions` parameter, shows what each would change and the mode change, and writes nothing. A sync task that reads what the workspace declares, such as Nx's, reads those extensions as declared, so the preview shows what `--apply` writes. `--apply` records the mode, declares and installs the tool's extension when the workspace lacks it, runs `putnami projects sync`, and installs the extensions the sync declared. A switch from import to delegate, with no import list, previews and then removes each extension the import's sync declared that no `putnami.json` names after the sync.

`--import <path>,<path>`, with `--from nx` or `--from turbo`, adds project paths or globs to `options["@putnami/<tool>"].import`, the projects a workspace in delegate mode imports as import mode does while the others stay delegated. The sync declares `@putnami/typescript` when a target of an imported project moves to it. `--import` skips an entry the list holds already, and on a workspace that exists previews the sync with the new list, writing only with `--apply`. Without `--mode` and with no recorded mode, `--import` adopts in delegate mode; in import mode it is a usage error.

```bash
putnami init --from pants
putnami init --from bazel
putnami init --from nx --mode delegate
putnami init --from nx --mode import --apply
putnami init --from moon --mode delegate
putnami init --from turbo --mode delegate
putnami init --from rush --mode delegate
```

`init` resolves the extensions, the template and the starter's dependencies on one release channel. It takes the first of:

1. `--channel <name>`.
2. `PUTNAMI_CHANNEL`, when it is not empty.
3. The channel the running CLI was installed from: the `<tag>` of the installed file `putnami-<variant>-<tag>`, when that tag is a channel. A tag that is a version, a `source-…` build, `dev` or a name outside the channel alphabet is no channel. On Windows the active `putnami.exe` is a copy with no tag, so this step never applies there.
4. `latest`.

```bash
putnami init --project my-app --channel canary
PUTNAMI_CHANNEL=tooling-v0.4.0 putnami init --project my-app
```

`stable` reads `latest`. A channel name starts with a lowercase letter or a digit and holds only lowercase letters, digits, `.`, `_` and `-`, 64 characters at most: the alphabet every registry accepts. `init` refuses any other name, an empty one and an exact version before it writes anything: the release lines do not share one version, so a version cannot name a release set.

On a channel other than `latest`, `init` prints the channel and what chose it, and every step reads that channel:

| Step | What `init` asks |
|---|---|
| Extension, template, and an agent-content extension a starter names | The put registry's `download?channel=<channel>` |
| TypeScript starter | The version the npm dist-tag `<channel>` names for each `@putnami/*` package it seeds in the workspace catalog |
| Go starter | The `project-setup` job of `@putnami/go` receives the channel, and asks the Go version query `@v/<channel>.info` for the version of each framework module the template requires |

A channel that names no release for one of them fails the run; `init` does not fall back to `latest`. The Go starter requires five framework modules (`go.putnami.dev/app`, `config`, `http`, `logger` and `platform`), and the job resolves each one on the channel on its own, so a channel must name a release of all five.

The channel is a target of that run only. `putnami.workspace.json` keeps bare extension and template names, `putnami.lock.json` records the exact versions, and the TypeScript workspace catalog gets the exact versions the channel names, never the channel name. `putnami install` reads the lock afterwards, and `putnami upgrade` still follows `latest` by default.

The TypeScript starter opts into the app skills of `@putnami/typescript` when `init` renders a `typescript-web`, `typescript-web-database` or `typescript-server` project: after its extension phase, once the release is pinned, `init` adds `extension:@putnami/typescript` to `agentArtifacts` and writes the skills, and only when that release ships agent content. A workspace with no project, a library, or another language's project gets none. No starter opts into `@putnami/contributor`, so `init` does not install it. To ask for it, run `putnami extensions install @putnami/contributor`: it declares the extension in `extensions`, opts into its content with `extension:@putnami/contributor` in `agentArtifacts`, and materializes the content. The declaration in `putnami.workspace.json` is the only opt-in, `init` has no flag for it, and only the extension the command names gets one: an extension without agent content, or installed only as a dependency of another, gets none. A second run, or `putnami install` afterwards, changes nothing. A starter that names an agent-content extension has `init` declare it in `extensions`, opt into its content with `extension:<name>` in `agentArtifacts`, install it, and materialize its content; when the install fails, both declarations stay and `init` names `putnami install` as the next step. `init --force` on a workspace that already opted in keeps those declarations rather than rewriting them away. See [Agent Workflows](18-agent-workflows.md#lifecycle-init-install-upgrade).

`workspace describe` shows the workspace name, version, project count, extension count, and configuration summary. Supports `--output=jsonl`.

### `version`

`putnami version get`, `putnami version notes` and `putnami version tag` are commands of `@putnami/dev`, which every language extension depends on: see [its version commands](../../dev/README.md#the-version-commands). The core computes the versions they print and release. In a workspace without `@putnami/dev`, `putnami version` is a usage error that links the [commands that left the core CLI](../../doc/02-cli.md#commands-that-left-the-core-cli).

There is no `version set` and no `version bump`: a version is **derived from git**, never declared. A commit carrying a release tag of its line has the tag's version; any other commit takes the line's last release advanced by the conventional commits that touch the line, plus an ordered pre-release suffix. See [Version Management](14-version-management.md).

### `cli`

List the installed CLI binaries (`list`) and switch the active one (`use`). They manage the binaries in `.putnami/bin`, or in `~/.putnami/bin` with `--global`.

```bash
putnami cli list                  # installed CLI binaries (* = active)
putnami cli list --global         # ...in ~/.putnami/bin
putnami cli use go-dev            # switch the active CLI binary
```

`putnami version list` and `putnami version use` were these commands under the version noun. They are deleted, with no alias.

### `pin`

Pin the CLI version this workspace uses.

```bash
putnami pin 1.2.3                   # Pin an exact version
putnami pin                         # Show the current pin
putnami pin --remove                # Drop the pin
```

The pin records the CLI's per-platform digest in `putnami.lock.json`, so every later `putnami` invocation in the workspace resolves *and verifies* that exact binary rather than whatever is on `PATH`. Pins are exact — there is no range — which is what makes them the supported way to stay on an older wire contract when a current build has removed one (see [Machine result contract v2](../../../protocols/cli/doc/02-result-v2.md#rolling-back)).

One `putnami pin <version>` call records the digest for every platform Putnami publishes by default (`darwin/arm64`, `darwin/amd64`, `linux/amd64`, `linux/arm64`), plus any platform an earlier pin already carried — so switching versions from a single machine does not strand a hosted CI runner on another platform. See [Per-platform digests](14-version-management.md#per-platform-digests).

`pin` is one of the few commands exempt from the relaunch it configures: it must run as the *invoked* binary, because the pinned one may be exactly what is being replaced. See [Version Management](14-version-management.md).

### `install`

Run workspace-level installation: extensions, extension install hooks, templates (if configured), toolchains, agent workflows (if declared), and dependencies.

```bash
putnami install
```

#### Retired extensions

Before it installs anything, `install` prints a warning for each retired extension the workspace binds through `extensions`, an `extension:<name>` entry of `agentArtifacts`, or a provider under `options.collaboration`, and goes on. For example: `warning: This checkout binds @putnami/intelligence, which is retired; rebase on the default branch or bind @putnami/cloud.` `putnami doctor` reports the same notice as `doctor.retired_extension_bound`.

#### Toolchains

Before the workspace installers, `install` asks each installed extension for the toolchains it pins, records the answers in `putnami.lock.json`, and installs each pinned release the machine lacks under the Putnami home. The summary lists each release it installed, such as `✓ Installed go 1.26.9 under the Putnami home`. A hosted run, or one whose dependencies are offline, installs none. See [Toolchain pins](07-extensions.md#toolchain-and-cli-protocol-preflight).

#### Agent workflows

When `putnami.workspace.json` opts into an extension's agent content (`extension:<name>` in `agentArtifacts`), `install` materializes it **from the extension release the committed lock pins**. It resolves nothing for the content and never rewrites the lock for it, so a clone and a CI runner reproduce exactly the files the lock describes.

Content whose bytes do not match the extension's pin, or a file you own that the content would overwrite, fails the command with a non-zero exit and leaves your files unchanged. A separately declared artifact (`name`, `name:channel` or `/path`) is refused with nothing written, and the error gives the steps that replace it with an `extension:<name>` entry. `install` drops every pin under `agentArtifacts` in the lock, since no declaration uses one; a hosted install fails and names them instead. A workspace that declares no `agentArtifacts` skips the phase entirely. See [Agent Workflows](18-agent-workflows.md#lifecycle-init-install-upgrade).

#### Host hooks

`install`, `init` and `upgrade` write agent host hooks into
`.claude/settings.json` (Claude Code) and `.codex/hooks.json` (Codex). No other
command writes these files, and each run keeps every entry it did not write.

- **Extension hooks.** An extension declares its hooks in its manifest. They are
  written when the workspace opts into the extension's agent content and binds
  the collaboration contract the hooks need. They never run the first-use
  install.
- **The relay.** Every extension hook runs its command through
  `putnami host-hook`, for example
  `PUTNAMI_NO_AUTO_INSTALL=1 putnami host-hook agent hook --engine claude-code || true`.
  The host may start a hook in another checkout than the session's: the Claude
  desktop app runs a worktree session's hooks in the main checkout. The relay
  reads the event's `cwd`, runs the command in that directory through its
  workspace's own launcher (`putnamiw` in a source workspace, else the
  workspace's CLI pin), replays the event on its standard input and exits with
  its code. An event outside any workspace runs where the host started the
  hook. The relay serves only a repository where you ran Putnami: every
  command in a workspace, outside CI, records its repository (with every
  worktree of the clone) in `~/.putnami/host-hooks/repositories.json`. A hook
  in your user file runs in every session, and must not start the code of a
  repository you never ran Putnami in. Agent hosts start `host-hook`;
  `putnami help` does not list it.
- **The user's hook files.** The same run writes the extension hooks, launched
  by `putnami`, into the user's own hook file of each host:
  `settings.json` in `$CLAUDE_CONFIG_DIR` or `~/.claude`, and `hooks.json` in
  `$CODEX_HOME` or `~/.codex`. Hosts read these files in every session, so a
  session reports even when its host reads project settings from a stale main
  checkout. A multi-repository cloud session, which starts in the parent
  directory of its clones, reports from its first event inside a workspace. A
  run never removes a hook from a user file, never writes the client restore hook there, and writes no
  user file in CI (`CI` set to a true value). In a cloud environment, run
  `putnami install` from the environment's setup script: a host reads its
  hooks when a session starts. Codex runs a new user hook only after `/hooks`
  trusts it. `putnami doctor` reports a host whose user file lacks the hooks,
  and `putnami` missing from the `PATH`. See
  [ADR host-hooks-reach-every-session](adr/host-hooks-reach-every-session.md).
- **The client restore hook.** When a project declares a generated client, the
  CLI writes a `SessionStart` hook that runs `client-generate --projects '*'`.
  It names every project, so `disable.tags` does not skip one. No extension
  declares it and no binding gates it. It keeps the first-use install
  on, so an agent session in a fresh worktree installs the workspace and has
  its clients before its first edit. The hook sends its output to stderr,
  because a host adds a `SessionStart` hook's stdout to the agent's context. A
  run removes the hook when no project declares a client. In a source
  workspace it reads:

  ```json
  {
    "type": "command",
    "command": "\"$CLAUDE_PROJECT_DIR\"/putnamiw client-generate --projects '*' >&2 || true",
    "timeout": 600
  }
  ```

  Codex names the wrapper `"$(git rev-parse --show-toplevel)"/putnamiw`, and a
  workspace that runs a published CLI names `putnami`.

#### Private registries: credentials at install time

`@putnami/*` npm packages and `go.putnami.dev/*` Go modules are private. Both
`install` and `upgrade --deps` refresh your per-user credential for them before
the package manager runs: the extension takes the registry host from the
workspace's own configuration and runs
`putnami cloud registry-token --host <host> --materialize`, and `@putnami/cloud`
writes the native credential itself — the `//<host>/:_authToken=` line in
`~/.npmrc` for npm, the `machine <host>` entry in `~/.netrc` for Go.

In a run, a task that declares `nativeRegistryCredential` does not start that
command itself: the engine runs it once per host with `--for-run` before the
first such job, again every 4 minutes while jobs need it, and tells each job
so; the Go tasks that fetch modules declare the module origin.

No token passes through the framework, and the host is the whole request. The
refresh never blocks an install: with no cloud extension, no session
(`run putnami cloud login`), or a registry the cloud does not manage, the
command continues with whatever credential the machine already has. Most
installs fetch public packages only and need no credential, so the extension
holds the warning about a missing one and logs it only when the registry answers
a request with HTTP 401 or 403 (the npm install and the Go jobs do this). The
warning names the missing credential. A session that holds only
`PUTNAMI_CLOUD_TOKEN` cannot sign in, so its warning gives the cloud's reason
instead of the sign-in hint.

`putnami cloud registry-token` never runs the first-use install, even when the
lock changed since the last install (the state mid-`upgrade`, once the extension
phase rewrote the lock and the artifact phase downloads a private archive): its
stdout is the bearer and nothing else. The CLI skips the install for that
command, and the framework's credential children also set
`PUTNAMI_NO_AUTO_INSTALL=1`. The invoking command owns workspace state.

An extension subcommand that declares `workspaceState: "none"` reads no
installed workspace state, and the CLI runs neither the first-use install nor
the generated-client restore before it. `putnami cloud whoami`, `status`,
`login` and `logout` declare it, so they answer on a fresh checkout without
starting a job.

The CLI binary download (`putnami upgrade --cli`) sends the host credential of
the put registry; see
[Version Management](14-version-management.md#binary-upgrading).

With `--providers install`, the CLI's own archive downloads (extensions,
templates, agent workflows, the CLI binary) ask the workspace's credential
provider for its `read` credential first; see
[`--providers`](#credential-provider---providers). The npm and Go credential
refresh above stays on `putnami cloud registry-token` in this release.

#### First-use auto-install

A fresh checkout, a new worktree, or a CI runner has no installed workspace
state yet. The first time you run an ordinary command there — `putnami build`,
`putnami test`, an extension command like `putnami cloud …` — the CLI notices
that the recorded install state is missing or stale and runs `putnami install`
once before the command, so dependencies and extension-local state (for example
Cloud's `.putnami/cloud-link.json`, `.putnami/cache.json`, and registry
token-source recipes) are already in place. You no longer have to remember to run
`putnami install` first.

The check is marker-gated: `putnami install` records a content hash of the
workspace install inputs in `.putnami/install-state.json` (gitignored). A later
command stat-compares those files (~0.015 ms warm) and re-installs only when
their **content** actually changes — a `git pull` that merely touches mtimes
does not trigger a reinstall. It is best-effort: if the auto-install fails
(offline, missing token), the command still runs and surfaces its own error.
With [`--credential-fd`](#run-credential---credential-fd), a failed auto-install
stops the command before it plans any task, and it exits 1.

With [`--credential-fd`](#run-credential---credential-fd), the check ignores the
marker and the install always runs. A repository can commit a marker that
matches its locks, and the install it would skip is the one that fetches the
dependencies before any repository code runs.

The install inputs are `putnami.lock.json` plus the workspace-root files each
extension declares in the `installInputs` of its workspace adapter, such as a
lockfile. The CLI reads the declarations that `.putnami/workspace-index.json`
records, and names no lockfile itself. A lockfile that no extension declares
does not count: the lockfiles of an extension that declares no `installInputs`
never trigger the auto-install. The `inputs` of an adapter decide what a
project resolves to, not whether the install is current.

The check runs before the command syncs the workspace index. When an
extension's declaration changes, for example after an upgrade or an edit to a
local extension, the first command records the new declaration and the next
command compares against it. After an upgrade from a CLI that did not record
`installInputs`, a workspace that holds a declared lockfile runs the install
once, on the first command.

It is inert under `--plan` and `--dry-run` (which only print a note when the
workspace is out of date), and for the `install`/`deps`/`upgrade` commands
themselves. Set `PUTNAMI_NO_AUTO_INSTALL=1` to disable it — for CI pipelines that
prefer to run `putnami install` as an explicit, isolated step.

A generated client is built, not committed, so a fresh worktree holds none.
After a successful auto-install, the CLI runs `client-generate` over every
project that declares a generated client, then runs your command. A project
declares one when its `putnami.json` names a provider in `generatedFrom`, or
when it holds a `clientgen.json`. The run is an ordinary cached run, the one
`putnami client-generate --projects '*'` starts: a cache hit restores a
client, and a miss renders it. It includes the projects that `disable.tags`
disables, because `go.work` builds their modules too. It runs once, after the install it follows. It does not run
for `putnami client-generate` itself, on a hosted run
([`--credential-fd`](#run-credential---credential-fd)), or after a failed
install. A failed generation prints
`Generated clients were not restored: <reason>` on stderr, and your command
still runs.

### `upgrade`

Upgrade the CLI, extensions, templates, agent workflows, and framework dependencies in one command.

```bash
putnami upgrade                       # Upgrade everything from the stable channel
putnami upgrade --cli                 # Only upgrade the CLI binary
putnami upgrade --extensions          # Only upgrade extensions and templates
putnami upgrade --deps                # Only upgrade framework dependencies
putnami upgrade --channel canary      # Follow the canary channel on every registry
putnami upgrade --release rs_<64-hex> --namespace putnami
                                      # Use one exact immutable release set
putnami upgrade --version 1.2.3       # Use an exact release version
putnami upgrade --from-source         # Build the CLI from this workspace's source
putnami upgrade --dry-run             # Resolve and print the plan without writing files
```

When the extensions phase moves an extension or template that
`putnami.workspace.json` pins to one exact release (`"@putnami/go": "1.2.3"`,
or the template entry `"@scope/tpl:1.2.3"`), it writes the new release to that
pin as well as to `putnami.lock.json`, so the two files agree. Only the pin's
value changes; the rest of the file keeps its formatting. Ranges (`^1.0.0`),
channels, `latest`, unpinned entries and local paths are left as they are. A
pin in the global putnami config is not edited: the command prints a warning
that names it. When a template is declared more than once across
`putnami.workspace.json` and the global putnami config, only the entry the config reader keeps is rewritten; if that rewrite
would leave another entry in effect, the command stops before writing the lock
and names the template. `--dry-run` lists each pin it would move. `extensions update`
and `templates update` follow the same rule; with `--output=jsonl`, their
records carry the replaced value as `replacesPin` and a stale global pin as
`globalPin`.

`--from-source` is the self-host escape hatch: it builds and installs the CLI from `tooling/cli/cmd/putnami` (add `--global` to replace the global binary), bypassing the download channel. See [Version Management](14-version-management.md#self-hosting-a-local-cli-build).

#### How a channel resolves

`--channel <c>` asks each ecosystem for the channel it already publishes. There
is no release-set call and no namespace to configure, so any workspace can
follow a channel — not only the publisher's own.

| Ecosystem | Where the channel lives | Source name |
|---|---|---|
| npm | `dist-tags[<c>]` in the packument, read per package from the registry `registries.npm.scopes` names for that package's scope | `dist-tag` |
| Go | `@v/<c>.info` on the module origin `registries.go.origin` names, resolved **per module** because one channel carries different versions per module | `go-proxy` |
| CLI, extensions, templates, agent workflows | the channel projection of the put registry `registries.put.registry` names, with the user's credential on the archive download | — |

Every endpoint comes from the workspace's `registries` entry for that ecosystem
(see [Configuration](05-configuration.md#registries)); no registry URL is
hard-coded and none is hand-written into a dotfile. npm metadata is read with
the `_authToken` your workspace or user `.npmrc` carries for that registry: an
anonymous read hides versions a private registry only shows to an authenticated
client, which would report a published channel as missing. The archive
downloads for the CLI and the extensions send the same user credential, and a
`401`/`403` names `putnami cloud login`.

Each ecosystem resolves every coordinate and reports what it found before it
writes anything, with the **source revision** of every resolved version — the
trailing `-<sha>` segment of an ordered pre-release, `-` for a stable one — so
the table says which commit a version came from:

```
  Target @putnami/* version: 0.1.0-20260902173000-8d5edb751 (dist-tag)   revision 8d5edb751
  Target go.putnami.dev/* version: v0.1.0-20260902173000-8d5edb751 (canary via go-proxy)   revision 8d5edb751
```

A failure names the package or module, the channel, the registry host and the
HTTP status, and leaves that ecosystem's metadata untouched. The dependency run
stops at the first failing ecosystem, so a channel npm serves and the Go origin
does not moves neither. Add `--continue-on-error` to let each ecosystem report
its own outcome instead.

A channel is mutable, so a channel that moves mid-run can mix two publications
across ecosystems. Use `--release <id> --namespace <ns>` when a build must pin
one exact publication.

#### `--release` needs `--namespace`

`--release <id>` is the only selector that still uses a release set: an
immutable id cannot be expressed as a native tag. A release-set id is scoped by
the namespace that **published** it, which the consuming workspace does not
know, so you name it:

```bash
putnami upgrade --release rs_<64-hex> --namespace putnami
```

`--namespace` is rejected with any other selector. `--release` needs the
`cloud-release-set` provider installed and fails closed without it; a channel
needs no provider at all.

The dependency phase pins root workspace selectors before installing: Go
modules are written as `go.work` `replace` directives, and TypeScript packages
are written as exact `@putnami/*` versions in the root `package.json`
`dependencies` and `overrides` sections.
The `--extensions` phase also upgrades agent content, but **only** for extensions the workspace already opts into in `agentArtifacts`: upgrade never enrols a workspace that did not opt in. Each opted-in extension's content follows the release its extensions phase moved to, and is verified and planned before anything is written, so a collision or a bad digest leaves the previous files and the previous ownership record. Content the workspace no longer opts into is retired. `--dry-run` reports the opt-ins and what would be retired without resolving or downloading anything. See [Agent Workflows](18-agent-workflows.md#lifecycle-init-install-upgrade).

### `extensions`

Manage workspace extensions.

```bash
putnami extensions install          # Install/update all extensions and run install hooks
putnami extensions list             # List extensions with their constraint, installed version and source
putnami extensions update           # Update extension versions (lock and exact pins)
putnami extensions remove <name>    # Remove an extension
putnami extensions prepare          # Prepare the runtimes a hosted run of a source workspace starts or compares
putnami extensions validate [path]  # Validate an extension manifest (for authors; needs no workspace)
```

`extensions install <name>` also acts on the agent content of the extension it
names: when that extension ships content, the command adds it to `extensions`
and `extension:<name>` to `agentArtifacts` in `putnami.workspace.json`, then
materializes the content of that extension only, so another opted-in extension
whose content is not installed here neither fails the command nor changes. An
extension without content, a workspace-local path, and an extension installed
only as a dependency leave the file as it was. A second run changes nothing.
When the content step fails after the opt-in was written, for example on a file
you own at a path the content needs, the command exits non-zero and leaves both
declarations and the lock pin in place with no agent file written: remove the
cause, then run `putnami install`. With `--output=jsonl` the command reports the
opt-in and each materialized contribution as lifecycle actions, as `install`
does, and keeps stdout to the install records.

`extensions update`, with or without a name, resolves each extension and each
of its dependencies again on its constraint and writes the new version to the
lock. A line marks a move `↑` only when the version is newer. On a channel
(`latest`, an empty constraint, `*` or a channel name such as `canary`), the
update never moves a pin to an older build. It first asks the registry which
build the channel serves, without downloading it. When the channel serves a
build older than the lock pins, or one whose version does not compare with
the pin, the update downloads nothing new: it keeps the pin, leaves the lock
entry and any exact workspace pin as they are, and names the channel and the
build it serves:

```
  ✓ @putnami/cloud@0.0.0-20261013204708-711d2a7 (kept: channel latest serves the older build 0.0.0-20260929233842-35e20e821)
```

Versions compare by semantic-version precedence, so a build
`0.0.0-<UTC timestamp>-<sha>` orders by its timestamp. A newer build, or one
equal to the pin, is downloaded; an equal one is up to date, and its lock
entry takes the digest and manifest hash the registry serves. When the
registry does not name the build it serves, or the lookup fails, the update
downloads the build and compares its own version; when the pin then cannot
be installed again, the update fails that extension and points it back at the
pinned build. A `0.0.0` pin is not a release: any channel
build replaces it, and the line marks that move `→`. `templates update`, the
extension and template phases of `upgrade`, `install --latest` and
`install <name>@<channel>` follow the same rule.

`update --dry-run` prints `Would keep` for a pin the channel's build does not
replace, and `Would resolve` when the registry does not name the build, because
only the download tells. With `--output=jsonl`, the event of a pin that
`update` or `update --dry-run` keeps has `status` `kept`, the pin as
`version`, and the channel's answer as `channel` and `channelVersion`. An
`install` reports a pin it keeps as `installed` or `cached`, with `channel`
and `channelVersion` set. To move a pin to an older build, name the exact
version: `putnami extensions install <name>@<version>`, or
`putnami upgrade --version <version>`, which marks the move `↓`.

`extensions list` shows one row per `extensions` key and one per other loaded extension, with its version constraint, installed version, and source. A `config` row is an entry of `extensions` in `putnami.workspace.json`, named by its key, which can be a path; its installed version is the one the lock records, not what this machine has. A `workspace` row is a loaded extension whose name is not such a key, for example one a workspace project provides; its installed version is its manifest version. A path-declared extension therefore has two rows: a `config` row under its path and a `workspace` row under its name. Use `--output=jsonl` for machine-readable output.

#### The user scope: `--user`

`--user` manages the extensions you pin for yourself in `~/.putnami/user`,
outside any workspace. It needs no workspace and never reads or writes one,
even when you run it inside a workspace.

```bash
putnami extensions install --user @acme/audit          # Pin the latest version
putnami extensions install --user @acme/audit@1.4.0    # Pin one version
putnami extensions list --user                         # List the user-scope pins
putnami extensions remove --user @acme/audit           # Drop a pin and its user-scope skills
```

- `install --user` takes exactly one registry extension,
  `@scope/name[@version]`. It downloads from `PUTNAMI_REGISTRY_URL` or the
  default registry, verifies the SHA-256 digest like a workspace install
  (including the `PUTNAMI_UNSAFE_INSTALL` rule), then writes the entry to
  `~/.putnami/user/putnami.lock.json` and links the extension. It runs no
  install hook and touches nothing in the current directory. A re-run keeps
  the recorded pin; `--latest` moves it to the newest release.
- When the extension names user-scope skills (`agentContent.userScope`),
  `install --user` also writes those skills, and only them, to
  `~/.claude/skills/<skill>` (Claude Code) and `~/.agents/skills/<skill>`
  (Codex), under the same ownership rules as a workspace's agent content. A
  file it did not write, or one you edited, is kept: the install prints the
  collision, writes no skill, and exits 1, with the pin installed. A re-run
  of an unchanged pin writes nothing.
- `remove --user` first removes the skills its install wrote, keeps a file you
  edited and names it, then drops the pin.
- A local path, `--platform` and `--dest` are usage errors with `--user`.
- `list --user` shows each pin's name, installed version, and source `user`;
  a pin has no version constraint.
- `install` and `list` accept `--output=json|jsonl`.
- `update` does not take `--user`: run `install --user --latest`, or install
  an explicit version, to move a pin.

Once pinned, an extension's subcommands declared `interactive: true` and
`workspace: "optional"` run in any directory that is not inside a workspace;
every other command still prints `putnami: no workspace found (looking for
putnami.workspace.json)`. Inside a workspace only the workspace's own pins
count. See [The User Scope](07-extensions.md#the-user-scope).

#### Materializing artifacts for another platform

`extensions install` normally materializes artifacts for the machine it runs on. `--platform` and `--dest` turn it into a packaging step that produces artifacts for a *different* target — for example warming an image layer for `linux/amd64` from a `darwin/arm64` laptop:

```bash
putnami extensions install --platform linux/amd64 --dest ./.gen/warm-artifacts
```

- `--platform <os>/<arch>` resolves each extension at its **lock-pinned** version, but downloads the archive for the requested platform and verifies it against that platform's entry in `putnami.lock.json` → `integrities`.
- `--dest <dir>` writes into that directory as a drop-in artifact-store root (`<dir>/sha256/<xx>/<digest>/`), so a packaging step can copy it to `~/.putnami/artifacts` without reaching into `$HOME`. It must not point at the machine-global store.

Either flag makes the run a **materialization**, which is deliberately side-effect free on the invoking workspace:

- install hooks do not run (they belong to *this* machine's extensions),
- the stable `.putnami/bin/extensions/<name>` links are not repointed,
- `putnami.lock.json` is not rewritten — the digests were read from it,
- the shared AI context is not regenerated.

A materialization also **fails closed**: if the lock records no integrity for the requested platform and the registry advertises none, the command errors instead of falling back to an unverified install. `PUTNAMI_UNSAFE_INSTALL=1` does not apply here.

The produced tree is reproducible: file modes are canonicalized and every timestamp is stamped to a fixed value, so the same lock and platform yield byte-identical output across machines and runs — which is what lets the result be hashed into an image content key.

#### `extensions prepare`

`putnami extensions prepare` prepares the provider runtimes of a workspace that
builds its own CLI: one whose lock records `cli.source: "workspace"`. A path
extension of that workspace qualifies when it declares a provider command, such
as `cache-provider`, and its `runtime.prepare` builds its runtime. For each
one, the command admits the runtime to the artifact store. It runs the prepare
command only when the store holds no runtime for the current inputs. It prints
one line per runtime, or, with `--output=jsonl`, one record each in the
result's `data`. In any other
workspace it prepares nothing.

In that workspace it also prepares the runtimes an `--impacted` hosted run
compares with the diff's base: it resolves the baseline that run
resolves and, unless nothing changed since the merge base, for every path
extension whose `runtime.prepare` builds its runtime, exists at the
merge base and has other runtime inputs there, it admits the runtime of this
tree and the runtime of the merge base, each under the digest its own lock
gives. That part is best effort: an extension it cannot prepare is named on
stderr, keeps its consumers in that run, and never fails the command.

The command resolves each prepare toolchain to exactly the release the lock
pins, and installs none. It fails when that release is missing, when a provider
command of the extension resolves a runtime toolchain, when the runtime it
prepared has another digest than the one a hosted run looks for, and when it
runs with `--credential-fd`.

`./putnamiw --print-engine` runs it with the CLI it built. Before that, it
installs the Go release the lock pins under the Putnami home, unless the home
holds it already, or `$GOROOT/bin/go` or the `go` on `PATH` runs as that
release. A hosted run of the same tree (`--credential-fd`) then starts those
runtimes as providers before any repository code, and prepares none itself. See
[Run credential](#run-credential---credential-fd).

### `templates`

Manage workspace templates.

```bash
putnami templates install              # Install all configured templates (default)
putnami templates install <name>       # Install a specific template
putnami templates update               # Update to latest compatible versions (lock and exact pins)
putnami templates list                 # List configured and discovered templates
putnami templates remove <name>        # Remove an installed template
putnami templates validate [path]      # Validate a template manifest (for authors; needs no workspace)
putnami templates test [path]          # Render, then create the project in a temporary workspace, build and test as declared (needs no workspace)
putnami templates package [path]       # Package for distribution (needs no workspace)
```

`templates list` shows each template's name, constraint, installed version, and source (config or workspace). Use `--output=jsonl` for machine-readable output.

`templates test` checks a template in two steps. First it renders the template
into a scratch directory and checks that the result has a `putnami.json`;
`--skip-build` stops here. Then it does what a user does, in a temporary
workspace. The workspace config lists the template's extension and no project,
and holds no language manifest. The template sits at `under-test/templates/<dir>`,
where template discovery finds it. The command installs the extension by name,
runs `putnami projects create` from the template, which adds the project and
runs the extension's project-setup job, then runs the build and test commands
that the extension declares on the created project. An extension that declares
no build command, such as Python's, is tested without it. The command fails
when the extension declares neither. A template whose manifest names no
extension can run only with `--skip-build`. `--channel <channel>` (or `PUTNAMI_CHANNEL`) installs the extension and
creates the project on that release channel, as `putnami init` does.

Template archives contain `putnami.template.json` plus the renderable/static
template content. Source-workspace declarations at the template root
(`putnami.json`, `putnami.features.json`, `features/`, `specs/`, and
`specs.baseline.json`),
root-local state such as `node_modules/`, and root entries whose name starts
with a dot are excluded so a generated project does not inherit the template
project's root SDD identity. `projects create` skips the same entries when it
renders a template from the workspace, so both paths create the same project.
Nested directories are ordinary template content and are copied as authored. `README.md` and `LICENSE.md` are ordinary
optional template content:
they are included when present and are not required to package a template.

### `deps`

Manage workspace dependencies. `install` delegates to the appropriate package
manager via extensions; `add`, `remove` and `prune` edit a project's language
manifest for you, through the `deps-edit` job of the project's extension.

```bash
putnami deps install                       # Install all dependencies (default)
putnami deps add golang.org/x/text@latest  # Add a Go module (sole editable project, or --projects <name>)
putnami deps add rsc.io/quote@v1.5.2 --projects api
putnami deps add @putnami/database --projects web  # Add an npm package to a TypeScript project
putnami deps add zod@^3.23.0 --projects web
putnami deps remove golang.org/x/text      # Drop a Go module and tidy
putnami deps remove golang.org/x/text --dry-run  # Print the planned edit and change nothing
putnami deps prune                         # Remove declared edges no import backs
putnami deps prune --dry-run               # List them and change nothing
putnami deps prune --projects api          # Narrow to one project
```

`add` and `remove` edit one project: the one `--projects <name>` names, or else
the sole project whose extension declares the `deps-edit` job. They run that
job for the project, with the action and the dependencies you pass. A project
whose extensions declare no `deps-edit` job is refused, and the error names its
extensions. `add <module>@none` is a usage error before any job runs, and the
error names `putnami deps remove <module>`. With `--dry-run`, they hand the job
the param `dry-run`, and the job prints the planned edit and writes no file. `@putnami/go` declares the job: it edits `go.mod` and tidies the
module, without `go get`, with the Go the workspace lock pins. A module the add
required that nothing imports yet stays in `go.mod` as `// indirect`, and the
command says so; the next tidy drops it unless code imports it by then. Under `--dry-run`
it makes the edit and the tidy on a copy of `go.mod` and `go.sum`, and prints
each requirement that would change. When that Go is
missing, the error names `putnami install`. See
[the Go extension](../../../go/extension/doc/getting-started.md#project-setup-and-dependency-edits).
`@putnami/typescript` declares it too: it edits the project's `package.json`,
keeps a shared version in the workspace catalog (the root `package.json` for
Bun, `pnpm-workspace.yaml` for pnpm) and references it with `catalog:`, then
installs with the workspace's package manager. See
[the TypeScript extension](../../../typescript/extension/doc/08-workspace-install.md#add-and-remove-dependencies).

`prune` reads the provider view that the last install or build recorded. When a
file that view was recorded from changed since, such as a hand-edited `go.mod`,
`prune` refuses, names the changed files, and asks you to run `putnami install`
first. It removes a `putnami.json` entry itself. It hands a language manifest
entry to the `deps-edit` job of the importer's extension, with the directory of
each target to drop, and reports one whose project has no such job with the
edit to make by hand. Each extension's job runs once. When one fails, `prune`
puts back every `putnami.json` it edited; a manifest an earlier extension's job
edited stays edited.

### `cache`

Manage the local cache store.

```bash
putnami cache clean                 # Delete this repo's cached data (all its worktrees)
putnami cache clean --all           # Delete every repo's cached data on the machine
putnami cache gc                    # GC global build, Go, Bun, and binary stores to their budgets
putnami cache verify --impacted     # Audit deterministic keys, artifacts, writes, and restores
```

`putnami cache` with no subcommand deletes nothing: it lists `clean`, `gc` and
`verify` with their summaries and exits with a usage error. `putnami cache
--help` lists them too.

Build-cache data lives in the machine-global per-repo store at `~/.putnami/store/<repo-id>/`, shared across all worktrees of the repo (override with `PUTNAMI_STORE_DIR`). Go compiler/modules at `~/.putnami/cache/go` and Bun downloads at `~/.bun/install/cache` (for a Bun that Putnami installed, `install/cache` under `~/.putnami/toolchains/bun/bun-<version>`) are shared across **all repositories and worktrees**. `cache clean` therefore clears the build cache for every worktree of the current repo; `cache gc` enforces the separate build, Go, Bun, and artifact-store budgets. Running with `--no-cache` skips Putnami action-cache lookups but still uses the native Go and Bun caches; `--no-cache-projects <selector>` skips them for the named projects and their planned dependents only, so the rest of the selection’s dependency closure keeps its cache. A task that failed is cached too: a re-run with unchanged inputs replays the same failure, with its original output, instead of executing it again — `--retry-failed` forces that one task to run while every other cache hit is kept, and `--no-cache` suppresses the replay without removing the record: only a run in which the task passes at the same key does that, whatever its cache policy or selection. See [Caching](10-caching.md) for the full model.

`cache verify` runs the selected projects' gate tasks, the blocking commands
of `putnami.ci.json` in its order, or those of the CI protocol's default
document (`lint`, `test` and `build`) without one, in
detached temporary worktrees and isolated stores. It requires a clean worktree
and supports the ordinary project-selection flags plus structured output. It
also takes the flags that still shape its runs: `--exclude`,
`--impacted-strict`, `--profile`, `--retry`, `--cpu-policy`,
`--trace-profile` (the trace of the last verified run) and
`--continue-on-error`. See
[Cache Determinism Verification](10-caching.md#cache-determinism-verification)
for its checks and `.gen` classification rules.

Cache subcommands do not support `--dry-run`. Passing it returns a usage error
at parse time.

To share the cache across machines and CI, see the [Remote Build Cache](10-caching.md#remote-build-cache). The cache provider extension owns its configuration.

### `config`

Inspect and modify workspace configuration.

```bash
putnami config show                 # Display merged configuration
putnami config set <key> <value>    # Set a configuration value
```

`config show` displays the fully merged config (global + workspace + local scopes). Supports `--output=jsonl`.

### `context`

Manage assistant guidance.

```bash
putnami context generate            # Regenerate the Putnami guidance block in CLAUDE.md and AGENTS.md
putnami context map                 # Print the workspace orientation map as Markdown
putnami context map --output=json   # Print the map document as data
putnami context pack                # Print each project's agent-context document
putnami context pack --output=json  # Return the documents as data
putnami context pack --task web-app # Print the web-app page and its references
putnami context pack --files a,b    # Print only the checks that apply to files a and b
putnami context pack --impacted     # Print only the checks that apply to the change's files
```

`context generate` writes the guidance block and the agent content of the
extensions the workspace declares by path and opts into, and nothing else. It
writes no host configuration file. `install` and `upgrade` remove the `.mcp.json`
entry that an earlier Putnami wrote.

The block holds the rules and the gate line. A workspace that loads
`@putnami/typescript` gets first a line that names `putnami context pack --task
<name>` as the first step of an app task. A workspace that loads
`@putnami/go` or `@putnami/typescript` gets one line that links the putnami.dev
recipe building an HTTP API with Postgres in that language. The block names the
decision registries in one line and lists no decision. The line follows the
registry form the workspace holds: `decisions/<id>.json` files,
`decisions.json` files, or both across different scopes. The line appears with
a registry's first decision and goes with its last, and those two changes
regenerate the block; any other decision change leaves both files as they were.
The registries hold the decisions in full.

#### `context pack`

`context pack` builds one deterministic agent-context document per project in
memory and prints it. It writes no file. `--output=json` returns the documents
as data, and `--project <selector>` narrows them to one project. The document contract is
`go.putnami.dev/protocol/agentcontext`.

Beside each document, the pack names the `AI.md` of every `@putnami` package
the project's `package.json` depends on, with a bytes/4 token estimate: the
`AI.md` of the workspace project that publishes the package, otherwise the
installed `node_modules/@putnami/<package>/AI.md`. The text output lists them
after the project's document; `--output=json` returns them as `references`,
one entry per project that has any. The document itself does not carry them.

`context pack --task <name>` prints, instead of the documents, what an agent
reads first for a task, in one output under 15 KB. The task `<name>` is the page
`doc/build-a-<name>.md` of a `@putnami` package the project depends on, found
where its `AI.md` is: `web-app` is the page of `@putnami/web`, `postgres-api`
the page of `@putnami/database`. The page comes first and whole, then a footer
that names the `AI.md` and `doc/` directory of each `@putnami` dependency and
the skills installed under `.agents/skills`; the footer is cut first when the
output would exceed its bound. A page that alone exceeds it is printed whole,
without the footer, and a warning on stderr says so. Without `--project`, the
pack reads the one project whose packages ship the page, and names the projects
when several do. `--task` without a name is a usage error. A task no package
ships is an error that lists the tasks they ship; when they ship none, it names
`putnami install` for packages that are not installed, or the installed
versions and `putnami upgrade` for packages whose version ships no page.
`--output=json` returns `task`, `project`, `sources` (the page's path and bytes),
`content`, the text the command prints, and `warnings`.

`context pack --files <paths>` prints, instead of the documents, only the
checks that apply to those workspace-relative files, and no document;
`--impacted` reads the files the change carries against `--baseline`. It lists
each decision of the root or a project registry whose check globs match a file,
with the check; each requirement of the file's project that the file, a test
named after it or, for a source file with no such test, a test of its directory
names a check of, with its budget when it is a threshold requirement (the tests
of a source file's directory still give their budgets when a test is named after
it); and, for a
dependency declaration such as `go.mod`, `package.json` or `putnami.json`, the
architecture domain of its project and the domains it imports from. Each section
names the command that runs its checks and prints at most 8 decisions, 10
requirements and 4 domains, then counts the rest. `--output=json` returns the
entries, each with a stable `key` and its `line`. `--files` with `--task` or
`--project` is a usage error.

A project's `identity.languages` are the `language` members of the workspace
adapters of the loaded extensions (see [Extensions](07-extensions.md)), one for
each extension whose probe the workspace index (`.putnami/workspace-index.json`)
records as claiming the project. The pack reads no file name and runs no probe,
so it lists no language for a project that no declaring extension claims, for a
project whose extension is not installed, or for an extension that declares none.
Run `putnami projects sync` to refresh the claims.

#### `context map`

`context map` prints the workspace orientation map: every project with its
path, tags, dependency edges, endpoint table, config keys, and README summary,
plus the workspace `docs/` index. It prints Markdown by default. With
`--output=json` it returns the map document as data. It writes no file.

The map is a pure projection of committed inputs, so nothing stores it and
nothing can go stale. A build writes no map. It is byte-deterministic on an
unchanged tree: entries are sorted by project path, and the document carries no
timestamp, no absolute path, and no CLI version.

Rendering is a map-reduce in memory:

- **map**: one fragment per project, computed from that project's own
  `putnami.json`, `schema/openapi.json`, `schema/config.jsonschema.json`,
  `README.md` and `schema/` listing, with a digest of exactly those inputs.
- **reduce**: the *live* project set from the workspace manifest plus the
  fragments. A project the workspace no longer contains contributes nothing,
  so deletions and renames need no diffing.

`--projects <list>` and `--impacted` narrow the projects the map prints. The
reduce still runs over every project, so a printed entry keeps every dependency
edge, and the workspace `docs/` index stays.

A project's dependency edges and language identity come from the merged provider
view (`.putnami/workspace-index.json`, which is not committed). On a clone that
has none, every project would resolve from authored config alone and the map
would render without provider-derived edges, a confident wrong answer. So in a
workspace that declares extensions, `context map` refuses and points at
`putnami projects sync`.

### `doctor`

Run a read-only production-readiness preflight over the selected projects.

```bash
putnami doctor
putnami doctor --profile production
putnami doctor --profile production --project /tooling/cli
putnami doctor --profile production --output=jsonl
putnami doctor --machine
putnami doctor --environment --project /tooling/cli
```

Findings are derived from **committed** artifacts — manifests, declared capabilities, required config keys, committed schemas, config shadowing — and graded by deployment profile: under `--profile production` a high or critical finding exits `2`, while `dev`/`test` stay advisory. Config *values* are never read or emitted, so the report is safe to attach to a build log.

Three codes are repository hygiene rather than production readiness and never block a profile: `doctor.missing_readme` reports a project with no `README.md` at its root (a template project, which ships `README.md.template` for the project it renders, and a generated client project are exempt), `doctor.committed_manifest_stability` reports a committed generated artifact whose content is derived from workspace state (a workspace version string, a dependency-closure enumeration, a source binding) instead of the project's own declared inputs, and `doctor.undeclared_schema_commit` reports a project that tracks generated schemas without declaring `options.generate.schema`. The last two are explained in [configuration](05-configuration.md#generated-schema-commit-regime). All three are waivable per project and per field.

`putnami doctor` also checks the workstation the workspace is checked out on. These findings are scoped to the workspace root (`/`), never block a profile, and are waivable. `doctor.agent_hooks_unreachable` reports an agent host that would run none of the hooks the workspace's `putnami install` writes: the user's hook file of that host (`~/.claude/settings.json`, `~/.codex/hooks.json`) holds no Putnami hook for an event the workspace asks for, or `putnami` is not on the `PATH`; a run in CI does not check it. `doctor.agent_hook_failed` reports the last failure of an agent session hook of this workspace less than 24 hours old, from `contributor/sessions/hook.log` under the Putnami home, with its time, host, event and error. `doctor.retired_extension_bound` reports each retired extension the workspace binds, with a message that names its successor: `This checkout binds @putnami/intelligence, which is retired; rebase on the default branch or bind @putnami/cloud.` `doctor.crlf_checkout` reports tracked text files that the working tree holds with CRLF endings while the commit has LF, or `core.autocrlf=true` with no `.gitattributes` rule that sets `eol=lf`. On Windows only, `doctor.long_paths_disabled` reports that the `LongPathsEnabled` registry value (`HKLM\SYSTEM\CurrentControlSet\Control\FileSystem`) is not 1, `doctor.git_long_paths_disabled` reports that Git does not set `core.longpaths`, and `doctor.vc_runtime_missing` reports that `vcruntime140.dll` is not in the Windows system directory, so Biome, which `@putnami/typescript` runs to lint and format TypeScript, cannot start. The human report prints each finding's fix. The production gate inside job commands does not run these checks.

`putnami doctor --machine` skips the preflight and reports the machine load: the one-minute load average divided by the logical CPU count, printed as a ratio such as `0.50`, or `unknown` when the host cannot report it. With `--output=json` the result's `data` is `{"known":true,"oneMinute":2,"cpus":4,"ratio":0.5}`, or `{"known":false}`. Passing `--profile` or `--project` with `--machine` is a usage error.

`putnami doctor --environment` skips the preflight and reports the task environment, read-only, with exit 0. For each selected project (`--project` or `--projects`; every project without one) and each extension it applies that declares an environment catalog, it lists each variable of this process's environment the catalog classes, with its class and what a closed task makes of it: a `setting` equal to the configured value passes, one that contradicts it prints the line to write (`options["<extension>"].environment.NAME` in `putnami.workspace.json` or the project's `putnami.json`, or the native file and entry), a `machine` variable is passed and in the key, a `source` or `credential` reaches only tasks that declare the network effect, and a `location` is passed. It lists each machine file of the catalog that exists, by path, and each unlocked source: an ecosystem whose catalog declares that its lockfiles verify no bytes, or whose lockfiles the project lacks, printed as `unlocked: <ecosystem> (<reason>); its registry configuration is in the key of the tasks that resolve`. An applied extension that declares no catalog is named with what its closed tasks receive: the machine base, their env inputs, the project's `envInputs` and `capabilities`, `TZ` and `LANG`, and no variable of its own (`"noCatalog": true` in JSON). It never prints the value of a credential or a source, the content of a machine file, or the value of a name that holds a secret marker such as `TOKEN`, `SECRET`, `PASSWORD` or `KEY`. With `--output=json` the result's `data` is `{"projects":[{"project":"/app","extensions":[{"extension":"...","variables":[{"name":"...","class":"setting","outcome":"refused","line":"..."}],"machineFiles":[...],"unlocked":[{"ecosystem":"...","reason":"..."}]}]}]}`. Passing `--profile` with `--environment` is a usage error.

The same gate runs inside a job command: `putnami <jobs> --profile production` aborts between plan and execution on an unwaived high/critical finding, so nothing runs against a workspace that would fail the preflight.

### `sessions`

Inspect recorded execution sessions.

```bash
putnami sessions list               # Show recent sessions
putnami sessions list --revision <sha>   # Sessions whose recorded tree sat on that commit
putnami sessions inspect <id>       # Show session details and events
putnami sessions inspect --run <ref>     # A remote attempt by reference; resumes it when not imported
putnami sessions export > sessions.jsonl   # Every retained record, one per line
putnami sessions export --since 2026-09-01T00:00:00Z
putnami sessions summary            # One ledger row per recorded run
putnami sessions summary --command lint,test,build,validate
putnami sessions summary --by-digest    # Task records grouped by input digest
```

Sessions record every job execution with metadata, git state, timing, and JSONL event streams. The gate hard-fails cache-hit-rate and job-count regressions; timing findings warn unless `timing.severity` is promoted to `error` in the baseline. `--scenario <name>` records the session as a named performance reference point instead of refreshing the budget; scenarios are never evaluated by the gate.

With `--output=json`, `sessions list` puts the sessions under `data` as an
array at every count: `[]` when none is recorded, and a one-element array for
one session.

`sessions export` streams the recorded documents themselves, oldest first and deduplicated by session id, so per-run CPU, task counts and cache reuse can leave a worktree before it is deleted. The store keeps 20 records by default; `sessions.keep` in the workspace config changes that (see [05-configuration.md](05-configuration.md#session-retention)).

`sessions summary` reduces the same records to one row per run — commands, selection, task total/executed/reused, `run.cpu.actualMs`, wall and outcome. A run a task spawned is marked nested and never counted as a gate, and `--command <list>` matches the recorded command set exactly, so `--command lint,test,build,validate` lists the gates and none of the builds they spawned. `--by-digest` groups the selected sessions' task records by `inputDigest`, the cache key each task was keyed on, and counts how many executed, reused or failed. See [11-session-recording.md](11-session-recording.md) for details.

### `tree`

Identify the worktree the CLI runs in, by content.

```bash
putnami tree fingerprint                 # One digest, nothing else
putnami tree fingerprint --output=json   # Adds dirty and headSHA
```

The digest covers HEAD, the bytes at every tracked path that differs from it —
recursing through submodules — and the content of every untracked non-ignored
file. It exists because "the same files are dirty" is not
"the same bytes are on disk": `git status` reports paths and status codes, so an
agent that gates a tree and then edits a file it had already dirtied leaves that
output identical, and a path list would accept the gate.

It reads the repository and writes nothing — no session record, no workspace
state — and needs no workspace, so it answers inside any git repository. Every
recorded session carries the same digest for the tree it opened on, under
`tree.fingerprint`. The command and the session run the one implementation of
the calculation, the SDK package `go.putnami.dev/sdk/extension/treefingerprint`.
See [11-session-recording.md](11-session-recording.md#the-gated-tree).

The core CLI has no `tree verify` command: `putnami tree verify …` exits with a usage error. `putnami change verify` from `@putnami/contributor` checks the local evidence of an execute run; [Verify local evidence](../../contributor/doc/05-change-verify.md) describes its modes and the dossier and workflow records it reads. `putnami change finalize` verifies the dossier it publishes in-process. [Commands that left the core CLI](../../doc/02-cli.md#commands-that-left-the-core-cli) lists the move.

### Contributor checks

The core CLI has no `contributor` command. `putnami contributor …` exits with a usage error unless an installed extension declares that root. `putnami doctor --machine` reports the machine load, and `putnami change language <mode>` from `@putnami/contributor` checks English-language signals; [Commands that left the core CLI](../../doc/02-cli.md#commands-that-left-the-core-cli) lists the move.

### Proposal publication

The core CLI has no `proposals finalize` command: `putnami proposals finalize …` exits with a usage error. `putnami change finalize` from `@putnami/contributor` publishes the current branch as a proposal; [Publish a proposal](../../contributor/doc/06-change-finalize.md) describes its flags and the evidence it consumes. [Commands that left the core CLI](../../doc/02-cli.md#commands-that-left-the-core-cli) lists the move.

### Workload composition and qualification

The core CLI has no `compose` or `qualify` command. `putnami qualify <project>` runs in `@putnami/dev`, which every language extension depends on, and so does `putnami serve`, whose supervisor `@putnami/dev` declares and which starts a workload with the workloads it calls. `putnami compose` is removed: `putnami compose …` exits with a usage error that names `putnami serve <project>`, and `putnami qualify …` exits with a usage error unless an installed extension declares that root. [Workload qualification](../../dev/doc/01-workload-qualification.md) describes both commands, and [Commands that left the core CLI](../../doc/02-cli.md#commands-that-left-the-core-cli) lists the move.

### `report`

Read back the bounded synthesis a finished run recorded under `.putnami/reports/<session-id>.json`.

```bash
putnami report                                    # The newest CLI-driven run's report
putnami report --session 20260723-002049-9108d9   # One report, by session ID
putnami report --output=json                      # The recorded document itself
```

Where a session is the run's full debug payload, the report is the small closed document a longitudinal consumer files: the run's verdict and counts, one row per root command (tests, coverage, fresh wall, error and warning totals), and a bounded, prioritized job list with failures first.

Three behaviors are contract, not presentation:

- **`--output=json` prints the recorded document RAW** — no result envelope, and the bytes on disk rather than a re-serialization. The report *is* the contract a consumer binds to (`reportFile`, [protocols/cli doc/03-report.md](../../../protocols/cli/doc/03-report.md)), so a CI runner posts this output verbatim and a member added by a newer producer survives an older reader. Failures still use the standard envelope.
- **No report is exit `1`**, not a usage error: the document is written at finalize, so an interrupted run records none, and "the last run was killed" is an answer about the workspace.
- **The default lookup withholds reports of ephemeral sessions, such as `cache verify`.** A background run must not answer "what did my last run do"; `--session <id>` reads any report by name, ephemeral runs included.

Because a killed run writes nothing, the newest report can belong to an *earlier* run. A consumer that files a report against a commit verifies `git.sha` instead of trusting recency.

### `migrate`

Migrate Putnami's own workspace files forward.

```bash
putnami migrate vnext --check       # Report the pending putnami.lock.json migration (read-only)
putnami migrate vnext --apply       # Perform it
```

`vnext` migrates a v4 `putnami.lock.json` to the current format, version 5. It records the task-contract version each installed extension manifest already declares, then performs the explicit projection that initializes current-format dimensions such as `toolchains` and `agentArtifacts`. It never changes a pin, resolves a version, or contacts a registry. No lifecycle command migrates a committed lock as a side effect.

Every command, `migrate vnext` included, **refuses** a lock below version 4: delete it and run `putnami install` to write a current one.

- `--check` (the default) writes nothing. It exits `0` when the lock is already migrated and `2` when a migration is pending, so CI can gate on it. `--output=json` emits the plan in the standard result envelope.
- `--apply` performs the conversion atomically (temp file + rename) and is idempotent — running it twice leaves identical bytes.
- A pinned extension that is not installed cannot have its contract read, so it is reported under "Not recorded" and left alone rather than guessed at. Install it and re-run to record it.

### `telemetry`

Manage anonymous usage telemetry.

```bash
putnami telemetry status            # Show effective state, precedence rule, and this run's ci and agent
putnami telemetry on                # Explicitly enable telemetry
putnami telemetry off               # Disable telemetry
putnami telemetry show              # View buffered events pending flush
```

Telemetry is on by default for every job run: interactive, scripted, in CI or
under a coding agent. The first run that records on a machine prints a one-line
notice on stderr. `telemetry off` is an explicit opt-out and deletes the local
buffer and the week and month markers. No identifier leaves the machine. See
[12-profiling-and-telemetry.md](12-profiling-and-telemetry.md).

### `machine`

Show, stop, or turn on or off the machine process: one supervisor per machine
and user, and behind it one engine worker per CLI executable and worktree in
use. A run that a worker serves is the same run as one in its own process,
with the same keys, results and exit code; the worker only keeps the process
warm.

```bash
putnami machine status              # The supervisor, its workers and why runs do or do not use it
putnami machine stop                # Stop the supervisor and its workers once no run is active
putnami machine on                  # Let runs go through the machine process
putnami machine off                 # Run every command in its own process, and stop the machine process
```

The machine process is on by default on Linux and macOS; `putnami machine
off` turns it off. A run that finds no supervisor runs in its own process and
starts one, detached, when it ends; the next run goes through the worker of
its executable and worktree. Each worktree has a worker of its own,
so two worktrees run at once; a second command in a worktree whose worker is
busy waits for it. Work the two worktrees have in common is computed once:
a task one run is executing is awaited by the other, which restores its
entry. Each run admits its jobs on its own, as in its own process; with
`"cpuShare": "fair"` in `~/.putnami/machine.json` (or `machine.json` under
`PUTNAMI_HOME`), the supervisor shares the CPU between concurrent runs
instead, so that they progress evenly, at the cost of a later finish for the
last one. A run always runs in its own process in CI (`CI`, or a CI
service's own variable), in a hosted run (`--credential-fd`), when a job of a
run starts it, in watch mode (`--watch`, `-w`, or a serve workload), for
`publish`, `deploy` and `release`, from a terminal whose input or output is
redirected, when the worker's limits, groups, priority or control group
differ from the command's, and whenever the supervisor or the worker refuses
or fails before the run starts. A worker that ends during a run makes the
command run again in its own process.
At a terminal, the worker gives the run a pseudo-terminal that the command
relays: the output, prompts, Ctrl-C and the window size behave as in a run
in its own process. Ctrl-Z suspends the command; the run goes on and its
output waits until the command resumes.
On Linux, a worker answers a request it served before from memory when the
worktree, Git's state and the Putnami home's runtimes and toolchains did not
change since, and the store still holds each cache entry a task of the held
run was served from: the run records the held results in its session without
looking a task up or restoring it, stamps each entry's last use as a cache hit
does, and exits as the held run did. An entry evicted or published again since
makes the run compute as usual. Such a run starts no Git process: the
worker reads its witness of the index's entries from the index itself. It
asks Git instead for an index it does not read, such as a sparse index, or
when a variable points Git at another index or repository; and it asks Git
again where the repository is when what Git finds it from moved: a `.git`,
the repository's configuration, `HEAD`, the request's Git variables. Once the
worker holds such an answer, the next identical request does not load the
workspace or plan either; a bare command, which selects its projects from the
last successful run, and a `--debug` run still do. An unchanged `validate` and
`validate-workspace` are answered the same way: the steps that read the change
history since the run's impacted baseline, such as the breaking marker, are
cached under a key that holds that history. A bare run reads its baseline from
the last successful run, which no witness sees, so the worker answers it only
when each such step reads the history of the same baseline as the held run.
A worker holds a run only when it executed no task and wrote nothing in the
worktree. A job command that executed tasks, such as a cold run or a run after
an edit, is settled once it returned: while no request is waiting, the worker
runs the same command again in the background, so that the next unchanged
request is answered from memory. That settling run executes no task, restores
no output that differs, asks no remote cache, records no session, publishes
nothing and runs no hook: a task it cannot serve from the local store as the
tree stands ends it, and the worker then holds nothing. It starts two seconds
after the run returned, so that the outputs the run wrote are recorded, and a
request that arrives stops it at once. It also waits while another worker
serves a run, such as another worktree's, which would finish later for the CPU
it takes: a run another worker starts stops it, and it starts again once no
other run was served for the two seconds since the last one ended. Past three such stops, it runs to its
end. A command whose CLI or command hooks
would run, and a command other than a job command, is never settled.
`PUTNAMI_MACHINE_SETTLE=off` in a command's environment keeps it from being
settled.
A run of the request the worker holds on a tree changed since then takes what
the held run loaded and planned when no changed path can move it, and answers
from the held run each task the change does not reach. It loads and plans
again when a changed path is a Putnami configuration, `.gitignore` or
`.gitattributes` file, a contract document (`schema/openapi.json`), a file a
step's activation read or an entry created or removed in a directory it
listed, or a source of an extension discovered in the worktree; when a changed
path is no regular file: a directory, a link or a removed entry; when the
selection reads the change
(`--impacted`, a bare command); and when a metadata input the workspace probe
records changed, such as a Go or TypeScript source, and the probe, answered
again, answers otherwise. The version snapshot is read again, since its dirty
hash folds the change. The settling run that follows plans the tree itself;
when the fingerprint of its plan differs from that of the plan the run took,
the worker withdraws everything it holds
([ADR](adr/a-warm-change-reuses-the-held-plan-when-no-changed-path-reaches-it.md)).
The worker only names the paths of the worktree that changed and the
directories its watcher does not enter (such as `node_modules`, `dist` and
`vendor`), and the run decides from its plan which tasks they reach. Such a
directory that a run removes, as a TypeScript build does its `dist` before it
writes it again, is a change of that run alone: the unchanged run after it is
held, and the one after that is answered from memory. A task
is computed when a changed path or a build stamp the run rewrote can change a
file its key reads, which files it reads or a fact of the tree its key folds;
when a changed path touches an output it declares; when its key may read
under a directory the watcher does not enter, which the store's walk of a
recursive pattern skips below its starting directory; when its extension's identity or implementation
moved; when a dependency its key folds is computed; when a computed task
ordered before it may write a file its key reads; and, for a source-bound
task, when a computed task may write in its project before its lookup, or a
directory the watcher does not enter lies in its project, unless Git ignored
it whole both when the held run read the tree and now. A
computed task is keyed, looked up, restored or executed as in any run, and the others
keep their held keys, results and artifact digests. The run answers no task
from the held run when the plan differs, when anything the worker witnesses
outside the worktree moved, such as a commit, when a changed path is one no
key reads or a Putnami configuration, `.gitignore` or `.gitattributes` file,
when the journal lost events, when more than 256 paths changed, or when a
remote cache negotiates the plan, which keys every task. A task that keys on
Git candidates may read any path of the repository, so any change reaches it.
`putnami machine status` shows how many tasks the last such run answered,
keyed and looked up, how many workspace loads and plans it computed, and why
it loaded and planned again. On macOS, which has no watcher, every run computes.

```mermaid
sequenceDiagram
  participant C as putnami build
  participant W as worker
  participant S as local store
  C->>W: request (executes tasks)
  W-->>C: exit code
  Note over W: holds nothing: the run executed tasks
  W->>W: wait 2 s, the file index's margin
  W->>S: settling run: keys and lookups, no execution, no write
  Note over W: holds the settling run
  C->>W: same request, unchanged tree
  W-->>C: answered from memory
  C->>W: same request, one source file changed
  Note over W: the journal names the changed path:<br/>no load or plan reads it, the held plan is taken
  W->>S: keys and lookups of the tasks the change reaches
  W-->>C: the others answered from memory
```
`putnami machine status` shows why the last command ran in its own process,
and whether the last run a worker served was answered from memory, and
without loading and planning, or why it was not, and whether the last
settling run is held, or why not. A worker checks the input
record's sampled digests once the run returned; status says how many and how
long, and names one that differed, after which the worker holds nothing and
the next run collects every digest. A command a worker refuses because it
started in another process context (identity, groups, limits, priority or
control group, such as a supervisor another session started) says so in one
line on stderr, and runs in its own process.
`PUTNAMI_MACHINE=off` turns it off for one command and `PUTNAMI_MACHINE=on` on;
`machine on|off` records the user's choice in `machine.json` under the
Putnami home. The supervisor lives in `$XDG_RUNTIME_DIR/putnami` on Linux,
`$TMPDIR/putnami-<uid>` on macOS, else `~/.putnami/machine`, a directory only
the user can open; it accepts only connections from its own user. A worker
stops after an hour with no run, the supervisor after three hours with no
worker. A supervisor whose socket is removed, with its directory or alone, or
replaced, stops with its workers, at once on Linux and within a minute on
macOS, since no client can reach it again, and one whose directory is gone
when it starts exits without creating it
([ADR](adr/an-unreachable-machine-supervisor-stops.md)).

### `completion`

Generate shell completion scripts.

```bash
putnami completion bash
putnami completion zsh
putnami completion fish
```

Pipe the output to the appropriate completion file for your shell.

Completion reads a word typed with quotes or backslashes as the shell will run
it, and runs none of it. A command alias that holds a space or a `$`, typed as
`putnami 'ship it' --`, completes with the flags of its command.
In bash 4 and later, which split a word at each colon, completion keeps a
colon inside its word: `putnami build:prod --` completes with the flags of the
command that `build:prod` names. Bash still splits a word at an equals sign, so
an alias that holds one gets no command flags.

The script embeds the project names the workspace resolves. On a workspace with
no index, `completion` writes the same provider-view warning as `projects list`
to stderr, and the script on stdout is unchanged. `--quiet` hides the warning.

### `help`

Renders the generated reference (see the note at the top of this file). It is
the only command with no behavior of its own to document here.

## Global Flags

The global flag vocabulary — project selection, execution, output, and advanced
flags, each with its accepted values and its default — is catalog data, so it is
generated rather than restated here:

```bash
putnami help                 # categorized global flags
putnami help --markdown      # the same, plus per-command flags
```

`putnami help` leaves out a flag that only extension commands read, such as
`--retry` or `--max-parallel`, unless a loaded extension declares a job command
or a command group. It also leaves out a flag that only an absent provider
gives meaning: `--where` without a runner provider, `--providers` without a
credential provider, and `--cache-trust` without a cache provider. Outside a
workspace no extension is loaded, so it lists none of them. It hides no
provider flag when an extension of the workspace does not load. The man page,
the Markdown reference and shell completion list the same flags.
`--credential-fd` is always listed, because a hosted launcher reads it from the
help of the pinned CLI.

A core command refuses a flag that only extension commands read, unless its own
entry declares the flag. `putnami projects list --dry-run` and
`putnami projects list --serve-env -` fail with a usage error that names the
flag and the command, because `projects list` reads neither, and
`putnami help projects list` does not list them. The commands that read
`--dry-run` or `--continue-on-error` declare them: `projects sync`,
`deps add`, `deps remove`, `deps prune` and `upgrade` take `--dry-run`,
`upgrade` and `cache verify` take `--continue-on-error`, and `doctor` takes
`--profile`. Job commands and extension command groups accept every flag.
With `--help`, the command prints its help instead of refusing the flag.

`putnami help` also documents the smart default selection: with no target, a
feature branch runs `--impacted` against the trunk, while `main`/`master` uses a
local same-command/same-params run marker first, then an active remote-cache run
marker, and falls back to every project.

Global flags end at the first `--`. Every argument after it reaches the job as
written and sets no global flag, so `putnami run my-job -- --verbose` passes
`--verbose` to the job and leaves the CLI's own output unchanged.

A built-in command that runs no job reads no arguments after `--`, so it
rejects a `--` with a usage error: `putnami cli use -- --global` stops
before it switches anything.

### Credential provider: `--providers`

`--providers <list>` lets this process ask the workspace's credential provider
for registry credentials. The list is a comma list of `install` and `publish`;
the flag can repeat, and `PUTNAMI_PROVIDERS` supplies the list when the flag is
absent. The flag wins over the variable. Any other value is a usage error that
names its source. The feature is off by default.

```bash
putnami install --providers install
PUTNAMI_PROVIDERS=install putnami build --projects my-app
```

| Value | Credential | Used by |
|---|---|---|
| `install` | `read` | the CLI's archive downloads: extensions, templates, agent workflows, the CLI binary |
| `publish` | `publish` | a release-set publish through the provider's session, when it negotiates `publication-v1`; the provider uploads with this credential, and the engine never asks for it |

The choice holds for one process. The CLI removes `PUTNAMI_PROVIDERS` from the
environment of the tasks, hooks and extension commands it starts, so a nested
`putnami` starts with the feature off unless its own command line turns it on.
The one exception continues the same invocation: when `upgrade` restarts into
the CLI it just installed, it sets `PUTNAMI_PROVIDERS` to the list this process
enabled, from the flag or the variable.

The credential provider is the one installed extension that declares the
`credential-provider` command
([`protocols/registry`](../../../protocols/registry/README.md),
[ADR one-credential-call-per-purpose](../../../protocols/registry/doc/adr/one-credential-call-per-purpose.md)).
The CLI starts it on the first download that needs a credential and asks it
once per credential for the whole process, again only when the credential
nears its expiry. When `publish` is on, the CLI starts it before the first
hook instead, locally as on a hosted run, so the publish credential stays in
a provider that started before any repository code.

When the provider also echoes the `publication-v1` and `uploader-v1`
capabilities, a release-set publish runs through that one session
([ADR publication-uploads-leave-the-engine](adr/publication-uploads-leave-the-engine.md)):

1. The provider resolves the channels. No release-set provider process starts.
2. The engine opens the plan once, after every task that neither publishes nor
   depends on a task that publishes has succeeded. A bound request opens after
   its barrier commands.
3. Each publication job packs its members into a private outbox that
   `PUTNAMI_PUBLICATION_OUTBOX` names, and receives no registry or cloud
   credential. A publication job whose result is reused from a cache, or
   shared with another run, packed nothing in this run, so the release refuses
   the run and names the job.
4. The engine reads the outbox, refuses a member the plan does not assign to
   that job, and sends each npm, Go module, OCI and Put registry member to
   the session in one `upload` request. The provider hashes every packed file
   again and uploads it with its own `publish` credential; the engine asks
   for none.
   The engine compares the answered digest with the packed one, and each
   upload node reports one `published-member` event in the session. A put or
   archive member whose version names the plan's commit may be answered
   `adopted`: an earlier attempt of that commit published the version, and
   the engine releases the stored digest the answer names. An
   upload is sent once, bounded by 10 minutes plus 1 minute per 256 MiB of
   the member's files; an upload the provider does not answer in time ends
   the session, and the run fails.
5. The engine releases the set over the same session. A refusal names its code
   and moves no channel.

A Put registry member is a release archive (ecosystem `archive`) or a config,
migration or site-content member (ecosystem `put`). The engine sends it to
the session for the project's `registries.put.registry`, else the default Put
registry, and the provider uploads its blobs and manifest with
[`put-write/v1`](../../../protocols/put/README.md), which moves no channel.
Its digest is the SHA-256 of the manifest payload the registry stores. The
engine refuses the release when a selected Put registry member has no upload
from an upload node, or when a job reports one itself.

A provider that echoes `publication-v1` without `uploader-v1` cannot publish
for this CLI. On a hosted run, or when `publish` is on, the command fails
before the first hook with an invalid-configuration error (exit code 2) that
names the provider's extension and asks you to upgrade it.

The plan names the commit, its members and the channel heads, and nothing of
the run that opens it, so a local run and a hosted run of one commit open the
same plan and release the same set.

Without the echo, the release set publishes through its release-set provider,
unchanged.

- **No provider.** When no installed extension declares the command, the flag
  changes nothing: every download uses the host-keyed credential
  (`putnami cloud registry-token --host <host>`), as without the flag.
- **Two providers.** When two extensions declare the command, the first
  download that needs a credential fails and names both. A command that
  downloads nothing, such as `putnami extensions remove`, still runs.
- **Hosts.** The provider's credential names the hosts it is valid for. A
  download from any other host uses the host-keyed credential.
- **No credential.** A provider that holds no credential answers that it has
  none, and downloads use the host-keyed credential.
- **Refusal.** A provider refuses only when policy forbids the purpose, for
  example a suspended account. A refusal fails every download of that purpose,
  whatever its host, with the refusal code. The CLI never retries it with
  another credential.
- **Provider failure.** When the provider crashes, times out or answers a
  malformed line, the download fails. The CLI tries the provider again for a
  download that starts 30 s later or after, and restarts it first when it
  exited.

Downloads that run before the command line is parsed, such as a cold
workspace-pin launch, keep the host-keyed credential. Extension processes keep
it too in this release. With
[`--credential-fd`](#run-credential---credential-fd), no download of the CLI
uses the host-keyed credential, and an extension process that asks for one
through the SDK's `registrycred` helpers gets none.

A `--where remote` run carries the list in the execution request only when the
runner provider echoes the `invocation-providers-v1` capability at initialize;
the executing engine then enables exactly those purposes and ignores its own
`PUTNAMI_PROVIDERS`. The one exception is `publish`: a request without
`invocation.publication` plans no publication, so the executing engine leaves
`publish` off and says so on stderr. When the runner provider does not echo the capability,
the CLI refuses the run with a usage error that names it, before anything is
submitted.

### Run credential: `--credential-fd`

`--credential-fd <n>` reads the run credential from the open descriptor `<n>`.
A hosted runner uses it to give the engine a credential that no process the
repository controls can read: `./putnamiw`, a hook, a task, or an extension
command. The runner writes the credential into a pipe, closes the write end,
and starts the CLI binary with the read end open as descriptor `<n>`. Start the
binary itself, not `./putnamiw`: the wrapper is a repository file, and any
process that holds the descriptor can read it.

```bash
putnami build --impacted --credential-fd 3 3< <(printf '%s' "$RUN_CREDENTIAL")
```

- **What it reads.** The CLI reads the descriptor to its end, at most 16384
  bytes, before it starts any process or reads the workspace. One trailing
  newline is removed. An empty credential, a credential that holds whitespace
  or one over the bound is a usage error that names the flag and the
  descriptor, never the bytes. So are a descriptor that is not open, a
  descriptor below 3 (the standard streams), a value that is not a number, and
  the flag given twice.
- **Nothing is kept.** The CLI closes the descriptor once it has read it, so no
  process it starts inherits it. The credential goes in no environment variable
  and no file, and the CLI never prints it. With the flag, the CLI also removes
  `PUTNAMI_CACHE_TOKEN`, `PUTNAMI_CLOUD_TOKEN`,
  `PUTNAMI_SESSION_REPORTER_TOKEN` and `PUTNAMI_LOG_REPORTER_TOKEN` from its
  environment, so no process it starts receives any of them. For each
  variable that held a value, one line on stderr says so. A job that publishes
  with `PUTNAMI_CLOUD_TOKEN` therefore fails on a run with the flag. A
  session reporter or log reporter receives the run credential over its
  protocol instead ([session reporting](16-session-reporting.md#hosted-runs)).
- **The same invocation keeps it.** When the CLI replaces itself with the
  pinned CLI of the workspace, or restarts into the CLI `upgrade` just
  installed, the next image receives the credential on a new descriptor, and
  its command line names that descriptor with `--credential-fd`.
- **A hosted run accepts only a pinned CLI at or above the custody
  level.** The custody level numbers what a CLI guarantees for the
  credential. This CLI is at level 2, and its `--help` line for
  `--credential-fd` ends with `custody level 2`. Before the CLI replaces
  itself with the pinned CLI, it runs `<pinned CLI> --help` in an empty
  temporary directory, with only `PATH`, `HOME`, `PUTNAMI_NO_RELAUNCH=1` and
  `PUTNAMI_NO_AUTO_INSTALL=1` in its environment. When that help lists no
  `--credential-fd`, advertises no custody level, or advertises a lower one,
  the run stops with exit 2 and a message that names the pinned version:
  move the pin with `putnami pin <version>`. When the help cannot run, the
  run stops with exit 1. Without the flag, the CLI runs no such check.
- **A hosted run needs an artifact store outside the workspace.** With the
  flag and neither `HOME` nor `PUTNAMI_ARTIFACT_DIR` set, the store would be
  `<workspace>/.putnami/artifacts`, where the repository could commit the
  pinned CLI or an extension runtime. The run stops with exit 2 before it
  reads the workspace.
- **No Putnami command runs inside a credentialed fetch.** The engine sets
  `PUTNAMI_HOSTED_FETCH=1` in the dependency fetch that receives the job
  credential, and in no other job. A CLI started with that variable set
  stops with exit 2 before it reads the workspace or loads an extension.
  Extensions advertise no custody level, and the engine starts every fetch.
  A fetch built on an older extension SDK can
  start `putnami cloud registry-token`; that command fails instead of
  running the workspace's extensions beside the credential. Move the
  extension's pin with `putnami upgrade`, run without the flag, and commit
  the lock.
- **Store extensions and the workspace's path extensions run.** With the
  flag, the CLI runs the extensions it installed from the artifact store and
  the workspace's own path extensions: a workspace project with a
  `putnami.extension.json`, or an `extensions` entry whose key is a path
  inside the workspace that starts with `/` or `./`, such as
  `/tools/my-extension`. Any other key names an extension, and the CLI loads
  the build the lock pins from the artifact store, even when a workspace
  directory or project has that name. When that build is not installed, the
  CLI skips a project of that name with a reason that names the pin, and the
  extension stays absent. The CLI skips any other extension with a reason:
  one from an absolute path, or from a path that resolves outside the
  workspace. It also skips, with a reason of its own, an extension whose path
  lies inside a `node_modules` directory at any depth. `putnami extensions
  install <path>` accepts only a path extension of the workspace. The CLI reads no registry that the workspace
  declares: `PUTNAMI_REGISTRY_PUT_URL`, `PUTNAMI_REGISTRY_URL` or the default
  registry decides.
- **A path extension serves no provider, except in a source workspace.** With
  the flag, the CLI removes the `credential-provider`, `cache-provider`,
  `runner-provider`, `session-reporter`, `log-reporter` and
  `cloud-release-set` commands of a path extension. The extension still loads.
  When a run needs a provider and no store extension serves it, the error
  names each path extension and command that the CLI removed. A run whose
  CI configuration needs such a provider fails before any job:
  `cloud-release-set` when `putnami.ci.json` declares a rule that publishes.
  The pull request then fails, not the publish on `main`. The cache provider
  is no such need: a run without it says so once and builds locally. To fix it, declare the
  extension by name instead of by path in `putnami.workspace.json` and pin it
  from the registry. Every provider
  comes from a store extension, except in a source workspace (next item). The
  path extension's other commands, jobs and hooks run after the credential's
  last handoff, as the next items describe.
- **A source workspace serves its own providers.** In a workspace whose lock
  records `cli.source: "workspace"`, the CLI keeps the provider commands of a
  path extension whose `runtime.prepare` builds its runtime. It starts the
  runtime that [`putnami extensions prepare`](#extensions-prepare) admitted to
  the artifact store before the run, and runs no prepare command and no
  toolchain probe for it. `./putnamiw --print-engine` runs that command; start
  the run with the `HOME` and `PUTNAMI_ARTIFACT_DIR` that command had. When an
  input of the runtime changed since, the store has no runtime for it, and
  loading it fails with a message that names `./putnamiw --print-engine`. The
  provider is then unavailable. A run in which a job, hook or workspace probe
  of that extension also runs the runtime fails with that message.
- **The committed files stay as they are.** With the flag, `putnami install`
  writes no `putnami.lock.json`, `bun.lock`, `.npmrc`, `go.work`, `go.mod`,
  manifest or assistant content (`AGENTS.md`, agent workflows).
  A configured extension or template that the committed lock does not pin
  fails the install: run `putnami install` without the flag and commit the
  lock.
- **Toolchains come from outside the workspace.** With the flag, the CLI starts
  no toolchain candidate that resolves inside the workspace, such as a Go
  release the workspace holds under `.putnami/extensions`, and no step
  installs one. The runner provides the pinned Go, bun and uv on its `PATH`,
  in `GOROOT`, or in the Putnami home.
- **No process starts with the credential after repository code.** Once a
  hook, a task, a path extension's runtime, its workspace probe or the probe
  of a runtime toolchain that its manifest declares has started, the CLI
  gives the credential to no new process: a fetch job, a cache provider or a
  credential provider that would receive it later fails the run with an
  error that names both, and a reporter that would receive it later fails
  its delivery. With the flag, the store extensions' dependency fetch runs
  first, then the remote cache provider starts, then the selected reporters
  start, then the path extensions'
  `workspace-fetch`, then the install hooks, the installers, the `before`
  hooks and the tasks. Only the store extensions' dependency fetch receives
  the job credential. It starts no path extension's runtime. A path
  extension's `workspace-fetch`, and a `workspace-fetch` that a plan or an
  alias selects, run offline, like any other task. In the store extensions'
  dependency fetch, a `workspace-fetch` task that is not its extension's own
  runtime (`{extensionRuntime}`) fails a hosted install before it starts, and
  no job runs an extension's `preBuild` hook.
- **A credential holder is a native executable.** With the flag, a cache
  provider or a credential-provider starts only as its extension's native
  runtime: its task command is `{extensionRuntime}`, and the runtime
  executable is a regular file in the format of the host: ELF on Linux,
  Mach-O on macOS, PE on Windows. A `#!` script, a link or a file of another
  format is refused. Any other holder, such as a shell launcher or a bun or
  node entry, fails the run before its first hook, with an error that names
  the holder and `{extensionRuntime}`: a launcher or an interpreted entry
  reads more store files after it starts, when repository code may have
  rewritten them. The CLI cannot check what a native runtime reads after it
  starts, so a provider that serves a hosted run loads nothing from the store
  once it runs. A hosted run with a remote cache therefore needs an
  `@putnami/cloud` release whose `cache-provider` task runs
  `{extensionRuntime}`: move its pin with `putnami upgrade`, run without the
  flag, and commit the lock. A session reporter or a log reporter follows
  the same rule but does not fail the run: one that is not its native
  runtime, or that does not speak session reporting v2, starts without a
  credential and without its token, and the CLI prints why. Without the
  flag, a provider starts as its task declares.
- **`putnami upgrade` refuses the flag.** An upgrade rewrites the lock that a
  hosted run executes as committed. Upgrade without the flag and commit the
  lock.
- **Watch refuses the flag.** `--watch`, and a command whose traits declare
  the `serve` workload, such as `serve`, which watches by default, stop with
  exit 2 before anything starts. Each watch iteration starts after
  repository code ran, when the CLI hands the credential to no new process,
  and a hosted runner runs one finite invocation per fresh sandbox. Run a
  finite command, such as `putnami build`, without `--watch`.
- **Extension command groups refuse the flag.** A command group that an
  extension adds, such as `putnami cloud …`, resolves its remote cache only
  after the install ran repository code, too late for the cache provider of
  a hosted run. It stops with exit 2 before anything starts. Run a job
  command, such as `putnami build`, or a built-in command, such as
  `putnami install`.
- **One credentialed invocation per fresh sandbox.** The runner passes
  `--credential-fd` to one invocation per fresh sandbox: a fresh checkout,
  `HOME`, artifact store and `TMPDIR`, in a container or VM that no earlier
  process outlives. An earlier invocation's repository processes can leave
  `.git/config` entries that git runs, such as `core.fsmonitor` or
  `core.hooksPath`, untracked state under `.putnami`, a rewritten store or
  home, and detached daemons. `putnami build --credential-fd <n>` installs
  the workspace itself; run no separate `putnami install` with the flag
  first.
- **The first downloads use the user scope's provider.** The pinned CLI and
  the lock-pinned extensions download before the workspace's credential
  provider starts. A credential-provider declared by an extension of the user
  scope (`~/.putnami/user`) serves the `read` purpose for those downloads, and
  for no other. It receives the run credential in `initialize` only, and
  stops before the pinned CLI starts and before the workspace's provider
  starts. `--providers install` or `PUTNAMI_PROVIDERS=install` enables it
  without `--credential-fd`. A workspace extension never serves these
  downloads. Without the flag and without a user-scope declarer, they keep
  the host-keyed credential.
- **No host-keyed credential.** With the flag, no download of the CLI uses
  the host-keyed credential, and the CLI never starts
  `putnami cloud registry-token`, the child that answers it: that child is a
  CLI without the run credential that loads the workspace's extensions.
  `putnami projects create` skips the module-origin credential it asks for
  without the flag. An extension process that asks through the SDK's
  `registrycred` helpers starts no such child either: the helpers start no
  process when `PUTNAMI_OFFLINE_DEPENDENCIES=1` is set or the engine handed
  the job a credential descriptor, even one that holds no credential. A
  download that no credential-provider serves goes out without a credential.
  When the registry refuses it (HTTP 401, 403 or 404), the run fails with an
  error that says to install a user-scope credential-provider with
  `putnami extensions install --user <extension>`. A 404 also says that the
  version may not exist.
- **Linux.** The CLI marks itself non-dumpable (`prctl(PR_SET_DUMPABLE, 0)`)
  before it reads the descriptor. It does the same when `--providers` enables
  a credential provider, with or without `--credential-fd`. A process of the
  same user can then no longer read its `/proc/<pid>/environ` or
  `/proc/<pid>/mem`, list its descriptors, or attach to it with `ptrace`. A
  process with `CAP_SYS_PTRACE`, such as root, still can. The mark covers the
  CLI only: the processes it starts begin dumpable.
- **macOS.** The descriptor handling is the same. macOS has no equivalent of
  the non-dumpable mark that a process can set without side effects, so the
  CLI sets none.
- **Windows.** The flag is a usage error: "--credential-fd is not supported
  on Windows".

The flag changes no cache key and no run marker: every task receives the
arguments of the same invocation without it. Without the flag and without
`--providers install`, the CLI behaves exactly as before.

### A verb's supervisor: `putnami serve`

A verb whose declarer names a `supervisor` hands the verb typed alone to that
command.
`@putnami/dev`'s `serve` verb names `serve-up`, so `putnami serve`, with its
flags and its selection, runs `serve-up` once instead of planning the selected
projects' serve steps:

```bash
putnami serve                     # the serveable projects of the workspace
putnami serve web --inspect       # web, with the serve flag it declares
putnami serve --tag journey       # the projects that carry the tag
```

The CLI runs the supervisor as it runs an interactive subcommand of a group:
in the workspace root, uncached, inheriting the terminal, with the job context
of an interactive launch. Its flags are the supervisor's own and those of every
job of the verb; any other flag is a usage error. The preview flags follow the
interactive rules: `--plan` is refused, and `--dry-run` reaches the supervisor
only when its own command declares a `dry-run` flag, whatever the verb's jobs
declare. `--impacted` is refused whatever the
preview flags, since a running system is not a diff, and so are `--where`
off this machine and a selection that matches no project, in the engine's
words. The
resolved deployment profile, `dev` unless `--profile` names another, reaches
the supervisor as the `profile` param, so the member runs it starts apply it.
The supervisor's environment carries `PUTNAMI_SUPERVISOR`, the verb, which no
planned job receives, and a run of the verb that inherits it without
`--serve-env` is refused, so a supervisor never starts itself again. The job context also carries
`supervisor`, three sets of project ids the CLI resolves from the whole
workspace, whatever directory the command was typed in:

| Set | Projects |
| --- | --- |
| `serveable` | Those for which the CLI plans a step of the verb when the project is named directly, whatever the workspace's default tag exclusions. |
| `selected` | With no selector, those `putnami serve --all` plans a step for under the same `--tag`, `--exclude-tag` and `--exclude`; with `--projects` or a positional, what the selector resolves to under the same flags. |
| `excluded` | Those `--exclude` names. |

Each generated client among the context's `workspaceProjects` names the
project it is bound to, `boundProvider`: the one project whose committed
contract declares its service.

Every other invocation plans the verb through the engine, as a workspace whose
vocabulary names no supervisor does: the verb combined with other commands
(`putnami build,serve`), a supervised member run (`--serve-env`), and a
workspace that disables the declaring extension or the supervisor's command.
The member runs a supervisor starts are such runs.

### Supervised serve run: `--serve-env`

`--serve-env -` reads the process environment of a run's serve steps from
stdin, so a supervisor, such as a test harness or a process manager, can start
a workload with the URLs and the `CONFIG_DATA` document it needs. Stdin holds
one JSON object whose members are strings. `-` is the only accepted value.

```bash
printf '%s' '{"API_ORIGIN":"http://127.0.0.1:43120"}' |
  putnami serve --projects api --port 0 --no-watch --serve-env - --output=jsonl
```

The variables reach the process of each serve-workload step and nothing else.
A serve-workload step is a selected project's uncacheable step of a command
whose traits declare the `serve` workload, which no other planned step depends
on. The finite steps of the same pipeline (config merge, generate, describe),
a dependency's steps, the job context, the params, every cache key and run
marker, the output and the session never receive them. The flag itself is
execution policy: it changes no cache key.

The run is a usage error (exit 2) before any step starts when:

- stdin is a character device, such as a terminal, which the CLI refuses
  before it reads, because a supervisor pipes the document;
- stdin is not one JSON object of strings, is larger than 1 MiB, sets a
  variable twice, or holds a NUL byte;
- a variable name is empty, holds `=`, or starts with `PUTNAMI_` in any case,
  the namespace of the variables the CLI hands a job;
- the plan holds no serve-workload step;
- a serve-workload step's task declares one of the variables in its own `env`,
  which the job runner applies last and which would replace the supervisor's
  value;
- the run is hosted, or portable on either side of `--where`;
- the command is an extension subcommand (`putnami <group> <subcommand>`).

A refusal names the variable, the task and the project, never a value.

With `--output=jsonl`, stdout carries the session stream unchanged and stderr
carries the serve steps' output as `putnami serve` renders it in text mode, so
the supervisor keeps every log line the bounded stream elides. Stderr carries
each task's start, output, end and failure details, and a watched run's
`[watch]` lines, but no session summary: no opening line, counts, hint, cache
report or interrupt notice, because the supervisor reports its own session. The
stream names the process group of each serve-workload step in a `process` event
before any event the step writes, and admits each `process` event and `ready` claim from
the failure reserve, so they stay live until a run's failure records and
priority events together spend it (see
[Output and Rendering](08-output-and-rendering.md)). The supervisor of [`putnami serve`](../../dev/doc/01-workload-qualification.md#putnami-serve)
starts each member as such a run.

A supervisor stops the run with `SIGTERM`. On Unix, the run also watches the
process that started it, whose pid it reads as it starts: once that process
exits, even killed outright, the run cancels as `SIGTERM` cancels it, so its
serve steps do not outlive their supervisor. A loss while the run plans is seen
once planning ends, and a later one within a second. Unlike a signal, the loss
arms no 10-second forced exit: the steps' stop budgets and timeouts bound the
teardown. From the time the run plans its steps, a write to a
stdout or stderr whose reader is gone fails instead of ending the run. On
Windows, putnami's Job Object ends the supervisor's process tree, the run
included.

### Structured output

`--output=jsonl` and `--output=json` are accepted only by the commands that
declare structured output in the catalog; `putnami help <command>` says whether
one does. A structured command that does **not** support it rejects the flag
with an explicit error rather than silently ignoring it — mutating and
diagnostic paths (`projects create`, `deps install`, `cache clean`, `install`,
`upgrade`, …) emit free-form text only.

## Job-Specific Flags

Extensions can declare additional flags in their manifest. These are passed through to job subprocesses. For example:

```bash
# The --target flag is declared by @putnami/go for the build command
putnami build --all --target linux/amd64
```

A job flag takes the next argument as its value when that argument does not
begin with a hyphen, or when it holds several words: no flag contains a space,
so `"--check --dry-run"` is a value. Otherwise the flag is `true`, and the next
argument is a flag of its own. A flag directly before `--`, or last, is `true`.
Both spellings below set `args` to `--check --dry-run`:

```bash
putnami run my-job --args "--check --dry-run"
putnami run my-job --args="--check --dry-run"
```

A one-word value that begins with a hyphen needs the `=` spelling, because
`--args --gate` reads as two flags (and `--args --dry-run` turns on the CLI's
own `--dry-run`):

```bash
putnami run my-job --args=--gate
```

Use the `=` spelling too when the first word of the value holds `=`:
`--args="--port=3000 --watch"` sets `args` to `--port=3000 --watch`, while
`--args "--port=3000 --watch"` sets `args` to `true` and `port` to
`3000 --watch`, with no warning when the job declares `port`.

A global switch such as `--verbose` or `--watch` takes no value, but accepts
an inline boolean: `--verbose=true` is `--verbose`, and `--verbose=false`
leaves it off. `--color=false` is `--no-color`, and `--no-color=false` is
`--color`. On a command whose traits declare the `serve` workload, such as
`serve` and its supervisor `serve-up`,
`--watch=false` is `--no-watch`, which turns off the command's own `watch` flag
and its restarts on changes. Any other
inline value on a switch is a usage error. A supervisor that starts such a
command hands its serve steps their environment with `--serve-env -` (see
[Supervised serve run](#supervised-serve-run---serve-env)).

Unknown flags are passed through to job processes. The CLI provides typo suggestions using Levenshtein distance when a flag doesn't match any known flag.

## Command Aliases

### Vocabulary Aliases

The core CLI declares no alias. An extension's
[verb vocabulary](../../../protocols/extension/doc/06-verbs.md#declaring-a-verb-vocabulary)
can declare aliases for its verbs: `@putnami/dev` declares the single-letter
ones, and `putnami help --markdown` prints the loaded set (the "Aliases"
block). A vocabulary alias never takes the name of a verb, an extension
command or command group, or a command of the core catalog. A workspace alias
of the same name hides it, with a warning.

### User-Defined Aliases

Define custom aliases in `putnami.workspace.json`:

```json
{
  "aliases": {
    "dev": "serve",
    "ci": "lint,test,build",
    "check": "lint,test"
  }
}
```

Alias resolution chains are supported (up to 10 levels to prevent infinite loops). Vocabulary aliases apply first, except one a user alias hides; then user aliases. `putnami impact-plan` resolves aliases in the same order.
