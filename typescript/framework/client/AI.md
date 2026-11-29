# @putnami/client

Typed clients for Putnami services: code generation from the provider's
contract, transport negotiation, interceptors, retry, circuit breaker, response
cache and drift detection. It consumes APIs; it never exposes routes.

## Methods

| `ClientBuilder.for(Client)` | Purpose |
|--------|---------|
| `.baseUrl(url)` | **Required** service URL |
| `.clientId(id)` | Sends `X-Client-Id` |
| `.timeout(ms)` | Budget of the whole call, retries included |
| `.retry(config)` | Override the retry config; `maxRetries` outside `[0, 10]` throws |
| `.interceptors(list)` | Set the interceptor list (it replaces the previous one); there is no `.intercept(...)` |
| `.checkDrift()` | Warn at startup when the live spec differs from the generated client |
| `.build()` | Async build that probes for Connect support (preferred) |
| `.buildSync()` | Sync build from the embedded metadata only |

| Interceptor | Purpose |
|--------|---------|
| `authInterceptor({ clientId?, tokenProvider? })` | JWT forwarding or client-credentials auth |
| `contextInterceptor()` | Trace, request and region header propagation |
| `telemetryInterceptor(name)` | Client-side metrics |
| `retryInterceptor(config?)` | Exponential backoff |
| `circuitBreakerInterceptor({ failureThreshold?, resetTimeoutMs?, successThreshold?, healthCheckUrl? })` | Fail fast on an unhealthy downstream |

| Generated method shape | Returns |
|--------|---------|
| Unary | The decoded value; `(input, ClientCallOptions?)` with `{ signal }` |
| Declared `304` (conditional read) | `{ status: 200, data, headers } \| { status: 304 }`; pass `{ ifNoneMatch }` |
| Declared 3xx redirect | A status-discriminated result with `location`; the client never follows it |
| Raw octets | `{ status, contentType, body }` |
| Declared error statuses (`.throws()` with a schema) | `is<Operation>Error(e)` narrows a caught error to `ClientStatusError<<Operation>Errors>`; checking `status` types `responseBody` |
| Server / client / bidirectional stream | A `StreamSession` over the declared transports ([streams](doc/06-streams.md)) |

Errors: `ClientError`, `ClientRequestError`, `ClientServerError`,
`ClientFrameworkError` (a declared code, typed `details`), `CircuitOpenError`,
`ClientTimeoutError`.

## Canonical example

The provider adds the generator, imported from the build-time subpath:

```ts
import { application, api, grpc, http, openapi, proto } from '@putnami/application';
import { clientGenerator } from '@putnami/client/generator';

export const app = () =>
  application()
    .use(http({ port: 3000 }))
    .use(api())
    .use(openapi({ title: 'Users API', version: '1.0.0' }))
    .use(proto({ packageName: 'users.v1' }))
    .use(grpc())
    .use(clientGenerator());
```

`putnami build` writes the contract to `schema/openapi.json`; a client project
whose `putnami.json` declares `generatedFrom { service, language: "ts" }` is
generated from it on every build, test or lint. The consumer builds and calls
it:

```ts
import { ClientBuilder, authInterceptor, circuitBreakerInterceptor, contextInterceptor } from '@putnami/client';
import { clientToken } from '@putnami/application';
import { UsersClient } from '@myorg/users-client';

const users = await ClientBuilder.for(UsersClient)
  .baseUrl('http://users-api:3000')
  .clientId('orders-service')
  .timeout(10_000)
  .retry({ maxRetries: 5 })
  .interceptors([
    authInterceptor({ clientId: 'orders-service', tokenProvider: () => clientToken() }),
    contextInterceptor(),
    circuitBreakerInterceptor({ healthCheckUrl: 'http://users-api:3000/healthz' }),
  ])
  .checkDrift()
  .build();
```

Then call methods as typed functions:

```ts
const user = await users.getUser({ id: '123' });
```

## Facts to rely on

- For a client generated from a first-party contract, the provider decides the
  transport: each operation carries its ordered `transports`, and the runtime
  takes the first it can carry. Do not hand-pick `HttpTransport` or
  `ConnectTransport` for a generated client.
- `timeoutMs` bounds the whole call, not one attempt; retries never extend it
  unless `maxElapsedMs` is set. Retryable is a network
  error, a per-attempt timeout or a status in `retryableStatuses` (default
  `429, 502, 503, 504`); everything else, a caller abort included, is raised on
  the first attempt.
- The circuit breaker observes the whole retry sequence; half-open, it admits
  `halfOpenMaxConcurrent` trials. `dispose()` (and `using`) releases
  interceptor-owned timers.
- A provider-declared response cache needs no consumer code.
  `client.invalidateResponses(key)`, `client.invalidateResponsesByField(field,
  value)` and the `withoutResponseCache` call option manage it.
- A generated client's `ServiceBinding.headers`
  (`clients.services.<id>.headers`) supplies static non-secret headers; keep
  secrets in `credentials`.
- A decoded value drops undeclared response properties, so adding an optional
  property to a provider is safe for deployed clients.
- `checkDrift()` warns; it never blocks startup.

A third-party API without a contract extends `BaseClient` and calls the
protected `this.request(method, path, options)`; see `doc/03-transports.md`.

## Where the rest is

| Topic | Page |
|-------|------|
| Setup, registration, static headers, authentication | `doc/01-getting-started.md` |
| Generation, generated shapes, conditional reads, redirects, opaque JSON | `doc/02-code-generation.md` |
| Transports, `ClientBuilder`, raw octets, verbatim success bodies, Connect facts | `doc/03-transports.md` |
| Interceptors | `doc/04-interceptors.md` |
| Retry, circuit breaker, response cache, remote error messages | `doc/05-resilience.md` |
| Streams: fallback, resume, SSE continuation, provider-owned wires | `doc/06-streams.md` |

## Maintained contract

This public package is `stable` in the workspace [support
catalog](../../../putnami.support.json). It owns the
[service-clients specification](specs/service-clients.json) with its
[one-latency-budget](doc/adr/0001-one-latency-budget-per-call.md) and
[stream-session](doc/adr/0003-one-stream-session-owns-every-transport-lifecycle.md)
ADRs. Before v1.0, follow the workspace
[migration-based compatibility policy](../../../RELEASE.md).
