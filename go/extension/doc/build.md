# Build

Go build keys include the exact bytes of files selected by `//go:embed`, even
when no `.go` file changes. Build phases read directives from non-test sources;
test phases also read test sources. The resolver includes every potentially
buildable platform or custom-tag variant, so a missing target in any such
source is an error before a cached result can be restored.

**Command:** `putnami build [project]`

Compiles Go packages and binaries **for the host platform**, with cross-compilation available as an explicit opt-in. In a combined `lint,test,build` invocation, an ordinary library compile is omitted only when test and lint provide equivalent host compile evidence, including a matching race setting. Automatically keeps `go.mod` and the project's `putnami.json` in sync so workspace dependencies are always tracked.

## Overview

- Runs `go mod tidy` and syncs workspace dependencies before compiling
- Runs the project's `client-generate` command first when it has one: a
  generated client project builds its client from its provider's committed
  contract before anything compiles it. `test`, `lint`, `validate`, `serve` and
  `package` depend on `client-generate` the same way; a project without the
  command plans nothing more. `test`, `lint`, `validate` and `serve` also run
  `client-generate` in every project the project depends on, directly or
  transitively, since they can read a dependency's generated client without
  building it; a consumer's keys then move with its clients' contracts
- Generates schema artifacts before compiling
- Runs build-time describe mode for runtime plugin artifacts such as OpenAPI
- Compiles the describe entrypoint with the compile step's own configuration
  (`mod`/`readonly`, `cgo`, `buildvcs`, `tags`, `gcflags`, `asmflags`, `race`,
  `trimpath`, `installsuffix`, `p`, `buildmode`), so the two steps build one program, compile
  reuses Go's build cache, and compiling is a link rather than a second
  compilation of every package above `net`. Every one of those parameters is a
  declared cache-key input of both steps, except where a task pins the value in
  its own invocation — the `package` cross-compile pins `-trimpath` and CGO off
- Detects binaries automatically by scanning `cmd/*/main.go`; falls back to the root package
- Compiles for the **host platform only** by default; cross-compilation is opted
  into with `--target` / `platforms`, and the full release matrix belongs to
  [`package`](./package.md)
- Compile-checks libraries (`go build ./...`) instead of linking a binary they
  cannot produce; a top-level `lint,test,build` validation run omits only this
  redundant host-default step
- Emits a `binary-size` metric after each successful compile

**Activation:** Any project containing `go.mod` or `*.go` files.

## Project classification

The workspace probe classifies every Go project as an **application** or a
**library**, and the rule is the only one Go gives us:

> A module that contains a `package main` can produce an executable and is an
> `application`. A module that contains none can only be imported and is a
> `library`.

The scan starts at the module's own `go.mod` directory and ignores every
`package main` the module's own build never links:

| Ignored | Why |
| --- | --- |
| a subdirectory with its own `go.mod` | that binary belongs to the nested module |
| `vendor/`, `testdata/`, `_`- and `.`-prefixed directories | invisible to the build |
| `*_test.go` | a test binary is the go tool's, not the module's |
| a file no tag assignment can satisfy (`//go:build ignore`) | never linked into anything |

Build constraints are evaluated **without** reading `GOOS`/`GOARCH`. A command
behind `//go:build windows` is still a command, and the classification of one
tree must not change with the host that probed it — the probe's answer digests
into the workspace snapshot that keys the cache.

An authored `putnami.json` `"type"` always outranks the derived value. Use it
for the cases the rule cannot see, such as a workload whose entrypoint is built
outside the module.

What the classification changes:

- library projects plan no `serve` and no `run` — the verbs that require a
  runnable entrypoint;
- library projects are not deployable workloads, so they are excluded from infra
  aggregation and from `putnami cloud infra plan`;
