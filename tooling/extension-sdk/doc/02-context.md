# Job Context

The `context` package parses the Putnami job execution context — a JSON file passed by the orchestrator via `--putnamiContext`. It provides typed access to workspace, project, extension, job metadata, parameters, and version information.

## Overview

When the orchestrator runs an extension job, it writes a temporary JSON file containing everything the job needs: workspace root paths, project metadata, extension identity, job parameters, and optional version info. The `context` package deserializes this file into a strongly-typed `Context` struct.

Jobs typically don't call `Parse` directly — the [CLI package](./03-cli.md) handles context loading automatically via `Run` and `RunSubcommand`.

## Usage

### Accessing Context Fields

```go
func myJob(ctx *pctx.Context, emit *jsonl.Emitter, args []string) (string, map[string]any, error) {
    // Workspace
    fmt.Println(ctx.WorkspaceRoot)     // "/home/user/my-project"
    fmt.Println(ctx.Workspace.Version) // "1.2.3"

    // Project
    fmt.Println(ctx.Project.Name)     // "@putnami/my-lib"
    fmt.Println(ctx.Project.Path)     // "typescript/framework/my-lib"
    fmt.Println(ctx.Project.FullPath) // "/home/user/my-project/typescript/framework/my-lib"

    // Extension & Job
    fmt.Println(ctx.Extension.Name) // "@putnami/go"
    fmt.Println(ctx.Extension.Root) // "/home/user/my-project/.putnami/bin/extensions/@putnami/go"
    fmt.Println(ctx.Job.Name)       // "build"

    // Output paths, absolute
    fmt.Println(ctx.OutputPath) // "/home/user/my-project/.putnami/out/typescript/framework/my-lib/~build"
    fmt.Println(ctx.CacheRoot)  // "/home/user/my-project/.putnami/cache"

    return "OK", nil, nil
}
```

### Reading Parameters

Parameters are passed from `putnami.extension.json` task definitions and CLI flags. Use `Params.String`, `Params.Bool`, and `Params.Int` with optional fallback keys:

```go
// Simple parameter access
target := ctx.Params.String("target")           // "" if not set
verbose := ctx.Params.Bool("verbose", false)     // false if not set
timeout := ctx.Params.Int("timeout", 30000)      // 30000 if not set

// Fallback keys — tries "coverage-threshold" first, then "coverageThreshold"
threshold := ctx.Params.Int("coverage-threshold", 0, "coverageThreshold")

// Fallback keys for booleans
dryRun := ctx.Params.Bool("dry-run", false, "dryRun")
```

Fallback keys are useful when the same parameter may appear under different names (CLI flag style `"dry-run"` vs JSON style `"dryRun"`).

### Release-set plans

Use `releaseset.FromContext` or `releaseset.ParseParams` to read the orchestrator's
`releaseSetPlan` parameter. An absent plan supports full publication. At the
supported `distribution.ProtocolVersion`, unknown fields in the plan and its
members are ignored so additive orchestrator changes can reach older SDKs.
Unsupported versions are rejected with both the received and supported versions.
The decoder still requires one JSON document within `distribution.MaxJSONBytes`,
and validates the known membership, provenance, dependency and channel fields.

`Plan.Baseline()` is the head unchanged members inherit from: the head of the
first channel the plan advances, or — when that channel is still empty and the
publication named one — the head of `Plan.BaselineChannel`, a channel the plan
READS and never releases. `Plan.BaselineChannelName()` reports which of the two
it was. The baseline channel's head rides in `Heads` beside the advanced ones,
because the publication resolved all of them in one exchange.

`Plan.InheritChannel` names a channel the plan READS, never releases, and
inherits from whatever its first channel holds: the publication is stacked on
a set that is not released yet. When it is set, its head is `Plan.Baseline()`,
`Plan.BaselineChannelName()` returns it, and `Plan.BaselineChannel` is empty.
`ValidatePlan` refuses an inherit channel the plan advances, one without a
head, and one named beside a baseline channel. A plan without one carries no
`inheritChannel` key. An SDK older than this field refuses a plan that names
one: the inherit head is a head it did not request.

