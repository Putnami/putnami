# Contributing to Putnami

Thank you for your interest in contributing to Putnami. This guide covers the process for contributing to this project.

## Getting Started

```bash
git clone https://github.com/putnami/putnami.git
cd putnami
./putnamiw install
```

`./putnamiw` is the committed wrapper, and it is what you run. A fresh clone has
no `putnami` on your `PATH`, and `install` does not put one there. **Where this
guide writes `putnami`, type `./putnamiw`.**

That is not a convention here, it is enforced. This repository *produces* the
CLI, so its `putnami.lock.json` records `"cli": { "source": "workspace" }` and
only a CLI built from this tree may run against it. A globally installed
`putnami` is refused with a message naming the `./putnamiw` command to run
instead, and `PUTNAMI_NO_RELAUNCH=1` does not bypass that. `./putnamiw` builds
the CLI from your checkout, caches it by tree content, and reuses it until you
change a source file — so the engine that gates a commit is always the engine
that commit contains.

**Prerequisites**: `git` and network access. You do not need Go on your `PATH`:
`./putnamiw` resolves a toolchain for you, downloading a managed one from
`go.dev` when your system Go is older than the workspace pin. You do need a Go
*build* — `--download` is refused here, because a downloaded binary is not built
from your tree and the CLI would reject it. You do not need [Bun](https://bun.sh) either: TypeScript packages run with the
exact version declared in `package.json` (`packageManager: "bun@1.4.5"`) and
recorded with vendor archive digests in `putnami.lock.json`. `./putnamiw install`
uses a Bun of your machine when it reports that version, and installs that
version under `~/.putnami/toolchains/bun` otherwise.
Use the Putnami CLI for all workspace operations — never run npm, yarn, or
pnpm directly (`./putnamiw deps install` installs dependencies, `./putnamiw
upgrade --deps` upgrades them).

You need no Putnami account and no credentials to do any of this. See
[Contributor CI Without Putnami Cloud Credentials](#contributor-ci-without-putnami-cloud-credentials).

## Development Workflow

### 1. Create a Branch

```bash
git checkout -b feat/my-change
```

Use a descriptive branch name with a conventional prefix: `feat/`, `fix/`, `docs/`, `refactor/`, `test/`, `chore/`.

### 2. Make Changes

Use the `putnami` CLI for all workspace operations:

```bash
# Build impacted packages
putnami build --impacted

# Run tests
putnami test --impacted

# Lint
putnami lint --impacted

# Preview what will run
putnami build --impacted --plan
```

### 3. Validate Before Committing

This is **mandatory** before every commit:

```bash
putnami lint,test,build,validate --impacted
```

`validate` checks a project's features and specs, and plans `validate-workspace`
with them to check the workspace's declarations once. All four commands must
pass. The
gate is static evidence; for a change that reaches a workload, the
`putnami qualify <project> --target local` verdict is the execution evidence. If
something fails, use `--output=jsonl` for structured diagnostics:

```bash
putnami test --impacted --output=jsonl
```

Coverage is measured and enforced by default. Every `putnami test` instruments
and applies each project's `coverage-threshold`, so a drop fails the run that
caused it rather than surfacing later in CI. Two separate escape hatches:

| Flag | Effect |
|------|--------|
| `--no-enforce-coverage` | Still measures and reports; the threshold cannot fail the run |
| `--coverage=false` | Skips instrumentation entirely — the fast inner loop |

The per-project `coverage: false` policy is authoritative: a project that sets it
is neither measured nor gated, whatever the run passes. To run the full gate
automatically before every push, opt in to the committed pre-push hook:

```bash
git config core.hooksPath tooling/hooks
```

The hook is opt-in only — nothing activates it for you, and contributors who do
not enable it are unaffected.

On macOS, add each app that runs these commands to System Settings > Privacy &
Security > Developer Tools: your terminal, your editor and any agent host. Some
Go tests of this repository run their own freshly built test binary again under
other names, such as a fake `go` or `gzip`. The system policy daemon
(`syspolicyd`) scans each of these launches for malware. Under heavy load the
scan fails, and the daemon kills the process before its code runs. The test then
fails with a job error such as `go work edit failed while dropping stale
go.putnami.dev replaces`, and it passes on retry. Apple exempts the processes a
Developer Tools app starts from that scan. `spctl developer-mode
enable-terminal` adds Terminal to the list; add other apps with the + button.
Hosted Linux CI runs no such scan.

#### Orchestration counts

The tests in `tooling/cli/internal/cli/e2e/orchestration` hold what a run of the
real CLI starts under a ceiling, read from its `run.orchestration` report: for the
engine, and for each extension built here whose jobs run offline, one small
fixture each. Every other extension is listed with the reason it holds no
count, and a test fails when an extension is in neither list.
They count the git calls per job, the processes that planning an unchanged
workspace starts, the CLI starts per job and the extension processes per run.
A further test holds the engine's cost per task on plans of trivial tasks,
with no time threshold: it fails when the CPU per task grows with the plan,
and when the heap objects or bytes allocated per task move more than 1.25 or
1.5 times, either way, from their committed baselines. These
tests run when this repository changes, never in a consumer workspace.

Each count has a ceiling, and a run passes at or below it. A change that lowers
a count edits no test. A change that raises a count above its ceiling raises
the ceiling in the same pull request and says why next to it, in one short
comment; a count that rises is first a regression to look at. The engine
cost test is the exception: its allocations per task fail beyond their
margin either way, so a change that lowers them lowers their baseline. A count is
lowered by having the engine read once per run
what jobs or plans read again, and hand it to them. The package comment of [`tooling/cli/internal/cli/e2e/orchestration`](tooling/cli/internal/cli/e2e/orchestration/main_test.go)
says what each count is and how it is lowered. Wall times are not tested here;
they are read from the tooling bench.

#### Testing at production boundaries

A production boundary is a place where the CLI meets something it does not
build: the Put registry over HTTP, a credential command, the environment a
hosted run exports to every job, the session a hosted run starts. A test at
one answers with a recorded exchange, not one its author wrote, because an
authored fixture answers the way its author believes the other side answers.
Record and replay with `tooling/extension-sdk/recorded`, whose package
documentation says how.

An incident that reached `main` or production closes with a test that replays
it and fails on the tree before the fix:

1. Put the test in the package that owns the broken behavior, and name it and
   its file after the behavior, not after an issue or a pull request.
2. Replay what production did: the recorded response, the recorded command
   output, the environment the host exported, or the session shape the host
   ran. When the host's environment caused the incident, re-run the test
   binary (`os.Args[0]`) with that environment and one existing test
   selected.
3. State in the test's comment the contract it holds, not its history.
4. Run it once on the parent of the fix, where it must fail, then on the fixed
   tree, where it must pass. Do this by hand in a detached worktree, not in
   CI.

### 4. Commit and Open a PR

Write clear commit messages. PR titles follow [Conventional Commits](https://www.conventionalcommits.org/):

```
type(scope): summary
```

Examples:
- `feat(application): add middleware chaining`
- `fix(sql): handle connection pool timeout`
- `docs(react): update SSR guide`

The PR title becomes the squash merge commit message, so keep it accurate as the PR evolves.
The PR description becomes the body of that commit. Write it as the
[pull request template](.github/PULL_REQUEST_TEMPLATE.md) shows: plain
paragraphs, no Markdown heading, and at most the `publication.bodyMaxBytes`
of the repository policy in `putnami.workspace.json`, 1500 bytes. That is the
form `putnami change finalize` publishes, and a repository check holds the
template to it.

The squash merge drops the commits of your branch, and `putnami version` reads
the breaking marker only from the squash commit. When a commit of your branch
declares a breaking change, with `!` before the colon or a `BREAKING CHANGE:`
footer, the squash commit must declare it too: add `!` to the PR title, or a
`BREAKING CHANGE:` footer to the PR description. Otherwise `validate` fails on
the pull request and names the commit. If the change breaks nothing, reword the
commit instead. The squash commit checks of Contributor CI (without
credentials) run this check at each push and each edit of the title, the body
or the base branch.

#### One publishing path

`./putnamiw change finalize` opens the pull request, as a draft with
`--draft`, pushes each checkpoint and marks it ready. It writes the delivery record and the
verification comment, and turns squash auto-merge on at ready. An agent
publishes only through it, and answers or reviews a pull request only through
`./putnamiw proposals review`: never through the code host's own API or
command line, which skips those records.

A cloud session, such as a remote agent container, starts with no CLI
sign-in, and `change finalize` is denied with `not authenticated; run putnami
cloud login`. Sign the CLI in before the first `change finalize`: start
`./putnamiw cloud login` in the background, approve the user code it prints
with the Putnami connector's `approve_cli_login` on the workspace that
`putnami.workspace.json` links, and check `./putnamiw cloud whoami`. The
approval acts in the name of the person who owns the session: send it only
with their go-ahead, and only for the code this session's CLI printed. A
session without the connector pushes its branch and stops; a local session
publishes it. A contributor with no access to that workspace opens the pull
request from the template by hand, under the same body rules.

#### No agent attribution

No commit, pull request title or body, review, comment or issue body names an
agent: no "Generated by" or "Generated with" footer naming an agent, no
`Co-Authored-By` trailer for a model, no link to an agent's session. A host
that appends such a footer to what it writes through the code host's API
signs every comment, review and issue body it posts, which is one more reason
to publish through Putnami. The squash commit checks refuse a squash message
that carries one, `change finalize` removes it from the body it publishes,
and the build skill reads its own pull request's reviews and comments, and
the issues it wrote, back and reports one it finds.

## Contributor CI Without Putnami Cloud Credentials

Everything you need to build, test, and lint Putnami is in this repository. You
do not need a Putnami account, a Putnami Cloud token, access to the private
artifact store, or the remote build cache. There is no contributor tier that
unlocks a working build.

From a fresh clone, this is the whole path:

<!-- neutral-contributor-ci:begin -->
```bash
./putnamiw install
./putnamiw lint,test,build,validate --impacted --enforce-coverage
```
<!-- neutral-contributor-ci:end -->

`./putnamiw` is the committed wrapper, and here it is the only entrypoint that
works. It builds the CLI from this workspace's source, resolving Go for you:
your system Go when that satisfies the workspace pin, and otherwise a managed
toolchain downloaded from `go.dev`. It caches that build by tree content, so
only the first run of a given tree state pays a compile. `--download` fetches a
pre-built binary in *consumer* workspaces; in this one it is refused, because a
downloaded binary is not built from your tree. `install` then installs the
extensions this workspace builds from its own source. Without credentials it
sends no request to the Putnami registry, so you need network access, not an
account.

Those two commands are executable evidence, not a description of one.
`tooling/cli-document-set/neutral_contributor_ci_test.go` reads this exact block
out of this file and runs it against a workspace with:

- every Putnami Cloud, cache, registry, and cloud-provider credential removed
  from the environment;
- the registry and cache endpoints pointed at a server that refuses every
  request and counts the attempts;
- an empty artifact store, and a lock with no installed artifacts.

The run has to succeed, has to actually execute the impacted project's jobs, and
has to make zero requests to either endpoint. Editing the block above without
changing what really works fails the build.

### What is different without credentials

| Capability | Without Putnami Cloud credentials |
|---|---|
| `lint`, `test`, `build`, `serve` | Work, with identical results |
| Build cache | Local only. If a remote cache is configured with no provider, the CLI prints one notice and builds locally |
| Hosted Intelligence tools | Unavailable, which is the designed fail-closed answer. The local workspace queries still work |
| `publish`, `deploy` | Fail with a message naming the extension that is missing. Maintainers run these; a contribution never needs them |

### Maintainer CI

Putnami Cloud CI runs on this repository through its native runner. The gate it
executes is the one `putnami.ci.json` declares — `lint`, `test`, `build`,
`validate`, scoped by `--impacted` — the same tasks as the command above. The
document (version 3, see `protocols/ci`) declares those `commands`, the rules
that name the channels a branch publishes and the environments that follow them
(`main` publishes the `canary` channel, and `prod` follows it). It carries no
job and no credential input, so a pull request is gated on exactly what you can
run locally. A green pull request run publishes the members it changed, and
their dependents, into its own channel `pr-<number>`. Its first push measures
them against `canary`, which it reads and never moves; each later push measures
against the pull request's own head. The channel is retracted when the pull
request closes or merges, and no environment follows it, so nothing is
deployed from a pull request. After the merge, the `main` run can release into
`canary` the artifacts the pull request's reviewed final head published,
instead of building them again.
`putnami cloud ci explain --event pull_request --pr <number> --branch <branch>`
shows what a pull request run would publish. The generated agent guidance
derives its gate line from the same document.

On `main`, the same run continues into `putnami deploy --all` with a run-bound
Cloud capability. Deploy participation is an explicit opt-in: the workspace sets
`@putnami/cloud.deploy.enabled` to `false` in `putnami.workspace.json`, and only
the two deployed sites (`sites/putnami.dev`, `sites/telemetry.putnami.dev`) set
it to `true` in their `putnami.json`. Everything else is verified but never
packaged, published, or released by that run. Preview the exact DAG with
`putnami deploy --all --plan`; it must plan without overlapping outputs.

Beside it, [`.github/workflows/contributor-ci.yml`](.github/workflows/contributor-ci.yml)
runs the documented contributor path every night on `main`, on demand
(`workflow_dispatch`), and before every release
([RELEASE.md](RELEASE.md#release-checklist)), on a GitHub-hosted runner
that reads no secret and empties every Putnami credential variable before
starting. It complements Putnami CI — the merge decision rests on Putnami CI;
a red Contributor CI (without credentials) run means the credential-free path
broke and is worth fixing on its own. The nightly run and the default run on
demand gate every project (`--all`). A failed nightly run opens an issue, and
the next green one closes it.

It does not run on pull requests: what it proves changes rarely, and it took a
median of about 7 minutes and up to 39 per pull request head. A pull request that is not a draft
runs only its squash commit checks, `validate-workspace` with the squash
message: the breaking marker and the agent attribution above. They run when a
pull request opens, reopens, receives a push, leaves draft, or has its title,
body or base branch edited.

The gate publishes one service container: a `postgres:17-alpine` on port 6432,
pulled from this repository's GitHub Container Registry (GHCR) with the run's
own `GITHUB_TOKEN`, which GitHub mints for each run and which is not a
repository secret. Public registries cap anonymous pulls per IP address, and
GitHub runners share addresses, so
[`.github/workflows/mirror-ci-images.yml`](.github/workflows/mirror-ci-images.yml)
copies Docker Hub's official image into GHCR instead, every week and on
demand. Port 6432 is the fallback datasource
[`typescript/framework/database/conf/.env.test.yaml`](typescript/framework/database/conf/.env.test.yaml)
names. `@putnami/database` plans no `test~test-env` task, so nothing provisions
it a database and its suite would otherwise start its own container mid-test.
The credentials are the fixture's own, so the job still holds nothing you do
not.

## Repository Layout

The repo is organized by ownership — each language ecosystem is self-contained:

- `tooling/` — workspace-wide machinery: CLI, extension SDK, scaffold, client generator, tooling samples
- `integrations/` — integrations with third-party tools; today the monorepo tool integrations that delegate to the tool: `integrations/bazel` (`@putnami/bazel`), `integrations/moon` (`@putnami/moon`), `integrations/nx` (`@putnami/nx`), `integrations/pants` (`@putnami/pants`), `integrations/rush` (`@putnami/rush`) and `integrations/turbo` (`@putnami/turbo`), and `integrations/next` (`@putnami/next`), which delegates to a Next.js app's own scripts. No project outside `integrations/` depends on one inside it
- `intelligence/` — public Intelligence code: the area detector (`intelligence/areas`)
- `cloud/` — public client code of the hosted platform, such as the Cloud runtime destination libraries
- `protocols/` — cross-pillar wire contracts (schemas + fixtures) shared by frameworks, tooling, and platform
- `typescript/` — TypeScript extension, frameworks, templates, samples
- `go/` — Go extension, frameworks, templates, and samples (`go.putnami.dev/*`)
- `python/` — Experimental Python extension, templates, and samples; no shipped Python framework
- `rust/`, `java/`, `swift/`, `dart/`, `dotnet/`, `ruby/`, `php/` — language stack extensions on the shared stack core (`tooling/stacks`), with their samples
- `sites/` — deployed sites: `putnami.dev` (documentation) and `telemetry.putnami.dev` (CLI-usage receiver)

Each language directory follows the same shape: `extension/`, `framework/`, `templates/`, `samples/`.

### Responsibilities

- Extension identity is manifest-driven and package-driven, not path-driven.
- `<language>/extension` owns generic lifecycle jobs: `build`, `test`, `lint`, `serve`, `package`.
- `<language>/framework/*` owns runtime APIs, templates, generators, and optional hooks.
- Framework packages must not compete with the language extension for generic lifecycle command names.
- Docs live next to the thing they describe. `sites/putnami.dev` aggregates docs across the repo, but does not own them.
- Language-owned sites live under their language root. Cross-domain sites live under `sites/`.

### Retired Roots

The following top-level roots are retired. Do not add tracked files under them:

`apps/`, `core/`, `extensions/`, `framework/`, `packages/`, `web/`, `samples/`, `scripts/`, `docs/`

Use introspection commands to understand the workspace:

```bash
putnami projects list
putnami projects describe <project-name>
putnami extensions list
```

## Code Style

- **Formatter/Linter**: Biome (not ESLint or Prettier)
- **Indentation**: 2 spaces
- **Tests**: Bun native test runner (`bun:test`), files named `*.test.ts` or `*.spec.ts` in `test/` directories

### Abort signals on the request path

Never build a signal with `AbortSignal.any` over a served request's signal,
or over a signal that outlives the work it bounds, such as an
`AbortSignal.timeout`. Bun keeps a signal `AbortSignal.any` builds,
listeners included, alive while one of its sources is alive and not aborted.
A call that settles aborts neither the request nor its timeout, so any
listener on the combined signal that reaches the request, from the framework
or from user code, keeps the request alive.

Give the work a plain signal of its own instead: an `AbortController` that
follows each source through one listener, removed when the work settles.
`SignalLink` does this in `@putnami/application` (`src/http/signal-link.ts`)
and in `@putnami/client` (`src/runtime/signal-link.ts`); the page renderer of
`@putnami/web` does the same per render. Release the link once the work
settled, in a `finally` or on each settled path; work whose result is still
read through the signal, such as a streamed response body, releases it
when that read ends. Prove the fix with a retention test: serve N requests, leave
a listener that reaches the request on the work's signal, force a collection
with `Bun.gc(true)`, and check that `heapStats().objectTypeCounts` (from
`bun:jsc`), or a `WeakRef` to each request, finds none retained. `test/grpc/grpc-request-retention.test.ts`
in `@putnami/application` and `test/runtime/signal-retention.test.ts` in
`@putnami/client` are the examples.

## Documentation

Documentation updates are required for any user-facing change, in the same PR.

Each package documents itself in its own `doc/` folder; `sites/putnami.dev`
publishes those folders and does not own their content. Site-local pages —
getting started, concepts, how-to guides, principles — live in
`sites/putnami.dev/doc/`. Which source produces which published section is
listed in [`sites/putnami.dev/README.md`](sites/putnami.dev/README.md).

### Code examples are tested

Every Go and TypeScript code block in the published documentation — the
putnami.dev pages and the tooling pages they publish, each framework package's
`doc/`, `AI.md` and `README.md`, and `tooling/extension-sdk/doc` — is
type-checked by `putnami test`: Go blocks by `go/doc-examples` against the workspace modules,
TypeScript blocks (`ts`, `typescript`, `tsx`) by `typescript/doc-examples`
against the workspace packages. An example that no longer compiles fails the
gate, at its document and line.

- A block may be a fragment. An import or a type another block of the same
  document declares is carried over. A package (Go) or framework export
  (TypeScript) the block uses without importing it is imported by name when
  exactly one matches what the block reads from it; a Go framework module that
  is the only package of its name is imported even when the member the block
  reads is missing, so a misspelled constructor fails.
  Other names it does not declare, and unused names, are tolerated. Everything
  else must type-check.
- Mark a fence `go nocheck` or `ts nocheck` only for pseudo-code, a block with
  elisions (`...`), a signature listing, or several files in one block.
- A new document outside those folders joins the check by a path or glob in
  the project's `examples.json` and a matching entry in the test
  `filePatterns` of its `putnami.json`, which decide when the check runs again;
  the check fails when a checked document, a Go workspace package the
  examples import, or a file such a package embeds, is not a declared input.

A user-visible change also carries its product intent: a feature declaration in
`putnami.features.json` or `features/<feature>.json`, and one spec under
`specs/` whose requirements tests prove. A one-way door, such as a public wire
or data format, a trust model or a licensing commitment, also gets a short
record under `<project>/doc/adr/`. The workflow is
[Write a feature spec](https://putnami.dev/docs/labs/spec-driven-development/write-a-feature-spec).
Never hand-write feature evidence; it is emitted by build and test producers.

A public support status is a separate, reviewed decision recorded only in
[`putnami.support.json`](putnami.support.json). Do not claim one in prose, and
do not add an entry without the review that `protocols/support` describes.

What earns each status, and what forces it back down, is
[`protocols/support`](protocols/support/README.md#promotion-and-demotion).
Promoting a subject to `stable` or withdrawing that promise also edits
`reviewedStableSubjects` in `protocols/support/conformance_test.go`, so the
change is reviewed for what it is rather than arriving inside an unrelated one.

## Dependency Management

Always use the `putnami` CLI for dependencies:

```bash
putnami deps add <package>
putnami deps add <package> --projects <target-project>
putnami deps remove <package> --projects <target-project>
```

Never run `bun add`, `npm install`, or create lockfiles other than `bun.lock`.

### React follows the release users install

The published `@putnami/web` and `@putnami/ui` declare a caret range on
`react` and `react-dom`, so a fresh install of them resolves the latest React
release. The workspace must run that same release: a bug fixed or introduced by
a React release, patch or minor, otherwise reaches users before CI sees it.

The root `package.json` catalog holds the floor the workspace requires, and the
private members (the web samples, `typescript/doc-examples` and
`sites/putnami.dev`) reference it through `catalog:`;
`typescript/templates/proof` keeps the specifiers the templates ship.
Because `bun.lock` must satisfy that floor, it cannot fall back below that
version. It does not move forward by itself, so whoever changes `@putnami/web`
or `@putnami/ui`, and the release owner before each release, compare the locked
version with the one a fresh install resolves:

```bash
grep -o '"react@[0-9.]*"' bun.lock
curl -s https://registry.npmjs.org/react/latest | grep -o '"version":"[^"]*"'
```

When the registry is on a newer version, patch or minor, raise the floor in
one member, which rewrites the catalog entry and refreshes `bun.lock`, then run
the impacted gate. Raise `react` and `react-dom` in one command: two commands
run two installs, and React DOM refuses a `react` of another version in
between.

```bash
putnami deps add react@^<version> react-dom@^<version> --projects @example/03-web
putnami lint,test,build,validate --impacted --enforce-coverage
```

The published ranges stay as they are unless the framework needs the new version.

## Reporting Issues

Open an issue on GitHub with:

- A clear description of the problem or suggestion
- Steps to reproduce (for bugs)
- Expected vs actual behavior
- Environment details (OS, Bun version)

## Code of Conduct

This project follows a [Code of Conduct](CODE_OF_CONDUCT.md). By participating, you agree to uphold it.

## Governance

[GOVERNANCE.md](GOVERNANCE.md) records who approves what, and how a rule gets
waived when a change cannot satisfy it. [RELEASE.md](RELEASE.md) records the
release cadence, the release checklist, and who can roll a release back. Read
them before proposing a change to a public promise: a support status, a version
window, or the license.

## License

By contributing, you agree that your contributions will be licensed under the project's [FSL-1.1-MIT License](LICENSE.md).
