# go.putnami.dev/http

HTTP server, trie-based router, middleware chain, endpoint builder, and response helpers.

## Quick Start

```go
import (
    "go.putnami.dev/app"
    "go.putnami.dev/errors"
    "go.putnami.dev/http"
)

server := http.NewServerPlugin(http.ServerConfig{Port: 8080})

server.GET("/users", listUsers)
server.POST("/users", createUser)
server.GET("/users/{id}", getUser)

server.Use(http.Recovery())
server.Use(http.RequestID())
server.Use(http.Logging(http.LoggerOptions{Exclude: []string{"/healthz", "/livez", "/readyz"}}))

a := app.New("my-service")
a.Use(server)
a.Use(platform.NewPlugin(platform.Config{})) // GET /healthz /livez /readyz /version
a.ListenAndServe()
```

A health plugin (`http.NewHealthPlugin()`) or a platform plugin added with `a.Use` mounts its routes on the application's single `ServerPlugin` at configure. No server, or several, fails configure with an error that names `RegisterOn`; call `RegisterOn(server)` before configure to choose the server. `http.SingleServer(owner, pluginName)` is the lookup a plugin of your own uses for the same rule.

> Prefer `go.putnami.dev/platform` for new code — it mounts `/healthz`, `/livez`, `/readyz`, `/version`, and (opt-in) `/debug/pprof/*` and auto-discovers `app.HealthChecker` / `app.ReadinessChecker` probes. `http.NewHealthPlugin()` is still supported (it now auto-discovers `HealthChecker` too) and exposes `/_/health`, but it covers only liveness.

## Routing

| Pattern   | Example                              | Description                                                                                              |
| --------- | ------------------------------------ | -------------------------------------------------------------------------------------------------------- |
| Static    | `/users`                             | Exact match                                                                                              |
| Parameter | `/users/{id}`                        | Single-segment, no slashes; captured in `ctx.Param("id")`                                                |
| Catch-all | `/files/{path...}` or `/{m...}/-/up` | One or more slash-separated segments (joined); position-agnostic; captured in `ctx.Param("path"/"m")`    |
| Catch-all | `/files/{path...}`                   | Named catch-all; captured in `ctx.Param("path")`                                                          |

Methods: `GET`, `POST`, `PUT`, `PATCH`, `DELETE`, or `server.Route("OPTIONS", path, handler)`.

A HEAD request with no HEAD route runs the GET route. A HEAD request answers the status and headers of the response its handler returns with no body: the server writes none of that body, closes a streamed body unread, and sends the `Content-Length` of a body held in memory. Bytes a handler writes to `ctx.Writer` itself follow `net/http`.

## Handler Context

```go
func handler(ctx *http.Context) *http.Response {
    id := ctx.Param("id")              // path parameter; ctx.Params() yields them all
    q := ctx.Query("search")           // query parameter
    auth := ctx.Header("Authorization")

    var body CreateInput
    if err := ctx.Body(&body); err != nil {
        return http.ErrorResponse(errors.BadRequest("Invalid request body"))
    }

    return http.JSON(result)
}
```

## Response Helpers

```go
http.JSON(data)                // 200 + JSON
http.JSONStatus(201, data)     // custom status + JSON
http.Text("hello")             // 200 + text/plain
http.NoContent()               // 204
http.Redirect("/login", 302)   // redirect
http.NotFound()                // 404, code not_found
http.Unauthorized()            // 401, code unauthorized
http.Forbidden()               // 403, code forbidden
http.InternalError("export failed") // 500, code internal — the message reaches the client verbatim

resp.Header().Set("Cache-Control", "no-store") // the header map, allocated on first use
resp.WithHeader("X-Custom", "value")           // a copy with one more header
```

The four error helpers write the canonical envelope `{code, error, message}`,
the same one `http.ErrorResponse` writes. The router's 404, the 500 after a
panic that `Recovery` catches, and the 500 for a request scope that cannot be
created, resolved or committed use it too, and so do the 405
`http.method_not_allowed` a known path answers for a method it does not route
(with an `Allow` header), the rate limiter's 429 `http.too_many_requests`, and
the 400 `http.bad_request` of a refused stream or WebSocket upgrade. Answer an error value with
`http.ErrorResponse(err)`, which hides an internal cause, not with
`http.InternalError(err.Error())`.

