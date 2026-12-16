# Compatibility and Migration

This document is the **compatibility budget**: for every artifact format a user
can hold on disk, it states the versions this build reads, what migrates, what
is rejected on purpose, and the exact command the CLI tells you to run.

It is the operational half of the
[First Public-Release Contract](../../../README.md#first-public-release-contract).
That section says pre-1.0 compatibility is *migration-based*. This document says
what that means per format, and
[ADR compatibility-budget](adr/compatibility-budget.md) records why the numbers are what
they are.

Every number below is pinned by a test. Moving a number without editing this
document fails the build.

## The budget at a glance

| Format | Where it lives | Read window | Outside the window |
|---|---|---|---|
| Lock file | `putnami.lock.json` | 4 – 5 | Older: delete it and run `putnami install`. Newer: upgrade the CLI. |
| Machine result envelope | `--output=json` / `--output=jsonl`, session files | 2 emitted, 1 readable | No downgrade. Pin a pre-removal CLI build. |
| Extension contract stamp | `cliContract` in `putnami.extension.json` | 4 – 40, at least what the manifest's vocabulary requires (5 for agent content) | Re-package the extension, or upgrade the CLI. |
| Support catalog | `putnami.support.json` | exactly 1 | Author the file at version 1. |
| Pre-release version suffix | Published npm/Go versions, image tags, locks, release sets | `<sha>[-<dirty>]` (prior releases) and `<commitTime>-<sha>[-<dirty>]` (current) both read | Nothing to migrate: every reader treats the suffix as an opaque semver identifier; only native `@latest` ordering needs the current shape. |
| Infra requirements | `<project>/infra/requirements.json`, `<workload>/infra/runtime.json` | exactly 1 (currently 2) | Migrate the manifest. See [protocols/infra](../../../protocols/infra/README.md#migrating-a-workspace-from-v1-to-v2). |
| Command surface | `command-surface.json`, named by the `command-surface` option of `@putnami/go` `validate` | every version from 1 to the reader's own (currently 1) | Newer: upgrade `@putnami/go`. Until then, `validate` refuses a newer committed document and compares nothing with a newer released one. |
| Collaboration documents | The `options.collaboration` binding block, a provider's `providers` declaration, and every request, result and envelope | exactly the bound contract version (currently 1) | Until 1.0, a minor release ends a version only with a migration in its release notes. From 1.0, a version stays readable for 12 months after its successor ships. See [Stability](../../../protocols/collaboration/README.md#stability). |
| Architecture documents | `putnami.architecture.json`, `architecture.baseline.json`, `architecture.waivers.json` | exactly 1 | Version 2 ships with `putnami architecture migrate`, under the same window. Finding IDs and detector coverage have no window. See [Stability](../../../protocols/architecture/README.md#stability). |

Some of these windows are ranges and some are single values. That is a
deliberate split, not an inconsistency:

- a **range** is affordable when the newer version's vocabulary is *additive*
  and the reader can tell which fields it may trust from the version alone;
- an **exact match** is required when the version asserts something about
  behavior the reader cannot verify from the file — an extension's runtime
  halves, or a hand-authored catalog's meaning. Reading those leniently means
  guessing, and a wrong guess is silent.

Infra requirements take the exact match for a third reason: the version marks
which *ownership boundary* the manifest was written under. v1 let a workload
pick its own minimum instance count; v2 made residency deployer-owned. A reader
that accepted both could not tell whether a missing `scaling.min` meant "this
workload wants scale-to-zero" or "this workload predates the question", so the
rejection is the boundary. The cost is that every existing manifest has to be
migrated — and because infra aggregation reports findings as warnings and still
emits a manifest, a manifest nobody migrated loses its requirements without
failing a build. The migration guide is carried in the diagnostic text for
exactly that reason.

## Lock file — `putnami.lock.json`

This CLI accepts lock format versions 4 – 5 and writes new locks at version 5.
Each version adds to the one before it, so a version 4 lock carries every
field versions 1 – 3 introduced.

| Version | Added |
|---|---|
| 1 | Resolved versions, archive integrity digests, manifest hashes, source URLs. |
| 2 | `taskContract` per entry — the pinned extension's task-contract level, readable without resolving the manifest. |
| 3 | The `toolchains` section, and `cli.protocolVersion` — the machine-output protocol the pinned CLI emits. |
| 4 | The `agentArtifacts` section — platform-independent pins of separately declared agent workflows. No current command adds one. **The read floor.** |
| 5 | `archives` per toolchain entry — each platform's archive URL, format, and executable path, beside the digest that binds its bytes. A toolchain entry records no `source`, and the `toolchains` section keys any lock identity. Extension, CLI, and template entries keep `source`. |

### What migrates

- **v4 → v5** is the migration a user runs by hand:
  `putnami migrate vnext --apply`. It is mechanical and idempotent. It records
  the task contract each *installed* manifest already declares, preserves the
  existing vocabulary, and initializes the current `agentArtifacts` and
  `toolchains` maps. It never resolves a version,
  contacts a registry, or changes a pin. An extension that is not installed is
  *reported*, not guessed at. `putnami migrate vnext` (without `--apply`) is the
  CI check: exit 0 when clean, exit 2 when a migration is pending.
- **A lock below v5 that pins toolchains does not migrate.** A v5 toolchain
  entry records each platform's archive, and only the extension that answers
  for the toolchain supplies it, so `putnami migrate vnext` refuses the lock,
  with or without `--apply`, names every pinned toolchain, and leaves the file
  as it was. Only `putnami install` can pin those toolchains at format
  version 5.
- Ordinary reads, writes, and artifact installs preserve the version the
  workspace committed, so no unrelated command promotes the lock as a side
  effect.

### Which platforms an extension entry records

An extension entry's `integrities` records the archive digest of every
platform the registry publishes extensions for — `linux/amd64`, `linux/arm64`,
`darwin/amd64` and `darwin/arm64` — and of any other platform the entry already
records, such as `windows/amd64`, while the registry still answers for it. The
installing host's digest comes from the bytes it downloaded and verified; every
other platform's is the digest the registry advertises for that exact version.
A team on mixed machines, and CI on another architecture, therefore install
each extension against a digest the committed lock records.

- `putnami install` records them whenever it writes the lock: a new or moved
  version, a newly declared extension, a migrated format. The write completes
  every extension entry of the lock, the ones the command did not name
  included; the host's digest of an entry it did not install stays absent until
  an install of it verifies the bytes. A plain install of
  unchanged versions writes nothing, even when the lock lacks a platform: a
  missing digest is not a requested change, and a hosted runner that rewrote the
  committed lock would make `--impacted` select every project that reads it.
- `putnami extensions update`, and `putnami upgrade`, record them on every run,
  version moved or not. A lock that a CLI before 0.7.1 wrote lists only the
  hosts that installed; run `putnami extensions update` once and commit the
  lock to complete it. That command also moves each extension that follows a
  channel, `latest` or a range to its current release, as it always does; an
  extension pinned to an exact release stays where it is.
- A platform the registry does not answer for is left out with a warning
  naming it; the command still succeeds, and that platform installs unverified
  per worktree as before. Under `--output=json|jsonl` the warning is in the
  result's `workspaceWarnings`, with the code `extensions.platform_unpublished`
  or `extensions.platform_unresolved`. A platform the registry serves no
  archive for (HTTP 404), while it serves the same command another platform
  of that version, is recorded in the workspace's ignored
  `.putnami/registry/unpublished-platforms.json` once the command has reported
  its warning: it is not asked for, nor reported, again at that version from
  that registry. When an entry's platforms answer 404 and none of them answers
  with a digest, the write asks once more for a platform the entry records, to
  tell an unpublished platform from a request the registry does not serve. Delete the file to ask
  again. A timeout, a transport failure, or a 404 when no platform of the
  version answers is asked for and reported on each write. The round-trips of one write run concurrently, at most eight at once
  and within 60 seconds together, so an unreachable registry cannot stall it.
- A digest recorded at an unchanged version re-keys no task of the extension.
  A task keys on the tree installed on the machine that runs it, and
  `--impacted` compares the pin of that machine's platform: a digest that
  appears for it, at the same version and manifest hash, moves no pin. A task
  whose own file inputs select `putnami.lock.json` keys the file's bytes, and
  re-keys on this write as on any other edit of the lock, unless it declares
  `extensionPins: none`: such a task keys the lock without its extension
  entries, so this write keeps its key. A file one of its input selectors
  lists is the exception: it keeps every byte in the key.
- An entry that holds only the legacy scalar `integrity` is completed only by
  an install of that entry, so a write that does not install it keeps its
  scalar.

A template is published under one platform key, whatever the host, and records
that one only.

### What a migration must not lose

A lock is a **security artifact**: the per-platform SHA-256 digests under
`integrities` (and `cli.integrities`) are the only thing standing between a
download and execution, and the CLI verifies them fail-closed. Every migration
therefore carries every recorded platform's digest through unchanged. Regenerating
the map from the machine running the migration would silently drop the digests
for every other platform your team and CI use, and the failure would not surface
until someone on that platform ran a command.

One field is deliberately *not* carried: the legacy scalar `integrity` on an
extension entry is dropped when that entry also has an `integrities` map,
because the scalar only ever matched the platform that generated it. An entry
that has only the scalar keeps it — it is that entry's sole verification datum
until a verified install supplies the map.

### What is rejected

| Your lock | What happens | What you run |
|---|---|---|
| below version 4, or no `version` member | ``putnami.lock.json is lock format version 3, but this putnami reads version 4 or later: delete it and run `putnami install` to write a current one`` | delete the lock, then `putnami install` |
| version 6 or higher | `putnami.lock.json is lock format version 6, but this putnami reads at most version 5` | `putnami upgrade` |
| below version 5 with `archives` on an entry, or version 5 with a toolchain entry that records a `source` or lacks an archive | `putnami.lock.json is lock format version N and breaks its rules: <field>: <reason>` | Restore the lock the CLI wrote, for example from version control |
| below version 5 with toolchain pins, under `putnami migrate vnext`, with or without `--apply` | ``putnami.lock.json is lock format version N and pins toolchains without archives (<identities>): only `putnami install` can pin them at lock format version 5, …`` | `putnami install` |

Refusal never rewrites the file. A reader that silently upgraded a lock would
convert your workspace as a side effect of an unrelated command.

No command reads a lock below the floor, `putnami migrate vnext` included.
`putnami install` resolves the pins again and writes a current lock.
`putnami migrate vnext` projects an in-window lock onto the format this CLI
writes, so it is exempt from the workspace-pin relaunch: the pinned engine may
predate that format.

## Machine result envelope

Every machine document this CLI emits carries machine result protocol version 2.
Version 1 documents carry **no** `protocolVersion` member, and that absence is
the only way to tell the two apart — a consumer that must open both branches on
`typeof doc.protocolVersion === 'number'` and needs nothing else.

Version 1 is **read-only**. Its Go type and JSON schema are retained so a
consumer can decode documents recorded by CLI builds published before the
removal; the v1 constructor and writer are deleted, so nothing in this
repository can produce one. See
[`protocols/cli/doc/02-result-v2.md`](../../../protocols/cli/doc/02-result-v2.md)
§ Migrating from version 1 for the field-by-field mapping.

**The rollback is a version pin, not a flag.** There is no environment variable
or option that re-enables the v1 wire. A consumer that cannot move yet pins a
pre-removal CLI build with `putnami pin <version>`, which is exact, honored by
the launcher, and ages out on its own. A second machine renderer is a rejected
design, not a missing feature.

## Extension contract stamp — `cliContract`

This CLI implements CLI ↔ extension contract 4 and reads every later additive
contract; contract 5 covers the extension `agentContent` contribution. It loads a manifest
stamped at least at the contract its vocabulary requires — 4, or 5 for a
manifest that declares agent content, higher for later vocabulary — and at most at the latest contract it reads (currently 40). The stamp is *earned*
at package time — the packager validates the staged manifest strictly and
stamps the lowest contract that covers it — so it is evidence, never a claim.

| Manifest stamp | What happens | What you run |
|---|---|---|
| absent, or below what the manifest requires | `declares CLI contract 0 but this putnami requires 4` (or `requires 5 for its agent-content contribution`) | re-package the extension, or `putnami extensions update` |
| from the required contract to the latest | Loads, validated strictly. | — |
| above the latest | `extension manifest … requires a newer putnami` | `putnami upgrade` |

Contract 5 is additive: only a manifest that declares `agentContent` is stamped
5, so every other extension keeps contract 4 and keeps loading in a contract-4
CLI. A contract-4 CLI refuses a contract-5 package with `extension requires a
newer putnami`; its permissive decode would otherwise drop the agent content
silently. See the protocol's [agent-content ADR](../../../protocols/extension/doc/adr/agent-content-is-an-additive-contract.md).

One manifest is outside the ladder: a manifest declaring **no contract surface**
— no commands, no command groups, no tools, for example a framework package that
ships only a `preBuild` hook. The packager deliberately leaves it unstamped
because there is nothing for the contract to govern, so the loader must not
demand a stamp. Loader and packager share one predicate
(`extension.DeclaresContractSurface`), and the exemption is evaluated *after*
the higher-contract arm, so a hook-only manifest from the future is still
rejected.

Contract 4 adds `sessionPrerequisites`, whose selection, local parameters and
verification gates alter the execution DAG. A contract-3 reader would ignore
that field and could run the dependent command without its gates, so there is
no compatibility adapter: re-package authored extensions, or run
`putnami extensions update` for installed ones.

Contract 3 retired the older rule that every increment ships adaptation for
contract N-1. Adaptation loaded an extension after deleting the part of its
manifest the CLI disagreed with, which is safe only while the disagreement is
confined to flag surface — and contract 3 asserts things about an extension's
runtime halves that no adapter can verify. An increment now ships a
**migration** instead: a command that moves a workspace or an extension onto the
new contract. See [ADR cli-vnext-contracts](adr/cli-vnext-contracts.md) §1 and
[ADR compatibility-budget](adr/compatibility-budget.md).

## Support catalog — `putnami.support.json`

A support catalog is accepted only at support catalog protocol version 1. The
parser rejects any other `protocolVersion` token — including `"1"`, `1.0`, and
`01` — with the diagnostic `support.invalid_protocol_version`.

There is no migration and no read window, because the file is **authored**, not
generated: it is a reviewed statement about public support commitments, and
mechanically rewriting one would change what the project promises. If a future
version exists, you edit the file. See
[`protocols/support/README.md`](../../../protocols/support/README.md).

## If your artifact is outside the window

What a user runs for each refusal, and how to roll back with a version pin, is
in [Upgrade Putnami](../../../sites/putnami.dev/doc/03-how-to/10-upgrade-putnami.md#when-the-cli-refuses-a-file).
A rollback is always a version pin, `putnami pin <version>`, never a
compatibility flag.

## Agent artifacts superseded by extension content

Agent content is installed only by an extension, through an
`extension:<name>` entry in `agentArtifacts`. The separately declared forms
earlier releases installed — `agentArtifacts` entries with a lock pin
(`name`, `name:channel`) and in-tree `/path` entries — are no longer
installed, and the compatibility window for them has ended:

- **A workspace that still declares them** fails every agent-content command
  (`install`, `upgrade`, `context generate`, the first-run and session-start
  passes) with nothing written. The error groups the entries by the
  extension that supersedes them and gives each group the steps that apply:
  replace the entries with one `extension:<name>` entry for the extension
  whose content supersedes them (named when it is known), or delete them when
  that entry exists, declare that extension when it is not declared, and run
  `putnami install`. A workspace that cannot do that yet stays on a CLI
  release before this one, which installs its pins exactly as before.
- **A clone that still records them** refuses the opt-in with nothing
  written, and the error names each ownership record to delete. With those
  deleted, `install` keeps every file that already has the content's bytes
  and reports every other one as a collision.
- **Their lock pins** are dropped by `putnami install`, because no
  declaration uses one. A hosted install writes no lock, so it fails and
  names them; run `putnami install` without the run credential and commit
  the lock.
- **No command moves them.** `putnami migrate agent-content` is deleted, with
  no transition window; its rollback is gone with it.
- **Older CLIs** fail on an updated workspace instead of skipping its
  content. A CLI before contract 5 refuses the extension package with
  `extension requires a newer putnami`. A CLI that predates the `extension:`
  opt-in reads it as an agent artifact named `extension`, which no lock pins,
  and its install fails with nothing written: `agent workflows install:
  extension: workspace lock pins no agent artifact: putnami.lock.json records
  no extension entry`. The remedy for both is a CLI release that carries the
  opt-in.

See
[Agent workflows](../../../sites/putnami.dev/doc/13-labs/02-agent-workflows.md#install-and-update-agent-workflows).

## 0.7: the task environment

From 0.7, a cached task, the dependency fetch and install, and a task that
produces an invocation-scoped output another task binds receive a closed
environment, whatever their extension declares. There is no compatibility
flag. Serve, run, publish and hooks keep the inherited environment.

- **What a closed task receives.** The machine base (the user, the home, the
  temporary and runtime directories, the terminal, `PATH`, the proxies and
  trust stores, the `PUTNAMI_*` names), the
  names its extension's catalog classes `machine` or `location`, its `source`
  and `credential` names when the task declares the network effect, the names
  its `env` inputs read, and the names the project declares in `envInputs` or
  `capabilities`. Then the CLI sets the settings the task reads, the catalog's
  fixed values, empty credential locations for a task without the network
  effect, `TZ=UTC` and `LANG=C.UTF-8`. A variable you exported and a task read
  before, such as a tool's flags, no longer reaches it unless one of these
  names it.
- **A setting goes in the configuration.** Write a setting a catalog declares
  in `options["<extension>"].environment.NAME`, in `putnami.workspace.json` or
  the project's `putnami.json`, or in the native file the catalog names. An
  inherited setting whose value differs from the configured one fails the run
  with the line to write; unset it, or write the same value there. An equal
  value passes. A variable a person sets per machine, such as `NODE_OPTIONS`,
  `JAVA_TOOL_OPTIONS` or `MAVEN_OPTS`, is a `machine` variable: it is passed,
  its value is in the key, and it is never refused.
- **`putnami doctor --environment`** lists, for each project, the inherited
  variables its extensions' catalogs class, with the line to write for each
  contradicting setting and none for a machine variable, the machine files
  that exist, and each unlocked source, whose registry configuration is in the
  key of the tasks that resolve.
- **A variable a test or a build reads by design** is declared:
  `options.<command>.envInputs` in the workspace or the project passes it and
  keys it by value; `options.test.capabilities` passes a variable that enables
  tests (a token, a service address) and keys it by presence only.
- **CI.** A closed task receives no `CI` variable, and a closed task of an
  extension with a catalog no flag whose `ciDefault` its key does not read. The test database mode is the `infra`
  parameter, `require` on CI through its `ciDefault`, which the test tasks
  key.
- **A third-party extension without a catalog.** Its cached tasks are closed
  like every other: they receive the machine base, their `from: env` inputs,
  the project's `envInputs` and `capabilities`, `TZ=UTC` and `LANG=C.UTF-8`,
  and no other variable. The extension's author declares a catalog
  (`cliContract` 40) for any other variable its tools read. Such a task
  still receives the project's registry entries and its flags with a
  `ciDefault`, and its key folds their values: a task that receives neither
  keeps its key, one that receives them changes its key once. A container
  engine's variables are not in the machine base: an extension whose cached
  tasks run a container engine classes its address, context and certificate
  variables `machine` and its client configuration `credential`, or its
  tasks lose them. `putnami doctor --environment` names each extension a
  project applies that declares no catalog.
- **Keys move once.** A task of an extension that declares a catalog keys its
  catalog, its settings, its machine variables and files and its PATH
  programs, so its first run on 0.7 misses the cache once.

## Evidence

| Claim | Where it is proven |
|---|---|
| Lock window, rejection types, remedy strings | `tooling/cli/internal/lockfile/prior_release_test.go`, `lockfile_v2_test.go` |
| Migration preserves every per-platform digest | `tooling/cli/internal/lockfile/prior_release_test.go` |
| An install that writes the lock, and an update, record every published platform | `tooling/cli/internal/commands/extensions/platform_integrities_test.go` |
| A digest recorded at an unchanged version re-keys no task of the extension | `tooling/cli/internal/jobs/cachekey/extension_pins_test.go`, `tooling/cli/internal/workspace/pin_comparison_test.go` |
| Prior-release lock bytes are immutable and match their recorded SHA-256 | `tooling/cli/internal/lockfile/testdata/prior-releases/` |
| `cliContract` ladder × surface cross product | `protocols/extension/manifest_matrix_test.go` |
| `cliContract` rejection against a genuine pre-registry manifest | `protocols/extension/prior_release_test.go` |
| Result v1 is readable and unwritable | `protocols/cli/result_test.go`, `tooling/cli/internal/cli/v1_bridge_ratchet_test.go` |
| Support catalog exact-version rejection | `protocols/support/support_test.go` |
| Command-surface read window | `protocols/cli/command_surface_test.go` (`TestAReaderReadsEveryVersionUpToItsOwn`), `tooling/cli/internal/lockfile/prior_release_test.go` |
| Superseded artifacts are refused with nothing written until replaced | `tooling/cli/internal/commands/lifecycle/agent_workflows_lifecycle_test.go` (`TestAgentWorkflows_LegacyStateIsRefusedWithNothingWritten`, `TestSupersededOwners_AreRefusedUntilTheRecordIsDeleted`) |
| `install` drops their lock pins, and a hosted install refuses to | `tooling/cli/internal/commands/lifecycle/agent_workflows_lifecycle_test.go` (`TestInstall_DropsEveryAgentArtifactPin`) |
| A CLI that predates the `extension:` opt-in fails closed on an updated workspace | `protocols/workspace/agent_content_opt_in_test.go` (`TestAgentContentOptIn_OlderReaderFailsClosed`) |

The lock fixtures are **recovered bytes**, not regenerated ones: each is a
`putnami.lock.json` as committed at the commit that shipped its format version,
with its source commit and SHA-256 recorded beside it. Regenerating an old
fixture with today's writer would make the reader tests pass by construction.
