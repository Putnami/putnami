# ADR 0005 — `putnami serve` starts the whole system

- **Status**: accepted
- **Date**: 2026-11-30
- **Scope**: `@putnami/dev` (`tooling/dev`): its manifest, `internal/compose`,
  which becomes the supervisor of `putnami serve`, `internal/qualify`, a new
  proxy package; `@putnami/cli` (`tooling/cli`):
  how it dispatches the `serve` verb and what it hands the supervisor; the
  extension protocol (`protocols/extension`): a verb member at the next free
  CLI contract; the job protocol (`protocols/job`): the selection the
  supervisor receives; the documentation under `sites/putnami.dev/doc/`
- **Amended by**: [ADR 0006](0006-a-page-open-on-a-watched-member-reloads-after-a-restart.md):
  §7, a watched member's address also adds a reload script to a browser's
  navigations
- **Amends**: [ADR 0003](0003-the-dev-executable-serves-compose-and-qualify.md)
  §1, whose `compose` command group is removed;
  [ADR 0080](../../../cli/doc/adr/0080-compose-requests-each-member-as-a-serve-run.md)
  of `@putnami/cli`, whose members started one after another (§5);
  [ADR 0067](../../../cli/doc/adr/0067-putnami-dev-declares-the-development-verbs.md)
  §1 of `@putnami/cli` and the verbs reference
  (`protocols/extension/doc/06-verbs.md`), where a vocabulary runs nothing: a
  verb may now name the command that runs it (§9); the non-goal "Inferring
  what a workload runs with from its dependency graph" of
  `specs/workload-qualification.json`, narrowed by §4
- **Decisions**: `serve-starts-the-whole-system` and
  `the-local-proxy-runs-in-serve`, in this project's `decisions/`

## Context

Two commands start workloads on a developer machine, and neither starts the
system:

- `putnami serve` runs the serve step of each selected project through the
  engine. Each step binds its own default port: 8080 for Go, 3000 for
  TypeScript, or the project's `options.serve.port`. With no selection it
  serves the impacted projects. With `--all`, in this repository, it plans the
  serve steps of 19 projects at once (and the client generation of 15 more),
  on colliding ports, and starts no database.
- `putnami compose <project>` serves one workload and the transitive closure
  of its `runsWith`, each member behind its own proxy on an ephemeral
  `127.0.0.1` port, with a database per composition, the members' addresses
  in `CONFIG_DATA`, and a lease the next run reaps. Its members are only what
  `runsWith` names: one sample of this repository declares it, and a
  consumer workspace of 38 workloads declares it nowhere, so it starts its
  local journey with a script of eight `putnami serve` calls and a port table
  kept by hand, where four workloads declare the same port. Every URL changes
  at each run, the target's proxy takes 3000 so two compositions collide,
  members start one after another, and no service has a name. On the Go and
  TypeScript service-to-service sample, warm cache, without a database, it
  takes 7.9 s from the command to both services ready, of which about 6.5 s
  pass before any service starts.

The README and the documentation should name one command that starts the
whole system. The owner settled the shape on 2026-11-30, and asked that it
scale with the number of projects: no central list to edit when a project
joins, and no file that every change touches.

## Decision

### 1. Adding a project touches only that project's files

Nothing about the local system is registered centrally. A project joins a
named system through its own tags (§3), its upstream is inferred from the
contracts it already commits (§4), and its port and its names are derived
from its id and its path (§7), so no project ever declares one and no two
projects can claim the same. The only shared state is per machine and per
worktree, outside Git (§7).

### 2. One command: `putnami serve`

`putnami serve` starts the system. `putnami compose` is removed, with no
alias: its command group, its flags, its documentation and its specification
go, and the CLI's removed-command message names `putnami serve <project>`.
Its package becomes the supervisor of `putnami serve`, and
`putnami qualify --target local` keeps composing through it.

### 3. What it starts