## Middleware

```go
func MyMiddleware(ctx *http.Context, next http.Handler) *http.Response {
    // pre-processing
    resp := next(ctx)
    // post-processing (or return early to short-circuit)
    return resp
}

server.Use(MyMiddleware)
```

**Built-in:** `Recovery()`, `RequestID()`, `Logging()`, `RateLimit()`, `Compression()`, `CORS()`, `SecurityHeaders()`, `OriginGuard()`; the last two run by default (see Secure defaults).

`Logging()` writes one record per request: ERROR at 5xx, DEBUG below. A `499`
answer has the outcome `canceled`; any other status under 500 has `success`.
A handler that writes to `ctx.Writer`, such as a gateway-mounted Connect
handler, is logged with the status it wrote, not the response it returns. A
body written without a status logs `200`. A handler that returns a 5xx after it
wrote a lower status logs the written status at ERROR with the outcome
`failure`. A failure carried in gRPC trailers or a Connect end-stream message
rides on a written `200` and logs as `success`.

## Secure defaults

Every server installs two protections with no configuration, after the middleware the application adds, so logging and tracing see what they refuse ([ADR 0006](doc/adr/0006-a-server-is-secure-by-default.md)):

- **Origin guard.** A request with any method but `GET`, `HEAD` and `OPTIONS` answers `403` with the code `forbidden` when it comes from another origin: `Sec-Fetch-Site: cross-site`, or, without that header, an `Origin` whose host is not the request `Host`. Same-origin and same-site requests pass, and so do requests with no `Origin` (server-to-server calls). So do the origins in `TrustedOrigins`, an origin that a `CORS` middleware added with `server.Use` allows by an explicit `AllowOrigins` entry for the request's method (never `*`), and, on its route, an origin an `api` endpoint names with `.Cors(...)`. A per-endpoint `.Use(http.CORS(...))` runs after the guard and grants no trust; an application middleware that answers without calling `next` answers before the guard.
- **Security headers.** `X-Content-Type-Options: nosniff` on every answer and `Strict-Transport-Security` over TLS; `Content-Security-Policy: frame-ancestors 'none'` on a JSON answer; a document policy, `X-Frame-Options: DENY`, `Referrer-Policy`, `Permissions-Policy` and `X-XSS-Protection: 0` on any other. A header the response sets is kept. A handler that writes to `ctx.Writer` and returns `nil` gets `nosniff` and `Strict-Transport-Security` only.

Configure or turn them off in `ServerConfig`:

```go
server := http.NewServerPlugin(http.ServerConfig{
    Port: 8080,
    OriginGuard: http.OriginGuardOptions{
        TrustedOrigins: []string{"https://admin.example.com"},
        // ReportOnly: true logs refusals instead; Disabled: true turns the guard off.
    },
    SecurityHeaders: http.SecurityHeadersOptions{
        ContentSecurityPolicy: "default-src 'self' https://cdn.example.com",
        PermissionsPolicy:     http.OmitHeader, // "-" omits a header
        // Disabled: true sets no header.
    },
})
```

`http.OriginGuard(opts)` and `http.SecurityHeadersWith(opts)` are the same middleware for a chain built with `http.Chain`.

## Request Deadline

Each request context ends with `context.DeadlineExceeded` at nine tenths of
`ServerConfig.WriteTimeout`, so a stalled handler still answers 5xx before the
server cuts the response. `context.Canceled` then means the caller left:
`http.ErrorResponse(ctx.Context().Err())` answers `499` (`errors.StatusClientClosedRequest`)
with the code `canceled`. WebSocket upgrades, Server-Sent Events, and gRPC or
Connect streams run without that deadline.

