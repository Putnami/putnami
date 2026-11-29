# @putnami/application

HTTP application framework: composition, file-based API routes, typed
endpoints, DI and plugin lifecycle.

## Methods

| `application()` / `module(name)` | Purpose |
|--------|---------|
| `.use(plugin \| module)` | Mount a plugin (`http()`, `api()`, `logger()`, `sql()`, `react()`, …) or a child module |
| `.provide(token, factory?, options?)` | Register a DI provider (see [Dependency injection](#dependency-injection)) |
| `.require(token)` | Module contract: the parent must provide `token` |
| `.path(prefix)` | URL prefix of the routes the module mounts |
| `.secure(options \| guard)` | Guard every route of the module |
| `.feature(definition, composition?)` | Declare the product outcome the module implements; `definition.proves` and the `{ modules, sources }` composition are in `doc/features.md` |
| `.register(registration)` | Register a prepared provider, such as `provideRepository(T)` of `@putnami/database` |
| `.onStop(hook)` | Run a cleanup hook on shutdown |
| `.start()` / `.stop()` | Run the lifecycle (applications only) |

| `endpoint()` | Purpose |
|--------|---------|
| `.params(schema)` | Path parameters, coerced from strings |
| `.headers(schema)` | Typed request headers |
| `.query(schema)` | Query string parameters, coerced from strings |
| `.body(schema, options?)` | Request body: JSON by default, form-encoded with `{ contentType: 'application/x-www-form-urlencoded' }` |
| `.body(Binary({ mediaType?, maxBytes }))` | Raw bounded bytes; `await ctx.body()` returns a `Uint8Array` |
| `.body(BinaryStream({ maxBytes }))` | Raw bounded upload; `await ctx.body()` returns a `ReadableStream<Uint8Array>` |
| `.returns(schema)` | Success schema: OpenAPI 200 and dev-mode validation; `Stream(T)` for a stream |
| `.returns(Binary({ mediaType?, maxBytes }))` | Raw bytes: return `new HttpResponse(bytes, { status, headers: { 'Content-Type': mediaType } })`; a returned `Uint8Array` would take the JSON path |
| `.returns(BinaryStream({ maxBytes }))` | Bounded raw response: return `new HttpResponse(reader, { headers: { 'Content-Type': concreteType } })` |
| `.response(status, ...)` | Another documented status |
| `.throws(status, desc, schema?)` | Documented error response |
| `.mayThrow(...codes)` | Stable framework error codes the operation may answer |
| `.mayThrowWith(code, { retryable })` | A stable error code, and whether generated clients may retry it |
| `.mayThrowDetails(code, schema)` | A stable error code and its typed `details` |
| `ctx.error(status, body)` / `.problemDetails()` | Answer a `.throws()` status, typed by its schema / RFC 9457 errors (app-wide: `http({ problemDetails: true })`) |
| `.description(text)` | OpenAPI operation description |
| `.secure(options \| guard)` | Authentication and authorization (`roles`, `scopes`, `optional`, …) |
| `.client(policy)` | Generated-client policy of the operation ([client contract](doc/client-contract.md)) |
| `.cors(options)` / `.rateLimit(options)` / `.cache(options)` | CORS, rate limiting, response caching |
| `.inject(tokens)` | DI injection, resolved on `ctx.deps` |
| `.subprotocol(token)` | A provider-owned WebSocket wire on a bidirectional stream ([WebSockets](doc/websockets.md)) |
| `.minimal()` / `.csrfExempt(exempt?)` | Fast lane without the default middleware / CSRF exemption for token-authenticated routes |
| `.handle(handler)` | **Required, last**: the route handler |

## Canonical example

```ts
// src/main.ts
import { api, application, http, logger } from '@putnami/application';

export const app = () => application().use(http()).use(logger()).use(api());
```

```ts
// src/api/users/[id]/get.ts -> GET /users/:id
import { endpoint, Uuid } from '@putnami/application';
import { NotFoundException } from '@putnami/runtime';

class UserService {
  async find(id: string) {
    return id ? { id, name: 'Ada' } : undefined;
  }
}

export default endpoint()
  .params({ id: Uuid })
  .returns({ id: String, name: String })
  .secure({ roles: ['admin'] })
  .inject({ users: UserService })
  .handle(async (ctx) => {
    const user = await ctx.deps.users.find(ctx.params.id);
    if (!user) throw new NotFoundException(`user ${ctx.params.id}`);
    return user;
  });
```

A handler with nothing to declare is `endpoint((ctx) => ({ status: 'ok' }))`.

## Handler context

Without `.inject()`: `endpoint().handle((ctx) => ...)`
With `.inject()`: `endpoint().inject({ users: UserService }).handle((ctx) => ctx.deps.users)`

An endpoint handler has this one shape: the resolved deps live on `ctx.deps`.
A `loader()` or `action()` handler of `@putnami/web` instead takes the deps
first: `loader().inject({ posts: PostService }).handle((deps, ctx) => ...)`.

| Member | Value |
|--------|-------|
| `ctx.params` | Typed path parameters |
| `ctx.queryParams()` | Typed query parameters |
| `await ctx.body()` | Typed, validated request body |
| `ctx.deps` | Injected providers |
| `ctx.user` | Authenticated identity, when `.secure()` resolved one |
| `ctx.req` | Raw HTTP request |
| `json(data, init?)` / `redirect(url, status?)` | Response helpers, imported from `@putnami/application` (`return json(item, { status: 201 })`) |
| `ctx.send(message)` / `ctx.messages()` / `ctx.signal` | Streams ([WebSockets and SSE](doc/websockets.md)) |

### What an endpoint answers

- An object or array: 200, serialized for the `Accept` header (JSON by default).
- A string: 200 `text/plain`. An `HttpResponse`: sent as is.
- `undefined`: 204 No Content, or the status set on `ctx.statusCode` when it
  is not 200.
- A thrown `HttpException` (`NotFoundException`, …): its status and message.
- A JSON body that does not parse: 400 Bad Request, as soon as the handler or
  `.body()` validation reads it.
- An `Accept` type the endpoint cannot serialize: 406 Not Acceptable.

A raw `http()` route (`httpPlugin.get(...)`) differs: `undefined` lets the next
matching route answer, and 404 when none does.

### Schema types

| Kind | Types |
|------|-------|
| Primitives | `String`, `Number`, `Boolean` |
| Constrained | `Uuid`, `Email`, `Int`, `Url`, `DateIso`, `Min(n)`, `Max(n)`, `MinLength(n)`, `MaxLength(n)`, `Pattern(regex)` |
| Combinators | `Optional(T)`, `ArrayOf(T)`, `Default(T, value)`, `OneOf(...values)`, `Desc(text, T)` |
| Nested | `{ address: { street: String, city: String } }` |
| Shared | `schema({ name: String, email: Email })` and `InferSchema<typeof MySchema>` |
| Standard Schema | A Zod, Valibot or other Standard Schema validator in `.params()`, `.query()`, `.body()` or `.returns()`; params and query reach it as strings (`doc/standard-schema.md`) |

## File-based routing

API routes live in `src/api/`, one file per HTTP method, each exporting a
default `endpoint()`. Routes mount at the root: the `api` folder name is not a
URL prefix. Use `api({ prefix: '/api' })` or `module().path('/api')` for one.

```
src/api/
  health/get.ts           -> GET  /health
  users/post.ts           -> POST /users
  users/[id]/get.ts       -> GET  /users/:id
  items/route.ts          -> named exports GET, POST, PUT, DELETE
```

## Dependency injection

```ts
import { application, composeModules, module } from '@putnami/application';

class Database {}
class AuthService {}
class TokenValidator {}

const authModule = module('auth')
  .require(Database)                                    // the parent provides it
  .provide(AuthService, { deps: [Database] })           // public by default
  .provide(TokenValidator, { visibility: 'private' });  // module-internal

application().provide(Database).use(authModule);

// Feature modules of one domain that satisfy each other's require():
export const auth = composeModules([authModule], { name: 'auth.server' });
```

| Provider option | Default | Description |
|--------|---------|-------------|
| `deps` | `[]` | Constructor dependencies |
| `scope` | `'singleton'` | `'singleton'` or `'scoped'` (per request) |
| `visibility` | `'public'` | `'public'` or `'private'` (module-internal) |
| `tags` | `[]` | Tags for multi-resolution with `list()` |
| `onClose` | — | Cleanup hook on shutdown |
| `lazy` | `false` | Defer instantiation until first access |
| `dynamic` | `false` | Allow runtime refresh with `context.refresh()` |

A factory registers a value: `.provide(DbUrl, () => process.env.DB_URL)`.

## Configuration

`conf/.env.yaml`, overlaid by `conf/.env.<env>.yaml` and the gitignored
`conf/.env.local.yaml`; environment variables win. Typed blocks come from
`@putnami/runtime`: `Config('app', { port: Int, debug: Optional(Boolean) })`.
A compiled binary or image embeds the committed `conf/` files, never a secrets
file: pass secrets with environment variables. The config system is
`@putnami/runtime`'s `doc/configuration.md`; plugin options are this
package's `doc/configuration.md`.

## Lifecycle and plugins

`generate()` → `postGenerate()` → `warmup()` → `migrate()` → `start()` →
`startupCompleted()` → `stop()`. Every hook is optional on a plugin.

Once every plugin `start()` resolved, the application calls each
`startupCompleted()`, then logs `🤖 ready` with its `putnami.ready` readiness
claim; `/readyz` answers ready only after that. A rejected `start()` stops what
it started and re-throws. Keep `app()` evaluable without deploy-time values: the
build evaluates it to find the routes, so read a secret through a `Config`
block and require it when the application starts, for example in a plugin
`warmup`.

Built-in plugins: `http()`, `api()`, `logger()`, `config()`, `openapi()`,
`grpc()`, `proto()`, `platform()`, `oAuth2()`, `telemetry()`. With `OTEL_EXPORTER_OTLP_ENDPOINT`
set, telemetry is on without `telemetry()` (`OTEL_SDK_DISABLED=true` turns it
off); see `doc/telemetry.md`.

## Testing

```ts
import { expect } from 'bun:test';
import { api } from '@putnami/application';
import { createTestApp } from '@putnami/application/testing';

class UserService {}

const app = await createTestApp({
  configure: (application) => application.provide(UserService).use(api()),
});
const res = await app.fetch('/users');
expect(res.status).toBe(200);
```

## Where the rest is

| Topic | Page |
|-------|------|
| Full builder reference | `doc/endpoint-builder.md` |
| Standard Schema validators: what they receive, the published JSON Schema, limits | `doc/standard-schema.md` |
| Routing conventions, `route.ts`, prefixes | `doc/file-based-routing.md` |
| Features: `.feature()` composition, `proves` | `doc/features.md` |
| Generated-client contract: `api({ client })`, `.client(policy)`, transports, resume, SSE continuation, external routes, OpenAPI documents | `doc/client-contract.md` |
| WebSocket and SSE streams, first-party service streams, provider-owned wires | `doc/websockets.md` |
| Connect and gRPC, the Connect facts this provider is held to | `doc/proto-grpc.md` |
| Auth guards, CORS, rate limiting | `doc/security.md` |
| Sessions, OAuth2 | `doc/sessions.md`, `doc/oauth.md` |
| Plugin lifecycle and custom plugins | `doc/plugins.md` |
| Telemetry | `doc/telemetry.md` |
| Test utilities | `doc/testing.md` |
| `bun test` without the CLI: `createTestApp` generates stale pages, the lock | `doc/testing.md` |
| `putnami-generate`: the generate step with Bun alone, without the CLI | `doc/generate.md` |
| `putnami-dev` (`bun dev`): serve in development and regenerate on change, without the CLI; a start without generated routes fails | `doc/dev.md` |
| `putnami-build`: the production executable and its image with Bun alone | `doc/build.md` |
| Plugin and build-producer authoring: capability contributions, generated loaders, build hooks, the event trace convention | [doc/contributing/authoring.md](doc/contributing/authoring.md), in the repository |

## Maintained contract

This public package is `stable` in the workspace [support
catalog](../../../putnami.support.json). Its behavior is defined by the
[application-lifecycle](specs/application-lifecycle.json),
[server-streams](specs/server-streams.json) and
[api-contracts](specs/api-contracts.json) specifications and the ADRs under
`doc/adr/`. `build()` never opens a runtime resource and `start()` never
generates a file. Before v1.0, follow the workspace
[migration-based compatibility policy](../../../RELEASE.md).
