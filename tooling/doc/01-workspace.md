# Workspace

A workspace is the root of a Putnami project. It is a single directory identified by a `putnami.workspace.json` file that defines how projects are discovered, how dependencies are resolved, and how jobs run across the entire codebase.

## Projects

Every project has a physical **Path** relative to the workspace root and a canonical logical **ID** used in CLI output, dependency declarations, and target expressions. Normally the ID is the slash-prefixed path. A complete, non-empty parenthesized path segment is a transparent group folder: it stays in `Path` but is omitted from `ID`.

| Physical `Path` | Logical `ID` |
| --- | --- |
| `typescript/frameworks/web` | `/typescript/frameworks/web` |
| `identity/(workloads)/auth-server` | `/identity/auth-server` |
| `identity/(libs)/identity-client` | `/identity/identity-client` |

Only complete segments are transparent. Names such as `work(loads)`, `(workloads)-legacy`, and `()` remain part of the ID. Group folders can use any non-empty name; `libs` and `workloads` have no special treatment beyond the parentheses convention.

Filesystem operations—including discovery, includes, file ownership, package-manager workspaces, and `projects sync`—continue to use physical paths. ID selectors, aliases, groups, graph keys, and generated artifacts use logical IDs. This is a clean break: Putnami does not register former or physical path-derived forms (for example `/identity/workloads/auth-server` or `/identity/(workloads)/auth-server`) as compatibility ID aliases.

Projects come in two shapes:

- **App** — a runnable or deployable project (web app, API, worker)
- **Library** — shared code consumed by other projects

Use `putnami projects list` to see all projects and their IDs.

## Workspace structure

You can organize projects however you like. Common patterns:

```bash
# Classic apps + packages
apps/<project>
packages/<project>

# Domain-based
domains/<domain>/services/<project>
domains/<domain>/libs/<project>

# Domain-based with transparent grouping folders
domains/<domain>/(workloads)/<project>
domains/<domain>/(libs)/<project>

# Language-first with scopes
go/framework/<project>
typescript/framework/<project>
```

A minimal workspace:

```
my-workspace/
  apps/
    web/
      package.json
  packages/
    shared/
      package.json
  putnami.workspace.json
  package.json
```

## Project discovery

Putnami finds the workspace root by walking up from the current directory to the nearest `putnami.workspace.json`. That file is the only marker: a root `package.json` with a `workspaces` field marks no root, and an npm or yarn monorepo without the file is outside any workspace until `putnami init` makes it one.

Putnami discovers projects from the workspace includes: the root `putnami.workspace.json` entries that resolve to direct projects or autonomous scopes. A root `package.json` `workspaces` field is not a discovery source.

`putnami projects sync` adopts a directory that is not yet a member. It walks the tree for directories that carry a `putnami.json` or a marker an installed extension declares (`package.json`, `go.mod`, `pyproject.toml`) and writes them into the `includes`. When the workspace declares the extension of a monorepo tool (`@putnami/turbo`, `@putnami/nx`, `@putnami/moon`, `@putnami/rush`, `@putnami/bazel`, `@putnami/pants`), only the directories that tool lists are adopted, plus those with their own `putnami.json`. The scan never enters `.git`, `.putnami`, a git-ignored directory, or a directory an installed extension excludes: with the Python extension `build/` is never discovered, with the Go extension neither are `testdata/` and `vendor/`. Name a project directory something else if the scan must find it.

## Scopes

Scopes are an organizational layer between the workspace and projects. A scope is a directory with a `putnami.json` that declares its own includes, tags, extensions, and groups. This decentralizes ownership — each subtree manages its own config instead of everything living in the root.

Register scope directories in `putnami.workspace.json`:

```json
{
  "includes": ["go/framework", "typescript/framework", "typescript/samples", "tooling/cli", "platform/ci"]
}
```

Each scope directory has its own `putnami.json`:

```json
{
  "includes": ["app", "http", "sql", "inject"],
  "line": { "tag": "go/v{version}" },
  "tags": ["go"],
  "extensions": ["@putnami/go"],
  "publishConfig": {
    "go": { "namePattern": "go.putnami.dev/{name}" }
  },
  "groups": {
    "go-core": "/go/framework/app,/go/framework/inject"
  }
}
```

