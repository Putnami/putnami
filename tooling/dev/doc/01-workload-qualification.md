# Workload qualification

`putnami lint,test,build,validate` proves a change statically. `putnami qualify`
proves that a running workload serves real requests, and says which build it
proved it on. It prints one verdict an agent, a reviewer or a CI check can read
without re-running anything.

`@putnami/dev` supervises `putnami serve` and serves `putnami qualify`. The
serve verb it declares names `serve-up` as its supervisor, so `putnami serve`
typed alone, with its flags, runs `serve-up` once; `qualify` is a command group
whose only subcommand, `qualify run`, runs when the first word after the group
names none of its subcommands, such as a project. Every language extension
depends on `@putnami/dev`, so a workspace that declares one has both commands.
`putnami compose` is removed: `putnami serve <project>` replaces it.

The wire documents live in [`protocols/qualify`](../../../protocols/qualify/README.md);
[ADR 0039](../../cli/doc/adr/0039-derived-smoke-contracts-and-fail-closed-verdicts.md) records
why the smoke is derived and the verdict fails closed,
[ADR 0080](../../cli/doc/adr/0080-compose-requests-each-member-as-a-serve-run.md) why each
member is an ordinary serve run,
[ADR 0005](adr/0005-putnami-serve-starts-the-whole-system.md) why `putnami serve`
starts the whole system, and
[ADR 0079](../../cli/doc/adr/0079-compose-and-qualify-move-to-putnami-dev.md) and
[ADR 0003](adr/0003-the-dev-executable-serves-compose-and-qualify.md) why the
commands run in the `@putnami/dev` executable.

## `putnami serve`

```bash
putnami serve [<project> | --projects <selector> | --tag <tag> | --all] [--exclude <projects>]
              [--port <n>] [--no-watch] [--ready-timeout <duration>] [--reset-databases]
              [<serve flags>] [--profile <profile>] [--output <format>]
```

`putnami serve` starts the system and keeps it running until it receives
`SIGINT` or `SIGTERM`. `serve` combined with other commands, such as
`build,serve`, plans through the engine as before, and so does each member run
the supervisor starts.

### The members

putnami resolves three sets and hands them to `serve-up` in its job context:

- **serveable**: the projects for which putnami plans a serve step when the
  project is named directly, so neither a `library` nor an `image` project, nor
  one whose `serve` its `putnami.json` or the workspace disables;
- **selected**: with no selector, every project `putnami serve --all` plans a
  serve step for, under the same `--tag`, `--exclude-tag` and `--exclude`; with
  `--projects` or a positional, what the selector resolves to;
- **excluded**: the projects `--exclude` names.

The members are the selected serveable projects and the transitive closure of
their upstream within the serveable set, minus the excluded projects. A
member's upstream is:

- the projects its `runsWith` names: the list its `putnami.json` declares, else
  the one its language extension reads from its own manifest, such as the
  `putnami.runsWith` of a TypeScript `package.json`, each resolved by project
  name, then by project id;
- the provider of each generated client among its direct dependencies, module
  graph dependencies aside: the one project whose committed contract declares
  the client's service, which putnami names as the client's `boundProvider`.

The closure goes through members only: a library a member imports adds
nothing, and neither do the clients it depends on. A client bound to no
provider, an upstream project that is not serveable and an excluded upstream
project add nothing either; the member's notes name each of them. A selected
project that is not serveable, such as a generated client a wildcard selects,
is skipped and listed under `skipped`. putnami refuses a selection that
matches no project before `serve-up` starts; a selection that matches projects
of which none is serveable is refused before anything starts:

| Code | Meaning |
| --- | --- |
| `serve.nothing_to_serve` | The selection names no serveable project |
| `serve.unknown_member` | A `runsWith` entry names no project |
| `serve.invalid_requirements` | A member's `infra/requirements.json` or client contract is invalid |
| `serve.reset_refused` | `--reset-databases` on a provider that shares one database between members |

`--impacted` is refused: a running system is not a diff.

### Start order and readiness