| Invocation | Members |
| --- | --- |
| `putnami serve`, or `putnami serve --all` | Every serveable project of the workspace |
| `putnami serve --tag <tag>` | The serveable projects that carry the tag, and their upstream |
| `putnami serve <project>`, or `--projects <selector>` | The selected serveable projects, and their upstream |

A named system is a tag. Each project that is an entry point of the system
carries it in its own `putnami.json` (`"tags": ["journey"]`, or
`putnami projects tag`), and the upstream inference of §4 brings the
providers, so most systems tag only their entry points. The `--projects`
selector keeps its grammar, paths, wildcards, aliases, names and workspace
groups, but a group is a list kept in the workspace file, so tags are the way
to name a system.

Three sets travel from the CLI to the supervisor in the job context (§9):

- **Serveable**: the projects for which the CLI plans a serve step when the
  project is named directly, so neither a `library` nor an `image` project,
  nor one whose `serve` job its own `putnami.json` or the workspace disables.
  The workspace's default tag exclusions do not apply to it: a sample tagged
  `e2e` is serveable, and reachable as upstream.
- **Selected**: what the invocation selects, from the whole workspace
  whatever the current directory. With no selector, the projects
  `putnami serve --all` plans a serve step for with the same `--tag`,
  `--exclude-tag` and `--exclude`: as the CLI's filter does today, the
  default tag exclusions apply only when no `--tag` is given, so
  `--tag journey` selects a sample that also carries `e2e`. With `--projects`
  or a positional, what the selector resolves to, filtered by the same flags.
- **Excluded**: the projects `--exclude` names.

The members are the selected serveable projects and the closure of their
upstream within the serveable set, minus the excluded projects. The
supervisor skips the selected projects that are not serveable, such as a
generated client that a wildcard selects, and lists them in its start
document. The CLI refuses a selection that matches no project before the
supervisor starts, in the engine's words, so `serve.nothing_to_serve` covers
only a selection that matches projects of which none is serveable, which the
supervisor refuses before anything starts. An excluded upstream project gets its
address from the allocation of §7 like a member, and keeps it in its
dependants' configuration even while the port is busy, since the developer
is expected to run it there. The supervisor neither starts it nor opens its
listener, and the index names that port, so one service can run in a
debugger while the others are served. Starting the excluded project with the
system's configuration, its upstream addresses and its kept databases, is
left to a later change; until then the developer configures it. `--impacted` is refused: a running system is not a diff. The
global `--profile` flag keeps its meaning, the deployment profile.

### 4. Upstream

A member's upstream is the transitive closure of:

- the projects its `runsWith` names, resolved as today;
- the provider of each generated client among the member's direct
  dependencies: the job context's `dependencies` without its
  `moduleGraphDependencies`, so Go and TypeScript members agree. A dependency
  whose `putnami.json` declares `generatedFrom.service` is a client, and its
  provider is the project the core already binds it to: the one project whose
  committed contract declares that service id (`x-putnami-client.service.id`
  in `schema/openapi.json`), as `tooling/cli/internal/workspace/contract_edges.go`
  resolves it. The job context carries each client's bound provider (§9), so
  the supervisor reads no contract and applies no rule of its own.

The closure goes through members only. A library a member imports is not
upstream, and neither are the clients that library depends on. A client the
core leaves unbound, because no project or several declare its service,
adds nothing, and the member's status notes it, since the service may be
external.

`putnami qualify <project> --target local` composes the same members as
`putnami serve <project>`, so a workload that calls a provider through its
client now qualifies with that provider running.

### 5. Start order, watch, flags and failures

1. The supervisor reaps orphans, provisions the databases and opens every
   member address (§7) first, so each member's `CONFIG_DATA` is complete
   before any member starts.
2. Members start in waves: a member starts once every member upstream of it
   is ready or has failed. Members that form a cycle start in the same wave,
   so `runsWith` cycles are no longer refused. A wave prepares at most as
   many members at once as the machine has CPUs.