- standalone ordinary `build` compiles a library with `go build ./...` and emits
  no binary, instead of linking the root package; a combined validation run can
  use its same-invocation test and lint evidence instead (see
  [Build contract by project nature](#build-contract-by-project-nature));
- `test`, `lint`, `package`, and `publish` are unaffected.

## Build contract by project nature

`build` answers one question: **does this project still compile?** What that
costs is decided by two things, and only two:

- **Nature** — what the project *is*. It sets the default evidence.
- **Intent** — which command you ran. It sets the platform coverage that
  evidence must have.

Nature supplies defaults; **intent is authoritative**. Ordinary validation
(`build`) never compiles for a platform you did not ask for, because no step of
`build` consumes the binaries and Go cross-compiles share no `GOCACHE` objects
across `GOOS`/`GOARCH` — four platforms is four full compiles, not one compile
and three cheap variations.

Cross-compile and publish-path `go` invocations retry a bounded number of times
when they fail with an ENOENT referencing the machine-global `GOCACHE` root:
that tree is deletable concurrently (the cache policy sweeps `<root>/build`
while other jobs point at it), so the class is transient by construction. A
persistent failure still surfaces after the bounded attempts.

| Nature | How it is recognised | Standalone ordinary `build` compiles | Emits a binary | Full platform matrix |
|---|---|---|---|---|
| **Library** | no `package main` in the module | `go build ./...`, host platform | no — the compile *is* the evidence | `--target` / `platforms` only |
| **Local runnable** | `package main`, run with `serve` / `run` | entrypoints, host platform | yes, into the command output dir | `--target` / `platforms` only |
| **Container workload** | `package main` + deployable workload (infra requirements) | entrypoints, host platform | yes | `putnami package --docker` |
| **Distributed binary** | `package main` published as an archive | entrypoints, host platform | yes | `putnami package --archives` (all four archive platforms) |
| **Sample** | ordinary project under a samples tree | same as its own nature | per its nature | not requested by default |
| **Template** | `"type": "template"`; sources are `*.template` files | nothing — no extension activates, so no job is planned | no | n/a |

### Combined validation evidence

When the same Go provider/project scope has effective top-level `lint`, `test`,
and `build` commands, the planner omits `build~compile` for a library whose
build parameters describe the ordinary host default and whose resolved `race`
setting matches test. `go test ./...` compiles packages even when they contain
no `_test.go` files, while golangci-lint/staticcheck provide an independent
type/compile check. The omitted `go build ./...` would therefore add no evidence
to that invocation.

The optimization is deliberately narrow:

- `putnami build` by itself always retains the library compile check;
- applications always retain `build~compile`, because it emits their binary;
- a build synthesized as another command's dependency is not treated as an
  explicit top-level validation request;
- any build-only compile-shaping request retains the library compile, including
  target or platform selection, module mode, build tags,
  compiler/assembler/linker flags, trimpath/buildmode/install-suffix settings,
  CGO, parallelism, and version injection;
- race retains the plain compile whenever build and test resolve different
  values—including test-only `options.test.race` and
  `options["@putnami/go:test"].race`; matching values compile the same Go source
  set and may still delegate;
- generation and infra work remain in the DAG, while describe keeps its existing
  source-file activation; this optimization removes only the redundant compile
  node and its edge.

The command set is represented as an order-independent set, so
`lint,test,build` and `build,lint,test` produce the same plan. If the planner
cannot resolve the invocation or project facts, the condition fails safe by
keeping the compile.

Samples and templates have no separate build path on purpose. A sample is an
ordinary project and is validated exactly like the nature it has. A template is a
workspace project, but it holds `*.template` sources rather than `.go` files, so
nothing activates on it and `putnami build` reports *no jobs matched* — its
validation is that `putnami projects create` can materialise it, which is the scaffold
extension's contract, not this one's. Inventing a build nature for either would
add a classification axis with no behaviour behind it.

The host platform is `runtime.GOOS/runtime.GOARCH` of the machine running the
build.

### Platform-sensitive projects

Build tags, CGO, hand-written assembly, and platform-specific source files are
**explicit configuration**, never inferred. `build` does not scan for
`//go:build windows` or `.s` files and quietly widen the matrix: a heuristic that
adds platforms is a heuristic that adds minutes, and it does so on exactly the
projects whose authors are best placed to say what they need. Declare the
platforms you actually require:

```json
{
  "options": {
    "@putnami/go": {
      "platforms": ["linux/amd64", "darwin/arm64"]
    }
  }
}
```

A platform request widens the platform **set**; it does not change the **kind**
of evidence a project owes. A library asked for two platforms is compile-checked
twice and still emits no binary — which is the point, since a library is the
usual home of `//go:build` variants.

### Migration from the implicit four-platform default

`build` used to cross-compile every project for `linux/amd64`, `linux/arm64`,
`darwin/amd64`, and `darwin/arm64` unconditionally. If you relied on that, pick
the replacement that matches *why* you relied on it:

| You relied on `build` for… | Use instead |
|---|---|
| release artifacts for all platforms | `putnami package .` — the release matrix is unchanged and still covers all four |
| one specific non-host platform | `putnami build . --target linux/amd64` |
| a fixed set of platforms, every time | `options["@putnami/go"].platforms` in the project's `putnami.json` |
| proof that the code compiles | nothing — the host build already proves it |

`--target` takes a single value and wins over `platforms`; it is the narrower,
per-invocation request. Both accept the same vocabulary, resolved by the same
code, so no word means one thing to one flag and something else to the other:

| Value | Resolves to |
|---|---|
| `linux/amd64` | that one platform |
| `linux` | every archive platform for that OS (`linux/amd64`, `linux/arm64`) |
| `freebsd` | an OS outside the archive matrix keeps the host architecture |
| `host` | the machine running the build |
| `windows`, `windows/amd64` | `windows/amd64`, archived as `windows-x64` with `compiled/<name>.exe` |
| `all` | the four archive platforms: `linux` and `darwin`, on `amd64` and `arm64` |

`all`, and a project that declares no `platforms`, mean the distribution matrix.
Windows support is suspended, so Windows is outside it: a project that wants a
Windows binary or archive names `windows/amd64` (or `windows`) in `platforms`.

`platforms` additionally accepts a list — a JSON array in `putnami.json`, or a
comma-separated string on the command line. Duplicates are dropped and the
requested order is preserved, so one spec always resolves to one set. A value
that is neither a platform string nor an array of them fails the build with a
diagnostic naming the offending value, rather than being passed to the toolchain
as a `GOOS`.

### Why the platform set is in the cache key

Both flags are **plan-time parameters**: the orchestrator resolves them before
the task runs and folds them into the task's cache key, so a compile that
covered one platform set is never served as the answer for another. The set is
passed *into* the build task rather than read by it, because a value the task
discovered for itself would change the bytes it produced without changing where
those bytes were stored.

The **default** set is the host, and the host is a property of the machine, not
of the parameters — so `build-compile` also declares the `hostPlatform` runtime
input, which puts `GOOS/GOARCH` in its key. Other key components differ between
platforms only as a side effect of what they identify: the runtime toolchain
identity, which hashes the host platform for every task of this extension, and
the implementation digest of an installed `@putnami/go`, which reads its
platform binary. A side effect is not a contract, and cache entries are shared
between developer machines and CI on purpose, so without that declaration a
darwin laptop's entry could be restored on a linux runner: the app's `bin/<name>` would
be a Mach-O binary, and a library's compile-check verdict would be reused across
operating systems even though `//go:build linux` files are only ever compiled on
linux — so linux-only compile errors would pass CI.

> `test-exec` had the same gap. It now keys on the test identity, which names
> the platform its binaries are built for and folds the host platform.

### Settings the Go tools read

Go tools never read the Go settings of your shell. A setting that changes
what `go`, golangci-lint or staticcheck produces is written in the workspace
configuration, the keys of the tasks that run those tools read it, and the
CLI hands it to them.

These settings live in `options["@putnami/go"].environment`, of
`putnami.workspace.json` or of a project's `putnami.json`:

- the build flags and experiments: `GOFLAGS`, `GOEXPERIMENT`, `GOFIPS140`,
  `GO111MODULE`, `GO_EXTLINK_ENABLED`, `GODEBUG`, `GOINSECURE`, `GOVCS`;
- the architecture levels: `GO386`, `GOAMD64`, `GOARM`, `GOARM64`, `GOMIPS`,
  `GOMIPS64`, `GOPPC64`, `GORISCV64`, `GOWASM`;
- the cgo tools and flags: `GCCGO`, `CC`, `CXX`, `FC`, `AR`, `PKG_CONFIG`,
  `CGO_CFLAGS`, `CGO_CPPFLAGS`, `CGO_CXXFLAGS`, `CGO_FFLAGS`, `CGO_LDFLAGS`,
  and each of their `_ALLOW` and `_DISALLOW` variables;
- the test runtime: `GORACE` and `GOTRACEBACK`, read by the test runs only.

```json
{
  "options": {
    "@putnami/go": {
      "environment": { "GOFLAGS": "-tags=netgo", "CGO_CFLAGS": "-O2" }
    }
  }
}
```

Each of them keys exactly the tasks that run a Go tool: the build, describe,
tidy, tidy check, lint, test and package tasks. The others live in a
committed file: `GOOS` and `GOARCH` in `options["@putnami/go"].platforms`,
`CGO_ENABLED` in `options["@putnami/go"].cgo`, `GOPROXY` in
`registries.go.proxy`, `GOPRIVATE`, `GONOPROXY` and `GONOSUMDB` in
`registries.go.private`, and `GOSUMDB` in `registries.go.sumdb`.

The extension sets `GOCACHE`, `GOMODCACHE`, `GOCACHEPROG`, `GOWORK` and, for
a managed toolchain, `GOROOT` itself, so an inherited value of those moves no
key and reaches no Go tool: every go command that builds or tests names the
`go.work` at or above its project, and the key holds that file.

The key holds the project's share of the workspace root's `go.work`, not its
bytes: the `go` and `toolchain` lines, the `godebug` settings, every
`replace`, every `use` outside the workspace root, and the project's own
`use` entry. A `use` added or removed for another module of the workspace, a
comment or a layout change keeps the key. A workspace module the project
imports reaches the key through the project's `go.mod`, where
`putnami projects sync` writes a relative `replace` for it; run it after you
edit the `use` entries. The version selection, replaces and excludes of a newly
used module's `go.mod` do not move other projects' keys, and `--impacted`,
which compares the same shares, does not select those projects either. A `go.work` that does
not parse, uses one directory twice or spells a backslash in a `use` keys the
whole file. `go.work.sum` keys whole.

A run whose shell sets one of these settings to another value than the
configured one stops before it runs a task, with a diagnostic that names the
line to write and, under it, the projects whose tasks read the setting with
the value they run with and the file it comes from; projects that run it with
another value, or with a value from another file, get a line each. An equal
value passes. It stops for every task that reads the setting through its cache
key or receives the configured settings, cached or not, such as a workspace
install: `putnami install` stops on a shell `CGO_ENABLED` or `GOPROXY`, and so
does a task whose identity a cached task's key folds. A task that keeps the
shell's environment and whose identity no key folds, such as serve, run,
publish, or the `deps-edit`, `deps-upgrade` and `project-setup` tasks, which
edit modules, reads the shell's value and is not refused. A variable of the
settings that live in a committed file, such as `CGO_ENABLED` or `GOPROXY`,
stops the run whatever its value: write the entry the diagnostic names, and
unset the variable. A `putnami` run that a task of another run starts, such as
an integration test that builds a fixture, inherits the settings that run
hands its Go tasks, so start it without them: its diagnostic prints
`env -u <variable> … putnami <command>` with the variables it refused, such as
`env -u CGO_ENABLED putnami <command>` under `--race`. A machine variable,
such as `PKG_CONFIG_PATH`, `CPATH`, `LD_LIBRARY_PATH` or `SDKROOT`, is passed
to the tools, its digest is in the key of every cached Go task, and it is
never refused.

Every cached Go task runs with `GOENV=off` and `GOTOOLCHAIN=local`: `go`
ignores the file `go env -w` writes, so a value written there no longer
applies. Putnami asks `go env` for `GOOS`, `GOARCH` and `CGO_ENABLED`, the
settings whose default the host decides, and keys every Go task on the
answer. The resolved paths of the C compilers, `pkg-config`, `ar` and `git`
are in the key too, and so are a `go.work` or a `staticcheck.conf` above the
workspace and the git configuration that decides the VCS stamp, without its
credentials.

### Why test files are not in the build cache key

`build-generate`, `build-describe` and `build-compile` declare their sources as
`["**/*.go", "!**/*_test.go"]`. `go build` never compiles a test file, and
describe's host binary is a `go build` of the project's main package, so no byte
these tasks emit is a function of one — the same rule the classification scan
above applies.

The exclusion matters most on `build-describe`, which carries the `^describe`
edge: every dependent reaches its dependencies through it, and a dependent's
`compile` sits behind its own `describe`. `test-exec` no longer does: it keys on
the identity of its test binaries and on describe's declared outputs. A test file in
describe's key therefore moves the identity of a project's whole dependent
closure. Measured on this repository with a warm cache, one blank line appended
to a `go/framework/http` test file re-ran 12 cacheable tasks across four
projects while the exclusion was missing, and one — the owning project's own
`test` — with it.

Describe's feature evidence still names the project's source binding, and the
binding does cover test files, specs and `putnami.features.json`. So
`build-describe` declares `cache.sourceBound`. A test-only edit keeps every
key. The CLI stores describe's entry at a key that also binds the binding, so
the first run after the edit executes the owning project's describe and stores
a second entry, and a later run at either tree hits its own entry. Its
dependents keep their keys and their hits. Describe declares the committed
`schema/feature-evidence/go-framework.json` as an output, so a hit also
restores the committed evidence of the binding it was stored at. The binding
also covers the committed sidecars describe converges (`schema/openapi.json`,
`schema/http-routes.json`, `schema/grpc-services.json`, `schema/config.json`,
`infra/requirements.json`).
When describe changes one, the CLI executes it once more at the binding of the
converged tree, so the evidence a run leaves names the tree it leaves. See [Source-bound tasks](../../../tooling/doc/03-jobs-&-caching.md#source-bound-tasks).

`test-exec` declares `**/*_test.go`, because it runs those files: excluding them
there would serve a stored verdict for a test the run never executed.

## Input resolution for go:embed

The manifest lists `go-embed:build` and `go-embed:test` in
`runtime.inputSelectors`. The extension expands them when it receives the
`__putnami input-resolve` control call, run from the workspace root and
answered before command dispatch. For each asked input, the answer lists the
files the core's cache key reads for that selector, as project-relative slash
paths, sorted:

- every Go source the embed scan reads, and the regular referent of each Go
  source link it reads; `go-embed:test` also reads `_test.go` sources
- every file a `//go:embed` directive of those sources names
- every Go source link the input's own patterns select, and its referent

The answer also states a basis: the pattern sets whose digest
(`InputBasisDigest`) the core records. While that digest is unchanged, a fresh
answer equals the recorded one, so the core keeps it. The basis selects every
path whose bytes, existence, kind or link target the answer read:

| Set | Kind | What it covers |
| --- | --- | --- |
| `**/*.go` without ignored paths, and without `_test.go` for build | content | the sources the scan parses |
| each link referent | content | the source a link resolves to |
| `**/go.mod` in any letter case, without ignored paths | listing | the module boundaries the scan stops at |
| the input's patterns | listing | the Go source links they select |
| each directive with `/**`, and each proper prefix of it | listing | what a directive matches, and the paths it is resolved through |
| each proper prefix of an input pattern, its literal names in any letter case | listing | the directories the core opens or lists to expand it |
| the directories a referent is reached through | listing | the path of each referent |
| the `go.mod` of each directory between the project and a listed file | listing | a nested module a listed file would cross |

Ignored paths are those the scan skips: anything under `testdata` or `vendor`,
and any name that starts with `.` or `_`. A path copied into the basis matches
itself alone: `*`, `?` and `[` become `[*]`, `[?]` and `[[]`, and a leading `!`
or `git:` starts with a one-character class.

An input the basis cannot bind is an error answer; the other inputs of the
call are answered. The answer is an error when:

- the selector is not `go-embed:build` or `go-embed:test`
- a pattern starts with `git:`, which selects from Git's candidate list
- a pattern climbs out with `..`, or is not a clean relative slash path
- a directive matches no file, or the core's own rules refuse a target or a
  link
- a listed path holds a backslash or is not valid UTF-8

Some reads follow a link or a file system's spelling rules, which the digest
does not see. Each one makes the input an error rather than an answer that
could go stale under an unchanged digest:

- a `go.mod` that is a link, in a directory the scan visits or between the
  project and a listed file: the scan follows it
- a link at a path a proper prefix of a directive matches: `filepath.Glob`
  follows it
- a link at a path a proper prefix of an input pattern without `**`
  matches, or on the literal prefix of a `**` pattern
- a glob metacharacter in the absolute directory of a package with
  directives, or in the absolute project directory when an input pattern has
  no `**`: `filepath.Glob` reads that directory as a pattern
- a Go source link whose target names a directory and climbs out of it with
  `..`: the scan resolves the link through that directory
- a project directory that is a link, or not a directory
- a name opened in another letter case than the one on disk, on a
  case-insensitive file system: the basis matches names exactly
- a byte outside ASCII in the literal prefix of an input pattern: the basis
  cannot list the Unicode spellings a file system resolves it to

### What the selectors read

The task inputs name `go-embed:build` beside `**/*.go` and `!**/*_test.go`,
and `go-embed:test` beside `**/*.go`, each with `!**/.gen/**`. The core hashes
the relative path and exact bytes of every file the answer lists, an ignored
file and a payload named `*_test.go` included, so an edit to an embedded asset
moves the key even when no Go source changes.

- `go-embed:build` reads no directive of a `_test.go` source, and
  `go-embed:test` reads them, so a file only a test embeds is a test input
  alone.
- The scan reads every source that could build on any platform or with any
  custom tag, so a directive that matches nothing in an alternate-platform
  source is an error on every host.
- Build constraints are read from leading Go comments only: a `//go:build`
  line inside `/* ... */` does not exclude a source, and a legacy
  `// +build` line needs the blank line before the package clause.
- The Go files under `.gen`, which another task writes during the run, are no
  source input and their directives are not read. A file under `.gen` that a
  directive names is listed.
- Plain `out`, `dist` and `node_modules` directory names do not hide a Go
  subpackage from the scan.
- A `.go` source link is read when its relative target is a regular file in
  the same Go module; its directives resolve against the link's package
  directory. An absolute, broken, chained, escaping or irregular source link
  makes the input an error. The scan does not traverse a directory link, and
  a directive that names a link is an error.

A portable run binds each listed file. It refuses, naming the task and the
path, a listed file that Git ignores beneath `.gen`, `node_modules`,
`.putnami` or a declared generated output: the source snapshot would omit
those bytes.

## Execution Flow

A step that the project gives no work is not planned: its gate is decided once per plan, from
the project's files, and kept until one of them changes.

- **Config merge** is planned when the project or a member of its dependency
  closure has `conf/.env.yaml` or `conf/.env.<env>.yaml`.
- **Infra** is planned for a workload, and for a project that holds a
  `.gen/requirements.json` or a `.gen/infra/runtime.json` an earlier workload
  build left, which its run clears.
- **Tidy** stays planned: whether a module is tidy is the go command's answer
  over its imports.
- **Generate** stays planned: its key reads the project's sources, and every
  dependent reaches them through it.

1. **Tidy** (unless `--skip-deps`). With `--tidy=false` or `--fix=false`, both
   the default when the `CI` environment variable is set, build runs
   `go mod tidy -diff` instead and
   writes neither file: an untidy module fails with the diff and names
   `putnami build --tidy --fix --projects <project>`. The check runs offline,
   against the module cache, and reaches no proxy: run `putnami install`
   first on a fresh machine, which fills the module cache. A check that
   cannot resolve the module graph skips with a warning, cached under the
   check's key, when every failed lookup is for a module `go.work` uses or
   replaces, as when a `go.mod` requires a framework version only a `go.work`
   replace provides. A lookup `GOPROXY=off` refuses names the package it
   could not resolve, such as `go.putnami.dev/protocol/features/spectest`: it
   counts as a lookup of the module `go.work` provides at the longest leading
   path, here `go.putnami.dev/protocol/features`. Any other failed lookup fails the check with a
   diagnostic that names the module and `putnami install`. The check's key
   holds `go.work`, the module's Go sources, its dependency closure's Go
   sources, `go.mod` and `go.sum`, and the Go settings, so an import change
   re-keys a cached skip.
   Otherwise:
   - Scans Go imports for matches against workspace modules
   - Adds `replace` directives to `go.mod` for workspace dependencies
   - Runs `go mod tidy`, unless module downloads are off (`registries.go.proxy`
     is `["off"]`, or the run is offline). Tidy resolves the full module graph — every imported
     package's test dependencies, and a fresh version query for each
     requirement it has to add — which is wider than the build list `putnami
     install` warms, so an offline run reports the phase as a no-op, logs why,
     and leaves `go.mod`/`go.sum` as it found them. `registries.go` is a
     cache-key input of `build-tidy`, so that entry is reused by the next offline build
     of the same tree and never answers a run that can resolve modules. A tidy
     that ran and failed is still an uncacheable skip, so a transient network
     failure is retried rather than recorded.
   - Reports a `warning` diagnostic when a successful tidy added a workspace
     module to `go.mod` (test-only imports count: tidy requires what
     `_test.go` files import). The release-set probe derives a published
     member's dependencies from the *committed* `go.mod`, so a requirement
     that only exists after tidy is absent from the release-set plan and
     `package~go` refuses the module. The remedy is to commit `go.mod` and run
     `putnami projects sync` so every dependent's replace closure follows.
     The replaces sync writes cover the modules module-mode tidy reads, no
     more: a module of the transitive require graph that no loaded package
     belongs to gets no replace. The `// indirect` requires tidy keeps, and the
     replaces for modules no source of the project imports, are module-graph
     edges: they order and key the build like any edge, but they are no
     import, so neither the visibility check nor the architecture contract
     counts them as a project dependency.
   - Reports a `warning` diagnostic when tidy had to look up a package
     (`go: finding module for package`) or raised a requirement `go.mod`
     already names. This happens when the version `go.mod` requires lacks an
     imported package, even though `go.work` selects a version that has it:
     tidy runs in module mode and asks the module proxy for the latest
     version that provides the package. The answer changes when a release is
     published. A raise with no lookup comes from the selection over the
     dependencies' own `go.mod` files, which the committed `go.mod` does not
     record either. The diagnostic names the module, each package with the
     module and version tidy picked, and each raised requirement, and the task
     ends as an uncacheable skip. A package a directory `replace` resolves is
     no lookup, even though tidy prints `go: found` for it. Tidy's rewrite of
     `go.mod` and `go.sum` is kept: commit it, and the next tidy looks
     nothing up and caches as usual.
   - Syncs `go.mod` dependencies back to `putnami.json`
2. **Generate**:
   - Parses non-test Go sources
   - Runs static codegen visitors
   - Writes generated schemas under `.gen/schema/`
   - Copies committed schemas to `schema/` unless `options.generate.schema=false`
3. **Describe** (only for projects that import `go.putnami.dev/app`):
   - Requires an app import in authored, non-test Go source; generated client
     wiring alone does not make a CLI a describable framework application
   - Compiles the configured describe entrypoint for the host platform, with the
     compile step's build configuration (everything but `-ldflags`, which reaches
     the link action alone)
   - Runs it with `PUTNAMI_DESCRIBE=all`
   - Captures artifacts emitted by `app.Describer` plugins
   - Merges duplicate `schema/openapi.json` producers deterministically
   - Commits `schema/feature-evidence/go-framework.json` when the app writes
     feature evidence and the project commits its schemas, and removes it
     otherwise, so the cache entry never captures evidence an earlier run left
   - For projects whose `go.mod` does not require `go.putnami.dev/app`, this
     step is pruned from the plan entirely (via a step `activation` gate)
     instead of being scheduled and skipped. Its dependents reconnect to
     `generate`, so the plan shape is unchanged for framework apps.
4. **Compile**:
   - Resolves the platform set from the plan-time `--target` / `platforms`
     parameters; with neither set, the set is the host alone
   - **Libraries** (no `package main`): runs `go build ./...` once per resolved
     platform and emits no binary — except that the ordinary host-default step
     is pruned when the same top-level invocation also runs `test` and `lint`
   - **Applications**: auto-detects entry points (`cmd/*/main.go`, then `.`),
     applies the `--entrypoint` override if provided, and executes `go build`
     with the configured flags
   - Copies binary to `--install` path if specified
   - An explicit platform request additionally applies the distribution-flavoured
     defaults (`-trimpath`, CGO off unless `--cgo` says otherwise) and writes the
     platform-partitioned `bin/<platform-suffix>/` tree
5. **Infra** (workloads only):
   - Merges the committed `infra/requirements.json` of every project in the
     workload's dependency closure (the closure arrives on the job context)
   - Applies `<workload>/infra/overrides.json`
   - Resolves the runtime block: an authored `<workload>/infra/runtime.json`
     wins and the run removes its stale defaults sidecar; otherwise framework
     defaults are synthesized and written to `<workload>/.gen/infra/runtime.json`
   - Writes `<workload>/.gen/requirements.json` atomically
   - Findings (a malformed contribution, a merge conflict, an unused override)
     are reported as task warnings and never fail the build. A failed write or
     removal fails it
   - Not planned for libraries (see [Project classification](#project-classification)),
     unless a library holds an output an earlier workload build left
   - Does not depend on compile: it reads no binary and its key does not fold
     the compile key. Write serialization of `.gen` still orders it after the
     compile, an edge that keeps none of the compile's files, so a cache hit
     of the compile can serve its result without the executable
   - Cached. The key holds every file the step reads: the committed
     `infra/requirements.json` of every project in the closure, with that
     project's path, and the workload's `infra/runtime.json` and
     `infra/overrides.json`. A change to a dependency's requirements, or a
     project that joins or leaves the closure, moves the key. The key also
     moves with the project type and with the extension's code, which holds the
     runtime defaults. No commit, ref or checkout path reaches the key
   - Both files declare `emptied`:
     the engine removes them before the step executes and on a cache hit of
     an entry that records them absent. A library and a workload that declares
     nothing report a skip, which is cached as the manifest's absence, so an
     unchanged library runs no aggregation on the next build and a hit never
     leaves a manifest an earlier run wrote. A cache hit restores
     `.gen/requirements.json` and, without an authored runtime,
     `.gen/infra/runtime.json`, and removes whichever the entry records
     absent. A cache hit does not repeat the findings
   - The `package` command's `deployment` step writes the same aggregate as
     the workload's deployment declaration (see
     [Package](package.md#deployment-channel))

### Batched compile

The compile step of the projects of one wave runs in one runtime process.
The policy sets `waitsForPeers`: a ready compile waits for the compiles of
its batch family that are not ready yet and that depend on no compile. The
process runs one `go build` for the libraries of a Go workspace and one for
its applications. Each `go` process probes its tools and
compiles the standard library it needs, so fewer processes do less work.
The members of one `go build` share their `go.work` and their Go
settings.

- **Libraries** compile-check in one `go build` of their own, with the
  pattern `./<project>/...` of each member, which stops at a nested module
  as a solo `./...` does.
- **Applications** link into a scratch directory, and each binary moves
  to its own project's `bin/`. Two entrypoints of one package name, such
  as two `cmd/server`, go to two `go build` runs, because `go build -o`
  names a binary by its package.
- **A failed `go build`** runs each of its projects alone, a few at a
  time, so each project reports its own errors.
- **A project builds alone** when it sets `version-var`, `platforms`,
  `target`, `entrypoint`, `output_path` or `install`, or when an
  entrypoint has build tags of its own.

Set `batch-max-projects` in `options["@putnami/go:build"]` to cap how
many projects share one `go build`, as for [tests](test.md#batch-size).

## Usage

### Basic

```bash
putnami build .
```

Compiles for the host platform. This is the default for every project nature.
For a library, this standalone form always plans `build~compile`; only the
combined top-level validation trio can reuse test+lint compile evidence.

### Cross-compilation (opt-in)

```bash
# Linux x86-64
putnami build . --target linux/amd64

# macOS Apple Silicon
putnami build . --target darwin/arm64

# Windows x86-64
putnami build . --target windows/amd64

# An explicit set, in one invocation
putnami build . --platforms linux/amd64,darwin/arm64

# The four archive platforms, without going through `package`
putnami build . --platforms all
```

Or per project, so every `build` of it covers the same set:

```json
{
  "options": {
    "@putnami/go": {
      "platforms": ["linux/amd64", "linux/arm64"]
    }
  }
}
```

CGO is automatically disabled when cross-compiling. Enable it explicitly with `--cgo`.

### Custom output path

```bash
# Write binary to a specific path
putnami build . --output_path ./bin/api-gateway
```

### Production binary

```bash
# Strip debug info and symbol table (smaller binary)
putnami build . --ldflags "-s -w"

# Inject version at link time
putnami build . --ldflags "-s -w -X main.version=1.2.3"

# Reproducible build (remove local file system paths)
putnami build . --trimpath --ldflags "-s -w"
```

### Debugging

```bash
# Disable optimisations and inlining (for use with dlv)
putnami build . --gcflags "-N -l"
```

### Build tags

```bash
putnami build . --tags "integration,mock"
```

### Fast rebuild (skip dependency sync)

```bash
putnami build . --skip-deps
```

### Install binary to a known path

```bash
# Copy the compiled binary to bin/api-gateway (relative to workspace root)
putnami build . --install bin/api-gateway
```

## OpenAPI generation

Go projects can produce `schema/openapi.json` from two sources:

- `build-generate`: a static AST visitor records direct `go.putnami.dev/http` server routes.
- `build-describe`: runtime `app.Describer` plugins such as `go.putnami.dev/openapi` write full-fidelity specs from configured plugins.

When both write `schema/openapi.json`, the describe runner merges the documents
by path and method so one HTTP surface does not replace another. JSON output is
canonicalized before writing: object keys are stable, parameters are sorted by
location/name, and schema `required` lists are sorted. Framework OpenAPI plugins
emit that canonical form directly, so publication preserves the exact bytes and
contract hash used by in-process client generation when publication only
reapplies the object-key and trailing-newline format. A merge or normalization
of provider-authored values is a semantic contract change. If a non-OpenAPI schema
has multiple producers with different content, the build fails with a diagnostic
instead of overwriting silently.

Canonicalization normalizes structure, never the values you declare:

- Everything under `default`, `example`, `examples`, `enum`, `const` and any
  `x-` extension is copied verbatim. A default of `["validate", "render"]` keeps
  that order, and a business field named `required` or `parameters` is not
  mistaken for the OpenAPI keyword of the same name.
- `servers`, `security` and `tags` keep the order you declared and are only
  deduplicated. The first server is the default base URL and a `security` array
  is an ordered list of alternatives, so sorting them would rewrite the
  contract.
- When both producers describe the same value, the describe document wins whole
  rather than field by field: a static stub's guessed example cannot leave
  fields behind inside the example the provider declared.

Multi-binary projects must make the describe binary unambiguous. If a project
has more than one `cmd/*/main.go` and no root `main` package, set:

```json
{
  "options": {
    "@putnami/go": {
      "describe": {
        "entrypoint": "./cmd/api"
      }
    }
  }
}
```

`options["@putnami/go"].entrypoint` is also used as a fallback when it already
names the canonical application binary. For one-off runs, pass
`--describe-entrypoint ./cmd/api`.

## HTTP route inventory

Framework HTTP servers emit `schema/http-routes.json` during describe mode. The
artifact uses `putnami.http-routes.v1` and is built from the configured runtime
route registry, so typed API routes and direct `http.ServerPlugin` routes are
included even when OpenAPI is disabled. Named parameters are preserved as
single-segment templates, methods are canonicalized, and the output carries a
stable digest.

Catch-alls, wildcards, and other patterns that cannot be represented safely by
v1 fail the build with an `http_routes.unsupported_pattern` diagnostic instead
of widening the public edge route.

`build-describe` is the one writer of the committed inventory. It commits the
inventory without its `digest`, which stays in `.gen/schema/http-routes.json`
for package and deploy; a reader derives it from the routes. Two pull requests
that change different routes therefore do not conflict on the file. The task fails on drift: when the inventory a build writes, or a cache hit restores, differs from
the committed `schema/http-routes.json`, the build fails with
`generated-output-drift`. The worktree then holds the regenerated inventory:
commit it. Outside CI, and without `--fail-on-drift`, a build, test, lint or
serve run warns on that drift instead: it passes with the refreshed inventory
and asks for its commit. A stale inventory never lands silently. When two pull requests that
change the same route conflict on the file, rebuild the project rather than
merging the file by hand.

## gRPC service inventory

An app that composes a `go.putnami.dev/grpc` surface emits
`schema/grpc-services.json` during describe mode. The artifact uses
`putnami.grpc-services.v1` and lists every service the native server, the
Connect gateway and the api bridge registered. A validation failure in the app
fails the build with a `grpc_services.*` diagnostic.

Before it promotes any schema, describe checks the inventory this run wrote,
or that build-generate staged, with the protocol module
`go.putnami.dev/protocol/grpc-services`. The document must parse strictly,
name the `putnami.grpc-services.v1` protocol, validate, carry the digest of
its services, and be byte-identical to the protocol's canonical form. The
check runs whether or not the project commits its schemas, because with
`options.generate.schema=false` the `.gen` copy is the one consumers read.

A document that fails the check fails the build with the protocol's own
`grpc_services.*` diagnostic, on `.gen/schema/grpc-services.json`. A document
that validates but is not byte-identical to the canonical form fails with
`go.describe.grpc_inventory_not_canonical`: describe never rewrites producer
bytes. An inventory describe cannot read also fails the build. In each case
the run commits no schema file and removes none, so the committed inventory
and the other committed sidecars keep the last successful run's bytes.

A valid inventory is committed verbatim. Its one
producer is the app's describe binary, so a differing copy an earlier run left
in `.gen` is replaced, not reported as a second producer. The check never
reads the committed copy, and a `.gen` leftover that this run neither wrote nor
staged is not checked or promoted. Describe validates the document; it does
not act on the services it lists.

The file is present only when the app composes a gRPC surface. Its absence
leaves service facts unavailable; an emitted empty services list records a
collected empty surface. A successful describe
that writes no inventory removes the committed copy, as it does when the
project does not commit its schemas. A failed describe leaves it as it was.

## Dependency Management

The build job maintains a two-way sync between `go.mod` and the project's `putnami.json`:

### Automatic discovery (Go imports → putnami.json)

When your Go source imports a module that belongs to another workspace project, the build:

1. Adds a `replace` directive to `go.mod` pointing at the local path
2. Runs `go mod tidy` to materialise the `require` entry
3. Adds the project to `dependencies` in `putnami.json`

**Example — source imports `go.putnami.dev/http`:**

```go
import "go.putnami.dev/http"
```

After build:

```
# go.mod
replace go.putnami.dev/http => ../../go/framework/http

require go.putnami.dev/http v0.0.0-00010101000000-000000000000
```

```json
// putnami.json
{
  "dependencies": ["go.putnami.dev/http"]
}
```

### An import go.mod does not require

`go.work` builds an import of a workspace module that the importing `go.mod`
does not require. A module-mode build, `go mod tidy` included, cannot resolve
it. A common case is a module nested inside a required one: requiring
`example.com/provider` does not provide `example.com/provider/client` when
`provider/client` has its own `go.mod`.

The workspace probe reads every `.go` file of each module that `go mod tidy`
reads, and for each such import it:

1. Adds the dependency edge, so a change to the imported module selects the
   importer under `--impacted` and changes its cache key.
2. Reports an `unrequired-import` warning on the importer's `go.mod`, which
   names the two lines to add:

```
putnami: warning: [warning] consumer/go.mod: example.com/consumer imports example.com/provider/client, which this go.mod does not require: go.work resolves the import and a module-mode build does not; add `require example.com/provider/client v0.0.0` and `replace example.com/provider/client => ../provider/client` (unrequired-import)
```

Like `go mod tidy`, the probe skips the directories that the `go.mod`
`ignore` directive (Go 1.25) names, with everything below them. A path that
starts with `./` names one directory under the module root. Any other path
names every directory with that path, at any depth. An import in an ignored
directory adds no edge and no warning, unless a package outside the ignored
directories imports the package that holds it: the go command builds that
package, so the probe reads it too.

### Manual declaration (putnami.json → go.mod)

You can also declare dependencies manually in `putnami.json`. For each workspace dependency with a `go.mod`, the build adds the `replace` directive automatically on the next run.

## Output Location

Every step of one command shares a single output directory,
`.putnami/out/{project}/~{command}/`, and each step owns an exact subpath of it.
Unless `--output_path` is specified, the binaries are written to:

```
# host build (the default)
.putnami/out/{project}/~build/bin/{binary-name}

# explicit --target / platforms request, and every `package` run
.putnami/out/{project}/~build/bin/{platform-suffix}/{binary-name}
```

The host build is unpartitioned because there is exactly one platform to name,
and naming it would make the path depend on the machine that produced it. An
explicit platform request keeps the partitioned tree the package channels index
by. Libraries write no `bin/` at all.

The binary name is derived from the project name. The output tree holds no
version file: a compile key does not read the release line's version, so a file
naming it would go stale on a cache hit. A binary that reports its version gets
it from `version-var`, which puts the version in the key.

## Declared Outputs

The manifest states each task's filesystem footprint (the v3 task contract), so
the cache captures a declaration instead of guessing from a directory snapshot.
Every declared output has exactly one owning task:

| Task | Owns | Root |
|------|------|------|
| `build-generate` | `.gen/`, except the ceded subpaths listed below | project dir |
| `build-describe` | `.gen/schema/`, `.gen/design/`, `.gen/migrations.json`, `.gen/migration-bundle/` | project dir |
| `config-merge-exec` | `.gen/conf/.env.<APP_ENV or local>.yaml` (via the `mergedConfig` port) | project dir |
| `config-merge-test-exec` | `.gen/conf/.env.test.yaml` | project dir |
| `build-infra` | `.gen/requirements.json`, `.gen/infra/runtime.json` | project dir |
| `build-compile` | `bin/` | per-command output dir (`build` only) |
| `build-cross-compile` | `bin/` | per-command output dir (`package` only) |
| `test-exec` | `coverage.out`, `coverage.html` | per-command output dir |
| `test-identity-exec` | `test-identity.json` | per-command output dir |
| `package-go` | `go/` | per-command output dir |
| `package-archives` | `archives/` | per-command output dir |
| `package-docker` | `docker/` | per-command output dir |
| `config-extract-exec` | `schema/config.json`, `schema/config.jsonschema.json` | project dir |

Every output above except `.gen/` may legitimately
be absent after a successful run — coverage is not instrumented for a project with `coverage: false`, a dry-run package writes no channel directory,
a project that contributes no migration operation has no bundle, a library
or a workload that declares nothing has no `.gen/requirements.json`, a project with
nothing to merge writes no merged config file, a workload that authors
`infra/runtime.json` gets no runtime defaults file,
and a library's `bin/` is empty because its build evidence is a compile check.

`build-describe`'s `.gen/schema/` also declares `emptied`.
The engine empties it before the task executes, including a describe that
skips because the project has no main package, and on a restore of an entry
that records it empty. Nothing committed lives under it. The task itself
rebuilds `.gen/schema/` from generate's staged copy before the describe binary
runs.

`build-generate` does NOT own every subpath of `.gen`. It declares the subtree
with eleven paths excluded. Six of them exist because it runs FIRST and its
snapshot predates everything `build-describe` writes there — so a run serving
both tasks from cache used to restore a `.gen` missing all of it; four of those
`build-describe` declares, at the documented contract path rather than a
private staging copy. `.gen/deployment.json` is ceded for the same reason: the
`package` command's `deployment` step writes it after generate's snapshot and
declares it as its one output, emptied (see
[Package](package.md#deployment-channel)). `.gen/requirements.json` and
`.gen/infra/runtime.json` are ceded for the same reason: the `build` command's
`infra` step writes them after generate's snapshot and declares them, both
emptied. `.gen/layers/` is ceded to `cloud-image-layers`
of `@putnami/cloud`, and `.gen/site-content/` to `cloud-site-content-generate`
of `@putnami/cloud`, which declare them. The last, `.gen/conf/`, is ceded for
the opposite ordering: `config-merge` runs BEFORE generate, so generate's snapshot adopted
whatever merged file was on disk at capture and its restore deleted the file
whenever the snapshot lacked it, while a `config-merge` cache hit reproduced
nothing because the task declared no output:

| Ceded subpath | Owner | The later reader that made it a defect |
|---|---|---|
| `.gen/schema/` | `build-describe` | `@putnami/clientgen` discovery and `go/framework/api` read `.gen/schema/openapi.json` in PREFERENCE to the committed sidecar. The output declares `emptied`, so neither clientgen key hashes it: they fold describe's key |
| `.gen/design/` | `build-describe` | `@putnami/sdd`'s feature projection and `putnami context` read `.gen/design/graph.json` |
| `.gen/migrations.json` | `build-describe` | none; ceded so a project that stops contributing migrations cannot have a stale dump resurrected |
| `.gen/migration-bundle/` | `build-describe` | release-set migration publication, deploy, `database.ApplyBundle`, the database test provider |
| `.gen/deployment.json` | `package-deployment` | the publication of the workload's release-set member of kind `deployment` |
| `.gen/requirements.json` | `build-infra` | deployers and `putnami cloud infra plan` read the workload's aggregated manifest |
| `.gen/infra/runtime.json` | `build-infra` | none: it shows operators the runtime defaults. Ceded so that a `build-infra` cache hit restores it after `build-generate` deleted it |
| `.gen/layers/` | `cloud-image-layers` of `@putnami/cloud` | the Cloud image-layer check and the image packaging step read the produced layers |
| `.gen/site-content/` | `cloud-site-content-generate` of `@putnami/cloud` | the Cloud site-content validation, packaging and publication read a site project's generated sections |
| `.gen/conf/` | `config-merge-test-exec` (`.gen/conf/.env.test.yaml`) and `config-merge-exec` (`.gen/conf/.env.<APP_ENV or local>.yaml`, via the `mergedConfig` port) | `test-exec`'s database binding fallback reads `.gen/conf/.env.test.yaml`; every dependent's `config-merge` reads its dependencies' merged file. The `.manifest.json` sidecar beside them is claimed by nobody: it carries a `generatedAt` timestamp and no consumer reads it |
| `.gen/.describe.lock` | nobody | none: a run-scoped `lockedfile` mutex |
| `.gen/config-deps.json` | nobody | none: a fragment the same describe run folds into `schema/config.json` |

A ceded subpath no task claims is captured by nobody, and that is the
declaration's statement rather than a defect. Both unclaimed
rows are there for determinism: their presence in generate's entry depended on
whether the tree happened to be clean, which alone makes a `cache.deterministic`
task disagree with itself between two equivalent runs.

The two `config-merge` claims name two different files inside one ceded
directory, never the directory itself. The test variant declares its file by
its literal path because it pins `APP_ENV=test`; the build variant reads
`APP_ENV` from the ambient environment, so its path is declarable only through
the `mergedConfig` port. Only one of them may use the port: the plan-time owner
check compares two port-backed outputs by port name under one project, and both
tasks are planned for every project under `build,test`. Both tasks also key on
the dependency closure's `conf/.env.yaml` and `conf/.env.*.yaml` (a `closure`
input), because the merged file is a function of the transitive closure's
source config — a key blind to a dependency's change would restore a stale
merged file on every later hit.

`.gen/schema/` is the one ceded region with TWO producers, resolved as
**generate stages, describe converges**: `build-generate` writes its static
output both to `.gen/schema/` and to `.gen/generate-staging/schema/`, a mirror it
still owns, and `build-describe` rebuilds `.gen/schema/` from that mirror before
it snapshots and merges. That keeps describe's starting tree identical whether
generate executed in this invocation or was served from cache. The mirror is an
internal hand-off between two tasks of this extension: `.gen/schema/<rel>` stays
the only path a consumer ever resolves.

The rebuild REMOVES `.gen/schema/` first. Declared capture walks the declared
directory rather than the job's artifact list, so an artifact whose producer was
deleted from the app — a dropped `proto.New(...)`, an `openapi` plugin that no
longer configures — would otherwise be captured under this run's key and restored
by every later hit on it. A describer that still runs drops its own stale output;
the rebuild covers the one that does not run at all.

Because `.gen/schema/` is owned by a task that runs only for applications, a
project with **no describe phase may not set `options.generate.schema=false`**.
Nothing would restore its `.gen/schema/`, so the suppressed sidecar would leave
the contract with no durable home; `build-generate` refuses the combination and
names the option, the project, the artifact and the reason. The refusal is raised
only when a contract is actually about to be written: the option is inherited, so
a workspace-level default must not fail every library and CLI that generates
nothing.

`build-compile` and `build-cross-compile` declare the same two paths. That is
legal because they never appear in one command, so the per-command output
directory each resolves to is a different directory.

Three footprints are deliberately **not** declared:

- **Everything else written under `<project>/.gen`.** `build-generate` is its
  single producer and owns the subtree whole apart from the ceded subpaths
  above; `config-extract`'s `.gen/config-schema.json` fallback writes into
  generate-owned territory rather than claiming a slice of it. Two shared
  regions stay generate's deliberately: `.gen/infra/` apart from `build-infra`'s
  `runtime.json`, whose fragments `build-generate` deletes at the start of every
  run — the runtime defaults file with them, which `build-infra` writes again
  after it — so its entry is a pure function of its own producers, and whose durable form is the committed
  `infra/requirements.json`, and `.gen/generate-result.json`, whose only reader is
  `build-describe`, before describe rewrites it. What that costs is worth naming:
  a write inside `.gen` survives a cache hit only because generate's own snapshot
  already contained it, so anything a later task produces there and a later task
  reads has to be ceded and claimed.
- **The committed schema and infra sidecars** — `schema/openapi.json`,
  `schema/capabilities.json`, `infra/requirements.json`. These are tracked
  source files whose writer is chosen at runtime by the describe-sole-committer
  rule: `build-describe` commits them for app projects,
  `build-generate` for library and CLI projects. No static declaration can say
  "whichever of these two runs", and naming either would be a false exclusivity
  claim. The converged build-time copy of each lives under `.gen/schema/`, which
  `build-describe` owns. `schema/config.json` is the one exception: it has a
  dedicated producer task (`config-extract-exec`) whose cache hit has to
  reproduce it, so that task is its declared owner.

One known gap is recorded in the manifest rather than silently declared:
`build-tidy` rewrites `go.mod`/`go.sum` but does not declare `mutatesSources`
(that requires the project-scoped `sources` write resource, which would add plan
serialization edges). `serve-run` declares no outputs at all — it is
build-and-exec and a served process is not an artifact — and it declares the
`process` effect with `cache: false`, because a cache hit cannot reproduce a live
process or a bound port.

## Remote build cache

Go's build cache normally lives in a directory on the machine. Since Go 1.24 the
`GOCACHEPROG` variable can name a **helper program** the `go` command starts as a
child and delegates that cache to. This extension ships one, `putnami-go
gocacheprog`, so a machine that starts cold can be served compiled packages
another machine already built.

What it does, per lookup:

1. answers from the local cache under the Go cache root;
2. on a miss, asks the run's cache provider for the object, verifies the bytes
   against the digest it was announced under, and installs them locally. The
   lookups a parallel build issues at the same time travel as one request;
3. after a compile, writes the object locally, answers the compiler immediately,
   and offers the object to the provider in the background.

Every exchange with the provider has a deadline (5 s to connect, 15 s per
lookup, 60 s per upload). A provider that is absent, that hangs up, or that
stops answering is abandoned at the first failure and the helper finishes the
`go` command from the local directory alone; a build never waits on it.

### When it is active

Both of these must hold:

- the run has a **cache provider** that serves an object cache. The orchestrator
  hands every job the provider's socket; there is no socket under `--no-cache`,
  under `--cache-trust none`, or when no provider serves the run, and the helper
  is then not used at all;
- `--remote-build-cache` is on (the default). Pass
  `--remote-build-cache=false` to use the plain local Go cache for a run.

`GOCACHE` and `GOMODCACHE` keep the values they always had. The module cache is
untouched — the helper caches compiled output, not downloads — and `GOCACHE`
is where the helper keeps the compiled objects.

### Trust

Objects carry the provider's trust channel, exactly like task cache entries. A
run under `--cache-trust ci` reads only objects the provider stamped `trusted`;
everything else is a miss and the action is recompiled. A run that asserts no
policy gets the same strict filter: the helper opens up only for the explicit
`--cache-trust any`.

### What is shared, and what is not

A Go action id hashes the toolchain, the build flags, the target platform and
the source files — but also, without `-trimpath`, the **absolute directory** of a
package that is not in `GOROOT`. So the standard library is shared between any
two machines, while a workspace's own packages and its module dependencies are
shared only between checkouts whose paths match. Nothing is ever served for a
different input: a path that differs is a miss, not a wrong hit.

### Where the objects live, and who collects them

The local half spans two directories under the root described in
[getting started](./getting-started.md#toolchain-management):

- compiled objects live in `<cache root>/build`, the `GOCACHE` directory, in the
  `go` command's own format. A `go` command that runs without the helper (a run
  with no provider, a `--no-cache` run) finds them there, so each object is
  stored once on a machine, whichever kind of run compiled it first;
- the helper's lookup records live in `<cache root>/prog`. They are small, and
  they stay apart because the `go` command keeps its own records in `GOCACHE`
  under the same names but in a different format.

Both directories are swept by the same collector: `putnami cache clean` empties
them for a cold rebuild and `putnami cache gc` counts them against the
machine-wide budget.

### Diagnosing it

Export `PUTNAMI_DEBUG=1` in the environment of the `putnami` command (the CLI's
`--debug` flag does not reach the `go` processes a job spawns). Each `go`
invocation then reports what it traded, and a socket that could not be reached
or answer in time is reported once:

```
putnami-go gocacheprog: object cache served 182 objects, offered 3
```

## API Reference

### Flags

| Flag | Default | Description |
|------|---------|-------------|
| `--skip-deps` | `false` | Skip `go mod tidy` and dependency sync |
| `--tidy` | `true`; `false` when `CI` is set | Run `go mod tidy`. Off, check the module files with `go mod tidy -diff` and fail on a diff |
| `--fix` | `true`; `false` when `CI` is set | Write the fixes the build owes its sources. Off, build checks the module files as `--tidy=false` does, whatever `--tidy` says, so `putnami lint,test,build --fix=false` writes no source |
| `--readonly` | `false` | Use `--mod readonly` (same as `--mod readonly`) |
| `--mod <mode>` | — | Module download mode: `readonly`, `vendor`, or `mod` |
| `--target` / `-t` | — | Cross-compile for one platform instead of the host: `os/arch` (e.g. `linux/amd64`). Wins over `platforms` |
| `--platforms` | host | Cross-compile for an explicit set instead of the host: `host`, `all`, or a comma-separated list. Also settable per project as `options["@putnami/go"].platforms` |
| `--output_path` / `-o` | — | Output binary path (absolute, or relative to job output dir) |
| `--entrypoint` | — | Package path to build (e.g. `./cmd/myapp`). Default: auto-detect |
| `--describe-entrypoint` | — | Package path to run for build-time describe/OpenAPI generation |
| `--install` | — | Copy compiled binary to this path (relative to workspace root) |
| `--ldflags` | — | Linker flags (e.g. `-s -w -X main.version=1.0`) |
| `--gcflags` | — | Go compiler flags (e.g. `-N -l` for debugging) |
| `--asmflags` | — | Go assembler flags |
| `--tags` | — | Build tags, comma-separated |
| `--race` | `false` | Enable race detector |
| `--trimpath` | `false` | Remove local file system paths from binary |
| `--cgo` | auto | Enable CGO (disabled automatically when cross-compiling) |
| `--buildvcs` | auto | Stamp version control information (revision, commit time, modified state) into the binary. Absent keeps Go's default, which stamps it inside a repository; in a checkout whose `.git` is a file (a git worktree or a submodule), Go does not find that checkout's repository and stamps nothing, another repository, or an error, so absent means `false` there. `false` builds the same bytes at every commit whose compiled sources are unchanged; together with no `version-var`, the binary does not change between builds that differ only in their version |
| `--buildmode` | `default` | Build mode: `default`, `archive`, `c-archive`, `c-shared`, `shared`, `exe`, `pie` |
| `--installsuffix` | — | Install suffix for build cache isolation |
| `--p <n>` | GOMAXPROCS | Number of parallel compilations |
| `--remote-build-cache` | `true` | Back the Go build cache with the run's shared object cache when a cache provider offers one. `--remote-build-cache=false` keeps the local Go cache alone. See [Remote build cache](#remote-build-cache) |

### Emitted metrics

| Metric | Unit | Description |
|--------|------|-------------|
| `binary-size` | bytes | Size of the compiled binary |

## Task deadline

`build-cross-compile` (the `package` pipeline's compile step) compiles every
entrypoint once per archive platform, sequentially, which makes it this
extension's longest single-tool task. Its scheduler deadline is
**900000 ms (15 min)**, raised from 600000 ms.

`build-compile` (the `build` pipeline's compile step) holds the **same
900000 ms** ceiling, raised from 300000 ms. Its ordinary work shrank — the host
platform alone — but an explicit `platforms` request can still ask it for the
full matrix, and a ceiling sized for the default would terminate exactly the
invocation that asked for the most work. A deadline is sized by what a task can
be asked to do, not by its median.

`build-describe` holds the **same 900000 ms** ceiling, raised from 300000 ms.
Not from a measurement: describe runs the same `go build` of the same entrypoint
as `build-compile`, with the same configuration, and then runs the
binary it produced, under its own 60 s cap. Its work contains compile's, so a
lower ceiling would terminate describe on a tree where compile is allowed to
finish. On Linux the direction matters: describe now builds the cgo variant that
compile used to build a second time, so the pair costs less overall and
describe's own share is the larger of the two.

`go build` exposes no timeout of its own, so the scheduler deadline is the only
one — a run that exceeds it is terminated by the orchestrator, not by the
toolchain.

### Why 900000 ms

The previous 600000 ms ceiling was reached *exactly* in production, and the same
commit then passed on retry in 213 s. Ending at the ceiling and passing on retry
is the signature of an undersized deadline rather than a stable repository
verdict.

Measurement set (`n` is too small to call a p95, so these are observed
**maxima**; measured 2026-08-03 on a 10-core Apple Silicon laptop against
`tooling/cli`, 167,897 Go LOC, four archive platforms):

| Run | Cache state | Duration |
|-----|-------------|----------|
| Four-platform `go build`, 10 cores | scratch `GOCACHE` (cold) | 75.3 s |
| Four-platform `go build`, `GOMAXPROCS=2`, `-p 2` | scratch `GOCACHE` (cold) | 54.7 s |
| `putnami build --no-cache` × 2 (`@putnami/cli`) † | warm toolchain cache | 13.6 s, 4.6 s |
| `putnami build --no-cache` (`@putnami/go`) † | warm toolchain cache | 14.4 s |
| Production `build-cross-compile`, passing retry | cloud runner | 213 s |

† whole-command wall time, an upper bound on the cross-compile step alone (the
step itself reported 2.5–2.6 s in those runs).

`n = 5` local runs plus the one production pass. 900000 ms is ~4.2× the 213 s
maximum and ~12× the local cold-cache maximum.

> **Cloud activation.** Raising the deadline in this extension does not change
> anything for a Cloud consumer until that consumer upgrades its pinned
> `@putnami/go` version in its lock; the runner reads the deadline from the
> locked extension manifest. Publication and the Cloud lock/runner rollout are
> tracked in the downstream qualification issue, not here. The rollback path is
> the same lever in reverse: pin the previous extension version.

## Boundaries

- **Scope**: project-only — workspace-level runs are not supported
- **Platforms**: the host alone unless `--target` or `platforms` says otherwise; the release matrix is [`package`](./package.md)'s, not `build`'s
- **No auto-widening**: build tags, CGO, assembly, and platform-specific sources never add platforms implicitly — declare them
- **Libraries**: emit no binary; standalone/explicit builds compile-check, while
  the ordinary compile in a combined `lint,test,build` invocation reuses the
  same-invocation test+lint evidence only when compile-affecting race settings
  match
- **CGO**: disabled by default for cross-compilation; CGO cross-compilation requires a matching C cross-compiler in PATH
- **Multiple binaries**: when `cmd/*/main.go` are detected, each subdirectory produces a separate binary
- **Dependencies**: uses the workspace's managed Go toolchain; see [Getting Started](./getting-started.md) for toolchain details
