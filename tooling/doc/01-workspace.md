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

The workspace root is the nearest `putnami.workspace.json` above the current directory; a `package.json` `workspaces` field marks no root.

Putnami discovers projects from the workspace includes: the root `putnami.workspace.json` entries that resolve to direct projects or autonomous scopes. A root `package.json` `workspaces` field is not a discovery source.

`putnami projects sync` adds directories that are not yet members to the `includes`: those with a `putnami.json` or a marker an installed extension declares (`package.json`, `go.mod`, `pyproject.toml`). With a monorepo-tool extension (turbo, nx, moon, rush, bazel, pants), only the directories that tool lists are adopted.

A directory below the workspace root that holds its own `.git` entry, a submodule or a nested clone, is another repository: `putnami init` and `projects sync` register no project in or below it, and `init` detects no language there. `projects sync --prune` keeps a member you declared there by hand, and one inside a submodule `.gitmodules` lists that a plain clone left uninitialized.

`putnami init` in a folder that a Git work tree holds, at its root or below it, reuses that repository and creates no `.git`; outside any work tree it initializes Git in the workspace folder. When an installed extension declares a language sync task, `projects sync` over a workspace that declares no project yet runs none, succeeds and names `putnami projects create` as the next command; over declared members that resolve no project it runs none, fails and names `putnami projects sync --prune`. When `--prune` removes the last project, the sync tasks run over the empty membership: the root `package.json` `workspaces`, the `go.work` `use` list and the `[tool.uv.workspace]` members no longer list it.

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

Versions are never declared: the next version advances from the line's last
release tag by the conventional commits that touch the line. A breaking commit
advances the minor before 1.0 and the major after, `feat` the patch before 1.0
and the minor after, `fix` and `perf` the patch; other commits advance nothing,
and a commit that touches only `preview` or `experimental` projects of
[`putnami.support.json`](../../protocols/support/README.md) a patch at most. A
commit with no release tag is a pre-release, `<next>-<yyyymmddHHMMSS>-<sha>`, with
`-<dirtyHash>` appended for a dirty tree.
A shallow clone is refused: run `git fetch --unshallow --tags`.

`putnami version tag --scope <line> --dry-run` prints the proposed tag and
changelog; `--yes` writes the changelog in a release commit and tags it.
Publish on the tagged commit, then push the tag:

```bash
git push origin HEAD                  # the release commit, without its tag
putnami publish --scope <line>        # on the tagged commit, with a clean tree
git push origin <tag>                 # once the publish succeeds
```

`--scope` is required when `HEAD` carries the tags of several lines. To start a
line at another version, tag a commit by hand once.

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

A project overrides one entry in its own `putnami.json`, replacing it whole (it
does not inherit the workspace's `scopes` map). `DOCKER_REGISTRY`
and `PUTNAMI_REGISTRY_URL` override an entry for one run; the Go entry has no
variable, since the Go tools read `registries.go` alone.

### Activated scopes

A scope is not a project: only its `includes` run jobs. Set `activate: true` to
make the scope directory a project too, for scope-shaped artifacts such as
workspace-level infrastructure:

```jsonc
// cloud/putnami.json
{
  "name": "cloud",
  "activate": true,
  "includes": ["workloads/api", "workloads/worker"],
  "extensions": ["/cloud/extension"]
}
```

The scope's ID is its path (`/cloud`); its `tags`, `extensions` and `options`
apply to it as well as to its children, and its jobs run before theirs. A scope
that declares a `line` cannot set `activate`.

### Distribution visibility

`distribution.visibility` (`internal`, `private` or `public`) states who may pull
what a project publishes, and is not the import-boundary `visibility` above. A
project takes its own level, else the deepest scope's, else the last matching
`distribution.members[]` rule of `putnami.ci.json`.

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

A workspace-root file a language extension watches for every project, such as `bun.lock`, the root `package.json`, `go.work` or `putnami.workspace.json`, selects only the projects whose share of it moved: the extension digests the part of the file each project reads, at the baseline and in the tree, the same digest the task keys read, so a dependency added to one project selects that project and its dependents, and a project added selects that project. A share an extension cannot digest, such as one under an unknown member or in a file that does not parse, selects its project, an entry removed from `includes` selects every project that watches `putnami.workspace.json`, and the run prints one line per file that says which extension kept which projects and why. A root file no extension shares out, such as `go.work.sum`, selects every project that watches it.

A generated client (`generatedFrom`) is selected by a provider change only when it touches the provider's `schema/openapi.json`. A file a task reads but its project never declared as an input is in neither the cache key nor the selection: declare it (see [Declared file inputs](#declared-file-inputs)).

```bash
# Build only what changed
putnami build --impacted

# Preview what would run
putnami build --impacted --plan
```

When `--baseline` is omitted, Putnami resolves the baseline from workspace `baseline`, the nearest `epicBranches` branch, the trunk (`origin/HEAD`, else the remote-tracking branch of the default branch `git ls-remote --symref origin HEAD` names, asked once per command for a few seconds at most, else `origin/main`, `origin/master`), local `main` or `master`, then the branch upstream unless it is the branch's own counterpart, then the nearest remote branch the work forked from, such as the work branch a single-branch clone fetched, skipping the branch's own counterpart and any branch that already contains `HEAD`. If none resolve, `--impacted` falls back to `--all`, and names the `git fetch` that adds the remote's default branch when only its local ref is missing; use `--impacted-strict` to fail instead.

When nothing is impacted, Putnami prints `No impacted projects found against <baseline>` and exits 0.

`disable.tags` drops matching projects from every default run and `disable.jobs` removes a job, so a green `--impacted` gate can run less than it looks. Name such projects with `--projects` or `--tag` to gate them.

`--verbose` or `--plan` shows why a selection is as large as it is.

### Declared file inputs

A project declares the files its commands read as `options.<layer>.filePatterns` in `putnami.json`:

```json
{
  "options": {
    "test": { "filePatterns": ["src/**", "../../.agents/skills/**", "!**/*.snap"] }
  }
}
```

The build cache hashes the files a declaration selects, and `--impacted` selects the declaring project when one changes. `*` matches inside a segment, `**` any number of segments, a leading `!` excludes, and only a literal `../` reaches outside the project. Prefix a pattern with `git:` to read only tracked, non-ignored files, as in `git:../sibling/doc/**`. A pattern stops at the root of every project nested in the one it reads, so an edit inside a nested project keys and selects that project alone; a pattern whose literal prefix names the nested root, such as `clients/ts/src/**`, reads below it.

## Declared dependencies

A `dependencies` entry in `putnami.json` that no import backs widens `--impacted` and the cache key for nothing. `options.workspace.declaredEdges` (`off`, `report` by default, or `enforce`) decides whether it warns or is refused; `putnami deps prune` removes it. In `report` mode, every unbacked edge shares one warning per command, which says it clears once a source imports the dependency, so an edge `putnami deps add` declares before the code that imports it does not print one warning per edge; `--verbose` names the repair of each.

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

Aliases and groups can also be defined in scope-level `putnami.json` files. A name declared twice is an error.

## Introspection commands

```bash
putnami workspace describe          # Workspace name, root, project and extension counts
putnami projects list               # All projects with paths and tags
putnami projects describe <project> # Dependencies, exports, config for one project
```

All introspection commands support `--output=jsonl` for machine-readable output.
