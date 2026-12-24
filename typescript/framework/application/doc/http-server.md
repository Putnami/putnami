# HTTP Server

Complete guide to HTTP routing, middleware, and request handling.

## Overview

The HTTP plugin provides a powerful HTTP server with routing, middleware, and request/response handling built on Bun's native server.

## Basic Setup

```typescript
import { application, http, HttpPlugin } from '@putnami/application';

const app = application()
  .use(http({ port: 3000 }))
  .run(async () => {
    const httpPlugin = app.getPlugin(HttpPlugin);
    
    httpPlugin.get('/hello', () => {
      return { message: 'Hello, World!' };
    });
  });

await app.start();
```

## Route Registration

### HTTP Methods

Register routes for different HTTP methods:

```typescript
const httpPlugin = app.getPlugin(HttpPlugin);

httpPlugin.get('/users', () => ({ users: [] }));
httpPlugin.post('/users', async (ctx) => {
  const body = await ctx.body();
  return { created: body };
});
httpPlugin.put('/users/[id]', async (ctx) => {
  const id = ctx.params['id'];
  return { updated: id };
});
httpPlugin.delete('/users/[id]', async (ctx) => {
  const id = ctx.params['id'];
  return { deleted: id };
});
httpPlugin.patch('/users/[id]', async (ctx) => {
  const id = ctx.params['id'];
  return { patched: id };
});
```

### Generic Route Method

Use `route()` for any HTTP method:

```typescript
httpPlugin.route('GET', '/custom', handler);
httpPlugin.route('POST', '/custom', handler);
httpPlugin.route('OPTIONS', '/custom', handler);
```

### Route Matching

Bun's own router matches a `GET`, `POST`, `PUT`, `PATCH` or `DELETE` route
whose pattern holds only static segments, whole-segment parameters and a
final `*`. The request then runs the same middleware and handler as any
other, and answers as the framework's router would answer it, but for the
typed parameters below. Where several
patterns match a path, Bun picks by the first segment where they differ, a
static segment before a parameter before a `*`; the framework's router ranks
them the same way (see "Content negotiation" below), then by `Accept`, and
falls through to the next match when a handler answers nothing. So a route Bun matches hands the request to the framework's router
whenever another route may also match its path: `/tasks/stats` beside
`/tasks/[id]` runs the framework's whole match on its path, fallthrough
included, and `/tasks/[id]` serves `/tasks/1` alone. A `*` route reads the
rest of its path from the URL, as the framework's router reads it. A server
with rewrites runs them first on each request Bun matches, and hands a
rewritten request to the framework's router.

The framework's router matches everything else:

- `HEAD`, `OPTIONS` and the 405 answer at the path of such a route, unless
  Bun answers them (below), and the 404 answer;
- every route of a method that has an optional or suffixed pattern, or a `*`
  before the end;
- a route whose path a `native()` route may share;
- a request whose parameter Bun reads another way than its URL (a `.` or
  `..` parameter, a backslash, a `#`, an escape that does not decode), unless
  the endpoint's schema types the parameter as a `Uuid`, a number or a
  boolean, which refuses such a value with a 400. Bun sends every other
  spelling of a path, such as a leading `//`, to the framework's router.

Bun's table also answers `HEAD`, `OPTIONS` and a method the path does not
serve at the path of a route Bun matches, with no middleware chain, when no
other pattern of any method can match that path, the server has no rewrite,
no route serves that method there, and no middleware but the security headers acts on those
requests: `OPTIONS` is 204 with `Allow` and the security headers, a wrong
`GET`, `POST`, `PUT`, `PATCH` or `DELETE` is 405 with `Allow`, and `HEAD`
runs the `GET` route's compiled function and strips its answer's body. The
answers are those of the pipeline. The request log, CORS, CSRF tokens,
telemetry, compression, the origin guard on an unsafe method, or any
middleware that declares no route scope keeps those requests on the
pipeline, as does a `GET` route with `headMeta`; `platform()` keeps a
wrong `GET` on the pipeline at a path that may match one of its probe
routes. A
generated route (below) hands `HEAD` to the pipeline. A route registered after start takes these answers out of Bun's
table. The `debug` list of compiled routes names them (`methodAnswered`).

The pages of a React application, `api()` stream and WebSocket routes and
gRPC calls stay on the framework's router. Wrap a handler in `servedByFetch`
to keep it there too:

```typescript
import { servedByFetch } from '@putnami/application';

httpPlugin.get('/legacy/[id]', servedByFetch((ctx) => ({ id: ctx.params['id'] })));
```

A route Bun matches is compiled at start when every middleware acting on it
is one of the framework's built-ins (telemetry, security headers, origin guard,
logger, platform probes): its middlewares then run in one continuation, and a handler
that answers at once is answered without a promise. Any other middleware on
the route (one added with `use()`, CSRF, rate limiting, an asynchronous
session store) keeps it on the middleware chain, with the same answers. At
the `debug` log level, the server lists at start which routes are compiled
and, for each other one, the middleware that keeps it on the chain. A
compiled route with no middleware and no `requestTimeoutMs` makes its
Response in the continuation of its handler: an asynchronous handler adds one
promise to its own.

## Automatic HTTP Methods

The HTTP plugin automatically handles `HEAD`, `OPTIONS`, and (optionally) `TRACE` requests without requiring explicit route registration. This behaviour is enabled by default and can be configured or globally disabled.

### Configuration

```typescript
http({
  port: 3000,
  httpMethods: {
    head: true,      // default — derive HEAD from GET handlers
    options: true,   // default — respond with Allow header
    trace: false,    // default — disabled for security
  },
})
```

Pass `false` to disable all automatic methods:

```typescript
http({ port: 3000, httpMethods: false })
```

### HEAD

When a `HEAD` request matches a path that has a `GET` handler, the framework returns the status line and headers without the body.