`Plan.ReuseChannel` names one more channel the plan READS and never releases,
and only when the plan took at least one member from its head: `Plan.Reused`
lists those members, `Plan.ReusedMembers()` returns them, and
`Plan.ReuseHead()` is that head, which rides in `Heads` too. A reused member is
unselected, so no package or publish step runs for it. It carries the reuse
head's record of the member, rebound to `Plan.SourceRevision`, the commit the
plan publishes, and to the run's source tree: every selected and reused member
of such a plan records the same `SourceTree`, possibly none
(`protocols/distribution` ADR a-publication-may-reuse-a-member-another-channel-published-with-the-same-fingerprint). `Plan.ReuseSourceRevision` is the commit
whose build the reuse channel offered, the pull request's reviewed final head:
`ValidatePlan` refuses a reused member whose record on the reuse head names
another revision, so a record an earlier push left on that head is never
released as reused. A plan that reuses nothing carries none of these fields. An SDK older
than this field refuses a plan that reuses a member: the reuse head is a head
it did not request.

This rule applies to the versioned job-context plan. The provider's `releaseSet`
project metadata remains a closed declaration, and authored `infra/runtime.json`
remains strict so unsupported policy fields produce diagnostics.

### Version Information

Version is populated when the orchestrator detects git metadata:

```go
if ctx.Version != nil {
    fmt.Println(ctx.Version.SHA)     // "abc123"
    fmt.Println(ctx.Version.Branch)  // "main"
    fmt.Println(ctx.Version.Tag)     // "v1.2.3"
    fmt.Println(ctx.Version.IsDirty) // false
    fmt.Println(ctx.Version.Suffix)  // "pre.1"
}
```

### Publish Channels

Check which publishing channels are configured for the project:

```go
channels := ctx.PublishChannels() // ["npm", "docker"]

if ctx.HasPublishChannel("npm") {
    // publish to npm
}
if ctx.HasPublishChannel("docker") {
    // build and push Docker image
}
```

### Registry endpoints

`Params["registries"]` carries the project's **effective** registry endpoints,
one raw entry per ecosystem: the workspace `registries` section, with each entry
the project overrides replacing the workspace one whole. It is the single source
for every endpoint an extension publishes to, so read your own ecosystem's entry
instead of hard-coding a URL or parsing a native dotfile.

The shape of one entry belongs to the ecosystem profile the owning extension
declares — the workspace document validates only the outer map.

```go
var registries map[string]json.RawMessage
if raw, ok := ctx.Params["registries"]; ok {
    _ = json.Unmarshal(raw, &registries)
}

var npm struct {
    Publish string            `json:"publish"`
    Scopes  map[string]string `json:"scopes"`
}
if entry, ok := registries["npm"]; ok {
    _ = json.Unmarshal(entry, &npm)
}
```

An absent member, or an absent entry for your ecosystem, is not an error: a
workspace may publish with a command-line argument or an environment variable
alone. Fall through rather than failing.

The endpoints reach a task through the context and never through a task's bound
parameters, so they are **not** cache-key material: pointing the workspace at a
mirror does not invalidate a single cached task.

### Provider-owned project metadata

`Project.Metadata` carries what each extension's **workspace probe** derived about
the project, namespaced by the extension that produced it. Read only your own
namespace: the whole map travels on the wire, so scanning every key means
depending on facts another extension owns and is free to change.

```go
var meta struct {
    Main string          `json:"main"`
    Bin  json.RawMessage `json:"bin"`
}
if raw, ok := ctx.Project.Metadata["@putnami/typescript"]; ok {
    _ = json.Unmarshal(raw, &meta)
}
```

The distinction from `Options` is who wrote it: `Options` is **authored** in the
project's `putnami.json`, `Metadata` is **derived** by the owning extension's
probe.

### Resolved project tags

