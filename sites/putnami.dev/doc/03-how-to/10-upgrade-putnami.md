# Upgrade Putnami

You want to keep Putnami up to date — the CLI, extensions, and framework dependencies in your projects.

## One command

```bash
putnami upgrade
```

This keeps the provider-optional, cloudless-compatible `stable`/`latest`
upgrade path and upgrades everything in sequence:

1. **CLI** — downloads the latest release binary and refreshes shell completions for your current shell
2. **CLI handoff** — when a new CLI was installed, continues the remaining phases under that verified binary
3. **Extensions** — resolves latest compatible versions of installed extensions. `@putnami/python` remains an explicit experimental opt-in, not a default upgrade target.
4. **Templates** — updates workspace templates
5. **Framework dependencies** — pins `@putnami/*` packages (TypeScript) and `go.putnami.dev/*` modules (Go) to the selected release. Python has no Putnami framework package release; an explicitly enabled Python extension upgrades that workspace's own uv-resolved dependencies.
6. **Workspace installers** — materializes lockfiles and workspace state (`bun install`, `go work sync`, `uv lock`, etc.)

A workspace that adds `@putnami/python` and has no `uv` entry in
`putnami.lock.json` yet needs one `putnami install` after the upgrade: it pins
uv in the lock and in the root `pyproject.toml`. Commit both files. Until then,
its Python tasks fail with `workspace lock has no exact "uv" pin`.

Use `--dry-run` first when you want to inspect the resolved release before any
file is changed:

```bash
putnami upgrade --channel canary --dry-run
```

The output shows what changed at each step:

```
  Putnami upgrade plan
  Selector: stable (channel)

  CLI
  Already up to date (1.2.0)

  Extensions
  ↑ @putnami/typescript: 1.2.0 → 1.3.0
  ✓ @putnami/go@2.1.0 (up to date)

  Templates
  ✓ typescript-web@1.0.0 (up to date)

  Dependencies
  Pinned go.work replace go.putnami.dev/app => go.putnami.dev/app v1.2.0
  Pinned @putnami/application: 1.1.0 -> 1.2.0
```

## Select a release

You normally select a release channel rather than typing a commit-derived
version:

```bash
putnami upgrade                    # stable/latest; no provider required
putnami upgrade --channel stable   # resolve latest on every registry: stable reads latest
putnami upgrade --channel canary   # follow the canary channel on every registry
putnami upgrade --release rs_<64-hex> --namespace putnami # exact immutable release set
putnami upgrade --version 1.2.3    # exact version for CI or rollback
```

A channel is resolved on each ecosystem's **own** registry: an npm `dist-tag`,
a Go `@v/<channel>.info` version query on the module origin — resolved **per
module**, because one channel carries a different version per module — and the
channel projection of the put registry for the CLI, extensions, templates and
agent workflows. Every endpoint comes from the workspace's `registries` entry
for that ecosystem, so no URL is hard-coded. An npm scope that entry leaves
undeclared reads the registry the `.npmrc` files name for it, as npm does: the
scope's `@scope:registry=` line, from the workspace `.npmrc` then the user's,
else their `registry=` line, else npmjs.org. No release-set provider is involved and there is no namespace to
configure, so any workspace can follow a channel — not only the one that
publishes it. Omitting all selectors keeps the historical `latest` behavior; it
is intentionally not shorthand for explicit `--channel stable`.

There is no `--branch` selector: a branch is not a distribution channel. A
pull-request preview follows a `pr-<number>` channel a rule declares in
`putnami.ci.json`, like any other channel.

Each ecosystem resolves every coordinate before it writes anything, reports the
**source revision** of every resolved version — the trailing `-<sha>` segment of
an ordered pre-release, `-` for a stable one — and a failure names the package
or module, the channel, the registry host and the HTTP status. The Go query
carries the credential the `go` command would send to the origin, the
`machine <host>` entry of your netrc file, so a private origin answers it; an
anonymous refusal names the missing credential.

An npm package the registry does not have keeps its current version. So does
a package with no dist-tag for the channel. The upgrade prints a warning that
names each such package, and notes when it sent no credential. Any other npm
failure stops the upgrade before it writes anything: a refused credential, a
server error, or an unreadable packument (the package metadata document).

The dependency run stops at the first failing ecosystem, so a
channel npm serves and the Go origin does not moves neither; pass
`--continue-on-error` to let each ecosystem report its own outcome.