3. The selected members watch: every member in the all mode, and the tagged
   or selected projects otherwise. Members the closure adds run
   production-mode without watch, as compose's dependencies did. `--no-watch`
   turns watch off for every member.
4. The per-project flags of the serve verb, such as `--inspect`, `--race`,
   `--args` and `--entrypoint`, reach the member runs of the selected
   projects. `--port` with one selected project sets that member's port for
   the run. `--ready-timeout` bounds each member's ready event, 60 s by
   default.
5. `putnami serve` keeps the system running when a member fails, before or
   after it was ready: the member is reported with its code, phase and last
   lines, and its address answers `503` with the readiness envelope. A
   watched member keeps its serve run, so the next change to its files
   rebuilds and restarts it, and it is ready again on its next ready event. An
   unwatched member that fails stays down until the next `putnami serve`. The
   run exits `1` when it stops if a member was down at that moment.
   `qualify` stops at the first member that fails, as compose did.

Each member stays an ordinary serve run of the CLI, as ADR 0080 settles.

### 6. Databases

`putnami serve` keeps each member's databases for the worktree. A database is
named `serve_<worktree>_<slug>_<datasource>_<hash>`, where `<worktree>` is the
first eight hexadecimal digits of the SHA-256 of the worktree's root, `<slug>`
is compose's slug of the project id, and `<hash>` is the first eight
hexadecimal digits of the SHA-256 of the project id and the datasource name,
so two project ids that share a slug do not share a database. A name longer
than 63 bytes is cut before `_<hash>`, on a UTF-8 boundary. A restart finds
its data again as long as the provider's server lives: the Docker server of
the test environments is removed with its data by `--infra-down` and by a
change of its image. The worktree's record (§7) names its kept databases, and
reaping an orphaned run never drops them. `--reset-databases` drops and
recreates the selected members' databases before they start. With
`PUTNAMI_TEST_PG_URL`, members share the provided database as today, nothing
is created or dropped, and `--reset-databases` is refused. `qualify` keeps a
database per run and drops it at the end, as compose did. Workloads still
apply their own migrations at boot.

### 7. Addresses: derived ports, derived names, one front proxy per worktree

- **A stable address per member.** Each member is reached at
  `http://127.0.0.1:<member port>`, a listener that forwards to the port the
  member's serve step bound (`PORT=0`, as today) and answers `503` with the
  readiness envelope while none is bound. Dependants receive these addresses
  in `CONFIG_DATA`, so traffic between services never needs a name to
  resolve.
