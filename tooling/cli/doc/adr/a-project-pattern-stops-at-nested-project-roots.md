# A project pattern stops at the roots of nested projects

## Context

A project may hold another project: a generated client nested in the
workload that serves it, a Go module nested in a framework module, a
conformance proof nested in its protocol, a Gradle or Maven subproject under
its aggregator. An enclosing project's `from: project` input patterns, such
as `**/*.go`, walked below the roots of those projects, so the files of a
nested project entered the enclosing project's task keys. Since impact selection went task-level,
`--impacted` selects the enclosing tasks whose inputs read a changed path, so
an edit inside a nested project ran every task of the enclosing project and
everything they reach. With `test,validate --impacted` in this workspace
(tasks/projects):

| Edit | Project-level selection | Task-level selection |
|---|---|---|
| `go/framework/migration/migratecli/cli.go` | 85/48 | 390/99, the same as an edit of `go/framework/migration` itself |
| `protocols/capabilities/proof/doc.go` | 80/42 | 1035/158 |

The selection was right for the keys as they were: the over-keying was the
cause. The Go case left open (class B2 of
[an unchanged run of a go.work workspace](an-unchanged-run-of-a-go-work-workspace-executes-no-task.md))
is the same behavior: a workload's lints, compile, generate and tidy check
read the generated client module nested in it.

The owner settled the default on 2026-12-12: a `from: project` pattern stops
at the root of every nested project; a task that really reads below one
declares it; a check fails a task that reads there undeclared; the one-time
re-key of every enclosing project's tasks is accepted.

## Decision

**A project or closure pattern stops at every nested root it does not
name.** `cachekey.KeyFilePatterns` appends one exclusion `!<root>/**` for
each outermost project nested in the job's project, unless a pattern of the
task names that root or the task declares `nestedProjects`. The key, the
source-rewrite detector, `cache verify` and the portable inputs read that one
function, so they agree. A `closure` port stops at each member's own nested
roots; a nested project that is a member contributes its own digest.

```mermaid
flowchart TD
  svc["svc/ (enclosing project)"] --> p["**/*.go + !client/**"]
  client["svc/client/ (nested project)"] -.->|stopped| p
  client --> own["client's own tasks key it"]
  decl["a port with nestedProjects: true"] --> reads["reads below svc/client/"]
```

- *Naming a root declares it.* A pattern whose literal prefix, the segments
  before its first glob, lies at or below a nested root reads below it:
  `clients/ts/src/**` in a project's `options.test.filePatterns` keys the
  nested client. The stops apply to the whole pattern set, so a set that
  names a root reads below it through each of its patterns: the wider key.
- *A port declares a read it cannot spell.* `"nestedProjects": true` on a
  `project` or `closure` port lets every pattern and input selector of the
  task read below nested roots. `project-decisions-validate` declares it: a
  decision's check may glob into a nested project, and its `decisions:project`
  selector lists what the glob matches.
- *The workspace is no project.* A workspace-once job runs under a synthetic
  project rooted at `.`, which stands for the workspace: no project is nested
  in it, so its `git:**` inputs read the whole workspace as before. A real
  project at the workspace root encloses every other project.
- *The walk does not enter a stopped root.* The `**` walk skips a directory
  an exclusion removes whole, so the selection's witness does not list it,
  and the write-reach scan reports that a write there reaches no selected
  file: a `client-generate` that writes the nested client no longer orders
  or re-keys the enclosing lints (B2).
- *A selector's query stops too.* An input selector's query carries the
  other patterns of its input, and its answer's basis lists what the
  extension read. The key and the task index both send those patterns with
  the same stops, unless the task declares `nestedProjects`, so the answer
  and its basis stop where the key stops. The Go extension's `go-embed`
  basis also leaves out each nested module its scan does not enter: its
  content set read `**/*.go` of the whole project, which credited every
  enclosing Go task for a nested edit.
- *`--impacted` follows the key.* The task index credits a path below a
  nested root to an enclosing task only when the task declares
  `nestedProjects` or a pattern of the task or of a project option layer
  names that root. A layer that names it counts for every task of the
  project, the wider answer.