`Project.Tags` is the project's tags as the orchestrator resolves them: the tags
its `putnami.json` declares, else the tags a workspace provider reports, else
the tags of its scopes. The list is sorted and free of duplicates.

```go
if ctx.Project.Tags == nil {
    return fmt.Errorf("the job context carries no resolved tags (`project.tags`)")
}
isProtocol := slices.Contains(ctx.Project.Tags, "protocol")
```

Read the tags here, and do not resolve them from `putnami.json` files. The
orchestrator keys your task on the resolved tags, so a verdict that reads this
list moves with its cache key. The key does not hold the scope manifests.

A nil list and an empty list are two answers. An empty list says the project
resolves to no tags. A nil list says the orchestrator sent none: it predates the
member. When your answer depends on a tag, fail on a nil list rather than read
it as "no tags".

### Resolved project selection

`Selection` is how the invocation chose the projects in scope. Read it to know
what your verdict may claim: a task that reports on the workspace may only say
so when the run was not narrowed.

```go
if ctx.Selection == nil {
    // An orchestrator that resolved nothing. Do NOT assume the run was
    // unscoped — say what you checked, not what you covered.
} else if ctx.Selection.EmptyImpact {
    // `--impacted` resolved cleanly and nothing changed. A success, not a
    // failure to find work.
} else if ctx.Selection.Scoped {
    // Narrowed: report on ctx.Selection.ProjectIDs only.
    fmt.Println(ctx.Selection.Mode)           // "projects" or "impacted"
    fmt.Println(ctx.Selection.Baseline)       // "origin/main" (impacted only)
    fmt.Println(ctx.Selection.BaselineSource) // the resolution tier
    fmt.Println(ctx.Selection.ProjectIDs)     // sorted project ids
}
```

`Mode` is one of `SelectionModeAll`, `SelectionModeProjects` and
`SelectionModeImpacted`. `Scoped` is false exactly at `SelectionModeAll`.
`ProjectIDs` is sorted and free of duplicates, so two runs over one tree agree
byte for byte.

`SelectedProjects` and `Selection` answer different questions. `SelectedProjects`
lists the projects and reaches only the jobs that need cross-project context;
`Selection` states what was asked for and how it resolved, and reaches every job.

Each `SelectedProjects` entry is a `ProjectRef` — the same shape
`Project.DependencyClosure` uses — and it is what you open a file with:

```go
for _, ref := range ctx.SelectedProjects {
    fmt.Println(ref.ID)         // canonical project id, joins to Selection.ProjectIDs
    fmt.Println(ref.Name)       // resolved name
    fmt.Println(ref.SourceName) // the name the project DECLARED, when it declared one
    fmt.Println(ref.Version)    // resolved version: project > scope > workspace
    fmt.Println(ref.Path)       // workspace-relative
    fmt.Println(ref.FullPath)   // absolute
}
```

`SourceName` and `Version` are optional: an orchestrator that predates either
member emits none. Read an empty value as **"nobody said"**, never as an answer
— match a package by name alone rather than against a version you invented.

### Resolving a path argument against the directory the user typed

An interactive command runs in the directory its task names, usually the
workspace root. A relative path argument typed in `docs/` would then resolve
against the root. The context carries the directory the user typed the command
in as `InvocationDir` (`invocationDir` in the JSON, `PUTNAMI_INVOCATION_DIR` in
the environment). The orchestrator sets it on every interactive launch, inside
a workspace or outside one, and never on a planned job.

```go
file := context.ResolvePath(ctx, os.Args[1])
data, err := os.ReadFile(file)
```

`ResolvePath` returns an empty or absolute path unchanged. It joins a relative
path to `InvocationDir`; with no `InvocationDir` it joins it to
`UserScope.CallerDir` when the job runs outside a workspace; with neither (a
nil context, a planned job, an older CLI) it returns the path unchanged, so it
resolves against the process directory as before. It reads no file and no
environment variable. Test for `-` (standard input) and for flags before you
call it.