A request body not received by the deadline ends its read there (or at
`ReadTimeout`, whichever comes first; a read the handler starts after the
deadline ends halfway to the write timeout, and one started later only at
`ReadTimeout`), and the request answers `408` with the
code `timeout` in place of what the handler returns, unless the handler wrote
its own answer. A handler that stalls on its own work still reads the body the
client sent in time and keeps its 5xx, unless that body is still arriving
halfway to the write timeout, and an oversized body keeps its `413`.

Every bound stays on by default, and zero means its documented default. A
negative `ReadTimeout` or `WriteTimeout` turns that timeout off: a negative
`ReadTimeout` also lifts the bound on reading the request headers, and a
negative `WriteTimeout` also removes the request deadline. A negative `MaxBodySize`
turns the server-wide body limit off; a route's `WithMaxBodySize` still applies.

A route that answers after the write timeout on purpose, such as one bounded
pass of a scheduled job, declares its own bound with `WithWriteTimeout(d)`. Its
response must be written within `d`, and its request context ends at nine
tenths of `d`. Every other route keeps the server's bound.

A response write that fails after the caller left (the request context ended
with `context.Canceled`) logs the failure at INFO. A write that fails while the
request context is live logs at ERROR. Over HTTP/2, a failed write waits up to
100 ms for the stream context to end before it is classified.

## Handler Injection

`http.Inject1` to `http.Inject4` wrap a handler with one to four DI-resolved
dependencies, followed by its request context (`*http.Context`, or
`*http.EndpointContext` for an `api` endpoint). They call the handler without
reflection. Singleton deps are resolved once at startup (zero per-request
cost), so a dependency that cannot be built, such as a `*database.Pool` with no
connection, fails start-up before the server listens. Scoped deps (registered
via `ProvideScopedFunc`) are resolved per-request from the DI scope
automatically.

`putnami build` runs `main` in describe mode, on a lazily started container:
there an injected handler checks that each dependency has a provider and builds
none, so injecting `*database.Pool` builds and describes without a database.

```go
server.GET("/users", http.Inject1(func(svc *UserService, ctx *http.Context) *http.Response {
    return http.JSON(svc.ListAll())
}))

server.POST("/users", http.Inject1(func(svc *UserService, ctx *http.Context) *http.Response {
    var body CreateInput
    if err := ctx.Body(&body); err != nil {
        return http.ErrorResponse(errors.BadRequest("Invalid request body"))
    }
    return http.JSONStatus(201, svc.Create(body))
}))
```

Scoped deps work transparently — same handler signature, resolved per-request:

```go
// Register a scoped provider (new instance per HTTP request)
a.ProvideScopedFunc(NewRequestLogger)

server.GET("/users", http.Inject2(func(log *RequestLogger, svc *UserService, ctx *http.Context) *http.Response {
    log.Info("listing users")     // log is unique per request
    return http.JSON(svc.ListAll()) // svc is a shared singleton
}))
```

`http.Inject(handler any)` takes any number of dependencies, with the request
context at any position, and resolves them the same way; it calls the handler
through `reflect`, which costs about 400 ns and one allocation per request.

## Streaming (SSE / WebSocket)

The server plugin implements server-, client-, and bidirectional streams over
a single endpoint. The transport is auto-negotiated from the request:

| Header | Transport |
| ------ | --------- |
| `Upgrade: websocket` | WebSocket (any stream mode) |
| `Accept: text/event-stream` (server stream only) | SSE |
| Otherwise | `400 Bad Request` |

`StreamMode` constants — `StreamModeServer`, `StreamModeClient`,
`StreamModeBidirectional` — describe the shape; `StreamHandler` is the low-level
contract. Most users go through the typed `api.Endpoint` builder
(`api.ServerStream`, `api.ClientStream`, `api.BidiStream`) rather than wiring
streams on `*ServerPlugin` directly.

The WebSocket implementation is RFC 6455-compliant (zero external deps) and
lives at `websocket.go`. SSE serving is at `stream.go::serveSSE`.

### Subprotocol negotiation

A route may declare the single `Sec-WebSocket-Protocol` token it speaks:

