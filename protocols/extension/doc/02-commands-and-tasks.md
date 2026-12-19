# Commands and Tasks

Extensions expose functionality through **commands** (the public API) and implement it with **tasks** (atomic executable units).

## Commands

A command is a user-facing operation invoked via `putnami <command>`:

```json
{
  "commands": {
    "build": {
      "description": "Build the project",
      "activationFiles": ["tsconfig.json"],
      "flags": {
        "target": {
          "type": "string",
          "default": "production",
          "choices": ["development", "production"]
        }
      },
      "run": [
        { "id": "transpile", "task": "build-transpile" }
      ]
    }
  }
}
```

### Command Fields

| Field | Required | Description |
|-------|----------|-------------|
| `run` | **yes** | Pipeline step DAG |
| `description` | no | Human-readable description |
| `activationFiles` | no | File patterns that must exist for the command to activate |
| `traits` | no | Orchestration hints that replace the verb's default traits: `heavy`, `requiresRunnable`, `injectPublishChannels`, `sideEffects`, and from contract 11 `kind`, `workload`, `rewritesSources` and `consumesReleaseSet` ([traits](06-verbs.md#declaring-traits)) |
| `flags` | no | CLI flags the command accepts |
| `defaults` | no | Default parameter values |
| `dependsOn` | no | Command prerequisites. Bare names are same-project prerequisites; `command~step` waits for one step of a same-project prerequisite (contract 18); `!command` is a session barrier across the current project selection; `^command` plans the command in every project of the dependency closure (contract 22) |
| `sessionPrerequisites` | no | Dependent-owned same-session commands with optional condition, selection, project policy, gates, and local parameter bindings |
| `priority` | no | Higher priority sorts earlier when multiple extensions provide the same command |
| `quiet` | no | Suppress from job recap |
| `visibility` | no | `public` (default) or `internal` |
| `outputs` | no | Named outputs projected from step results |
| `channel` | no | Execution channel for concurrency control |

### Activation

Commands only activate for projects that match `activationFiles` patterns. If no patterns are specified, the command activates for all projects that use the extension.

### Command Dependencies

Command-level `dependsOn` auto-plans prerequisite commands before the command
runs:

```json
{
  "commands": {
    "publish": {
      "dependsOn": ["!lint", "!test", "!build", "!package"],
      "run": [{ "id": "push", "task": "publish-push" }]
    },
    "deploy": {
      "dependsOn": ["!publish"],
      "run": [{ "id": "apply", "task": "deploy-apply" }]
    }
  }
}
```

Bare command names are same-project prerequisites: `dependsOn: ["build"]`
plans `build` for each project that has the dependent command, then root steps
of the dependent command wait for that project's `build` leaf steps.

`command~step` names one step of a same-project prerequisite. The planner plans
the whole command, as for a bare name. The root steps of the dependent command
depend on that step, in each extension that runs it for the project, and read
its files. They also run after every other leaf step of the command, through
order-only edges. An order-only edge keeps a leaf's files only when the
dependent reads them, such as a dependent whose cache key reads a file the leaf
writes. A step the plan does not hold adds no dependency: a step the command
does not declare for the project, or one that an `if`, an activation gate or
`disable` removes. The order-only edges remain.
A dependent that reads a step only some providers run names each candidate
step:

```json
{
  "commands": {
    "clientgen": {
      "dependsOn": ["build~generate", "build~describe"],
      "run": [{ "id": "generate-go", "task": "clientgen-go" }]
    }
  }
}
```

Name a step when the dependent reads only what that step writes. A dependency
tells the cache that the dependent reads the producer's files, so a `minimal`
cache session then serves the other leaf steps of the prerequisite, such as a
compile, from their result alone. A manifest that uses the form requires
`cliContract: 18`.

Names prefixed with `!` are session barriers. `!build` plans `build` across the
current project selection, then every root step of the dependent command waits
for every `build` leaf job in the final plan. These are functional dependencies:
if a barrier job fails, downstream release/deploy jobs are skipped.

A session barrier names a whole command, so `!command~step` is invalid.

Names prefixed with `^` reach the dependency closure. `^client-generate` plans
`client-generate` in every project the dependent's project depends on, directly
or transitively, and every root step of the dependent command waits for each
one's leaf steps. A project that does not run the command adds no dependency.
Use it when a command reads what a prerequisite writes in its dependencies,
such as a type check that compiles their generated clients. `^command~step` is
invalid, and a manifest that uses the form requires `cliContract: 22`.

Pipeline-step references prefixed with `/` or `*` are invalid at command level;
put them on the relevant entry in `run` instead.

### Conditional Session Prerequisites

Use `sessionPrerequisites` when the dependent command owns more policy than a
plain `!command` barrier can express. This field requires `cliContract: 4`;
contract-3 readers cannot represent its execution gates and must reject it:

```json
{
  "commands": {
    "deploy": {
      "sessionPrerequisites": [{
        "command": "publish",
        "if": "!params.preview",
        "projectsFromParam": "apps",
        "projectIf": "params.deploy.enabled != false && params.deployPrerequisite != false",
        "dependsOn": ["lint", "test", "build", "validate", "validate-workspace"],
        "params": {
          "docker": { "value": true },
          "publishConfig": { "fromProjectParam": "deploy.publishConfig" }
        }
      }],
      "run": [{ "id": "apply", "task": "deploy-apply" }]
    }
  }
}
```

`if` reads the owning command's resolved parameters. `projectsFromParam` names
a string parameter containing a workspace target expression; an absent or
empty value keeps the current selection. `projectIf` is then evaluated for
each candidate using that project's resolved owning-command parameters.

Every root from every extension contributing the prerequisite command waits
for the session leaves of every command in `dependsOn`. The dependent command's
roots wait for all prerequisite leaves, so an ordinary failure blocks the
dependent side effect. `params` applies only to jobs introduced by this
relation: `value` supplies a constant, while `fromProjectParam` copies a dotted
path from the owning parameters resolved for that project. A separately invoked
prerequisite command does not inherit these overrides. A missing dotted path is
an error. One command identity is never first-wins: an explicit invocation, a
`dependsOn` expansion, or another relation with incompatible local parameters
fails planning instead of silently reusing a differently configured job.

For a workspace-once contributor, constant bindings are shared and selections
from compatible relations are merged deterministically. A `fromProjectParam`
binding is accepted only with one selected project; choosing a project-derived
value across multiple projects is ambiguous and fails closed. Relation-local
bindings also cannot overwrite a literal `run[].with` value.

### Shared Root Commands

Multiple extensions may declare the same command name. Putnami composes all active contributors for the selected project into one execution plan, so extension authors should attach common workflows to canonical root commands such as `publish` and `deploy` instead of requiring users to remember extension-specific commands.

