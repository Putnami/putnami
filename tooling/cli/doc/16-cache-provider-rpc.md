# Cache-provider RPC

Status: **delegated remote cache**. This chapter records the design of the
out-of-process **cache provider**: the request/response protocol, the CLI session
harness that drives it, the capability/version gate, and the live scheduler
delegation path.

The former in-core HTTP remote-cache client has been removed. Core now owns the
local content-addressed store, cache-key policy, scheduling, materialization,
and the provider RPC harness; `@putnami/cloud` owns the server client,
credentials, and cloud-specific cache behaviour.

## Why a new subsystem

Extracting the remote cache into `@putnami/cloud` means core stops linking the
HTTP cache client and instead launches a provider subprocess and drives it. The
pieces to do that did not exist:

- `tooling/extension-sdk/jsonl` and `protocol/runtime` are a **one-way** event
  stream (job → core): no request framing, no correlation, no per-op timeout, no
  crash signal, no stdin command channel.
- `protocol/cache` (negotiate/store/commit/…) is the **HTTP** contract between
  the cache client and the cloud server — not a provider RPC.
- `internal/extension` discovery has **no** version check or capability probe,
  so "core and `@putnami/cloud` ship on the same release train" was an
  unenforceable assumption across two independently-versioned repositories.

The provider RPC is the bidirectional channel between core and the cloud-owned
cache client; the gate replaces the release-train assumption with a real check.

## Transport: hybrid (control over stdio, blobs through a shared exchange dir)

The control plane is **JSONL request/response over the subprocess's
stdin/stdout**: core writes one `ProviderRequest` per line to stdin and reads
one `ProviderResponse` per line from stdout. Every request carries a
monotonically increasing `id`; responses may return **out of order** (a
speculative prefetch must not block a restore), and a single reader goroutine
demultiplexes by `id`.

Large payloads never cross the pipe. A restore can materialize hundreds of tiny
files and an upload streams gzip blobs — putting those bytes on a JSONL line
would mean multi-megabyte lines and double-buffering. Instead, **bytes move
through a content-addressed blob-exchange directory**, because the provider and
core run on the same machine and share the filesystem:

- `InitializeParams.BlobExchangeDir` names the exchange directory.
- **restore** downloads the hit's blobs into the exchange dir and returns only
  the `Manifest` (metadata); **core ingests** those blobs into its CAS and
  materializes the outputs.
- **upload** is handed a `Manifest` whose blobs **core has exported** into the
  exchange dir; the provider reads them and uploads what the server lacks.

`cache.BlobExchangePath(exchangeDir, digest)` is the single helper both
repositories use, so the handoff layout cannot drift:
`<exchangeDir>/<hex[:2]>/<hex>` (algorithm-stripped lowercase hex, two-character
shard).

**The exchange dir is not core's live CAS** — and that distinction is the whole
point. An out-of-process, separately-versioned provider writing directly into the
store's CAS would have to replicate the store's write discipline across the repo
boundary (atomic stage+rename, the shared/exclusive GC lock, the `blobs/`↔`cas/`
hardlink contract) — exactly the coupling the extraction exists to remove, and it
would break silently the next time the store's layout, locking, or GC changed.
Instead the exchange dir is a dumb provider↔core handoff: the provider only ever
touches it, and **core remains the sole owner of its CAS**, ingesting (restore)
and exporting (upload) between the store and the exchange dir with its own
atomic, locked, content-verified write path. Binding the exchange dir on the same
filesystem as the store lets core ingest/export by hardlink with no byte copy, so
the decoupling costs essentially nothing.

**Core owns the exchange dir's lifecycle.** Each session creates its own
`cache-provider-exchange-*` directory under the store root (or the workspace's
`.putnami` directory when there is no store) and holds an advisory
lock on its `owner.lock` file until it has deleted the directory at shutdown.
Exported blobs stay until then: an upload response only means the provider queued
the upload, and the bytes are confirmed at `summary`, which comes right before
shutdown. A run that is killed never reaches shutdown, so every session start
sweeps its siblings in the background: it deletes a directory only when it is
older than `PUTNAMI_STORE_GC_GRACE` (1h by default, never less than one minute)
and its owner lock is free. A live session's directory is never swept, however
long the session runs. Shutdown stops the sweep before its next directory, and
the next run's sweep deletes the rest. On platforms without `flock`, the sweep
deletes nothing.

Other transports were considered and rejected: length-prefixed binary framing on
the same fds (re-implements a byte protocol the filesystem already gives us for
free between co-located processes, and still copies every byte through both
processes) and a side-channel Unix socket / loopback HTTP (a second connection to
manage and secure, plus the same extra copies). An earlier draft of this design
pointed the provider directly at the store's live CAS; the handoff-directory model
above replaced it precisely to avoid that cross-repo coupling. Revisit only if the
provider ever runs off-host.