`InvocationDir` does not say whether a workspace exists. `UserScope` and
`PUTNAMI_CALLER_DIR` keep that meaning.

### The whole workspace membership

`WorkspaceProjects` is every project the orchestrator resolved, in canonical id
order, whatever this run selected. It reaches every job.

```go
for _, ref := range ctx.WorkspaceProjects {
	fmt.Println(ref.ID)           // canonical project id
	fmt.Println(ref.Path)         // workspace-relative
	fmt.Println(ref.Dependencies) // resolved DIRECT dependency ids
	fmt.Println(string(ref.Config)) // raw authored putnami.json, when supplied
	fmt.Println(ref.Type)         // resolved classification: "application", "library", ...
	fmt.Println(ref.RunsWith)     // resolved runsWith: project names or ids
}
```

It is not a longer `SelectedProjects`, and substituting one for the other gives
both possible wrong answers. `SelectedProjects` is what the run **acts on**;
this is what the workspace **contains**. Under `--impacted` the selection is a
subset, so a project outside it reads as absent and an edge into it is never
walked — a false violation and a missed one.

Three rules follow, and each is a measured failure rather than advice:

- **See the workspace, claim the selection.** This member decides what a task can
  READ. What it may CLAIM is `Selection`: a task that reports on the workspace
  may say so only when the run was not narrowed.
- **A per-project task may need it too.** A rule can be project-scoped in what it
  reports and workspace-wide in what it resolves against — an identity declared
  in a sibling, say. A project-scoped validation that saw only its own project
  reported a real cross-project reference as dangling.
- **Follow the read with the key.** A task that reads this member must declare
  `from: "workspace"` inputs covering what it opens. A key that stops at the
  project stores a verdict a sibling's file can silently invalidate.

`Dependencies` is read from the containing member: inside `WorkspaceProjects`,
whose producer has resolved the graph, an entry without it declares no
dependency. Anywhere else its absence says nothing, and a verdict about edges
must decline rather than read "I was told nothing" as "there is nothing".

`Config` is the orchestrator's parsed-and-reencoded authored `putnami.json`.
It stays raw because `protocols/workspace` owns that document's shape. Decode
only the workspace-protocol fields your extension needs; absence means an older
or non-Putnami producer supplied no authored config, so fail closed rather than
scanning manifests to reconstruct it.

`Type` is the project's resolved classification: the authored `putnami.json`
type, else the one the owning provider's workspace probe reported, else
`"application"`, the workspace default. Read it, not `Config`, to tell a
deployable workload from a library: a provider classifies projects whose
`putnami.json` authors no type, and the Go extension classifies every Go module
it can read that way. Inside `WorkspaceProjects`, whose producer resolves every
classification, an entry without `Type` comes from a producer that predates the
member. A task that acts on workloads declines rather than reading it as
`"application"`.

`RunsWith` lists the projects this one runs with, as the orchestrator resolved
them: the authored `putnami.json` list, else the one the owning provider's
workspace probe reported, such as the `putnami.runsWith` of a TypeScript
`package.json`. Each entry names a project by name or by id, as its source
wrote it; resolve it by name first, then by id. Read it, not `Config`, to
compose a workload with its providers. Inside `WorkspaceProjects` an entry
without `RunsWith` runs with nothing.

### Tree facts

A task that declares the `trackedFiles`, `ignoredDirectories`, `repository`
or `releaseBaseline` runtime input receives the fact in `ctx.Tree`, the value
its cache key holds. A task that also declares `releaseBaselineFiles` gets the
directory that holds the project as the line's last tag holds it. Read it through `go.putnami.dev/sdk/extension/treefacts`,
which answers from the context and asks Git only for what the context does not
cover, such as a fact the task did not declare or a context an older CLI
wrote:

```go
facts := treefacts.From(ctx)
ignored := facts.IgnoredDirectories(ctx.Project.FullPath) // relative to the directory asked
tracked, err := facts.TrackedFiles(ctx.Project.FullPath)
if err != nil {
	return err
}
_ = tracked
_ = ignored
if baseline, ok := facts.ReleaseBaseline(); ok && baseline.Directory != "" {
	_ = baseline.Directory // the project as the line's last tag holds it
}
```