**Static and cached content** — Routes registered with pre-computed `headMeta` (e.g. static files) skip handler execution entirely. The response is built from known metadata: `Content-Type`, `Content-Length`, `Last-Modified`, `ETag`, `Cache-Control`, `Content-Encoding`, and `Vary`. This also handles `If-None-Match` → `304 Not Modified` without touching the file body.

**Dynamic content** — When no `headMeta` is available, the framework executes the full GET handler and middleware chain so dynamic headers like `Content-Length` are computed, then strips the response body.

If you register an explicit `HEAD` route, it takes precedence over the automatic behaviour.

#### Custom HEAD metadata

Provide a `headMeta` callback in `RouteOptions` to short-circuit HEAD requests:

```typescript
httpPlugin.route('GET', '/data', handler, {
  headMeta: (ctx) => {
    if (ctx.headers.get('If-None-Match') === etag) {
      return new HttpResponse(undefined, { status: 304, headers: { ETag: etag } });
    }
    return new HttpResponse(undefined, {
      status: 200,
      headers: {
        'Content-Type': 'application/json',
        'Content-Length': String(size),
        ETag: etag,
        'Cache-Control': 'public, max-age=3600',
      },
    });
  },
});
```

When `headMeta` returns `undefined`, the framework falls back to running the handler.

### OPTIONS

When an `OPTIONS` request arrives for a path that has registered handlers, the framework responds with `204 No Content` and an `Allow` header listing every method available at that path:

```
Allow: DELETE, GET, HEAD, OPTIONS, POST
```

The automatic response cooperates with the CORS middleware: when `CorsMiddleware` is active, it handles preflight `OPTIONS` requests (with an `Origin` header) itself. The auto-`OPTIONS` logic acts as a fallback for non-CORS clients.

### TRACE

`TRACE` is disabled by default because it can enable Cross-Site Tracing (XST) attacks. When explicitly enabled, the framework echoes the received request back as `message/http`. Sensitive headers (`Cookie`, `Authorization`, `Proxy-Authorization`, `Set-Cookie`) are always stripped from the echo to prevent information leaks.

```typescript
// Opt-in
http({ port: 3000, httpMethods: { trace: true } })
```

## Route Parameters

### Path Parameters

Use `[param]` syntax for path parameters:

```typescript
// Single parameter
httpPlugin.get('/users/[id]', (ctx) => {
  const userId = ctx.params['id'];
  return { userId };
});

// Multiple parameters
httpPlugin.get('/users/[userId]/posts/[postId]', (ctx) => {
  const { userId, postId } = ctx.params;
  return { userId, postId };
});
```

A parameter arrives percent-decoded: `/users/a%20b` gives `id` the value
`a b`, and `/users/a%2Fb` the value `a/b`. An escape that does not decode
(`%ZZ`, or bytes that are not UTF-8) stays as written. A catch-all (`*`,
`[...rest]`) stays as written: it is a path, and decoding would merge `%2F`
with `/`.

### Query Parameters

Access query parameters:

```typescript
httpPlugin.get('/search', (ctx) => {
  const query = ctx.queryParams();
  const q = query.get('q') || '';
  const page = query.get('page') || '1';
  
  return { q, page };
});
```

## Request Context

The `HttpRequestContext` provides access to request data:

```typescript
import type { HttpRequestContext } from '@putnami/application';

httpPlugin.get('/example', async (ctx: HttpRequestContext) => {
  // Request object
  const method = ctx.req.method;
  const url = ctx.req.url;
  
  // Parsed data
  const body = await ctx.body<{ name: string }>();
  const query = ctx.queryParams();
  const params = ctx.params;
  
  // Headers
  const headers = ctx.headers;
  const userAgent = ctx.headers.get('user-agent');
  
  // URL helpers
  const path = ctx.path();
  const host = ctx.host();
  const isSecure = ctx.secured();
  
  return { method, path, host };
});
```

The accessors (`body`, `queryParams`, `path`, `query`, `host`, `domain`,
`secured`) are built the first time a request reads them, and keep working
once destructured. A spread of the context (`{ ...ctx }`) copies its own
fields only, so it drops them: pass the context itself, or read the values
you need first.

Bun builds all the request headers on the first read of `ctx.headers`. The
URL accessors read no header, except `secured()` and `domain()` on a plaintext
URL (the `X-Forwarded-Proto` header) and `host()` on a relative URL.

### Context Properties

