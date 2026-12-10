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
| `.feature(definition, composition?)` | Declare the product outcome the module implements (`doc/features.md`) |
| `.register(registration)` | Register a prepared provider, such as `provideRepository(T)` of `@putnami/database` |
| `.onStop(hook)` | Run a cleanup hook on shutdown |
| `.start()` / `.stop()` / `.schedule()` | Lifecycle, cron jobs (`doc/scheduled-jobs.md`); applications only |

| `endpoint()` | Purpose |
|--------|---------|
| `.params(schema)` | Path parameters, coerced from strings |
| `.headers(schema)` | Typed request headers |
| `.cookies(schema, { signed? })` | Typed, optionally signed cookies |
| `.query(schema)` | Query string parameters, coerced from strings |
| `.body(schema, options?)` | Request body: JSON, form-encoded, or multipart with `File()` fields (`doc/endpoint-builder.md`) |
| `.body(Binary({ mediaType?, maxBytes }))` | Raw bounded bytes; `await ctx.body()` returns a `Uint8Array` |
| `.body(BinaryStream({ maxBytes }))` | Raw bounded upload; `await ctx.body()` returns a `ReadableStream<Uint8Array>` |
| `.returns(schema)` | Success schema: OpenAPI 200 and dev-mode validation; `Stream(T)` for a stream |
| `.returns(Binary({ mediaType?, maxBytes }))` | Raw bytes: return an `HttpResponse` with its `Content-Type`; a returned `Uint8Array` takes the JSON path |
| `.returns(BinaryStream({ maxBytes }))` | Bounded raw response: an `HttpResponse` over a reader, with its `Content-Type` |
| `.response(status, ...)` | Another documented status |
| `.throws(status, desc, schema?)` | Documented error response |
| `.mayThrow(...codes)` | Stable framework error codes the operation may answer |
| `.mayThrowWith(code, { retryable })` | A stable error code, and whether clients may retry it |
| `.mayThrowDetails(code, schema)` | A stable error code and its typed `details` |
| `ctx.error(status, body)` / `.problemDetails()` | Answer a `.throws()` status, typed by its schema / RFC 9457 errors (app-wide: `http({ problemDetails: true })`) |
| `.description(text)` | OpenAPI operation description |
| `.secure(options \| guard)` | Authentication and authorization (`roles`, `scopes`, `optional`, …) |
| `.client(policy)` | Generated-client policy of the operation ([client contract](doc/client-contract.md)) |
| `.cors()` / `.rateLimit()` / `.cache()` / `.use(...mw)` | CORS, rate limit, caching; route-only middleware, in order |
| `.inject(tokens)` | DI injection, resolved on `ctx.deps` |
| `.subprotocol(token)` | A provider-owned WebSocket wire on a bidirectional stream ([WebSockets](doc/websockets.md)) |
| `.minimal()` / `.csrfExempt(exempt?)` / `.maxBodySize(bytes)` | Fast lane, no default middleware / CSRF exemption for token auth / own body limit |
| `.handle(handler)` | **Required, last**: the route handler |

## Canonical example

```ts
// src/main.ts
import { api, application, http, logger } from '@putnami/application';

export const app = () => application().use(http()).use(logger()).use(api());
```

```ts
// src/api/users/[id]/get.ts -> GET /users/:id
import { endpoint, NotFoundException, Uuid } from '@putnami/application';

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

## Handler context

An endpoint handler takes one `ctx`, its deps on `ctx.deps`:
`endpoint().inject({ users: UserService }).handle((ctx) => ctx.deps.users)`. A
`loader()` or `action()` of `@putnami/web` takes the deps first:
`loader().inject({ posts: PostService }).handle((deps, ctx) => ...)`.

| Member | Value |
|--------|-------|
| `ctx.params` | Path parameters, always set |
| `ctx.queryParams()` | Typed query parameters |
| `await ctx.body()` | Typed, validated request body |
| `ctx.deps` | Injected providers |
| `ctx.user` | Authenticated identity, when `.secure()` resolved one |
| `ctx.req` | Raw HTTP request |
| `json(data, init?)`, `badRequest(body?)`, `notFound(body?)`, `redirect(url)` | Response helpers: `return json(item, { status: 201 })` |
| `ctx.send(message)` / `ctx.messages()` / `ctx.signal` | Streams ([WebSockets and SSE](doc/websockets.md)) |
| `ctx.defer(fn)` | Run `fn` once the response is handed to the server ([deferred work](doc/http-server.md#deferred-work)) |

A handler may write any string key on `ctx` except `handleEvent`, which the
framework reserves: the context listens to its client's signal through it.

### What an endpoint answers

- An object or array: 200, serialized for the `Accept` header (JSON by default).
- A string: 200 `text/plain`. An `HttpResponse`: sent as is.
- `undefined`: 204 No Content, or `ctx.statusCode` when set to another status.
- A thrown `HttpException` (`BadRequestException`, …, from `@putnami/application`): its status.
- A body that does not parse or fails its schema (`Constrained(MinLength(1), MaxLength(80))`): 400.
- An `Accept` type it cannot serialize: 406 Not Acceptable.

A plain-text health check is `src/api/health/get.ts` exporting
`endpoint(() => 'ok')`; `platform()` adds `/livez`, `/readyz`, `/healthz` and
`/version`, in JSON (`doc/health.md`).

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
| Standard Schema | A Zod, Valibot or other validator in any slot; non-body inputs reach it as strings (`doc/standard-schema.md`) |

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
  .require(Database) // the parent provides it
  .provide(AuthService, { deps: [Database] }) // public by default
  .provide(TokenValidator, { visibility: 'private' }); // module-internal

application().provide(Database).use(authModule);

// Feature modules of one domain that satisfy each other's require():
export const auth = composeModules([authModule], { name: 'auth.server' });
```