The release baseline has no Git fallback: history reaches only a task that
declares it.

A task that reads the candidate cut, the files a `git:` input keys, declares
`candidateFiles`: its own directory, and its dependency closure's members when
a closure input holds a `git:` pattern. A project task that reads the whole
workspace declares `workspaceCandidateFiles` beside a workspace `git:**` input,
and receives the cut through one file of the run. Open it through
`go.putnami.dev/sdk/extension/gitcandidate`, which answers from the context
when it covers the root asked and from Git otherwise. A task that compares
the change with the run's impacted baseline declares `changeHistory`; a cached
one is keyed on the history it receives, from CLI contract 36 on. It has no
Git fallback either:

```go
tree, err := gitcandidate.OpenFrom(ctx, ctx.Project.FullPath)
if err != nil {
	return err
}
_ = tree // nil outside a work tree
if history, ok := treefacts.From(ctx).ChangeHistory(); ok && !history.Shallow {
	_ = history.Commits // baseline..HEAD, newest first
}
```

### Project Bin Field

`Main`, `Bin` and `Exports` are **superseded by `Metadata`**. The orchestrator
stopped producing them in an earlier migration — they were `package.json` fields
the CLI parsed and stamped into every task's context regardless of language. They
remain in the contract as optional members for producers outside this repository.

`GetBinString` still extracts a string-shaped `bin`, wherever the value came
from:

```go
if bin := ctx.Project.GetBinString(); bin != "" {
    fmt.Println("Binary:", bin)
}
```

### File Patterns

The orchestrator may pass file patterns for targeted operations (e.g., lint only changed files):

```go
if len(ctx.FilePatterns) > 0 {
    // Only process matching files
    for _, pattern := range ctx.FilePatterns {
        fmt.Println("Pattern:", pattern)
    }
}
```

## API Reference

### `Parse(path string) (*Context, error)`

Reads and parses a Putnami context JSON file.

**Returns:** The parsed context, or an error if the file cannot be read or parsed.

### `Context`

| Field | Type | Description |
|-------|------|-------------|
| `WorkspaceRoot` | `string` | Absolute path to the workspace root |
| `OutputPath` | `string` | The command output directory, `<workspace root>/.putnami/out/<project path>/~<command>`, which every step of one command shares |
| `CacheRoot` | `string` | The workspace's scratch directory, `<workspace root>/.putnami/cache`, never the content-addressed store |
| `Workspace` | `Workspace` | Workspace metadata |
| `Project` | `Project` | Project metadata |
| `Selection` | `*Selection` | The invocation's resolved project selection (nil if the orchestrator resolved none) |
| `SelectedProjects` | `[]ProjectRef` | The projects the run acts on; present for jobs that need cross-project context |
| `WorkspaceProjects` | `[]ProjectRef` | The complete workspace membership with resolved direct dependency edges, resolved types, resolved runsWith lists and raw authored project config |
| `Extension` | `Extension` | Extension identity |
| `Job` | `Job` | Current job identity |
| `Params` | `Params` | Job parameters |
| `InvocationDir` | `string` | The directory the user typed an interactive command in (empty for a planned job) |
| `WorkspaceWarnings` | `[]cliproto.WorkspaceWarning` | The warnings putnami's workspace load for an interactive launch reported (empty for a planned job); pass them to `resultv2.EmitWithWarnings` |
| `UserScope` | `*UserScope` | Set only when the job runs outside any workspace; `CallerDir` is where it was invoked |
| `FilePatterns` | `[]string` | Optional file patterns for targeted operations |
| `Version` | `*Version` | Git version info (nil if unavailable) |

### `Workspace`

| Field | Type | Description |
|-------|------|-------------|
| `Name` | `string` | Workspace name |
| `Version` | `string` | Workspace version (from `putnami.workspace.json`) |

### `Project`