Step IDs only need to be unique inside one extension command. When two active contributors use the same step ID, the CLI namespaces scheduler keys by extension identity internally while keeping displayed names as `{command}~{step}`. A command name and a step ID are each one path segment, which holds no `~` ([Validation](04-validation.md#command-names-and-step-ids)).

Flags with the same name across active contributors must have identical definitions. Identical shared flags are accepted; conflicting definitions fail validation before execution. Unique extension-specific flags remain available in `params`.

A flag may declare `ciDefault` next to `default`. When the `CI` environment variable is set to a non-blank value, the CLI uses `ciDefault` in its place; options and an explicit flag still win. Every flag of a command keys every task of the command, except a flag with a `ciDefault`: it keys only the tasks that declare it as an input, so CI and local runs share the entries of the other tasks.

Command groups can act as aliases by pointing a subcommand at the same flat command:

```json
{
  "commandGroups": {
    "cloud": {
      "subcommands": {
        "deploy": { "command": "deploy" }
      }
    }
  }
}
```

This keeps `putnami cloud deploy` as a compatibility surface while `putnami deploy` remains the canonical composed command.

A command group can declare shared `flags` once, inherited by every subcommand instead of redeclared on each one:

```json
{
  "commandGroups": {
    "cloud": {
      "flags": {
        "env": { "type": "string", "default": "prod" }
      },
      "subcommands": {
        "status": { "command": "cloud-status" },
        "deploy": {
          "command": "cloud-deploy",
          "flags": { "env": { "type": "string", "default": "staging" } }
        }
      }
    }
  }
}
```

A subcommand's effective flags merge three layers in increasing precedence — the flat command target's flags, the group's shared flags, then the subcommand's own flags — so the more specific declaration wins (here `deploy` overrides the inherited `env` default). That merged set is what `putnami cloud <subcommand> --help` renders, what shell completion offers, and what supplies flag defaults during param resolution. Names that collide with a Putnami global flag (such as `--output` or `--dry-run`) are consumed by the CLI before the extension sees them, so declare only extension-owned names here.

Command groups can include nested subcommands for extension-owned verbs. The
top-level subcommand keeps the flat `command` binding used by the dispatcher;
nested subcommands inherit that target and contribute static completion
metadata:

```json
{
  "commandGroups": {
    "cloud": {
      "subcommands": {
        "config": {
          "command": "cloud-config",
          "subcommands": {
            "list": { "positionals": [{ "name": "project" }] },
            "show": {
              "positionals": [{ "name": "project" }],
              "flags": { "with-secrets": { "type": "boolean" } }
            }
          }
        }
      }
    }
  }
}
```

The CLI uses this tree for shell completion only; extension binaries still
receive and parse the nested verb arguments themselves.

A command group can name a `default` subcommand. `putnami <group>` with no
subcommand word runs it, with any flags that follow, so `putnami audit
--depth=2` runs `putnami audit run --depth=2`. `putnami <group> --help` and
`putnami <group> help` still print the group help. The value must name one of
the group's own subcommands; the strict parser rejects any other value with
`unresolved-default-subcommand`. A group without `default` prints its help
when no subcommand is named.

A default subcommand can declare `positionals`. Then a word after the group
that names none of its subcommands runs the default, with that word as the
default's first argument:

```json
{
  "commandGroups": {
    "stage": {
      "default": "up",
      "subcommands": {
        "up": {
          "command": "stage-up",
          "positionals": [{ "name": "project", "required": true }]
        },
        "list": { "command": "stage-list" }
      }
    }
  }
}
```

Here `putnami stage /apps/web --keep` runs `putnami stage up /apps/web
--keep`. A declared subcommand wins over a word of the same name:
`putnami stage list` runs `list`, so a project named `list` is addressed by
its id, `putnami stage /apps/list`. The CLI parses no positional value itself:
the word reaches the default's process first among its arguments, and the
process validates it. Help prints each positional in the usage line, `<name>`
when it is required and `[<name>]` otherwise, and shell completion offers the
workspace's project ids after the group word when the default's first
positional is named `project`. A word after a group whose default declares no
positional stays an unknown subcommand. A manifest whose default declares
positionals requires contract 15 (see [Validation](04-validation.md));
positionals on another subcommand keep the base stamp.

A subcommand declares whether it needs a workspace with `workspace`: `required`
(the meaning of an absent value) or `optional`. An `optional` subcommand must
also be `interactive: true`; the strict parser rejects any other combination
with `invalid-workspace-requirement`, and an unknown value with
`invalid-enum`:

```json
{
  "commandGroups": {
    "audit": {
      "default": "run",
      "subcommands": {
        "run": { "command": "audit-run", "interactive": true, "workspace": "optional" },
        "report": { "command": "audit-report" }
      }
    }
  }
}
```

Outside any workspace, the CLI loads only the extensions pinned in the user
scope (`putnami extensions install --user <name>`) and runs only their
`optional` subcommands. Every other command, including `putnami audit report`
here, fails with `putnami: no workspace found (looking for
putnami.workspace.json)` and exit code 1. The subcommand's process starts in
the caller's directory, and its job context carries a `userScope` member that
names that directory; see the job context protocol
(`protocols/job/README.md`). Every interactive launch, inside a workspace or
outside one, also carries `invocationDir`, the directory the user typed the
command in, which a command resolves its relative path arguments against. The
CLI consumes the output globals before the subcommand is reached, so the
launch carries the ones the user typed as job context params: `verbose` for
`--verbose` or `--debug`, `quiet` for `--quiet`, and `color`, `false` for
`--no-color` and `true` for `--color`. Each is absent when not typed, beside
`output`, the resolved output mode. A planned job's params carry none of them.
Inside a workspace, `workspace` changes nothing: the workspace's own pin of the
extension runs.

A subcommand that reads no installed workspace state declares
`workspaceState: "none"`. Before any other extension command, the CLI restores
the workspace on first use: when the recorded install state is missing or
stale it runs the implicit install, then restores the generated clients. It
skips both for a subcommand that declares `none`, such as a command that reads
one file and calls one endpoint. `none` is the member's one value; the strict
parser and the schema refuse any other with `invalid-enum`. Absent, the
subcommand may read any installed state, and the bootstrap runs. The
declaration is the author's claim: a subcommand that does read installed state
finds it missing on a fresh checkout.

The CLI reads `workspace`, `workspaceState`, `interactive` and `default` on the group and the
top-level subcommand it dispatches, and the `positionals` of the subcommand a
group defaults to. A nested subcommand is validated with the
same rules and carries no dispatch meaning.

An `interactive` subcommand's process can call the CLI that started it. The
CLI opens a host RPC channel for that launch and passes the socket path in
`PUTNAMI_HOST_RPC` and a per-launch token in `PUTNAMI_HOST_RPC_TOKEN`. The
channel closes when the process exits. Through it, the process calls a
collaboration contract operation and gets the envelope `putnami <contract>
<operation> --output=json` prints, without starting `putnami` again. A
subcommand that is not `interactive` runs as a planned job and gets no
channel: its result is cached, and a call its cache key does not cover must
not decide it. The wire contract is
[`hostrpc`](../hostrpc/README.md); Go extensions call it through
`go.putnami.dev/sdk/extension/hostrpc`. No manifest member declares the
channel, so it does not move the `cliContract`.

Neither `workspace` nor `default` moves the manifest's `cliContract`. A CLI
that predates them ignores both: it prints the group help where a newer CLI
runs the default, and it never runs a subcommand outside a workspace. Both
readings fail safe, so no contract increment is needed.
`workspaceState` does not move it either: a CLI that drops the member runs
the bootstrap, which is the behavior before the member.
A default that declares positionals is different: an older CLI answers
"unknown subcommand" for the word the default takes, so that manifest requires
contract 15.

### Workspace Membership

Every job a command runs, planned or interactive, receives the complete
workspace membership in the `workspaceProjects` member of its job context.
Each entry carries the project's resolved `type`: the type its `putnami.json`
authors, else the type its provider reported, else `application`, the
workspace default. The Go extension reports `library` for a Go module without
a `main` package, so a Go library whose `putnami.json` authors no type still
reads `library`. A command that acts on deployable workloads reads `type` there
and does not classify projects itself. Inside `workspaceProjects`, whose
producer resolves every classification, an entry without `type` comes from a
CLI that predates the member: a command that acts on workloads declines rather
than reading it as `application`. Each entry also carries the project's
resolved `runsWith`: the list its `putnami.json` authors, else the one its
provider reported, such as the `putnami.runsWith` of a TypeScript
`package.json`. A command that composes a workload with the workloads it runs
with reads `runsWith` there, not from `config`, which holds only the authored
list. An entry without `runsWith` runs with nothing. The job context protocol
(`protocols/job/README.md`) defines both members.

## Tasks

A task is an atomic executable unit — a subprocess with defined inputs, outputs, and caching:

```json
{
  "tasks": {
    "build-transpile": {
      "kind": "command",
      "command": "bun",
      "args": ["run", "{extensionRoot}/bin/build"],
      "cwd": "{projectRoot}",
      "timeoutMs": 300000,
      "inputs": {
        "source": { "from": "project", "files": ["src/**/*.ts"] },
        "config": { "from": "project", "files": ["tsconfig.json"] },
        "lock": { "from": "workspace", "files": ["bun.lock"] }
      },
      "outputs": {
        "dist": { "kind": "directory", "path": "dist/" }
      },
      "cache": {
        "enabled": true,
        "deterministic": true
      }
    }
  }
}
```

### Task Fields

| Field | Required | Description |
|-------|----------|-------------|
| `kind` | **yes** | Execution kind (currently only `command`) |
| `command` | **yes** | Command to execute |
| `args` | no | Command arguments |
| `cwd` | no | Working directory (supports `{projectRoot}`, `{extensionRoot}`) |
| `env` | no | Environment variables |
| `timeoutMs` | no | Execution timeout (default: 300000ms) |
| `inputs` | no | Input port declarations |
| `outputs` | no | Output port declarations |
| `cache` | no | Cache policy |
| `batchable` | no | Same-key batching policy for per-project tasks: the ready jobs of one key share a command; a task whose cache is off, or whose policy sets `waitsForPeers`, waits for its first-wave peers |
| `declares` | no | Task contract v3: exact outputs, effects, the publish channels a publish task serves, and source mutation |
| `nativeRegistryCredential` | no | `{"registry": "go", "endpoint": "origin"}`: the job reads the native credential (`.netrc`, `.npmrc`) of that endpoint of the project's effective `registries`. The engine materializes it once per host for 4 minutes before the first job that needs it and tells the job in `PUTNAMI_NATIVE_REGISTRY_CREDENTIALS`, which `registrycred.EnsureNativeCredential` reads. Never part of cache keys |
| `selection` | no | `none`: the task reads no run selection. The CLI hands it no `selection` and no `selectedProjects` in its job context, so no `PUTNAMI_SELECTED_*` variable and no selection template variable, and keys it on no selected project, so one cache entry serves every selection. Absent, the task may read the selection, and a task that runs once for the workspace is keyed on the projects the run selected. A batchable task does not declare it. Requires contract 30 |
| `extensionPins` | no | `none`: the task reads and writes no extension pin, neither the version constraint of an `extensions` entry of the workspace root's `putnami.workspace.json` nor an `extensions` entry of its `putnami.lock.json`. The CLI keys those two files without those members in every input that selects them, other than a file an input selector lists, so moving a pin keeps the task's key; the build the task runs reaches its key through the extension's implementation digest, and a task that reads the project graph the other extensions' builds report keys it through a git: input. Absent, the key holds every byte of both files. Read from contract 35, which raises no floor: an older reader drops the member and keys every byte (see [the ADR](../../../tooling/cli/doc/adr/a-task-that-reads-no-extension-pin-keeps-its-key-across-a-pin-move.md)) |
| `inputSchemaRef` | no | Reference to a contract schema for input validation |
| `outputSchemaRef` | no | Reference to a contract schema for output validation |

### The Task Contract (`declares`)

Without `declares`, a task's filesystem footprint is **inferred**: the runner
captures a directory and subtracts what was in it beforehand to guess which
files the task produced. Inference is why identical sources can store different
bytes under the same cache key, and why every new artifact shape needs another
special case.

`declares` replaces the guess with a statement. It is **additive** — a task
without it keeps the inferred behavior exactly — so a manifest migrates one task
at a time:

```json
{
  "tasks": {
    "build-generate": {
      "kind": "command",
      "command": "bun",
      "args": ["run", "{extensionRoot}/bin/generate"],
      "writes": ["gen"],
      "declares": {
        "outputs": {
          "gen": { "kind": "directory", "root": "project", "path": ".gen" },
          "coverage": {
            "kind": "file",
            "root": "command-output",
            "path": "lcov.info",
            "optionalEmpty": true
          }
        },
        "effects": ["toolchain-cache"]
      }
    }
  }
}
```

`declares.outputs` are **filesystem** artifacts, keyed by output id. They are
distinct from the sibling `outputs` map, which declares data ports for pipeline
wiring — though a declared output may take its path from such a port (see
`pathFrom`).

#### Declared Output Fields

| Field | Required | Description |
|-------|----------|-------------|
| `kind` | **yes** | `file` (one regular file), `directory` (the whole subtree, recursively), or `runtime-file` (a file that only means anything inside the invocation that wrote it) |
| `root` | no | `project` (default), `workspace`, or `command-output`. Left unset for an invocation-scoped output |
| `scope` | no | `durable` (default) or `invocation` — see [lifecycles](07-lifecycles.md) |
| `sensitive` | no | The output's path and bytes never reach events, results, sessions, telemetry, or cache traffic. Requires `scope: "invocation"` and a literal `path` |
| `path` | one of | Literal root-relative path |
| `pathFrom` | one of | Name of a port in the task's `outputs` map whose runtime value is the path |
| `within` | no | Root-relative subtree a `pathFrom` output's reported path must equal or lie under. A path outside it leaves the run uncached, and the planner takes the output's write to be this subtree instead of the whole root. Requires `pathFrom` |
| `optionalEmpty` | no | The output may legitimately be absent, or empty, after a successful run |
| `emptied` | no | The engine empties this `optionalEmpty` **directory** or removes this `optionalEmpty` **file** before the task executes and on a restore of an entry that records it empty. Requires a durable scope, a literal `path`, and the `project` or `workspace` root. On a file it requires CLI contract 27 |
| `readByDependents` | no | The projects that depend on the owning project read this output as part of that project, such as a generated client they compile. The planner orders their jobs after the task. Requires a durable scope and the `project` root |
| `excludes` | no | Root-relative subpaths this **directory** output cedes: neither captured nor restored with it, and ownable by another task |
| `preserves` | no | Output-relative subpaths of this **directory** output the workspace owns (a `putnami.json`, a `go.mod`): never captured, never replaced or deleted by a restore, never judged for drift. Allowed on a `pathFrom` output |
| `drift` | no | `warn` or `fail`: the engine compares the bytes the task produces (or a cache hit restores) with the bytes present at the path immediately before, and reports a difference as `generated-output-drift` |
| `description` | no | Human-readable description |

Exactly one of `path` and `pathFrom` is set. `pathFrom` exists for outputs whose
location is chosen per project — a configured generated-client directory —
so they stay declarable instead of hard-coded in the runner.

A `pathFrom` output's path is unknown until the task runs, so before the run
the planner counts it as a write to its whole root: every key that reads a file
of the project moves. When the path always lands in one subtree, set `within`
to that subtree. The planner then moves only the keys that read a file under
it, and the engine caches no entry for a run whose port reports a path
outside it.

A generated client is often a project of its own, and the projects that depend
on it compile it. A resource conflicts only within one project, so no resource
orders the generator against their jobs. Set `readByDependents` on the output
those projects read. The planner then runs every job of every project that
depends on the owning project, directly or transitively, after the task. The
edge orders execution only: it never enters a cache key. The output must be
durable and lie under the `project` root, because the `workspace` and
`command-output` roots and the invocation scratch lie outside the project.

A `path` is canonical and concrete: slash-separated, cleaned, relative to its
root, never the root itself, and never a glob or a template variable. The root
is what makes the same declaration resolve per project:

| Root | Resolves to | Ownership |
|------|-------------|-----------|
| `project` | The project directory | Per project |
| `workspace` | The workspace root | Workspace-global: two tasks that declare the same path collide even across projects |
| `command-output` | `.putnami/out/<project>/~<command>` | Per command: that directory is **shared by every step of one command**, which is exactly why steps must name their own files |

The `~` before the command name keeps one project's command directories out of
every other project's tree. Projects nest: without the marker, project `/a`'s
`test` directory (`.putnami/out/a/test`) would hold the whole output tree of a
project at `/a/test`. A command name starts with a letter or a digit, and a
project path segment that starts with `~` is written with a second `~`, so a
marked segment never names a project directory. The workspace root project owns
`.putnami/out/~<command>`. Extensions compute the directory with
`CommandOutputDir` in `go.putnami.dev/protocol/workspace` instead of joining
the segments themselves.

An **invocation-scoped** output (`"scope": "invocation"`) resolves against the
invocation's private scratch instead, which is not a staging root and is never
captured — so it leaves `root` unset. See
[lifecycles](07-lifecycles.md) for the sensitive-artifact rules and the
`runOn: "finally"` finalizer that tears one down.

`optionalEmpty` is the difference between "this run produced nothing, which is
fine" (coverage off, no client generated) and "the task and its declaration
disagree". Without the flag, a missing declared output is a defect.

Before a task executes, the engine empties each directory output with a
literal `path` that the task owns, except an `optionalEmpty` one under the
`project` or `workspace` root that does not set `emptied`. A restore of an
entry that recorded an emptied `optionalEmpty` output empty also empties it.
A task keeps no state there that must outlive a run. See
[declared outputs](../../../tooling/doc/03-jobs-&-caching.md#declared-outputs).

An `optionalEmpty` output under the `project` or `workspace` root can hold a
file no task writes, such as a committed configuration, so the engine leaves it
as it stands unless the output sets `emptied`. Set `emptied` when only the task
writes the path. The output then holds what the task's last execution or
restore wrote and nothing else, so a later task that reads it can fold the
task's key instead of hashing its bytes. An
`optionalEmpty` `command-output` directory and a required directory are emptied
without the flag, and declaring it there is an error.

On a file, `emptied` makes a run that writes no file cacheable as the file's
absence: the engine removes the file before the task executes and on a restore
of an entry that records it absent, so a hit never leaves a file an earlier run
wrote. A task whose skip writes no manifest declares the manifest this way
instead of as a required output, which would cache nothing for the skip. The
flag on a file raises the manifest's contract to 27. A required file is
present in every stored entry, and declaring the flag on one is an error.

#### Ceding a Subpath (`excludes`)

A task that declares a subtree **whole** and runs **first** makes everything a
later task writes into that tree uncapturable: the first task's snapshot
predates those bytes, and its restore replaces the tree with that snapshot, so
a run that serves both tasks from cache loses them. `excludes` resolves that
without splitting the tree — the owner cedes exactly the subpath the later task
produces, and the later task declares it:

```json
{
  "tasks": {
    "build-generate": {
      "declares": {
        "outputs": {
          "gen": {
            "kind": "directory",
            "root": "project",
            "path": ".gen",
            "excludes": [".gen/migration-bundle"]
          }
        }
      }
    },
    "build-describe": {
      "declares": {
        "outputs": {
          "migrationBundle": {
            "kind": "directory",
            "root": "project",
            "path": ".gen/migration-bundle",
            "optionalEmpty": true
          }
        }
      }
    }
  }
}
```

Each entry is a literal cleaned path, **strictly inside** `path` and never equal
to it, and duplicates are a validation error. Only a `directory` output with a
literal `path` may cede: a file has no subpath, and a `pathFrom` value is
unknown until the task runs, so "inside `path`" would not be decidable from the
manifest.

Two consequences are worth stating:

- The ceded region has **one** owner, not none: a third task claiming it still
  collides with the task that took it. A ceded subpath that nobody claims is
  captured by nobody — which is what the declaration says.
- The ceding task's restore leaves the ceded subtree exactly as it finds it,
  the way its execution would: the directory swap carries whatever sits there
  over into the restored tree. Restore order
  still matters for a different reason: the owning task must run **after** the
  ceding task in every command that schedules both, because its restore (or
  execution) is what makes the ceded path reflect the current sources.

#### Leaving Workspace Files Alone (`preserves`)

A generated directory can be a workspace project of its own: an author commits
a `putnami.json` beside the generated client, and a Go client module keeps its
`go.mod` and `go.sum`. Those bytes belong to the workspace, not to the task.
The task may scaffold one when it is absent, but a capture that records it and
a restore that swaps the recorded tree in would delete or overwrite the
workspace's copy on every cache hit. `preserves` names them:

```json
"declares": {
  "outputs": {
    "client": {
      "kind": "directory",
      "pathFrom": "clientOutput",
      "optionalEmpty": true,
      "preserves": ["go.mod", "go.sum", "putnami.json"],
      "drift": "fail"
    }
  }
}
```

Each entry is relative to the **output**, not to the root, so it is decidable
on a `pathFrom` output too, and it may name a directory: the TypeScript client
tasks preserve `node_modules`, the install a consumer materializes inside a
client that is a package of its own. A preserved path is not captured, a restore leaves
whatever the destination holds there (or its absence) exactly as it is, and a
`drift` comparison judges it on neither side. Nothing owns a preserved path,
so it takes no part in ownership. Only a durable `directory` output may
preserve anything.

#### Policing Committed Generated Bytes (`drift`)

A generator that writes into the worktree — a client, a schema sidecar, a
migration, a rendered document — produces bytes the repository **commits**.
Whether the committed bytes still equal what the current inputs generate is a
question only the writer can answer, and only at the moment it writes: a
verifier that runs later in the session sees a tree the generator, or a cache
restore, has already rewritten. The policy therefore rides on the declared
output:

```json
{
  "tasks": {
    "clientgen-go": {
      "outputs": { "goClientOutput": {} },
      "declares": {
        "outputs": {
          "client": {
            "kind": "directory",
            "pathFrom": "goClientOutput",
            "optionalEmpty": true,
            "drift": "fail"
          }
        }
      }
    }
  }
}
```

| `drift` | Meaning |
|---------|---------|
| absent | No comparison |
| `warn` | The engine emits `generated-output-drift` at warning severity, naming the added, removed and changed paths; the task keeps its status |
| `fail` | The same diagnostic at error severity, and the task fails with that code. Its outputs are still written or restored, so the worktree holds the regenerated bytes and the operator commits them. Outside CI and a hosted run, without `--fail-on-drift`, a run with no side effects reports it at warning severity instead and the task keeps its status, unless a file that differs is the contract a generated client of the run reads; a serve run always warns |

An output that held no bytes before the run is a first generation. Outside a
hosted run, when Git tracks no file under the output's root, the project
directory or the workspace root, it reports nothing: the project is one nobody
committed yet, as after `putnami init`. When Git tracks one, it is a warning
that says to commit the output, and the task keeps its status; a run with the
`CI` environment variable set fails it under `fail`. A hosted run fails it
under `fail` like any other difference. A workspace outside Git, or a host
without `git`, counts as untracked. Any other error of the read warns, or
fails in CI under `fail` with the error in the diagnostic.

The engine takes the reference **immediately before the task writes**: for an
executed task, before its process starts; for a cache hit, before the recorded
tree is swapped in. A warm run and a cold run therefore reach the same
verdict. For a literal `path` the reference is that path; for a `pathFrom`
output the path is unknown before the run, so the reference is a digest of the
project tree (dot-directories, `node_modules` and `vendor` excluded), which is
why a `pathFrom` output may carry the policy under the `project` root only.
Neither the reference nor the verdict is a cache-key input, and a drift failure
is never recorded as a replayable failure: it is a fact about the worktree the
task ran in, not about the task's inputs. The `drift` field itself is part of
the task contract, so declaring it moves the task's cache key once.

The policy requires a durable, non-sensitive `file` or `directory` output under
the `project` or `workspace` root. The `command-output` root is never
committed, and a runtime file or an invocation-scoped output is never in the
tree after the run, so none of them has a committed state to drift from.

#### Effects

`declares.effects` names what a task does **beyond** writing its declared
outputs. The vocabulary is closed:

| Effect | Meaning |
|--------|---------|
| `workspace-files` | Rewrites shared workspace-root files that are not its declared outputs (a lockfile, workspace config) |
| `toolchain-cache` | Writes a machine-global toolchain cache outside the workspace (Go module cache, bundler cache) |
| `network` | Performs network I/O that contributes to the result |
| `registry` | Publishes to an external package registry |
| `cloud` | Mutates remote cloud state |
| `process` | Starts a long-lived process or binds a port |

`registry`, `cloud`, and `process` are **external**: replaying a stored result
would skip them entirely, so a task declaring one must set `"cache": false`.
`network` and `toolchain-cache` are not — a cache hit legitimately skips them,
and the declaration documents the dependency.

A task with `"cache": {"deterministic": true}` has its skips cached under its
key. A task that also declares `"recordsSkips": true` marks a skip its key does
not explain, one the network or the host caused, with the result error code
`host-unsupported` (the Go SDK's `MarkHostUnsupported`), and the CLI never
caches that skip. Such a manifest requires contract 37, since an older reader
would cache the marked skip. A deterministic task that does not declare it
keeps its stamp.

A task whose result depends on whether a service answered, such as a test
run that skipped the suites whose test database did not answer, emits a
diagnostic with the code `service-unavailable` (contract 40). The CLI stores
no cache entry for such a result, locally or remotely, and the next run at the
same key executes the task again.

#### Publish Channels

`declares.publishChannels` names the publish channels a publish task
publishes. A project lists its channels in the `publish` list of its
`putnami.json`. A publishing run counts a project's declared channel as served
when the plan holds a job whose task lists that channel, and that job is the
project's own or depends on one of the project's jobs. The CLI knows no channel
name: the extension that publishes a channel is the only place that says so.

```json
{
  "tasks": {
    "publish-npm": {
      "kind": "command",
      "command": "{extensionRuntime}",
      "args": ["publish-npm"],
      "cache": false,
      "declares": {
        "effects": ["network", "registry"],
        "publishChannels": ["npm"]
      }
    }
  }
}
```

A channel name takes any string a project's `publish` list accepts. The list
names at least one channel and each channel once. It is normalized to sorted
order, and a duplicate is a validation error. A task that declares channels also
declares the `registry` effect, because only a task that publishes to a
registry serves a channel. A task that publishes something no project declares
as a channel, such as a configuration or a migration, declares none. A manifest
with a task that declares the field requires CLI contract 12.

#### Source Mutation

`declares.mutatesSources` states that a task rewrites the sources it reads — a
formatter, a `lint --fix`, a codemod. It makes the *possibility* of mutation
known before the task runs; the scheduler can then compare the keyed
project-source digest before and after execution and mark only results that
actually changed those sources as non-restorable. A task that sets it must also
declare the project-scoped `sources` write resource, which is what serializes it
against conflicting jobs:

```json
{
  "tasks": {
    "lint-fix": {
      "kind": "command",
      "command": "biome",
      "args": ["check", "--write"],
      "writes": ["sources"],
      "cache": { "enabled": true, "noOutput": true },
      "declares": { "mutatesSources": true }
    }
  }
}
```

A task that rewrites its sources only under a boolean parameter, such as a
formatter that writes under `fix` and checks otherwise, names it in
`declares.mutatesSourcesUnder`. The parameter must be a `from: "params"` input
of the task, so it is in the task's key, and the task must declare
`mutatesSources`. The CLI still serializes and caches every run of the task as
a source rewriter, the conservative reading; the member states that a run with
the parameter false writes no source. CLI contract 39 names it and raises no
floor.

```json
"declares": { "mutatesSources": true, "mutatesSourcesUnder": "fix" }
```

A task that rewrites a few named files of its project, rather than the sources
the other tasks check, names them in `declares.rewrites`: the `go.mod` and
`go.sum` a `go mod tidy` rewrites. Each entry is a literal project-relative
path that a project input of the task lists, so the key holds the file, and the
member excludes `mutatesSources`. The CLI reuses only a result that left those
files as it found them, as it does for a source rewriter, and serializes the
tasks of one project that rewrite the same file, a task of the project that
mutates its sources included. Unlike `mutatesSources`, it does not order the
readers of the project's sources against the task, so a task that other steps
of the same project depend on can declare it without closing a cycle. CLI
contract 39 names it and raises no floor: a reader below it runs the task as it
did before the declaration.

```json
"inputs": { "modules": { "from": "project", "files": ["go.mod", "go.sum"] } },
"declares": { "rewrites": ["go.mod", "go.sum"] }
```

#### Lockfile-Verified Dependencies

`declares.dependencies` lists the packages a task reads or fetches whose
content a lockfile among its inputs verifies: the Go modules a task resolves
from the module cache or a proxy, which `go.sum` pins, or the `node_modules`
tree a TypeScript step reads, which `bun.lock` pins. Neither is a file of the
task's inputs, but the lockfile is. Each entry names:

| Field | Meaning |
|-------|---------|
| `ecosystem` | The package ecosystem the lockfile pins, written as an ecosystem profile id: `go`, `npm` |
| `input` | A `project`, `workspace` or `closure` input port of the task |
| `lockfile` | The lockfile's literal path, relative to the root that port reads, which the port lists as one of its patterns |

Strict validation refuses an entry whose port does not list the lockfile, so
the task's key always holds the lockfile's bytes, and a changed lockfile
re-keys exactly the tasks whose ports key it. Declare every task that reads a
verified package and key the lockfile only there. The task contract digest
holds the declaration, so adding one keys the task once anew. CLI contract 39
names the member and raises no floor: a reader below it keys the same lockfile
through the same port.

```json
"inputs": {
  "modules": { "from": "project", "files": ["go.mod", "go.sum"] }
},
"declares": {
  "effects": ["network", "toolchain-cache"],
  "dependencies": [{ "ecosystem": "go", "input": "modules", "lockfile": "go.sum" }]
}
```

#### One Owner Per Output

No two tasks may declare the same output path, and nesting counts as the same
path: a file declared inside a declared subtree overlaps that subtree, because
capturing or restoring the subtree also captures or restores the file.
Containment is tested at a path **segment** boundary, so `dist` and `dist2` are
independent. Ownership is what makes declared capture safe to run concurrently —
if two tasks could claim `.gen`, restoring one would silently undo the other.
Root and path comparison is case-insensitive on every host, so `Dist/API` and
`dist/api` cannot become separate owners on Linux and aliases on Windows or a
default macOS filesystem.

### Batchable Tasks

A per-project task can opt into batching:

```json
{
  "batchable": {
    "tool": "biome",
    "maxProjects": 8,
    "maxWorkers": 4,
    "configFiles": [
      "{projectRoot}/biome.json",
      "{workspaceRoot}/biome.json",
      "{extensionRoot}/config/biome.json"
    ]
  }
}
```

`tool` is the stable logical tool identity. `configFiles` is an ordered list;
the first existing regular file supplies a source-qualified configuration
digest. `maxProjects` optionally caps projects in one shared invocation (minimum
2). `maxWorkers` optionally limits batching to scheduler runs at or below that
resolved worker count (minimum 1), which lets extensions retain cross-project
parallelism when a tool's batching is only economic under constrained
concurrency. Omitting either field leaves that dimension unbounded.

`maxProjectsParam` optionally names a parameter that lets a workspace or a
project choose the cap through its options, for example
`options["@putnami/go:test"]["batch-max-projects"]`. The scheduler reads the
parameter from the job's resolved parameters, under its exact spelling first
and then its camelCase alias:

- Absent: `maxProjects` applies unchanged, and the batch key is the key the
  policy produced before it named the parameter.
- A positive integer: it replaces `maxProjects`, and the batch key folds the
  resolved value, so jobs with different caps never share a batch.
- `1`: every project runs alone.
- Any other value: planning fails before any task runs.

The parameter only groups jobs, so it must never key a task. Manifest
validation refuses a task that declares it as an input or a cache key param, a
command that runs the task and declares it as a flag, and a step that binds it,
in either spelling.

From contract 11, `kind` and `phase` describe the shared invocation.
`kind` is `verification` or `diagnostics`: the per-project tally the
scheduler rebuilds from the shared result. `phase` names the phase of each
project's rebuilt run, in lowercase letters, digits and hyphens
([command kinds](06-verbs.md#command-kinds)). A manifest that
declares one requires CLI contract 11. Both fields enter the task contract
digest, so a task that declares them gets a new cache key once.

Omitting `configFiles` opts into the **extension-loop** form: the shared
invocation runs each selected project's own tool pass (its own config discovery)
in a loop, so there is no shared configuration to compatibility-gate on. This is
how the TypeScript build producers (`generate`, `transpile`, `types`, `compile`)
batch. Do not list a per-project file that always exists (e.g.
`{projectRoot}/tsconfig.json`) as the sole candidate: it resolves to a distinct
path per project, giving each a distinct digest and silently disabling batching.

The scheduler groups only jobs that are already ready and share the tool,
resolved configuration file and content, toolchain version, task identity,
effective parameters (for a delegated task, all but the project's own layers
of its extension, below), synthesized execution environment, and policy
bounds.

Two kinds of task wait for their peers: a task whose cache is off, and a task whose
policy sets `waitsForPeers` (contract 44). Set it for a tool whose concurrent
calls repeat each other's work. A peer has the same batch family: the part of
the batch key that the plan fixes, all of it but the config file content and
the presence of inputs. A task of the first wave has no peer among its
transitive prerequisites. While a first-wave peer is not ready yet, the ready
ones wait, as long as other work is in flight; with nothing in flight they run
at once. A peer that waits for another one's result joins a later command. A
member that hits the cache ends before the command of the members that miss.
The wait decides only when a member runs, never its key or its result.

A task whose cache is off may declare `batchable` too: a delegated stack's
task, whose tool keeps its own cache, runs a verb as one tool command. Its
batch key leaves out the project's own
`options["<extension>"]` and `options["<extension>:<command>"]` layers: the
stack reads each member's own from the project. Each member still returns its
own result in `batchResults`, and nothing is cached.

`configFiles` should list only **shared** candidates (workspace- or
extension-scoped). Listing a per-project file that always exists at a distinct
path (e.g. `{projectRoot}/package.json` or `{projectRoot}/pyproject.toml`)
gives every project a distinct digest and its own batch key, so batching
silently never happens. Prefer the shared workspace lockfile/config that all
grouped projects resolve identically.

Batching amortizes only the extension-process overhead, not per-project tool
startup. A **single-tool** task (e.g. `lint`) runs its tool once over every
grouped path. An **extension-loop** task (e.g. `test-run`) runs each selected
project's suite in turn inside the shared process, so it still pays each
project's tool boot but recovers the extension fork/boot cost. Extension-loop
tasks that are heavy should set a conservative `maxWorkers`/`maxProjects`: since
grouping serializes the loop onto one worker, unbounded grouping of heavy suites
can regress wall time when workers are idle.

The shared invocation receives the group through `selectedProjects`, each entry
carrying its own `outputPath` so an extension-loop task writes every project's
captured outputs (coverage, JUnit) to that project's own directory. It must
return one result for every selected project in the final result data:

```json
{
  "batchResults": [
    {
      "projectId": "/packages/api",
      "status": "OK",
      "diagnostics": [],
      "artifacts": [
        {
          "id": "coverage",
          "name": "Coverage Profile",
          "kind": "coverage",
          "path": ".putnami/out/packages/api/~test/coverage.out"
        }
      ],
      "summary": { "errors": 0, "warnings": 0, "infos": 0 }
    }
  ]
}
```

Each item may include `data`, artifacts (`id`, `name`, `kind`, and `path`),
diagnostics (`category`, `severity`, `description`, optional `file`, `line`, and
`column`), summary counts, and `metrics` (each `name`, `value`, and `unit`). The
`metrics` array lets a producer whose per-project `data` is otherwise empty (e.g.
a transpile that returns nil data) still replay its counters —
`transpiled-files`, `type-declarations`, `generate-hash`,
`compiled-executables` — into the reconstructed terminal row so it matches a
singleton run. Any item, whatever its task's kind and status, may set the
string `data.visibleSummary`: its project's stream carries it as a summary
with visibility `always`, which every output mode prints, as a singleton run's
summary emitted with that visibility, such as the files a lint rewrote. Set `timedOut: true` on a `FAILED` item whose failure is a
deadline the tool enforced, such as a test binary that exceeded its timeout:
it is the batch form of `error.timedOut` on a result event, and the CLI does
not record that project's failure for replay. Omit it otherwise.
Putnami splits these back into ordinary per-project results. Cache
keys, entries, terminal session rows, hit/miss outcomes, and DAG dependencies
remain per project. Tasks without `batchable` continue through the singleton
execution path.

### Template Variables

Task fields support template variables:

| Variable | Expands to |
|----------|------------|
| `{extensionRoot}` | Absolute path to the extension directory |
| `{projectRoot}` | Absolute path to the project directory |
| `{workspaceRoot}` | Absolute path to the workspace root |
| `{selectedProjects}` | Comma-separated selected project names for workspace-once and batched jobs |
| `{selectedProjectIDs}` | Comma-separated selected project IDs for workspace-once and batched jobs |
| `{selectedProjectPaths}` | Comma-separated selected project paths for workspace-once and batched jobs |
| `{selectedProjectRoots}` | Comma-separated selected project roots for workspace-once and batched jobs |

The [runtime primitive](07-lifecycles.md) declares two further tokens against
the same syntax: `{extensionRuntime}`, the resolved runtime executable a task
invokes instead of a language-specific wrapper; `{runtimeOutput}`, the
destination a `runtime.prepare` writes its build into; and
`{invocationArtifactRoot}`, the non-secret private artifact root delivered only
to the producer, consumers, and finalizer of an explicit `finalizes` relation.
A prepare may use **only** `{extensionRoot}` and `{runtimeOutput}`, because
preparation is workspace-independent.

### The Environment Catalog (`environment`)

A manifest classes every variable name its tools read in its top-level
`environment` member (contract 40). The CLI reads the catalog to key the
extension's cached tasks and to build their environment.

```json nocheck
"environment": {
  "variables": {
    "GOFLAGS": { "class": "setting" },
    "CARGO_BUILD_TARGET": { "class": "setting", "file": ".cargo/config.toml", "entry": "build.target" },
    "PKG_CONFIG_PATH": { "class": "machine" },
    "GOPROXY": { "class": "source", "evidence": "go.sum verifies every module zip and go.mod" },
    "GOCACHE": { "class": "location", "evidence": "the build cache is addressed by action ID" },
    "CARGO_REGISTRIES_*_TOKEN": { "class": "credential" }
  },
  "machineFiles": [
    { "path": "{home}/.m2/settings.xml", "exclude": [{ "kind": "xml", "match": ["settings/servers"] }] },
    { "path": "{env:CARGO_HOME}/config.toml", "default": "{home}/.cargo/config.toml" },
    { "path": "{ancestors}/.cargo/config.toml" }
  ],
  "fixed": { "GOENV": "off", "GRADLE_USER_HOME": "{workspaceRoot}/.putnami/gradle" },
  "pathTools": ["cc", "pkg-config"],
  "credentialLocations": { "NETRC": "/dev/null" },
  "sources": { "go": { "lockfiles": ["go.sum"], "verifies": "bytes" } }
}
```

| Class | Reaches a cached task | In its key |
|-------|----------------------|------------|
| `setting` | From the configuration only: `options["<extension>"].environment`, or the native `file` | The configured value, for each task with a `setting` port; a native file is a file input |
| `machine` | Inherited | Its value, for every cached task of the extension |
| `source` | Inherited, for a task that declares the network effect | No: a lockfile verifies the bytes (`evidence`) |
| `location` | Inherited | No (`evidence`) |
| `credential` | Inherited, for a task that declares the network effect | Never |

- A name is exact or a pattern whose only metacharacter is `*`. An exact name
  classes a variable before any pattern does; of two patterns that match it,
  the one with more literal characters classes it, and two equally specific
  patterns that can match one name are refused.
- A `setting` without a native `file` may state a `default`: the value its
  tasks run with when the workspace configures none. The key folds it, the
  task receives it, and an inherited value is compared with it.
- An inherited `setting` stops the run only for a task that reads it: a task
  with its `setting` port, or, for a setting in a native `file`, every cached
  task of the extension. A value equal to the one the task runs with passes.
- `machineFiles` are the files outside the workspace the tools read that no
  `fixed` value neutralizes. A path is absolute or starts with `{home}`,
  `{xdgConfig}`, `{env:NAME}` (with `default` when NAME is unset or empty) or
  `{ancestors}/` (each directory above the workspace root); a `*` in a segment
  matches every file of that name. Their content, without the parts `exclude`
  names (xml element paths, json or toml key paths, properties or ini key
  globs), is in the key of every cached task of the extension, so no
  credential they hold enters a key. A properties exclusion's `keep` key
  globs keep a key a match glob names when the keep glob has more literal
  characters, as `BUNDLE_MIRROR__*` keeps Bundler's mirrors in the digest
  while `BUNDLE_*__*` drops its host credentials.
- `fixed` values are set on every cached task of the extension, and may name
  `{workspaceRoot}` or `{projectRoot}`. A fixed name is not cataloged.
- `pathTools` are the programs the tools find on PATH outside a locked
  toolchain; the key folds the real path each one resolves to.
- `credentialLocations` are set on a cached task that does not declare the
  network effect, and may name `{workspaceRoot}` or `{projectRoot}`, such as
  an empty directory for a tool that reads its credentials from one.
- `sources` name, per ecosystem, the lockfiles that pin its packages and
  whether they verify the bytes (`bytes`) or the versions only (`none`).

A `setting` port names a setting the catalog declares without a native
file. A `registries` port names its `ecosystem`. An `env` port may not name a
setting, source, location or credential.

The CLI closes the environment of every cached task, of the dependency fetch
and install, and of a task that produces an invocation-scoped output another
task binds, whatever its extension declares. Such a task receives, of what the
CLI inherits, only:

- the machine base: the user, the home, the temporary and runtime directories,
  the terminal, `PATH`, the proxies and trust stores and the `PUTNAMI_*`
  names; a tool's own variables, such as a container engine's address, reach
  it only when its catalog classes them;
- the catalog's `machine` and `location` names, and its `source` and
  `credential` names when the task declares the network effect;
- the names its `env` ports read and the names the project declares in
  `envInputs` or `capabilities`.

Then the CLI sets the settings the task reads, the `fixed` values, the empty
credential locations of a task without the network effect, `TZ=UTC` and
`LANG=C.UTF-8`. An inherited setting whose value differs from the configured
one fails the run, naming the line to write instead. A closed task of an
extension with a catalog receives the project's registry entries only when a
`registries` port reads them or it declares the network effect, and no flag
with a `ciDefault` its key does not read. Serve, run, publish and hooks keep
the inherited environment: no task binds what they produce.

A task of an extension without a catalog is closed alike: it receives the
machine base, the names its `env` ports read, the project's `envInputs` and
`capabilities`, the empty credential locations without the network effect,
`TZ=UTC` and `LANG=C.UTF-8`, and no other variable. It still receives the
project's registry entries and its flags with a `ciDefault`, and its key folds
their values. An extension whose tools read a variable declares it in its
catalog, or its tasks do not receive it. An extension whose closed tasks run
a container engine classes the engine's address, context and certificate
variables `machine`, and its client configuration directory `credential`, or
sets it in `credentialLocations` to `{workspaceRoot}/.putnami/no-credentials`
for a task without the network effect.
`putnami doctor --environment` lists what each catalog makes of the inherited
environment of a project.

### Input Ports

Tasks declare their inputs explicitly via `inputs`. Each input has a source:

| Source | Description |
|--------|-------------|
| `project` | Files from the project directory (use `files` for globs) |
| `workspace` | Shared files from the workspace root, such as lockfiles and root compiler config |
| `task` | Output from another task in the pipeline |
| `params` | Command parameters |
| `env` | A value the caller supplies, or a machine variable of the catalog, read from the environment the task receives |
| `runtime` | Runtime context the CLI resolves by the port's name (see below) |
| `setting` | The value the workspace configures for a cataloged setting, in `options["<extension>"].environment` (contract 40) |
| `registries` | The project's effective `registries.<ecosystem>` entry, named by `ecosystem` (contract 40) |

A `runtime` port's name selects the value the CLI folds into the task's cache
key. The CLI resolves these names; any other name contributes nothing:

| Name | Value |
|------|-------|
| `hostPlatform` | The host's operating system and architecture |
| `extensionVersion` | The version of the extension that runs the task |
| `releaseBaseline` | The project's release baseline, read from git, which the job context carries in `tree.releaseBaseline`: the repository state (no work tree, no commit, a shallow clone, or no tag of the project's version line), the line's tag pattern, the last line tag HEAD reaches, the object that tag holds at the project directory, and whether a commit since that tag that touches the project declares a breaking change. It names no commit HEAD reaches, so a branch and its squash merge share the key when the squash message declares the same break; a squash title that adds or drops the breaking marker moves it. Declaring it requires `cliContract` 7. |
| `trackedFiles` | The paths the Git index tracks at or below the task's directory (its project's, or the workspace for a workspace task), read once per run. The job context carries the same list in `tree.trackedFiles`. |
| `ignoredDirectories` | The directories Git ignores entirely at or below the task's directory, read once per run. The job context carries the same list in `tree.ignoredDirectories`. |
| `repository` | The repository state: `unmanaged`, `no-commit`, `shallow` or `complete`. The job context carries it in `tree.repository`. |
| `releaseBaselineFiles` | Beside `releaseBaseline`, the files the line's last tag holds at the project directory, extracted once per tag commit; the job context names their directory in `tree.releaseBaseline.directory`. It adds nothing to the key, which already holds the tag's object at the project. |

A `task` input is the typed producer/consumer edge, and `optional` is what
makes it a requirement or a courtesy:

```json
"inputs": {
  "schema": { "from": "task" },
  "coverage": { "from": "task", "optional": true }
}
```

A `task` port that is **not** `optional` must be bound by the consuming
pipeline step (`with`) to a producing step that survives into the plan.
When it is not, planning fails naming both identities — the consumer job,
its extension and task, the port, and the producer that is missing — rather
than letting the task discover at runtime that the file it needs was never
written. An `optional` port means the consuming task handles absence itself.

`optional` has no meaning on the other sources; a missing `project` file is
simply an input that contributes nothing to the cache key.

A `task` port folds its producer's cache key into the consumer's key. With
`"fold": "artifact"` it folds instead the digest of the producer output its
step binds, so a producer edit that writes the same bytes keeps the
consumer's key:

```json
"inputs": {
  "emitManifest": { "from": "task", "fold": "artifact" },
  "dependencyOutDir": { "from": "task", "fold": "artifact", "optional": true }
}
```

The step binds such a port with `fromStep` and `output`, and the output port
names one declared output of the producer task (see Artifact Inputs in
[Pipelines](03-pipelines.md)). `fold` is valid only on a `task` port
(`invalid-value`), and `artifact` is its only value (`invalid-enum`).
Declaring it requires `cliContract` 32.

A `project` or `closure` port's patterns stop at the root of every workspace
project nested in the project they read: `**/*.go` in a Go module does not
read the generated client module nested in it, and an edit there re-keys
none of the enclosing project's tasks. A pattern whose literal prefix names a
nested root, such as `clients/ts/src/**`, reads below it. A port that reads
below every nested root it meets declares `"nestedProjects": true`:

```json
"inputs": {
  "decisions": { "from": "project", "files": ["decisions:project"], "nestedProjects": true }
}
```

Without it, an input selector that answers a file below a nested root fails
the task before it runs, naming the file. `nestedProjects` is valid only on a
`project` or `closure` port (`invalid-value`). Contract 38 names it and raises
no floor: a reader below 38 stops at no nested root, the wider key.

### Output Ports

Tasks declare their outputs via `outputs`:

| Kind | Description |
|------|-------------|
| `file` | Single output file |
| `directory` | Output directory |
| *(omit)* | JSON data output |
