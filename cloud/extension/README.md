# @putnami/cloud

Putnami Cloud CLI extension. The workspace project is
`@putnami/cloud-extension`, the Go module is `go.putnami.dev/cloud/extension`,
and the binary is built from `cmd/putnami-cloud`.

Cloud declares the `archive` and `put` ecosystem profiles consumed by the
framework's Publish v2 planner. Archives, configuration and migration members
use native `namespace/package` coordinates and channel projections; their
registry entry accepts `registry`. The release-set command and these profiles
must ship together, otherwise the framework refuses publication before calling
the provider.

A workload can publish both Config and migration members in one release set.
Migration selection binds its exact Put coordinate as well as its project,
so the workload's Config member cannot be mistaken for its migration bundle.
Declare `@putnami/cloud:publish-migration.namespace` explicitly in the workload's
project options. Its migration member uses the Go `package` command's `describe`
step or the TypeScript `generate` step, which emit `.gen/migration-bundle`.
Acceptance compares the bundle's bare hexadecimal semantic digest separately
from the `sha256:` blob and manifest digests returned by Data.

A continuously deployed workload can also publish its deployment declaration
as a `put` member of kind `deployment`, at
`<config namespace>/<project name with / replaced by ->-deployment`. One switch
turns it on: the framework's `deployment` package step, which is off by
default. Set `"deployment": true` under `options["@putnami/go"]` or
`options["@putnami/typescript"]` in the workload's own `putnami.json`, or add
`deployment` to its `publish` channels. Cloud has no option of its own for it.
The workspace probe declares the member only when the project also declares a
Config member and sets `options["@putnami/cloud"].deploy.enabled` to `true`; a
library, a project with the `image` channel, and a project with both language
extensions get none. Workspace-level defaults do not count, because the probe
reads only the project's own options. The language step writes the canonical
declaration to `.gen/deployment.json`, and the
`publish~cloud-publish-deployment` step uploads those bytes unchanged under
`application/vnd.putnami.infra.deployment.v2+json` at the version the
release-set plan chose. When the plan selects the member, a missing,
non-canonical or invalid declaration fails the step. The declaration's
`workload` must equal the project ID without its leading slash: the
workspace-relative path without grouping folders such as `(web)`, or the
project name for a project at the workspace root. An older framework writes
the project name, so the step fails for a project whose name differs from its
path. Pass `--skip-publish-deployment` to skip that step alone; without a
selected member it publishes nothing.

Workspace machine-token creation supports `--allowed-clients <name,...>` (public
client ids such as `review-worker`) and `--allowed-client-ids <uuid,...>` (OAuth
client row UUIDs) to restrict the key's clients; the server binds the union of
both. Review workers require the `review-worker` client alone
(`--allowed-clients review-worker`), the six review scopes, and an explicit
expiry.

The contract-v3 runtime is the archive-relative compiled binary
`compiled/putnami-cloud`. Its version linker symbol is
`go.putnami.dev/cloud/extension/internal/cloudcli.cloudRuntimeVersion`.
Release archives ship that binary so end users do not need Go installed.
Source checkouts prepare the same path with
[`bin/prepare-runtime`](bin/prepare-runtime), which builds with the module's
`GOWORK=off` replace closure into the core-assigned runtime output directory.
It builds with `-trimpath` and `-buildvcs=false`, without cgo, for the host
platform, and ignores the caller's `GOFLAGS`, `GOOS`, `GOARCH`, `GOEXPERIMENT`
and the other Go controls that change the compiled bytes. Two prepares of one
runtime digest build the same binary.

The CLI prepares this runtime before any job runs, so no `client-generate` job
has written the service clients yet. `bin/prepare-runtime` therefore generates
them itself: [`internal/cmd/runtime-clients`](internal/cmd/runtime-clients)
emits each replaced module's client, declared in its `clientgen.json`, from its
committed `schema/openapi.json` into a temporary directory. The build reads
them through `go build -overlay`, and the source tree is never written. A
fresh clone, with no generated file, prepares the runtime.

Every manifest task runs `{extensionRuntime}`, including the
remote build-cache provider. The Putnami CLI resolves `{extensionRuntime}` to the
archive's `compiled/putnami-cloud`, or to `compiled/putnami-cloud.exe` on
Windows, and checks it with the `__putnami runtime-info` handshake (identity,
version, platform, CLI contract and runtime-protocol version) before it runs a
task. These commands start no shell script, so the Windows archive runs them
like the macOS and Linux ones. In a source checkout, the CLI prepares the
runtime once per source digest with `bin/prepare-runtime`, which needs a POSIX
shell. It builds with the Go version the workspace lock pins (`toolchains.go`),
found on `GOROOT`, on `PATH` or under the Putnami home, and fails when none
matches. Contributors work on macOS and Linux.

The `cloud-cache-provider` task runs `{extensionRuntime} cache-provider`. On a
hosted run the cache provider holds the run credential, so it must be one
native executable that the CLI starts directly. A shell launcher would read
more store files after it starts, and a repository process may already have
rewritten them. The runtime is never the workspace build output, which every
`putnami build` rewrites in place. It is the installed archive's binary or, in
a source checkout, a binary the CLI builds in a private staging directory and
publishes by atomic rename, so a concurrent build cannot hand the provider a
half-written file. The task needs no POSIX shell, so Windows starts it like the
other commands. The CLI prepares `{extensionRuntime}` for a cache provider in
every build since 2026-09-28; an older CLI cannot start this provider.