| Property | Type | Description |
|----------|------|-------------|
| `req` | `Request` | Native Fetch API Request object |
| `params` | `Record<string, string>` | Path parameters, percent-decoded |
| `headers` | `Headers` | Request headers |
| `user` | `Record<string, unknown> \| undefined` | Authenticated user claims (when set by auth middleware) |
| `body<T>()` | `Promise<T>` | Parse the JSON, form or multipart body; a JSON body that does not parse throws a 400 Bad Request |
| `formData()` | `Promise<FormData>` | Parse form data |
| `queryParams()` | `URLSearchParams` | Query parameters |
| `path()` | `string` | URL path without its leading slash and query: `api/heartbeat` for `/api/heartbeat?x=1`, `''` for `/` |
| `host()` | `string` | Request host |
| `secured()` | `boolean` | Is HTTPS? |
| `signal` | `AbortSignal` | Aborts when the request ends: its client left or it passed `requestTimeoutMs` |
| `deadlineAt` | `number \| undefined` | Epoch milliseconds at which the request times out |
| `defer(fn)` | `void` | Run `fn` once the response is handed to the server; see [Deferred work](#deferred-work) |

A handler may write any key on `ctx` except `handleEvent` and the names that
start with an underscore, which the framework uses: the context listens to its
client's signal through `handleEvent`.

### Request timeout

`http({ requestTimeoutMs })` bounds each request. Past it, the server answers
408 and aborts `ctx.signal` with a `TimeoutError`, so the request's work stops:
the queries of the database session store, the calls of a generated client
built without a service binding, and the server render. Pass `ctx.signal` to
your own long waits. The request ends at `deadlineAt`, even when a client call
bound by that deadline stops a moment before the signal aborts. The deadline
holds until the response is sent: a stream that runs on after it is no longer
held to `deadlineAt`, and the timeout no longer aborts its signal.

A handler that stops because its request ended logs and records no error: the
request answers 408. A stop is the signal's own reason, an `AbortError`, a
`TimeoutError`, a `QueryAbortError` or a `ClientCanceledError`, thrown directly
or as a `cause`, and a `ClientDeadlineError` when the request reached its
deadline. Any other error is logged, recorded and passed to `onError` as it
would be during the request, and the request still answers 408.

### Deferred work

`ctx.defer(fn)` hands work to run once the response is handed to the server: an audit record,
a cache eviction, an outgoing call the client should not wait for. A
middleware, an endpoint, and a page `loader()` or `action()` of
`@putnami/web` all reach it on their context.

```typescript
httpPlugin.post('/orders', async (ctx) => {
  const order = await ctx.body<{ id: string }>();
  ctx.defer(async () => {
    await fetch('https://audit.example.com/events', { method: 'POST', body: JSON.stringify(order) });
  });
  return { accepted: true };
});
```

The tasks start once the response is handed to the server, one after the
other in registration order, whatever the response's status. Each runs in the
request's context, so `useLogger()` writes the request's trace and log
context, and before the request's DI scope closes, so its request-scoped
providers are still open. A task that throws or rejects is logged as
`Deferred work failed` and the next one runs; the response is already sent
and does not change. A task deferred while the tasks run joins them; one
deferred once they ran, or once the response went out with nothing deferred
(from a stream, a WebSocket handler or background work), starts at once; such a run
opens a DI scope of its own and closes it after (when no provider is
registered as `scoped`, it reads the one scope every request shares); the
request's scope stays closed. `ctx.defer` keeps working
once destructured.

Deferred work is not bound to the request's end: the context it runs in
(`useContext()`, what the database and the generated clients read) has a
signal of its own that never aborts, and no deadline. A request that answered
408 or lost its client still runs its deferred work to the end. The handler's
own `ctx.signal`, captured in a closure, may have aborted by then: do not pass
it to deferred work.

A graceful stop waits for pending deferred work within the same drain deadline
as in-flight requests (eight seconds), then logs `Deferred work abandoned at
shutdown` once per abandoned run, in that run's context (its request's log
context and trace). A request that defers nothing
pays nothing for it.

The wait for in-flight requests ends once no request and no WebSocket has been
in flight for 40 ms: the server then closes every connection still open, before
it waits for deferred work. A kept-alive connection holds no stop, even one
whose upload the server answered without reading it. An idle connection closes
as the stop begins. On a connection the stop still holds, such as one with a
request head partly received or an upload answered unread, a request whose head
completes within those 40 ms is served; one that completes later is closed
before its handler runs, with no answer.

### Async context

Each request runs inside an async context (`AsyncLocalStorage`): `useContext()`
and `tryContext()` find the request from any code the handler calls, however
deep. `http({ asyncContext: false })` enters no async context of the
application, so a request costs no `AsyncLocalStorage` entry for it (a
generated route whose handler awaits still carries the request to its own
continuations, below). Then `useContext()` throws and
`tryContext()` returns `undefined`, and these stop working:

| Reads the async context | With `asyncContext: false` |
|---|---|
| **`resolve()`, `useContainer()`** | throw: no DI scope |
| **`useLogger()`** | logs without the request's fields |
| **`logger()`, sessions, cookies, OAuth** | do not work |
| **`trace()` spans** | have no parent |
| **Database request abort, request-scoped `UnitOfWork`** | do not see the request |

The handler's `ctx` and an endpoint's `.inject()` still work: they read the
request itself. Build other services once, at module load. Turn it off only
when nothing you use reads the async context.

```typescript
http({ asyncContext: false });
```

### What a switched-off option costs

An option switched off takes its work off the request path: the server
decides once, when it starts, what each request carries. The last column
says what still runs or stays.

| Switched off | Off the request path | Still on it |
|---|---|---|
| `secure: false`, or `securityHeaders: false` and `originGuard: false` | their middlewares: a route Bun matches runs no form for them | nothing |
| `httpMethods: false` | the HEAD, OPTIONS, TRACE and 405 middleware | nothing |
| `requestTimeoutMs: 0` | the deadline queue entry, the answer it settles, and their fields on the context | `ctx.deadlineAt`, `undefined`, and one flag read per response |
| `maxBodySizeBytes: 0` | the `Content-Length` read and the body bound | a few comparisons on a write request |
| `contentNegotiation: false` | the `Accept` read | nothing |
| `asyncContext: false` | the `AsyncLocalStorage` entry | on a generated route whose handler awaits, a context the framework keeps for the generated routes' continuations, which only they read, entered while the route attaches them |
| no `logger()` | the request log middleware | two context fields of the deferred log context |
| `sql({ requestAbort: false })` | the context read of each query; with `requestTimeoutMs: 0` (`http()` bounds requests by default) and no other plugin that follows the requests, the client sweep entry and its fields on the context | nothing |
| no request-scoped provider resolved | the request's DI scope, built on the first resolve only | nothing |
| no provider registered as `scoped` (`sql()` without `unitOfWork`, say) | the request's own DI scope: a request that resolves shares one scope, built once, which nothing closes | nothing |

A plugin of the `@putnami/*` packages that holds abort listeners on the
requests follows them, as `sql()` does (see the plugins guide): the server
then builds each request context with the shared client
sweep's entry. A request deadline needs that entry too, so a request carries
neither the sweep entry nor the deadline state only when no deadline bounds it
and nothing follows it. A listener added on such a request listens to the
client's signal itself.

