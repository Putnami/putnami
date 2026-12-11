# Platform health endpoints

Use the `platform()` plugin to expose Putnami's standard operational HTTP surface. It provides liveness, health, readiness, and version endpoints with protocol-compatible response envelopes.

```typescript
import { application, http, platform } from '@putnami/application';

const app = application()
  .use(http())
  .use(platform());
```

The default routes are:

| Route | Purpose |
| --- | --- |
| `GET /livez` | Lightweight liveness response |
| `GET /healthz` | Aggregate health checks |
| `GET /readyz` | Aggregate readiness checks; `503` until every plugin `start()` resolved |
| `GET /version` | Build metadata |

Each probe is a `GET` route of the server: Bun's route table matches it, and
with `http({ routes })` it is served by a generated function like any other
route. A `HEAD` on a probe answers as its `GET`, without the body. Only the
middlewares registered ahead of `platform()` run on a probe, the server's own
security headers and telemetry among them: an application middleware such as
an authentication check never gates a probe.

Set `prefix` when an operational namespace is required:

```typescript
platform({ prefix: '/_' });
```

This mounts `/_/livez`, `/_/healthz`, `/_/readyz`, and `/_/version`. The
prefix must be plain path segments (letters, digits and `-._~!$&'+,;=@`):
`platform()` refuses one the router would read as a parameter or a pattern.

Plugins implementing `HealthChecker` or `ReadinessChecker` are discovered automatically. Application modules can also contribute dependency-injected probes, and the platform plugin accepts explicit checks for resources that are not owned by another plugin.

```typescript
const probes = platform({ required: ['database'] })
  .addHealthChecker('upstream', async (signal) => {
    await checkUpstream(signal);
  })
  .addReadinessChecker('database', async (signal) => {
    await checkDatabase(signal);
  });
```

Configure deployment probes against `/livez` and `/readyz`; use `/healthz` for diagnostic aggregate health.