```go nocheck
plugin.HandleStream("/chat", http.StreamHandler{
    Mode:        http.StreamModeBidirectional,
    Subprotocol: "example.chat.v1",
    Serve: func(ctx *http.Context, conn *http.WebSocketConn) error {
        opcode, message, err := conn.ReadMessage() // continuations reassembled
        ...
        return conn.CloseWith(http.WebSocketCloseNormal, "done")
    },
})
```

When the client offers exactly that token, the server echoes it and calls
`Serve` with the framed connection instead of running the raw transport stream.
`Before` is **not** run on the upgrade in that case: a negotiated protocol
carries its admission material in its own first frame, so the route's security
and validation chain runs from `Serve`, once those headers are reconstructed.
A client that offers a token the route cannot speak is refused with 400; a
client that offers none keeps the raw stream and the ordinary `Before` order.
`go.putnami.dev/api` uses this seam for the first-party service protocol.

A wire that carries no admission material of its own sets `AdmitOnUpgrade:
true`. `Before` then runs on the upgrade request itself and refuses with an
ordinary HTTP response; the route speaks exactly its declared `Subprotocol`, or
no token when it is empty (any other offer is 400); and every admitted socket
reaches `Serve` — there is no raw stream and no SSE. `WriteBinary` sends a
binary message under the same bound as `WriteMessage`. `go.putnami.dev/api`
uses this for provider-owned wires (`api.ByteStream`, `.Subprotocol`).

`*WebSocketConn` owns RFC 6455 and nothing above it: masking, continuation
reassembly under `DefaultMaxBodySize` (`SetMaxMessageBytes` may lower the bound,
never raise it), ping answering, the reserved-bit / reserved-opcode /
unmasked-client-frame / oversized-control-frame refusals, UTF-8 validity of text
messages, and the `WebSocketClose*` codes. `Draining()` closes when the server
begins a graceful stop, so a long-lived conversation ends deliberately instead
of being cut mid-frame. A close reason is clear text on the wire: pass fixed
framework text, never payload or credential material.

## Endpoint Builder

The fluent endpoint builder (validation, DI injection, security, OpenAPI
metadata) lives in **`go.putnami.dev/api`**, not in this package — there is no
`http.Endpoint`. This package supplies the lower-level pieces the builder binds
to: `http.EndpointContext`, the typed extractors `http.ParamsAs` /
`http.QueryAs` / `http.BodyAs` / `http.InjectedAs`, and `http.SecurityRule`.

```go
import (
    "go.putnami.dev/api"
    "go.putnami.dev/errors"
    "go.putnami.dev/http"
)

httpServer := http.NewServerPlugin(http.ServerConfig{})
apiPlugin := api.New(httpServer)

apiPlugin.Register(api.Endpoint("POST", "/users").
    Body(api.Type[CreateUserBody]()).
    Secure(&security.Options{Roles: []string{"admin"}}).
    Handle(http.Inject1(func(svc *UserService, ctx *http.EndpointContext) *http.Response {
        body, err := http.BodyAs[CreateUserBody](ctx)
        if err != nil {
            return http.ErrorResponse(errors.BadRequest("Invalid request body"))
        }
        return http.JSONStatus(201, svc.Create(body))
    })))

a := app.New("myapp")
a.Use(httpServer).Use(apiPlugin)
a.ListenAndServe()
```

See `go.putnami.dev/api` (and its `AI.md`) for the full builder reference.

## Maintained contract

This public package is `stable` in the workspace [support
catalog](../../../putnami.support.json). Its behavior is defined by the [HTTP
services specification](specs/http-services.json), the [request-scope
ADR](doc/adr/0001-request-scope-follows-the-response.md), the [bounded-resource
ADR](doc/adr/0002-framework-owned-bounds.md), and the [route-plugin
ADR](doc/adr/0003-a-route-plugin-mounts-itself-on-the-application-server.md). Before v1.0, follow the workspace
[migration-based compatibility policy](../../../RELEASE.md); do not infer strict
compatibility between every `0.x` minor.
