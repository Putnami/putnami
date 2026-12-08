# Core workspace experience

This is the shortest complete path from an unfamiliar Putnami workspace to a
verified change. It uses public CLI surfaces only.

## Discover, understand, plan, run, diagnose

1. Discover the root and project graph with `putnami workspace describe`,
   `putnami projects list`, and `putnami projects describe <project>`.
2. Understand product intent with `putnami context map`. If the workspace
   declares the `@putnami/sdd` extension, add `putnami features inspect
   <feature>`, `putnami specs list`, and `putnami specs inspect <feature>`;
   those four command groups are not part of the CLI
   ([ADR sdd-as-a-standalone-extension](adr/sdd-as-a-standalone-extension.md)). Feature maturity
   describes evidence; package support describes the compatibility promise.
   They are independent.
3. Select projects by exact project, scope, target expression, current
   directory, or `--impacted`. Add `--plan` to any job invocation to inspect the
   selected dependency DAG without executing it.
4. While iterating, select the projects you changed with
   `--projects <a>,<b>`: it keeps the upstream steps they need and skips every
   project that depends on them. Before declaring work complete, verify once
   with `putnami lint,test,build --impacted --enforce-coverage`. A
   `putnami.ci.json` replaces that gate with its blocking commands, in the
   document's order. Without a usable one, the gate is the blocking commands of
   the CI protocol's default document (`lint,test,build`) that a loaded
   extension declares, in that order: a Bazel workspace gets `test,build`. No
   other verb joins it, and a workspace whose extensions declare none of them
   keeps all three. The gate adds `--enforce-coverage` only when a gate task
   a loaded extension declares accepts it, or when no loaded extension
   declares a gate task: a Bazel workspace gets `test,build --impacted`, a
   Pants workspace `lint,test,build --impacted`. The `Next:` hint `init`
   prints names the same gate tasks. In a repository that provides
   `./putnamiw`, use that pinned wrapper for build, test, lint, dependency, and
   generation workflows.
5. Diagnose with `putnami doctor`, structured `--output=jsonl`,
   `putnami sessions inspect`, and `putnami report`. Machine consumers should
   parse protocol output, not terminal prose.

Python integration is experimental, explicit opt-in, non-default, and does not
claim Go or TypeScript parity. `@putnami/sdd` — which provides `features`,
`specs`, `architecture`, `contracts`, and the `validate` /
`validate-workspace` jobs — is experimental on the same terms. The architecture
files it validates are preview: a version 1 manifest, baseline or waivers file
stays valid, while finding IDs and detector coverage may still change.
The current license remains FSL-1.1-MIT.

## Public command ownership

The catalog is the source of truth for syntax and flags; run
`putnami help --markdown` for generated reference. This map groups every public
path by its user outcome and durable specification. A command can delegate to a
specialized subsystem while still belonging to the CLI outcome that exposes it.