### What each default costs

The request-cpu bench measures each default of `http()` and `logger()` with
`--ablation`: the server with every default against the same server with one
option off, round by round, with a second copy of the default server as the
A/A reference (see the bench's README). Each cell gives what the option adds
per request: server CPU time, from 8 rounds of 8 s, and bytes allocated, from
the allocation pass of 5 rounds. Bold values are read: an option's cost lies
outside the A/A band and its own interval; a total, outside its own interval.
Bytes were measured on the framework of main at `8acc7e224`, with the bench as
this table was added: 4 CPUs (Intel Xeon @ 2.30GHz), Bun 1.4.5, generated
routes, plain HTTP, the default `info` log level. wrk drives health, get and
list; the bench's own load process drives insert. The last two rows' bytes
were measured again once the request log read the native answer, at
`ee6c6e11f`, with the bench's own load process on every route. The CPU column
of every row comes from one run at `3bf086b14`, on the same host under a load1
of 3.3 to 8.2, with a fresh server of each configuration each round; the `no-op`
row's bytes, at `a1a0fb8a1`.

| Option off | What it brings | health | get | list | insert |
|---|---|---|---|---|---|
| A/A band | | ±2.8 µs, ±12 B | ±12.2 µs, ±72 B | ±21.8 µs, ±95 B | ±9.6 µs, ±69 B |
| `securityHeaders: false` | the security headers of each answer | +0.3 µs, **+24 B** | −0.7 µs, +42 B | −1.0 µs, −83 B | +1.5 µs, +63 B |
| `strictTransportSecurity: false` | HSTS on secured requests | −0.1 µs, **+22 B** | +0.6 µs, +34 B | +2.0 µs, +2 B | −4.0 µs, +65 B |
| `originGuard: false` | the cross-site request guard | +0.7 µs, +7 B | −0.6 µs, −34 B | −3.3 µs, **−116 B** | −4.4 µs, +21 B |
| `httpMethods: false` | HEAD from the GET handler, OPTIONS with `Allow` | −0.6 µs, +3 B | −0.7 µs, +28 B | −3.8 µs, −69 B | −2.3 µs, +5 B |
| `requestTimeoutMs: 0` | the request deadline | −0.6 µs, −4 B | +0.8 µs, **+99 B** | +6.0 µs, +31 B | −3.7 µs, **+133 B** |
| `maxBodySizeBytes: 0` | the body bound | −0.2 µs, −1 B | +1.0 µs, +25 B | −1.0 µs, −9 B | −4.6 µs, **+173 B** |
| `contentNegotiation: false` | the answer in the format `Accept` asks | +0.5 µs, +10 B | +0.0 µs, +19 B | −6.8 µs, −33 B | −5.5 µs, +40 B |
| `asyncContext: false` | `useContext()` and the request fields of logs, spans and queries | −0.7 µs, +6 B | +0.4 µs, **−251 B** | −7.7 µs, **−159 B** | −2.0 µs, **+126 B** |
| `http2: false` | cleartext HTTP/2 on the same port, for Connect clients | +0.5 µs, +4 B | +0.7 µs, −4 B | +1.9 µs, −29 B | −2.5 µs, −9 B |
| no `logger()` | the request log | −0.6 µs, **+65 B** | −1.5 µs, **+88 B** | −0.5 µs, +93 B | −2.5 µs, **+153 B** |
| every option above but `asyncContext` and `http2` (`bare`) | | **+1.8 µs**, **+136 B** | **+1.8 µs**, **+521 B** | +5.0 µs, **+369 B** | +2.0 µs, **+526 B** |
| nothing (`no-op`, the negative control) | | +0.1 µs, −1 B | −1.5 µs, −20 B | +3.7 µs, +72 B | −3.1 µs, +53 B |

`bare` over a plain `Bun.serve()` handler doing the same work adds +1.3 µs
and **−47 B** on health, **+4.8 µs** and **+1239 B** on get, **+19.5 µs** and
**+3751 B** on list, **+8.4 µs** and **+3366 B** on insert.

- **Request log.** The request log reads only the status of an answer, so a
  generated route answers a JSON value with the native `Response.json()`
  under `logger()` as without it. Before it did, the answer went through
  `HttpResponse.json()`, a `JSON.stringify` per request and a string the
  size of the body: +3816 B on the 20 rows of list, which the row above now
  gives as +93 B, within the A/A band. What remains is what its hooks do on
  each request: the start time and the `http` log field. At the `info` level the request log writes no record for a request that
  succeeds.
- **Security headers.** On plain HTTP, HSTS is not sent, but each answer
  checks the scheme of the request, which reads its URL and its
  `X-Forwarded-Proto` header: 22 of the 24 B the headers add on health.
- **Request deadline.** Each request on a route that awaits holds its answer
  in the deadline, takes a deadline queue entry and records its arrival.
- **Body bound.** Each write request reads its `Content-Length` header, and
  its body read awaited the bound's check, which read it again. The read now
  skips that check when the bound found the declared length within the
  limit: on insert, `default` over `no-bound` falls within the A/A band.
- **Async context.** When this table was measured, a generated route for an
  asynchronous handler built its continuations for each request with async
  context off, and held its deadline through a promise chain of its own; on,
  it shares them per route and reads the request from the async context: get
  and list allocated less with it. Off, a route held to its deadline now
  settles it from its continuations, with no chain of its own, and those
  continuations are shared per route too: the route carries the request for
  them through `rt.carry`. Measured again at `4b4c60cae` (5 rounds, the
  allocation pass alone, 4 CPUs, Intel Xeon @ 2.10GHz, Bun 1.4.5), get
  allocated 4737 B per request off against 4815 B on, lower in every round,
  and list 15256 B against 15473 B. On insert, async context adds 126 B,
  a cause not identified. `logger()` does not work without it, so
  that row measures the server, not a working request log.
- **CPU reads.** The bench sends no `Accept` header, so health is answered
  from a response built at start, before any context: neither the deadline
  nor the async context runs there. A server process keeps a CPU offset of
  its own for its whole life, drawn at its start, about 0.3 µs on health: in
  a run that kept one server per configuration, it read as a cost of
  whichever server drew high, the default server's among them. The bench now
  starts a fresh server of each configuration each round, so the offset falls
  within the A/A band and each cost's interval instead. The `no-op` row is
  the default server under another name: it reads within noise on every
  route, as a cost that is not there should. The A/A band is the default
  server against its twin; in this run the twins read apart on insert,
  −6.3 ± 3.3 µs, while `plain` against its own twin read within noise on
  every route, so the insert CPU column is not resolved. No single option
  reads a CPU cost on any route, and none reads a saving: on this host, each
  option's CPU
  cost lies below what 8 rounds resolve, the options together read on health
  and get, and only the bytes tell the options apart. The `originGuard` bytes
  on list, −116 B, have no identified cause.

### Generated routes

An endpoint Bun matches is served by one plain TypeScript function,
generated for the shape of the server: its options, the forms of the
middlewares acting on each route, and the routes.

`putnami build` and `putnami generate` write the module from the project's
source: the plugins warm up, reaching no external system (see the plugins
guide), and the server compiles its routes, without serving a request, and
the build writes `.gen/src/http/routes.gen.ts`, only when its bytes change. A
built application serves the module its build wrote, without any option; a
compiled executable or image carries it with the other generated modules and
reads nothing from `.gen`. A plugin whose warmup cannot run at build, because
it needs a deploy-time value, leaves the build without a module: the build
goes on and logs why. Of several servers, the one with `http({ routes: true })`
serves the build's routes; with none set, each serves its compiled routes. A
server a plugin creates in its own warmup, with no `http()` in the source,
serves its compiled routes.

The build writes the module from the shape its warmup gives, and, when that
shape runs no telemetry, the module carries a second shape: the same server
once telemetry is switched on at start, by the environment
(`OTEL_EXPORTER_OTLP_ENDPOINT`, as Putnami Cloud starts a workload) or by the
deployed configuration of `telemetry()` in the source, whose routes run
`telemetry()`'s form in their own lines. Either server serves its generated
routes.

`http({ routes: false })` serves the compiled routes, and the build writes no
module for that server:

```typescript
import { application, http } from '@putnami/application';

application().use(http({ routes: false }));
```

A module `emitRoutes` wrote from a server's `routeShape()` can also be passed
as it is: `http({ routes })`.

The module holds one function per route, and only the lines of the features
switched on, each naming the option that switched it on:

```typescript
const C3 = rt.contextOf(R3); // the route's context: its constants, written with the request's fields
const ctx = C3(req, server, params); // the one object of the request
return rt.inContext(ctx, run_GET_users_id); // http({ asyncContext }): on
```

A generated route builds its request's context in one pass: it writes the
route's constants (its method, pattern, status, matched handlers and error
answer) with the fields every request writes, and nothing twice. Its query,
its body, its user, its deadline (when none is set) and the route of its log
context are added the first time something writes them, and read
`undefined` until then, so a request that uses none of them carries none.
The contexts of every generated route of a server share one prototype per
context class, which also holds the server's run, so the shapes the code all
routes share sees do not grow with the number of routes. A copy of the context (`{ ...ctx }`) keeps the route's fields, as on a
compiled route. A synchronous
handler is answered with its `Response` at once, with no promise, forms and
body bound included. The answer of an asynchronous handler on a route whose
forms keep no state past the handler, or only one passed flag, goes to
continuations the module builds once per route, so the request builds no
closure for them. With `asyncContext` on, they read the request's context
from the async context. With it off, the route attaches them through
`rt.carry`, which enters a context the framework keeps for them while it
attaches them, and they read the request from it with `rt.carried()`:
`useContext()` and `tryContext()` still read nothing, in them as in the
handler. A route whose
forms keep more state keeps a closure per request. On a route held to its
deadline, its continuations settle the held answer themselves, with no
promise chain of their own.

