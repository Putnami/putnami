# Extension SDK

Shared Go infrastructure for Putnami extension binaries. Provides the JSONL protocol emitter, job context parser, CLI runner, flag parsing, and subprocess execution — everything an extension needs to communicate with the orchestrator.

The workspace publishes `go.putnami.dev/sdk/extension` as a Go member of its
release set. Downstream extension workspaces can upgrade this module and the
framework protocols from the same immutable set; there is no native CLI archive
for the SDK library.

## Features

- JSONL event emitter (phases, progress, diagnostics, metrics, artifacts)
- Job context parser with typed parameter access
- Standard job lifecycle (context loading, meta/result emission)
- Multi-job binary support via subcommand dispatch
- Lightweight flag parser (`--key value`, `--key=value`, `--no-flag`)
- Subprocess execution with timeouts, context cancellation, and captured output
- Structured log forwarding from child processes
- Manifest authoring with v3 task declarations and command groups, validated at build time
- The distribution matrix (`pkgmeta.ArchivePlatforms`): the registry platform keys every archive packager publishes under
- Agent-content packaging (`agentartifact`): one builder for extension content, `PackageExtension` for a content-only extension, and `StageExtensionContent`/`VerifyStagedExtensionContent` for a packager that ships an executable beside the content
- ARC/DARC domain-manifest authoring, with the permission half left declarative and a pin that holds a committed manifest to its Go authoring
- Result envelopes byte-identical to the CLI's for interactive subcommands
- Runtime executable handshake helper for `__putnami runtime-info`
- Workspace-probe serving for an extension that owns project discovery
- Neutral eviction policy for an extension-owned machine cache
- Versioned OCI image plans, deterministic one-pass layer assembly, and a verified cache shared across image extensions and worktrees
- Invocation-scoped sensitive artifacts, finalizers and SIGKILL lease recovery
- Host platform identity scrub for test subprocesses (`K_SERVICE` and friends)
- Temporary directories that outlive a killed creator by at most one run (`scratch`): the next creator removes what a dead one left
- Digest-pinned archive installs (`pinnedarchive`): download, SHA-256 verification against the pin, link-free `.tar.gz`/`.zip` extraction, and an atomic publish under a `filelock` lock
- The Putnami home and its toolchain directories (`putnamihome`), resolved as the CLI resolves them
- uv releases (`uvtoolchain`): the archive each platform publishes and its digest in a release's `sha256.sum`, the oldest release Putnami runs, the release the Python extension pins by default, and the `[tool.uv] required-version` a root `pyproject.toml` declares, which the Python extension reads to answer the uv pin
- Reproducible, link-free `.tar.gz` packaging without a `cp` or `tar` process (`treearchive`)
- Publication outbox (`publicationoutbox`): a job writes its packed artifacts and `outbox.json` under `PUTNAMI_PUBLICATION_OUTBOX`; the engine refuses a size or digest the descriptor does not state, and uploads the bytes it hashed (`Outbox.ReadFile`); `Outbox.VerifyFile` streams the same check without holding the file in memory ([ADR a-publication-job-packs-and-the-engine-uploads](doc/adr/a-publication-job-packs-and-the-engine-uploads.md))
- Registry uploaders that take the bearer as an argument and send it only to the registry they were given: the managed npm PUT (`npmpublish`), the gomod-write upload (`gomodpublish`), the put-write upload of archive, config, migration, doc and deployment members (`putpublish`), and `oci.PushLayout`; each reuses a version already published at the same digest, and every request that is safe to send again retries a transient registry failure, at most 4 attempts in all ([put-write retries](../../protocols/put/README.md#retries)): the Put blob upload, publish and manifest read; the gomod blob upload, the version PUT that accepts an existing version, and the verification downloads; and the npm probes and the npm PUT, which `Publish` sends again only after a probe finds no version
- Publication upload (`publicationupload`): `Upload` uploads one outbox member its caller read and checked, to the registry its caller resolved, with the uploader of its ecosystem; it reads only the files the member's entries name, never `outbox.json`, and asks its caller for the bearer of that registry before each request, so an upload that outlasts one bearer sends the renewed one; with `AdoptPublished`, a put or archive version the registry already holds with another manifest is adopted (`Result.Adopted`) instead of refused. `oci.PushLayoutFrom` takes the same per-request bearer source
- Spec-verification fragment merge (`specreport`): the shared adapter half of the executable-spec gate — bounded fragment reads, project attribution, strict-wire validation, and the proofs each test job writes in `putnami-evidence.jsonl`
- The tree fingerprint (`treefingerprint`): the digest of a worktree's exact state that `putnami tree fingerprint` prints and a recorded session carries, computed by the one implementation the CLI runs

## Lifecycle primitives

The orchestrator consumes exactly **three** generic lifecycle surfaces from an
extension, and no fourth. They are what replaced the CLI's built-in knowledge of
languages, toolchains, project markers and test databases. The normative
contract is [`protocols/extension/doc/07-lifecycles.md`](../../protocols/extension/doc/07-lifecycles.md);
the author's-eye version, with the CLI-side behavior, is
[`protocols/extension/doc/07-lifecycles.md`](../../protocols/extension/doc/07-lifecycles.md).

| Primitive | Manifest | SDK support |
|-----------|----------|-------------|
| Runtime preparation | `runtime.executable`, `runtime.prepare` | `runtimeinfo.Handle` or `runtimeinfo.HandleFromManifest` answers the `__putnami runtime-info` handshake; `manifest` validates the declaration at build time |
| Workspace adapter | `workspace.markers`, `.inputs`, `.excludes`, `.syncTask`, `.installInputs`, `.language` | `ServeProbe` in `go.putnami.dev/protocol/workspace` serves `__putnami workspace-probe`; project-level `watchedFiles` may include provider-owned workspace-root invalidation inputs without changing the v1 wire shape |
| Invocation-scoped sensitive outputs | `declares.outputs` (`scope: "invocation"`, `sensitive`), `runOn: "finally"` + `finalizes` | `dbtestenv` is the reference implementation — provisioning, the non-secret lease, orphan reaping after `SIGKILL`, and the `sensitive` binding artifact a consumer reads with `BindingFrom` |

The `tscscript` package states when a `package.json` build script runs the
TypeScript compiler alone (`tsc`, `tsc -b` or `tsc -p` with at most one
config, plus `--pretty` or `--verbose`), and the config `tsc -p` compiles for
a project with no build script.
`@putnami/typescript` compiles such a project with that `tsc`, and the Nx and
Turborepo imports move such a build to it, so the three read one rule.

The `goembed` package supplies the shared Go directive parser and target
resolver used by Go module packaging and by the Go extension's answer for its
`go-embed:build` / `go-embed:test` input selectors. It scans potentially buildable source
files across platforms, resolves quoted, directory and `all:` patterns to
regular assets, and rejects missing, unsafe or cross-module targets. The CLI
hashes the lexical sources, source referents and assets the answer lists as raw bytes; the package itself has no cache or job side
effects. A symlinked `.go` source is read when a relative link points directly to a regular
file inside the same Go module. Its directives resolve from the link's package
directory. The source target is also a task input, so an ignored target travels
in a remote snapshot. Absolute, broken, chained, escaping and irregular source links
fail; directory symlinks are not traversed.
The source scan uses Go's actual leading build comments, so text inside a
`/* ... */` comment cannot exclude a buildable source. Legacy `// +build`
lines need the blank separator before the package clause. Ordinary subpackages
under `out`, `dist` or `node_modules` are scanned. For a portable CLI run,
ignored semantic inputs in lifecycle-owned paths or declared generated outputs
are refused when the native snapshot would omit them; tracked and non-ignored
files at those paths remain capturable.
See [Go embed source inputs](doc/10-go-embed-inputs.md) for the reader API and
portable boundary.

Beside them, an extension that keeps a machine-global cache owns it end to end:
core hands it `extension.cacheRoot` and dispatches the reserved hidden commands
`cache-clean` and `cache-gc` to it. `cachepolicy` supplies the neutral half —
recency sort, low watermark, grace window, cross-process collector lock, and the
freed-bytes summary — while the extension supplies only what one of its cache
entries *is*.

## OCI image identity

Published release-set coordinates retain the full native repository path,
excluding only the registry host. For `oci.example.com/team/app`, the coordinate
is `team/app`, including when `team` is part of `registries.oci.publish`. The
namespace is required for native authorization and channel-tag projection.

Native image publication reports a `published-member` only after the pushed
or reused digest is verified. The member uses the exact version from its native
release-set plan. The same selected member binds the managed repository
namespace to the task's typed project identity, even when the workspace and
release-set namespaces differ. A configured registry must agree with that
member. The version identifies publication evidence and does not authorize a
tag write. Through the native private broker, image publication
writes only the immutable digest, leaving channel projection to the release.
A dry run pushes nothing and reports a `member-probe` event per image instead.
See [OCI publication evidence](doc/09-oci-publication.md) for the producer contract.

`oci.NewImagePlan` computes the v2 content identity and reusable layer keys from
explicit SHA-256 source fingerprints plus a pinned compression identity. Pass
the same plan to `oci.AssemblePlanToLayout`; this avoids rediscovering every
layer fingerprint after the content tag is known. A trusted producer may hand
raw-byte fingerprints through `PlanOptions.TrustedFingerprints`, while cache
misses still verify those bytes during layer construction.

V2 intentionally rolls content hashes once after upgrade; tag shape, image
bytes, self-contained layouts, and Docker fallback behavior are unchanged. No
workspace configuration migration is required, and v1 cache entries safely
become misses.

## Installation

Add to your extension's `go.mod`:

```
require go.putnami.dev/sdk/extension v0.0.0
replace go.putnami.dev/sdk/extension => ../../tooling/extension-sdk
```

## Quick Start

```go
package main

import (
    "go.putnami.dev/sdk/extension/cli"
    pctx "go.putnami.dev/sdk/extension/context"
    "go.putnami.dev/sdk/extension/exec"
    "go.putnami.dev/sdk/extension/jsonl"
)

func main() {
    cli.RunSubcommand(map[string]cli.JobFunc{
        "build": buildJob,
        "test":  testJob,
    })
}

func buildJob(ctx *pctx.Context, emit *jsonl.Emitter, args []string) (string, map[string]any, error) {
    flags := cli.ParseFlags(args)
    target := cli.FlagString(flags, "target", "linux/amd64")

    emit.PhaseStart("compile")
    result, err := exec.Run("go", []string{"build", "-o", "app", "."}, exec.Dir(ctx.Project.FullPath))
    if err != nil {
        emit.PhaseEnd("compile", "failed")
        return "FAILED", nil, err
    }
    if !result.Success {
        emit.Diagnostic("error", result.Stderr, "", 0)
        emit.PhaseEnd("compile", "failed")
        return "FAILED", nil, nil
    }
    emit.Metric("target", target, "")
    emit.PhaseEnd("compile", "success")
    return "OK", map[string]any{"target": target}, nil
}

func testJob(ctx *pctx.Context, emit *jsonl.Emitter, args []string) (string, map[string]any, error) {
    emit.PhaseStart("test")
    result, err := exec.Run("go", []string{"test", "./..."}, exec.Dir(ctx.Project.FullPath))
    if err != nil {
        emit.PhaseEnd("test", "failed")
        return "FAILED", nil, err
    }
    if result.Success {
        emit.PhaseEnd("test", "success")
        return "OK", nil, nil
    }
    emit.PhaseEnd("test", "failed")
    return "FAILED", nil, nil
}
```

## Documentation

- **[JSONL Emitter](doc/01-jsonl-emitter.md)** — Structured event emission for the orchestrator protocol
- **[Job Context](doc/02-context.md)** — Typed access to workspace, project, and job metadata
- **[CLI Runner & Flags](doc/03-cli.md)** — Job lifecycle management and flag parsing
- **[Subprocess Execution](doc/04-exec.md)** — Run external commands with options
- **[Manifest Authoring](doc/05-manifest.md)** — Build a validated `putnami.extension.json`, including v3 task declarations and command groups
- **[Host Platform Identity](doc/06-hostenv.md)** — The variables a test subprocess must not inherit from its harness host, and why
- **[Result Envelopes](doc/07-result-envelope.md)** — Emit the CLI's own result document from an interactive extension subcommand
- **[Domain Manifest Authoring](doc/08-architecture-manifest.md)** — Build a validated `putnami.architecture.json` (ARC/DARC) and pin a committed one to its authoring
- **[OCI Publication Evidence](doc/09-oci-publication.md)** — Report verified image members using the native plan's identity, with digest-only private publication
- **[Host RPC](doc/11-host-rpc.md)** — What an interactive extension subcommand can call in the CLI that started it, and how
- **[Lifecycle Primitives](../../protocols/extension/doc/07-lifecycles.md)** — Runtime preparation, workspace adapters, and invocation-scoped sensitive outputs with finalizers and crash recovery (normative contract)

## API Overview

| Package | Key Exports | Description |
|---------|-------------|-------------|
| `jsonl` | `New`, `Emitter`, `ForwardPipe`, `ForwardLine`, `MapSeverity` | JSONL protocol v1 emitter. `Emitter.Observe(fn)` hands `fn` the message of every log and diagnostic event, so a job wrapper can read the failure text a job reports |
| `context` | `Parse`, `Context`, `Params` | Job context deserialization |
| `cli` | `Run`, `RunSubcommand`, `JobFunc`, `ParseFlags`, `FlagString`, `FlagBool`, `FlagInt` | Job entry point and flags |
| `exec` | `Run`, `Result`, `Dir`, `Env`, `UnsetEnv`, `Timeout`, `WithContext`, `Stdin` | Subprocess execution |
| `hostenv` | `PlatformIdentityVars`, `IsPlatformIdentity`, `ScrubPlatformIdentity`, `JobVars`, `ScrubJobVars` | The single list of environment variables a managed runtime injects to describe its own deployment (`K_SERVICE`, `GAE_*`, `AWS_LAMBDA_*`, …), and the scrub a test harness applies so a test process cannot mistake the identity of the machine that launched it for its own. Deployment identity only — credentials, endpoints and project/region selectors are deliberately preserved |
| `manifest` | `New`, `Builder`, `Build`, `WriteFile`, `Validate`, `Declares`, `File`, `Directory`, `Effects`, `CommandGroup`, `Subcommand`, `Runs`, `Interactive`, `GroupFlag` | Manifest authoring with protocol validation at build time |
| `architecture` | `NewDomain`, `Builder`, `Build`, `CanonicalBytes`, `Validate`, `Pin`, `Reference`, `Query`, `Snapshot`, `Command`, `Projection`, `Bind` | ARC/DARC domain-manifest authoring with protocol validation at build time (the protocol is preview) |
| `resultv2` | `Emit`, `Envelope`, `Path` | The CLI's result envelope, written by an interactive extension subcommand. The subprocess inherits stdout and nothing wraps it, so the bytes must be the ones a built-in structured command writes — including the rule that `--output=json` stays indented and only the *handler* is switched to jsonl |
| `runtimeinfo` | `Handle`, `HandleFromManifest`, `ManifestVersion`, `ExecutableVersion`, `Write` | Strict extension identity, platform, CLI-contract, runtime-protocol, and ABI handshake. The CLI refuses a runtime whose reported version differs from the version it loaded for the extension. `Handle` reports a version the runtime carries, such as one stamped at link time. `HandleFromManifest` reports the version of the manifest that declares the runtime, so a runtime built without a version is the same bytes at every version its packager stamps. That manifest is the nearest `putnami.extension.json` above the running executable: its `runtime.executable` must be the same file, and its `name`, when it has one, must be the extension. `ManifestVersion` is that lookup, and it answers `""` when no such manifest exists, as for a prepared workspace runtime. `ExecutableVersion` is that lookup for the running executable, for a runtime that needs its version outside the handshake. The cache key leaves the version out, so a cached task should not write it into its output. An extension whose loaded version comes from another file, such as a `package.json`, keeps `Handle` |
| `registrycred` | `ResolveToken`, `ResolveTokenWithCLI`, `EnsureNativeCredential`, `MaterializeNativeCredential`, `EngineAnswer`, `Outcome` | Cloud-neutral registry credential seam, keyed by HOST and nothing else. `ResolveToken` returns a bare bearer; `ResolveTokenWithCLI(ctx, host, executable)` uses the calling CLI's explicit absolute executable for private-pin bootstrap without changing the parent's launcher policy or consulting PATH. `EnsureNativeCredential` asks the cloud to write the host's native credential file before an install runs a package manager, and starts no CLI while the answer the engine handed the job in `PUTNAMI_NATIVE_REGISTRY_CREDENTIALS` holds for that host. `MaterializeNativeCredential` is the call the engine makes once per host and per window, and `EngineAnswer` the entry it hands the job. `HoldWarning(host, message)` keeps the warning it returns, and `ReportRefusal(evidence, log)` logs the held warnings of the hosts a 401 or 403 in the evidence names, once, so a missing credential is reported only when a registry refuses a request. CLI-spawned extensions call back through the advertised absolute CLI executable |
| `dockerpublish` / `oci` | `Publish`, `PushContent`, `PushContentWithDigest`, `PushOptions` | Content-addressed image publication, one manifest existence check per image. Managed private runs may supply an invocation-owned numeric-loopback OCI broker; transport changes only for that call and published references remain canonical. |
| `recorded` | `HTTP`, `Response`, `NewServer`, `Server`, `Command`, `Exchange`, `Executable`, `Branch` | Test support for production boundaries: serves an HTTP response recorded with `curl -si --http1.1`, and replays a command's recorded stdout, stderr and exit status as an executable. A test that guards a registry, a credential command or another external boundary answers with what production sent instead of an authored stub; see the CLI's [testing at production boundaries](recorded/recorded.go) |
| `memberprobe` | `Subject`, `Emit`, `Decode`, `ProbeArchive`, `NewHTTPClient`, `Redact`, `Endpoint`, `StagedReason`, `ReasonNoArtifact`, `ReasonOtherDigest` | The dry-run half of a publication. A publisher asks its registry, with GET or HEAD only, whether it already holds a member at the version the real publish would write, and reports one `member-probe` event: `absent`, `identical`, `tag-move`, `conflict` or `unverified`. `Subject` owns the verdict rules and the wording of a reason, `Subject.HeldWith` takes the reason that says what the real publish does with another digest, `Subject.HeldTag` is the verdict of a version tag an OCI publish moves, `Subject.Staged` makes an `identical` verdict name the artifact an earlier package staged (`StagedReason`), `Emit` writes the event and `Decode` reads it through the protocol's strict parser. `ProbeArchive` asks the put registry about one archive with a single HEAD. The job still succeeds; the orchestrator fails the dry run. |
| `privatebroker` | `FromEnv`, `Parse`, `Endpoint` | Reads the invocation-owned numeric-loopback publication broker a native publication run exports per registry kind (`PUTNAMI_REGISTRY_<KIND>_URL`). Absent means the direct path, a remote HTTPS value is Cloud compatibility input and is ignored, a malformed loopback value fails closed. `dockerpublish`, the Go module publisher, and the npm publisher share it so every managed publication asks the credential seam about the broker host. |
| `hostrpc` | `Dial`, `Connect`, `Client`, `NoHostError` | The client an interactive extension subcommand calls the CLI that started it with, over the host RPC channel that launch opened: `Hello`, `CallCollaboration` (the envelope `putnami <contract> <operation> --output=json` prints), `VerificationReport`, `WorkspaceOwners` (the projects that own each path), `WorkspaceProbe` (the projects and edges the workspace probes declare, also outside a workspace) and `VersionLines` (the workspace's version lines as the core computes them). `Dial` returns a `*NoHostError` that names the missing variables when the process received no channel. See [Host RPC](doc/11-host-rpc.md) |
| `scratch` | `New`, `NewIn`, `Dir`, `Sweep`, `Namespace`, `OwnerLockName`, `UnownedGrace` | Temporary directories that outlive their creator by at most one run. `NewIn` creates one under another root than the temporary directory, for a path that must stay short, such as a Unix socket's, and sweeps that root. `New` holds an exclusive `filelock` lock on an owner lock file inside the directory until `Dir.Remove`; the operating system releases it when the creator dies, however it dies. `New` also starts, at most every ten minutes per process and prefix, a background sweep that removes every `putnami-` directory under the temporary directory whose owner lock is free, whatever its creator, and the directories without a valid lock whose name starts with its prefix once they are older than `UnownedGrace`. The lock file records its directory's name, so a copied directory is never mistaken for a dead one. The directory holds the hidden owner lock file, and the `Dir` must stay reachable until `Remove`. Use it wherever cleanup is a `defer` or runs after `m.Run()`: a `go test -timeout` panic, a canceled session or a SIGKILL skips both |
| `chromium` | `Find`, `Launch`, `Connect`, `Browser`, `Tab`, `Event`, `CallError`, `ErrNotFound`, `EnvBrowser` | Drives a headless Chromium over the DevTools pipe: the browser reads calls on descriptor 3 and writes answers and events on descriptor 4, one JSON message and a NUL byte each, so it needs no port and no library. `Find` takes an explicit path, then `PUTNAMI_BROWSER`, then a Playwright or macOS install, then PATH. `Launch` starts the browser with a fresh `scratch` profile that `Close` removes. `Browser.Call` sends a call and wraps a browser's error answer in a `*CallError`, `Browser.Listen` receives every event, and `NewTab` opens a blank page attached in flat mode. `Connect` speaks over a pipe pair the caller holds, such as a scripted peer in a test. `@putnami/contributor`'s screenshots and the browser test of `putnami serve` use it |
| `filelock` | `Acquire`, `Lock`, `OpenFile`, `LockFile`, `UnlockFile`, `RemoveDir`, `RemoveDirLocks`, `ErrBusy`, `ErrDirectory`, `Inheritable`, `NoFollow`, `SyncDir` | The cross-process advisory file lock the CLI, the SDK and the extensions share: shared or exclusive, released by the operating system when its holder dies, and never covering the file's content. `flock(2)` on Unix; on Windows, `LockFileEx` on one byte at offset 2^62 through a handle that lets its holder rename the lock file. Only Unix passes a held lock to a child process (`Inheritable`); a platform without an implementation does not compile. `SyncDir` makes a holder's replacing rename durable; on Windows it has nothing to flush. `RemoveDir` removes the directory that holds a lock file its caller holds: every other entry under the lock, then the release, then the lock file, because Windows 10 before version 1809 cannot remove a directory that holds an open file. `RemoveDirLocks` does the same for a directory that holds several lock files |
| `dirlink` | `Create`, `Replace`, `IsLink`, `Resolve` | The directory links Putnami writes: a symbolic link on Unix, a directory junction on Windows, which a standard user creates without Developer Mode. A junction stores an absolute path, so a relative target resolves against the link's directory there. `Replace` renames a staged link over the old one on Unix; on Windows it removes and recreates the link under an exclusive `filelock` lock on `<link>.lock`, and replaces an empty directory, which is what a junction create stopped between its two steps leaves. Readers use `IsLink` and `Resolve` where they would test `fs.ModeSymlink` or call `filepath.EvalSymlinks`: since Go 1.23 a junction reports `fs.ModeIrregular`, and `EvalSymlinks` does not follow it |
| `envkeys` | `Keys`, `Host` | Matches process environment entries (`NAME=value`) by variable name, the one rule the CLI and the extensions share: exactly on Unix, and by upper case on Windows, where the system block spells PATH as `Path`. `Value`, `Has`, `Last`, `Remove` and `Set` read and edit an entry list; `Canonical` is the key a map-backed environment stores a name under |
| `cpubudget` | `Env`, `Get`, `In`, `Parse`, `Threads`, `ThreadsIn`, `Bind`, `Vars` | The CPU budget the scheduler grants a job (`PUTNAMI_CPU_BUDGET`), bound to the controls of the tools the job starts. `Bind` and `Vars` set a tool's thread variable, such as `RAYON_NUM_THREADS` or `CARGO_BUILD_JOBS`, to the budget unless the operator set it; without a budget they set none. `Threads` is the value a flag takes: the budget, else GOMAXPROCS |
| `sourcebinding` | `Record`, `RecordThrough`, `DigestFile`, `FileMode`, `HostStatsExecBit`, `RunGit` | The source-v1 record one git-enumerated path contributes to a project's source binding (`go.putnami.dev/protocol/capabilities`): its project-relative slash path, its mode and the digest of its working bytes, link target or visible gitlink commit. The CLI and the SDD extension both read it here, because a binding one computes is compared with a binding the other recorded, possibly on another host. Where the host stores no executable bit (Windows), a tracked file takes it from the mode git records. `RecordThrough` takes a regular file's SHA-256 from a `DigestFile` its caller passes, such as the CLI's file index, and gives the record a read gives |
| `ownerperm` | `Restrict`, `OwnerOnly` | Restricts a private file or directory to its owner. On Unix the permission bits do it; on Windows, where `os.Chmod` only toggles read-only, `Restrict` also writes a protected DACL (access control list) that grants the current user full control and nobody else, and that a directory passes on to what is created in it |
| `robustio` | `Rename`, `Remove`, `WriteFile`, `WriteError`, `Op` | `os.Rename` and `os.Remove` that retry for up to two seconds on Windows while the call fails with `ERROR_ACCESS_DENIED` or `ERROR_SHARING_VIOLATION`: a reader, an antivirus scanner or the indexer holds the file without sharing delete access. Unix renames and removes once. They follow `cmd/go`'s internal `robustio`. `WriteFile` replaces a file through a temporary file in its directory, given the mode you pass whatever the umask, and that `Rename`, so a reader sees the previous file or the new one, never a part. With a directory sync function, it syncs the file before the rename and the directory after it; a `WriteError` names the failed step and reports whether the new content landed |
| `collabhelper` | `Bounded`, `OneLine`, `BoundedBody`, `BoundedLabels`, `SameSet`, `Digest`, `Timestamp`, `DisplayURL`, `Backoff`, `ReconcilePause`, `Redact`, `RedactedMarker`, `ValidHost`, `LoopbackOverride`, `FollowReadsOnSameHost` | What the GitHub, Jira and Linear collaboration providers share: answer text cut to the contract's bounds, label sets, a content digest, the pauses between retries and reconciliations, credential redaction, the host and loopback-override checks of an endpoint, and a redirect policy that follows reads on the same host only. It imports no protocol: the caller passes the contract's limits |
| `pinnedarchive` | `Install`, `Download`, `Extract`, `WithoutCredentials`, `Pin`, `Format`, `TarGz`, `Zip`, `Options`, `Limits`, `DefaultLimits`, `ErrNoDigest`, `ErrDigestMismatch`, `ErrUnsafeEntry`, `ErrTooLarge`, `ErrIncomplete`, `ReadAdvertisedIntegrity`, `NormalizeIntegrity` | Installs a directory from an archive pinned by its SHA-256, such as a toolchain a workspace lock names. A pin without a valid digest is refused before any network access, and an archive whose digest differs is refused before extraction. Extraction writes regular files and directories only, through an `os.Root`: a link, a device, an absolute name, a `..` climb, a backslash or a colon refuses the whole archive, identically on every platform. Installers of one destination exclude each other with a `filelock` lock on `<dest>.lock`, and the destination appears only through the final rename of a complete staging directory, which `robustio` retries while an antivirus scanner holds a new file on Windows. `Install` removes only a destination that is not a complete install: one that a writer outside the lock publishes during the download is kept. `Options.Prepare` shapes the staging directory after the extraction and before `Complete` judges it, for an archive that nests its content under a directory of its own; its error refuses the install. `WithoutCredentials` removes the userinfo of a pin's URL and returns a client that sends it as Basic authentication to that URL's scheme and host only, so no log line and no error names the credentials. `ReadAdvertisedIntegrity` reads the SHA-256 a registry advertises for an archive it serves, and `NormalizeIntegrity` turns it into plain lowercase hex |
| `putnamihome` | `Resolve`, `ToolchainRoot`, `IsToolchainInstall`, `UserHomeEnv`, `Env`, `DirName`, `ToolchainsDirName` | The Putnami home of an extension job, as the CLI resolves it for the `putnami-home` candidates of a runtime toolchain: `PUTNAMI_HOME`, else `.putnami` under the user's home directory, else `.putnami` under the workspace root. `ToolchainRoot` is the directory that holds the releases of one toolchain, `toolchains/<name>`, one `<name>-<version>` directory each, shared by every workspace of the machine. `IsToolchainInstall` recognizes such a release directory by its place and name. The CLI installs there each toolchain release the workspace lock pins, and the Go, TypeScript and Python extensions run Go, Bun and uv from there |
| `uvtoolchain` | `ReadDeclaration`, `ReadWorkspaceDeclaration`, `Declaration`, `Pyproject`, `ExactRelease`, `ArchiveFor`, `Archive`, `Platforms`, `PlatformDigests`, `ReleaseURL`, `ChecksumsURL`, `ChecksumsFile`, `IsRelease`, `Supported`, `MinimumVersion`, `DefaultVersion`, `DefaultIntegrities` | What the Python extension knows about uv releases. `ReadDeclaration` reads the `required-version` of the `[tool.uv]` table of a `pyproject.toml`: whether it is set, and the one release an exact value (`==X.Y.Z`, or a bare `X.Y.Z`) names. It also names uv settings written as a dotted key or an inline table, which it does not read. `Declaration.Problem` says why a declaration names no release Putnami can pin and run, and names the declaration to write. `PlatformDigests` reads the SHA-256 of each platform's archive from a release's `sha256.sum`; the digests of `DefaultVersion` ship with Putnami and are tested against a committed copy of that file. `ArchiveFor` names the archive a release publishes for a platform: the musl build on Linux, a `.zip` on Windows. `Supported` refuses a release older than `MinimumVersion`, 0.11.8, the first whose `uv self version --short` prints its release alone, which the exact version probe of a runtime toolchain needs. The Python extension answers the uv pin and selects uv with it |
| `treearchive` | `CopyTree`, `WriteTarGz`, `LinkError` | Stages a directory tree and packs it into a `.tar.gz` without starting a process, so packaging works on Windows, where neither `cp` nor a POSIX `tar` is guaranteed. A tree holds directories and regular files only: a symbolic link or a Windows junction fails with a `*LinkError` naming it and its target, and any other special file fails by name. The archive depends only on the tree's paths, contents and execute bits: `filepath.WalkDir` order, relative slash names, epoch timestamps, uid and gid 0 without names, 0755 for a directory or an executable file and 0644 otherwise, and a gzip header without name or time. The CLI's `putnami templates package` and the scaffold extension's template packager share it |
| `cachepolicy` | `Collect`, `SelectVictims`, `Entry`, `Options`, `Result`, `RemoveTree`, `TreeSize`, `PruneEmptyDirs`, `WriteSummary`, `Acquire` | Neutral eviction/GC helpers for an extension-owned machine cache: budget arithmetic, grace windows, the cross-process collector lock, and the freed-bytes summary the reserved `cache-clean` / `cache-gc` commands report through |
| `infraagg` | `Job`, `DeploymentJob`, `Aggregate`, `Deployment`, `AggregatedManifestFile`, `RuntimeDefaultsFile`, `DeploymentFile`, `DeploymentPath`, `Options`, `Result`, `Outcome`, `IsWorkload`, `RemoveAggregatedManifest` | Neutral half of extension-owned infra aggregation: dependency-closure merge, overrides, authored-over-default runtime precedence, and the atomic write of `<workload>/.gen/requirements.json`. A language extension registers `Job(...)` as its `build~infra` task and supplies only its own runtime compatibility. `Job` reports OK only when it wrote the manifest, SKIP for a library and a workload that declares nothing, and FAILED for a failed write or removal, so a task that declares `AggregatedManifestFile` and `RuntimeDefaultsFile` as optional outputs that declare `emptied` caches a skip as their absence and a hit reproduces exactly what the run left. It registers `DeploymentJob(...)`, with the same options, as its `package~deployment` task: the same aggregate in the canonical bytes of `infra.MarshalDeployment`, written to `<workload>/.gen/deployment.json` as the payload of a release-set member of kind `deployment`. A library, or a workload whose aggregate is invalid, gets no declaration, and a stale one is removed |
| `docslinks` | `Job`, `Inputs`, `ExtensionPins`, `Param`, `Code`, `CheckProject`, `Check`, `WorkspaceDocuments`, `ProjectDocuments`, `AnchoredTargets`, `NewReader`, `Reader`, `Emit`, `Anchors`, `Slug`, `Finding` | The documentation link check: every relative link and anchor in a project's README.md files and doc/ trees must resolve, with the case on disk and GitHub's anchor rule. Inside a Git work tree it reads the candidate cut, so a task that runs it is cached on the input `git:**`. The shipped language extensions run no link check; the workspace's is the SDD extension's `docs-links-validate`, which reads every document of the workspace through one `Reader` and lists the Markdown files an anchored link names with `AnchoredTargets`. `Job` and `Inputs` remain for another extension that wants a link check of its own. See [`docslinks/README.md`](docslinks/README.md) |
| `gitcandidate` | `Open`, `Paths`, `Tree`, `Kind` | The worktree as a `git:` cache input keys it: the paths `git ls-files --cached --others --exclude-standard` lists that exist, a regular file by its bytes and its executable bit, read where a source binding reads it, and a symbolic link by its target text. A task cached on `git:**` reads through a `Tree`, so it reads nothing the key does not hold: an ignored file, an empty directory and a link out of the cut do not exist for it. `Tree.Fingerprint` digests what the key reads, for a test that proves a verdict moves only with its key, and fails where the key has none: on a submodule and on an unmerged path. Outside a Git work tree `Open` returns no tree, and the caller reads the disk. Its git calls run with `gitread.RepositoryEnvironment`, as the CLI's key listing does: `GIT_DIR`, `GIT_INDEX_FILE` and the `GIT_CONFIG*` variables do not change what it lists |
| `gitread` | `Run`, `RunCapture`, `RunCaptureEnv`, `RepositoryEnvironment`, `Executable`, `HeadSHA`, `ResolveCommit`, `CurrentBranch`, `CurrentBranchName`, `TrunkRef`, `RemoteDefaultBranch`, `TrunkFetchCommand`, `UpstreamRef`, `UpstreamIsSelfCounterpart`, `CommitsSince`, `CommitsBetween`, `IsShallow`, `Unmanaged`, `UnmanagedError`, `ValidRevisionArgument`, `ValidObjectID`, `SplitNUL`, `ParseStageEntry` | Runs git for the CLI and the extensions and reads what they all ask of a repository. Every call runs `Executable` (on macOS, the developer tools' git instead of the `/usr/bin/git` trampoline) with a 30-second timeout and an environment cleared of the variables that select another repository or inject configuration. `TrunkRef` asks the origin remote for its default branch when `origin/HEAD` is unset, once per process, through `RemoteDefaultBranch`: that call returns within about `RemoteDefaultTimeout` plus one second and asks for no credential on the terminal. A revision or object ID is validated before it reaches git. `Unmanaged` tells a directory outside every repository, and a host with no git program, from any other git failure, in one line that names what to run |
| `gittest` | `Environ`, `Env`, `Command`, `Run`, `ForeignMachine`, `Describe`, `AssertMachineIndependent`, `Repo`, `RepoFile`, `RepoContent`, `RepoMessage`, `Name`, `Email`, `DefaultBranch`, `ForeignName`, `ForeignEmail` | Runs the git of a test fixture without the caller's `GIT_` variables, global or system configuration, global ignore file or attributes file. `AssertMachineIndependent` builds a fixture on this machine and under a foreign identity, user configuration and global ignore file, and fails when the two repositories differ. `Repo` gives a test its own copy of a repository with one commit, which the test binary builds once and keeps in memory. Only tests and their helper packages import it |
| `dockertest` | `IsolateConfig`, `RequireIsolated` | Keeps a test binary from the Docker configuration of the machine that runs it. `IsolateConfig` points `DOCKER_CONFIG` at a directory that holds an empty `config.json`, so the default keychain runs no credential helper, and answers the function that restores the variable. Call it in the `TestMain` of a test binary that resolves registry credentials through the default keychain, even for a registry served on `127.0.0.1`: a developer's helper can block until the job timeout. `RequireIsolated`, called from a registry fixture, fails a test whose binary did not isolate the configuration. Only tests and their helper packages import it |
| `porttest` | `Refusing` | Gives a test a loopback address that refuses every connection: a socket bound to a port of `127.0.0.1` and never listening holds the port until the test ends, so no server of this or another process can take it. Use it where a test needs an address nothing answers, in place of a port a listener released. Only tests and their helper packages import it |
| `imageload` | `Run`, `Load` | Loads a packaged image into the local Docker daemon, for `package --docker-load`. `Run` is the job of the uncached `package-docker-load` task every stack that packages an image declares: it reads the manifest and the OCI layout the cached `package-docker` step recorded, or its cache hit restored, and loads the layout under each tag of the manifest. Without `--docker-load`, on a dry run, or for a project with no image, it loads nothing. `Load` loads one layout under its tags, each `docker` call bounded to five minutes |
| `imageload/imageloadtest` | `CheckManifest`, `Task` | Holds a stack manifest to the load contract: when its `package` command declares `--docker-load`, it runs `package-docker-load`, uncached, after every step that packages the image, and plans it exactly when one of those steps is planned, whatever the flag says: the job reads the flag. Only tests import it |
| `treefingerprint` | `Compute`, `Tree` | The tree fingerprint: one SHA-256 over HEAD, the bytes on disk at every tracked path that differs from it, recursing through checked-out submodules, and every untracked non-ignored file, in the versioned stream the CLI protocol documents ([Gated tree fingerprint](../../protocols/cli/doc/02-result-v2.md#gated-tree-fingerprint)). `putnami tree fingerprint` prints it, a recorded session carries it, and `qualify` and `change verify` compare it, so an extension that compares a fingerprint computes it here. Git runs without the variables that select another repository or inject configuration. Outside a worktree, or in a repository without a commit, `Compute` returns an error |
| `attribution` | `Kind`, `Find`, `Names`, `Strip`, `Line`, `GeneratedFooter`, `CoAuthorTrailer`, `SessionLink` | The lines of a text that sign it in the name of a coding agent, in three forms: "Generated by" or "Generated with" followed by an agent's name, a `Co-Authored-By` trailer whose name or address is an agent's, and a link to an agent's session or the trailer that carries one. Agent names match as whole words, regardless of case; a path such as `.claude/` and a human co-author are no signature. `Strip` removes each such line and the blank lines it leaves behind. The `agent-attribution` step of `validate` and `change finalize` read the same forms here |
| `treefacts` | `From`, `Facts`, `RepositoryState` | The tree facts a job reads: the directories Git ignores entirely, the paths the index tracks, the repository state and the project's release baseline. A task declares each as a runtime input, and `Facts` answers from the job context's `tree` member, the value the task's cache key holds, without starting Git. A question the member does not cover is asked of Git, as before the member existed; the release baseline has no such fallback |
| `linetag` | `CompareVersions`, `LastRelease`, `Release`, `Version`, `Open`, `Tags`, `TagObject` | The last release of a version line, read from git: the highest tag that `HEAD` reaches and that renders the line's tag pattern with a `MAJOR.MINOR.PATCH` version. A tag with the line's prefix that is not a release version is never the last release, and an older release that a merged branch carries never replaces a later one. `Version` reads the release version of one tag, and `CompareVersions` orders two release versions. The version bump of the CLI and the API check of `validate` read the same release here. `Open` returns the `Tags` of a repository, read once for every line; its `Head`, `HasTags`, `Snapshot` and `Merged` expose those reads, which the CLI's release record witnesses |
| `genresult` | `Relativize`, `RelativizeList`, `RelativizePath`, `Resolve`, `ResolvePath` | The one rule both language runtimes apply to `.gen/generate-result.json`: every path it serializes is project-relative and slash-separated, so the manifest — a cached artifact restored into other worktrees, machines and CI runners — never depends on where the checkout lives. Producers keep absolute paths in memory and relativize at the boundary; consumers resolve against the project root, and a value that is already absolute (a manifest predating this rule) resolves to itself |
| `dbtestenv` | `UpJob`, `DownJob`, `Up`, `Down`, `ResolveMode`, `ClosureDatabases`, `SynthesizeBinding`, `TestPolicy`, `BindingFrom`, `ReadLease`, `Lease`, `Provider`, `SelectProvider`, `Provisioner`, `NewProvisioner`, `DockerAvailable`, `ProvidedServer`, `NewProvidedServer` | Extension-owned database test environments: the `auto`/`require`/`skip` policy, the dependency-closure datasource merge, and the invocation-scoped `sensitive` binding artifact a test task reads through `BindingFrom`. Two providers sit behind the same task — a digest-keyed Postgres container this run owns (reuse, stale reaping, `--infra-down` teardown), and a server the pipeline started and named in `PUTNAMI_TEST_PG_URL`, which is what gives a CI run per-project environments instead of one injected workspace union. A language extension registers `UpJob()`/`DownJob()` as a `finalizes` producer/finalizer pair on its `test` pipeline; see [`dbtestenv/README.md`](dbtestenv/README.md) |
| `procstat` | `Run`, `Output`, `CombinedOutput`, `Start`, `Wait`, `Started`, `Exited`, `Classify`, `GitSubcommand`, `Take`, `SelfCPU`, `ChildrenCPU`, `Absorb`, `TakeReported` | Counts the processes this process starts by kind (`job`, `batch`, `control`, `cli`, `git`, `other`), the CPU of those that exited, and git calls by subcommand. `cli.Run` reports the ledger and the job process's own CPU in its result under `processReport`, and the CLI sums those reports into the run's orchestration report. Start a process through the wrappers, or record it with `Started` and `Exited`, so the count stays exact |
| `proctree` | `New`, `Tree`, `Stop`, `Relay`, `StartDetached`, `TerminateGroup`, `KillGroup`, `GroupAlive`, `ProcessAlive`, `StartTime` | Starts a child as the root of its own process tree and stops the tree as a whole, the same way on every OS the CLI and the extensions ship for: a process group (`Setpgid`, SIGTERM then SIGKILL) on Unix; on Windows a console process group (CTRL_BREAK_EVENT) inside a Job Object with `KILL_ON_JOB_CLOSE` (`TerminateJobObject`), which the child joins before its first instruction. Windows ends a job's processes asynchronously, so `Tree.Close` there returns once every process it ended has exited, within five seconds. `Stop` bounds a stop request by a grace period and kills at once when the request could not be sent. `StartDetached` starts a process that outlives every tree its caller runs in. `StartTime` reads a process's start time, which stays fixed for its life, so a pid that a later process reuses reads differently |
| `procguard` | `DenyInspection` | Keeps a process that holds a credential out of reach of the other processes its user runs. On Linux it marks the process non-dumpable (`prctl(PR_SET_DUMPABLE, 0)`): a process of the same user without `CAP_SYS_PTRACE` can no longer read its `/proc/<pid>/environ` or `/proc/<pid>/mem`, list its descriptors or attach with `ptrace`. The flag resets when a process executes a program, so a child is inspectable again: pass it no credential. Elsewhere it does nothing: macOS lets a process of the same user read another one's arguments and environment whatever the target does, so keep a credential out of both on every OS |

## Support and contract

`putnami-extension-sdk` is a public, documented, maintained package classified
`stable` in the workspace [support catalog](../../putnami.support.json). The
[extension-authoring specification](specs/extension-authoring.json) states the
observable promise, and an accepted decision explains the durable choice
behind it:

- [a provisioned secret lives in exactly one artifact](doc/adr/a-secret-lives-in-one-artifact.md).

The contract covers the emitter's log forwarding, build-time manifest validation
with a non-aliasing builder, subprocess control, the host-identity variable
list, checkout-independent generation paths, the machine-cache eviction policy,
credential confinement and test-environment mode selection, neutral infra
aggregation, the single writer of the package→publish metadata index, and the
tree fingerprint. The wire contracts
themselves belong to [`protocols/extension`](../../protocols/extension),
[`protocols/job`](../../protocols/job) and
[`protocols/runtime`](../../protocols/runtime); this module is the Go authoring
library over them, and there is no authoring SDK for other languages. The
emitter's wire conformance is a requirement of the runtime protocol's feature,
`runtime/event-stream`, which the `jsonl` tests here prove.
Before v1.0.0, minor `0.x` releases may contain documented breaking changes —
see [RELEASE.md](../../RELEASE.md).

## Collaboration providers

An extension implements a collaboration contract (`tasks`, `proposals`,
`memory` or `missions`) by declaring it under `providers` in
`putnami.extension.json`, keyed by contract. A manifest with `providers`
requires CLI contract 19; `manifest.Builder.Provider` adds a declaration and
`Build` stamps the contract. The CLI starts the declared command for each
call: the process reads one `ProviderRequest` on stdin and writes one
`Response` on stdout. Both documents, and `Serve`, which answers one call
from a table of handlers, live in
[`go.putnami.dev/protocol/collaboration`](../../protocols/collaboration/README.md).

For Go extensions, route a dedicated binary subcommand to `collaboration.Serve`:

```go
if len(os.Args) > 1 && os.Args[1] == "provider" {
    if err := collaboration.Serve(context.Background(), os.Stdin, os.Stdout, handlers); err != nil {
        os.Exit(1)
    }
    return
}
```

The extension keeps outbound authentication and network calls; the CLI only
forwards the request and judges the response. A provider gets no host RPC
channel.

### Answering about the workspace

An operation that reports on the workspace declares `"workspaceSelection": true`
in its manifest entry. The CLI then resolves the view and puts it on the
request: `call.Request.WorkspaceProjects` is the complete resolved membership,
and `call.Request.Selection` is what the call's `projects`, `impacted` and
`baseline` arguments resolved to.

Do not re-derive either. Resolving `impacted` means diffing a baseline, mapping
changed paths to owners and walking the dependent graph; an extension that did
it would be a second definition of what the workspace contains. Refuse a request
that carries no `selection` rather than defaulting to the whole workspace: the
default answer is well-formed, plausible, and not the one that was asked for.

## Private OCI destination policy

When an invocation supplies a numeric-loopback `PUTNAMI_REGISTRY_OCI_URL`,
`dockerpublish` accepts only the managed OCI destination. External targets such
as `ghcr.io` are refused before network access; there is no direct-registry
fallback. The override applies to the invocation, so publish external images in
a separate invocation without this private override. This preserves the selected
transport and credential boundary for mixed image selections.

The policy covers every image publication, not only `image` projects: a Go or
TypeScript workload publishing `--docker` to the managed registry takes the same
loopback route. Under the broker the publisher asks the credential seam about
the broker host (the cloud answers it with the run's capability) and writes the
content by digest. The workload Docker path applies the version as its only
tag. A first-class `image` project writes only the digest; its planned member
version creates no tag. A daemon-built candidate without an OCI layout is
refused rather than pushed around the broker.

The same rule applies per registry kind through `privatebroker`: the Go module
publisher honours `PUTNAMI_REGISTRY_GOMOD_URL` (`/go`) and the npm publisher
honours `PUTNAMI_REGISTRY_NPM_URL` (`/npm`), each sending every registry request
to the broker and asking the credential seam about the broker host.