Provider options: `deps`, `scope` (default `'singleton'`, or `'scoped'`: one per
request), `visibility` (`'public'`, or `'private'` to the module), `tags` (for
`list()`), `onClose`, `lazy` and `dynamic` (`@putnami/runtime`).
A factory registers a value: `.provide(DbUrl, () => process.env.DB_URL)`.

## Presets and request context

A preset, a function returning a fresh builder (one records each call), shares
options; a scoped provider with a synchronous factory, read by `.inject()`,
carries request data. App middleware types no `ctx` member beyond
`ctx.user`.

```ts
import { application, endpoint, type HttpRequestContext } from '@putnami/application';
import { useContext } from '@putnami/runtime';

class Tenant {
  constructor(readonly id: string) {}
}
const tenantOf = () => new Tenant(useContext<HttpRequestContext>().req.headers.get('x-tenant') ?? '');
export const app = () => application().provide(Tenant, tenantOf, { scope: 'scoped' });

const authed = () => endpoint().secure().inject({ tenant: Tenant });
export default authed().handle((ctx) => ctx.deps.tenant.id);
```

## Configuration

`conf/.env.yaml`, overlaid by `conf/.env.<env>.yaml` and the gitignored
`conf/.env.local.yaml`; environment variables win. Typed blocks come from
`@putnami/runtime`: `Config('app', { port: Int, debug: Optional(Boolean) })`.
The HTTP port is `PORT`, else `putnami.port`, 3000 by default.
A compiled binary or image embeds the committed `conf/` files, never a secrets
file: pass secrets with environment variables. The config system is
`@putnami/runtime`'s `doc/configuration.md`; plugin options are this
package's `doc/configuration.md`.

## Lifecycle and plugins

`generate()` → `postGenerate()` → `warmup()` → `migrate()` → `start()` →
`startupCompleted()` → `stop()`. Every hook is optional.

Once every `start()` resolved, each `startupCompleted()` runs, then `🤖 ready` logs
its `putnami.ready` claim and `/readyz` turns ready. A rejected `start()` stops
what it started and re-throws. Keep `app()` evaluable without deploy-time values: the
build evaluates it to find the routes, so read a secret through a `Config`
block and require it when the application starts, e.g. in a plugin `warmup`.

Built-in plugins: `http()`, `api()`, `logger()`, `config()`, `openapi()`,
`grpc()`, `proto()`, `platform()`, `oAuth2()`, `telemetry()`. With `OTEL_EXPORTER_OTLP_ENDPOINT`
set, telemetry is on (`OTEL_SDK_DISABLED=true` turns it off). `tracedFetch` is
`fetch` that traces the call; see `doc/telemetry.md`.

## Testing

`await createTestApp({ app })`, from `@putnami/application/testing`, starts the
`app` of `src/main.ts` on a free port, migrations applied; call its
`fetch('/users')`, then `stop()`. `provision()` of `@putnami/database`, awaited
first, gives it an isolated, migrated database. `submitForm(path, fields)`
posts a form as a browser does (`doc/testing.md`).

## Where the rest is

| Topic | Page |
|-------|------|
| Full builder reference | `doc/endpoint-builder.md` |
| Standard Schema validators | `doc/standard-schema.md` |
| Routing conventions, `route.ts`, prefixes | `doc/file-based-routing.md` |
| Features: `.feature()` composition, `proves` | `doc/features.md` |
| Generated-client contract, transports, OpenAPI documents | `doc/client-contract.md` |
| WebSocket and SSE streams | `doc/websockets.md` |
| Connect and gRPC, the Connect facts this provider is held to | `doc/proto-grpc.md` |
| Auth guards, CORS, rate limiting | `doc/security.md` |
| Sessions, OAuth2 | `doc/sessions.md`, `doc/oauth.md` |
| Plugin lifecycle and custom plugins | `doc/plugins.md` |
| Telemetry | `doc/telemetry.md` |
| Test utilities, `bun test` without the CLI | `doc/testing.md` |
| `putnami-generate`: the generate step without the CLI | `doc/generate.md` |
| `putnami-dev` (`bun dev`): serve in development without the CLI | `doc/dev.md` |
| `putnami-build`: the production executable and its image with Bun alone | `doc/build.md` |
| Plugin and build-producer authoring | [doc/contributing/authoring.md](doc/contributing/authoring.md) |

## Maintained contract

This public package is `stable` in the workspace [support
catalog](../../../putnami.support.json). Its behavior is defined by the
[application-lifecycle](specs/application-lifecycle.json),
[server-streams](specs/server-streams.json) and
[api-contracts](specs/api-contracts.json) specifications and the ADRs under
`doc/adr/`. `build()` never opens a runtime resource and `start()` never
generates a file. Before v1.0, follow the workspace
[migration-based compatibility policy](../../../RELEASE.md).
