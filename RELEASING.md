# Releasing Putnami

This document states when Putnami releases, what a release may contain, the
checklist a release must pass, and who can roll one back.

Who approves each step is in [GOVERNANCE.md](GOVERNANCE.md#how-decisions-are-made).
What the release promises to users is in the
[First Public-Release Contract](README.md#first-public-release-contract). The
release *plan* it executes — candidate platforms, the read-only rehearsal, and
the intended license transition — is [RELEASE.md](RELEASE.md).

## Cadence

Before v1.0.0, releases are **event-driven, not calendar-driven**. A release is
cut when the [release checklist](#release-checklist) passes and the release owner
approves it, in [two approvals](#two-approvals). The project does not promise a release every week or every month,
and it does not hold a finished fix back to fill a calendar slot.

Three bounds are commitments rather than intentions:

- A **security fix** for a confirmed vulnerability in the supported core ships as
  a patch release, or as a documented mitigation, on the clock in
  [SECURITY.md](SECURITY.md#patch-policy).
- A **breaking change** to the stable core ships with the migration the user has
  to run, named in the release notes. Pre-1.0 breaking changes are allowed; a
  breaking change a user has to discover is not.
- A **version window does not move in a patch.** Which artifact versions a build
  reads is stated in
  [Compatibility and Migration](tooling/cli/doc/21-compatibility-and-migration.md),
  and every number there is pinned by a test against prior-release bytes.

From v1.0.0, patch and minor releases stay event-driven: each is cut when it is
needed and the checklist passes. Majors have no cadence either. Each
[version line](#version-lines-and-their-tags) cuts its own major when its
breaking changes call for one; the project does not align majors across lines or
promise a rhythm for them. One rule holds on every line: whatever a major
removes is marked deprecated in an earlier minor of that line. Treating the
absence of a calendar as an oversight would be reading a promise the project has
not made.

## What a release may contain

| Release | May contain | Must not contain |
|---|---|---|
| Patch (`0.y.Z`, before 1.0) | Fixes and features that break nothing, with their tests | A breaking change, or any change to a version window |
| Minor (`0.Y.0`, before 1.0) | Breaking changes to the stable core, with their migrations | A silent breaking change — one without release notes naming the user action |
| Patch (`x.y.Z`, from 1.0) | The fix and its test, cut from the released tag | A new feature, an unrelated dependency bump, or any change to a version window |
| Minor (`x.Y.0`, from 1.0) | Features that break nothing | A breaking change |
| Major (`X.0.0`, from 1.0) | Whatever the version contract of the day allows | — |

Pre-1.0, minor releases do not promise backward compatibility with earlier
minors. That is the published contract, not an accident, and it is the reason
only a minor may break: a pre-1.0 patch is the one release users can take
without reading anything. npm and Cargo read `^0.3.0` as `>=0.3.0 <0.4.0`, so a
feature shipped in a minor would stop every automatic upgrade for nothing to
migrate; `putnami version` proposes a patch for it.

The table holds for the projects `putnami.support.json` lists as `stable`. A
`preview` or `experimental` project, or one the catalog does not list and no
stable project depends on, promises no compatibility, so its changes, breaking ones included, ship in a patch; a
breaking one still names its migration in the release notes.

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
   [Compatibility and Migration](tooling/cli/doc/21-compatibility-and-migration.md)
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
8. **The CLI provenance record is complete.** It follows the
   [release provenance policy](tooling/cli/doc/release-provenance.md): full
   source commit and clean-tree state, exact Putnami version, the builder actor
   or the identity of the run that packaged and published (never the smoke
   run), every target's authoritative SHA-256, all six smoke results of item 9
   with the URL of the run that produced them, and the release owner's
   approval. Current archives are unsigned and
   are not claimed to be byte-for-byte reproducible; the record must say so
   instead of upgrading the checksum into a signature or reproducibility claim.
9. **The public golden path works against the candidate's own channel.** Point
   a pre-release channel at the candidate's release set, as
   [Two approvals](#two-approvals) says. The external release execution
   plane is the secret-free `release-smoke` workflow of the public repository
   [Putnami/release-smoke](https://github.com/Putnami/release-smoke): the
   release owner dispatches it with `channel=<channel>` and `ref=<full source
   commit of the candidate>`; it resolves the ref to one commit, every job
   checks out this repository at that commit for the scripts and installs the
   Bun version that commit's root `package.json` pins in `packageManager`. One
   run executes `tooling/cli/scripts/smoke-check-release.sh <channel>` on
   actual `darwin/amd64` (`macos-15-intel`), `darwin/arm64` (`macos-15`),
   `linux/amd64` (`ubuntu-24.04`), and `linux/arm64` (`ubuntu-24.04-arm`)
   runners before promotion, retaining `SMOKE_DIAGNOSTICS_DIR` on failure.
   `macos-15-intel` is GitHub's last Intel macOS image and has an announced
   end of life; once it is retired, the `darwin/amd64` result is `missing`
   until the release owner names another actual runner. The workflow sets no
   `SMOKE_RUN_COMMAND`: the `run` leg stays off until the release owner names
   the command. While
   Windows support is suspended, no `windows/amd64` smoke runs: the release
   builds no Windows archive, and Windows returns to these tests under its own
   issue. Each fetches the public installer
   (`install.sh`), executes the exact TypeScript
   init/serve path, verifies generated locks/config state, and requires
   typed readiness, a real HTTP response, and graceful shutdown. Each hands
   `<channel>` to `init` as `PUTNAMI_CHANNEL`, so the extensions, the template
   and the starter's dependencies come from the candidate's release set, not
   from `latest`; `<channel>` is a channel name, never an exact version. The
   plane also runs `tooling/cli/scripts/smoke-first-use.sh <channel>` on
   `linux/amd64` and `linux/arm64` runners with Docker: it pastes the
   documented block into an image that holds Bash, `curl`, `tar` and a SHA-256
   tool and nothing else, then runs `putnami lint,test,build` and the Go path.
   Those are six jobs; the run's `results` job lists the six results, one per
   job, with the channel, the ref and the resolved commit, and the release notes copy them with the run URL
   (`gh run list -R Putnami/release-smoke --event workflow_dispatch` finds
   it). The candidate is promoted only with the six results passing: a failed
   or missing job blocks promotion and is escalated to the release owner. If the workflow is unavailable, the release owner runs the
   same six candidate jobs manually: four Unix runners and two Linux runners
   with Docker; one host is not a substitute. The workflow also runs `latest`
   nightly through the default public installer URL on the four Unix runners,
   with the scripts of `main`; a nightly run lists four results.
   GitHub notifies only the account that last changed its schedule and turns a
   schedule off in a repository without activity for 60 days, so before each
   release the owner checks that the newest nightly run is recent and green
   (`gh run list -R Putnami/release-smoke --event schedule --limit 1`),
   re-enables a schedule GitHub turned off
   (`gh workflow enable release-smoke.yml -R Putnami/release-smoke`), and
   escalates a failure
   before the release. While the workflow is unavailable, the release owner
   runs the same four-target Unix `latest` smoke nightly. This post-publication schedule
   remains outside maintainer CI: no workflow of this repository runs the
   release smoke — see
   [Installing the CLI](tooling/cli/doc/22-installing-the-cli.md#the-release-smoke).
10. **The release owner approves,** in [two approvals](#two-approvals), and
   both approvals are recorded with the completed checklist.

The public-root switch is not on this checklist. It is a separate, explicitly
approved human operation, and no automated step performs it. The release owner
renames the private repository to the archive name, pushes one signed root
commit of the released tree to a new private repository, publishes from that
root, and makes the new repository public last. The archive keeps the full
private history and is never published.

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
merges to `main`, the dry run fails or leaves out a line, the publish fails,
an install test fails or is missing, or any other item from 1 to 9 of the
[checklist](#release-checklist) is neither satisfied nor waived.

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
starts again at approval 1 from the new head of `main`; a version that was
already published is never reused, so a restart after the publish takes the
next version.

## Version lines and their tags

A version is derived from git, per **version line** — a scope whose
`putnami.json` declares a `line` block with the pattern of its tags
(`protocols/workspace` ADR lines-are-scopes-registries-by-ecosystem). This repository has sixteen:
`typescript` (`ts/v{version}`), `go` (`go/v{version}`), `tooling`,
`protocols`, `python`, `sites`, `cloud`, `intelligence`, `integrations`,
`rust`, `java`, `swift`, `dart`, `dotnet`, `ruby` and `php` (each
`<scope>/v{version}`).

```sh
putnami version get                        # what every line is at, right now
putnami version tag --scope tooling --dry-run   # print the proposal, write nothing
putnami version tag protocols/v0.5.0 --scope protocols --dry-run   # name the tag
```

`putnami version get`, `putnami version notes` and `putnami version tag` are
commands of `@putnami/dev`, which every language extension depends on. They read the
versions the core computes, and need an interactive launch: a terminal or a
CI step, not a hosted run.

A commit carrying its line's tag has the tag's version, with no suffix. Any
other commit takes the line's last tag advanced by the conventional commits
that touch the line — breaking is a minor before 1.0, `feat`, `fix` and `perf`
a patch, anything else nothing, and a commit that touches no `stable` project a
patch at most — floored at a patch, plus the ordered
suffix `<yyyymmddHHMMSS>-<sha>`. `version tag --dry-run` prints the changelog
of a line from those same commits.

With `--yes`, `version tag` writes that changelog to `<line>/CHANGELOG.md`,
creates the release commit that carries it, then the annotated tag on that
commit, and `--push` pushes `HEAD` and the tag. A release of this repository
uses neither flag: `main` refuses a direct push, so the release commit reaches
it through a pull request. The order is in
[A tag publishes its line as a cohort](#a-tag-publishes-its-line-as-a-cohort).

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

Name each line by its tag, from the `LINE` column of `putnami scopes list`:
the `typescript` line tags `ts/v{version}`.

Then publish that commit and push the tags as
[A tag publishes its line as a cohort](#a-tag-publishes-its-line-as-a-cohort)
says.

A shallow clone is refused: its history and tags are a fraction of the
repository, so every version computed from it would be a plausible number
derived from an arbitrary cut of the past. Run
`git fetch --unshallow --tags` first.

### Seeding the lines (once, on the public root commit)

The public root has no tags, so every line computes `0.0.0-<suffix>` until it
carries its first tag. `putnami version tag` would propose `<line>/v0.0.1` and
add a release commit, so the release owner seeds the six lines by hand, with
signed tags on the root commit:

```sh
ROOT=$(git rev-parse main)
for tag in ts/v0.2.0 go/v0.2.0 tooling/v0.2.0 protocols/v0.2.0 python/v0.2.0 sites/v0.2.0; do
  git tag -s "$tag" -m 'Putnami 0.2.0' "$ROOT"
done
putnami version get                        # every line reads 0.2.0
```

After the tagged publish succeeds, push the six tags by name. Never run
`git push --tags`: it also pushes every other tag of the local clone.

```sh
git push origin ts/v0.2.0 go/v0.2.0 tooling/v0.2.0 protocols/v0.2.0 python/v0.2.0 sites/v0.2.0
```

`cloud`, `intelligence`, `integrations` and the seven stack lines (`rust`,
`java`, `swift`, `dart`, `dotnet`, `ruby`, `php`) joined later. A line that
joins takes its first tag with the next release, by hand like every other line.

## Publication

`canary` is a release-set channel served by `@putnami/cloud`. Every push to `main`
publishes it, and the rule that says so lives in `putnami.ci.json`:

```sh
putnami publish --impacted --channel canary   # the default on main
putnami publish --all --channel canary        # manual full-republication lever
```

`--impacted` resolves the channel head once and republishes exactly the members
whose **selection fingerprint** — the execution key of the member's package task
minus the embedded version — differs from the head's record, plus their
dependents; every unchanged member inherits its head record. `--all` republishes
every member. Both release the new snapshot with one compare-and-swap from the
resolved head; an empty channel resolves to a null head and needs no special
mode.

`--channel a,b` advances several channels to the same snapshot in one
transaction: impact is measured against the first, and a conflict on any one of
them writes nothing on any of them.

### A tag publishes its line as a cohort

The release owner publishes on the tagged commit first, then pushes the tags. Do
not rely on a pushed tag to publish. A release runs in this order:

1. Merge the release pull request into `main`. It carries the
   `<line>/CHANGELOG.md` of each line, as `putnami version notes` writes it,
   and the dated heading of [CHANGELOG.md](CHANGELOG.md):
   [Version lines and their tags](#version-lines-and-their-tags) gives its
   steps.
2. Check out its squash commit with a clean tree, and create the tag of each
   line there by hand, with the loop that section gives. The tags stay local
   for now:

   ```sh
   git tag -s tooling/v0.5.0 -m 'Putnami 0.5.0 (tooling 0.5.0)'   # annotated and signed; repeat per line
   ```
3. Publish on that commit, with no selection flag and no channel. A dirty tree
   is refused:

   ```sh
   putnami publish --scope tooling
   ```

   `--scope` names the line whose tag names the channel. It is required when the
   commit carries the tags of several lines.
4. When the publish succeeds, push each tag of the release by name:

   ```sh
   git push origin tooling/v0.5.0 ts/v0.5.0   # name every other tag here too
   ```

The publish republishes every member of the line at the tag's version and asks
the provider for an **immutable** channel named after the tag in the portable
encoding: `tooling/v0.5.0` becomes `tooling-v0.5.0`. That channel has no head to
inherit from, so the set also carries every member of the other lines, each at
its own line's version. The channel accepts one head and refuses every later
move, so the tag names one snapshot forever.

A pushed tag is not the release here: a release tags every line on the same
commit, and a publish without `--scope` refuses a commit that carries the tags
of several lines. The publish of step 3, which names the line, is the release.

`putnami cloud ci explain --event tag --git-tag tooling/v0.5.0` prints what a
hosted run of that tag requests. It starts no run and authorizes nothing.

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

The promotion runs this command for `latest` and for `stable`
([Promotion is a channel move](#promotion-is-a-channel-move)). So npmjs.org
receives only a version that passed the install tests of checklist item 9,
and `npm install @putnami/<name>` installs the version that `latest` names. A
rollback with the same commands, pointed at the previous tag channel, moves
the dist-tags back.

Nothing else copies to npmjs.org. `putnami.ci.json` declares no npm mirror,
because the provider refuses a release that names a promotion target: the
publish of step 3 copies nothing. A `channel set` from `canary` or `main`, by
release id, or by a CI or workspace token copies nothing either. That is why
the candidate channel of approval 1 moves by release id: from the tag channel,
any mutable channel is a promotion, the candidate included.

Before the first release after this setting lands, a workspace administrator
registers the target and its credential once, from a checkout linked to the
workspace: an npmjs.org token that can publish the `@putnami` scope, read from
standard input. The trigger is fixed when the target is added. `mirrors list`
then shows the `npmjs-promotion` target with `trigger=promotion` and the
destination `https://registry.npmjs.org`. A target added without
`--trigger promotion` is a release target: the promotion ignores it and moves
no dist-tag on npmjs.org. Two live targets cannot share a destination, so
`mirrors add` answers `409 Conflict` while the release target `npmjs` is
live. Remove it first: no publish uses it, because `putnami.ci.json` declares
no npm mirror.

```sh
putnami cloud packages mirrors remove npmjs          # the release target, when mirrors list shows it
putnami cloud packages mirrors add --ecosystem npm --id npmjs-promotion --destination https://registry.npmjs.org --trigger promotion --credential-expires-at <YYYY-MM-DD> < token.txt
putnami cloud packages mirrors list                  # the registered targets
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
`trigger=promotion` line, stop: the promotion would move no dist-tag on
npmjs.org. Run the one-time setup of
[The npm packages reach npmjs.org](#the-npm-packages-reach-npmjsorg) first.

```sh
putnami cloud packages mirrors list | grep -F 'trigger=promotion'   # prints the npmjs-promotion target
putnami cloud channels set latest --from tooling-v0.5.0   # promote the tag's immutable channel
putnami cloud channels set stable --from tooling-v0.5.0
putnami cloud channels status latest --wait 5m       # desired versus observed per registry
putnami cloud channels status stable --wait 5m
```

The same commands copy the npm packages to npmjs.org and move their `latest`
and `stable` dist-tags there: run the check of
[The npm packages reach npmjs.org](#the-npm-packages-reach-npmjsorg) after
them.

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

Rolling back is the same two commands pointed at the previous immutable channel
or at an exact `rs_<64 hex>` id. It never rewrites an artifact or an existing
release set. Only the commands pointed at the previous immutable channel move
the npm `latest` and `stable` dist-tags on npmjs.org back: one pointed at an
`rs_` id moves no npm dist-tag.

The successful publish result is the deployment authority: automation forwards
`data.releaseSet.ref.id` and `.digest`, never the channel name as a request to
resolve again. An environment follows a channel and synchronizes with
`putnami deploy --env <name>`.

## Rollback

**Releases are immutable.** A published version is never rewritten in place: a
bad release is superseded by a new patch release, and the bad version is called
out in the superseding release's notes.

| Question | Answer |
|---|---|
| Who decides to roll back | The release owner |
| Who can stop a release in progress | Any maintainer, without approval — stopping restores the state the project was already in |
| What "rollback" means | Ship a superseding patch, and tell users the version to pin until they take it; a bad npm version copied to npmjs.org is also deprecated there |
| How a user rolls back | `putnami pin <previous-version>` in the workspace, or `putnami upgrade --version <previous-version>` for the machine-wide CLI |
| What is never a rollback lever | An environment variable that re-enables an old wire format. The rollback is a version pin ([ADR cli-vnext-contracts](tooling/cli/doc/adr/cli-vnext-contracts.md) §4) |

A pin is fail-closed: it records a SHA-256 per platform and refuses to run a
binary that does not match, so rolling back is an explicit, verifiable act
rather than a hope about which build is installed. See
[Version Management](tooling/cli/doc/14-version-management.md#pinning-the-cli-per-workspace).

## Security releases

A security release follows this checklist with two differences: the fix may be
developed privately until it ships, and its release notes are written to be
readable by someone deciding whether they are affected. The triage clock, the
severity bands, and the patch policy live in
[SECURITY.md](SECURITY.md#patch-policy).