The `cloud-credential-provider` task runs `{extensionRuntime} credential-provider`
on the same terms: it receives the hosted run's credential, so it is the native
runtime and never a cached task. See [Credential provider](#credential-provider).

Cloud declares a marker-only `workspace` adapter for its publish profile. Cloud
setup and install configure an existing Putnami workspace but do not discover
projects or synchronize language-owned workspace metadata; `workspace-install`
is an explicit lifecycle command, not a discovery or synchronization claim.

The extension owns the Cloud login surface: the core CLI has no `auth`
command. Login is global to the user; workspace
targeting is configured separately by `putnami cloud setup`. OAuth
tokens are stored in the standard Putnami CLI credential file:

```text
~/.putnami/auth.json
```

The cloud workspace config is persisted in the root Putnami manifest under
`options["@putnami/cloud"].workspace` (`putnami.workspace.json` for monorepos,
or root `putnami.json` for single-project workspaces). The CLI also writes the
legacy local cache for compatibility:

```text
.putnami/cloud-link.json
```

The root manifest is the source-controlled workspace binding. The local cache
exists only for older tooling and for faster workspace-root discovery. Setup
updates are surgical: the CLI inserts or replaces only
`options["@putnami/cloud"].workspace` and preserves the existing manifest key
order and formatting outside that object.

## Auth and workspace model

`putnami cloud login` creates one global CLI session for the user. It does not
select a workspace, and it ignores a legacy `--workspace` flag.
Repository targeting is explicit:

```bash
putnami cloud login
putnami cloud setup --workspace <workspace-id>
```

### Which credential a command sends

A machine can hold two credentials: the signed-in session in
`~/.putnami/auth.json`, and a workspace machine token in `PUTNAMI_CLOUD_TOKEN`
(a CI job, a runner, a hosted agent session). A usable session (a fresh access
token, or a refresh token that renews it) always wins: every workspace command
sends it, even when `PUTNAMI_CLOUD_TOKEN` is set. The machine token serves a
command only when no usable session is stored; no flag chooses it over a
session. A CI job or a runner with no stored session behaves as before.

`putnami cloud whoami` and `putnami cloud status` name the credential and why,
`--verbose` prints one `credential:` line, and an authentication error or an
HTTP 403 names the credential the server refused. `cloud evidence-report` and
`cloud config drift` keep a bearer of their own and send `PUTNAMI_CLOUD_TOKEN`
whenever it is set (see their sections).

A session that a person's MCP connection approved for a hosted agent is
delegated: its token carries an actor (for example `agent-cli`) and is bound
to one workspace, and it admits only the routes delegated to that connection.
`whoami` and `status` read it from the token, without the userinfo endpoint,
and report it as `signed in as <person> through an MCP connection
(agent-cli), workspace <id>, delegated routes only`; a refresh that fails
still ends it. A 401 or 403 such a session gets from a route its token does
not admit says so, instead of asking to sign in again, and names the MCP read
tool for the same data when one exists: `query_logs`, `query_metrics`,
`query_traces`, `list_errors`, `list_runs`, `get_run`, `list_environments`,
`list_releases`, `get_configuration` or `list_databases`. A `status` entry
that needs such a route is `unknown` with that reason.

### Agency

The `putnami agency` commands ship with this extension. They use the workspace
link and the session it writes, and read every secret from standard input
only:

- `putnami agency trigger register --url <fire URL> --token-stdin`, `show` and
  `remove` keep the API trigger of your own Putnami routine in the workspace,
  or with `--skill rebase|build` of a routine for that skill alone. Config
  stores the token and never reveals it.
- `putnami agency build --issue <n> [--repository owner/name]` asks the agency
  gateway (`/v1/workspaces/{workspace}/agency/builds`) to start your build
  routine on one issue and prints its session link, or why nothing started.
- `putnami agency model-key set --stdin`, `status` and `revoke` keep the
  organization's Anthropic API key and its budget per run. Organization admins
  only.
- `putnami agency audit-attest get`, `set` and `prefetch` read and write the
  workspace's shared audit attestations in Putnami Agency, which the `audit`
  skill calls.

`putnami cloud login` asks for the Putnami Agency scopes: `agency.read` for
the hosted Agency reads and `agency.audit`, which the audit attestation routes
require.

The agent content of this extension reaches a workspace that lists
`extension:@putnami/cloud` in `agentArtifacts`, through `putnami install`:

- the `audit` skill, with its `prune-triage` and `prune-apply` workers,
  configured under `options["@putnami/cloud"].audit`;
- the `putnami-routine` skill, which creates the person's Putnami routine,
  and the `rebase`, `routine-build` and `routine-review` skills that routine
  runs. Their commands are `putnami agency build`, `putnami agency trigger`
  and, to report a review, `putnami missions report`.

It replaces the agent content of `@putnami/intelligence`, under the same skill
names and paths: a workspace opts into one of the two, never both, since both
write the same skills.

The setup command verifies the existing repository workspace link when one is
present. Pass `--workspace <workspace-id>` to select or join a different
existing workspace, or omit both an existing link and `--workspace` to create a
workspace from the root manifest name. The selected workspace is committed with
the repository through the root manifest, so every contributor and CI job
resolves the same cloud workspace.

Workspace-scoped API calls (`deploy`, `config publish`, `secrets`, and
`token`) mint a short-lived access token from the global refresh
token. The scoped access token is cached in `~/.putnami/auth.json` until it is
near expiry, so repeated cloud commands do not rotate the refresh token on
every invocation. Processes that refresh at once take turns on
`~/.putnami/auth.json.lock`: the first refreshes and writes the new session
before it lets the next one in, and the next one reads that session instead of
refreshing again. A process that dies releases the lock with it; a holder that
keeps it past 30 seconds lets the waiter refresh unlocked. If another process
rotates the refresh token first anyway, the CLI reloads the credential file
and retries.

The auth server stamps the selected workspace into the JWT as
`scope_ref.workspace_id`. That claim is a target selector, not a membership
grant. Control-plane and config APIs still authorize the request with the
caller's roles and scopes; missing permissions return `403`.

## Run view

`putnami cloud ci view <run>` shows one run: its phases, timing, cache use
and, when it failed, the failing tasks. A main run can release the members its
pull request already published instead of building them again. For such a
run, `view` adds a `Reused:` section with the channel the members came from
(for example `pr-4361`), the source revision and the head they were released
from, and each member as `coordinate version (ecosystem)`. When the server
lists only part of the members, the last line says how many more are not
listed. A run that reused nothing prints no `Reused:` section.
`--output=json` carries the same facts in the `reuse` member. A server that
predates the `reuse` query leaves the section out.

`view` also prints the run's verdict in brief on a `Verdict:` line: the
answer, the mark of a verdict that passed (`verified` or `checked`), the gap
count, the verdict revision and when it was computed. A run still going reads
`Verdict:    not computed yet`. A run that ended without a verdict reads
`Verdict:    none`: it tested no tree, or its change cannot be named, so it
gets no verdict. When the server cannot read the verdict, `view` reads the run
again without it and prints `Verdict:    could not be read`; the rest of the
view prints as before. `--output=json` carries the same facts in the `verdict`
member.

## Runs of any CI

Four commands read the runs, jobs and logs of any CI the workspace is connected
to: Putnami CI, GitHub Actions and GitLab CI. The output has the same columns
and members for each CI, and they change nothing.

```bash
putnami cloud ci list --commit HEAD              # the pipelines of a commit: any revision Git resolves, or a full id
putnami cloud ci list --change 42                # the pipelines of a pull or merge request
putnami cloud ci view --pipeline <ref>           # the jobs, and why the pipeline failed
putnami cloud ci logs --pipeline <ref> --job <job> # the log of one job
putnami cloud ci providers                       # the CIs Cloud reads, and why it cannot read one
```

- `list` prints the reference that `view` and `logs` take. The repository is
  `--repo`, else the one of the `origin` remote; a GitLab project keeps its
  full group path. `--limit` takes 1 to 100. A list with no pipeline also
  prints the state of each CI, so a CI that Cloud may not read does not look
  like a commit with no CI. Without `--commit` and `--change`, `list` lists the
  workspace's hosted runs.
- `view` prints the failed jobs first, then the failed steps and the log
  excerpt of at most five jobs that fail the pipeline. A job that is allowed to
  fail, or that was retried, does not fail it. `--job` selects one job by its
  id, its reference, or a name only it has.
- `logs` reads the job `--job` selects, else the only failed job, else the only
  job. Otherwise it lists the jobs and exits 2. It says on stderr when Cloud
  got the end of the log only. A log over 32 MiB is refused, with the page of
  the job.
- The text a CI wrote (names, excerpts, logs) loses its terminal control
  sequences. `logs --raw` and `--output=json` keep them.
- With `--output=json`, `list` and `providers` print one object per line,
  `logs` one `{line, text}` object per line, `view` one document
  (`pipeline`, `capabilities`, `failures`, `omittedFailures`), and
  `view --job` the job alone.

They also run in a repository with no Putnami workspace, once the extension is
in your user scope (`putnami extensions install --user @putnami/cloud`) and you
are signed in. Pass `--workspace <id, slug or name>` there. The control plane
is the default one unless a flag or the environment names another. The verbs of
the hosted runs (`list`, `view <run>`, `logs <run>`, `start`, `cancel`,
`retry`, `status`, `usage`, `insights`, `timings` and `results`) take
`--workspace` the same way. `list` without `--commit` or `--change` lists the
hosted runs and refuses `--pipeline`, `--job` and `--raw`.

## CI usage

`putnami cloud ci usage [--window <duration>]` prints the workspace's CI
rollup over the window, seven days by default. After the runs and the spend,
it prints the pull requests merged into the workspace's repository: how many
merged, how many needed a person, how many had a declaration change approved
at their head, the share whose verdict is verified (for example
`verified: 12 of 40 merges (30%)`, omitted when nothing merged), and the
merges by verdict level. Every counted merge counts at exactly one level, so
the share is over the merges counted. A share that rounds to 100% while one
merge is not verified prints 99%, and one that rounds to 0% while one is
prints `<1%`. A `(lower bound)` title means some merges of the window are not
counted: the window starts before merges began to be recorded, or it holds
more than 1,000 merges. It then prints the deployment runs of every
environment per UTC day, oldest first, with the ones that settled ready and
the ones that failed. When a read of the merges, the deploys or the merge
efficacy failed, `usage` prints one line in its place, for example
`merges: could not be read; try again later`. `--output=json` carries the `merges`, `deploys` and `efficacy`
members and the `mergesUnavailable`, `deploysUnavailable` and
`efficacyUnavailable` flags as the server sent them.

## Live workspace CI settings

`putnami cloud ci enable` creates or enables the current workspace's operational
CI subscription. `putnami cloud ci disable` revokes admission without a service
deployment; `putnami cloud ci subscription --output=json` reads its current
revision and settings. New subscriptions default to the `canary` runner;
`enable --runner-channel stable` explicitly holds the workspace on `stable`.

```sh
putnami cloud channels follow putnami stable --runner-channel stable
putnami cloud channels follow putnami canary
putnami cloud channels follow putnami rs_exact
```

`channels follow` reads the current revision and makes one authorized
compare-and-swap (CAS) update, preserving the other tracks, required checks and
drift settings. The optional runner change commits in that same update. A
conflict is reported rather than silently overwriting a concurrent workspace
edit. Delivery resolves producer ownership and the current Distribution read
grant; subscription enablement does not grant arbitrary registry access. The
CLI needs an existing subscription before setting a track.

## Merge queue

On a branch with a merge queue, Putnami merges pull requests itself: it tests
the exact commit that becomes the head of the branch, then moves the branch
to that commit, so nothing is built again after the merge. A pull request
enters the queue when someone turns on its auto-merge.

```sh
putnami cloud ci queue                          # the setting of main, and whether its rulesets let the queue land
putnami cloud ci queue enable --dry-run         # what enable would change, without changing it
putnami cloud ci queue enable                   # split the rulesets once you confirm, then turn the queue on
putnami cloud ci queue disable                  # turn the queue off; the rulesets stay as they are
putnami cloud ci queue list                     # the entries in line order, and the commit to rebase on
putnami cloud ci queue pause --reason <why>     # stop the queue; every entry keeps its place
putnami cloud ci queue resume                   # move the queue again from its first entry
```

Every verb takes `--branch <branch>`, `main` by default.

The queue lands a change by pushing the branch as the Putnami GitHub App.
GitHub checks that push against every ruleset of the branch, and a bypass
actor bypasses its whole ruleset. So the `pull_request` rule must sit alone in
its own ruleset, with the App as its bypass actor in mode `always`, and the
App must bypass no other ruleset. Delivery refuses to turn the queue on until
the rules have that shape.

`enable` gives them that shape. It reads the branch's rulesets with your
GitHub credentials: `GH_TOKEN`, then `GITHUB_TOKEN`, then `gh auth token`.
Your account must administer the repository. It prints the plan: create a
ruleset named `<name>: pull requests` holding the `pull_request` rule, with
the App as its only bypass actor, then remove that rule, and the App's bypass,
from the first ruleset. Nothing changes until you confirm, or pass `--yes`. It
keeps the first ruleset as it was in a local file and prints its path. It
creates the new ruleset before it edits the first, so the branch never runs
without a `pull_request` rule, then checks that the branch enforces the same
rules as before. Last, it turns the Delivery setting on, which takes a person:
run `putnami cloud login`, since a machine token cannot change it. Run again
after a failure, `enable` resumes where it stopped. Putnami never writes a
ruleset with its App: the App holds `Administration: read` only.

`enable` stops before any change when the rules have a shape it does not
change by itself, and says what to fix:

- a required check that never reports on a queue commit, such as a GitHub
  Actions workflow that runs only on `pull_request`: the queue commit lives on
  a `putnami-queue/<n>` branch and has no pull request, so GitHub would refuse
  every landing;
- GitHub's own merge queue rule, or an organization ruleset holding the
  `pull_request` rule;
- several rulesets holding the `pull_request` rule, or the App bypassing a
  ruleset that holds other rules.

`--depth <n>` sets how many queue commits run at once, 1 to 16. Delivery
refuses a depth its runners cannot run yet, and says why. `--app-id <id>`
names another GitHub App than Putnami Cloud's, `4203649`; `GITHUB_API_URL`
names another API host, such as GitHub Enterprise Server. `--output=json`
carries the setting, the plan (`rules.create`, `rules.update`) and what
`enable` applied.

`disable` turns the setting off. Within 5 minutes Delivery drops every open
entry with the reason `queue-off`, and GitHub's auto-merge then merges each
pull request that still has it on. The rulesets stay split: the
`pull_request` rule still applies to everyone but the App.

`list` prints the line: each entry's position, pull request, state, the
commit its queue commit is built on, the queue commit and its run. It then
lists the requests that wait outside the line and the condition each waits
for, such as `conflict` or `ready-for-review`, and the entries that landed or
dropped in the last 24 hours. Last, it prints the commit a pull request of the
branch rebases on: the queue commit of the last entry of the green front of
the line, on its `putnami-queue/<n>` branch, or the head of the branch, with
the command:

```sh
git fetch origin <ref> && git rebase FETCH_HEAD
```

`--output=json` carries the setting and the whole answer.

`pause --reason <why>` stops a queue that is on, once you confirm or pass
`--yes`: nothing is built and nothing lands, a queue run already running
finishes, new requests still enter in order, and every entry keeps its place.
The reason holds at most 500 bytes. `status` and `list` then name who paused
the queue, when and why. `resume` moves the queue again from its first entry.
Both take a person, like `enable`.

## Report local gate sessions

A gate session run on your machine, or by an agent on it, can report to
Delivery under your own login. It is off by default. After
`putnami cloud login` and `putnami cloud setup`, select the session reporter
for the runs you want reported:

```sh
PUTNAMI_SESSION_REPORTER=@putnami/cloud putnami lint,test,build --impacted
```

Each session goes to the linked workspace. Without a login or a linked
workspace, nothing is sent and the run's result does not change.
[Local mode](internal/deliverycli/README.md#local-mode) describes the route,
the credential rules and the refusals.

## Collaborate through Putnami Source

`@putnami/cloud` also provides the **tasks** and **proposals**
collaboration contracts
([`protocols/collaboration`](../../protocols/collaboration/README.md)). It
publishes, reviews, readies and auto-merges pull requests, and reads, assigns
and closes issues, through Putnami Source and the Putnami GitHub App of the
repository connected to the linked workspace. No GitHub token is needed on
the machine: every call presents your Putnami session.

It needs three things:

1. `putnami cloud login`, so a session is stored.
2. `putnami cloud setup --workspace <id>`, so the workspace is linked.
3. The Putnami GitHub App installed on the repository and connected to the
   workspace (`putnami cloud source connect`, then
   `putnami cloud source status`).

The core binds one provider per contract and never falls back from one to
another. To use this one, bind it in `putnami.workspace.json` instead of
`@putnami/github-collaboration`. It takes no settings:

```json
{
  "options": {
    "collaboration": {
      "tasks": { "provider": "@putnami/cloud", "version": 1 },
      "proposals": { "provider": "@putnami/cloud", "version": 1 }
    }
  }
}
```

`putnami proposals capabilities` and `putnami tasks capabilities` list what
it serves:

| Contract | Served | Answers unsupported |
| --- | --- | --- |
| proposals | find, upsert (open, update, draft or ready), status, comments, review, automerge (squash), screenshots | merge |
| tasks | get, transition, assign (your own login only) | find, create, update, link |

An operation Source does not serve answers `unsupported` and sends nothing.
`proposals find` answers one page: a request that names a page cursor
answers `invalid` and sends nothing.

Source's list read answers a pull request the merge queue merged as closed,
while its status read answers it merged. `proposals find` therefore reads
each proposal the list answers closed once more through the status route,
until its answer holds the caller's page size, and answers the state that
read answers. A find for merged proposals also
asks Source for closed ones, on a page of 100, and answers only the states it
was asked for. A status read that fails fails the find.

The pull request that `proposals find`, `upsert`, `status` and `automerge`
answer carries `pageUrl`, its change page on putnami.app
(`https://putnami.app/w/<workspace>/pr-<number>`), so `putnami change
finalize` prints `CHANGE_URL`. The manifest declares the `pageUrl` member on
those four operations. Source builds the link from its operator template,
which has a default. The template must stay set: with an empty one, Source
answers no `pageUrl`, `putnami proposals capabilities` still lists it, and
`change finalize` prints no `CHANGE_URL`. A CLI built before the member
(no 0.4.x release knows it) refuses the declaration and withdraws this
provider's whole proposals contract: move a workspace's CLI pin with, or
before, the pin of a `@putnami/cloud` that declares it.

`proposals screenshots` is the one operation that goes to Putnami Delivery,
which stores the screenshots of a change and shows them on the change page.
`putnami change finalize --screenshots <manifest>` calls it. It posts the
manifest file as written to
`/v1/workspaces/{workspace}/changes/pr-<number>/screenshots`, then puts each
file Delivery lists as missing to `.../screenshots/captures/{sha256}` as
`image/png`. A second upload of the same files sends the manifest only.

| Case | Answer |
| --- | --- |
| The manifest captures another commit than the request names, or a file does not hash to its digest | `invalid`; the manifest or the file is not sent |
| Delivery does not serve the route (404 on the manifest) | `unsupported`, reason `screenshots.not_served` |
| The process holds only `PUTNAMI_CLOUD_TOKEN` | `unsupported`, reason `screenshots.session_required`; nothing is sent, because Delivery takes the upload from a person's session |
| The head is not a commit of the change (409) | `conflict`, with Delivery's message |
| A file or a manifest is too large, or is not the PNG its digest names (413, 422) | `invalid`, with Delivery's message |
| The outcome is unknown | `unresolved`; run it again, and it sends only what is still missing |

A CLI that predates the operation does not know it, and withdraws this
provider's whole proposals contract: move a workspace's CLI pin with, or
before, the pin of a `@putnami/cloud` that declares `screenshots`.

One call uploads one manifest within the provider's 100 second budget. The
two routes are hand-written until the published Cloud schema declares them
([`clientgen.framework.json`](clientgen.framework.json)).

- **Credential.** A stored session always wins. `PUTNAMI_CLOUD_TOKEN` is used
  only when no session can give a workspace bearer. Without either, an
  operation answers `denied` and names `putnami cloud login`.
- **Writes.** A write is sent once, with the caller's idempotency key when
  the operation takes one. If its outcome is unknown, the operation answers
  `unresolved` and names the read that settles it, such as
  `proposals.find` or `tasks.get`. It never sends the write again.
- **Redaction.** No answer carries the bearer the provider presented or the
  value of `PUTNAMI_CLOUD_TOKEN`.

## Report agent sessions through Putnami Agency

`@putnami/cloud` also provides the **memory** (version 1) and **missions**
(version 2, which also offers version 1) collaboration contracts. Each
operation is one call to agency-api, the Putnami Agency service, under your
Putnami session, for the linked workspace:

- `memory.context`, `memory.mission` and `memory.checkpoint` read and save
  mission records. `memory.search` is not served.
- `missions.sync`, `ask`, `reply` and `status` publish an agent session to
  its mission, ask its owner a decision, answer the owner's messages and read
  a mission's sessions.
- `missions.start`, `report` and `runs` record the typed runs of a mission:
  a build, a review, a rebase, an audit or a triage.

Bind them in the workspace manifest:

```json
"options": {
  "collaboration": {
    "memory": { "provider": "@putnami/cloud", "version": 1 },
    "missions": { "provider": "@putnami/cloud", "version": 2 }
  }
}
```

A write whose outcome is unknown answers `unresolved` and is not sent again:
sync, ask, reply, start and report replay safely with the same document, and
a checkpoint is settled with `memory.mission`.

## Upload a change evidence document

`@putnami/cloud` is the default evidence reporter of `putnami observe
--upload`, which runs `putnami cloud evidence-report --file <path>
--output=json` with the document it wrote and reads the one result the command
prints. When a report batch is refused, that result is a failure whose data
names the run and what was stored. The result's `data.reportUrl` is the
report URL Delivery answers when it opens the run, kept only when it is an
absolute https URL. Its `data.level3Preview` is the level 3 preview Delivery
computes on the self-reported run, as the last report batch that answered one
gave it: the level, the base branch and, for each signal (`brokenRules`,
`coverageLost`, `deletedDecisions`, `untestedSpecs`, `vanishedTests`), its
state, count and reason. A run whose batches answer none carries no
`data.level3Preview`.
`putnami observe --publish` writes it on the pull or merge request note. The
command runs outside a workspace. In a CI job, set
`PUTNAMI_CLOUD_TOKEN` to the organization's ingest token, which
`putnami cloud token create --organization <id> --name ci` creates without a
workspace; the upload names the repository. A workspace token of scope
`delivery.ingest` still works and names its workspace.

```sh
putnami extensions install --user @putnami/observe
putnami extensions install --user @putnami/cloud
PUTNAMI_CLOUD_TOKEN=pkt_... putnami observe --upload
```

A GitHub Actions job needs no secret. With `permissions: id-token: write` and
`PUTNAMI_ORGANIZATION` set to the id of the Putnami organization it uploads
for, and no `PUTNAMI_CLOUD_TOKEN`, the command asks GitHub for the job's ID
token, whose audience is the auth-server's base URL, and exchanges it at the
auth-server's token endpoint (RFC 8693 token exchange, client
`delivery-ingest`, `organization_id`) for a five-minute token of scope
`delivery.ingest`. The auth-server mints it only when that organization
trusts the job's repository, or its owner, for observation, on the
organization's observe page in putnami.app. The upload then names the
repository. Without `id-token: write`, the command says so; a refused
exchange names the auth-server's reason, and the untrusted-repository refusal
names the trust to add. `PUTNAMI_CLOUD_TOKEN`, when set, wins.

A gitlab.com CI job needs no secret either. With `PUTNAMI_ORGANIZATION` set,
an ID token declared in the job's `id_tokens` as `PUTNAMI_ID_TOKEN` with the
auth-server's base URL as its `aud`, and no `PUTNAMI_CLOUD_TOKEN`, the command
exchanges that token at the same token endpoint, for the same five-minute
token. The auth-server verifies it against gitlab.com's keys and mints the
token only when the organization trusts the job's project, or its group, for
observation. The upload then names the repository. Without
`PUTNAMI_ID_TOKEN`, the command names the `id_tokens` entry to add; in a job
whose `CI_SERVER_HOST` is another GitLab instance, it names
`PUTNAMI_CLOUD_TOKEN` and sends nothing. The command reads the token's
claims without verifying them and sends no token whose `iss` is not
`https://gitlab.com`, or none of whose `aud` values is the auth-server's base
URL exactly, as the exchange compares it: the job's YAML fixes the audience,
so a token meant for another server, or one whose `aud` carries a trailing
slash, stays in the job and names the `aud` to set. A refused exchange names the
auth-server's reason, and the untrusted-project refusal names the trust to
add. `PUTNAMI_CLOUD_TOKEN`, when set, wins.

```yaml
observe:
  variables:
    PUTNAMI_ORGANIZATION: <organization-id>
  id_tokens:
    PUTNAMI_ID_TOKEN:
      aud: https://auth.putnami.cloud
  script:
    - putnami observe --upload
```

On a laptop, `putnami observe --open` adds `--sign-in`. Without
`PUTNAMI_CLOUD_TOKEN`, the command then uploads as the person signed in with
`putnami cloud login`, refreshing the session when it expired, and runs the
same device sign-in first when none is stored; its instructions go to standard
error, so standard output keeps the one result. The run and both batches then
name the repository, its `provider`, numeric `repo` and `repository` (host and
path), and no workspace: Putnami Cloud opens the observed workspace in the
person's organization. A token in `PUTNAMI_CLOUD_TOKEN` keeps the workspace
path even with `--sign-in`.

The command reads a `protocol/evidence` v1 document and makes three calls:

1. `POST /v1/delivery/records` opens the run. The repository is the numeric
   project id, the provenance is `gha` for a GitHub Actions document,
   `gitlab` for a GitLab CI one and `external` for any other CI it names. A
   `generic` document is `external` when the upload runs in a CI by the
   evidence protocol's markers, and `local` otherwise. A document whose
   subject names no numeric project id is refused. The pull or merge request
   is `changeRequest`, and the conclusion is `failure` when a test failed,
   else `success`. The submission id names the CI run, its attempt and its
   job, so uploading one job twice opens one run. GitHub Actions gives every
   leg of a matrix the same job key, so a `gha` id also carries a digest of
   what the leg measured, and each leg opens its own run.
   The run names its CI run apart from the provenance, so Putnami Cloud can
   show it and link to it: `ciSystem` is the document's CI system
   (`github-actions`, `gitlab-ci`, or another short name), and for a
   `generic` document the CI the evidence protocol's markers name in the
   upload's environment; `runId`, `runAttempt` and `runUrl` are the
   document's run id, attempt and url, the url without its query and
   fragment, which can carry a token and which Delivery does not keep. A `local` run names none of them. A
   member Delivery would refuse (a run id over 128 characters, an attempt
   over its bound, a url that is not an https address without credentials
   or is over 2048 characters, a run id or url with a space or a control
   character) is left out with a
   warning, and the run still opens. A CI system Delivery would refuse,
   `putnami-ci` or a name that is not short and lowercase, takes the other
   three members with it.
   The run's `operational` member names what the job tested, read with Git
   in the directory the command was invoked from. `testedTree` is the tree
   of the document's commit when that commit is the merge the CI built: a
   GitHub job on `refs/pull/<n>/merge` whose `GITHUB_SHA` is the commit, or
   a GitLab merged results or merge train pipeline whose `CI_COMMIT_SHA` is.
   Otherwise `testedHeadTree` is the tree of the commit. `baselineMergeBase`
   is the merge base of the document's `baseSha` and its commit. A value Git
   cannot compute, such as a merge base beyond a shallow clone or a commit
   missing from the checkout, is left out with a warning that names the
   member and the reason, and the upload goes on. A merge base goes only
   with a tree. When Delivery refuses `operational`, as a control plane
   that predates self-reported trees does, the command warns and opens the
   run again without it. The CI variables say whether the job built a
   merge, so run the upload in the job that observed the change.
   `putnami observe` deepens a shallow clone to the merge base before it
   writes the document, so a job that runs `putnami observe --upload` needs
   no deeper fetch.
2. `POST /v1/delivery/records/reports` posts the tests and coverage of each
   component. A component's tests carry the `cases` and `omittedCases` its
   tests entry lists, so Putnami Cloud can tell a test that vanished; an
   entry without cases sends neither. When the cases encode to more than
   768 KiB, Delivery's bound on them, the cases of the component that lists
   the most go first, counted in its `omittedCases`, until the rest fit; the
   command warns and names those components under `data.test_cases_shed`.
   When the route still refuses the batch with 413 or 400, as a Delivery that
   does not take cases yet does, the command warns, posts it again without
   the cases, and names the refusal under `data.test_cases_left_out`.
3. The same route then posts `components`, `changedLineCoverage` and
   `dependencyChanges` as the document holds them. They go apart because the
   route refuses a body over 1 MiB whole. A dependency change keeps its
   `before` and `after` states when `putnami observe` read an SBOM (software
   bill of materials): the head one from `--sbom` or found in the checkout,
   the base one from `--base-sbom`. A state lists the licenses and the known
   vulnerabilities, each with its id and severity. When Delivery refuses the
   batch for its size, with 413, while it carries states, the command warns
   and posts the batch again without them. A Delivery that predates the
   states ignores them and stores the changes alone. The document's `sbom`
   member is not sent.

A batch with nothing to carry is not sent. The summary lists apart the kinds
Delivery already held for that submission. Without a credential (the token, the GitHub Actions exchange or `--sign-in`), with a document
that does not validate, or with a document whose subject names no numeric
project id, it sends nothing. Any refusal
exits non-zero with the route and the server's reason; `putnami observe`
turns that into a diagnostic and still exits 0. `PUTNAMI_CLOUD_API_URL`
overrides the control plane, `https://api.putnami.cloud` by default.

## Commands

Validate a project's authored production Config inputs before starting the full
package and release-set pipeline:

```bash
putnami cloud config validate [project] --env prod
```

The command reads the existing `schema/config.json` (or
`.gen/config-schema.json`), optional `schema/config-authored-fields.json`,
production values, the workspace Cloud link, `.gen/version.json`, and the
canonical GitHub origin and revision. It applies the exact authored-member
normalization and validation used by packaging, including rejection of
undeclared descendants under opaque generated objects. It writes no package
artifact, creates no release-set plan, and makes no network request. Generate
the schema and version artifacts first; this command does not run a build, so
a stale generated schema validates as stale input.

Pass `--env <env>` to check the member of another environment that selects
the project; the package step checks every one of them.

Missing schema and namespace declarations are errors for this explicit command.
The ordinary `putnami validate --projects <project>` command also runs this
check as `validate~cloud-config-member`. It checks the production Config member
when the project declares a native Config namespace; other projects skip the
check without requiring a Cloud link. A declared member with a missing schema
fails. Like the explicit command, this step reads existing generated artifacts
and does not build or package anything.

This step is cached, and a skip is cached too. The step runs again when any
input it reads changes:

- the project's `putnami.json`, including its `options.publish` block
- `schema/config.json`, `schema/config-authored-fields.json` and
  `.gen/config-schema.json`
- the production values: `conf/env.yaml`, `conf/.env.yaml`,
  `conf/env.prod.yaml`, `conf/.env.prod.yaml`, and the same two production
  files under `.gen/conf/`
- the workspace Cloud link: `putnami.workspace.json` without its extension
  pins, the root `putnami.json` and `.putnami/cloud-link.json`. The step
  declares `extensionPins: none`, so moving another extension's pin alone does
  not run it again; moving the pin of `@putnami/cloud` runs it again when the
  build it installs is another, through the extension's code below
- the `--app` and `--schema-from` parameters
- the base version of the workspace version line: a line tag, or the first
  `feat:` or breaking commit since the last tag, runs every project again
- the extension's own code. A workspace that installs the published extension
  keys it on the extension version. A workspace that runs the extension from a
  local source keys it on every module its `go.mod` replaces with a local
  directory, and on the operating system and architecture, so a macOS laptop
  and Linux CI do not share a result.

The step checks only the project in its working directory, the directory the
key hashes. It takes the project name the workspace gives that directory,
from its `putnami.json` `name` or, without one, from its provider, such as a
Composer package name, and the CLI resolves that name to the working directory before it searches
the workspace, so a same-name copy elsewhere in the tree does not change the
result. The step refuses `--schema-from` and `--app` naming another project,
because each one would read files the key does not cover. Run
`putnami cloud config validate` for those checks; it is not cached.

The manifest selects `putnami.json` through the glob `putnami.jso[n]`. The
cache hasher keeps every byte of a file that a glob selects. A file selected
by its plain name is hashed as a view that drops any option block another
extension claims, and `@putnami/sdd` claims `options.publish`, one of the
blocks that declares the Config namespace.

With a remote cache, the CLI computes every cache key before the session
runs a task; otherwise it computes each key when the task starts. The step
declares that it reads the project's `gen` resource, so in both cases it runs
before `build-generate` rewrites `.gen` in the same session and reads the
same `.gen` files its key hashed. Two framework tasks write files in the key
without declaring what they write, so a session that runs them with this step
can store a result for files the key did not hash:

- `config-merge` writes `.gen/conf/.env.<APP_ENV>.yaml`; this matters with
  `APP_ENV=prod`
- `config-extract` writes `schema/config.json`, and the TypeScript task also
  `.gen/config-schema.json`

The check never reads `conf/.env.local.yaml`, so a local override does not
start a new run. The key leaves out `.gen/version.json`: the CLI writes that
stamp for every planned project before it computes any key. The stamp is the
keyed base version, or that version plus a commit suffix, so the check on its
form depends only on keyed data. Any other commit therefore reuses the result
when none of the inputs above changed. The Git origin URL is not part of the key:
the check only requires a GitHub origin. After you change the origin of a
checkout, run `putnami validate --no-cache` to check it again.

For projects declaring `publish: ["site-content"]`, ordinary validation also
runs `validate~cloud-site-content`. It checks section mount slugs, regular
files (no symlinks or special files), and payload-relative paths with the same
source predicates used by packaging, without reading or hashing file contents.
Inside a Git work tree it counts the project's Git candidate files, and a
section is the first directory of a candidate path. Outside a work tree it
walks the selected site's section trees on disk and refuses an empty section.
Packaging, publishing and the workspace probe that declares the sections read
the same tree, so a project that passes this step packages the sections and
files the step checked. A generated section the project declares is read from
`.gen/site-content/<section>` on disk instead (see
[Generated site-content sections](#generated-site-content-sections)); for a
site project, `validate` plans `build` first so that directory exists.
Only a project that declares
`site-content` launches the site checker. The cached Config step still
launches for every project with a `putnami.json`, then skips those without a
Config namespace.

This step is cached, and a skip is cached too. The step runs again when any
input it reads changes:

- the project's `putnami.json`
- the project's Git candidate files: every file under the project directory
  that Git tracks, or that is untracked and matches no ignore rule. A regular
  file counts by its bytes and its executable bit, a symbolic link by its
  target text. A `putnami.verdict-policy.json` file does not count: the CI
  plane reads it, and no build does. A file under `.gen/site-content` does
  not count either, even where Git does not ignore `.gen`: the key of the
  build step below fixes those files.
- the key of the build step `cloud-site-content-generate`, which the step
  waits for. That key fixes the declared generated sections the build step
  writes under `.gen/site-content/`, so this key does not read those files:
  the build step can rewrite them after the run computes its keys.
- the `--app` parameter
- the workspace's projects: their names, paths, `putnami.json` files and
  dependencies. The CLI keys them for every task that reads the Git candidate
  files.
- the extension's own code, as for the Config step

Inside a Git work tree the step reads the sections through the same candidate
files, so the key holds everything the step judges:

- A file Git ignores does not exist for the step, as it does not exist in a
  clone.
- An empty directory does not exist for the step either: Git lists files, not
  directories.
- A symbolic link is a candidate, keyed by its target text. Replacing a page
  with a link changes the key, and the step refuses the link.
- A `putnami.verdict-policy.json` file is no site content. The step, packaging
  and publishing leave it out, and a directory that holds only such a file is
  no section.
- A submodule or a nested repository has no key, so the step runs uncached.
  In a section, or directly under the site directory where it is a section,
  the step refuses it, as packaging does.

Outside a Git work tree the CLI computes no key for the step, so the step
runs every time and reads the disk, where it refuses an empty section
directory. Like the Config step, it checks only the project in its working
directory and refuses `--app` naming another project.

The Git candidate input needs a CLI that implements CLI contract 7. The
extension is stamped at the highest contract its manifest requires, contract 18
for the step dependencies of `publish`, and an older CLI refuses it.

Every other task of this extension is uncached, except the image-layer check
described below and the site-content generate step. Tasks that call Putnami Cloud, such as login, token, publish,
deploy and install, have effects that a cache hit cannot reproduce. The
remaining pipeline tasks state their reason in the task description of
[`putnami.extension.json`](putnami.extension.json).

These source checks do not assemble even an in-memory bundle. No package,
publish, copy, archive or compression, install or network operation is
required, and the check itself generates nothing. A site project still plans
`build` before it, which runs the project's declared generators. Packaging retains payload reads, digests, provenance,
manifest and archive verification. Generated migration bundles, produced image
layers, npm loadability and publication or runtime checks remain at their
existing stages; ordinary validation does not prove those artifacts or SDD
contract drift. The root CLI still refreshes its existing per-project
`.gen/version.json` stamp, and a configured remote cache may communicate with
its provider. Those framework behaviors are separate from this source checker;
a whole ordinary validation invocation is therefore not yet free of all writes
or network I/O.

`putnami cloud config publish --dry-run` is a legacy control-plane publication
preview and is not equivalent: it follows the older schema and value write path
instead of validating the native authored Config member.

The canonical project flow uses Putnami root commands and lets extensions
contribute project tasks to the same command:

```bash
putnami publish <app> --docker
```

There is no deploy verb: a workload deploys through an environment that follows
a channel, once a publish moves that channel.

For app projects that publish a Docker artifact and expose a config schema,
`@putnami/cloud` contributes a `publish~cloud-publish-config` task to
`putnami publish --docker`; pass `--skip-publish-config` to publish the other
channels without registering the config schema and values. Projects whose build
emits a migration bundle (`.gen/migration-bundle`) likewise get a
`publish~cloud-publish-migration` task that uploads the bundle to the Put
registry (put-server). It does nothing when no bundle was built; pass
`--skip-publish-migration` to skip it. Migrations run only through the
continuous deploy, where Data's migration job applies them.

`publish` depends on `build~generate`, `build~describe` and `package`.
Its steps read the config schema that `generate` or `describe` writes, the
migration bundle that `describe` stages, and the deployment declaration,
archives and site-content bundles that `package` assembles. No step reads the
executable that `build~compile` writes. The planner still plans the whole
build and runs `publish` after it, but in a `minimal` cache session a
`compile` hit no longer restores its files for `publish`. A failed `compile`
alone no longer skips the publish steps; the run still fails. The manifest is
stamped at CLI contract 18, which this form requires.

A docs project (a `putnami.json` declaring `publish: ["site-content"]`) gets
one `put` release-set member per section, `cloud/doc-contents-<section>`, in
the Cloud workspace's own Put namespace. Its `package~cloud-site-content` step
assembles and verifies the bundles with no network. It keys on the project
tree and on the key of `build~cloud-site-content-generate`, which it waits
for, so a docs edit or a generator input edit republishes the sections. Its
`publish~cloud-publish-site-content` step publishes exactly the planned
members at the planned version and moves the plan's first channel (`canary` on
main) in the same atomic Put publish. To leave docs out of a run, do not
select the docs project. Without a release-set plan the step publishes nothing;
`putnami operator publish-doc`, from the `@putnami/operator` extension, stays
the direct operator path. Both resolve the Put credential the way archive
publication does: a stored machine credential for the Put host, else a minted
user token.

### Generated site-content sections

A site project may declare a section that a command generates during `build`,
instead of a committed section directory. The declaration lives in a
`site-content.json` file at the project root:

```json
{
  "generated": {
    "reference": {"command": ["go", "run", "../../tools/reference-gen", "--out", "{output}"]}
  }
}
```

The generator's inputs stay in the project's `putnami.json`, under
`options["@putnami/cloud:build"].filePatterns`. That key belongs to the
engine: it adds the files it lists to the key of every task of the
extension's `build` command.

```json
{
  "name": "docs/example.dev",
  "publish": ["site-content"],
  "options": {
    "@putnami/cloud:build": {"filePatterns": ["../../tools/reference-gen/**"]}
  }
}
```

- `site-content.json` holds one object whose only member is `generated`, a
  map of section name to `{"command": [...]}`. Every unknown member, at any
  level, is refused. A section name is one lowercase URL-safe directory name.
  `putnami.json` does not carry the declaration: one written there declares
  nothing.
- The `build~cloud-site-content-generate` step runs each command in the
  project directory, in section-name order. Each `{output}` in an argument
  becomes the absolute path of `.gen/site-content/<section>`, and a command
  must pass it at least once. The step first removes `.gen/site-content`, so
  the directory holds only the declared sections.
- The step fails when a command fails, cannot start, or writes no regular
  file. A site project that declares no generated section runs a step that
  does nothing.
- The step is cached and deterministic. Its key holds `site-content.json`,
  where the commands live, `putnami.json`, and the files that
  `options["@putnami/cloud:build"].filePatterns` lists. List every file the
  command reads. The patterns are relative to the project directory and may
  name files outside it. A change to a file the list leaves out does not run
  the step again, and the published section keeps its old content.
- The command is project code: it runs at the trust level of the project's
  own tests. Its program must be on the job's `PATH`, as `go` is on a runner
  whose `PATH` holds the workspace's locked Go toolchain. The extension sends
  no network request itself; a generator that reads the network is no longer
  deterministic.
- The command receives the machine base of a cached task (the user, `HOME`,
  `TMPDIR`, `PATH`, the proxies and trust stores, the `PUTNAMI_*` variables),
  `TZ=UTC`, `LANG=C.UTF-8`, and the variables the project lists in
  `options["@putnami/cloud:build"].envInputs`, keyed by value, or
  `capabilities`, keyed by presence. Any other variable of the caller does not
  reach it: list each one the generator reads.
- `validate` and `package` plan `build` first for a site project, so the
  section exists when they read it. The workspace probe lists a generated
  section from `site-content.json` alone, before any build, and lists it
  again when that file changes.
- Validation, packaging and publication read a generated section from
  `.gen/site-content/<section>`. They refuse one whose directory is absent,
  and one whose name is also a committed section directory. A directory under
  `.gen/site-content` that the project does not declare is no section.
- The section's member is `cloud/doc-contents-<section>`, like a committed
  section's. Its selection fingerprint moves when the generate step's key
  moves: a listed generator input or a command changes it, and the generated
  files themselves do not.
- `package` activates on a committed section landing page, `<section>/index.md`,
  or on `site-content.json`, as it activates on `image-layers.json` for an
  image. A site project whose only sections are generated still packages and
  publishes them.
- A site project may also be a Go or TypeScript project. The language
  extension's `build-generate` owns the project's `.gen` directory and cedes
  `.gen/site-content` to this step, as it cedes `.gen/layers` to
  `cloud-image-layers`.

A project that declares `publish: ["archives"]` and owns a scoped extension
package, or declares `options.publish.binary-name`, gets an `archive`
release-set member. Archive intent in command options is also recognized;
source extension manifests may inherit the authored project name. Templates
declare their archive through `template-archives` and bind packaging to the
scaffold extension's `template` step. The native coordinate resolver maps the
CLI binary name `putnami` to `putnami/cli`. The Cloud workspace probe keeps
publication ownership under `@putnami/cloud`, while its
`packagePublisher: "@putnami/go"` route selects the real `package~archives`
producer and that job's dependency closure. The resulting
`publish~cloud-publish-archives` step uploads the immutable Put manifest and
emits a `published-member` fact only after Put accepts it or confirms an exact
idempotent readback. Before credentials or uploads, the archive publisher
checks its project, coordinate, version and every requested channel against the
strict release-set plan. The migration compatibility step skips projects with
no bundle; it refuses to upload a real bundle outside the plan's declared
members. Migration membership belongs to the Data publisher.

When the engine runs a publish step under its `publication-v1` capability, it
sets `PUTNAMI_PUBLICATION_OUTBOX` and gives the step no registry credential.
The config, migration, archive, site-content and deployment steps then pack
their one planned member into that outbox: the exact Put manifest and blobs
they would publish, so the artifact digest is the same. They upload nothing,
move no channel, and emit no `published-member` fact; the credential provider
uploads the packed member ([Credential provider](#credential-provider)) and the
engine reports it. Before it commits a Put or archive member, a step runs the
same put-write/v1 check as the upload, so an invalid member, such as an archive
with an invalid platform key, fails in the step. The config,
migration and deployment steps, and an archive step with archives to publish,
fail when they hold an outbox but no release-set plan. The site-content step
skips without a plan, and an archive step skips when it has nothing to publish:
no archives channel, or no metadata or archive files under `--if-present`. The
site-content step fails when the plan selects more than one section of the
project. In every case the engine itself refuses a release whose selected Put
or archive member no upload node reported.

For generated opaque Config objects (such as external Go structs), declare their
exact public descendant paths and types in `schema/config-authored-fields.json`
using the native `{ "fields": [{ "path": "app.provider.Issuer", "type": "string" }] }`
shape. These declarations only extend opaque, nonsensitive generated objects;
they cannot replace generated fields or open a closed object. Packaging never
infers field permissions from values, and undeclared descendants still fail.
Keep this file alongside the owning workload schema when production keys change.

A map whose values are objects that declare a sensitive field, directly or in
a nested object, such as `signInProviders.oidc` of `map[string]Provider` with
a sensitive `clientSecret`, needs no such declaration: packaging reads each
committed entry with the map's value schema, as it reads a nested object.
Commit the entry's non-sensitive fields and leave the sensitive one out; the
member references it at the entry's path, and
`putnami cloud config secrets set signInProviders.oidc.gitlab.clientSecret`
stores it. A committed sensitive value, an entry key that is not one path
segment of letters, digits, `-` or `_`, a missing required field and an array
whose items declare a secret still fail. An existing declaration of such an
entry that matches its value schema is ignored; one that differs fails. A map
whose values declare no sensitive field, or reach one only through a nested
map (such as `clients.services`), stays one opaque value whose entries the
project declares as above.

For extension archive publishes, `putnami.extension.json` owns the registry
package identity, so this project publishes as `@putnami/cloud` even though the
workspace project is named `@putnami/cloud-extension`.

`@putnami/cloud` also contributes file-activated project verbs. `package`
activates across the workspace, including Go projects without a Cloud
dependency. It verifies image layers for `image-layers.json` projects and
builds a canonical Config member for projects with `schema/config.json` or
`.gen/config-schema.json`. `test` is activated by `tests/run.sh`: the
`cloud-shell-test` task runs that harness and takes its exit status as the
verdict. Both are narrow by activation rather than by name: a project without
the activation file schedules neither. An image project such as the CI runner
image is a `type: "image"` project that the framework assembles without a
Docker daemon, from the layers `putnami cloud image-layers` produces. The
`test` verb exists because such a project's subject under test can be a bash
entrypoint, and no language extension provides a `test` job for it. Its task
is uncached: a shell harness that drives real git and process fixtures has
inputs wider than any declarable file set, and a stale hit would report a
green gate for an unexercised entrypoint.

`build~cloud-image-layers` produces the layers. It is uncached, because it
downloads upstream artifacts, and it declares `.gen/layers` as its output, so
no other task of a plan may write there. The `build` command activates for
every project with a `putnami.json`, as `validate` does, so that a docs
project plans its site-content step. The layer step therefore runs for every
project that holds an `image-layers.json`, whether or not the project names
`@putnami/cloud`: a step condition cannot test which extensions a project
names. For an image project, `package`
runs `build` first in the same session, then
`package~cloud-image-layers-check` verifies the layers. The check is cached.
It runs again when any file it reads changes:

- the project's `image-layers.json`
- the produced layers: each `<name>.json` record, `<name>.tar` tarball and
  file under `.gen/layers/bin/`
- the workspace files a layer's version derives from: `go.work`,
  `package.json`, `putnami.lock.json` and
  `.putnami/bin/extensions/putnami-go/tools/versions.json`
- the extension's own code, as for the Config step

The task passes `--project <project directory>` to the check, and that
argument wins over every parameter that selects a project, so the check
always reads the project its key hashes. A record names the file it
describes, and the check refuses a record that names any file other than
`<name>.tar` for a tarball layer or `bin/<name>` for a single-file layer.

The CLI computes the check's key when the check starts, after `build` wrote
the layers, unless the session hashed the check's files before it ran any
task. Three kinds of session do that: a run with a remote cache, a plan where
a task finalizes another, and a release-set publication. The check then starts
with the early key. That key holds the layers as they were before this
session's `build` rewrote them, while the result stored under it describes the
layers this session produced.

Pass the Docker or config artifact flag explicitly when you invoke `publish`
directly. Cloud config publication consumes the optional typed task input named
`schema`: it matches the `schema` output port from language
`config-extract-exec` tasks, whose durable artifact is `schema/config.json`.
This exact port identity is the planner contract; it does not depend on a
command name, extension version, or whether Cloud happened to load.
`--schema-from` remains an explicit user override, rather than an implicit
discovery fallback. In an ordinary Publish v2 plan, a schema-bearing project
must author `namespace` in its existing Cloud publish options. The package step
then creates the secret-free member at
`<namespace>/<project-path-with-dashes>-config`; the publish step accepts only
the exact selected project, version and source revision and emits membership
after Put accepts the immutable bytes. That member configures `prod`. Each
other environment of `putnami.ci.json` that selects the project gets its own
member, `<namespace>/<project-path-with-dashes>-config-<env>`, built from
`conf/env.yaml`, `conf/.env.yaml`, `conf/env.<env>.yaml` and
`conf/.env.<env>.yaml`. The prod member never reads `putnami.ci.json`.

An environment name is read the way Putnami Cloud reads it, with
`CanonicalEnvironment` of `go.putnami.dev/protocol/config`: `production` is
`prod`. An environment named `production` uses the prod member and gets no
`-config-production` member. No Config member reads `conf/env.production.yaml`
or `conf/.env.production.yaml`: the workspace probe and `putnami cloud config
publish` warn, with `cloud.config_environment`, and name the prod file that
carries the values the deploy reads from Config. The TypeScript runtime of an
image still reads `conf/.env.production.yaml` as a file.

An environment selects the project when it declares no workload rule, or when
a rule names it the way the CLI resolves a selector: a project id or an id
pattern such as `/apps/...`, or a bare word matching the project's
`putnami.json` name, its path or the last segment of its path. The extension
does not read the workspace graph, so it declares the member, and the
workspace probe warns with `cloud.config_environment`, when a selector
depends on it: a `group:` or `scope:` selector, an alias or a group of
`putnami.workspace.json` or of a scope's `putnami.json`, a tag when the
project's `putnami.json` has no `tags` key (with the key, its tags answer
exactly), or a name when that file declares none. Select workloads by project
id to keep the set exact. A declared member needs its values: an environment with no
workload rule selects every project, so each Config project then needs
committed values for it. `local`, which names the machine-local overrides of
`conf/.env.local.yaml`, and any name with a `config` segment, which could give
two projects one coordinate, get no member, with the same warning.
`putnami.ci.json` is a probe input, so editing it declares the new members
before the next publication plans.

The package step writes every member, and the one publish step publishes each
member the release-set plan selects, skipping one the plan keeps unchanged;
under publication-v1 it packs them all into one outbox. The command's `--env`
does not narrow either step. A direct `putnami cloud config publish` outside a
release-set plan retains the compatibility API flow described below.

The compatibility publisher writes non-secret values for the target env from
committed `conf/env.yaml` and `conf/env.<env>.yaml` files, legacy hidden
`conf/.env*.yaml` files, and generated `.gen/conf/env.<env>.yaml` artifacts
when present. If publish cannot find non-secret values required by the schema
shape, it creates `conf/env.<env>.yaml` with `__PUTNAMI_CONFIG_REQUIRED__`
placeholders and fails until the file is edited. Schema-declared sensitive
fields are never written as config values; publish those through
`putnami cloud secrets`. The generic `--config` publisher is separate from
Putnami Cloud config publication and is only needed for legacy config-server
flows. Because the scaffold writes project sources, both config-publication
tasks declare `mutatesSources` with the project-scoped `sources` write resource.

The CLI has 21 commands. Each one answers `help` with its own verbs, for
example `putnami cloud packages help`. The commands the engine or a provider
calls, such as `release-set` and `registry-token`, keep their names. The
framework builds `putnami cloud --help` from `putnami.extension.json`, which has
no hidden field yet, so that list also shows three machine commands.

Platform maintenance commands (`sql-proxy`, `publish-doc`,
`source bind|unbind` and `token --global`) are not part of this extension. They
belong to the `@putnami/operator` extension, and this CLI answers each one with
a usage error that names the `putnami operator` command.

```bash
putnami cloud login
putnami cloud logout
putnami cloud whoami [--strict] [--output=json]      # the session and the linked workspace as a status node; exits 1 when either is missing
putnami cloud setup --workspace <workspace-id>
putnami cloud setup --slug <slug>                  # create the workspace with this slug
putnami cloud setup --auto                         # ensure mode: configure only if already linked + signed in
putnami cloud status [--strict] [--output=json]    # one line per entry: ok, degraded, failing or unknown, and the next command
putnami cloud <entry> status [<name>] [--strict] [--output=json]  # one entry in full: header, metrics, checks with their fixes
putnami cloud token --json                         # script-only scoped bearer
putnami cloud token cache                          # bare bearer for the build cache token source (same as --for cache)
putnami cloud token npm                            # bare registry bearer; IAM determines namespace access
putnami cloud token go                             # bare Go registry bearer
putnami cloud token oci                            # bare OCI registry bearer
putnami cloud token put                            # bare Put registry bearer
putnami cloud token npm --materialize              # one-shot native credential
putnami cloud token create --name <n> --scopes <s,...> [--expires <dur>]  # workspace-owned pkt_* machine token (shown once)
putnami cloud token list                           # workspace machine tokens (name, scopes, created, expires, last-used, id), never the secret
putnami cloud token revoke <id|name>               # revoke a workspace machine token
putnami cloud token create --organization <id> --name <n> [--expires <dur>]  # organization ingest token (delivery.ingest, no workspace; shown once)
putnami cloud token list --organization <id>       # the organization's ingest tokens, never the secret
putnami cloud token revoke <id|name> --organization <id>  # revoke an organization ingest token
putnami cloud token status                         # machine tokens that are not revoked, and those expiring within 7 days
putnami cloud registries [setup|status [<registry>]]  # registry endpoints and stored key state
putnami cloud packages status [<protocol>]         # the namespace bindings this checkout needs
putnami cloud packages namespaces activate|list    # namespace bindings of the linked workspace
putnami cloud packages grants create|list|revoke   # read grants on the release history
putnami cloud packages mirrors add|list|remove|rotate-credential  # public mirror targets
putnami cloud packages copy <src-ref> <dst-ref>    # server-side image copy on oci.putnami.dev (metadata only)
putnami cloud packages retag <ref> <tag...>        # add tags to an existing digest in one call
putnami cloud packages revert <repo>:<tag>         # restore a tag to the target recorded before its last move
putnami cloud packages publish [<app>]             # publish pre-built archives as one immutable version
putnami cloud channels set <channel> --from <channel|rs_id>  # promotion and rollback
putnami cloud channels status [<channel>] [--wait <duration>]  # channel heads and how far each registry applied them; behind is degraded, still behind at the --wait deadline is failing
putnami cloud channels follow <namespace> <stable|canary|rs_id>  # what the workspace's CI follows
putnami cloud ci init|validate|fmt|explain         # author putnami.ci.json
putnami cloud ci report --conclusion success       # report a delivery-run outcome
putnami cloud ci status                            # CI readiness checks, queue, last run reuse, runs and spend over 7 days
putnami cloud ci view <run> [--output=json]        # one run: phases, timing, cache, failures, its verdict, and the release-set members it reused
putnami cloud ci list --commit <revision>|--change <n>  # the pipelines of any CI; view and logs --pipeline <ref> read one, providers says which CI Cloud reads
putnami cloud ci usage [--window <duration>]       # runs, spend, billed cost, merges by verdict, and deploys over the window
putnami cloud ci queue [enable|disable|list|pause|resume] [--branch <b>]  # the merge queue: enable splits the rulesets with your GitHub credentials, then turns it on; list shows the line and the commit to rebase on
putnami cloud cache [status]                       # the build cache config, its identity, and the reuse of the last CI run
putnami cloud cache disable [--remove]             # disable (enabled:false) or delete the cache config
putnami cloud source connect [--repo owner/name] [--replace]  # browser-assisted GitHub authorization; structured mode requires --repo
putnami cloud source status                        # connected repository, installation, and provider health
putnami cloud source disconnect [--yes]            # idempotently disconnect after confirmation
putnami cloud config status [<app>]                # declared keys against what each environment resolves
putnami cloud config show [<app>] [--env <env>] [--with-secrets]
putnami cloud config show <app> --schema [--format table|json|yaml]
putnami cloud config show <app> --key <key>
putnami cloud config show <app> --secret-keys
putnami cloud config show <app> --reveal-secrets [--yes]
putnami cloud config show [<app>] --keys           # the resolved key names
putnami cloud config show [<app>] --metadata       # the merge metadata
putnami cloud config validate [<app>] --env prod
putnami cloud config drift <app>
putnami cloud config put <app> --config-from <yaml>
putnami cloud config publish [<app>] [--env <env>]
putnami cloud secrets status [<app>]               # declared secrets, set or not; never reads a value
putnami cloud secrets list                         # workspace inventory, metadata only
putnami cloud secrets list <app> [--env <env>]
putnami cloud secrets set <app> <key> --from-stdin  # or --from-file <path> / --value <v>
putnami cloud secrets reveal <app> [<key>] [--yes]
putnami cloud secrets delete <app> <key>
putnami cloud db status [<db>]                     # databases against the workloads putnami.ci.json selects
putnami cloud db list|info|grant|connect
putnami cloud db migrations publish [<app>]
putnami cloud env status [<env>] [--strict] [--output=json]  # each declared environment against what it runs: its channel, each workload and its platform host, and the DNS record of each custom domain
putnami cloud env status [<env>] --health|--provenance  # the deployment table: CD header, then per-workload revision/health; --health adds errors (10m), top error, and on-main; --provenance shows commit → release → revision → config version
putnami cloud env doctor [<env>] [--strict]       # CD prerequisites as a status node; exits 1 when one is missing
putnami cloud env enable [<env>]
putnami cloud infra plan [<project>] [--output=json]  # the deployment plan of each workspace workload, from its aggregated infra manifest
putnami cloud deploy publish-v2 --request-file ./publish-v2-deploy.json [--env prod] [--wait] [--timeout <dur>]  # operator: submit an exact release set
putnami cloud deploy publish-v2 --request-file ./publish-v2-deploy.json --rotate-database-password <project>[,<project>] --wait  # operator: rotate those workloads' database passwords; restarts them
putnami cloud deploy status <release-id>           # one release as a status node; exits 1 when it failed, or ended partial or skipped
putnami cloud logs [<app>] [--env <env>] [--since <t>] [--level <sev>] [--follow] [--output=jsonl]
putnami cloud logs [<app>] --cursor <c> | --all     # cursor pagination / follow all pages
putnami cloud traces [<app>] [--env <env>] [--slow <dur>] [--from <t>] [--to <t>] [--output=jsonl]  # each trace's root span
putnami cloud traces --trace <trace-id> [--output=jsonl]  # one trace with all its spans; needs no app
putnami cloud metrics [<app>] [--env <env>] [--window <dur>] [--output=jsonl]
putnami cloud telemetry show [--app <app>] [--output=json]  # the workspace row, each service row, and what each service ends with
putnami cloud telemetry set [--app <app>] [--budget <n>] [--ratio <0..1>] [--floor <n>] [--parent follow|decide] [--log-level <level>] [--for <duration>]
putnami cloud telemetry reset [--app <app>]        # remove the row: back to the service's own settings
putnami cloud registry-token --host <host>         # machine command: host-based compatibility alias
```

`putnami cloud infra plan` prints, for each application workload of the
workspace, what its aggregated infra manifest (`.gen/requirements.json`) asks a
deployer to provide: databases, events, storage, secrets, scheduled jobs and
runtime. It reads the manifests a build wrote and runs no build, so a workload
that was never built shows `No aggregated manifest`. It makes no network
request and needs no sign-in. Name a project to plan only that project; a
project that is not an application workload is refused. Workloads print sorted
by name. With `--output=json` or `--output=jsonl` the result envelope's `data`
holds one entry per workload (`workload`, `status` of `ok`, `missing` or
`invalid`, and the `manifest` or the `diagnostics`): an object for one workload,
an array for several, `[]` for none.

The command does not load the workspace. The CLI lists every workspace project
with its resolved `type` in the job context, and the command plans the projects
whose type is `application`. A context without the `workspaceProjects` member, or with a project that gives
no `type` (a CLI older than the job context change), is refused with a message
that says to upgrade the CLI; the command never reads a missing type as
`application`. A workspace with no projects prints `No workloads found.`, as the
core does.

`putnami cloud traces` lists the traces of an app over a window
(`GET /v1/workspaces/{workspace}/traces`). On Putnami Cloud, observability-api
builds that listing from Cloud Trace's root-span view, so each listed trace
carries its root span alone, whatever the trace holds, and the listing's
`spanCount` is always 1. The command therefore prints no span count for a
listed trace and says after the list, on stdout, or on stderr with
`--output=jsonl`, that a listed trace may show its root span only. Each
`--output=jsonl` line is `{traceId, name, start, duration, attributes, spans}`.
`--trace <trace-id>` reads one trace by id
(`GET /v1/workspaces/{workspace}/traces/{traceId}`, the read the Putnami MCP
`query_traces` tool makes with `trace`) and prints all its spans: a headline
with the span count, then the span tree, each span as its offset from the
trace's earliest span, its duration, its name and its `service`. It resolves
the workspace only, so it needs no app. With
`--output=jsonl` it prints one object, `{traceId, name, start, duration,
spanCount, attributes, spans}`, where `spanCount` is the number of spans in
`spans`. The id is 32 hexadecimal digits, sent lowercased; another value exits 2.
`--trace` takes no `--slow`, `--from`, `--to`, `--limit`, `--cursor`
or `--all`, and a trace the workspace does not hold exits 4 with
`trace <id> not found in workspace <workspace>`.

`putnami cloud telemetry` reads and writes the telemetry settings config-api
keeps for the workspace (`GET|PUT /v1/workspaces/{workspace}/config/telemetry`):
a workspace row, which every service without a row of its own takes, and one
row per service, named by the app's canonical name (`--app` resolves it as every
cloud command does). The workspace collector returns a service's settings on
each export as its `Putnami-Export-Directive`, so a running service applies them
within a few minutes, without a redeploy: each trace setting replaces the
service's own, higher or lower, and the log level only tightens. An unset field
keeps the service's own setting. `set` reads the row, writes the flags it is
given into it and keeps the others; two writes at once keep the last one. It
checks each range before any call (budget and floor from 0 to 1000000, ratio
from 0 to 1, parent policy `follow` or `decide`, log level `debug`, `info`,
`warn` or `error`), and a refusal names config-api's reason. `--parent decide`
makes a service behind a load balancer sample its own server spans instead of
following the edge's flag. `--for <duration>`, such as `1h`, gives the row an
expiry: config-api reads the row as absent past it, so its services return to
the workspace row or to their own settings by themselves, within the ttl of
the last directive they received. Without `--for`, `set` writes the row with no
expiry, so it holds until reset, and says so when the row had one; `--for`
alone moves the expiry of a row that sets something. `show` prints each row's
expiry after `until`; the settings in force name none, since they may come
from both rows. `reset` removes the row. `show` needs
`platform.workspace.read`; `set` and `reset` need `platform.workspace.manage`,
as a person. The settings hold in every environment of the workspace.

```bash
putnami cloud telemetry set --app surfaces/workloads/app --ratio 1 --parent decide --for 1h
```

`putnami cloud status` reads 12 entries at once and gives each a state: `ok`,
`degraded`, `failing` or `unknown`. The entries are `whoami`, `token`,
`registries`, `packages`, `channels`, `ci`, `cache`, `source`, `config`,
`secrets`, `db` and `env`. An entry whose read fails, or that does not answer
within 15 seconds, shows as `unknown`. Each line names the next command: the
entry's fix when it has one, else its own status command. The deployment table
lives under `putnami cloud env status --health` or `--provenance`.

Every status command builds one status node from
[`internal/clicore/statusnode.go`](internal/clicore/statusnode.go) and exits by
one rule: 1 when the node is `failing`, and also when it is `degraded` or
`unknown` under `--strict`; 0 otherwise.

### Machine output (`--output`)

Every command speaks one canonical machine-output contract so an AI agent (or any
script) has a single stable flag to reach for:

- `--output=jsonl`: the canonical structured selector. For a **streaming**
  command (`logs`, `traces`, `metrics`) it emits exactly one JSON object per item
  (newline-delimited JSON). For a **one-shot** command (everything else) it emits
  the shared CLI result envelope as one compact JSON line.
- `--output=json`: equivalent to `--output=jsonl` for a one-shot command (one
  indented object). On a streaming command it also selects structured output;
  the stream is still one object per line.
- `--json`: the compatible boolean **alias**, equivalent to `--output=json`. It
  stays, and keeps working identically for existing scripts.
- default (no selector, or `--output=text`): the unchanged human surface.
- `--output=cloud-logging`: reserved by the shared Putnami CLI contract for
  structured Cloud Logging renderers.

**Resolution.** `--json` is exactly `--output=json`. Combining `--json` with any
different explicit output mode, including `jsonl` or `text`, is a usage error.
An unrecognized `--output` value is also a usage error. This contract has one
source, [`go.putnami.dev/protocol/cli`](../../protocols/cli), consumed through
[`internal/clicore`](internal/clicore), so the meaning cannot fork per command.

**Per-command JSON schema.** One-shot structured output is the shared
`putnami-cli-result-v2` envelope. `command` names the root entry. For a status
command, `data` is the status node, on success and on failure alike. For
example, `putnami cloud whoami --output=json` prints, without its `metrics`:

```json
{
  "protocolVersion": 2,
  "command": "cloud whoami",
  "status": "success",
  "exitCode": 0,
  "data": {
    "id": "whoami",
    "title": "whoami",
    "state": "ok",
    "detail": "you@example.com, workspace ws-acme",
    "children": [
      {"id": "whoami.session", "title": "session", "state": "ok", "detail": "signed in as you@example.com"},
      {"id": "whoami.workspace", "title": "workspace", "state": "ok", "detail": "linked to workspace ws-acme"}
    ]
  }
}
```

`putnami cloud status --output=json` prints `{state, entries}` as `data`: the
worst state, and the node of each entry. `putnami cloud env status --health
--output=json` and `--provenance` keep the deployment JSON:
`workspace_id`, `deployments`, `channel_follow` and, with `--health`, `health`.

`protocolVersion` is how a consumer tells the contracts apart: it is present on
every version-2 document and absent from every version-1 one, so branching on
`typeof doc.protocolVersion === "number"` is the whole compatibility story: no
CLI version, no flag. Version 1 was emitted by builds published before
`protocol/cli` deleted its v1 emitters.

Failures use the same envelope with `status:"failure"` and an `error` object; an
interrupted command reports `status:"aborted"` rather than folding into failure.
Both carry the shared exit-code taxonomy (`0` success, `1` failure, `2` usage,
`3` auth, `4` api, `130` signal).

Streaming commands emit one object per item: `logs` one log entry per line,
`traces` one trace summary per line (with its root span, and
`traces --trace <id>` one object with every span), `metrics` one series per
line (fields as returned by the workspace `/logs`, `/traces`, `/metrics`
endpoints). One-shot
commands place their command-specific payload under `data`. For example,
`cloud ci report` sets `data` to `{run_id, subject_id, status, conclusion,
provenance, verified, idempotent, workspace_id, repo, sha, submission_id,
reports}`, and `cloud token --output=jsonl` sets `data` to the scoped bearer
envelope. `cloud ci report -- <cmd…>` consumes the wrapped command's
`--output=jsonl` stream unchanged (its tee'd test, coverage and build report
batch is independent of this flag on `report` itself). This wrapper is how CI
that runs outside Putnami's hosted runners reports its tests, coverage and
builds. After the command exits, it folds that batch from the complete session
record the stream's final `session:end` names,
`.putnami/sessions/<sessionId>/events.jsonl` under the workspace root, because
a large run's stdout drops records once its output budget is spent. The record
must hold that one `session:end` as its last line, byte for byte; a line in it
that the fold cannot read is counted in `malformedLines` and skipped. When the
stream names no session record, or the file is outside `.putnami/sessions/`,
unreadable or from another session, the batch comes from stdout as before, and
one stderr line starting `note: delivery reports come from the command's
stdout` says why. That batch's `elidedLines` counts every record the stream's
`session:end` reports as left out, including the per-test `test:case` and
debug records that normal output always omits. Delivery marks a batch partial
when that count is not zero, so a batch from the stdout of a normal-mode run
that reported test cases is partial.

**App resolution**:

1. First positional after the verb (for example `putnami cloud config apps/auth-server`). This matches the native `putnami build <app>` convention. For `secrets`, project-wide commands use the positional after the subverb (`putnami cloud secrets list apps/auth-server`), and key commands use `<app> <key>` (`putnami cloud secrets set apps/auth-server database.password --from-stdin`).
2. Walked up from the current directory until the nearest workload project (the same resolution the native CLI uses). `cd apps/auth-server && putnami cloud config` resolves `apps/auth-server` automatically.
3. Legacy fallback: a top-level `putnami.json` at the workspace root (for single-project workspaces).
4. Error: `could not determine app; pass it as the first positional or cd into a workload directory`.

A project answers to the name the workspace gives it: the `name` of its
`putnami.json`, else its provider's name (a Composer package, for example),
else the scope name pattern or its directory. Under a `putnami` task the
extension reads those names from the job context; run on its own, it reads
each `putnami.json` `name`.

Name-based lookup excludes assistant worktree copies under `.context` and
`.claude`; those copies cannot shadow the selected workspace's real project.

`cloud config publish` still accepts its existing compatibility flags. New
config and secrets workflows target apps positionally.

`putnami cloud login` opens the verification link automatically and prints the
device URL, code, and prefilled direct link. Use `--no-open` when you want those
instructions printed without launching a browser. Under `--output=jsonl` it
prints no instructions: it writes one record before it waits,
`{"type":"device_authorization","user_code":…,"verification_uri":…,"verification_uri_complete":…,"expires_in":…}`,
so a host with no terminal can hand the code to an approver, then the result
record once the code is approved. The record never carries the device code.
`login`, `logout`, `whoami` and `status` run no workspace install and no client
generation first. After authorization, the
command prints the active identity when `/userinfo` or token claims provide one
and suggests `putnami cloud setup` when the current repository is not configured
yet. `--workspace` on login is ignored; use
`putnami cloud setup --workspace <id>` to select the repository's cloud
workspace.

`putnami cloud setup` verifies the workspace already recorded in the root
manifest when present. `putnami cloud setup --workspace <id>` selects or joins
an existing workspace by id, and setup without an existing link creates one from
the root manifest name. Only the data needed to connect this repository to its
workspace is committed to the root manifest: the workspace id, plus the
control-plane URL when it differs from the public default
(`https://api.putnami.cloud`). The full resolved set (workspace id, control-plane
URL, default environment, display name, and repository) is mirrored to
`.putnami/cloud-link.json` for the legacy read path and faster workspace-root
discovery. Setup is the one-stop "configure this repository for Cloud"
entrypoint: it also provisions every workspace-local feature, the remote build
cache included (see [Build cache](#build-cache)). Pass `--no-cache` to skip
cache provisioning and leave any existing `.putnami/cache.json` untouched.

`putnami cloud setup --slug <slug>` chooses the slug of the workspace that
setup creates. A slug is the workspace's short name: at most 12 characters,
lowercase letters, digits and single dashes, starting with a letter. The
workspace's services start with `<slug>-`, and the workspace holds the event
topic names that start with `<slug>.`. Setup refuses a malformed slug, the
platform's own names (`reservedWorkspaceSlugs` in
[`internal/cloudcli/setup_slug.go`](internal/cloudcli/setup_slug.go)), and a
slug that ends with a dash and one of them, such as `my-data`, before any
request. Runtime refuses every push receive of a topic named under such a slug:
the subscription ID of a receive of `my-data.orders` reads `data.orders` after
a dash, a platform name. A workspace keeps its slug: when setup links an
existing workspace, it accepts `--slug` only when it is that workspace's slug.
Without the flag, identity-api derives a slug from the workspace id.

`putnami cloud setup --auto` is the non-interactive "ensure" mode. It configures
Cloud only when the repository already has a linked workspace (from the root
manifest or `--workspace`) and the user is signed in; it never creates a
workspace and never fails. When neither condition holds it skips with a short
note and exits `0`.

`putnami install` also runs the Cloud extension's workspace installer. When the
root manifest already records `options["@putnami/cloud"].workspace`, the
installer restores workspace-local Cloud state without a control-plane call:
`.putnami/cloud-link.json`, `.putnami/cache.json` when missing, and the
non-secret registry endpoint index in `~/.putnami/registries.json`. It cannot
write a registry token source until an exact owner and package target is known.
If the root manifest is not linked, installation returns a successful skip even
when a session exists or `--workspace` is supplied. It never creates or selects
a workspace, subscribes or activates a product. A linked checkout needs no
session and no network for this local preparation; hosted reads use the
existing session when invoked. Existing `.putnami/cache.json` settings are
preserved unless the install is forced. The Cloud installer never writes agent
configuration wiring.

`putnami cloud token --json` prints a workspace-scoped bearer for
scripts that need to call the control-plane or config APIs directly. The
command reads the repository config from the root manifest, mints or reuses the
cached scoped access token, and returns the token, workspace id, control-plane
URL, token type, and expiry.

The global bearer for platform-operator routes is
`putnami operator token --global`, from the `@putnami/operator` extension.
`putnami cloud token --global` fails with a usage error that names that
command.

`putnami cloud token create|list|revoke` manages **workspace-owned** `pkt_*`
machine tokens for CI and agents, backed by the auth server's `/apikeys`
surface. All three subcommands resolve the linked workspace and a
workspace-scoped session token (carrying `apikeys:write` from login), so the
server gates on workspace membership; a non-member or missing-scope caller
surfaces the server's 403 cleanly.

- `putnami cloud token create --name <n> --scopes <s,...> [--expires <dur>]`
  creates a token owned by the linked workspace (`owner_kind=workspace`,
  `owner_principal_id` = the workspace id, which the server enforces again).
  Scopes are accepted comma- or space-separated and sent as the canonical
  space-joined `allowed_scopes` string; `--expires` accepts a duration (`30d`,
  `12h`, `2w`) or an explicit RFC 3339 timestamp. The raw `pkt_*` is printed
  **exactly once** with a "store it now, it won't be shown again" warning and
  paste-ready hints (a GitHub Actions `gh secret set PUTNAMI_CLOUD_TOKEN` line,
  plus `export PUTNAMI_CLOUD_TOKEN` and `export PUTNAMI_E2E_TOKEN` lines). The
  CLI never persists the secret. Use resource-owned machine scopes such as `cache.read`,
  `deploy.read`, `deploy.write`, and `delivery.ingest`. `cache.write` gives a
  workspace machine token nothing: only a hosted CI run writes to the build
  cache. Human management scopes like `apikeys:write` belong to the signed-in
  session that calls `/apikeys`, not to the workspace machine token.
- `putnami cloud token list` prints the workspace's active tokens (name, scopes,
  created, expires, last-used, id). It never prints the secret and hides
  already-revoked tokens.
- `putnami cloud token revoke <id|name>` revokes a token; a name is resolved to
  its id through the list (an ambiguous name is a usage error: revoke by id).

With `--organization <id>`, `create`, `list` and `revoke` manage that
organization's **ingest tokens** instead: the `pkt_*` token a repository's own
CI uploads its evidence with. They call identity-api's
`/v1/organizations/{organization}/tokens` routes on the control plane under
the signed-in session, which needs `platform.organization.manage` on that
organization; a 403 says so. They need no workspace link and run outside any
workspace; inside one, they read only the link's control-plane URL.
`putnami cloud login` and `logout` run outside a workspace too, so a
person with no workspace signs in first. An organization token belongs to the organization, carries no
workspace and the `delivery.ingest` scope only, so `create` refuses any other
`--scopes` and the client bindings before it calls. `create` sends the name
and, with `--expires`, the expiry, and prints the raw token **exactly once**
with the `PUTNAMI_CLOUD_TOKEN` settings of a CI; no error of these commands
quotes an answer body, so a malformed answer never prints the token.

Give each token the fewest scopes it needs. To rotate a token, create the new
one, switch its consumers to it, verify them, then revoke the old one.

`putnami cloud packages` administers the linked workspace's namespace
bindings and release-history grants. It never accepts an owner override:
`.putnami/cloud-link.json` selects the owner, and the serving domain verifies
the signed-in user's authority.

- `packages status [<protocol>]` checks each npm, go, oci and put namespace
  binding the checkout needs. A missing one reads `degraded`, with the
  `namespaces activate` command that records it as its fix. Without an oci
  binding, oci reads `ok` when the workspace holds at least one active OCI
  publisher share from the workspace that owns the namespace.
- `packages namespaces activate --protocol <gomod|npm|put|oci> --namespace
  <exact> --idempotency-key <key>` records a namespace binding through
  Distribution's control-plane API; `namespaces list` reads active bindings.
- `packages grants create --grantee-workspace-id <workspace UUID>
  [--channel <channel>] --idempotency-key <key>` grants read access to the
  owner's release history, optionally limited to one channel. The native Put
  endpoint validates the owner's current grant-admin role; the credential
  carries the `put` protocol marker, which grants no namespace authority itself.
- `packages grants list [--include-revoked]` and `packages grants
  revoke <grant-id>` use the same owner-scoped native Put endpoint. Package,
  protocol, action, principal, scope, audience, TTL and owner overrides are
  refused before credentials or requests.

`putnami cloud login`, `putnami cloud setup`, and `putnami cloud registries
setup` record registry endpoints and host-only token recipes such as
`putnami cloud token --for npm`. Automatic install and setup preserve existing
native credential files. Explicit login or registries setup removes legacy
static npm, Go and OCI entries for the configured hosts; unrelated entries and
existing Put credentials remain intact.

Language dependency installation reads registry hosts from
`putnami.workspace.json` (`registries.npm.scopes` and `registries.go.origin`).
An existing `.npmrc` is not a replacement for that declaration: the language
extension requests fresh native credentials only for explicitly declared hosts.

`putnami cloud token --for put` returns the native Distribution bearer for the
linked human workspace. Archive publication uses that same IAM-backed Put
authority. An explicitly configured machine broker credential for the selected
Put host is exclusive: its exchange failure is terminal and never falls through
to a human session. The CLI derives `putnami/cloud` from the scoped extension
identity `@putnami/cloud`, or the authored binary-name override; it does not
accept owner or direct channel authority. A generic `putnami publish --all
--channel stable,canary` passes its channels through the strict coordinator
plan, and the archive step verifies that plan before writing immutable bytes.

The CLI entry point forwards structured artifact events from publication commands
to the host, so successful uploads provide the verified member records required
for release-set finalization.

Archive publication writes a version without a channel. The release-set v2
coordinator consumes the verified member fact, stores the snapshot under the
separate release namespace (declared in `putnami.ci.json`), and performs the
channel compare-and-swap. The native package coordinate and release namespace
are different identities. Publishing from a CI principal therefore still
requires that principal to have real IAM authority over the existing Put
package; the project name, release namespace, and source workspace grant none.

In a hosted CI run (`CI_RUN_ID` set), a successful `release-set release` then
hands Control the Docker images the run published, so Control can deploy them.
The handoff fails the release step when that image evidence is missing,
ambiguous, or rejected. It is skipped only when the workspace-root
`putnami.ci.json` parses and declares no deploy workloads: no environment lists
a `workloads` selection rule. For example, an environment with only a
`channel` deploys nothing. A missing or invalid `putnami.ci.json` does not skip
the handoff, so the evidence checks still apply.

A workspace that declares `registries.oci.publish` as `oci.putnami.dev/putnami`
keeps the `putnami/…` native coordinates in both the image probe and the
publisher, while Cloud owns its separate release-set heads.

`putnami cloud packages copy <src-ref> <dst-ref>`, `putnami cloud packages retag
<ref> <tag...>`, and `putnami cloud packages revert <repo>:<tag>` copy, retag,
and roll back images on `oci.putnami.dev` **server-side**. Refs are
registry-relative (`ns/name`, `ns/name:tag`, or `ns/name@sha256:...`); the copy
destination is `<repo>[:tag]` (the manifest keeps its digest). Both verbs probe
`GET /v2/_putnami/capabilities` once and use the server-side fast path
(`/v2/_putnami/copy` and `/v2/_putnami/tag-digest`) when advertised. That is a
pure metadata operation within the shared content-addressed store, so no blob
bytes move and a multi-arch image index is copied whole (every child platform
manifest comes along). Against a registry that does not advertise the
capability they fall back to the standard distribution API (cross-repository
blob mount and manifest PUT; a multi-arch index is refused there). Credentials
flow through the same registry token seam as `cloud token --for oci`, never
provider credentials.

`putnami cloud deploy` has two subcommands. `deploy status <release-id>`
reads one release. `deploy publish-v2 --request-file <path>` is the operator
continuous-deploy request: it reads a closed, bounded document containing one
immutable Source revision, the current accepted-definition revision for
Control's compare-and-swap, one immutable release-set id and digest pair, and
exact OCI image plus Put config selectors (and ordered Put migration selectors)
for every workload it names. The CLI first asks Control to accept
`putnami.ci.json` at that Source revision, then submits only the returned
definition revision and the supplied immutable Distribution selectors under
`publish_v2`. It never resolves a channel head or rebuilds selectors from local
manifests. A request that names an older release set and one workload rolls
that workload back. For example:

```json
{
  "protocolVersion": 1,
  "sourceRevision": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
  "expectedEnvironmentDefinitionRevision": 0,
  "releaseSetRef": {
    "id": "rs_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    "digest": "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
  },
  "projects": [{
    "name": "apps/service",
    "image": {
      "ecosystem": "oci",
      "coordinate": "acme/apps-service",
      "version": "1.2.3",
      "artifact_digest": "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
    },
    "config": {
      "ecosystem": "put",
      "coordinate": "config/apps/service",
      "version": "1.2.3",
      "artifact_digest": "sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
    }
  }]
}
```

The owner APIs revalidate the accepted definition, release set, and member
membership before deployment. Variants and managed-data deployment remain
unsupported and fail closed.

`--rotate-database-password <project>[,<project>]` rotates the Postgres
password of each named workload's database login in that deploy: the CLI sets
`rotate_database_password` on exactly those projects of the `publish_v2` body,
and Config issues a new password that the deploy's login step applies and
promotes. Each name must be a project the request file deploys; the request
file itself cannot set the member. The rotation rolls a new revision, so it
restarts the service: until the new revision serves, instances of the old one
cannot open new database connections. A tagged run cannot rotate, since its
revision signs in with the main revision's login, and Control's preflight
refuses it; this command never starts a tagged run, and still refuses a
rotation under a tagged release id before any call.

To answer a leaked login, follow the runbook
`docs/runbooks/database-login-password-leak.md` in Putnami/cloud: name the
login, then, in place of its step 3's hand-edited Control body, deploy the
serving release's request file with the flag. Keep only the leaked workload's
project in that file: every project it names rolls a new revision. Then check
the new generation as its step 4 says, and restart the instances its Restart
section lists:

```bash
putnami cloud deploy publish-v2 --env prod --request-file serving.json \
  --rotate-database-password apps/service --wait
```

`--wait` polls `GET /deploy/<release_id>` until the release settles or
`--timeout` fires (default 5 m), and reports the durable service-worker
backend, the deploy worker's service and revision, and the attempt number as
they change. The terminal human and JSONL result names per-workload candidate
and serving traffic outcomes and includes separately named control-plane
timing observations.

The CLI sends no classic release body: there is no `--preview`, `--force`,
`--image-version` or `--rebind-datasource`, and no `env sync`.

`putnami cloud config <app>` fetches the published schema and resolved
non-secret config, then prints every expected non-secret key with `set`,
`default`, or `missing` status. This works immediately after
`putnami publish <app>` even when no config values or secrets have been
written yet. `--schema` prints the published schema as a table by default;
`--format json` returns the raw schema JSON and `--format yaml` returns YAML.
`--key <key>` prints one resolved non-secret value, and `--secret-keys` lists
schema-declared secret keys with `set` or `missing` status plus setup commands
for missing secrets. Secret-key status is served by `/api/secrets/status` so
the CLI does not need to infer field status from path-only metadata.
`--reveal-secrets` asks `/api/configs/resolve` to merge plaintext secrets and
requires an interactive confirmation or `--yes`. The legacy `list`, `show`, and
`resolve` subcommands remain for compatibility; `--with-secrets` still uses the
server's redacted merge mode. `putnami cloud config put <app> --config-from
<yaml>` is the explicit override path for forcing non-secret values from a YAML
file; normal `publish` discovers committed env config automatically.

`putnami cloud secrets` calls config-api's `/api/secrets` routes through the
control-plane host. The CLI reads the configured workspace from the root
manifest and mints a short-lived workspace-scoped access token from the global
login session before calling the API. `list` without a project returns a
workspace-wide metadata inventory (project, environment, path, UpdatedAt) and
never decrypts values. Project commands take `<app> <key>`; keys are dotted
(`database.password`) and the CLI splits on the last dot, with
`--block`/`--field` available as the explicit escape hatch. Writes are
schema-gated server-side: if the app's schema has not been published yet, the
CLI surfaces a clear "run `putnami publish` first" hint. A secret is stored
under its config key (`crm.apiKey`), the name `infra/requirements.json` lists
for it. Once the schema is published, `set` stores a key the schema does not
declare with a warning, since the next release may declare it. `reveal` is the only
new plaintext verb; it requires an interactive confirmation or `--yes` in
non-interactive scripts. `get <key> --reveal` remains as a compatibility path.
`delete` is idempotent (404 returns successfully). Discovery still supports the
current-directory project shortcut for compatibility; pass `<app>` positionally
and `--env` to target an environment other than the configured default
(`prod`).

## Build cache

`putnami cloud setup` provisions the remote build cache by writing
`.putnami/cache.json` at the workspace root. The Cloud cache provider reads
this file on the next build; the core reads no cache configuration. The
provider negotiates against the cache and restores hits using a per-user
bearer. A linked workspace without the file uses the default of its workspace
link, `https://cache.putnami.cloud`. A laptop reads the shared cache and
writes nothing to it; only hosted CI writes. The file is safe to commit. It
never contains a token, only a token *source*:

```json
{
  "enabled": true,
  "url": "https://cache.putnami.cloud",
  "token": { "command": ["putnami", "cloud", "token", "--for", "cache"] }
}
```

- `enabled` (default `true`) plus a non-empty `url` makes the cache active.
- `mode` is one of `minimal`, `toplevel`, or `full`. Setup and install write it
  only when `--cache-mode` or `PUTNAMI_CACHE_MODE` requests one. Without it, the
  cache provider picks the mode per run: `minimal` on a hosted run, `full` on a
  developer machine. A file that already records a mode keeps it. Override the
  endpoint with `--cache-url`.
- `token` is a non-secret *source*, never a bearer:
  - `{ "command": [argv...] }`: the CLI runs the argv and uses trimmed stdout as
    the bearer.
  - `{ "url": "https://..." }`: the CLI fetches the trimmed response body.

**No shared secrets.** Setup records `putnami cloud token --for cache` as the
source. That command mints an ephemeral key restricted to `cache.read`,
exchanges it once for a short-lived `cache` audience JWT, and immediately
revokes the backing key. It prints only the bare bearer on stdout. The key also
has a bounded expiry if best-effort cleanup fails, and no long-lived secret is
written to disk or committed. The managed cache server isolates entries by the
JWT's `scope_ref.workspace_id` and enforces the cache scope on this
API-key-derived machine identity.

**Only hosted CI writes.** The managed cache server stores task results only
from a hosted Putnami CI run: the per-run cache lease, which carries `cache.ci`,
or the CI runner's service account. It refuses a write from every other
credential with a 403, `a developer credential reads the shared cache; only CI
writes to it`. That covers a signed-in laptop and a member's workspace machine
token, even one created with `cache.write`: both read the shared cache and write
nothing.

**Delegated sessions.** A session that a person's MCP connection approved is
delegated: its access token carries an actor (for example `agent-cli`) and is
bound to one workspace. Such a session may not create an API key, so for it
`putnami cloud token --for cache` creates none: it prints the session's own
access token, refreshed first when it expired. The cache server admits that
token for reads. A delegated session bound to another workspace than the
workspace link fails and names both workspaces. Like the signed-in user's
token, it reads the shared cache and writes nothing, so off a hosted run the
session opens read-only and prints one line. `PUTNAMI_CACHE_TOKEN` still wins
when it is set. A delegated session mints no registry token either, and sends
no `POST /apikeys` for one: the read credential of `credential-provider`
answers absence, so the engine keeps the machine's native registry
credentials, and `registry-token` and `putnami cloud token --for
npm|go|oci|put` exit with an authentication error that names the delegated
session, which the registry credential seam reads as absence.

**Sessions with no signed-in user.** A cloud agent session or a CI job holds
one secret, `PUTNAMI_CLOUD_TOKEN`: a workspace machine token with the
`cache.read` scope. The token command needs a signed-in user, so the cache
provider sends `PUTNAMI_CLOUD_TOKEN` to the cache server instead. It does so
only when all of these hold:

- `PUTNAMI_CACHE_TOKEN` is not set.
- No usable user session is stored in `~/.putnami/auth.json`. A signed-in
  user keeps the token command.
- No hosted Putnami CI launcher started the run.
- The token source is absent or is `putnami cloud token --for cache`. A custom
  command, a `url` source, and a metadata identity keep precedence.
- The value is exactly one workspace machine token (`pkt_…`).

The token reads the shared cache only. It is not written to
`.putnami/cache.json` or to a log. The provider cannot re-mint it, so a request
the cache server refuses is not retried.

The token is opaque, so the provider cannot read its scopes. It relies on the
server rule above instead: a machine token never writes, whether it carries
`cache.write` or not. A session that holds a machine token in `PUTNAMI_CLOUD_TOKEN`
or `PUTNAMI_CACHE_TOKEN` therefore opens read-only, unless a hosted CI launcher
started the run. It sends no write request and prints one line in place of an
`auth refused` warning: the CLI prints `the remote cache is read-only for this
credential` once the provider declares the session read-only at initialize,
and an older CLI that does not list the `read-only` capability gets the
provider's own line, `the remote cache is read-only for this run`.

The signed-in user's token command (`putnami cloud token --for cache`) is a
developer credential, which the server lets read and not write, so off a
hosted run that session opens read-only too. The provider says so at
initialize with the `read-only` capability: the CLI then exports no entry,
sends no upload and no run marker, and prints the one line itself, `the remote
cache is read-only for this credential`. Every other token source still learns
from its first refused write.

`putnami cloud cache status` names the
variable on its identity line and does not read the last CI run, which needs a
signed-in user.

**Override.** Set `PUTNAMI_CACHE_TOKEN` to a pre-minted bearer to bypass every
other source. When it is set, it wins. A member's machine token (`pkt_…`) set this way
reads the shared cache only, and the session opens read-only just as it does
with `PUTNAMI_CLOUD_TOKEN`. `putnami cloud cache status` names
`PUTNAMI_CACHE_TOKEN` on its identity line while it is set. With no signed-in
user, it does not read the last CI run. `PUTNAMI_CACHE_URL` and `PUTNAMI_CACHE_MODE`
override the persisted `url` and `mode` for a single run.

**Successful run markers.** The managed cache also stores a separate CI baseline
marker for successful full-target runs. Fresh `main` or `master` CI checkouts
can ask the cache for the last successful SHA for the authenticated cache
namespace, opaque workspace identity, branch, normalized command list, optional
params hash, and `selection:"all"`. This marker is separate from Action Cache
entries: per-job hits never prove that the whole requested target passed at one
commit.

- `POST /v1/cache/run-marker/lookup` accepts
  `{ protocolVersion, workspace, branch, commands, paramsHash?, selection }` and
  returns `{ protocolVersion, marker? }`, where `marker.sha` is the successful
  HEAD SHA and `marker.updatedAt` is the server timestamp.
- `POST /v1/cache/run-marker/publish` accepts the same key fields plus `sha` and
  optional `observedSha`. The server publishes only when the marker is missing or
  the current marker still matches `observedSha`, so late parallel CI runs cannot
  overwrite a newer success. A benign race returns `published:false`; lookup or
  publish failures are best-effort and clients fall back to all projects.

**Inspect and disable.** `putnami cloud cache` (alias `cloud cache status`)
checks the persisted config and the active identity, and shows how many tasks
the last CI run took from the cache, read from that run's builds report. A
linked workspace without `.putnami/cache.json` reports the default its builds
use, `https://cache.putnami.cloud` from the workspace link.
`putnami cloud cache disable` sets `enabled:false` (keeping the file so it can
be re-enabled by re-running `putnami cloud setup`); add `--remove` to delete
`.putnami/cache.json` outright.

### Cache provider

`@putnami/cloud` ships the remote cache as an out-of-process **cache provider**:
the build scheduler (core) launches the extension binary's `cache-provider` command once per build
run and drives it over the provider RPC defined in
[`go.putnami.dev/protocol/cache`](../../protocols/cache/provider.go)
(`provider.go`). The RPC is newline-delimited JSON request and response over
the subprocess's stdin and stdout, with large blobs moving through a
content-addressed **blob-exchange directory**
(`InitializeParams.BlobExchangeDir`) rather than the pipe. The v3 manifest
contributes the provider through its explicit `cloud-cache-provider` task
identity; command-name and extension-version probes do not select it. The
`initialize` handshake's protocol version remains runtime wire validation. The
cache server and this provider import the same `protocol/cache` types, so the
wire contract cannot drift.

When the provider-RPC v2 handshake is selected, the cache server derives entry
provenance from the verified bearer at commit time: admitted CI workload OIDC
identities produce `trusted` entries, while developer and workspace tokens
produce `hint` entries. The provider never trusts producer or channel values
asserted by core. Old provider sessions use the v1 response shape unchanged;
channel-less legacy entries remain available to the framework's local fallback
policy.

The provider is the client half of the cache; the cache **server** is
cache-server. They are complements, not copies. Token resolution, gzip
compression, and presence each have one source: resolution in
`remotecache.TokenSource`, compression in
[`internal/deliverycli/internal/remotecache/compress.go`](internal/deliverycli/internal/remotecache/compress.go),
and presence in core. All of them use the shared `protocol/cache` vocabulary.

**Responsibility split**: what core owns and what the provider owns:

| Responsibility | Owner | Notes |
| --- | --- | --- |
| **Presence** (`.putnami/cache-present.json`) | **Core** | Core owns its CAS, so it passes the digests it already has in `InitializeParams.KnownDigests`. The provider only *consumes* that set: it skips re-staging those blobs on restore, and keeps no presence file. The provider-owned-presence path via `SummaryResult.KnownDigests` (for very large warm sets) is a deferred optimization; the seam exists, unused. |
| **Eligibility** (`SideEffectingTask`) | **Core** | Core shares every key whose task is not side-effecting, whatever its duration or size. The provider's restore, prefetch and upload params carry only keys, so it serves exactly what core asks and never re-filters. |
| **Capabilities discovery** | **Provider**, per run | The provider's client probes the cache server's capabilities (find-missing, commit-batch, direct-CAS-PUT, and others) on the batch write path and memoizes per session: one client per run, not per job. |
| **Materialization mode** (`minimal`/`toplevel`/`full`) | **Provider** resolves, core applies | Core lists `provider-configuration` and sends no mode. The provider resolves core's intent when one is sent, else the configured `mode`, else `minimal` on a hosted run and `full` on a developer machine, and returns it with the echo. With the remote cache on, it prints the mode once per run on stderr, for example `cache-provider: session mode minimal (the hosted run default)`. It passes the mode to the server on every negotiate and materializes exactly the blobs the server returns for that mode (minus `KnownDigests`). |
| **gzip by uncompressed digest** | **Provider**, internal | The client transparently gzips on upload and decompresses on download; the CAS digest always addresses the *uncompressed* content, so core only ever sees uncompressed, content-addressed blobs in the exchange directory. |

CAS here means content-addressed storage.

The provider reads `.putnami/cache.json` (written by `cloud setup`) and the
`PUTNAMI_CACHE_URL`, `PUTNAMI_CACHE_MODE` and `PUTNAMI_CACHE_TOKEN`
environment; the core reads none of them. In
a session with no signed-in user it also reads `PUTNAMI_CLOUD_TOKEN`, under the
conditions listed in [Build cache](#build-cache). The
[cache provider section](internal/deliverycli/README.md#cache-provider) of the
Delivery commands gives the bounds of its uploads, restores and end of run.

**Run credential.** On a hosted run core lists the `run-credential`
capability in `initialize`. The provider echoes it only when all three hold:

1. A remote cache is configured.
2. `PUTNAMI_CLOUD_INGEST_URL` is an https Delivery ingest base, or http to a
   loopback host, with no user information, query or fragment.
3. The process denied inspection of itself (`procguard.DenyInspection`).

After the echo, core sends the run credential in one `authenticate` op. The
provider posts `{}` to `${PUTNAMI_CLOUD_INGEST_URL}/capabilities/cache` with the
credential as its bearer, and drops the credential:

| Delivery answers | The provider |
| --- | --- |
| 201 `{protocolVersion, token, expiresAt}` | Uses `token` as the session's only cache bearer. It is classed `run` and never re-minted. |
| 204 | Keeps the configured token source (`PUTNAMI_CACHE_TOKEN`, the token command or metadata). |
| 404 (a Delivery without the route) | Keeps the configured token source and logs one stderr line. |
| 5xx, 408, 429, network error | Retries once after 0.5 s. If Delivery still does not answer, keeps the configured token source and logs one stderr line. |
| 201 with a token that does not follow the contract | Keeps the configured token source and logs one stderr line. |
| Other 4xx, such as `run_terminal` or `run_credential_invalid` | Refuses `authenticate` with Delivery's `code`, else `cache_refused`. Core then builds without the remote cache. |

Without the echo, core sends nothing and the configured source serves the
session as before. The object-cache socket is negotiated in `initialize`,
before `authenticate`, so its capability probe uses the configured source.

### Credential provider

The engine asks a **credential provider** for registry credentials when an
invocation enables it with `--providers install` (or `PUTNAMI_PROVIDERS`).
`@putnami/cloud` declares `commands["credential-provider"]` and its
`cloud-credential-provider` task, which runs `{extensionRuntime}
credential-provider`. The engine starts it once per process and drives it over
the JSONL RPC of
[`go.putnami.dev/protocol/registry`](../../protocols/registry/credential.go)
(`credential.go`): one request per stdin line, one answer per stdout line,
diagnostics on stderr.

| Op | Answer |
| --- | --- |
| `initialize` | `credential-v1`, with or without `runCredential`. An invalid run credential is refused with `invalid_run_credential`, and a run credential the process cannot protect with `inspection_guard_unavailable`. On a hosted run with a Delivery ingest base and publication origins (`CI_LIBRARY_PUBLISH_PUT_URL`, and optionally `CI_LIBRARY_PUBLISH_NPM_URL`, `CI_LIBRARY_PUBLISH_GO_URL` and `CI_LIBRARY_PUBLISH_OCI_URL`), it also echoes `publication-v1` when the engine offers it, and `uploader-v1` when the engine offers both. |
| `credential`, purpose `read`, hosted run | `POST ${PUTNAMI_CLOUD_INGEST_URL}/capabilities/install` with body `{}` and the run credential as bearer. 201: the install credential `{bearer, expiresAt, hosts}`. 204: absence. Every other 4xx, 404 included: a refusal with Delivery's `code`, whatever it is (for example `install_capability_denied` or `install_capability_conflict`), else `install_refused`, never retried. 5xx, 408, 429 or network error: one retry after 0.5 s, then `install_capability_unavailable`. No usable ingest base: `install_capability_unconfigured`. |
| `credential`, purpose `read`, developer machine | One bearer for the signed-in user of a linked checkout: client `distribution`, scope `go npm oci put`, for the sorted hosts of the four registry endpoints. It is cached in `~/.putnami/registries.json` under a key no host can take, until shortly before it expires. Not signed in, signed in through a person's MCP connection (a delegated session, which may not create the API key: no `POST /apikeys` is sent), not linked, or any failure: absence, with one redacted stderr line for a failure. |
| `credential`, purpose `publish` | In a `publication-v1` session, the opened plan's write bearer for the publication origins; before `open`, `plan_not_open`. Otherwise absence, and publishing keeps `putnami cloud token`. |
| `resolve`, `open`, `release` (`publication-v1`) | Delivery decides what the run may publish. `resolve` reads channel heads from the Put registry. `open` has Delivery freeze the plan and mint its write bearer. `release` releases the set at most once per plan digest, and moves a forward-only channel only while the run is still the head of its default branch. When Delivery names a staging channel, `release` puts the set there alone, and Delivery moves the run's channels in its `deploy` phase after a green gate. |
| `upload` (`uploader-v1`) | After `open`, uploads one member of the plan to its Put, Go, npm or OCI origin with the SDK upload kit, under the plan's write bearer, which no answer carries. Each registry request asks the bearer again, renewed once half its lifetime has passed, so a long image push is not refused for it. A registry outside the publication origins: `registry_not_served`. A file that differs from the outbox descriptor: `artifact_digest_mismatch`. A put or archive version the registry holds at another digest is adopted when the version names the plan's commit, since an earlier attempt of that commit published it; any other version held at another digest: `artifact_conflict`, whose message says a retry of this commit cannot pass. A registry that refuses the bearer (401 or 403): `upload_failed`, whose message says so. Any other failure: `upload_failed`. |
| `shutdown` | Acknowledged; the process exits. It also exits on stdin EOF. |

The provider denies inspection of itself before it reads its first line, and
keeps the run credential in memory only: never in its environment, a file, an
argument, a child process or a log. Every `credential` answer comes within the
engine's 30 s op timeout: two Delivery attempts of at most 12 s each, 24.5 s
with the wait between them, and 25 s for the developer-machine mint. When the mint runs out
of time, the provider answers absence and tells the mint to stop: a pending key
creation or exchange ends, and the mint stores nothing. Two steps finish
anyway. A sign-in refresh in progress completes and is saved, because the auth
server has already rotated the refresh token. A key that was created is
revoked, with its own 5 s limit. A later read waits for that mint to return,
so two mints never run at once, and shutdown waits for it too.
Concurrent reads share one Delivery call. Stderr lines
are at most 512 bytes, and the run credential and anything shaped like a token
are replaced with `<redacted>`.

delivery-api serves both capability routes under the ingest base. The provider
calls them through delivery-api's generated client.

## Configuration

Defaults can be overridden with flags or environment variables:

| Setting | Flag | Environment | Default |
| --- | --- | --- | --- |
| Auth URL | `--auth-url` | `PUTNAMI_AUTH_URL`, `PUTNAMI_AUTH_ISSUER` | `https://auth.putnami.cloud` |
| Control-plane URL | `--control-plane-url` | `PUTNAMI_CLOUD_API_URL` | `https://api.putnami.cloud` |
| OAuth client ID | `--client-id` | - | `putnami-cli` |
| Build cache URL | `--cache-url` | `PUTNAMI_CACHE_URL` | `https://cache.putnami.cloud` |
| Build cache mode | `--cache-mode` | `PUTNAMI_CACHE_MODE` | none: `minimal` on a hosted run, `full` on a developer machine |

The extension declares an empty environment catalog. Its cached tasks
(`cloud-image-layers-check`, `cloud-validate-site-content`,
`cloud-site-content-generate`, `cloud-validate-config-project`) read no setting,
machine variable or machine file: they receive the machine base, the
`PUTNAMI_*` variables above among them, the project's `envInputs` and
`capabilities`, `TZ=UTC` and `LANG=C.UTF-8`. Nothing is written in
`options["@putnami/cloud"].environment`. Its other commands are not cached and
keep the inherited environment.

All commands avoid direct Google Cloud calls and use the control-plane API for
cloud workspace and status data.

Platform-operator commands are outside this extension. `@putnami/cloud` owns
workspace-facing report submission and portable `audit-attest`.

The Cloud SQL Auth Proxy wrapper is `putnami operator sql-proxy`. It needs
Google Cloud IAM credentials, so it is an emergency operator path;
`putnami cloud db connect` is the everyday database bridge.

## Service clients

The extension calls Putnami Cloud services through 15 generated Go clients.
Each one lives under `../clients/<service>/go` and is its own Putnami project,
`go.putnami.dev/cloud/clients/<service>`. `./putnamiw client-generate`
generates it from `../clients/<service>/schema/openapi.json`, and the
extension's build runs it first. The CLI's runtime preparation generates the
same clients into an overlay of its own (see above). Git ignores
`client.gen.go`: never edit or commit it.

The services are agency-api, auth-server, cache-server, config-api, control-api, data-api,
db-gateway, delivery-api, distribution-api, identity-api, observability-api,
oci-server, put-server, runtime-api and source-api.

The schemas come from the Put package `cloud/doc-contents-cloud-cli-schema`,
channel `canary`, version `0.0.0-20261102145238-eda90513c` (archive digest
`sha256:dab1f1b3075d46e412de527001649b4e46a7f8374e57764ae532bf5216df1204`). Its
file layout is `docs/cloud-cli-schema/services/<service>/openapi.json`. Each
file is copied byte for byte. `delivery-api` comes from a later source, and
`agency-api` and `config-api` from the putnami-cloud repository, which
[`../clients/README.md`](../clients/README.md) names. To update the schemas:

1. Fetch a newer version of `cloud/doc-contents-cloud-cli-schema`.
2. Copy each `services/<service>/openapi.json` over
   `../clients/<service>/schema/openapi.json`.
3. Run `./putnamiw client-generate --projects <the client projects>`, for
   example `--projects go.putnami.dev/cloud/clients/put-server`.
4. Adapt the call sites to the regenerated clients.

A call with no declared contract stays hand-written. Two inventories list
every such call site, and `@putnami/clientgen:validate` fails on a call site
that neither claims:

- [`clientgen.framework.json`](clientgen.framework.json) lists the Putnami
  calls with no contract yet: the session and log chunk ingest of the CI
  reporters, the screenshots upload of a change, and the OCI registry fast
  path. They wait on contract
  declarations in delivery-api and oci-server. It also lists the transport
  primitives of the remote cache client.
- [`clientgen.external.json`](clientgen.external.json) lists third-party calls:
  OAuth and OpenID Connect (OIDC), the Google Compute Engine (GCE) metadata
  server, Google Cloud Storage (GCS) signed URLs, the OCI distribution API, and
  the go.dev toolchain index.

[`../clients/README.md`](../clients/README.md) repeats the update procedure.

## Development

```bash
./putnamiw test --projects @putnami/cloud-extension
./putnamiw build --projects @putnami/cloud-extension
```

### Source layout

The published `@putnami/cloud` extension is **one manifest and one binary**.
The framework discovers exactly one `putnami.extension.json` per extension and
dispatches every subcommand through a single binary built from `cmd/putnami-cloud`. The
implementation behind that binary is split by domain into internal packages;
[`cmd/putnami-cloud`](cmd/putnami-cloud) and
[`internal/cloudcli`](internal/cloudcli) are the thin aggregator that bundles
and exposes them.

| Package | Owns |
|---------|------|
| [`internal/clicore`](internal/clicore) | Shared toolkit: IO contract, exit-coded errors, control-plane HTTP client, flag and positional parsing, workspace and app resolution, OAuth auth and token layer, OIDC endpoints, result writers, and the binding that reaches Cloud providers through their generated Go clients (it links the framework client runtime). Every domain package depends on it. |
| [`internal/deliverycli`](internal/deliverycli) | `cache`, `cache-provider` (and the remote build-cache client), the `credential-provider` RPC server and its Delivery capability calls, `ci report` (run conclusions and tee'd JSONL test, coverage and build report batches), `ci init/validate/fmt/explain`, `channels follow` |
| [`internal/sourcecli`](internal/sourcecli) | `source connect/status/disconnect` self-service GitHub onboarding |
| [`internal/configcli`](internal/configcli) | `config`, `secrets`, `config publish` |
| [`internal/distributioncli`](internal/distributioncli) | `registries`, `registry-token`, `channels set/status`, the developer-machine read credential of `credential-provider`, `packages`, `db migrations publish`, and the site-content generation, validation, packaging and publishing; the operator CLI's `publish-doc` calls the packaging and publishing |
| [`internal/datacli`](internal/datacli) | `db` (`status`, `list`, `info`, `grant`, `connect`) and the Data side of migration publication |
| [`internal/runtimecli`](internal/runtimecli) | `env`, `deploy` |
| [`internal/identitycli`](internal/identitycli) | `login` (OAuth device flow), `whoami` |
| [`internal/infracli`](internal/infracli) | `infra plan`, read from the workspace projects of the job context |
| [`internal/observabilitycli`](internal/observabilitycli) | `logs` (query and `--follow` SSE live tail), `traces` (`--slow`, `--trace`), `metrics` (`--window`), all with `--output=jsonl` as the agent surface |
| [`internal/cloudcli`](internal/cloudcli) | The aggregator: `RunMain`/`RunCommand` dispatch, the `putnami.extension.json` manifest and the extension binary, and the cross-cutting commands that orchestrate several domains (`login`/`logout`/`setup`/`install`/`status`/`token`) plus workspace-link and CLI-runtime plumbing. |

SSE means server-sent events.

Each domain owns the CLI commands for its bounded context; `RunCommand`
dispatches each verb to its domain handler (for example `deliverycli.Cache`,
`runtimecli.Deploy`). Commands that span domains stay in the aggregator as thin
orchestration. For example, `login` runs `identitycli.Login` for the auth
mechanism, then `distributioncli.WriteRegistryTokenRecipes` to provision
per-registry credentials. A domain package never imports another domain
(`identitycli` knows nothing of registries), keeping auth a generic subdomain.

All packages live in one Go module, `go.putnami.dev/cloud/extension`. The
workspace `go.work` resolves it for normal builds. The module is also compiled
under `GOWORK=off` for its packaged build and by `bin/prepare-runtime`, which
prepares the runtime in a source checkout. Its `go.mod` therefore carries a
filesystem `replace` for each framework module, protocol module and generated
client it uses. Filesystem replaces need no `go.sum` entry.

**Adding or moving a command:**

1. Implement the handler in the owning `internal/<domain>cli` package, with
   the signature `func(params map[string]any, args []string, workspaceRoot
   string, env map[string]string, ioctx clicore.IO) error`. Call `clicore.*`
   for shared concerns.
2. Add its declaration to `putnami.extension.json`. The manifest is the single
   source of truth, and the parser and manifest **drift test** guards that flag
   types stay in sync.
3. Register any value-less flags with `clicore.RegisterBooleanFlags`, in the
   aggregator's init or in the domain package's `flags.go`.
4. Wire the `RunCommand` switch case to the domain handler.