The module carries the fingerprint of the shape it was generated for. A
server of another shape (another structural option such as `asyncContext`
or `requestTimeoutMs`, another middleware form, or another route) serves its
compiled routes and logs `generated routes not served` with the reason, as
does a server whose build wrote no module: correctness never depends on
generation. The log is a warning when `routes` is set, and an information
otherwise, as a project before its first build has no module. Build again
after a change to the server's options, middlewares or routes.

A route with middleware forms, a request deadline or a body bound runs them
in its own lines, in the order its compiled route runs them: each form's
`passes`, `answer` and `enter` outermost first, then the handler, then each
`leave` innermost first, and a `fail` for an error past the forms inside it.
The answer that waits past `requestTimeoutMs` answers 408, and a body over
`maxBodySizeBytes` (or the route's own limit) answers 413, as on every
compiled path. Where continuations serve an asynchronous handler, whether
built once per route or for each request, they answer the request held to
its deadline (`rt.hold`); any other answer is held by `rt.held`:

```typescript
p0 = F8_0.passes(ctx); // http({ securityHeaders }): passes
return rt.hold(ctx); // http({ requestTimeoutMs }): on, 408 past the deadline
if (depth > 0 && !p0) answer = F8_0.leave(ctx, answer, undefined); // http({ securityHeaders }): leave
```

What generation does not cover: only endpoints Bun matches alone, whose
middlewares all have a compiled form, are generated; any other route, such as
one behind compression, keeps its current path. A `HEAD` request
is handed back to the full request pipeline, and a route whose endpoint
accepts given content types (its `Accept` is matched) to its compiled
negotiation. One server of an application serves the build's routes.
`emitRoutes` refuses a route whose method is not an HTTP token, whose pattern
holds a control character or a line terminator, or whose parameter is not a
name, and `routeShape()` builds the shape the first time it is read.

## Response Handling

### Automatic Response Wrapping

Handlers can return plain values - they're automatically wrapped:

```typescript
// Objects → JSON response (200)
httpPlugin.get('/users', () => ({ users: [] }));

// Strings → text response (200)
httpPlugin.get('/health', () => 'OK');

// Numbers → text response (200)
httpPlugin.get('/count', () => 42);
```

A handler that returns or throws a fetch `Response` answers with its status, headers and body, a streamed body as it is produced.

A raw route that returns `undefined` has not answered: the next route that matches the request runs, and the request answers 404 when none does. An [`endpoint()`](./endpoint-builder.md) served by `api()` is the operation its path names, so its `undefined` answers 204 No Content instead.

A JSON answer on a compiled route (see above) is built with `Response.json` and an init shared by every response of its status, so the request allocates no `HttpResponse`, when nothing runs on the answer after its handler: no middleware of the route acts after `next()` (security headers, the request log and telemetry do), no cookie is set, and JSON is chosen without parsing `Accept`. It answers status 200 and `Content-Type: application/json`, serialized by the runtime's own JSON, not by a replaced global `JSON.stringify`. A handler that returns an `HttpResponse` keeps it. A generated route (see "Generated routes" below) answers such a JSON value natively also under the security headers and the request log: the headers are known at start, and the request log reads only the answer's status. It keeps the `HttpResponse` when `logger({ exclude })` is set, when two request logs or telemetry act on the route, or when another middleware runs after `next()`.

### Content negotiation

An object answer takes the format the request's `Accept` header asks for: JSON for `application/json`, `*/*` or no header, YAML for `application/yaml`, `text/yaml` or `text/plain`, and HTML or XML on request. A route answers only the media types it declares.

When several routes match a path, the most specific path runs first, compared segment by segment from the root: a literal segment before a param with a literal part (`[id].json`), a param before the catch-all `*`; segments past the 17th rank alike. So `/files/*` runs before `/*` and before `/[a]/[b]/[c]`, whatever their `Accept`. The `Accept` decides only between routes of the same specificity, and a route that matches only through its declared `*/*` runs after every other match.

`http({ contentNegotiation: false })` reads no `Accept` header: every object answer is JSON, and every route answers whatever the client accepts. Use it for a JSON-only API. With negotiation on, each object answer reads the request's headers, and Bun builds them on that first read. The format an `Accept` value chooses is kept for the next request with the same value, for up to 64 distinct values.

```typescript
http({ contentNegotiation: false });
```

### HttpResponse

Use `HttpResponse` for full control. You can use either the class-based API or standalone factory functions:

```typescript
import { HttpResponse, json, redirect, notFound, unauthorized, forbidden } from '@putnami/application';

// JSON responses — standalone function
httpPlugin.get('/data', () => {
  return json({ data: 'value' });
});

httpPlugin.post('/create', () => {
  return json({ created: true }, { status: 201 });
});

// Redirects — standalone function
httpPlugin.get('/old', () => {
  return redirect('/new');
});

httpPlugin.get('/permanent', () => {
  return redirect('/new', 301);
});

// Error responses — standalone functions
httpPlugin.get('/not-found', () => {
  return notFound();
});

httpPlugin.get('/unauthorized', () => {
  return unauthorized();
});

httpPlugin.get('/forbidden', () => {
  return forbidden();
});

// Custom headers — class-based API for chaining
httpPlugin.get('/custom', () => {
  return json({ data: 'value' })
    .setHeader('X-Custom', 'header');
});
```

The standalone factory functions (`json()`, `notFound()`, etc.) return `HttpResponse` instances, so you can chain `.setHeader()` on them just like the class-based API.

`redirect()` is the exception: it throws the redirect, as the `redirect()` of Next.js does, so the function stops where it is called, with or without `return`. To prepare a redirect before a branch, or to add a header to it, use `HttpResponse.redirect()`, which returns it:

```typescript
const done = HttpResponse.redirect('/tasks', 303); // redirect('/tasks', 303) would stop here
if (await save(task)) return done;
return badRequest({ error: 'The task was not saved' });
```

### HttpResponse Methods

| Method | Description |
|--------|-------------|
| `json(data, options?)` | JSON response |
| `redirect(url, status?)` | Redirect response |
| `notFound()` | 404 response |
| `unauthorized()` | 401 response |
| `forbidden()` | 403 response |
| `badRequest()` | 400 response |
| `noContent()` | 204 response |
| `.setHeader(name, value)` | Add custom header |

## Middleware

Middleware intercepts requests and responses. Register middleware with `use()`:

```typescript
import type { HttpMiddleware } from '@putnami/application';

// Custom middleware
const loggingMiddleware: HttpMiddleware = async (ctx, next) => {
  const start = Date.now();
  console.log(`[${ctx.req.method}] ${ctx.path()}`);
  
  const response = await next();
  
  const duration = Date.now() - start;
  console.log(`Completed in ${duration}ms`);
  
  return response;
};

httpPlugin.use(loggingMiddleware);
```

A middleware that answers without calling `next()` can return or throw an
`HttpResponse` or a fetch `Response`, such as `Response.json(...)`: either
answers with its status, headers and body, and the middlewares around it read
it as any other answer. A middleware written for `use()` takes the
`HttpMiddlewareInput` type, which allows the `Response`.

```typescript
httpPlugin.use(async (ctx, next) => {
  if (!ctx.headers.get('x-api-key')) return Response.json({ error: 'missing key' }, { status: 401 });
  return next();
});
```

### Middleware Order

Middleware is executed in registration order:

```typescript
httpPlugin
  .use(middleware1)  // First
  .use(middleware2)  // Second
  .use(middleware3); // Third

// Execution order:
// middleware1 → middleware2 → middleware3 → handler → middleware3 → middleware2 → middleware1
```

### Prepend Middleware

Add middleware to the beginning of the chain:

```typescript
httpPlugin.prepend(importantMiddleware);
```

### Built-in Middleware

#### Logger Middleware

Emits one completion log per request. Method, route, status, and duration are
stored under the entry's `http` context together with fields accumulated by
`logger.with()` during handling:

```typescript
import { LoggerMiddleware } from '@putnami/application';

httpPlugin.use(LoggerMiddleware());
```

The completion log is written at `error` for a 5xx answer with a recorded
error and for an error that escapes the chain, and at `debug` otherwise. Every
record a logger writes during the request carries the request's `method` and
`routePath` under `http`; the completion log adds `status`, `durationMs` and
`outcome`. That context is built when the first record of the request is
written: below `debug`, a request that ends without an error writes no record
and builds no context.

#### Trace Middleware

Adds request tracing:

```typescript
import { TraceMiddleware } from '@putnami/application';

httpPlugin.use(TraceMiddleware());
```

#### Security Headers

A secure server (the default) adds hardened response headers to every
pipeline response. A response that is not JSON gets `X-Content-Type-Options:
nosniff`, `X-Frame-Options: DENY`, a self-only `Content-Security-Policy`,
`Referrer-Policy`, `Permissions-Policy` and `X-XSS-Protection: 0`. A JSON
response (`application/json` or a `+json` type) is never rendered as a
document, so it gets only `X-Content-Type-Options: nosniff` and
`Content-Security-Policy: frame-ancestors 'none'`. Both add
`Strict-Transport-Security` over HTTPS, and both carry every header you set
explicitly through `securityHeaders`:

```typescript
import { http } from '@putnami/application';

http({ securityHeaders: { frameOptions: 'SAMEORIGIN', referrerPolicy: false } });
```

To choose `Strict-Transport-Security`, the middleware reads whether the
request is secured: an `https` URL, else the `X-Forwarded-Proto` header. On a
plaintext URL, that header read makes Bun build all the request headers. With
`securityHeaders: { strictTransportSecurity: false }`, the middleware reads
neither the scheme nor the headers.

#### Session Loading

With an asynchronous session store (`session.store: database`), the server
loads the request's session before every middleware but the outermost ones
(telemetry), and writes it back after the response. The server reads
`session.store` once, when it starts: an app on the default cookie store runs
no session middleware. Changing `session.store` needs a restart; until then, a
switch from the cookie store to an asynchronous one makes session calls fail.

### Middleware Examples

#### Authentication Middleware

```typescript
import { unauthorized } from '@putnami/application';

const authMiddleware: HttpMiddleware = async (ctx, next) => {
  const token = ctx.headers.get('authorization');

  if (!token) {
    return unauthorized();
  }
  
  // Verify token, set user context, etc.
  (ctx as any).user = await verifyToken(token);
  
  return next();
};

httpPlugin.use(authMiddleware);
```

`ctx.user` is the framework's identity member, which its identity resolver (the `oAuth2()` plugin's, or `authenticate()` with its strategies) sets before `.secure()` checks it ([Security](security.md)); a middleware that writes it by hand, as this sketch does, stands in for that resolver. Per-request data of your own is a request-scoped provider read with `.inject()`.