### A scope is an import boundary

A project is importable only by the projects of its own scope, unless its
`putnami.json` declares `"visibility": "public"`. The boundary applies to real
imports (a `go.mod` require, a `package.json` dependency), never to a declared
`dependencies` entry. A generated client is importable from every scope when
its `generatedFrom` names a service a provider in the workspace commits and
its `putnami.json` declares no `visibility` (see
[Generated Clients](07-generated-clients.md)).

`options.workspace.visibility` in `putnami.workspace.json` decides what an
import across a boundary does:

| Value | Effect |
|---|---|
| `enforce` | The default. Every command that plans over the graph fails; `install`, `deps` and `projects sync` still run. |
| `report` | Each import is a warning, and the exit code does not change. |
| `off` | The check does not run. |

To fix a refused import, mark the imported project `public`, move it into the
importer's scope, or drop the import.

### Version lines

A scope that declares a `line` block is a **version line**: its projects are
versioned and tagged together, under the tag pattern the block names. The
pattern carries exactly one `{version}`; `"line": {}` takes the default
`<scope path>/v{version}`, and a workspace where no scope declares a line is one
line whose pattern is `v{version}`.

A project belongs to the **nearest ancestor** line, exactly one. A line inside
another line is refused when the workspace loads, because a project cannot be
versioned by two tags. `putnami scopes list` prints each scope's pattern in a
`LINE` column.

Versions are derived from git — the line's last tag advanced by the conventional
commits that touch the line — and are never declared in a configuration file.
The next version advances from the line's last release tag (the highest tag of
the pattern with a `MAJOR.MINOR.PATCH` version that `HEAD` reaches) by the
conventional commits that touch a project of the line:

| Commit | Before 1.0 | From 1.0 |
|---|---|---|
| `!` or a `BREAKING CHANGE:` footer | minor | major |
| `feat` | patch | minor |
| `fix`, `perf` | patch | patch |
| anything else | no advance | no advance |

A commit that touches only `preview` or `experimental` projects of
[`putnami.support.json`](../../protocols/support/README.md), or files no project
owns, advances a patch at most. With no tag on the line the base is `0.0.0`.

`putnami version get` prints one version per line. A commit that carries no
release tag of its line is a pre-release, `<next>-<yyyymmddHHMMSS>-<sha>`: the
UTC commit time in a fixed-width layout, then the short SHA, with a hash of the
diff appended on a dirty tree. The suffix is one semver identifier, so npm and
Go order a newer commit after an older one and `@latest` follows the newest
publication. A shallow clone, or a checkout with no tags, is refused: run
`git fetch --unshallow --tags`.

A runner that builds a synthetic merge commit of the commit it was asked to
check sets `PUTNAMI_SOURCE_REVISION` to that full commit id, so the suffix names
that commit while the built tree stays the checkout's. When the repository does
not have the commit, `PUTNAMI_SOURCE_COMMIT_TIME` (unix seconds) must supply its
time.

`putnami version tag --scope <line> --dry-run` prints the proposed tag and
changelog, and `--yes` writes the changelog in a release commit and tags that
commit. Publish on the tagged commit first, then push the tag by name:

```bash
git push origin HEAD                  # the release commit, without its tag
putnami publish --scope <line>        # on the tagged commit, with a clean tree
git push origin <tag>                 # once the publish succeeds
```

The publish creates an immutable channel named after the tag. `--scope` is
required when `HEAD` carries the tags of several lines. To start a line at
another version, tag a commit by hand once and push that tag by name.

### Registries

`registries` in `putnami.workspace.json` declares one entry per ecosystem, and
is the single source of truth for every registry endpoint the workspace uses:

```json
{
  "registries": {
    "npm": { "publish": "https://npm.example.com", "scopes": { "@acme": "https://npm.example.com" } },
    "go":  { "origin": "https://go.example.com", "proxy": ["https://proxy.golang.org", "direct"] },
    "oci": { "publish": "oci.example.com/acme" },
    "put": { "registry": "https://put.example.com" }
  }
}
```