1. Orphaned compositions are reaped (see [Recovery](#recovery)), and the
   worktree's addresses are allocated (see [Addresses](#addresses)).
2. Databases are provisioned.
3. Every member's address opens, so every dependant's configuration is
   complete before any member starts.
4. Members start in waves: a member starts once every member upstream of it
   is ready or has failed. Members that form a `runsWith` cycle start in the
   same wave. A wave prepares at most as many members at once as the machine
   has CPUs: a member holds its slot until its serve step starts, not until
   it is ready. A member is ready on the runtime protocol's typed `ready`
   event (v2, target `server` or `workload`); its address forwards to the
   port of the event's first `http` or `https` endpoint, else of its first
   endpoint.

Each member is an ordinary serve run, for that member alone, of the `putnami`
executable that launched `serve-up` (putnami names it in
`PUTNAMI_CLI_EXECUTABLE`):

```bash
putnami serve --projects <member> --port 0 [--no-watch] --serve-env - --output=jsonl [--verbose] [--quiet] [--no-color] [--profile <profile>] [<serve flags>]
```

The run takes the `--verbose` (or `--debug`), `--quiet` and `--no-color` you
typed, so it renders the member's serve log as `putnami serve` would with
them; a run in a structured output mode always takes `--no-color`. Every run
takes the deployment profile, and the runs of the selected members take the
serve verb's per-project flags you typed, such as `--inspect`, `--race`,
`--args` and `--entrypoint`. putnami sets `PUTNAMI_SUPERVISOR=serve` for
`serve-up`, and refuses a `putnami serve` that inherits it without
`--serve-env`, so a supervisor never starts itself again.

The member's environment document arrives on the run's stdin (see
[Injected configuration](#injected-configuration)). The run prepares the
member's serve pipeline as `putnami serve` does: every finite step (config
merge, generate, describe, and the steps of their dependencies) runs as an
ordinary cached session, one session per member, and then the engine starts
the serve step. `serve-up` reads the run's session stream on stdout for the
serve step's process group, its readiness claims and its end, and passes the
run's stderr through. It never starts a serve step itself. The run inherits
the environment of `serve-up` without `PUTNAMI_INTERACTIVE`.

Readiness is never inferred from a log line or a TCP poll. A serve run that
fails before its serve step starts, on a usage error or a failed finite step,
fails its member at once (`serve.prepare_failed`). A member whose serve step
exits before its ready event fails at once (`serve.member_exited`); one that
stays silent fails after `--ready-timeout`, default `60s`, counted from the
start of its serve step (`serve.ready_timeout`).

### Watch, failures and restarts

The selected members watch: every member when no selector is given, the
tagged or selected projects otherwise. Members the closure adds run
production-mode (`NODE_ENV=production`) without watch. `--no-watch` turns watch
off for every member. A watched member's change re-plans its pipeline and
restarts its serve step behind the same address, and `serve-up` follows the
new step's process group and port.

A member that fails, before or after it was ready, leaves the system running:
stderr names it with its code and phase and, in text output, its last lines,
and its address answers `503`. Its dependants still start. A watched member keeps
its serve run, so the next change to its files rebuilds and restarts it; an
unwatched member stays down until the next `putnami serve`. A member reports
how its serve last ended: the serve step's own exit status, else the run's exit
code; the step a restart canceled is not that end.

Production mode selects the build, not the configuration. A production member
also receives `APP_ENV=local`, unless you exported `APP_ENV` yourself, so it
reads `conf/.env.local.yaml` and `conf/.secrets.local.yaml` as it does under
`putnami serve` of one project.

### Addresses

Every member binds port `0` (`PORT=0` and the serve run's `--port 0`) and is
reached at its address, `http://127.0.0.1:<member port>`, a listener that
forwards to the port its serve step bound. Dependants hold the address, which
stays the same across every restart of the member. While the member has no
bound port — starting, restarting, or gone — the address answers `503` with
the platform readiness envelope:

```json
{"status":"unavailable","checks":{"serve":"backend not ready"}}
```

An address passes `Host` through unchanged, and answers `421` to a `Host`
other than `127.0.0.1`, `localhost`, `::1`, a name under `.localhost` or
`host.docker.internal`, the name a Docker Desktop container reaches the host
by, so a page whose name rebinds to the loopback reaches no member. Closing an address
also cuts the streams it carries, such as WebSockets.

No project declares a port, and `options.serve.port` places no member. The
run that takes the worktree's serve lock is its **primary run**:

- A member's port is derived from its project id, `20000 + (n mod 10000)`
  where `n` is the first four bytes of the SHA-256 of the id, the next free one
  when another worktree holds it, and the worktree's record remembers it, so
  the address is the same from one `putnami serve` to the next.
- The front proxy of the worktree, `http://localhost:<front port>/`, answers
  an index of the members, their names, addresses and states, and routes two
  names per member: the full name, the project's path reversed
  (`/go/samples/application` is `application.samples.go.localhost`), and the
  short name, its last segment (`application.localhost`), when no other
  serveable project shares it. The front port is chosen from 3000 at the
  worktree's first run and remembered.
- Each member's databases are kept for the worktree (see
  [Databases](#databases)).

The Putnami home (`PUTNAMI_HOME`, else `~/.putnami`, else `.putnami` under the workspace root) holds the records in
`serve/worktrees/<worktree>.json`; a record whose worktree is gone frees its
ports and is collected, with its kept databases, by the next primary run of
any worktree.

A `putnami serve` that cannot take the lock, because the worktree is already
served, or for a few seconds while another run collects the record a deleted
worktree left at the same path, is a **secondary run**: its members take ephemeral ports, it opens no
front proxy, gives each datasource a database of its own that it drops at its
end, writes no record, and says `secondary` in its start document.
`qualify --target local` always runs that way.

`--port <n>` with one selected project places that member's address on `n`
for the run, without recording it; `--port 0` picks an ephemeral port. With
several selected projects `--port` is a usage error.

An excluded project upstream of a member (`--exclude`) starts nowhere, but
gets an address like a member, which it keeps while its port is busy: its
dependants receive it, and the index and the start document name it with the
command that serves it there: a second, secondary `putnami serve` of that
project alone, whose upstream takes ephemeral addresses. You can instead run
it on that port yourself, in a debugger, while the rest of the system is
served.

### Injected configuration

Each member's serve step receives one `CONFIG_DATA` environment variable, which
both runtimes read at priority 60, above every configuration file:

```json
{
  "clients": {"services": {"items": {"url": "http://127.0.0.1:62715"}, "go.putnami.dev/examples/service-to-service": {"url": "http://127.0.0.1:62715"}}},
  "database": {"protocolVersion": 1, "databases": {"default": {"engine": "postgres", "schema": "public", "connection": {"host": "127.0.0.1", "port": 55432, "database": "serve_…", "user": "…", "password": "…"}}}}
}
```

- `clients.services` has one entry per member upstream of the workload, and
  per excluded project upstream of it, each at its address, under
  the service id of the provider's client contract (`x-putnami-client.service.id`
  in `schema/openapi.json`), under the service id of each of the workload's
  generated clients bound to it, and under the provider's project name. A
  provider that commits no contract is reachable under its project name only,
  and the member status carries a note saying so. The consumer's own identity
  (`clients.clientId`) stays in the consumer's configuration.
- `database` has one binding per datasource of the member's committed
  `infra/requirements.json`, with the first declared schema, or `public`.

A section with nothing to carry is omitted. The value reaches the serve step's
process only, through the serve run's `--serve-env -`: it never reaches a file
in the project tree, a session record, a job context, a cache key, the lease,
an error, or the output, which name sections and datasources only. A member's own output is not held to that: a workload can print
what it received, so its log lines stay out of every error message, structured
failure document and verdict, and reach stderr only. A system started from an environment that already carries `CONFIG_DATA`
is refused (`serve.config_data_conflict`) rather than merged. A serve task that
declares `CONFIG_DATA` in its own manifest `env` is refused by the member's
serve run, because `--serve-env` refuses a variable the task would replace, and
the member fails as `serve.prepare_failed`.

### Databases

`putnami serve` uses the same PostgreSQL provider selection as test environments:

| Provider | Isolation | What happens |
| --- | --- | --- |
| Docker (default) | `database` | One server per host, reused. Each (member, datasource) keeps `serve_<worktree>_<slug>_<datasource>_<hash>` for the worktree: `<worktree>` is the worktree record's key, the first eight hexadecimal digits of the SHA-256 of the worktree's root with its symbolic links resolved, `<slug>` the project id lowercased with every other byte replaced by `_`, and `<hash>` the first eight hexadecimal digits of the SHA-256 of the project id and the datasource. A name past 63 bytes is cut before `_<hash>`. A missing database is created and named in the worktree's record; none is dropped when the system stops, and a reap never drops one, so a restart finds its data again while the server lives. The kept databases of a worktree that no longer exists are dropped when its record is collected. A secondary run keeps none. `--reset-databases` drops and recreates the selected members' databases before they start. |
| `PUTNAMI_TEST_PG_URL` | `none` | Members share the provided server's database. Nothing is created or dropped, and `--reset-databases` is refused. |

`qualify --target local` keeps a database per run instead,
`compose_<id>_<slug>_<datasource>`, recorded in the lease before it is created
and dropped when the run stops. Workloads apply their own migrations at boot;
neither command runs a migration step. The statements run through the `psql`
the pinned image ships (`docker exec`), so the CLI carries no database driver.

### Output

Human output names the run, primary or secondary, and the index, then lists
each member with its address, its state, its readiness time, its injected
sections and its front URLs on stdout, then the excluded projects with the
command that serves each on its address. `putnami serve` then ends with the
address to open of each selected member that is ready: its shortest front URL,
or its address on a secondary run, after a blank line, with its project named
when there are several. Each member's serve run renders its
serve log on stderr, as `putnami serve` does, in every output mode. With
`--output=json` or `--output=jsonl`, stdout carries exactly two result
documents:

1. Once every member is ready or has failed: `data` is
   `{id, run, front, selected, skipped, excluded[], members[], isolation, reaped}`:
   `run` is `primary` or `secondary`, `front` the index's URL (absent on a
   secondary run), each excluded project `{project, address, urls, command}`,
   and each member
   `{project, address, urls, backendPort, state, selected, watch, databases, configSections, readyMs, failure, notes}`,
   where `address` is the stable address, for programs, and `urls` the front
   proxy's, for people.
   `state` is `ready` or `down`, `failure` the `{code, phase, message}` of a
   member that failed its start, and `readyMs` counts from the start of the
   member's serve step.
2. At exit: the same document without `reaped` (reported once, at start) and with `cleanup: {state, leftovers}`.

A failure of the whole start, such as `serve.nothing_to_serve` or a database
that cannot be provisioned, is a single failure document whose `data` is
`{code, id, member, phase, cleanup, reaped}`; `id` and `cleanup` are present
once the failed start had created its lease. `putnami serve` exits `0` only when
no member was down when it stopped and its cleanup is `clean`; a member down at
the stop (`serve.member_down`), a failed start and a `partial` cleanup exit `1`,
and the exit document is then the failure document's `data`. putnami keeps
that exit code after a signal, because `serve-up` exits by itself once its
teardown ends. The teardown takes at most 75 seconds, so it ends before putnami
stops waiting for it 90 seconds after the signal. putnami exits `130` only when
it killed `serve-up`: on a second signal, or past those 90 seconds.

putnami writes each warning of the workspace load that launches `serve-up` or
`qualify` once on stderr, unless `--quiet`, and hands the warnings to the
command in its job context. Every result envelope either command writes, a
failure's included, carries them in `workspaceWarnings`. Neither command, nor a
member's serve run, writes them on stderr again.

### Time to ready

Each member is a serve run of the CLI that loads the workspace and prepares
its own pipeline, so the time from `putnami serve` to every member ready or
failed grows with the members over the machine's CPUs (ADR 0005 §10).
Measured on 2026-12-01 on a 4-CPU Linux machine, from the command to the
start document, each series after one run that warms the cache, both
versions in worktrees of the same machine:

| System | Before stable addresses (`a176d688`) | With them |
| --- | --- | --- |
| `putnami serve /go/samples/service-to-service/consumer-ts`, Go provider and TypeScript consumer | 5 warm runs: 8.5 to 10.6 s, median 9.1 s; load average 1.58 before, 1.17 after | 5 warm runs: 8.5 to 8.9 s, median 8.7 s; load average 1.17 before, 0.89 after |
| `putnami serve`, all mode of the Putnami repository, 19 members | not measured | 2 warm runs: 69.8 s and 66.6 s (96.7 s for the warming run); load average 0.82 before, 10.74 after |

The all mode of this repository is not dominated by the per-member cost §10
assumed. Of its 19 members, 2 are services, `/sites/putnami.dev` and
`/sites/telemetry.putnami.dev`, ready about a second after their serve step
starts. 16 are CLI extensions, the CLI itself and `@putnami/application`,
whose serve step runs a command-line program that exits; they settle within
about 45 to 50 s, four preparations at a time, their runs also waiting for
another putnami process to prepare the workspace index. The last member,
`/typescript/framework/events`, starts its serve step at about 12 s and
neither exits nor sends a typed ready event, so the start document waits for
its 60 s ready timeout. A system of the two sites alone starts in about the
time of the two-member sample. The same all mode on `main` before this change
took 71.65 s, warm, with a load average of 5.9 at start.

The §10 trigger, 30 s warm on 4 CPUs, is formally met. The first remedies are
to stop serving the projects that are not services and to bound a member that
stays silent, before the remedy §10 names, member runs on the machine process
worker of their worktree, which amends ADR 0116 of `@putnami/cli`. These
remedies follow in their own changes.

### Recovery

A system keeps `.putnami/compose/<id>/lease.json` while it runs:

```json
{"version": 1, "id": "…", "pid": 0, "createdAt": "…", "target": "/…", "pgids": [0, 0], "groups": [{"pgid": 0, "leaderStart": "…"}, {"pgid": 0, "leaderStart": "…"}], "databases": ["compose_…"], "provisionerDigest": "…", "proxyPorts": [0]}
```

`target` lists the selected members, and `databases` only the databases the
run drops at its end, which a kept database never is. The owner holds
`owner.lock` for its whole life, and records each resource before
acquiring it. A member holds two process groups: its serve run's, recorded as
the run starts, and its serve step's, recorded when the run's session stream
names it. On `SIGINT` or `SIGTERM`, `serve-up` stops the members' serve runs in
reverse start order: each run receives `SIGTERM`, stops its serve step
(`SIGTERM`, then `SIGKILL` after five seconds) and exits, and a run still running
after 30 seconds receives `SIGKILL`. It then closes the proxies, drops the
databases of the run, confirms none is left, and removes the lease. The whole
teardown has 75 seconds: once they pass, a run still running receives `SIGKILL`
at once, and no killed run is waited for. Whatever survives is reported as
`cleanup.state: partial` and stays in the lease.

On Unix, `serve-up` and `qualify` also watch the putnami process that launched
them. A putnami killed outright (`kill -9`, an out-of-memory kill) signals
nothing, so they notice its loss within a second and run the teardown a signal
runs; a write to a stdout or stderr whose reader is gone no longer ends them.
Each member's serve run watches its supervisor the same way: when putnami kills
it outright, after a second `Ctrl-C` or once its 90 seconds pass, each run
notices within a second, stops its serve step and exits. The lease stays for
the next run to reap. On Windows, putnami runs them in a Job Object that ends
them, and every serve run they started, with putnami: nothing is torn down,
and the next run reaps the lease.

A run killed without teardown (`kill -9`, a crash) leaves its lease. The next
`putnami serve` or `qualify --target local` reaps every lease whose lock is
free **and** whose pid is dead: `SIGTERM` to each recorded process group,
`SIGKILL` after two seconds, drop the recorded databases, remove the lease.
Each reap is reported under `reaped`, with anything it could not release named
in `leftovers`.

A process group id is reused once its group is empty, so a group is signaled
only while its leader is still the process the run started: the lease records
the leader's start time next to the id. A group whose leader is gone, or whose
start time was never recorded, is named in `leftovers` and never signaled. An id
led by another process is no longer this run's and is ignored. A serve
step's group leaves the lease as soon as the step returns with nothing of the
group still running, so a long watch session does not accumulate ids. A reap
stops both groups of a member, its serve run's and its serve step's.

## The contract

The smoke contract is derived from the workload's route inventory
(`putnami.http-routes.v1`), read from `schema/http-routes.json` and then from
`.gen/schema/http-routes.json`. A route becomes a request when all of these hold:

- it matches exactly (no template, no prefix);
- it accepts `GET` or `HEAD` (one request per path, `GET` preferred);
- it is `publicEdge`;
- it is not a platform endpoint (`/livez`, `/healthz`, `/readyz`, `/version`),
  bare or under `--platform-prefix`, and not under `/debug/pprof` or `/_putnami/`.

The platform prefix is where the workload mounts `/readyz` and `/version`, which
the readiness and version-binding phases call. `--platform-prefix` sets it. Without
the flag, the same inventory decides: the prefix is the one under which it
declares both `GET <prefix>/readyz` and `GET <prefix>/version` as exact routes, so
a site that serves them at `/_/readyz` and `/_/version` needs no flag. With no
such pair it is the root; with pairs under two prefixes the command fails and asks
for the flag. The inventory also says whether `<prefix>/readyz` is served at all,
which decides how a local target proves readiness (see
[Readiness](#readiness)).

Requests are sorted by path and capped at 25. Each request passes when the target
answers with a status below `500`; redirects are recorded, never followed. Only
read-only requests are derived, because the inventory carries no annotation that
says a mutation is safe.

```bash
putnami qualify /go/samples/service-to-service --print-contract
```

`--print-contract` prints the contract and exits `0`, even when it is empty. The
contract carries a `digest` over its requests, so two runs can tell whether they
executed the same smoke.

An inventory that exists but fails its protocol is refused (exit `2`). A missing
inventory is not an error: the verdict is `unsupported`, and its remedy is
`putnami build --projects <id>`, which produces the inventory.

## Targets

One runner, three kinds of target. Each binds its verdict to a different proof of
which build it ran against.

| Target | `--target` | What it runs against | Binding |
| --- | --- | --- | --- |
| This machine | `local` | the workload composed with its upstream, as `putnami serve <project>` composes it | `tree`: the worktree fingerprint |
| A pull request preview | the preview URL | the build CI deployed for the pull request head | `artifact`: `--expect-sha <headSha>` |
| Any deployed environment | its URL | staging, production, or any other running deployment | `artifact`: `--expect-sha <deployedSha>` |

A URL target carrying credentials, a query or a fragment is refused, because the
URL is recorded in the verdict. `--expect-sha` is a lowercase hexadecimal sha of
at least 7 characters, and is required with a URL target. With `--target local`
it is a usage error (exit `2`): a local verdict binds to the worktree instead.

### The local target

```bash
putnami qualify /go/samples/migrations-feature --target local
putnami qualify @example/go-items-consumer --target local --output=json
```

`--target local` runs one composition for the length of the run:

1. It reads the worktree fingerprint, the same one `putnami tree fingerprint`
   prints. Outside a git worktree the command fails (exit `1`) before anything
   starts: there is no tree to bind a verdict to.
2. It composes the members `putnami serve <project> --no-watch --port 0`
   composes, and stops at the first member that fails. The target and every
   member run production-mode (`NODE_ENV=production`) without
   watch, with the local config (`APP_ENV=local`), each on port `0` behind its
   address, as a secondary run of the worktree: ephemeral addresses, no front
   proxy, upstream addresses and per-run databases injected. A
   watched target could rebuild itself during the smoke, and the verdict would
   no longer name one tree.
3. It runs the contract against the target's address.
4. It tears the composition down, whatever happened before.

`--ready-timeout` bounds each member's typed ready event and then the readiness
phase.

stdout carries the verdict alone. With `--verbose` in text output, stderr shows
what each member's serve run renders: the output of its finite steps and its
serve log. Otherwise, and in every structured output mode, stderr shows only
why a serve run failed before its serve step started, which is why the verdict
is `composition_failed`: the member, the step that failed and that step's own
output (its log events, diagnostics and error, as the run's session stream
reports them), or the run's last lines when no step failed, as on a refused
flag. The steps that succeeded and the serve logs stay off stderr. Each serve
run takes the `--quiet` and `--no-color` you typed, as under `putnami serve`.

#### Readiness

A local target is ready when its application reports that its startup completed:
a typed `ready` event with target `workload`. The Go and TypeScript application
frameworks write it on their `🤖 ready` log record, only after every plugin
starter and every module start hook returned. It lists the endpoints the
application's plugins bound, such as the HTTP listener, and a worker without a
listener writes none. The composition records it for every member. A member's
first ready event, which is all a member's dependants wait for before they
start, is usually a server claim: an HTTP plugin writes one as
soon as it listens, before the rest of the application started. That claim is
not a completed startup, and neither is an answer from a route: an auth denial
or a `404` comes from a listener whatever state the application is in.

A target that never reports completed startup within `--ready-timeout` is
`timed_out`, and nothing is requested. A target that exits first is
`composition_failed`, naming the member and the phase.

When the route inventory declares `GET <prefix>/readyz` as an exact route, or
`--platform-prefix` names where the platform endpoints are mounted, readiness
polls `<prefix>/readyz` through the target's address instead, as it does for a URL
target. The platform plugin of both frameworks answers `503` there until the
same completed startup, so a `200` proves the same thing as the claim.

Serve logs are not part of the verdict: no verdict document, phase diagnostic
or error carries a member's output, in any output mode. A composition
failure's diagnostic names the member and the phase, and for
`serve.prepare_failed` the step that failed; that step's own output reaches
stderr only, as described above.

#### The tree binding

The verdict's `binding` is `{kind: "tree", fingerprint, dirty, headSHA}`, read
before the serve pipelines are prepared. The `version-binding` phase reads the
worktree again once every member is ready, and passes only when the fingerprint
is unchanged. Between the two readings the serve pipelines ran and every member
was built and started, so an equal fingerprint is what lets the verdict say the
workload it smoked was built from that exact tree.

A different fingerprint is `digest_mismatch`, and no smoke request is sent. It
means a file changed during the run: an editor, another agent, or a
preparation step that writes into the sources. The binding keeps the fingerprint
the run started from, and the diagnostic names both.

The fingerprint covers every untracked file that git does not ignore. Keep
`.putnami/` ignored: it holds the session records and the composition lease the
run itself writes.

#### Composition failures and teardown

A composition that cannot start makes `resolve-target` `composition_failed`. Its
diagnostic carries the composition's code, the member and its phase, for example
`serve.ready_timeout: /go/samples/service-to-service: no typed ready event within 60s (phase readiness)`.
A target that exits before it reports completed startup makes `readiness`
`composition_failed` the same way, with `serve.member_exited`.
The member's own output never enters the verdict, because a workload may print the
configuration it received. Nothing is requested.

`teardown` runs on every path: after a pass, after a failure, after a failed
start and after `Ctrl-C`. The verdict's `cleanup` records what it released:

- `clean`: every member stopped and every address, database and lease was released.
- `partial`: `leftovers` names what survived. The `teardown` phase is `failed`,
  so the verdict is never `passed`, and the lease stays on disk.

The first `Ctrl-C` cancels the run: the active phase becomes `canceled` and the
teardown still runs, and the run exits `1` with that verdict. A second
`Ctrl-C`, or 90 seconds without the run ending, makes putnami kill the run and
exit `130`. On Unix, each member's serve run sees that loss and stops its serve
step. What the kill leaves behind is reaped by the next `putnami serve`
or `qualify --target local`, as described in [Recovery](#recovery): a lease whose
lock is free and whose owner is dead has the process groups it can confirm killed,
its databases dropped and its directory removed.

#### Databases on a provided server

With `PUTNAMI_TEST_PG_URL` set, members share the provided server's database
(isolation `none`). Nothing is created or dropped, so migrations and rows from one
run are still there in the next, and two concurrent runs see each other's data.
The verdict does not record the isolation; a proof that must start from an empty
database needs the Docker provider.

## Phases and states

Every verdict lists five phases, in order. A phase runs only when every earlier
phase passed; the others are `not_run`.

| Phase | URL target | Local target | Non-pass state |
| --- | --- | --- | --- |
| `resolve-target` | one `HEAD` on the base URL, bounded at 5s | compose the workload | `target_unreachable` (URL: connection refused, DNS, TLS, timeout); `composition_failed` (local) |
| `readiness` | `GET <prefix>/readyz` every 250 ms until `200` with `status: ok` | the application's completed-startup report (a typed `ready` event with target `workload`); `GET <prefix>/readyz` through the target's address when the inventory declares it | `timed_out` after `--ready-timeout` (default `60s`); `composition_failed` when a local target exits first |
| `version-binding` | `GET <prefix>/version`, compare `sha` with `--expect-sha` | read the worktree fingerprint again | `digest_mismatch` when the sha differs or is absent, or when the worktree changed |
| `smoke` | each request in order, `--request-timeout` each (default `5s`), bodies capped at 1 MiB | same | `failed` when any request answers `>= 500`, fails in transport or times out |
| `teardown` | nothing to release | stop the composition | `failed` when resources are left behind |

The verdict state is the first phase state that is neither `passed` nor `not_run`:

| State | Meaning |
| --- | --- |
| `passed` | Every phase passed, at least one request ran, and every request passed. The only pass. |
| `failed` | A request answered `>= 500`, failed in transport or timed out, or teardown left resources behind. |
| `unsupported` | The contract is empty: no route inventory, or no request safe to derive. No target is opened. |
| `not_run` | Nothing decided the run. |
| `timed_out` | A deadline expired before readiness was reached. |
| `canceled` | The run was interrupted while a phase was active. |
| `target_unreachable` | No HTTP exchange with a URL target completed. |
| `digest_mismatch` | The target is not the build the binding names: another sha on `/version`, no sha, or a worktree that changed. |
| `composition_failed` | A local target could not be composed, or exited before it reported completed startup. |

**Only `passed` exits `0`.** Every other state exits `1`. Usage errors exit `2`
before anything is contacted.

## Reading the verdict

Human output prints one line per phase, one line per request, and a final line:

```
✓ resolve-target 0ms
✓ readiness 0ms
✗ version-binding digest_mismatch 0ms
    qualify.version_missing: GET http://127.0.0.1:3801/version reports no sha, so the deployed build cannot be matched to 3cc91b658aa016af84fda3f307d3c7eb5c2b8e8a
- smoke not_run 0ms
✓ teardown 0ms
  - GET /tasks not_run 0ms
verdict: digest_mismatch (/go/samples/task-api, url, artifact expected 3cc91b658aa016af84fda3f307d3c7eb5c2b8e8a observed none)
```

A local verdict names its tree instead: `verdict: passed (/go/samples/migrations-feature, local, tree 5d41402abc4b dirty)`.

`--output=json` prints the verdict as the result envelope's `data`, on success and
on failure alike. A local verdict also carries `target.compositionId`, the
address the smoke ran against, and `cleanup`.

### The preview contract

A CI system that deploys a pull request preview qualifies it with one command:

```bash
putnami qualify <project> --target <previewUrl> --expect-sha <headSha> --output=json
```

It reads two members of `data`: `state`, and `binding.observedSHA`, the sha the
preview reported. The check passes only on `state == "passed"`; every other state,
and a non-zero exit, fails it. Show the preview URL and `observedSHA` in the check
summary, so a reviewer sees which build was proven.

## Limits

- `/version` must report the sha the workload was built from. A build that does
  not stamp it yields `digest_mismatch` against a URL target, by design. A local
  target does not read `/version`.
- A local target needs a git worktree, and fails closed when its own run writes
  into a file git does not ignore.
- `qualify` waits on a live workload, so a portable or commit-addressed run
  refuses `qualify-run`, which only an interactive subcommand carries, and
  `serve-up`, whose traits declare the `serve` workload.
- A hosted run (`--credential-fd`) refuses the `qualify` group, as it refuses
  every extension command group, and the serve workload, so `qualify --target <url>`
  does not run there. Run it from a CI job that is not a hosted run.
- The verdict is not recorded in `session.json`.
