# telemetry.putnami.dev

The receiver behind `https://telemetry.putnami.dev`: the endpoint the Putnami
CLI sends its anonymous usage events to. It adds every accepted event to OTel
counters that the platform's collector stores, and keeps nothing itself.

It is an ordinary Putnami Go workload — the same framework, the same
`putnami build`/`putnami serve` workflow, the same deploy path as any other
project in this workspace. Nothing about it is privileged.

It reaches `prod` with putnami.dev: `prod` follows the protected `site`
channel, so a person who promotes the site with
`putnami cloud channels set site --from canary` deploys this receiver too.

## What a user needs to know

Everything that decides what leaves your machine, what is stored, for how long,
and how to turn it off is documented once, for users, at
[putnami.dev/docs/concepts/cli-telemetry](https://putnami.dev/docs/concepts/cli-telemetry).
That page is the canonical statement; this README does not restate it and must
not contradict it.

The short version, so nobody has to guess while reading this code:

- The CLI records a closed, allowlisted set of usage signals — never code, file
  paths, project or workspace names, environment variables, configuration,
  error messages, user identity, or any identifier.
- Collection is on by default, in CI and under coding agents too; the first run
  on a machine prints a one-line notice.
- `putnami telemetry off`, `DO_NOT_TRACK=1`, or `PUTNAMI_TELEMETRY=off` disable
  it; the CLI is fully functional either way.
- Delivery is fail-silent: this service being slow, broken, or unreachable never
  changes the result of a CLI command.

## What this workload does

| Route | Method | Auth | Purpose |
|---|---|---|---|
| `/v1/logs` | `POST` | none — anonymous by design | OTLP/JSON CLI-usage ingest |

Ingest sanitizes each record against the receiver-side allowlist and drops
caller IP addresses. Each accepted record adds to these counters, whose
attributes are closed values and fixed ranges only:

| Counter | Fed by | Attributes |
|---|---|---|
| `cli.session.starts` | `session:start` | `ci`, `agent`, `interactive`, `projects` and `jobs` ranges |
| `cli.commands` | each command of a `session:start` | `command`, `ci`, `agent` |
| `cli.flags` | each flag a `session:start` sets | `flag`, `ci`, `agent` |
| `cli.session.ends` | `session:end` | `ci`, `agent`, `interactive`, `outcome`, `duration` range |
| `cli.active_machines` | a `session:end` whose `firstOfWeek` or `firstOfMonth` is `true` | `period` (`week` or `month`), `ci`, `agent`, `interactive` |
| `cli.platforms` | `session:end` | `cli.version` as its release (`v1.2.3`, `v1.3.0-pre` for any prerelease or build, or `dev`), `os`, `arch` |
| `cli.first_runs` | `first-run:outcome` | `command` (`init` or `serve`), `success`, `ci`, `agent` |

Summing `cli.active_machines` over a UTC week or month, for its `period`,
counts the machines active in it. A record of a released CLI that predates
`ci`, `agent` and the two booleans counts without them. Each counter whose
attributes are all closed values keeps up to 10,000 attribute sets, more than
their combinations; `cli.platforms` keeps up to 2,000. A further set adds to the
one set `otel.metric.overflow=true`. The counters push through `go.putnami.dev/telemetry`
to the collector the platform names in `OTEL_EXPORTER_OTLP_ENDPOINT`; without
it, nothing leaves the process. The workload declares no database and serves no
read API ([ADR the-receiver-counts-in-platform-metrics](doc/adr/the-receiver-counts-in-platform-metrics.md)).

The declared public surface, what edge enforcement would change, and the tests
that pin each claim are in
[`doc/public-route-contract.md`](doc/public-route-contract.md). The canonical
artifact is [`schema/http-routes.json`](schema/http-routes.json), produced by
`go.putnami.dev/http` `ServerPlugin.Describe` and committed from the same
describe the build runs.

## Boundaries

- **This is not application telemetry.** Telemetry inside applications you build
  with the Go or TypeScript frameworks is separately configured, opt-in, and
  unaffected by anything here.
- **This service is not a supported surface.** `putnami.support.json` classifies
  packages and protocols — things you depend on — not services Putnami operates.
  The wire contract it speaks *is* classified: see
  [`protocols/telemetry`](../../protocols/telemetry/README.md).
- **No availability promise.** Nothing in this repository commits to an uptime
  or retention guarantee for the hosted receiver.

## Development

```bash
putnami test --projects telemetry.putnami.dev
putnami build --projects telemetry.putnami.dev
putnami serve telemetry.putnami.dev
```

Any change to the served surface must regenerate `schema/http-routes.json` and
update `doc/public-route-contract.md` in the same change; `route_contract_test.go`
fails when the committed artifact and the described routes disagree.