| Outcome | Public commands | Feature and spec | Protection |
| --- | --- | --- | --- |
| Workspace and project discovery/selection | `workspace`, `workspace init`, `workspace describe`; `init`; `projects`, `projects list`, `projects create`, `projects describe`, `projects owner`, `projects deps`, `projects why`, `projects sync`, `projects tag`; `scopes`, `scopes list`; `config`, `config show`, `config set` | `cli/workspace-discovery-selection` / `specs/workspace-discovery-selection.json`; project creation also follows `tooling/project-scaffolding` | workspace-root, identity, target/filter/include, graph, impact, project command, and scaffold integration suites |
| Generated context and the workspace map | `context`, `context generate`, `context map`, `context pack` | `cli/context-discovery` / `specs/context-discovery.json` | generated-context, workspace-map, and public-content suites |
| Job selection, planning, and execution | workspace job verbs `build`, `test`, `lint`, `serve`, `run`, `format`, `package`, `publish`, `deploy`, `generate`, `validate`; `install`, `upgrade`, `pin`; `cli`, `cli list`, `cli use`; `extensions`, `extensions install`, `extensions list`, `extensions update`, `extensions remove`, `extensions prepare`, `extensions validate`; `templates`, `templates install`, `templates list`, `templates update`, `templates remove`, `templates validate`, `templates test`, `templates package`; `deps`, `deps add`, `deps remove`, `deps rm`, `deps prune`, `deps install`; `cache`, `cache clean`, `cache gc`, `cache verify`; `migrate`, `migrate vnext` | `cli/job-planning-execution` / `specs/job-planning-execution.json`; `deploy --env` follows `cli/deploy-environments` / `specs/deploy-environments.json`; `serve --serve-env` follows `cli/supervised-serve-run` / `specs/supervised-serve-run.json`; `publish` channels, protected channels and visibility follow `cli/channels` / `specs/channels.json`; template/project materialization also follows `tooling/project-scaffolding`; agent artifact phases follow `cli/agent-workflow-lifecycle`; `extensions prepare` follows `cli/credential-custody` / `specs/credential-custody.json`; cold graph readiness, concurrent restoration and compact install progress follow `cli/workspace-initialization` / `specs/workspace-initialization.json` | catalog/help goldens, selection/plan, engine adapters, scheduler, cache, lifecycle, extension/template, migration, version, and machine-result suites |
| CI admission | `impact-plan` | `cli/impact-plan` / `specs/impact-plan.json`; the gate the generated guidance derives from `putnami.ci.json` follows `cli/ci-document` / `specs/ci-document.json`; selection also follows `cli/job-planning-execution` and `cli/workspace-discovery-selection` | immutable impact-plan, guidance-gate derivation, and impacted-selection suites |
| Diagnostics and results | `doctor`; `sessions`, `sessions list`, `sessions inspect`, `sessions export`, `sessions summary`, `sessions replay`; `tree`, `tree fingerprint`; `report`; `telemetry`, `telemetry on`, `telemetry off`, `telemetry status`, `telemetry show`; `machine`, `machine status`, `machine stop`, `machine on`, `machine off` | `cli/diagnostics-results` / `specs/diagnostics-results.json`; `cli/native-session-reporting` / `specs/native-session-reporting.json` | doctor fail-closed gate, redaction, result reduction/rendering, session persistence/export/summary/retention, bounded native reporter replay, telemetry consent, and exit-code suites |
| Canonical guidance | `completion`, `completion bash`, `completion zsh`, `completion fish`; `help` | `cli/canonical-workspace-guidance` / `specs/canonical-workspace-guidance.json` | top-level/command/Markdown/man/structured help goldens, completion parity, generated-context, public-content, and documentation-link gates |

The internal `@putnami/cli-model` module owns the pure workspace, extension,
planning, and result data used by these outcomes. It is unpublished, absent from
the support catalog, depends only on `go.putnami.dev/protocol/*`, and is not a
public API. Filesystem, process, network, and terminal behavior remains in
`@putnami/cli`.

## Agent access through the CLI

Putnami serves no protocol server. An agent reaches the workspace through the
same commands a person runs. Each command below is read-only unless noted.

| Need | Command |
| --- | --- |
| Workspace orientation | `putnami context map`, `putnami context pack` |
| Projects and their facts | `putnami projects list`, `putnami projects describe <project>` |
| Who owns a path | `putnami projects owner <path>` |
| Dependency edges | `putnami projects deps <project> [--dependents] [--transitive]` |
| Whether a change reaches a project | `putnami projects why <from> <to>` |
| What a change would run, and what the cache serves | `putnami <verb> --impacted --dry-run` |
| Collaboration providers | `putnami <contract> <operation>` |
| Run a job (mutating) | `putnami <verb>` |

Add `--output=jsonl` to a query for structured output. Start with
`context map` for broad orientation, then use the narrow project or impact
query. Use grep for literal symbols and strings.

## Maturity and support

`@putnami/cli` is stable under the repository's pre-1.0 migration policy:
breaking changes may ship in a minor release but require a changelog entry and
migration path. Support status and feature maturity are separate. The five core
workspace features in this chapter are
`modeled`; they must not become `coded` until an existing build/test producer
emits exact Feature Evidence. Evidence is never hand-authored.