Because a channel is mutable, a channel that moves mid-run can mix two
publications across ecosystems. Use `upgrade --release <id>` when CI or a
rollback must pin one exact publication and must not consult a channel at all.
A release-set id is scoped by the namespace that published it, which your
workspace does not know, so you name it with `--namespace`. That path needs
exactly one installed release-set provider and fails closed without it. Each
library receives the exact version recorded for it, so a single upgrade may
legitimately install different versions across the workspace.

`--version` remains the compatible selector for a single exact Putnami version.
It does not reinterpret that version as a release-set id. Use one selector at a
time: channel for a moving stream, release for an immutable snapshot, or version
for a uniform exact version.

For the CLI and extension artifacts, `stable` maps to the registry's `latest`
tag — as it does for an npm dist-tag and a Go version query. The CLI and the
extensions are ordinary members of the release set: the release writes the put
registry's channel projection in the same transaction that advances the channel,
and the archive downloads carry your own credential, so a private channel is
reachable. A `401` or `403` names `putnami cloud login` rather than reporting a
missing release.

For Go workspaces, the selected release is written to root `go.work` as
`replace` directives:

```go nocheck
replace (
    go.putnami.dev/app => go.putnami.dev/app v1.2.0
    go.putnami.dev/http => go.putnami.dev/http v1.2.0
)
```

The upgrade also reconciles the framework modules present in the workspace's
final Go dependency graph. That means newly introduced transitive modules get
matching `go.work` replacements, malformed prerelease tails are normalized to
the selected release, and any managed `exclude` of that exact release is
removed before dependency resolution.

For TypeScript workspaces, the framework version lives in the Bun **catalog** —
the single source of truth. Packages reference `@putnami/*` with the `catalog:`
protocol, and `putnami upgrade --deps` pins the selected release in the catalog:

```json
{
  "workspaces": ["packages/*"],
  "catalog": {
    "@putnami/application": "1.2.0",
    "@putnami/web": "1.2.0"
  }
}
```

```jsonc
// packages/web/package.json — consumers reference the catalog
{
  "dependencies": {
    "@putnami/application": "catalog:",
    "@putnami/web": "catalog:"
  }
}
```

The catalog is updated in place:

- Non-Putnami catalog entries (`react`, `react-dom`, `@types/react`, …) are
  preserved.
- No duplicate root `dependencies` or `overrides` are introduced — the catalog
  is the only version policy. Any leftover `@putnami/*` entries in root
  `dependencies`/`overrides` are removed.
- A package referenced with `catalog:` but missing from the catalog is added
  automatically, so `bun install` always resolves.

Bun also accepts the catalog nested under `workspaces.catalog`; the upgrade
updates whichever placement your workspace uses. A workspace that predates
catalog support (no `catalog` declared) falls back to exact-pinned root
`dependencies` only. A same-version `override` duplicating a direct dependency
is redundant npm `EOVERRIDE` bait, so redundant `@putnami/*` overrides are
stripped rather than written — the direct dependency is the sole version policy,
consistent with the catalog path.

Local workspace packages are left alone. For example, a Putnami framework
checkout that has `@putnami/web` or `go.putnami.dev/http` locally will keep
using the local package instead of replacing it with a registry version.

Enabling the `@putnami/cloud` extension does not, by itself, pin the npm
`@putnami/cloud` package. The extension is resolved through the
lock/artifact-store path, and its optional `@putnami/cloud/runtime` package is
loaded lazily with graceful degradation when absent — so a hoisted root install
is not needed for compile or build. `@putnami/cloud` is managed only when a
project actually declares it as a dependency. If an app imports
`@putnami/cloud/runtime` (for a remote config or secrets source), add
`@putnami/cloud` to that app's own `dependencies`; `putnami upgrade --deps` then
pins it to the selected release like any other referenced package.

## Upgrade specific layers

Use flags to upgrade only what you need:

```bash
putnami upgrade --cli          # Only the CLI binary
putnami upgrade --extensions   # Only extensions and templates
putnami upgrade --deps         # Only framework dependencies
```