## Envelopes and ops

```
ProviderRequest  { protocolVersion, id, op, payload }
ProviderResponse { protocolVersion, id, ok, error?, payload }
```

`payload` is the op-specific body, left raw so the envelope is demuxed by `id`
and dispatched by `op` before the body is decoded. `ProviderProtocolVersion` is
**separate** from the HTTP `ProtocolVersion`: the two evolve independently and a
single build of `@putnami/cloud` speaks both.

| Op | Request → Result | Notes |
|----|------------------|-------|
| `initialize` | `InitializeParams` → `InitializeResult` | First op, once. Carries the blob-exchange dir, workspace identity, capabilities, and the known-digests handshake; returns the provider protocol version, `@putnami/cloud` version, capabilities, the materialization mode after a `provider-configuration` echo, and `ready`. |
| `authenticate` | `AuthenticateParams` → `AuthenticateResult` | Hands the provider a hosted run's credential. Sent once, right after `initialize` and before any other op, only when the provider echoed `run-credential`. A refusal ends the session like a failed `initialize`. Not valid on the socket. |
| `prefetch` | `PrefetchParams` → `PrefetchResult` | Speculatively pull keys' blobs into the exchange dir in the background. `resultOnlyKeys` (only after a `restore-result-only` echo) names the keys whose blobs core will not read. |
| `restore` | `RestoreParams` → `RestoreResult` | `hit` (blobs in the exchange dir + manifest; core ingests them into its CAS), `miss`, or `error` — the **restore-failure signal**, distinct from a cold miss but both meaning "build locally". A `resultOnly` restore (only after a `restore-result-only` echo) answers the same statuses without placing any blob. |
| `upload` | `UploadParams` → `UploadResult` | Store a freshly built entry whose blobs core has exported to the exchange dir. `accepted: false` with no error is a decline, not a failure: core counts no upload error. Never sent after a `read-only` echo. |
| `marker-lookup` | `MarkerLookupParams` → `MarkerLookupResult` | Read the last successful whole-target run marker. |
| `marker-write` | `MarkerWriteParams` → `MarkerWriteResult` | Publish a run marker (compare-and-swap). |
| `object-get` | `ObjectGetParams` → `ObjectGetResult` | Look up a batch of objects in one namespace; hits carry a digest whose bytes are in the exchange dir, misses are omitted. **Socket only.** |
| `object-put` | `ObjectPutParams` → `ObjectPutResult` | Offer a batch of objects whose bytes the caller staged in the exchange dir. Fire-and-forget; durable at `summary`. **Socket only.** |
| `summary` | `SummaryParams` → `SummaryResult` | Drain pending uploads; return run statistics. |
| `shutdown` | — | Best-effort graceful exit before core closes stdin. |

The wire types live in `protocol/cache` (`provider.go`, `provider_strict.go`)
alongside the HTTP types they reuse (`ActionResult`, `Manifest`, `RunMarker`,
capability strings), imported by **both** repositories so the protocol cannot
drift. Each message has strict parse + validate + normalize and a conformance
fixture corpus, matching every other `protocol/*` module.

## The object cache and its socket

`object-get` / `object-put` are a generic, language-neutral **object cache**:
small opaque payloads addressed by `(namespace, id)`, with the bytes travelling
through the same blob-exchange directory as task entries. Their first consumer is
a compiler's own build cache; nothing in the contract knows a language.

They differ from every other op in WHO calls them. The process that wants a
compiler cache entry is a **job subprocess**, not core. So a provider that serves
the object cache also listens on a local **Unix socket** and returns its absolute
path in `InitializeResult.ObjectCacheSocket`; core exports that path to every job
(`PUTNAMI_CACHE_OBJECT_SOCKET`) together with the run's resolved trust policy
(`PUTNAMI_CACHE_TRUST`).

**Negotiation.** Core lists `object-cache` in `InitializeParams.Capabilities`
of every session a job of the run may reach. The session it starts after the
jobs, to publish the run marker, does not list it: `@putnami/cloud` negotiates
the object cache with a probe of its cache server, which needs the session's
bearer, so the signed-in user's token command would run for a session that
serves no job. A
provider that serves it echoes the capability in `InitializeResult.Capabilities`
**and** sets the socket path. Core uses the path only when both hold, the path is
absolute, and it is a live socket on disk; anything else leaves the object cache
off for the run without failing the session. No protocol version bump: the ops
and the field are additive to v2, and a provider that ignores the capability
answers exactly as before.

