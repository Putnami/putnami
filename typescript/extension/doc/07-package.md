# Package

The package command creates distribution packages from build output. It supports four channels: **npm** (registry tarball), **docker** (container image), **deployment** (the workload's deployment declaration), and **archives** (the extension archive the CLI installs from the registry).

## Overview

- Prepares npm packages from transpiled library and type declaration output
- Builds Docker images from compiled executables with a minimal distroless base
- Handles workspace dependency resolution at the git-derived version of each package's line
- Inherits workspace metadata (author, license, repository) into output packages
- Writes structured metadata for downstream CI/CD consumption
- Writes a workload's deployment declaration, the payload of a release-set member of kind `deployment`

## Usage

### Basic Usage

```bash
# Create npm package
putnami package . --npm

# Build Docker image
putnami package . --docker

# Both
putnami package . --npm --docker

# Deployment declaration
putnami package . --deployment

# Preview what would be packaged
putnami package . --npm --dry-run
```

A channel is on when its flag is passed or when the project's `putnami.json`
sets the flag's default under `options.package`, such as
`"options": { "package": { "docker": true, "port": 8080 } }`. With no channel
on, `package` packages nothing: a run that names the project with `--projects`
fails with exit 2 and names `options.package.<channel>` and the flags; a run
that selects it otherwise (`--all`, `--impacted`, a glob) warns with
`plan.package_channels_off` and keeps its exit code.

The image sets `PORT` and exposes it. The port is the first of:

1. `--port`, or `options.package.port`;
2. `putnami.port` in the project's `conf/.env.production.yaml`, then in
   `conf/.env.yaml`: the image runs with `NODE_ENV=production`, so these are
   the project files its configuration reads, unless `APP_ENV` names another
   environment at deploy time;
3. the project's `options.serve.port`;
4. 3000.

A value that is not an integer between 1 and 65535 is skipped.

`http()` listens on `PORT` unless the code passes a `port` option, so leave
that option out.

A workspace with no commit packages an image too: its advisory version ends in
`nogit`, as the image's identity is its content hash. This covers a repository
before its first commit, a directory outside every repository (a source
archive, a CI copy without `.git`), and a host with no git program, as on Go.
With `PUTNAMI_SOURCE_REVISION` set, a git failure stops the docker channel. So
does an untrusted or broken repository, because it has a commit git cannot
read.

### Common Patterns

```bash
# Override the npm registry for a one-off publish
putnami package . --npm --registry https://npm.mycompany.com

# Docker with an extra local tag: a bare tag tags the project's image
# (my-api:v1.0.0), a reference with ':' or '/' is used as given
putnami package . --docker --docker-tag v1.0.0
putnami package . --docker --docker-tag my-api:local --docker-load

# Docker for a specific platform
putnami package . --docker --platform linux/arm64
```

To use a first-class image project as the base, set
`options.package.dockerBaseProject` to its project ID. Putnami adds that as a
graph edge, packages the base first, and composes from its typed local OCI layout
and candidate digest. No registry is needed between the two package tasks. See
[Image projects](../../../go/extension/doc/package.md#image-projects).

## Pipeline

```text
generate ──→ transpile ──→ types ──→ npm
         ├──→ compile ──→ docker
         └──→ deployment
```

The package command runs the full build pipeline first, then packages the output. The npm channel requires transpile + types output. The docker channel requires compile output. The deployment channel requires only the committed infra files that `generate` reconciles.

When present, a project's `AI.md` and `doc/` directory are included in its npm package. `AI.md` is the sole supported root guidance file.
The package carries user documentation only: `doc/adr/` and
`doc/contributing/` stay in the repository. A relative link of the packaged
`README.md`, `AI.md` or `doc/` pages whose target the package does not hold,
such as a specification, an ADR or a file above the project, is rewritten to
that file in the repository the `package.json` `repository` field names, at
the commit the package is packed from:
`https://github.com/<owner>/<repo>/blob/<commit>/<directory>/<path>`, or
`/-/blob/` on GitLab. The directory is the field's `directory`, the
repository root without one; when the project inherits the workspace root's
field, the project path is joined to it. A link to a `LICENSE` file of the
workspace root points at the copy the package holds. A field that names no
GitHub or GitLab repository, or no field at all, reduces such a link to its
text, and a linked image to its alternative text.

## npm Channel

### What It Does

1. Locates transpiled lib output and type declarations from build output
2. Copies lib files and merges type declarations
3. Generates an output `package.json` with:
   - The version of the project's line, derived from git
   - Resolved `workspace:*` dependencies at the same per-package versions
   - Inherited workspace metadata (author, license, repository, bugs, homepage)
   - Stripped dev-only fields (devDependencies, scripts, private)
   - Source paths rewritten from `.ts`/`.tsx` to `.js` (see below)
4. Copies README.md and LICENSE files if present
5. Writes `npm/channel.json` with the version and the channel packaged, inside the directory this step owns

### Source Path Rewriting

The source `package.json` points at TypeScript; the tarball contains only the
transpiled `.js`. Every field that names a source file is rewritten:

| Field | Rewritten |
|-------|-----------|
| `main` | value |
| `exports` | all values, at every condition depth |
| `bin` | all values |
| `browser` | both **keys** and values (a `false` value — module stubbed out for browsers — is preserved verbatim) |

The `browser` map's keys name the module being replaced, so leaving them on
`.ts` would publish a map that redirects nothing: the paths it names were never
shipped. The map is a per-module redirect for consuming bundlers and is **not**
the browser/server publication boundary — that is enforced upstream by the
transpile phase, which builds browser-condition entrypoints in their own
`bun build` graph (see [Build → Build graph partition](./02-build.md#build-graph-partition)).

Types entries are then injected after rewriting, so `exports` conditions carry
a leading `types` key pointing at a `.d.ts` that was actually emitted.

### Stylesheets and `sideEffects`

The transpiled lib ships its stylesheets beside the entries that import them
(see [Build → Stylesheets](./02-build.md#phase-2-transpile)). A bundler drops a
side-effect-only import of a module the package declares free of side
effects, and may skip a side-effect-free entry that only re-exports a split
chunk, its imports with it. So when lib holds a stylesheet and `package.json`
declares `sideEffects` as `false` or as a list, the published `sideEffects`
lists `**/*.css` and every entry that imports a stylesheet, after the patterns
the list already held:

```json
{ "sideEffects": ["**/*.css", "./src/index.js"] }
```

A package that declares no `sideEffects`, or `true`, keeps every import
already and is published as it is.

### Workspace Dependency Resolution

Dependencies declared as `workspace:*` are resolved to concrete versions:

| Commit | Resolution |
|------|-----------|
| Untagged | Next version + the ordered suffix `<commitTime>-<sha>[-<dirtyHash>]` (e.g., `0.0.3-20260902173000-abc1234-def5678`) |
| Tagged with the line's tag | The tag's version only (e.g., `0.0.3`) |

Both come from git: the line's last tag advanced by the conventional commits
that touch it. Nothing in a configuration file declares a version, and no flag
selects a "stable" shape.

A direct extension invocation that the CLI did not stamp derives the suffix
itself, with the CLI's rules: `PUTNAMI_SOURCE_REVISION` binds `<sha>` to the
first 12 characters of that commit, and `PUTNAMI_SOURCE_COMMIT_TIME` supplies
its time when the repository lacks it. See the CLI's
[version lines](../../../tooling/doc/01-workspace.md#version-lines).

### Release-set packaging

When core supplies a validated `distribution/release-set/v2` plan for
`publish --impacted --channel <c>` or `publish --all --channel <c>`, the plan
replaces the line's git-derived version for the selected npm packages:

- the selected package receives its candidate version;
- a selected internal dependency receives its candidate version;
- an unchanged internal dependency keeps the exact version from the resolved
  channel head, so it is neither packaged nor uploaded again;
- authored `workspace:*`, `workspace:~`, and `workspace:^` operator semantics
  are preserved around that per-package version;
- internal `catalog:` aliases use the same release-set version map, while
  concrete external catalog entries remain unchanged.

The plan selects a member when its **selection fingerprint** — the execution
cache key of its package task minus the embedded version — differs from the
baseline head's record, or when one of its internal dependencies is selected;
`--all` selects every member. That key already covers the root `package.json`
catalog, so a catalog change republishes the packages it feeds without any
declared workspace input. The plan carries the head resolved for every listed
channel, so the coordinator releases each by compare-and-swap instead of
asserting an empty channel.

Packaging fails closed if the selected npm member is missing, the plan is
malformed, or a published dependency map would retain an unresolved
`workspace:` or `catalog:` selector. `devDependencies` remain excluded from the
published package.

After packaging, managed release-set publication uploads an
immutable `.tgz`, hashes the exact bytes with SHA-256, downloads the registry
copy with the same target-bound credential, and emits a `kind=published` proof
only when both digests match. It never requests public access or an anonymous
read. Repository `access` parameters cannot control managed visibility: the
registry's server-owned policy keeps the candidate private. A future public
release requires a separate explicit server attestation; neither the
selection nor release-set metadata is visibility authority. An authenticated
404 or a byte mismatch fails publication without emitting proof. A transient
registry failure, such as a 502 or 503 answer or a dropped connection, does
not fail publication at once: the download that checks whether the version
exists, the upload, and the download that verifies it are sent again a
bounded number of times. Before it uploads again, publication downloads the
version and skips the upload when the registry already serves the same bytes.
An upload the engine sends from the publication outbox retries the same way.
The npm upload
uses the registry's native PUT with an empty `dist-tags` map: no dist-tag is
written on any path, by design, because a channel is moved by the release and
never by a publisher. The
release-set provider alone coordinates the verified private set. Dry runs never
emit publication proof.

`putnami publish --npm --dry-run` uploads nothing and asks the registry one
question: does it already hold this package at this version. It emits one
`member-probe` event:

| State | When |
|-------|------|
| `absent` | The registry does not hold the version. |
| `identical` | The registry copy has the digest of the tarball the real publish would upload. The real publish reuses it. |
| `conflict` | The registry copy differs, or the staged package cannot be packed to compare. |
| `unverified` | The registry cannot be reached, refuses the request, or answers outside the protocol. |

How it asks depends on the publication:

- **A release-set member** sends one GET of the version's tarball through the
  HTTP client of the managed publication, and runs no `npm` process. The
  request carries the bearer the real publish asks the host-only credential
  seam for. The seam carries the registry host and nothing else, so the cloud
  decides what the credential grants; the probe sends reads only with it. A
  public package needs no credential: when the seam yields none, the request is
  anonymous and the event says so. The probe packs the staged package with
  `bun pm pack` only when the registry holds the version, and compares SHA-256
  digests. A private registry that refuses an anonymous read fails the dry run
  as `unverified`.
- **Any other publication** asks through `npm view <name>@<version> dist --json`
  with the environment the real publish runs `npm` with, because npm's
  configuration owns the registry and the credential. It compares the
  `dist.integrity` npm reports with the tarball `npm pack --ignore-scripts`
  writes. It cannot observe whether npm sent a credential, so it never marks an
  answer anonymous. A host without `npm` reports `unverified`. The real publish
  of such a package reuses any version the registry already holds without
  comparing the bytes, so the dry run is stricter than the publish, and its
  conflict reason says so.

The task succeeds whatever the answer; the CLI fails the run on `conflict` and
`unverified`
(see [Check the registries with a dry run](../../../sites/putnami.dev/doc/03-how-to/15-publish-impacted-libraries.md#check-the-registries-with-a-dry-run)).

Under a native publication run on Putnami's CI runner there is no signed-in
session. The runner holds the publication capability itself and exports a
numeric-loopback broker as `PUTNAMI_REGISTRY_NPM_URL`
(`http://127.0.0.1:<port>/npm`). A managed publication then uploads to and
verifies through that broker and asks the credential seam about the broker
host, which the cloud answers with the run's capability. The declared registry
stays the logical coordinate and the wire payload carries no registry URL.
Without the variable the path above is unchanged; a remote HTTPS value is
ignored as Cloud compatibility input; a malformed loopback value fails the job
before any credential or network call. Unmanaged publication never reads it.

When the engine names a publication outbox in `PUTNAMI_PUBLICATION_OUTBOX`, a
managed publication packs instead of uploading. It runs the same local
`bun pm pack`, copies the tarball and the staged `package.json` into the outbox,
and writes `outbox.json`, which names the package, the planned version, the
owning project, the digest and size of each file, and the managed registry
the job resolved, as described below. The job asks for no credential, consults
no broker, sends no registry request and reports no published member: the
credential provider uploads the bytes to that registry, and the engine reports
the member.
The engine refuses the member when the project's `registries.npm.publish`
names another registry, so a `--registry` that contradicts the declaration
fails instead of publishing. Unmanaged publication ignores the outbox and runs `npm` as described
below. A dry run packs nothing.

The staged npm tree is mode-canonical before packing: directories and ordinary
files use `0755` and `0644`, while `package.json` `bin` targets and build
outputs that start with a `#!` line use `0755`. Which files are executable
comes from those two sources only; an executable bit the build left on disk
does not count. The resulting archive digest therefore does not depend on the
publishing process umask. On Windows the disk keeps no executable bit, so the
staged tree cannot record these modes there, and the archive modes come from
`bun pm pack` or `npm`; no test checks them on Windows yet. Registry selection is also frozen before upload:
an explicit `--registry` wins, otherwise `registries.npm.publish` from
`putnami.workspace.json` (or the project's override of that entry) decides.
`registries.npm.scopes` writes one `@<scope>:registry=` line per entry into the
workspace `.npmrc`; no registry URL is hard-coded and none is authored by hand. Unsafe or credential-bearing
registry URLs are rejected without rendering URL userinfo. Managed staged
`publishConfig.registry`, `publishConfig.access`, and `publishConfig.tag` are
rejected before a lease or npm invocation; any remaining non-authority
`publishConfig` metadata is stripped from the native PUT manifest. The only
managed package-manager subprocess is the local `bun pm pack` (bun is the
workspace's package manager; the CI runner image ships node and bun, not npm):
it runs inside the staged package directory with `--ignore-scripts`, gets no
registry bearer, and removes ambient npm auth/config, Putnami capability
tokens, Node/Bun preload hooks, process-loader hooks, agent sockets, and proxy
variables. Registry existence checks, upload, and exact-byte verification use
bounded direct HTTP against the constructed same-origin tarball URL. Those
requests authenticate explicitly, disable ambient proxy routing and redirects,
and never render registry error bodies.

For a linked developer checkout, the npm publisher waits until the staged
package name is known and then asks `@putnami/cloud` for a short-lived lease
bound to the linked owner workspace, the package's canonical final component,
and the `publish` action. The complete scoped coordinate remains unchanged for
npm publication and evidence. Managed publication fails before invoking npm if
that target-bound credential is unavailable. A signed-in laptop can therefore
run `publish --all --npm` without a host-wide registry key. Third-party and
cloudless registries use native npm credentials only on the unmanaged path. A
managed third-party target without an exact lease fails closed and never falls
back to repository or ambient npm credentials.

Without a release-set plan, the existing full/cloudless behavior and its
workspace/git-derived versions remain unchanged.

### Flags

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--npm` | `boolean` | `false` | Create npm package |
| `--access` | `string` | `public` | Package access level for unmanaged/cloudless publication; managed release sets ignore it and remain server-private |
| `--registry` | `string` | — | Custom npm registry URL |
| `--dry-run` | `boolean` | `false` | Show what would be packaged without creating artifacts |

## Docker Channel

### What It Does

1. Locates the executable compiled for the target platform, in the package
   command's own compile output first, then in a `build --compile` output, or
   on the Node runtime the Node bundle (see [Node Images](#node-images)). A
   missing executable fails, naming the platform and the paths searched
2. Copies `.gen/public/` assets next to the binary (if present)
3. Computes the image **content hash** (assembly spec + binary + staged assets)
4. Stages a content stamp (`putnami-buildinfo.json` with `name` + `contentHash`)
5. Assembles the image **in-process** (no docker daemon, no Dockerfile) on a
   **digest-pinned** `gcr.io/distroless/cc-debian12:nonroot` base, tagged
   `name:c-<contentHash>`
6. Writes the image as a self-contained OCI layout under `docker/oci`
7. Writes `docker/manifest.json` with the content hash, the **reproducible
   candidate digest** (known before any push), target platform, local layout
   path, and an advisory version. It contains no remote or publication claim.

### Assembled Image

The image is equivalent to this recipe — but assembled deterministically
(fixed timestamps, explicit file modes, pinned gzip level), so identical
inputs produce an identical digest on any machine:

```dockerfile
FROM gcr.io/distroless/cc-debian12@sha256:<pinned>
COPY <binary> /app/<binary>         # mode 0755
COPY .gen /app/.gen                 # Only if .gen/public/ exists
COPY --chown=65532:65532 <empty folder> /app/.putnami   # mode 0755
WORKDIR /app
ENV NODE_ENV=production
ENV PORT=<port>
ENV PWD=/app
EXPOSE <port>
ENTRYPOINT ["/app/<binary>"]
COPY putnami-buildinfo.json /app/.gen/version.json
```

The image keeps the user of its base: `65532`, the user of the distroless
`:nonroot` bases. That user cannot write `/app`. The image gives it the folder
`/app/.putnami`, where the disk cache of `@putnami/application` writes
`.putnami/cache`. The folder is one prebuilt layer with the same bytes in every
image. A base given with `--docker-base-image` that runs as another user gets
the same folder, owned by `65532`.

The base is pinned by digest because a moving tag would make the digest
depend on when the base was resolved; base CVE updates arrive as explicit,
reviewable pin bumps (or per-workspace via `--docker-base-image`, which must
also be digest-pinned). The cc-debian12 variant provides the glibc and
libstdc++ that bun-compiled binaries need.

The image is **content-pure**: it carries no git-derived bytes — no version,
revision, or branch, and no OCI version/revision labels — so identical content
always produces an identical image and the digest can travel across commits.
Identity is assigned at publish time: `putnami publish --docker` pushes the
content once per unique content, verifies the remote digest, and writes the
publish-owned `publish/docker/published-image.json` record without changing
package bytes. It tags the image with its version and nothing
else — channel tags are written by the release projection, not by the
publisher — and the deployer injects the release id as
`PUTNAMI_VERSION` / `PUTNAMI_REVISION` environment.

When the engine names a publication outbox in `PUTNAMI_PUBLICATION_OUTBOX` and
the target is `oci.putnami.dev`, publish packs instead: it copies the OCI
layout into the outbox and writes `outbox.json` with the repository, the
expected manifest digest and the version tag. It asks for no credential, sends
no registry request and writes neither `published-image.json` nor
`.gen/version.json`; the engine pushes the layout and writes
`published-image.json`. Any other registry ignores the outbox.

The content stamp lands at `/app/.gen/version.json`, where `getBuildInfo()`
from `@putnami/utils` reads it at runtime and overlays the deploy-injected
identity environment — deployed containers report both their content hash and
the published release id.

### Node Images

A project on the Node runtime (`"runtime": "node"` under
`options["@putnami/typescript"]`, see
[Build](02-build.md#the-node-runtime)) packages its Node bundle instead of a
Bun executable:

```dockerfile
FROM gcr.io/distroless/nodejs<major>-debian12@sha256:<pinned>
COPY <production dependencies> /app/node_modules/
COPY <node bundle> /app/            # src/main.js, its map, package.json
COPY .gen /app/.gen                 # Only if .gen/public/ exists
COPY --chown=65532:65532 <empty folder> /app/.putnami   # mode 0755
WORKDIR /app
ENV NODE_ENV=production
ENV PORT=<port>
ENV PWD=/app
EXPOSE <port>
ENTRYPOINT ["/nodejs/bin/node", "--enable-source-maps", "/app/<bundle entrypoint>"]
COPY putnami-buildinfo.json /app/.gen/version.json
```

- **Node major** — read from the project's `package.json` `engines.node`,
  else `.nvmrc` or `.node-version` in the project, then at the workspace root.
  The first number of the declaration is the major (`>=22`, `^22.11.0`,
  `v22.11.0` and `22.x` are all Node 22). The extension pins one nonroot base
  per major: Node 20, 22 and 24. A project that declares no version, or a
  major with no pinned base, fails with `typescript.node_version_undeclared`;
  `--docker-base-image` overrides the base and skips the lookup.
- **Production dependencies** — copied from the `node_modules` the workspace
  install resolved, with no install and no network: the project's
  `dependencies` and `optionalDependencies`, then each package's
  `dependencies`, `optionalDependencies` and installed `peerDependencies`,
  each resolved from the directory of the package that depends on it, the
  way Node resolves it. A package lands at `/app/node_modules/<name>` unless
  another version holds that name, and nests under the package that depends
  on it otherwise. A `devDependency` never ships, and neither does a workspace
  project: the bundle includes it, and the packages it depends on ship like
  the project's own. A dependency that is not installed fails
  with `typescript.dependency_not_installed`, which names `putnami install`.
  A native addon ships as the install built it, for the build host's
  platform.

### Caching

The `package-docker` cache key depends only on source inputs, so unchanged
content is a cache hit even at a new release id — no rebuild, and at publish
time no layer upload. The OCI layout lives inside the task output, so a cache
restore brings the pushable image itself, not just a manifest pointing at a
daemon image that may not exist locally. The pinned base is cached once per
digest under `.putnami/cache/oci-base` (packaging is offline after first
use). The key also holds the project's runtime and `.nvmrc` and
`.node-version`, at the workspace root directly and in the project through
the compile step's key, which choose a Node image's base. The compile step's
key also holds the project's `conf/.env.yaml` and `conf/.env.production.yaml`,
which the image port reads.

### Platform Mapping

The Docker channel maps platform specifiers to compiled binary suffixes:

| Platform | Compile target | Binary Suffix |
|----------|----------------|---------------|
| `linux/amd64` | `bun-linux-x64` | `-linux-x64` |
| `linux/arm64` | `bun-linux-arm64` | `-linux-arm64` |

The mapping is used **twice, from one place**: `package --docker` binds its
compile step to the image's target, so that single bun target is the only one
compiled, and the packager then looks the binary back up by the same suffix.
Compiling the full target matrix to copy one executable into a
single-platform image meant three whole bun compiles were discarded per
packaged service.

`--platform` therefore decides what gets compiled, not just what gets
assembled. It is a plan-time parameter and a cache-key input: changing it
changes the compile step's key, so a four-target entry can never answer a
one-target request. `--compile-target` still overrides it explicitly.

### Image Naming

The image name is derived from the project name:
- Strips `@` scope prefix
- Replaces `/` with `-`
- Example: `go.putnami.dev/tooling/cli` → `go.putnami.dev-tooling-cli`

### Flags

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--docker` | `boolean` | `false` | Assemble Docker image |
| `--docker-registry` | `string` | — | **Override** for one push. The declared target is `registries.oci.publish` in `putnami.workspace.json`; this flag ranks above it, and neither affects local package candidate bytes |
| `--docker-tag` | `string` | — | Extra alias next to the content-addressed tag: a bare tag tags the project's image, a reference holding `:` or `/` is used as given |
| `--docker-base-image` | `string` | pinned distroless | Override the digest-pinned base image (must include `@sha256:...`) |
| `--docker-base-project` | `string` | — | Use a first-class image dependency's typed local OCI candidate as the base |
| `--docker-load` | `boolean` | `false` | Also load the assembled image into the local docker daemon |
| `--platform` | `string` | `linux/amd64` | Docker image target platform — and the only bun target the compile step builds |
| `--port` | `number` | the project's `putnami.port`, else `options.serve.port`, else `3000` | Container port the image sets as `PORT` and exposes |
| `--workspace-builder-image` | `string` | — | Accepted for compatibility; multi-stage builds are a Go-extension feature |

## Deployment Channel

### What It Does

The `deployment` step writes the workload's deployment declaration to
`<project>/.gen/deployment.json`. The file is the payload of a release-set
member of kind `deployment`. The extension that publishes it declares the
member with package publisher `@putnami/typescript` and package step
`deployment`; nothing in this extension declares one.

1. Builds the aggregate the build's infra phase builds (see
   [Build → Phase 5: Infra](./02-build.md#phase-5-infra-workloads-only)): the
   committed `infra/requirements.json` of every project in the workload's
   dependency closure, `<workload>/infra/overrides.json`, and the runtime block,
   an authored `<workload>/infra/runtime.json` or the framework defaults.
2. Turns HTTP/2 off in the runtime block unless an authored
   `infra/runtime.json` states `protocols.http2`, with the same hook as the
   infra phase, so the declaration and `.gen/requirements.json` never
   disagree. A workload that states `"http2": true` declares HTTP/2 to the
   container: its Connect client and bidirectional streams then reach it from
   Connect callers over HTTP/2, and it may lose its WebSocket transport, which
   Bun does not carry over HTTP/2, if the ingress sends every request over
   HTTP/2 (see
   [Build → Turning HTTP/2 on](./02-build.md#turning-http2-on)).
3. Writes it in the canonical bytes of the infra protocol's
   `MarshalDeployment`: compact JSON, no `$schema`, no trailing newline. The
   same aggregate always gives the same bytes, so the member's digest moves
   only when the declaration does.
4. Writes nothing for a library. Writes nothing for a workload whose aggregate
   has errors either, and reports the findings as warnings. In both cases the
   engine removes a declaration an earlier run left, and the skip is cached as
   the file's absence: the output declares `emptied`, so a cache hit of that
   skip removes the file too.
   A publication that needs the file finds none, never an old one. A failed
   write or removal fails the step.

The step never writes the runtime defaults file `.gen/infra/runtime.json` or
`.gen/requirements.json`; both stay the build's. `build-generate` cedes
`.gen/deployment.json` to this step, because it writes the file after
generate's snapshot.

### Turning It On

The channel is off by default. Turn it on for a project in any of these ways:

| Where | Setting |
|-------|---------|
| Command line | `putnami package . --deployment` |
| `putnami.json` publish list | `"publish": ["docker", "deployment"]` |
| `putnami.json` options | `"options": { "@putnami/typescript": { "deployment": true } }` |

A member of kind `deployment` declared for a project without the channel fails
the publication before anything runs: its package step is not planned, so its
selection fingerprint cannot be computed.

### Caching

The task is cached. Its key covers:

- the committed `infra/requirements.json` of every project in the dependency
  closure, so a requirements-only change in a library moves it;
- the workload's own `infra/runtime.json` and `infra/overrides.json`;
- the extension version and the key of the `generate` step it runs after.

That key is the member's selection fingerprint. A source change that moves the
`generate` key republishes the declaration under a new version with the same
bytes.

### Flags

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--deployment` | `boolean` | `false` | Write the workload's deployment declaration to `<project>/.gen/deployment.json` |

## Archives Channel

### What It Does

A TypeScript project that is also a Putnami extension, such as
`@putnami/web`, ships its commands to other workspaces as an extension
archive: `putnami extensions install <name>` downloads it from the registry,
and the CLI loads its manifest from the artifact store. The `archives` step
writes that archive for a project whose `putnami.extension.json` declares
tasks, commands or hooks, and skips any other project.

1. Stages the manifest with the archive's version, the workspace's `LICENSE`
   files as the npm channel does, and the project's `README.md`, `AI.md` and
   `LICENSE.md` when they exist, the project's `LICENSE.md` over the
   workspace's. The archived
   manifest leaves out the `preBuild` and `configExtract` hooks: this
   extension runs them from the npm package each project installed, and the
   CLI would otherwise run the archived copy before each of the extension's
   own jobs. Any other hook, such as `onInstall`, stays. The step's log names
   the hooks it left out.
2. Builds and binds the agent content the manifest declares, with the same SDK
   step as the npm channel.
3. Collects every path a task or a kept hook names under `{extensionRoot}/`,
   in its command or its arguments, and resolves it in the project in Bun's
   order: the file or directory itself, else the name with `.tsx`, `.jsx`,
   `.mts`, `.ts`, `.mjs`, `.js`, `.cts` or `.cjs`. A TypeScript or JSX source
   is bundled with `bun build --target bun` into the same name with `.js`: the
   bundle inlines the project's own modules and every package it imports, so
   it runs with no `node_modules`. Any other file or directory is copied as
   is.
4. Fails, writing no archive, when a name the manifest uses does not resolve in
   the archive the way `bun run` resolves it. Name an entry point without its
   extension, `{extensionRoot}/bin/i18n`, so it runs `bin/i18n.ts` from the
   source and `bin/i18n.js` from the archive.
5. Gates and stamps the manifest's contract in its archive form, then writes
   the same reproducible archive under each registry platform key,
   `<scope>-<name>-<os>-<arch>.tar.gz`, into `archives/`, with
   `archives/channel.json` and the publication manifest `metadata.json` that
   `@putnami/cloud packages publish` reads. The archives replace the previous
   ones only once every one is written: a failed run leaves the last good
   archives and their metadata.

The step is not cached: a bundle reads the sources of the project's workspace
dependencies, which no task input names.

### Turning It On

Declare the archives channel in the project's `putnami.json`, as
`@putnami/web` does:

```json
{
  "options": {
    "package": { "npm": true, "archives": true },
    "publish": { "npm": true, "archives": true }
  }
}
```

`options.package.archives` turns this step on, for a project with a
`package.json`: a Go project such as an extension's own runtime keeps the Go
packager's archives step. `options.publish.archives`
(or `"archives"` in the `publish` list) is what the `@putnami/cloud` release
set reads to declare the archive member; this extension's `publish` command
uploads no archive itself. The release set routes the member of a project
with a `package.json`, no `go.mod` and a manifest that is not content-only to
this step. `putnami package . --archives` packages it by hand.

### Flags

| Flag | Type | Default | Description |
|------|------|---------|-------------|
| `--archives` | `boolean` | `false` | Write the extension archive, one per registry platform key |

## Metadata Output

Each channel writes a `channel.json` record INSIDE the output directory it owns
(`npm/channel.json`, `docker/channel.json`, `archives/channel.json`), which downstream CI/CD steps can
consume:

```json
{
  "version": "0.0.3-20260902173000-abc1234-def5678",
  "channels": ["npm"]
}
```

There is no shared file to merge into: the channel index is derived over every
record (`pkgmeta.ReadChannelIndex`), so a cache restore of one channel's output
restores its record without the other channel running.

## Boundaries

- **Scope**: Creating npm tarballs and Docker images from build output, a workload's deployment declaration from its committed infra files, and the extension archive of a TypeScript extension
- **Out of scope**: Registry publishing (see the publish docs). A `type: "image"` project packages a local OCI candidate for downstream composition; its publish task alone derives a remote target, pushes/verifies the digest, and never assigns release/channel tags.
- **Dependencies**: Requires build output. npm channel requires transpile + types output. Docker channel needs network on first use to fetch the pinned base (cached afterwards); the `docker` CLI is only needed for `--docker-load`.
- **Not supported**: Custom Dockerfiles — the image recipe is fixed so digests stay reproducible.

## Measured

The image shape the Docker channel builds, a distroless image around one
`bun build --compile` executable, was measured on 2026-08-22 against an
`oven/bun:1.4-slim` image running `bun run`, with the `08-real-time` sample
(WebSocket, SSE and static files), Bun 1.4.0, on a 4-vCPU Intel Xeon @ 2.10 GHz
Linux host with Docker 29:

| | `bun run` image | compiled executable | compiled, `--bytecode` |
| --- | --- | --- | --- |
| Image pull size | 65.5 MiB | 44.6 MiB (-32 %) | not measured on this base image |
| Process cold start, to the first answer | 100.5 ms | 56.6 ms (-44 %) | 36.9 ms (-63 %) |
| Idle memory (process RSS) | 49.6 MiB | 46.1 MiB | 46.6 MiB |

About 99 % of every executable is the embedded Bun runtime (78.7 of
79.2 MiB), so its size hardly depends on the service. Every runtime surface
checked worked in the executable: static routes, WebSocket, SSE and
`Bun.serve` routes, with zero errors under load.

What it found about the compile flags:

- `--sourcemap=inline` costs 0.6 MiB and no start-up time, and gives stack
  traces their source positions back; the compile does not pass it today, so
  a packaged service's stack frames name `/$bunfs/root/<executable>`.
- `--bytecode` needs `--format=esm`, and Bun 1.4.0 did not compile it
  reproducibly, which content-addressed images cannot accept; the compile
  passes it since Bun 1.4.5 compiles it byte-identically (see
  [Build](02-build.md)).
- `--asset` of `.gen/public` is not used: it serves static files faster but
  needs a `/$bunfs` path in `PUTNAMI_ASSETS_DIR`, zeroes `Last-Modified`, and
  cannot carry the version stamp written after the compile, so the `.gen` layer
  stays anyway.
- `--smol` trades about 2 ms of cold start for about 5 % of peak memory: right
  for a memory-capped service, not as a default.

## OCI release-set coordinates

An image member names its full native repository path without the registry host.
For `oci.example.com/team/app`, the coordinate is `team/app`. The workspace's
`registries.oci.publish` supplies the namespace; a project's OCI registry entry
replaces that workspace entry. The probe and publisher use the same coordinate
so registry authorization and channel tags address the uploaded repository.