If `putnami.workspace.json` pins an extension or template to one exact release,
`putnami upgrade` and `putnami upgrade --extensions` write the new release to
that pin and to `putnami.lock.json`, so the two files agree.
`putnami extensions update` and `putnami templates update` do the same. Ranges,
channels, `latest`, unpinned entries and local paths stay as they are. A pin in
the global putnami config is not edited: the command prints a warning that
names it. If a template is declared more than once and the rewrite would leave
another entry in effect, the command stops before writing the lock and names
the template: keep one entry for it.

`putnami upgrade` and `putnami extensions update` record in `putnami.lock.json`
each extension's archive digest for every platform the registry publishes
(`linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`), so teammates and
CI on another machine install against a locked digest. `putnami install`
records them too, for every entry, whenever it writes the lock. A lock written
before 0.7.1 lists only the machines that installed: run
`putnami extensions update` once and commit the lock. Like any update, it also
moves an extension that follows a channel, `latest` or a range. A plain
`putnami install` never rewrites the lock just to add a missing platform. A
platform the registry does not publish for a release is named once in a
warning and left out of the lock.

## Move pins only with `putnami upgrade`

A workspace writes its Putnami versions in several files:
`putnami.workspace.json` with `putnami.lock.json`, the root `package.json`
and `go.work`. `putnami upgrade` writes them together. Do not edit a pin by
hand, and do not ask an agent to: a hand edit moves one file and leaves the
others behind. To move one extension, use `putnami extensions install
<name>@<version>` or `putnami extensions update`, which write the workspace
file and the lock together. A member `package.json` references a framework
package with `catalog:`, and a member `go.mod` leaves the replace to
`go.work`: upgrade moves the root pin only, so a copy there falls behind.

`putnami validate` checks this rule offline in every workspace that loads a
language extension: its `@putnami/dev` dependency runs the check once per run,
whether or not the workspace adopts spec-driven development. It fails with
`dev.version_pins_disagree` when one pin names two versions:

- an extension or template that `putnami.workspace.json` pins to an exact
  release, and the release `putnami.lock.json` records for it;
- an `@putnami/*` npm package pinned to two exact versions across the
  `package.json` files: dependency sections, `overrides`, `resolutions` and
  catalogs;
- a `go.putnami.dev` module replaced with two versions across `go.work` and
  the `go.mod` of the modules it uses.

```text
version pins: 1 pin(s) name more than one version:
  npm @putnami/client: apps/web/package.json#dependencies pins 0.7.0-20261211102706-996340e23, package.json#catalog pins 0.7.0-20261210143623-8894c6c70
    `putnami upgrade --deps` moves the root package.json pin only: reference @putnami/client with `catalog:` in the other manifests, or drop their pin, so the root pin is the only one.
Pins move only through `putnami upgrade`; do not edit a pin by hand.
```