**The check fails a task whose selector reads there undeclared.** A pattern
cannot read below a stopped root, by construction. What a pattern cannot
spell, an input selector's answer lists: the extension states there exactly
which files the task reads. When an answer for a task that does not declare
`nestedProjects` lists a file below a nested root the key stops at, one no
pattern of the task or of the project names, the key fails with an
input selector error naming the file, the root and the declaration, and the
task fails before it runs, as any failed selector does. The check runs on
every keyed run of every task, in CI and locally, with or without the
machine process. The decision
[project-patterns-stop-at-nested-project-roots](../../../../decisions/project-patterns-stop-at-nested-project-roots.json)
records the default, held by the `false` default of `nestedProjects` in the
manifest schema.

**The Go extension stops where the key stops (class B2).** The code
generator and the config extraction walked into a nested module; they now
skip a directory that holds its own `go.mod`, as the go command, the
golangci and staticcheck runs, `go mod tidy` and the API surface already do:
its packages are another module's. The generate key no longer reads the
nested client, compile folds that key, and the lints and tidy check stop at
the nested root through their `sources` and `closure` patterns.

**Contract 38 raises no floor.** `NestedProjectInputsContract` names the
stop and the `nestedProjects` member. A reader below it decodes a manifest
without the member and stops at no nested root: it keys every file the newer
reader keys, and more, so a manifest that declares the member keeps the
stamp its other vocabulary requires, as `extensionPins` does at 35.

**Declared in this workspace.**

- `project-decisions-validate` declares `nestedProjects` on its decisions
  input. It refuses a decision whose glob reaches a file of a nested
  project, naming the registry the decision belongs in; to refuse it, it
  reads it, and its selector lists it.
- The stack extensions (Dart, .NET, Java, PHP, Ruby, Rust, Swift, and the
  Bazel, moon, Nx, Pants, Rush and Turbo integrations) declare it on every
  port that names a stack selector. `Stack.answer` reads the profile's
  patterns, not the query's stops, and does not skip a component nested in
  the asked one, while some of their tools do read there (an MSBuild glob, a
  linter run on the directory). Declaring it keeps their keys and selection
  as they were; `stackstest.CheckManifest` holds it. Stopping a stack at its
  nested components is a per-stack change, left to its own issue.
- Nothing else: the Go tools stop at a nested `go.mod`, the TypeScript lint
  and type-check at a nested `putnami.json` (`internal/lint/targets.go`), and
  the Gradle and Maven aggregators of `java/samples` run no step of their
  own. `typescript/samples/10-service-to-service` names `clients/ts/src/**`
  in its test layer, a declared read by naming.

## Measured

`putnami test,validate --baseline HEAD --dry-run` after a one-line edit, in
this workspace, on the same machine, at main before this change and on this
change (tasks/projects planned):

| Edit | main | This change |
|---|---|---|
| `go/framework/migration/migratecli/cli.go` | 655/99 | 185/48 |
| `protocols/capabilities/proof/doc.go` | 1569/158 | 166/42 |

What the enclosing project still plans for a nested edit is `lint~docs`,
whose `git:**` workspace input reads every document of the repository for
its link check, and what a dependency edge reaches: `go/framework/migration`
does not depend on `migratecli`, so its own test, build and validate tasks
are no longer planned.

## What the check does not see

A program's own reads are not traced: a tool that sweeps the project
directory reads below nested roots whatever its inputs say, and its verdict
can then be served for nested bytes it did not key. That is the extension's
key contract, as for every other file a task reads: the extension stops its
tool at the nested root, as the Go and TypeScript extensions do, or declares
the read, as the stack extensions do. A
nested project's own tasks still run on an edit of its files, so a gate that
judges the nested project with the same tool still runs.

## Rejected

- **Exclusions only for Go modules.** A Go-only selector of the module's own
  sources was measured on the go.work workspace and withdrawn: the closure input and
  generate's key still read the nested module. A nested project of any
  language over-keys the same way; one rule in the CLI covers every stack.
- **Dropping a selector's files below an undeclared root.** The extension
  states that the task reads them; keying less than that would serve a
  verdict for bytes it never keyed.
- **Treating the workspace-once project as enclosing every project.** Its
  `git:**` inputs (`clientgen-workspace-check`, `docs-links-validate`,
  `codeowners-sync`, `feature-coverage-validate`) would then key nothing but
  root files and replay verdicts on a changed repository.
- **Tracing a task's file reads to find an undeclared one.** It costs a
  sandbox per task on every run and every platform, for what the selector
  answer already states for the tasks that read by listing.

## What would reopen it

A task whose program reads below a nested root that neither a pattern nor a
selector of its own names, found by a served verdict that a run would not
give: its extension then stops the tool at nested roots or declares
`nestedProjects`.