#### CORS Middleware

```typescript
import { CorsMiddleware } from '@putnami/application';

httpPlugin.use(CorsMiddleware({
  origin: 'https://app.example.com',
  credentials: true,
}));
```

See `security.md` for CSRF, rate limiting, and compression middleware.

#### Error Handling Middleware

```typescript
import { json } from '@putnami/application';

const errorMiddleware: HttpMiddleware = async (ctx, next) => {
  try {
    return await next();
  } catch (error) {
    console.error('Request error:', error);
    return json(
      { error: 'Internal server error' },
      { status: 500 }
    );
  }
};

httpPlugin.use(errorMiddleware);
```

## Route Options

Routes can have additional options:

```typescript
httpPlugin.get('/page', handler, {
  // Media types this route answers. A request matches when it accepts one of
  // them, accepts anything (`*/*` or no Accept), or the route lists `*/*`
  // (that match runs after every other route that matches the request).
  accept: ['text/html', '*/*'],
});
```

| Option | Meaning |
|--------|---------|
| `accept` | Media types the route answers. Without it the route answers any `Accept`. A route that lists `*/*` answers any `Accept` too, but a match through its `*/*` alone runs after every other route that matches the request: a route with `accept: ['text/markdown']` answers `Accept: text/markdown` first, and the `['text/html', '*/*']` route answers everything else. |
| `statusCode` | Set on `ctx.statusCode` before the handler runs |
| `csrfExempt` | Skip CSRF token validation (set for `api()` routes) |
| `minimal` | Skip the always-on security middleware for a trusted hot path |
| `securityHeaders` | `false` skips only the secure response headers |