The shape of each entry is owned by the extension that owns that ecosystem, and
the native files bun and Go read are generated from these entries. A project
overrides one entry in its own `putnami.json`, replacing it whole for that
ecosystem: it does not inherit the workspace's `scopes` map. Each entry is
validated against the schema its owning extension ships, and an ecosystem no
installed extension declares is an error. `putnami init --extension ts` writes
the `npm` entry that resolves `@putnami` packages from `https://npm.putnami.dev`;
a workspace created before that entry existed adds it by hand. `DOCKER_REGISTRY`,
`GO_REGISTRY_URL` and `PUTNAMI_REGISTRY_URL` override an entry for one run.

### Activated scopes

A scope is not a project: only its `includes` run jobs. Set `activate: true` to
make the scope directory a project too, for scope-shaped artifacts such as
workspace-level infrastructure:

```json
// cloud/putnami.json
{
  "name": "cloud",
  "activate": true,
  "includes": ["workloads/api", "workloads/worker"],
  "extensions": ["/cloud/extension"]
}
```

The scope's ID is its path (`/cloud`), and its `name`, `tags`, `extensions` and
`options` apply to it as well as to its children. Each direct include gets an
implicit edge to the scope, so the scope's jobs run before its workloads and
`^<job>` in a child resolves to the scope's job; a cycle through these edges is
a workspace load error. The edge orders the schedule and does not propagate
`--impacted`: a change to the scope's own files selects the scope alone.
`/cloud` targets the scope only and `/cloud/...` the scope and its descendants.
A scope that declares a `line` cannot also set `activate`.

### Distribution visibility

`distribution.visibility` (`internal`, `private` or `public`) states who may pull
what a project publishes. It is not the import-boundary `visibility` above. A
project's level is its own `distribution.visibility`, else the deepest scope's,
else the last `distribution.members[]` rule of `putnami.ci.json` that selects
it. `publish` fails, naming both fields, when a `putnami.json` level and a
`members[]` rule disagree.

### Scope inheritance

Scopes form an inheritance chain from the workspace root down to each project:

- **Tags**: merged (union) — a project inherits all tags from its ancestor scopes
- **Extensions**: deepest scope wins (replaces parent)
- **PublishConfig**: deepest scope wins per channel
- **Line**: not inherited — a project takes its nearest ancestor line
- **Registries**: a project entry replaces the workspace entry for that ecosystem
- **Groups and aliases**: aggregated across all scopes (duplicates are errors)

Scopes are most useful when your workspace has many projects organized by language or domain. Instead of listing 50+ projects in the root config, you declare a few scopes that each manage their own subtree.

Use `putnami projects list` to inspect the projects resolved from workspace and scope includes.

## Tags and filtering

Projects can declare tags in `putnami.json` or in `package.json` under the `putnami` key:

```json
{
  "name": "@myorg/my-app",
  "tags": ["frontend", "deployable"]
}
```

Use tags to narrow which projects a job targets:

```bash
putnami build --all --tag frontend
putnami test --all --exclude-tag e2e
putnami build --all --tag backend,deployable
```

Tags listed in `putnami.workspace.json` under `disable.tags` are excluded from all selections by default. Use `--tag` to explicitly include them:

```json
{
  "disable": {
    "tags": ["e2e"]
  }
}
```

## Dependency graph and `--impacted`

Putnami maintains a dependency graph across all projects in the workspace. The `--impacted` flag uses this graph to run jobs only on the tasks affected by git changes compared to a resolved baseline.

Selection is task-level. A changed file selects the TASKS whose declared inputs read it — the same declarations the build cache keys on — and a file no declaration selects runs nothing at all, so a `README.md` no action reads selects no project.

Impact then propagates over task edges: a project that depends on a selected one runs the tasks whose `^` step reference names a task the other runs, plus the tasks that depend on those inside it. `^generate` in a step of `build` names the `build~generate` of every dependency, so a changed source reaches every importer's `generate` and what sits behind it, while a changed `_test.go` reaches no importer — nothing references a `test` step. A claim Putnami cannot attribute to a task keeps its whole project, and every task of it runs.