**Socket framing.** Identical to stdin/stdout — one `ProviderRequest` JSON line
per request, one `ProviderResponse` per line back. Request ids are scoped **per
connection**, responses may return out of order, and many concurrent connections
are expected (one or more per job process). Only the two object ops are valid
there: a session op is answered with `ok=false`, so a job can never drive the
session's lifecycle, restore a task entry, or publish a run marker.

**Where the bytes go.** The provider creates the socket **directly under**
`BlobExchangeDir`. That keeps the path short (a Unix socket path is capped near
104 bytes on macOS) and — load-bearing — it is how a client finds the exchange
directory at all: a job is handed the socket path and nothing else, so it derives
the directory as the socket's parent.

**Trust.** The provider stamps each stored object's channel from its own
credential, exactly as it does for task entries; an `ObjectPut` has no channel
field, so a caller cannot claim one. A get filtered by `acceptChannels` omits
non-matching objects, making them indistinguishable from a miss. An empty filter
accepts every channel, including the empty channel of an entry without provenance.

**Failure.** Best-effort like every other op: a caller that cannot reach the
socket, or whose request fails, falls back to whatever local cache it already had.

## The run credential

A hosted run (`--credential-fd`) authenticates the remote cache with the run's
credential instead of `PUTNAMI_CACHE_TOKEN`, which the engine removes from its
environment. The credential never enters the provider's launch environment,
arguments or files; it travels over the RPC.

**Negotiation.** Core lists `run-credential` (`CapabilityRunCredential`) in
`InitializeParams.Capabilities` only when it holds a credential,
so a local run's `initialize` never lists it. A provider that can
take the credential echoes the capability in `InitializeResult.Capabilities`;
it reports `ready` as it will be once authenticated.

**The op.** After the echo, core sends one `authenticate` with
`AuthenticateParams{credential}`, right after `initialize` returns and before
any other op; the result is empty. The credential is 1 to 16384 bytes of UTF-8
with no whitespace (`ValidRunCredential`). Without the echo core sends nothing
and the session goes on. A refused or failed `authenticate` is handled like a
failed `initialize`: core closes the session and the run builds locally. A
malformed credential fails `initialize` before core writes a line.

**Handling.** The provider keeps the credential in memory only. Every Go type
that holds it (`AuthenticateParams`, `ProviderRequest`) formats as redacted,
and core removes the credential from a refusal message before it logs it.

## Provider configuration

The provider owns the remote cache configuration. Core reads no configuration
file and no configuration variable, so it cannot say whether a remote cache is
configured or in which materialization mode.

**Negotiation.** Core lists `provider-configuration`
(`CapabilityProviderConfiguration`) in
`InitializeParams.Capabilities` of every session and sends no
`InitializeParams.mode`. A provider that resolves its configuration echoes the
capability in `InitializeResult.Capabilities` and returns the materialization
mode it resolved in `InitializeResult.mode`. A provider sets that field only
with the echo, and strict validation refuses it otherwise, so a strict parser
that predates the field never receives it. Without the echo core materializes
in `full`.

**Readiness.** `ready: false` is the unconfigured default: core closes the
session at once, so the idle provider process stops, and the run builds
locally with no notice. A provider that already knows at `initialize` that it
cannot reach its cache answers `ready: false` too, after printing its own
line. `@putnami/cloud` does so when its token command fails, and, for the
signed-in user's recipe, when no session is stored in `~/.putnami/auth.json`,
without running the command: core
then decides no key movement for it, and keys nothing when the plan shows a job
that executes locally whatever its key, since it starts the provider before
any key then. A provider that awaits a
hosted run's credential (it echoed `run-credential`) reports `ready` as it will
be once authenticated.

## Result-only restore

A run often reads no file of a cache hit: in `minimal` mode a hit that no job
of the run waits for only reports a status, and in `toplevel` mode such a hit
outside the requested projects does too. Downloading those blobs costs bytes
no job reads.

**Negotiation.** Core lists `restore-result-only`
(`CapabilityRestoreResultOnly`) in
`InitializeParams.Capabilities` of every session. A provider that honors the
two fields below echoes it in `InitializeResult.Capabilities`. Core sends
either field only after the echo, so a provider that does not echo it receives
`prefetch` and `restore` payloads without either field and keeps parsing them
strictly.

**The fields.** `RestoreParams.resultOnly: true` means core reads the hit's
result and none of its files. On a hit the provider still answers `hit` with
`Result`, the full `Manifest`, and the provenance fields, but it need not place
any blob in the exchange directory, and core ingests none. `miss` and `error`
keep their meaning. `PrefetchParams.resultOnlyKeys` is the subset of `keys`
that core will restore that way, so a prefetch need not download their blobs.
Each one is a valid key, listed once, and also listed in `keys`.

