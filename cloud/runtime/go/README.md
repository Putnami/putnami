# Putnami Cloud runtime for Go

`go.putnami.dev/cloud/runtime` connects a Go workload that runs on Putnami Cloud
to the platform's configuration service. It adds remote config and secrets
sources to the [`go.putnami.dev/config`](../../../go/framework/config/README.md)
loader, and signs their requests with the workload identity that the GCP
metadata server issues. It also turns on request metrics and traces for every
application when the platform names a collector, and exports the default
logger's records to that collector instead of stdout. The runtime's own records
go through the default logger too. The prepared boot answer must carry its
`config` object; a member the runtime does not know beside it is ignored.
The discovered boot also asks Config for the Putnami workload token, holds it
in memory and refreshes it, and the default telemetry presents it to the
collector (see [Workload token](#workload-token)).

| Package | Import path |
|---|---|
| Sources, discovery and token sources | `go.putnami.dev/cloud/runtime` |
| Activation | `go.putnami.dev/cloud/runtime/activate` |

## Support status

- **Status**: `preview`, recorded in the workspace-root
  [`putnami.support.json`](../../../putnami.support.json).
- **Owner**: `go.putnami.dev/cloud/runtime` (`cloud/runtime/go`).
- **What may still change**: the exported names and the activation import.
  Stable support requires a version gate on the public surface and shared
  fixtures that prove parity with the TypeScript runtime destination.
- **Evidence**: the package tests, which cover discovery, the three sources,
  retries, cancellation, the snapshot fallback, the token sources and the default
  telemetry.

## Activation

Blank-import the `activate` package from the workload's `main` package:

```go
import (
    "go.putnami.dev/config"

    _ "go.putnami.dev/cloud/runtime/activate"
)

var serverDef = config.Config[ServerConfig]("server")

func main() {
    server, err := config.Load(serverDef)
    // ...
}
```

The import registers three source discoverers with
`config.RegisterSourceDiscoverer` from `init()`, so they exist before the first
`config.Load`. Without it, `config.Load` reads only local YAML, `CONFIG_DATA` and
`env` tags. Importing the root package alone, for its types or constructors,
registers nothing.

The import also registers a default plugin with `app.RegisterDefaultPlugin`.
When `OTEL_EXPORTER_OTLP_ENDPOINT` is set, every `app.New` starts with the
plugin from
[`telemetry.FromEnvironment`](../../../go/framework/telemetry/README.md#default-telemetry-from-the-environment):
each HTTP request is counted, timed and traced, and each push to the collector
carries a GCP ID token whose audience is the collector URL, and the workload
token in `X-Putnami-Workload-Token` while one is held. Without the
endpoint, or with `OTEL_SDK_DISABLED=true`, the application gets no telemetry
plugin.

## Sources

| Source | Priority | Enabled when | Request |
|---|---|---|---|
| `config-server` | 50 | `CONFIG_SERVER_URL` is set | `POST <CONFIG_SERVER_URL>/api/configs/resolve`, or `GET` on `CONFIG_SERVER_URL` as-is when it already ends in `/api/configs/resolve` |
| `secrets-server` | 55 | `CONFIG_SERVER_URL` is set and is not an exact `/api/configs/resolve` URL | `POST <CONFIG_SERVER_URL>/api/secrets/resolve` |
| `prepared-config-boot` | 50 | `PUTNAMI_CONFIG_BOOT_BINDING` is set | `POST <origin of CONFIG_SERVER_URL>/internal/config/prepared-configuration/boot` |

The loader's local files sit below these sources and `CONFIG_DATA` (60) above
them, so `CONFIG_DATA` stays the local emergency override and an `env` tag
still wins over every source.

When `PUTNAMI_CONFIG_BOOT_BINDING` is set, the prepared boot source is the only
remote source: `config-server` and `secrets-server` stay off.

## Environment

| Variable | Read by | Meaning |
|---|---|---|
| `CONFIG_SERVER_URL` | all sources | Config service base URL, or an exact `/api/configs/resolve` URL whose query is kept verbatim. |
| `CONFIG_SERVER_AUDIENCE` | all sources | Audience of the workload identity token. Defaults to `CONFIG_SERVER_URL`. Required by the prepared boot source. On a `404`, `config-server` retries the same request once against this origin. |
| `PUTNAMI_CLOUD_TOKEN`, `CONFIG_SERVER_TOKEN`, `PUTNAMI_TOKEN` | all sources | Static bearer token. The first non-empty one, in this order, wins over workload identity. |
| `K_SERVICE`, `GOOGLE_CLOUD_PROJECT` | all sources | Either one marks the process as running on GCP. Without them, a 200 ms TCP probe to `metadata.google.internal:80` decides. On GCP, tokens come from the metadata server. |
| `CONFIG_SERVER_TIMEOUT` | all sources | Timeout of one attempt, as a Go duration. Default `5s`. |
| `CONFIG_SERVER_RETRY_BUDGET` | all sources | Total retry time of a required source. Default `30s`. `0` turns retries off. |
| `CONFIG_SERVER_REFRESH` | all sources | Refresh period, as a Go duration, such as `1m`. Unset or `0` keeps the first load for the process. |
| `CONFIG_SERVER_REQUIRED` | `config-server`, `secrets-server` | `1`, `true`, `yes` or `on` makes a failure stop startup. When unset, a source is required if `K_SERVICE` is set, `NODE_ENV` is `production` or `prod`, or `APP_ENV` is `prod` or `production`. |
| `APP_NAME` | `config-server`, `secrets-server` | Application name sent in the resolve request. |
| `APP_ENV` | `config-server`, `secrets-server` | Environment sent in the resolve request. Default `local`. |
| `CONFIG_VERSION` | `config-server` | Revision pin. When set, the request carries `version` and `pinned=true`, and the service resolves only that frozen revision. |
| `APP_VERSION` | `secrets-server` | Version sent in the secrets resolve request. It never pins config. |
| `SCHEMA_HASH` | `config-server`, `secrets-server` | Optional schema hash. A mismatch is logged as a warning. |
| `CONFIG_SNAPSHOT_URI` | `config-server` | `gs://<bucket>/<object>` of the encrypted last-known-good config snapshot. |
| `CONFIG_SNAPSHOT_KMS_KEY` | `config-server` | Cloud KMS key that decrypts the snapshot. |
| `PUTNAMI_CONFIG_BOOT_BINDING` | `prepared-config-boot` | Opaque `pcb_` reference of the prepared configuration. |
| `PUTNAMI_TELEMETRY_COLLECTOR_URL` | default telemetry | The collector Putnami configures. Only a push to its origin carries the workload token. |

## Contract

- **One fetch per process.** Each source loads once and shares the result with
  every `config.Load` call, while the process environment does not change.
- **Refresh.** With a positive `CONFIG_SERVER_REFRESH`, a load after the period
  returns the held tree at once and starts one background fetch that every
  caller shares; later loads return its tree, so a setting the framework
  re-reads, such as `telemetry.traces`, changes without a restart. The fetch
  makes one attempt, with no retry and no snapshot fallback. On any failure,
  a `401`, `403`, `404` or `resolved: false` included, the source keeps the
  tree it holds, logs a warning for each new failure, and tries again after
  the next period. A config pinned by `CONFIG_VERSION` never refreshes.
  `RefreshPeriod` sets the period on a source built by hand.
- **Cancellation.** Every source implements `config.ContextSource`.
  `config.LoadContext` stops requests, retry waits and the snapshot fallback
  when its context ends, and returns an error that wraps `ctx.Err()`.
- **Retries.** A required source retries network errors and the statuses `408`,
  `425`, `429` and `5xx`, with backoff from 100 ms to 2 s, inside
  `CONFIG_SERVER_RETRY_BUDGET`. Other statuses fail at once.
- **Optional sources.** A source that is not required logs a warning on failure
  and returns no values, so local config applies.
- **Snapshot fallback.** When `CONFIG_SNAPSHOT_URI` is set and the service stays
  unreachable for the whole retry budget, `config-server` reads the snapshot
  from Cloud Storage, decrypts it with Cloud KMS, and logs a warning that the
  workload runs on stale config. A `401`, `403`, `404` or an unresolved answer
  never falls back: the workload is no longer entitled to that config.
- **Prepared boot.** The boot source sends its request only to the origin of
  `CONFIG_SERVER_URL` over HTTPS (plain HTTP only to a loopback host), refuses
  redirects, rejects a response over 4 MiB, ignores a member beside `config`
  it does not know, and never falls back to a snapshot.
- **Transport.** A non-HTTPS `CONFIG_SERVER_URL` to a host other than loopback
  logs a warning, because the token and the resolved values travel in clear.
- **Identity.** `GcpMetadataTokenSource` caches the ID token until 5 minutes
  before its `exp` claim, or for 50 minutes when the token carries none.
- **No credentials.** When no token is configured and the process is not on GCP,
  `config-server` and `secrets-server` send their requests without an
  `Authorization` header and the service decides. The prepared boot source
  never sends a request without a token: it fails.

## Workload token

The prepared boot source that discovery builds sets `workloadToken: true` in
its request, and holds the `workloadToken` object (`token`, `expiresAt`) a
boot answer carries in `DefaultWorkloadTokens()`, in memory only. Every boot
refresh replaces it. A source built by hand asks only when its
`PreparedBootSourceConfig.WorkloadTokens` is set.

- **Boot fallback.** The token never fails a boot. Within one boot fetch, an
  attempt that asked for the token and failed for an outage (`5xx`, timeout,
  unreachable) is followed at once, outside the retry budget, by one without
  the member, and the later attempts do not ask; a boot refresh does the same.
  A Config that cannot sign still boots the workload, retries off included. A
  boot that lands this way has the holder ask the refresh route with its
  backoff, unless Config refused the member. A Config that predates the token decodes
  the request strictly and answers `400`: the source then boots without the
  member and asks no more. An answer of `200` without the member (issuance
  off), or with a token that is not a compact JWS or already expired, keeps
  the workload on its Google ID token and schedules nothing.
- **Refresh.** At two thirds of the token's life, the holder sends
  `POST <origin>/internal/config/prepared-configuration/workload-token` with
  `{"reference": …}` and the boot's own bearer, each attempt bounded by the
  boot source's timeout (`CONFIG_SERVER_TIMEOUT` for the discovered source),
  and holds the token it answers. A failure logs its cause, never the token,
  keeps the held token until 30 seconds before it expires, and tries again
  after 30 s, doubling up to 5 minutes. Only the first failure of a streak
  warns; the next ones are debug records. While no token was ever held, a
  `503` (issuance off) logs at info and is asked again every 5 minutes, and a
  `404` (an older Config without the route) logs at info and is not asked
  again. An expiry later than one hour is
  held as one hour.
- **Holder.** The zero `WorkloadTokens` is an empty holder. `Stop` cancels its
  scheduled refresh; the held token stays until it expires.
- **Presentation.** While a token is held, the default telemetry adds it to
  every export to the collector Putnami configures, logs, metrics and traces,
  in `X-Putnami-Workload-Token` (`WorkloadTokenHeader`), beside the Google ID
  token in `Authorization`, which the collector checks today. The boot and the
  refresh send the Google ID token alone. In boot mode the runtime calls no
  other Config route. `WorkloadTokens.Headers` fits
  `telemetry.OTLPConfig.HeaderSource` for an exporter built by hand.
- **Platform endpoints only.** The token goes to Config's origin and to the
  collector only when `OTEL_EXPORTER_OTLP_ENDPOINT` has the origin of
  `PUTNAMI_TELEMETRY_COLLECTOR_URL`, which Runtime stamps beside it
  (`WorkloadTokens.CollectorHeaderSource`). An origin is the scheme and host
  in lower case with the default port dropped; a URL with user information or
  a host outside ASCII has none, and plain HTTP qualifies only to `localhost`,
  `127.0.0.0/8` or `::1`. The TypeScript runtime applies the same rule. A
  collector a user set never receives the token. No redirect, no log record
  and no error carries it.