A generated client (a project whose `putnami.json` declares `generatedFrom`) follows its provider's committed contract, `schema/openapi.json`, through a contract edge: a provider change selects its clients only when it changes that file. The edge orders no job and changes no cache key. A file outside every project selects nothing, and a file inside a nested project belongs to that project only. A file a task reads but its project never declared as an input is in neither the cache key nor the selection, so declare it (see [Declared file inputs](#declared-file-inputs)).

```bash
# Build only what changed
putnami build --impacted

# Preview what would run
putnami build --impacted --plan
```

When `--baseline` is omitted, Putnami resolves the baseline from workspace `baseline`, the nearest `epicBranches` branch, the trunk (`origin/HEAD`, `origin/main`, `origin/master`), local `main` or `master`, then the branch upstream unless it is the branch's own counterpart. If none resolve, `--impacted` falls back to `--all`; use `--impacted-strict` to fail instead.

When nothing is impacted, Putnami prints `No impacted projects found against <baseline>` and exits 0. Outside a git repository there is no history to compare: a bare job command selects every project and says `all projects (no git repository)`, and `--impacted` refuses with a line that names Git.

Two rules narrow a selection afterwards, so a green `--impacted` gate can be weaker than it looks. `disable.tags` drops matching projects from every default run, and `disable.jobs` removes a job, so a selected project may run nothing. Name such projects explicitly with `--projects` or `--tag` to gate them.

A run that executes an `--impacted` selection prints the size of the change on standard error, split into code, tests, docs and generated files. It also warns when the authored code spans projects that no dependency relates, as a hint to keep one intent per pull request; a branch on a configured `epicBranches` entry is not warned. Neither changes the exit code.

To see why a selection is as large as it is, add `--verbose` (or `--plan`): the run lists each changed file with the project that owns it or the declaration that selected it, then the edges that propagated the change. `putnami projects why <from> <to>` names the path for one pair.

### Declared file inputs

A project declares the files its commands read as `options.<layer>.filePatterns` in `putnami.json`, relative to the project directory:

```json
{
  "options": {
    "test": { "filePatterns": ["src/**", "../../.agents/skills/**", "!**/*.snap"] }
  }
}
```

One declaration serves two readers: the build cache hashes the files it selects, and `--impacted` selects the declaring project when a changed file matches. `*` matches inside a segment, `**` any number of segments including none, and a leading `!` excludes. A wildcard never matches a `..` segment, so only a literal `../` reaches outside the project. Prefix a pattern with `git:` to read only the tracked and non-ignored files of the containing repository, as in `git:../sibling/doc/**`. A declared input is not ownership: `putnami projects owner <path>` still answers with the nearest project that holds the file.

## Declared dependencies

Dependencies come from each project's `putnami.json` `dependencies` (project IDs) joined with the edges the language extensions derive from their own manifests (`go.mod` requires, `workspace:` package dependencies). `putnami projects deps <project>` lists them, with `--dependents` for the reverse direction and `--transitive` for the closure.

A `dependencies` entry that no import backs is a phantom edge: it widens `--impacted` and the cache key of the project for nothing. `options.workspace.declaredEdges` decides what Putnami does about it:

| Value | Effect |
|---|---|
| `off` | The check does not run. |
| `report` | The default. Each declaration is a warning and the run continues. |
| `enforce` | The graph is refused; `install`, `deps` and `projects sync` still run. |

`putnami deps prune` removes the declarations that nothing backs.

## Aliases and groups

Define shortcuts in `putnami.workspace.json` for frequently used targets:

```json
{
  "projectAliases": {
    "web": "/typescript/frameworks/web",
    "cli": "/tooling/cli"
  },
  "groups": {
    "frontend": "/typescript/frameworks/web,/typescript/frameworks/ui",
    "all-go": "/go/..."
  }
}
```

Aliases and groups can also be defined in scope-level `putnami.json` files. They are merged across the workspace and every scope, and a name declared twice is an error.

## Introspection commands

```bash
putnami workspace describe          # Workspace name, root, project and extension counts
putnami projects list               # All projects with paths and tags
putnami projects describe <project> # Dependencies, exports, config for one project
putnami projects owner <path>       # The project that owns a file
putnami projects deps <project>     # Dependencies; --dependents, --transitive
putnami projects why <from> <to>    # How a change in one project reaches another
```

All introspection commands support `--output=jsonl` for machine-readable output.
