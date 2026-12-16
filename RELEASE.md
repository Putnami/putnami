# Releasing Putnami

This document states when Putnami releases, what a release may contain, the
checklist a release must pass, how it is published and checked, and how it is
rolled back.

Who approves each step is in [GOVERNANCE.md](GOVERNANCE.md#how-decisions-are-made).
What a release promises users is the
[First Public-Release Contract](README.md#first-public-release-contract). The
support status of each package and protocol is
[`putnami.support.json`](putnami.support.json). The license in force is always
the checked-in [`LICENSE.md`](LICENSE.md), and
[GOVERNANCE.md](GOVERNANCE.md#licensing) says who may change it.

## Cadence

Before v1.0.0, releases are **event-driven, not calendar-driven**. A release is
cut when the [release checklist](#release-checklist) passes and the release owner
approves it, in [two approvals](#two-approvals). The project does not promise a
release every week or every month, and it does not hold a finished fix back to
fill a calendar slot.

Three bounds are commitments rather than intentions:

- A **security fix** for a confirmed vulnerability in the supported core ships as
  a patch release, or as a documented mitigation, on the clock in
  [SECURITY.md](SECURITY.md#patch-policy).
- A **breaking change** to the stable core ships with the migration the user has
  to run, named in the release notes. Pre-1.0 breaking changes are allowed; a
  breaking change a user has to discover is not.
- A **version window does not move in a patch.** Which artifact versions a build
  reads is stated in
  [Compatibility and Migration](tooling/cli/doc/02-compatibility-and-migration.md),
  and every number there is pinned by a test against prior-release bytes.

From v1.0.0, patch and minor releases stay event-driven, and majors have no
cadence either: each [version line](#version-lines-and-their-tags) cuts its own
major when its breaking changes call for one. Whatever a major removes is
marked deprecated in an earlier minor of that line.

## What a release may contain

| Release | May contain | Must not contain |
|---|---|---|
| Patch (`0.y.Z`, before 1.0) | Fixes and features that break nothing, with their tests | A breaking change, or any change to a version window |
| Minor (`0.Y.0`, before 1.0) | Breaking changes to the stable core, with their migrations | A silent breaking change — one without release notes naming the user action |
| Patch (`x.y.Z`, from 1.0) | The fix and its test, cut from the released tag | A new feature, an unrelated dependency bump, or any change to a version window |
| Minor (`x.Y.0`, from 1.0) | Features that break nothing | A breaking change |
| Major (`X.0.0`, from 1.0) | Whatever the version contract of the day allows | — |

Before v1.0.0, a minor release does not promise backward compatibility with
earlier minors, and only a minor may break: a pre-1.0 patch is the one release
users can take without reading anything. npm and Cargo read `^0.3.0` as
`>=0.3.0 <0.4.0`, so a feature shipped in a minor would stop every automatic
upgrade for nothing to migrate; `putnami version` proposes a patch for it.

The table holds for the projects `putnami.support.json` lists as `stable`. A
`preview` or `experimental` project, or one the catalog does not list and no
stable project depends on, promises no compatibility, so its changes, breaking
ones included, ship in a patch; a breaking one still names its migration in the
release notes.

The read window of every artifact format, what migrates and what is refused on
purpose are in
[Compatibility and Migration](tooling/cli/doc/02-compatibility-and-migration.md),
decided in [ADR compatibility-budget](tooling/cli/doc/adr/compatibility-budget.md).

## Release checklist

Every item names the evidence that satisfies it. An item that cannot be
satisfied is either fixed or waived through the
[exception path](GOVERNANCE.md#the-exception-path) — never skipped.

1. **The gate is green on the whole workspace.**
   `putnami lint,test,build,validate --all --enforce-coverage`, the same tasks
   Putnami Cloud's native CI runner executes (see
   [Maintainer CI](CONTRIBUTING.md#maintainer-ci)).
2. **The compatibility budget still matches behavior.** The prior-release gates
   in `protocols/cli`, `protocols/extension` and `tooling/cli/internal/lockfile`
   pass, the version-budget gate in `protocols/support` passes, and
   [Compatibility and Migration](tooling/cli/doc/02-compatibility-and-migration.md)
   states every window this release ships.
3. **The support catalog matches the reviewed decisions.**
   [`putnami.support.json`](putnami.support.json) is strict, canonical, and
   current, and any status change in this release was approved as a
   [promotion or demotion](GOVERNANCE.md#support-status-promotion-and-demotion).
4. **The contributor path works with no Putnami Cloud credentials.** The neutral
   path in [CONTRIBUTING.md](CONTRIBUTING.md#contributor-ci-without-putnami-cloud-credentials)
   is executed by the repository's own tests with every credential removed and
   every remote endpoint refusing requests, and the credential-free gate is
   green on the release commit: a run of
   [`.github/workflows/contributor-ci.yml`](.github/workflows/contributor-ci.yml)
   on demand (`workflow_dispatch`, scope `all`) or its nightly run on that
   commit. Pull requests do not run that gate, so this run is the one that
   proves a fresh clone without an account works for this release.
5. **The public-cut gate is green,** and neither of its registers grew.
6. **Release notes exist,** naming every breaking change, its migration, the
   security fixes that are now public, and any exception this release carries.
   [CHANGELOG.md](CHANGELOG.md) is updated in the same change, and the tagging
   change sets the date of its release heading.
7. **A rollback plan is named before the release,** not after: the version users
   pin to if this one is bad, and who is on the hook to say so.
8. **The CLI provenance record is complete,** as [Provenance](#provenance)
   lists it. Current archives are unsigned and are not claimed to be
   byte-for-byte reproducible; the record says so instead of upgrading the
   checksum into a signature or reproducibility claim.
9. **The install tests pass on the candidate's own channel.** Point a
   pre-release channel at the candidate's release set, as
   [Two approvals](#two-approvals) says, and dispatch
   [the release smoke](#the-release-smoke) for that channel and the full source
   commit of the candidate. The candidate is promoted only with its six results
   passing: a failed or missing job blocks promotion and is escalated to the
   release owner. The release notes copy the six results with the URL of the
   run.
10. **The release owner approves,** in [two approvals](#two-approvals), and
   both approvals are recorded with the completed checklist.

## Two approvals

The release owner approves a release twice. Each approval covers a run of
steps that needs no further decision; between them, the release owner reads
what the first produced.

1. **Prepare and publish.** `main` is frozen and the release pull request
   opens, its notes written as
   [Version lines and their tags](#version-lines-and-their-tags) says. While
   its CI runs, the release owner runs `putnami publish --all --dry-run` on
   its branch. The pull request merges; the release owner tags each line on
   its squash commit, publishes, and pushes the tags, in the order
   [A tag publishes its line as a cohort](#a-tag-publishes-its-line-as-a-cohort)
   gives. The release owner then points a pre-release channel at the release
   set the publish wrote, with
   `putnami cloud channels set <candidate> --from rs_<id>`, where `rs_<id>` is
   the `data.releaseSet.ref.id` the publish printed, and runs the install tests
   of [item 9](#release-checklist) on `<candidate>`, a name the dispatch accepts
   (`^[a-z][a-z0-9-]{0,63}$`, such as `rc-0-6-0`): the dispatch refuses a
   channel name with a `.`, so it cannot name the tag's immutable channel, and
   the set it tests is the set the promotion moves `latest` to. Name the set by
   its id, never by the tag channel: a move from the tag channel is a
   promotion, which copies the npm packages to npmjs.org before the install
   tests and leaves a `<candidate>` dist-tag there
   ([The npm packages reach npmjs.org](#the-npm-packages-reach-npmjsorg)).
2. **Promote.** The release owner moves the channels as
   [Promotion is a channel move](#promotion-is-a-channel-move) says and runs
   the steps that follow it.

A release stops between the approvals, with nothing promoted, when the release
pull request's CI fails, a pull request other than the release pull request
merges to `main`, the dry run fails or leaves out a line, the publish fails
again after its rerun, an install test fails or is missing, or any other item
from 1 to 9 of the [checklist](#release-checklist) is neither satisfied nor
waived.

A publish that fails before it writes its release set does not stop the
release, and the version is not skipped. A version is published when its
release set exists, and a failed publish wrote none. The release owner fixes
the cause, such as a tool that was not running on their machine, and runs the
publish again at the same version, from the same tags. The release stops only
when that rerun fails too.

### `main` is frozen between the approvals

`main` is frozen from the moment the release owner gives approval 1 until the
last promotion step of approval 2 is done, or until the release stops. No pull
request merges to `main` in that window except the release pull request
itself, so the commit that is tagged, published and tested is the commit that
is promoted. The release owner announces the freeze in the description of
the release pull request, which opens first, and maintainers merge nothing
from then until the release owner announces its end in that pull request. This
repository turns auto-merge on for ready pull requests, and an unattended
build can turn it on again during the window. At approval 1, the release owner
records the head of `main`, turns auto-merge off on every open pull request,
and checks with `putnami cloud ci queue list` that no other pull request waits
in the merge queue. The release owner repeats that sweep before the release
pull request merges, and checks that `main` is still the recorded commit;
then before the tags are created and before promotion, and checks that `main`
is the release squash commit and that its parent is the recorded commit
(`git fetch origin main`, then `git rev-parse origin/main origin/main^`).

If a pull request merges anyway, the release stops before promotion: the
release owner does not promote and records the stop with the checklist. Tags
that never left the release owner's clone and were never published are
deleted. After a successful publish, the release owner still pushes its tags,
so every published version keeps its tag, and promotes nothing. The release
starts again at approval 1 from the new head of `main`; a version whose
release set exists was published and is never reused, so a restart after a
successful publish takes the next version.

## Version lines and their tags

A version is derived from git, per **version line**: a scope whose
`putnami.json` declares a `line` block with the pattern of its tags. How a
version is computed is in
[Version lines](tooling/doc/01-workspace.md#version-lines) and the
[`cli/version-from-git`](tooling/cli/specs/version-from-git.json) spec. The
`LINE` column of `putnami scopes list` names the tag of each line: the
`typescript` line tags `ts/v{version}`, the others `<scope>/v{version}`.

`putnami version get` prints what every line is at, and
`putnami version tag --scope <line> --dry-run` prints the proposal and its
changelog without writing anything. These commands come with `@putnami/dev`
and need an interactive launch: a terminal or a CI step, not a hosted run.
`version tag --yes` would create a release commit and `--push` would push it;
a release of this repository uses neither, because `main` refuses a direct
push.

A release of several lines goes through one pull request. `version notes`
writes the changelog of each line in one commit, with no tag and no push:

```sh
git switch -c chore/release-0.6.0
putnami version notes go@0.6.0 tooling@0.6.0 --dry-run
putnami version notes go@0.6.0 tooling@0.6.0 --yes
```

It then names the other files the last release modified: the root
`CHANGELOG.md`, whose release heading takes its date, and the release series in
`tooling/cli/internal/cli/testdata/release-plan.json` and in
`tooling/cli/doc/reports/release-rehearsal.md`. Update them on the same branch.
Each line's section heading carries the day the notes were written, so write
them on the day of the release, or correct the date on the branch. The notes
list the commits the branch holds: when `main` moves before the merge, drop the
notes commit, rebase, and run `version notes` again. Once approval 1 is given,
`main` is [frozen](#main-is-frozen-between-the-approvals) and moves only by
this merge.

After the merge, the release owner checks out the merge commit with a clean
tree and creates the signed tag of each line there by hand. `version tag` would
write each section a second time:

```sh
for tag in go/v0.6.0 tooling/v0.6.0; do
  git tag -s "$tag" -m "Putnami 0.6.0 (${tag%/v*} 0.6.0)"
done
```

A shallow clone is refused: run `git fetch --unshallow --tags` first. Push
tags by name, never with `git push --tags`, which also pushes every other tag
of the local clone.

Every line released at that time was seeded at 0.2.0, the first public
release, with a signed tag on the public root commit. A line that joins later
takes its first tag with the next release, by hand like every other line.

## Publication

Every push to `main` publishes the `canary` release-set channel, served by
`@putnami/cloud`, through the rule in `putnami.ci.json`
(`putnami publish --impacted --channel canary`).
`putnami publish --all --channel canary` is the manual full-republication
lever. How an impacted publish chooses its members is in
[Publish impacted libraries](sites/putnami.dev/doc/03-how-to/15-publish-impacted-libraries.md).

### A tag publishes its line as a cohort

The release owner publishes on the tagged commit first, then pushes the tags. Do
not rely on a pushed tag to publish. A release runs in this order:

1. Merge the release pull request into `main`. It carries the
   `<line>/CHANGELOG.md` of each line, as `putnami version notes` writes it,
   and the dated heading of [CHANGELOG.md](CHANGELOG.md).
2. Check out its squash commit with a clean tree, and create the tag of each
   line there by hand, with the loop of
   [Version lines and their tags](#version-lines-and-their-tags). The tags stay
   local for now.
3. Publish on that commit, with no selection flag and no channel. A dirty tree
   is refused. `--scope` names the line whose tag names the channel; it is
   required when the commit carries the tags of several lines:

   ```sh
   putnami publish --scope tooling
   ```

4. When the publish succeeds, push each tag of the release by name:

   ```sh
   git push origin tooling/v0.5.0 ts/v0.5.0   # name every other tag here too
   ```

The publish republishes every member of the line at the tag's version and
creates an **immutable** channel named after the tag in the portable encoding:
`tooling/v0.5.0` becomes `tooling-v0.5.0`. The set also carries every member of
the other lines, each at its own line's version, and the channel refuses every
later move ([`cli/channels`](tooling/cli/specs/channels.json)). The publish of
step 3, which names the line, is the release; a pushed tag is not.

### The npm packages reach npmjs.org

Nobody copies the `@putnami/*` npm packages to npmjs.org by hand. The
release-set provider copies them at the promotion to `latest`, with the
npmjs.org credential it holds
([ADR the-npm-packages-reach-npmjs-at-the-promotion](tooling/cli/doc/adr/the-npm-packages-reach-npmjs-at-the-promotion.md)).
The release owner needs no npmjs.org token to release.

The workspace registers npmjs.org as a **promotion target**. When a person
runs `putnami cloud channels set <channel> --from tooling-v<version>`, the
provider:

1. copies every public npm member of the set to npmjs.org, the same bytes at
   the same version, and reads each copy back against the SHA-256 of its
   artifact;
2. moves the `<channel>` dist-tag of each package on npmjs.org to that
   version, after its copy is verified.

The promotion runs this command for `latest` and for `stable`, so npmjs.org
receives only a version that passed the install tests of checklist item 9.
Nothing else copies to npmjs.org: `putnami.ci.json` declares no npm mirror, and
a `channel set` from `canary` or `main`, by release id, or by a CI or workspace
token copies nothing. That is why the candidate channel of approval 1 moves by
release id: from the tag channel, any mutable channel is a promotion, the
candidate included.

Before the first release that relies on it, a workspace administrator
registers the target and its credential once, from a checkout linked to the
workspace: an npmjs.org token that can publish the `@putnami` scope, read from
standard input. The trigger is fixed when the target is added; a target added
without `--trigger promotion` is a release target, which the promotion ignores.
Two live targets cannot share a destination, so `mirrors add` answers
`409 Conflict` while the release target `npmjs` is live: remove it first.

```sh
putnami cloud packages mirrors remove npmjs          # the release target, when mirrors list shows it
putnami cloud packages mirrors add --ecosystem npm --id npmjs-promotion --destination https://registry.npmjs.org --trigger promotion --credential-expires-at <YYYY-MM-DD> < token.txt
putnami cloud packages mirrors list                  # shows npmjs-promotion with trigger=promotion
putnami cloud packages mirrors rotate-credential npmjs-promotion --credential-expires-at <YYYY-MM-DD> < token.txt
```

State the token's expiry with `--credential-expires-at`; the provider warns
14 days before it lapses. A rotation without it clears the stored expiry.

The copy and the dist-tag move run after the `channel set` answers. After the
promotion, check one package: its `latest` and `stable` dist-tags on npmjs.org
name the version, and the tarball npmjs.org serves has the SHA-256 of the one
the Putnami registry serves.

```sh
set -o pipefail
v=0.6.0   # the version just promoted
pkg=@putnami%2futils
curl -fsSL "https://registry.npmjs.org/$pkg" | jq -er '."dist-tags" | .latest, .stable'   # prints $v twice
curl -fsSL "$(curl -fsSL "https://registry.npmjs.org/$pkg" | jq -er ".versions[\"$v\"].dist.tarball")" | sha256sum
token=$(putnami cloud token npm)
curl -fsSL -H "Authorization: Bearer $token" \
  "$(curl -fsSL -H "Authorization: Bearer $token" "https://npm.putnami.dev/$pkg" | jq -er ".versions[\"$v\"].dist.tarball")" | sha256sum
```

Each `sha256sum` line must print a digest: an error, or the digest of empty
input (`e3b0c442…`), means a half of the check read nothing. npmjs.org can
answer 404 for a new tarball for a few minutes after the version appears, so
run a failed check again after 5 minutes. A version still missing on
npmjs.org, one with another digest, or a `latest` or `stable` dist-tag that
names another version is escalated to the release owner; neither the copy nor
the dist-tag is redone by hand with a local token.

### Promotion is a channel move

`latest` is declared `protected` in `putnami.ci.json`: no publish advances it.
Promotion moves two channels to the tag's immutable channel: `latest`, then
`stable`. Each move is one provider call by a person, with no publisher, no
build and no checkout. `putnami upgrade`, `putnami init` and the observe action
read `stable` as `latest`, so the `stable` channel of each registry names the
same version as `latest`.

First, check that npmjs.org is a promotion target. If `mirrors list` prints no
`trigger=promotion` line, stop and run the one-time setup of
[The npm packages reach npmjs.org](#the-npm-packages-reach-npmjsorg) first.

```sh
putnami cloud packages mirrors list | grep -F 'trigger=promotion'   # prints the npmjs-promotion target
putnami cloud channels set latest --from tooling-v0.5.0   # promote the tag's immutable channel
putnami cloud channels set stable --from tooling-v0.5.0
putnami cloud channels status latest --wait 5m       # desired versus observed per registry
putnami cloud channels status stable --wait 5m
```

Then run the check of
[The npm packages reach npmjs.org](#the-npm-packages-reach-npmjsorg).

After the promotion, the release owner creates the GitHub Release on the
`tooling` tag, marked latest. Its title is `Putnami <version>`, its body the
version's section of [CHANGELOG.md](CHANGELOG.md), and its assets are the CLI
binaries the tag's immutable channel serves, one per supported target, with
their `SHA256SUMS`. Each binary is fetched as the installer fetches it, and its
digest must equal the `X-Integrity` header the registry returns:

```sh
v=0.6.0
for target in darwin/arm64:darwin-arm64 darwin/amd64:darwin-x64 linux/arm64:linux-arm64 linux/amd64:linux-x64; do
  platform=${target%%:*}
  curl -fsSL -D "headers-${target#*:}" -o "putnami-${target#*:}" \
    "https://put.putnami.dev/putnami/cli/download?channel=tooling-v${v}&os=${platform%/*}&arch=${platform#*/}"
done
grep -i '^x-integrity' headers-*                     # compare with the next line
shasum -a 256 putnami-* | tee SHA256SUMS
gh release create "tooling/v${v}" --verify-tag --latest --title "Putnami ${v}" \
  --notes-file notes.md putnami-* SHA256SUMS
```

Rolling back is the same two `channel set` commands pointed at the previous
immutable channel or at an exact `rs_<64 hex>` id. It never rewrites an
artifact or an existing release set. Only the commands pointed at the previous
immutable channel move the npm `latest` and `stable` dist-tags on npmjs.org
back: one pointed at an `rs_` id moves no npm dist-tag.

## The release smoke

Two scripts run the public golden path against a published channel:

- [`smoke-check-release.sh <channel>`](tooling/cli/scripts/smoke-check-release.sh)
  fetches the public installer (`install.sh`), requires it to verify the
  download and to escalate nothing, runs the exact TypeScript `init` and
  `serve` path, checks the generated locks and configuration, and requires
  typed readiness, a real HTTP response and a graceful shutdown. It hands
  `<channel>` to `init` as `PUTNAMI_CHANNEL`, so the extensions, the template
  and the starter's dependencies come from the candidate's release set, not
  from `latest`; `<channel>` is a channel name, never an exact version.
- [`smoke-first-use.sh <channel>`](tooling/cli/scripts/smoke-first-use.sh)
  pastes the first block of the
  [getting-started page](sites/putnami.dev/doc/01-getting-started/index.md)
  into an image that holds Bash, `curl`, `tar` and a SHA-256 tool and nothing
  else, then runs `putnami lint,test,build` and the Go path.

The header of each script lists its legs and its variables. No workflow of
this repository runs them: they run in the `release-smoke` workflow of the
public repository [Putnami/release-smoke](https://github.com/Putnami/release-smoke),
which holds no secret, whose token has `contents: read` only, and which pins
its actions by commit SHA. Before promotion, the release owner dispatches it
for the candidate channel and the candidate's full source commit:

```sh
gh workflow run release-smoke.yml -R Putnami/release-smoke -f channel=<candidate-channel> -f ref=<candidate-commit>
gh run list -R Putnami/release-smoke --event workflow_dispatch --limit 1
```

The run resolves the ref to one commit; every job checks out this repository at
that commit, so it runs the scripts of the candidate, and installs the Bun
version that commit's root `package.json` pins in `packageManager`. One run
has six jobs:

| Job | Runner | Runs |
|---|---|---|
| `release-smoke-darwin-amd64` | `macos-15-intel` | `smoke-check-release.sh <candidate-channel>` |
| `release-smoke-darwin-arm64` | `macos-15` | `smoke-check-release.sh <candidate-channel>` |
| `release-smoke-linux-amd64` | `ubuntu-24.04` | `smoke-check-release.sh <candidate-channel>` |
| `release-smoke-linux-arm64` | `ubuntu-24.04-arm` | `smoke-check-release.sh <candidate-channel>` |
| `first-use-linux-amd64` | a `linux/amd64` runner with Docker | `smoke-first-use.sh <candidate-channel>` |
| `first-use-linux-arm64` | a `linux/arm64` runner with Docker | `smoke-first-use.sh <candidate-channel>` |

Its `results` job lists one result per job, `pass`, `fail` or `missing`, with
the channel, the ref, the resolved commit and the run URL, and fails unless
every job passed. A failed release smoke job keeps `SMOKE_DIAGNOSTICS_DIR` as a
run artifact, and a failed first-use job its whole output, for 90 days.
`macos-15-intel` is GitHub's last Intel macOS image and has an announced end of
life; once it is retired, the `darwin/amd64` result is `missing` until the
release owner names another actual runner.

The workflow also runs nightly at 03:17 UTC: the four release smoke jobs
against `latest`, with the default installer URL and the scripts of `main`, so a
nightly run lists four results. GitHub turns a schedule off in a repository
without activity for 60 days and notifies only the account that last changed
it, so before each release the release owner checks that the newest nightly run
is recent and green, re-enables a schedule GitHub turned off, and escalates a
failure before the release:

```sh
gh run list -R Putnami/release-smoke --event schedule --limit 1
gh workflow enable release-smoke.yml -R Putnami/release-smoke
```

The workflow sets no `SMOKE_RUN_COMMAND`, so the leg that runs a command
through the installer's run form stays off until the release owner names a
command that reads no input and runs without a workspace.

While Windows support is suspended, no `windows/amd64` job runs: the release
builds no Windows archive. `smoke-check-release.ps1` stays in the tree for when
support is put back
([`windows-support-is-suspended`](tooling/cli/decisions/windows-support-is-suspended.json)).

If the workflow is unavailable, the release owner runs the same six candidate
jobs by hand before promotion, on four Unix runners and two Linux runners with
Docker, and the four-target `latest` run nightly until it is restored. One host
is not a substitute for the matrix:

```sh
tooling/cli/scripts/smoke-check-release.sh <candidate-channel>   # each of the four Unix targets
tooling/cli/scripts/smoke-first-use.sh <candidate-channel>       # linux/amd64 and linux/arm64, with Docker
tooling/cli/scripts/smoke-check-release.sh                       # public latest, nightly
```

The smoke checks the digest the registry advertises, not a signature: release
artifacts are unsigned ([Provenance](#provenance)). The first-use smoke does
not repeat the trust checks of the release smoke.

## Provenance

The release owner stops promotion when a record or a digest below is missing;
an exception may not turn an unidentified artifact into a release.

The only digest algorithm accepted for release artifacts is **SHA-256**. Its
canonical form is 64 lowercase hexadecimal characters. The authoritative digest
source for a registry install is the successful HTTPS download response that
carried the artifact bytes: `X-Integrity` takes precedence, otherwise the
`sha-256` member of an RFC 9530 `Digest` header. An explicit `--download-url`
uses the operator-supplied `--sha256` instead and refuses a conflicting
advertised digest. The installer installs only when its own SHA-256 of the
bytes matches; anything else is a refusal unless the user sets
`PUTNAMI_UNSAFE_INSTALL=1`, which the release smoke never does
([ADR install-trust-and-release-smoke](tooling/cli/doc/adr/install-trust-and-release-smoke.md)).

The release record must identify the builder before a candidate is promoted.
It records:

- the full source commit and confirmation that the build tree was clean;
- the release version and candidate channel;
- the exact Putnami CLI version that ran the package and publish plan;
- the builder: the run that executed the package and publish plan and its
  actor, or the named release owner for a manual run, never the
  `release-smoke` run, which builds nothing;
- every target's operating system, architecture, resolved version and
  authoritative SHA-256; and
- the six results of the candidate's release smoke run, with the channel, the
  ref, the commit that run resolved and its URL, and the release owner's
  approval.

A retry is a new builder run with a new record. Promotion uses the bytes and
digests of the approved run and never rebuilds them under the same version.

Current Putnami release artifacts are unsigned. No signature, certificate or
transparency-log entry is produced, and neither the installer nor
`putnami upgrade` claims to verify one: the SHA-256 comparison proves that the
download matches what the authenticated registry advertised, and it is never
described as a signature. The installer's command map,
`https://putnami.dev/install-commands.txt`, is unsigned and carries no digest
either: it is trusted as far as the installer served beside it, and it only
names extensions, which the CLI installs with the same SHA-256 check. Claiming
signed provenance first requires the signer identity, the trust root, the
formats, expiry and revocation, and a fail-closed verification path in both
install clients and the release smoke.

CLI archives are not currently promised to be byte-for-byte reproducible. The
packager uses the host `tar` and gzip and keeps staging metadata that can vary
between builder runs, so a second build is diagnostic only and its digest never
replaces the recorded one. Claiming reproducibility first requires
deterministic archive metadata and a test that independent clean builders
produce identical bytes.

Promotion repoints channels at the approved immutable version; it rebuilds
nothing. A candidate does not promote when a target is missing, its registry
digest differs from the record, its bytes differ from that digest, its
embedded version differs from the resolved version, or a smoke result is absent
or failing. Never replace bytes at an existing immutable version. A digest
mismatch or a provenance gap is an incident, never a reason to recompute a
digest for the bytes being served.

## Release rehearsal

Before any release step runs, one repeatable rehearsal answers a single
question over the current tree: could this tree become the intended public
release? It is read-only: it never builds, publishes, tags, pushes, rewrites
history, or changes repository visibility. Run it through its project's gate:

```sh
./putnamiw lint,test,build --projects @putnami/repository-checks --enforce-coverage
```

It checks ten evidence items — version and artifact manifest, checksums and
provenance, support report, migration report, scrub result, golden-path result,
governance checklist, label/scope bootstrap plan, publish order, and rollback
plan — and records an explicit GO or NO-GO. The
[`cli/release-rehearsal`](tooling/repository-checks/specs/release-rehearsal.json)
spec states what each check holds.

- The declared inputs, publish order, rollback points and fresh-root metadata
  live in
  [`release-plan.json`](tooling/cli/internal/cli/testdata/release-plan.json).
  It is reviewed data: the decoder refuses an unknown field, so it cannot add
  an executable step.
- The recorded verdict lives in
  [`tooling/cli/doc/reports/release-rehearsal.md`](tooling/cli/doc/reports/release-rehearsal.md),
  between the `rehearsal:generated` markers.

**NO-GO is a valid result.** The rehearsal never fails because a release input
is missing: a blocked check names the missing input and its owner. It fails
when the recorded verdict stops matching the tree. It then prints the computed
block: replace the generated block of the report with it in the same change.
Never hand-edit a verdict.

The candidate cut is the tracked tree plus every untracked file Git does not
ignore, so an uncommitted file at a path the plan names already moves the
verdict. When an input moves, update its target in the plan; give a new
publishable artifact a step in `publishOrder` or a reason under `excluded`; and
when the builder's platform matrix changes, update `release.targets`.

## Rollback

**Releases are immutable.** A published version is never rewritten in place: a
bad release is superseded by a new patch release, and the bad version is called
out in the superseding release's notes.

| Question | Answer |
|---|---|
| Who decides to roll back | The release owner |
| Who can stop a release in progress | Any maintainer, without approval — stopping restores the state the project was already in |
| What "rollback" means | Point `latest` and `stable` back at the last good tag channel ([Promotion is a channel move](#promotion-is-a-channel-move)), ship a superseding patch, and tell users the version to pin until they take it; a bad npm version copied to npmjs.org is also deprecated there |
| How a user rolls back | `putnami pin <previous-version>` in the workspace, or `putnami upgrade --global --version <previous-version>` for the machine-wide CLI ([Upgrade Putnami](sites/putnami.dev/doc/03-how-to/10-upgrade-putnami.md#pin-the-cli-for-a-workspace)) |
| What is never a rollback lever | An environment variable that re-enables an old wire format. The rollback is a version pin ([ADR cli-vnext-contracts](tooling/cli/doc/adr/cli-vnext-contracts.md) §4) |

A pin is fail-closed: it records a SHA-256 per platform and refuses to run a
binary that does not match, so rolling back is an explicit, verifiable act
rather than a hope about which build is installed.

## Security releases

A security release follows this checklist with two differences: the fix may be
developed privately until it ships, and its release notes are written to be
readable by someone deciding whether they are affected. The triage clock, the
severity bands, and the patch policy live in
[SECURITY.md](SECURITY.md#patch-policy).

## The public root

The history of this repository starts at a signed root commit that carries the
0.2.0 tags. The public-root switch that produced it ran once, before the first
public release. It is not a release step, and no automated step performs it:
the release owner renamed the private repository to the archive name, pushed
one signed root commit of the released tree to a new private repository,
published from that root, and made the new repository public last. The archive
keeps the full private history and is never published. The release plan still
records the switch as an excluded final step, and the
[release rehearsal](#release-rehearsal) stops before it.