- **Derived member ports.** No project declares a port for `putnami serve`,
  and the supervisor does not read `options.serve.port`. A member's preferred
  port is `20000 + (n mod 10000)`, where `n` is the first four bytes of the
  SHA-256 of its project id read as a big-endian unsigned integer. The
  allocation takes the first port, from the preferred one and wrapping around
  the range once, that no record holds (this worktree's included), that the
  same allocation has not just given, and that is free. A remembered port is
  kept while it is free; one found busy at start is replaced by the same
  search and recorded. A range with no port left fails the start
  (`serve.no_free_port`).
- **One record per worktree.** The Putnami home holds
  `serve/worktrees/<worktree>.json` for each worktree that served, with
  `version` 1: the worktree root, the front port, the member ports by project
  id and the kept databases. The worktree's serve run that holds
  `serve/worktrees/<worktree>.lock` (an exclusive lock the operating system
  releases when the process ends) is its primary run. The primary run takes
  the machine's allocation lock (`serve/allocate.lock`) around one step:
  read every record, choose the ports it needs, and write its own record,
  replaced atomically. In that step, a record whose worktree root no longer
  exists is marked stale, and its ports are free again. After the step, out
  of the allocation lock and within a bounded time, the run collects each
  stale record while it holds that worktree's lock, so a worktree recreated
  at the same path cannot run meanwhile: it drops the record's kept
  databases when the provider's server runs, then, under the allocation lock,
  deletes the record if it is still stale and its root still absent.
- **One front proxy per worktree, for people.** One listener on `127.0.0.1`
  routes by `Host`, and `http://localhost:<front port>/` answers an index of
  the members, their names, their addresses, their states and, for an
  excluded project, the command that starts it on its address. An unknown
  name answers `404` with that index. The front port is chosen by the same
  allocation, from 3000 up to 19999, at the worktree's first run, and
  remembered. Browsers and curl resolve `*.localhost` to loopback (RFC 6761,
  §6.3); Go, Bun and containers without a resolver rule do not promise it,
  which is why services use the stable addresses.
- **Two names per member, neither declared.** The full name derives from the
  project's workspace path, its segments in reverse order joined by `.`, each
  lowercased with every byte outside `[a-z0-9-]` replaced by `-`:
  `/go/samples/application` answers at
  `application.samples.go.localhost:<front port>`. Each segment is cut to 63
  bytes, and a member whose full name passes 253 bytes has none and is
  reached by its address. Paths are unique, so full names nearly always are;
  when the rule (letter case, replaced bytes, cut segments) gives two members
  of one run the same full name, neither gets it and the index says why. The short name is the last segment alone,
  `application.localhost:<front port>`, given only when no other serveable
  project of the workspace has the same last segment; the index lists the
  projects that share one. A project that takes a short name already in use
  removes it from both projects, and their full names keep working, so
  adding a project never fails anyone's start and never asks another project
  to change. No check and no option is needed.
- **A second run in a worktree.** A `putnami serve` that cannot take the
  worktree's lock is a secondary run: it takes ephemeral ports, except the
  one `--port` sets for a single selected project, no front proxy and a
  database per run that it drops at its end, writes no record, and says so,
  so two systems of one worktree still run side by side. `qualify` always
  runs that way, so it runs while a system is served.

The start document lists each member with its `address` (the stable one,
for programs), its `urls` (the front proxy's, for people), its state and its
readiness time, and the selected projects it skipped. Every `compose.*` code
becomes `serve.*`.

### 8. The proxy runs in `putnami serve`, not in the machine process

The records, the member listeners and the front proxy live in the serve
process. The machine process of
[ADR 0116](../../../cli/doc/adr/0116-one-machine-process-keeps-every-worktree-warm.md)
of `@putnami/cli` accelerates and never decides: it is off in CI, in hosted
runs and in nested runs, stops on its own, and a run never fails because of
it. A proxy there would still need its twin in serve for each of those cases.
One proxy per machine on a fixed port, with names that carry the worktree,
is a later evolution that needs its own decision once ADR 0116 is
accepted. The proxy package takes no dependency on the serve supervisor, so
another host can run it.

### 9. The CLI hands `putnami serve` to the supervisor

- **A verb may name its supervisor.** A verb of a vocabulary may declare
  `supervisor`, a command of the same extension that runs the verb's
  invocation, under the rule that already gives a verb one declarer. It needs
  the next free CLI contract (33 at the time of writing), which unit A
  records in an ADR of the extension protocol. `@putnami/dev`'s `serve` verb
  names `serve-up`, which declares the `serve` workload trait, as
  `compose-up` did.
- **The CLI launches it as an interactive command.** `putnami serve` alone,
  with its flags, runs `serve-up` the way the CLI runs an interactive
  subcommand of a group today: in the workspace root, uncached, with the job
  context, which also carries the serveable, selected and excluded
  projects of §3 and the provider each generated client is bound to (§4). The member run the supervisor starts,
  `putnami serve --projects <member> --port 0 --serve-env - --output=jsonl`,
  runs the verb through the engine as today: `--serve-env` marks it, and only
  a supervisor passes it. `serve` combined with other commands, such as
  `build,serve`, also runs through the engine as today. A workspace whose
  loaded vocabulary names no supervisor serves as before, and a CLI older
  than the contract refuses to load the manifest that claims it. The `run`
  verb is unchanged.

### 10. Time to ready, and the cost of many members

Each member is a serve run of the CLI that loads the workspace and prepares
its own pipeline (ADR 0080), and a nested run does not use the machine
process (ADR 0116, §12). The time to start a system is therefore about the
cost of one member's run, which grows with the workspace, times the members,
divided by the machine's CPUs. The time from the command to every member
ready is measured, warm cache, on the Go and TypeScript service-to-service
sample before and after this change, and on the all mode of this repository,
and published with unit D. When the all mode of this repository takes more
than 30 s to ready, warm, on a 4-CPU machine, the remedy is taken: the member
runs of a supervisor use the machine process worker of their worktree, which
amends ADR 0116 and changes neither the supervisor nor the member contract.

## Implementation

Each unit is its own pull request. A, B and C start together; the merge order
is in the last column:

| Unit | Content | Merges after |
| --- | --- | --- |
| A | §9: the verb member, its contract and protocol ADR, the interactive launch, the serveable, selected and excluded projects and the clients' bound providers in the job context; the telemetry vocabulary and the CLI reference | — |
| B | §2 to §6 on the current member proxies: `serve-up`, selection, upstream, waves, watch, flags, failures, kept database names; `compose` removed with its spec, its documents, the removed-command message and the `devworkload` end-to-end test; `qualify` on the same membership | A |
| C | The proxy package of §7 and §8: worktree records and locks, derived ports, member listeners, front proxy, full and short names, index | — |
| D | B on C: stable addresses in `CONFIG_DATA`, the kept databases in the records and their collection, the secondary run, the excluded project's address, the start document, the measurements of §10 | B and C |
| E | The documentation: getting started, the how-tos and the README name `putnami serve` only | D |

## Consequences

- `putnami compose` stops working. A script that calls it moves to
  `putnami serve <project>`. The extension is `preview`, whose commands may
  still change.
- `putnami serve` with no argument no longer serves the impacted projects: it
  serves the system.
- The README and the documentation name one command, and it starts the
  databases too.
- `options.serve.port` no longer places a member of a served system. It still
  applies when a language extension serves a project on its own.
- `qualify` starts the providers a workload reaches through its generated
  clients, which makes its proof more real and its runs longer.
- A workspace pins the CLI and `@putnami/dev` together: a CLI below the new
  contract refuses the new manifest. Hosted runs still refuse the serve
  workload.
- A consumer workspace can replace a start script by a tag on its entry
  points, and drop the local addresses and ports its configuration
  hard-codes; it adopts this with its next pin move.
- Previews can reuse the tags, the upstream closure and the derived names.

## Rejected alternatives

- **Keep `compose` beside `serve`.** Two commands for one need, and the one a
  developer types first starts the wrong thing.
- **Compose only behind a flag of `serve`.** The default would stay wrong.
- **A list of a system's projects in the workspace file**, as a group, a
  `--profile` or `options.serve.profiles`. Every project that joins edits the
  same file, and concurrent changes conflict on it. `--profile` is also the
  deployment profile already.
- **Ports declared by each project.** They form a table kept by hand across
  projects, which collides as soon as two projects pick the same number.
- **One registry file for the machine.** Every worktree would rewrite it, and
  nothing would clean up after a deleted worktree.
- **A front port in the workspace file.** Every worktree would read the same
  port, and the second one would have none.
- **Names for traffic between services.** It needs `*.localhost` to resolve
  in every runtime and container, which nothing guarantees.
- **One origin with a path per service** (`localhost:<port>/<name>/`). The
  proxy would rewrite paths the applications do not expect. A single-origin
  gateway is deferred until a workspace's console needs it.
- **Ephemeral member ports, as compose had.** An address that changes at each
  run cannot be bookmarked, written in a configuration or shared.
- **Start every member at once.** A member that calls its upstream at boot
  would read `503`. Waves keep compose's guarantee, cycles aside.
- **The proxy in the machine process now.** See §8.
- **One serve run for every member.** Still rejected, for ADR 0080's reasons.