Ranges, channels, `latest`, local paths, `workspace:*` and `catalog:` are
not pins, so a source workspace passes. Packages and modules may sit at
different builds: a channel resolves each one on its own. A `go.mod`
`require` is not compared, because the `go.work` replace decides. A file that
holds pins and does not parse fails with `dev.version_pins_unreadable`. See the
[version pin check](https://github.com/putnami/putnami/blob/main/tooling/dev/doc/02-version-pins.md)
for every case.

## Upgrade the global CLI

Inside a workspace, `putnami upgrade` updates the active CLI in
`.putnami/bin/`. To update the global install in `~/.putnami/bin/`
— the one the install script created — pass `--global`:

```bash
putnami upgrade --global                   # global CLI + the regular workspace upgrade
putnami upgrade --global --cli             # global CLI only
putnami upgrade --global --channel canary  # same, from the latest canary
```

`--global` retargets the CLI phase at the global install and replaces
re-running the install script. Inside a workspace, the remaining phases —
extensions, templates, and dependencies — still run, exactly like a plain
`putnami upgrade`. Outside a workspace it upgrades the CLI binary and shell
completions only (no workspace required). The release selectors (`--channel`,
`--version`) work the same as for a workspace upgrade. You only
need `install.sh` for the first install on a machine — what it verifies and how
it reaches your `PATH` is in the [CLI reference](/docs/tooling-&-workspace/cli). An
explicit `--channel` requires a workspace release-set provider only when the
run includes dependencies; `--release` is dependency-only. The unqualified
global upgrade keeps the provider-optional compatibility path.

If `putnami.lock.json` pins a workspace CLI, that pin is not changed by
`upgrade`: it is a committed trust decision. A full upgrade hands its remaining
phases to the freshly verified binary to avoid mixing a new extension with an
older engine, then warns when later commands would return to a different pin.
To adopt the new CLI for ordinary workspace commands, run
`putnami pin <version>` deliberately and add a digest from each platform your
team uses.

## After upgrading

Verify everything still works:

```bash
putnami lint,test,build,validate --impacted
```

If the upgrade included breaking changes, the build or test output will surface what needs updating. Use `--output=jsonl` for structured diagnostics if you need to pinpoint exact failures.

If you use zsh and completions still look stale after a CLI upgrade, clear zsh's
completion cache and restart the shell:

```bash
rm -f ~/.zcompdump*
exec zsh
```

## Channels

| Channel | What it names |
|---------|---------------|
| `latest` | The promoted release, which `putnami upgrade` follows by default. `stable` is the same. |
| `canary` | The newest publication, from Putnami's `main`. |
| `<line>-v<version>` | One tagged release, such as `tooling-v0.6.2`. It never moves. |

An exact version goes to `--version`, not to `--channel`.

## Pin the CLI for a workspace

Pin the CLI so every machine and CI run the same engine:

```bash
putnami pin 1.2.3       # pin this workspace to CLI 1.2.3
putnami pin             # print the current pin
putnami pin --remove    # remove the pin
```

The pin records the binary's SHA-256 for each published platform in
`putnami.lock.json`; commit it. In a pinned workspace, `putnami` downloads the
pinned binary when missing, checks its digest, and runs it. When it cannot, the
command stops and prints the command that recovers.

`putnami pin`, `putnami cli list`, `putnami cli use` and
`putnami upgrade --from-source` always run as the binary you invoked. To run
any other command, `putnami upgrade` included, with that binary, set
`PUTNAMI_NO_RELAUNCH=1`:

```bash
PUTNAMI_NO_RELAUNCH=1 putnami upgrade
```

## When the CLI refuses a file

Outside its version window for a file format, the CLI leaves the file unchanged
and names what to run:

| The error says | Run |
|----------------|-----|
| `lock format version N, but this putnami reads version 4 or later` | Delete `putnami.lock.json`, run `putnami install`, review the new lock, and commit it. |
| `lock format version N, but this putnami reads at most version M` | `putnami upgrade`. When the workspace pin blocks you, `PUTNAMI_NO_RELAUNCH=1 putnami upgrade`. |
| `declares CLI contract N but this putnami requires M` | `putnami extensions update`. If you author the extension, package it again. |
| `requires a newer putnami` | `putnami upgrade`, or pin the extension back to a version your CLI loads. |
| `support.invalid_protocol_version` | Set `protocolVersion` in `putnami.support.json` to the integer `1`. |

A tool that reads the CLI's machine output must accept protocol version 2;
version 1 documents carry no `protocolVersion` member.

To go back to an earlier CLI, run `putnami pin <version>`, or
`putnami upgrade --global --version <version>` for the machine-wide CLI. No
flag restores an older lock or machine-output format.

## Low-level commands

The `putnami upgrade` command orchestrates these individual commands, which you can also run directly:

| What | Command |
|------|---------|
| CLI binary | `putnami upgrade --cli` (or `--global` for the global install) |
| Extensions | `putnami extensions update` |
| Templates | `putnami templates update` |
| Dependencies | Handled by extension `deps-upgrade` jobs |

### Go workspace and standalone dependency metadata

For Go projects, the root `go.work` and `go.work.sum` are the workspace release
lock. An upgrade changes those files without copying the same Putnami version
and checksums into every workspace member's `go.mod` and `go.sum`.

Member metadata is upgraded independently when a project declares the `go`
publish channel, because a published module must resolve without its source
workspace. A non-published application or tool that intentionally builds with
`GOWORK=off` can opt into the same behavior:

```json
{
  "options": {
    "@putnami/go": {
      "standalone": true
    }
  }
}
```

Use this option only for a real standalone boundary such as a packaged CLI or
an extension runtime. Ordinary Putnami build, test, lint, and serve jobs resolve
through the workspace lock and do not need duplicate member pins.

To switch the active CLI to an exact release, pass `--version`:

```bash
putnami upgrade --cli --version 1.2.3      # workspace pin
putnami upgrade --global --version 1.2.3   # global install
```

You now have a fully updated Putnami workspace — CLI, extensions, and project dependencies.