**What the provider guarantees.** Core does not verify a result-only hit's
entry descriptor, because it reads no blob: it cannot check that the entry
records the requested key, as a full restore does. The provider must answer
with exactly the entry stored under the requested key, or with `miss`.

**What core does with a result-only hit.** Core decides per task whether the
run reads its files (the rule is in `10-caching.md`, "Materialization modes").
When it does not, a trusted result-only hit records the task's result in a
local result-only entry, which holds the result and its metadata but no file,
and the task reports its cached status without writing to the workspace. A
`hint` hit restored this way is a miss: there is no blob to warm. A later run
that needs the files ignores the result-only entry and restores the full entry
from the provider; if that fails, the task runs.

## Read-only session

A credential that reads the cache and cannot write is common: a workspace
machine token, or a developer's own credential, which the cache server lets
read and not write.

**Negotiation.** Core lists `read-only` (`CapabilityReadOnly`) in
`InitializeParams.Capabilities` of every session. A provider whose session
cannot write echoes it, and only when core listed it. The capability adds no
field.

**What core does after the echo.** Core exports no blob and sends no `upload`
and no `marker-write` for the session, and prints one line on stderr:
`putnami: the remote cache is read-only for this credential; the tasks built
here stay in the local cache`. Reads are unchanged. A provider that learns
only later that it cannot write keeps answering `upload` with
`accepted: false`; core logs that decline at debug level and does not count it
as an upload error.

## Marker scope

A run at a commit whose marker the provider already settled has nothing to
publish, but core cannot know that without starting the provider.

**Negotiation.** Core lists `marker-scope` (`CapabilityMarkerScope`) in
`InitializeParams.Capabilities` of every session. A provider that can say
where its answer about a marker comes from echoes it, and only when core
listed it, with `InitializeResult.markerScope`:

| Field | Meaning |
|-------|---------|
| `key` | An opaque digest of the endpoint, the account and the workspace the provider resolved. Never empty. |
| `files` | The absolute paths of the configuration and credential files the provider read, present or not. |
| `env` | The names of the variables it read. |
| `envPrefixes` | Prefixes: every variable whose name starts with one belongs to the scope. |

Strict validation refuses a scope without the echo, without a key, or with a
relative file.

**What core does after the echo.** Core witnesses the scope when the session
initializes: the stat of each file and a salted digest of the variables. When
the provider publishes the marker, answers that the marker in effect is that
commit's, or refuses it as read-only, and the witness still holds, core
records the commit with the key and the witness, beside the last-build entry.
A later successful run at the same commit, with the same workspace identity
and the same provider extension, version and runtime, publishes nothing while
the witness holds. It starts no provider for the marker. Any other answer
records nothing.

`@putnami/cloud` names a scope for the signed-in user's recipe, which reads
`~/.putnami/auth.json`, and for a token in a variable. Its scope files are
`.putnami/cache.json`, `.putnami/cloud-link.json`, `putnami.workspace.json`,
`putnami.json` and the auth file. Its variables are `HOME`, `USERPROFILE`,
`PUTNAMI_HOME`, `PUTNAMI_CONTROL_PLANE_URL`, `PUTNAMI_CLI_EXECUTABLE`, `PATH`
and the prefixes `PUTNAMI_CACHE_`, `PUTNAMI_CLOUD_`, `PUTNAMI_ALLOW_INSECURE_`
and `PUTNAMI_AUTH_`. A configured token command, a token URL, a metadata
identity or a hosted run names no scope, and a run then publishes every
marker.

## Session lifecycle and fallback

`internal/cacheprovider.Session` spawns one provider per build run:

```
Spawn → Initialize [→ authenticate] → ( Prefetch | Restore | Upload | LookupMarker | WriteMarker )* → Summary → Close
```

Every op is **best-effort**. The harness surfaces an error — and the caller
falls back to a local build — on any of:

- **per-op timeout** — a call whose context deadline (or the session default)
  elapses returns a deadline error. A single timed-out op does **not** kill the
  session; a genuinely wedged provider simply times out every op, each falling
  back locally.
- **non-OK response** — surfaced as a typed `*OpError` (the provider answered,
  but the op failed), distinct from a transport failure.
- **crash** — when the pipe closes (provider exits/dies), the reader marks the
  session dead, fails every in-flight op, and short-circuits every later op, so
  the build never hangs waiting on a corpse.