| Field | Type | Description |
|-------|------|-------------|
| `Name` | `string` | Project name (e.g. `"@putnami/sdk"`) |
| `Path` | `string` | Relative path from workspace root |
| `FullPath` | `string` | Absolute path to the project |
| `Main` | `string` | Main entry point — superseded by `Metadata` |
| `Bin` | `json.RawMessage` | Binary definition (string or object) — superseded by `Metadata` |
| `Exports` | `json.RawMessage` | Package exports map — superseded by `Metadata` |
| `Compile` | `json.RawMessage` | Compilation config |
| `Publish` | `json.RawMessage` | Publish channels array |
| `Options` | `map[string]json.RawMessage` | Extension-specific options, **authored** in `putnami.json` |
| `Metadata` | `map[string]json.RawMessage` | Provider-owned metadata, **derived** by each extension's workspace probe (v2) |
| `Tags` | `[]string` | Resolved tags, sorted and free of duplicates; empty for a project with no tags, nil when the orchestrator sent none (v2) |

### `Selection`

| Field | Type | Description |
|-------|------|-------------|
| `Mode` | `string` | `"all"`, `"projects"` or `"impacted"` |
| `Scoped` | `bool` | Whether the run was narrowed; false exactly at mode `"all"` |
| `Baseline` | `string` | The ref `--impacted` resolved to (impacted only) |
| `BaselineSource` | `string` | The tier that produced `Baseline`, so a fallback ref can be distrusted |
| `ProjectIDs` | `[]string` | The selected projects' canonical ids, sorted |
| `EmptyImpact` | `bool` | The legitimate `--impacted` no-op: nothing changed, so nothing is in scope |

### `Extension`

| Field | Type | Description |
|-------|------|-------------|
| `Name` | `string` | Extension package name |
| `Root` | `string` | Absolute path to the extension |

### `Job`

| Field | Type | Description |
|-------|------|-------------|
| `Name` | `string` | Job name (e.g. `"build"`, `"test"`) |

### `Version`

| Field | Type | Description |
|-------|------|-------------|
| `SHA` | `string` | Git commit SHA |
| `Branch` | `string` | Current branch name |
| `IsDirty` | `bool` | Whether the working tree has uncommitted changes |
| `Tag` | `string` | Git tag (if any) |
| `Suffix` | `string` | Pre-release suffix (e.g. `"pre.1"`) |

### `Params`

`Params` is a `map[string]json.RawMessage` with typed accessor methods.

#### `(Params) String(key string, fallbacks ...string) string`

Returns the string value of a parameter. Tries `key` first, then each fallback key in order. Returns `""` if no key is found.

#### `(Params) Bool(key string, defaultVal bool, fallbacks ...string) bool`

Returns the boolean value of a parameter. Recognizes JSON booleans and string values: `"true"`, `"1"`, `"yes"`, `"on"` (true) and `"false"`, `"0"`, `"no"`, `"off"` (false). Returns `defaultVal` if no key is found.

#### `(Params) Int(key string, defaultVal int, fallbacks ...string) int`

Returns the integer value of a parameter. Parses JSON numbers (truncates to int). Returns `defaultVal` if no key is found or the value is not a number.

### `ResolvePath(ctx *Context, p string) string`

Resolves a path argument against `ctx.InvocationDir`, then
`ctx.UserScope.CallerDir`; see the section above for the exact order.

### `(*Context) PublishChannels() []string`

Parses `Project.Publish` as a string array. Returns nil if not set or not an array.

### `(*Context) HasPublishChannel(channel string) bool`

Returns true if the project publishes to the given channel.

### `(*Project) GetBinString() string`

Returns the `Bin` field as a string if it's a simple string value. Returns `""` if nil or an object.

## Boundaries

- **Scope**: Parsing the orchestrator-provided context JSON into typed Go structs
- **Out of scope**: Context creation, modification, or serialization — the orchestrator is the sole producer
- **Dependencies**: Standard library only (`encoding/json`, `os`, `fmt`)