## Server Access

Get the underlying Bun server:

```typescript
const httpPlugin = app.getPlugin(HttpPlugin);
const server = httpPlugin.getServer();

// Access server properties
console.log(server.port);
```

## WebSocket Support

The HTTP plugin also supports WebSocket connections. See [WebSockets](websockets.md) for details.

## Error Handling

### Global Error Handler (`onError`)

Register a global error handler via the `http()` options. The handler is called whenever a route handler throws an error, except when it throws the stop of a request that already ended (see [Request timeout](#request-timeout)). A response a page or layout loader of `@putnami/web` throws is the answer the loader chose: it answers its route's entry in the route data request without reaching the handler, and so does a redirect. The handler reads a fetch `Response` a route throws as an `HttpResponse`. Return a value to use as the response body (it will be content-negotiated), or `undefined` to fall through to the default error handling.

The handler may be synchronous or asynchronous — async handlers are properly awaited.

A 401 or 403 that `.secure()` writes on an HTTP route reaches the handler too, as a bare `UnauthorizedException` or `ForbiddenException`; only an `HttpResponse` or a fetch `Response` the handler returns replaces its default body: see [Shaping the 401 and 403](./authentication.md#shaping-the-401-and-403).

```typescript
import { http } from '@putnami/application';

http({
  port: 3000,
  onError: async (error, ctx) => {
    // Report to external service
    await reportToSentry(error);
    // Return a custom error body (negotiated to JSON by default)
    return { message: 'Something went wrong', traceId: ctx.traceId };
  },
});
```

**Behaviour:**

| Handler returns | Result |
|---|---|
| An `HttpResponse` or a fetch `Response` | Answers the request as it is, with its own status |
| Another value (object, string) | Used as the response body with status 500 |
| `undefined` | Falls through to default error handling |
| Throws | Logged, then falls through to default error handling |

A handler that answers several parts of one request apart, such as the route data request of `@putnami/web`, which runs each route's loader on its own, answers each part's error as the dispatcher answers a route's: `answerRouteError(ctx, error)` records the error on the request, calls `onError` first and falls back to the default answer. It returns `undefined` for a context no server dispatches, such as one a test builds.

```typescript
import { answerRouteError, http, HttpResponse } from '@putnami/application';

const loadPart = async (): Promise<string> => {
  throw new Error('part unavailable');
};

http({ port: 3000 }).get('/parts', async (ctx) => {
  const part = await loadPart().catch(async (error: unknown) => answerRouteError(ctx, error));
  return HttpResponse.json({ part: part instanceof HttpResponse ? part.status : part });
});
```

### HttpException

Throw `HttpException` for HTTP errors:

```typescript
import { HttpException } from '@putnami/runtime';

httpPlugin.get('/error', () => {
  throw new HttpException('Resource not found', 404);
});
```

When `onError` answers nothing, the exception answers with its status and, by default, its `getResponse()` as the body. A route under `api({ client })` answers the first-party envelope `{ code, error, message, details? }` instead, and in development a browser request gets the HTML error page (see [Dev Error Pages](#dev-error-pages)). The route data request of `@putnami/web` answers a page or layout loader's own exception with `{ statusCode, error, message }` instead, the data its error boundary shows; see the `@putnami/web` data loading guide.

### Problem Details (RFC 9457)

`http({ problemDetails: true })` answers every error of the app as `application/problem+json`: a handler's or a middleware's exception, an unexpected failure (500, with no stack outside development), an unmatched route (404, or 405 with `Allow`), and the refusals the framework writes itself (authentication, CSRF, origin, rate-limit and timeout refusals, with their headers). A response the application builds itself, such as `HttpResponse.json(body, { status: 400 })` or `unauthorized(body)`, leaves as written; Connect, gRPC and stream errors keep their own protocol; an HTML error page keeps its media type. A `@putnami/web` server action keeps its own error envelope, and the routes that serve the OpenAPI and proto documents answer a missing document as plain text. The contract then declares every operation's errors as problem details. An endpoint opts in alone with `.problemDetails()` (see the endpoint builder guide). It is off by default, and a request that does not fail pays nothing for it.

```typescript
http({ problemDetails: true });
// throw new NotFoundException('no such account')
// → 404 application/problem+json
//   { "type": "about:blank", "title": "Not Found", "detail": "no such account", "status": 404 }
```

### Dev Error Pages

In development, when a handler throws and the request accepts `text/html`, the framework renders a rich HTML error overlay instead of raw JSON. The overlay includes:

- Error name and message with HTTP status badge
- **Source context** — the file and surrounding lines where the error originated
- **Stack trace** — every frame with clickable `vscode://` links
- **Request details** — method, URL, route pattern, params, and headers

API clients (e.g. `curl` with `Accept: application/json`) also receive error details in development — the JSON response includes the error message and stack trace. To suppress error details in non-production environments, set `PUTNAMI_DEV_ERRORS=false`.

Development is one rule, `shouldExposeErrorStack()` of `@putnami/runtime`: `NODE_ENV` is neither `production` nor `prod`, `K_SERVICE` is unset (Cloud Run sets it), and `PUTNAMI_DEV_ERRORS` is not `false`. The server reads it once, when it starts, and a server render of `@putnami/web` follows the same rule, so a page and its route data request expose the same.

In production the dev error page is never rendered — behaviour is unchanged.

```
GET /users/42  →  handler throws TypeError
Browser (Accept: text/html)  →  rich HTML error page
curl (Accept: application/json)  →  { "statusCode": 500, ... }
```

The helpers `isDevHtmlRequest(ctx)` and `renderDevErrorPage(error, ctx)` are exported from `@putnami/application` for use in custom error handlers:

```typescript
import { http, isDevHtmlRequest, renderDevErrorPage } from '@putnami/application';

http({
  port: 3000,
  onError: async (error, ctx) => {
    await reportToSentry(error);
    // Fall through to the built-in dev error page
    if (isDevHtmlRequest(ctx)) {
      return renderDevErrorPage(error, ctx);
    }
    return { message: 'Something went wrong' };
  },
});
```

### Try-Catch in Handlers

```typescript
import { json } from '@putnami/application';

httpPlugin.get('/safe', async (ctx) => {
  try {
    const data = await fetchData();
    return { data };
  } catch (error) {
    return json(
      { error: error.message },
      { status: 500 }
    );
  }
});
```

## Best Practices

1. **Use HttpResponse for errors** - Consistent error responses
2. **Validate input early** - Check parameters and body in middleware
3. **Handle async errors** - Use try-catch or error middleware
4. **Keep handlers focused** - Extract business logic to services
5. **Use middleware for cross-cutting concerns** - Auth, logging, CORS

## Next Steps

- Learn about [File-based Routing](file-based-routing.md) for automatic route discovery
- Explore [Middleware](http-server.md#middleware) for request interception
- Check [API Reference](api-reference.md) for complete HTTP API