This preserves the old remote-cache guarantee: **the remote cache can never break
a build, only accelerate it.** `Close` sends a best-effort `shutdown`, closes
stdin, and waits a bounded time before force-killing the process group —
mirroring the job runner's SIGTERM-then-SIGKILL teardown.

## Provider selection

Selection is one question, asked once: **which loaded extension declares the
reserved `cache.ProviderCommandName` (`"cache-provider"`) command?** No new
manifest-schema field is needed — the extension simply declares a command of
that name — and `extension.ResolveReservedProvider(exts, command)` answers it.
Three outcomes:

| Outcome | Meaning | Caller behavior |
|---------|---------|-----------------|
| `(provider, nil)` | exactly one extension declares the command | delegate to it |
| `(nil, nil)` | none does | local-only and silent, except on a hosted run that removed the command from a path extension (`DiscoveryResult.OnlyFromPathExtensions`), which says so once |
| `(nil, err)` wrapping `extension.ErrProviderAmbiguous` | several declare it | surface the error; picking silently would make the active provider a function of discovery order |

Discovery checks neither a provider's product name nor an extension-version
floor. Neither establishes compatibility, and a version floor cannot order a
prerelease identifier that carries no semver order. Compatibility is
established by the extension contract version at discovery and by the
negotiated handshake below. Publishing has no provider gate: advanced
publishing is selected by the tasks an extension's manifest declares.

## Version negotiation

Core sends `initialize`, and every later request, at
`ProviderProtocolVersion` (v2) in both the envelope and the payload.
`ProviderProtocolMinVersion` is also 2, so a provider envelope of version 1 is
refused. Core lists `provider-protocol-v2` in the capabilities, because a
provider released at `cloud/v0.4.0` selects v2 only when it sees that
capability. A provider that speaks only v1 never answers, so `initialize` times
out and the run builds locally. An `InitializeResult` that selects a version
outside the supported range, v1 included, fails `initialize`. This handshake,
not any version string core reads off a manifest, establishes RPC
compatibility.

## Division of responsibility

The op set is intentionally thin. The split is:

- **Core owns** local cache keys, dependency hit/miss accounting, materialization
  into the local CAS, upload export from the local CAS, run-marker workspace
  identity, scheduler integration, and best-effort fallback.
- **The provider owns** the remote cache configuration and the materialization
  mode it resolves, the cloud HTTP client, credential resolution, server-side
  cache protocol, remote run-marker storage, and cloud-specific readiness.
- **The exchange directory** is the only shared filesystem contract. The
  provider writes restored blobs there and reads upload blobs from there; core is
  still the sole writer to its live CAS.

## Live scheduler path

`remotecache.LoadRemoteCache` reads no remote cache configuration: there is no
core configuration file and no core configuration variable. When the cache
trust is not `none` and an extension declares the provider command, core
prepares the extension runtime that command references, as for a task (see
[Runtime preparation](07-extensions.md#runtime-preparation)). A runtime that
cannot be prepared leaves the build local with a one-line notice. Core then
starts one provider subprocess on the first remote operation of the run,
whether that is the bare selection's run-marker lookup or the build, and reads
the materialization mode from `initialize` (see
[Provider configuration](#provider-configuration)).

Provider startup is triggered by either half of the run's needs: a key set to
warm, **or** at least one planned job that will execute locally and could use the
object cache. A fully warm rebuild — every planned job a local hit — starts no
provider. Under `--no-cache` the provider stays down too.

A declared provider that cannot serve the run says so once on stderr, and the
run builds locally: a hosted run removed it from a path extension, it fails to
start, or its `initialize` handshake fails. A workspace without a provider, and
a provider that answers `ready: false`, build locally with no notice. Later
provider failures remain warning-level best-effort fallbacks.

## Testing

`internal/cacheprovider` re-execs the test binary as a **real** fake-provider
subprocess (the `TestMain` helper-process pattern), so the round-trip,
timeout, and crash paths exercise real stdio and a real process exit rather than
in-memory simulation. The suite round-trips every op (including the hybrid
blob-exchange path — restore writes a blob into the exchange dir, upload reads it
back), and asserts graceful
fallback on per-op timeout, provider crash, a non-OK op response, and an
unsupported `initialize` protocol version. The protocol package adds a
conformance corpus for every provider message.

The object cache is tested against a **real socket**, not a simulation:
`protocol/cache/objectcachetest` ships a fake provider-side server (in-memory
store, configurable trust channel, real concurrent connections) that both this
repository and a provider implementation can drive. `internal/jobs/scheduler`
wires it into the fake provider and runs a real job subprocess that dials the
socket it was handed, so the negotiation, the exported variables and the round
trip are proved end to end — including that the two variables never move a cache key.
