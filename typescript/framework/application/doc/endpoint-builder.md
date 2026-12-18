# Endpoint Builder

Type-safe, validated API route handlers with zero boilerplate.

## Overview

The `endpoint()` function provides a fluent builder for defining API route handlers with built-in schema validation, type inference, and security. Inputs are validated before your handler runs — invalid requests are rejected automatically with structured error responses.

## Quick Start

### Simple Mode

For handlers that don't need validation, pass a function directly:

```typescript
// src/api/health/get.ts
import { endpoint } from '@putnami/application';

export default endpoint((ctx) => {
  return { status: 'ok' };
});
```

### Builder Mode

Chain `.params()`, `.query()`, `.headers()`, `.body()`, `.returns()` to declare and validate inputs. Finalise with `.handle()`. Use `Stream()` in `.body()` or `.returns()` for WebSocket/SSE streaming. Autocomplete guides you at every step:

```typescript
// src/api/users/[id]/get.ts
import { endpoint, Uuid } from '@putnami/application';

export default endpoint()
  .params({ id: Uuid })
  .handle((ctx) => {
    // ctx.params.id — typed as string, validated as UUID
    return { id: ctx.params.id };
  });
```

Invalid requests are rejected automatically:

```
GET /users/not-a-uuid
→ 400 { "message": "params.id must be a valid UUID" }
```

## Schema Primitives

Use JavaScript constructors as schema types — no extra imports needed for basic types:

| Schema | TypeScript Type | Description |
|--------|----------------|-------------|
| `String` | `string` | String value |
| `Number` | `number` | Numeric value |
| `Boolean` | `boolean` | Boolean value |

### Constrained Types

Import these for stricter validation:

```typescript
import { Uuid, Email, Int, Url, DateIso, Min, Max, MinLength, MaxLength, Pattern, OneOf, Default, Desc } from '@putnami/application';
```

| Schema | TypeScript Type | Validation |
|--------|----------------|------------|
| `Uuid` | `string` | UUID v4 format |
| `Email` | `string` | Valid email address |
| `Int` | `number` | Integer (no decimals) |
| `Url` | `string` | Valid URL (parsed by `new URL()`) |
| `DateIso` | `string` | ISO 8601 date (e.g. `2024-01-15T10:30:00Z`) |
| `Min(n)` | `number` | Value >= n |
| `Max(n)` | `number` | Value <= n |
| `MinLength(n)` | `string` | At least n characters (Unicode code points: an emoji counts once) |
| `MaxLength(n)` | `string` | At most n characters (Unicode code points: an emoji counts once) |
| `Pattern(regex)` | `string` | Must match regular expression |

```typescript
// Examples
endpoint().body({
  age: Min(18),
  score: Max(100),
  username: MinLength(3),
  bio: MaxLength(500),
  slug: Pattern(/^[a-z0-9-]+$/),
  website: Url,
  publishedAt: DateIso,
});
```

### Combinators

```typescript
import { Optional, ArrayOf, Default, OneOf } from '@putnami/application';
```

| Combinator | Example | TypeScript Type |
|------------|---------|----------------|
| `Optional(T)` | `Optional(String)` | `string \| undefined` |
| `ArrayOf(T)` | `ArrayOf(String)` | `string[]` |
| `Default(T, value)` | `Default(Number, 0)` | `number` (optional in input, always present in output) |
| `OneOf(...values)` | `OneOf('a', 'b')` | `'a' \| 'b'` |
| `Desc(text, T)` | `Desc('User name', String)` | `string` (adds OpenAPI description) |

Combinators compose with constrained types:

```typescript
Optional(Uuid)       // string | undefined, validated as UUID when present
Optional(ArrayOf(Email))  // string[] | undefined
ArrayOf(Int)         // number[], each validated as integer
Default(OneOf('lax', 'strict', 'none'), 'lax')  // 'lax' | 'strict' | 'none', defaults to 'lax'
```

### Nested Object Schemas

Schema properties can be plain objects to validate nested structures:

```typescript
endpoint()
  .body({
    name: String,
    address: {
      street: String,
      city: String,
      zip: Optional(String),
    },
  })
  .handle(async (ctx) => {
    const body = await ctx.body();
    body.address.city; // string — fully typed and validated
  });
```

Nesting can go arbitrarily deep:

```typescript
endpoint().body({
  user: {
    name: String,
    location: {
      city: String,
      country: String,
    },
  },
});
```

### Sharing Schemas

Extract shared schemas into modules and reuse them across routes:

```typescript
import { ArrayOf, MinLength, Optional, schema } from '@putnami/application';

export const NoteBodySchema = schema({
  title: MinLength(1),
  content: MinLength(2),
  tags: Optional(ArrayOf(String)),
});
```

You can derive the TypeScript type from a schema:

```typescript
import type { InferSchema } from '@putnami/application';

export type NoteBody = InferSchema<typeof NoteBodySchema>;
```

## Builder Methods

Each schema of `.params()`, `.query()`, `.body()` and `.returns()` can also be a
Standard Schema validator such as Zod or Valibot: see
[Standard Schema validators](standard-schema.md).

### `.params(schema)`

Validate path parameters. Each value arrives percent-decoded, then is coerced from its string automatically (e.g., `"42"` → `42` for `Number`).

```typescript
// src/api/users/[id]/get.ts
export default endpoint()
  .params({ id: Uuid })
  .handle((ctx) => {
    ctx.params.id; // string, validated as UUID
  });
```

### `.query(schema)`

Validate query string parameters. Values are coerced from strings automatically.

```typescript
// src/api/users/get.ts
export default endpoint()
  .query({ page: Number, limit: Number, search: Optional(String) })
  .handle((ctx) => {
    const query = ctx.queryParams();
    query.page;   // number
    query.limit;  // number
    query.search; // string | undefined
  });
```

### `.headers(schema)`

Validate request headers. Values are coerced from strings automatically (like `.params()` and `.query()`). The validated, typed headers are exposed on `ctx.headerParams()` — the raw `ctx.headers` (a `Headers` object) is left untouched, so content negotiation and middleware keep working normally.

```typescript
// src/api/traced/get.ts
export default endpoint()
  .headers({ 'x-request-id': Uuid, 'x-count': Optional(Number) })
  .handle((ctx) => {
    const headers = ctx.headerParams();
    headers['x-request-id']; // string, validated as UUID
    headers['x-count'];      // number | undefined, coerced from the header string
  });
```

Declared headers are also emitted as OpenAPI `in: "header"` parameters. A missing required header is rejected with a `400`, exactly like `.params()`/`.query()`.

A [Standard Schema validator](standard-schema.md) works too: it receives every request header as a string keyed by its lowercase name.

### `.cookies(schema, options?)`

Declare the request cookies. `ctx.cookieParams()` returns them validated and typed: a native schema coerces each value from its string, and a [Standard Schema validator](standard-schema.md) receives every request cookie as a string. An invalid or missing required cookie answers `400`, like any input. `ctx.setCookie(name, value, options?)` and `ctx.clearCookie(name)` write a declared cookie with the response: a string, a number or a boolean, written as its string. Any other value throws: a cookie is read back as a string, so serialize it to one the schema reads.

```typescript
// src/api/prefs/get.ts
export default endpoint()
  .cookies({ theme: Optional(OneOf('light', 'dark')), cart: Optional(String) }, { signed: ['cart'] })
  .handle((ctx) => {
    const { theme = 'light', cart } = ctx.cookieParams(); // cart: string | undefined, verified
    if (!cart) ctx.setCookie('cart', crypto.randomUUID(), { maxAge: 86_400 });
    return { theme };
  });
```

A written cookie defaults to `Path=/`, `HttpOnly`, `SameSite=Lax`, and `Secure` when the request came over HTTPS; `options` sets `maxAge`, `path`, `domain`, `secure`, `httpOnly`, `sameSite` and `priority`.

A cookie named in `signed` carries an HMAC-SHA256 of its name and value, computed through Web Crypto. Configure the secrets as an ordered list: the first signs every cookie written, and each verifies a cookie read, in constant time. To rotate, put a new secret first and keep the previous one second until the cookies it signed have expired.

```yaml
cookies:
  secrets:
    - '...'  # signs: crypto.randomBytes(32).toString('base64url')
    - '...'  # the previous secret, which still verifies
```

A signed cookie whose signature does not verify, or that carries none, reads as absent: an optional one is `undefined`, a required one answers `400`, and a warning names the cookie, never its value. A browser holding a cookie signed with a retired secret is never locked out of the route that writes it again. A secret holds at least 32 characters; an application that declares a signed cookie without one fails to start.

A signature proves the server wrote the value, not which host set the cookie: a sibling subdomain can plant a validly signed cookie of the same name. Name a signed cookie with the `__Host-` prefix (`'__Host-cart'`), which browsers accept only with `Secure`, `Path=/` and no `Domain`, so only this host sets it.

`ctx.setCookie` refuses a `path` or `domain` holding `;` or a control character, `SameSite=None` without `Secure`, and a `Set-Cookie` line over 4096 bytes, which a browser would drop silently.

Declared cookies are emitted as OpenAPI `in: "cookie"` parameters. A first-party client contract (`api({ client })`) omits them: the browser carries cookies, and a generated client never sends the `Cookie` header. A route that declares no cookie runs no cookie code. The session store's encrypted cookies are separate: see [Sessions](sessions.md).

### `.body(schema, options?)`

Validate the request body. By default, bodies are parsed as `application/json` with no coercion — types must match exactly.

```typescript
// src/api/users/post.ts
export default endpoint()
  .body({ name: String, email: Email, tags: ArrayOf(String) })
  .handle(async (ctx) => {
    const body = await ctx.body();
    body.name;  // string
    body.email; // string, validated as email
    body.tags;  // string[]
  });
```

#### Form-Encoded Bodies

Pass `{ contentType: 'application/x-www-form-urlencoded' }` as the second argument to parse form-encoded request bodies. Values are coerced from strings automatically (like `.params()` and `.query()`).

This is required for OAuth2/OIDC endpoints (token, introspect, revoke) where the spec mandates `application/x-www-form-urlencoded`.

```typescript
// src/api/oauth/token/post.ts
import { endpoint, Optional } from '@putnami/application';

export default endpoint()
  .body(
    { grant_type: String, code: Optional(String), redirect_uri: Optional(String) },
    { contentType: 'application/x-www-form-urlencoded' },
  )
  .handle(async (ctx) => {
    const body = await ctx.body();
    // body.grant_type — string, validated
    // body.code — string | undefined
  });
```

The `contentType` option also affects OpenAPI spec generation — the request body schema uses the specified content type instead of `application/json`.

A form field sent several times, such as `tag=a&tag=b`, keeps every value, urlencoded or multipart. Declared `ArrayOf(String)`, it reads `['a', 'b']`, and one value reads `['a']`. Declared with a single-value schema, such as `String`, a repeat answers 400 with the field's path, `body.tag must be a single value`, rather than keeping one of the values. Without a body schema, `ctx.body()` reads the form as a `FormBody`: a name sent once maps to its value, a name sent several times to the list of its values, in order. A handler that read only the last value of a repeated name now reads that list: declare the field, or take its last item.

#### Uploaded Files

`File({ type, maxBytes })` declares an uploaded file, and `ArrayOf(File(...))` a list of them, every part sent under the same name. A body with a `File` field is parsed as `multipart/form-data` without a `contentType` option; its other fields are coerced from strings like a form-encoded body. The handler receives each file as the platform's `File`.

```typescript
// src/api/photos/post.ts
import { ArrayOf, endpoint, File, Optional } from '@putnami/application';

export default endpoint()
  .body({
    caption: String,
    photo: File({ type: ['image/png', 'image/jpeg'], maxBytes: 500_000 }),
    scans: Optional(ArrayOf(File({ type: 'application/pdf', maxBytes: 200_000 }))),
  })
  .handle(async (ctx) => {
    const { caption, photo, scans } = await ctx.body();
    const bytes = new Uint8Array(await photo.arrayBuffer());
    return { caption, name: photo.name, size: bytes.byteLength, scans: scans?.length ?? 0 };
  });
```

A file past `maxBytes`, or whose leading bytes match none of its `type`s, answers 400 with the field's path, such as `body.photo` or `body.scans[1]`. The type is read from the file's content, never from the content type its sender wrote. The built-in detector names common binary formats (PNG, JPEG, GIF, WebP, AVIF, HEIC, TIFF, BMP, ICO, PDF, ZIP, gzip, WASM, MP3, WAV, Ogg, FLAC, MP4, WebM) and accepts `image/*` style wildcards. A format with no signature, such as CSV or JSON, needs a `detect` function: it receives the first 64 bytes and returns a media type or `undefined`. `File()` refuses a type that no detector can name, since no upload could match it.

```typescript
const looksLikeCsv = (head: Uint8Array) => (new TextDecoder().decode(head).includes(',') ? 'text/csv' : undefined);
const table = File({ type: 'text/csv', maxBytes: 500_000, detect: looksLikeCsv });
```

An empty part with no file name, which a browser sends for a file input left empty, counts as no file; a named zero-byte file is kept. A single-file field sent twice answers 400. A `File` field, or a list of them, cannot be declared in `.params()`, `.query()`, `.headers()`, `.cookies()`, `.returns()` or `.response()`, nor beside a nested object or a map in the body: each has no multipart representation and is refused where it is declared.

Importing `File` from `@putnami/application` shadows the platform `File` class in that module; reach the platform one as `globalThis.File`, or import the schema helper under another name (`import { File as FileField }`).

The whole request is still bounded by the server's `maxBodySizeBytes` (1 MiB by default), which answers 413 before any part is read: raise it for larger uploads, or on this route alone with `.maxBodySize(bytes)`. OpenAPI publishes the body as `multipart/form-data`, each file as `type: string, format: binary`, and its types as the part's `encoding.contentType`; the generated TypeScript client sends it as `FormData`.

### `.returns(schema)` and `.response(status, ...)`

Declare success response shapes. `.returns(schema)` sets the primary success type — used for TypeScript inference, dev-mode response validation, and the default 200 OpenAPI entry. `.response(status, ...)` adds additional status-specific entries to the OpenAPI spec.

**Primary return:**

```typescript
export default endpoint()
  .returns({ id: String, name: String, email: Email })
  .handle((ctx) => {
    return { id: '1', name: 'John', email: 'john@example.com' };
  });
```

**Additional status entries** — document multiple response codes for OpenAPI:

```typescript
export default endpoint()
  .response(200, 'Success', { users: ArrayOf(String) })
  .response(201, 'Created', { id: String })
  .handle((ctx) => {
    return { users: [] };
  });
```

The two methods compose naturally:

```typescript
export default endpoint()
  .returns({ id: String, name: String })      // primary type + default 200
  .response(201, 'Created', { id: String })   // additional OpenAPI entry
  .handle((ctx) => ({ id: '1', name: 'Alice' }));
```

In development (`NODE_ENV !== 'production'`), the handler's return value is validated against the primary schema. Mismatches are logged as warnings — the response is still sent so the server keeps running.

### `.throws(status, description, schema?)` and `.throws(...specs)`

Document error responses for OpenAPI. The inline shape also types `ctx.error(status, body)`, the handler's way to answer that status; declaring a status changes no answer by itself.

**Inline:**

```typescript
export default endpoint()
  .throws(400, 'Validation failed', { message: String, fields: ArrayOf(String) })
  .throws(404, 'Not found')
  .handle((ctx) => ({ ok: true }));
```

**Reusable bundle** — define a `ResponseMeta[]` once and spread it into multiple endpoints:

```typescript
import type { ResponseMeta } from '@putnami/application';

export const AuthErrors: ResponseMeta[] = [
  { status: 401, description: 'Unauthorized' },
  { status: 403, description: 'Forbidden' },
];

export default endpoint()
  .throws(...AuthErrors)
  .throws(404, 'Not found')
  .handle((ctx) => ({ ok: true }));
```

Global throws can be declared on the `api()` plugin to apply to all routes:

```typescript
const apiPlugin = api({ autoScan: false })
  .throws(401, 'Unauthorized', { message: String })
  .throws(500, 'Internal error');
```

Endpoint-level `.throws()` overrides global throws for the same status code.

On an endpoint that publishes a first-party client contract, each `.throws(status)` needs at least one declared error code at that status: a `.mayThrow()` code, or the implicit `http.bad_request` (400) and `http.internal_server` (500) codes every first-party endpoint declares. Several codes can share a status: the codes tell a generated client which error it received, and `.throws()` documents the status. A `.throws(status)` that no declared code shares has no stable wire code, and the contract is refused when it is generated. The Go `openapi` plugin applies the same rule.

A `.throws()` schema describes the `details` of every `.mayThrow()` code at its status. The implicit 400 and 500 codes carry only the error envelope, so they never take that schema.

```typescript
export default endpoint()
  .mayThrow('Conflict', 'AlreadyExists')        // both answer 409
  .throws(409, 'Document conflict', { reason: String })
  .handle((ctx) => ({ ok: true }));
```

#### Typed error answers: `ctx.error(status, body)`

A handler answers a status declared inline with `.throws()` through `ctx.error`, with the body that status's schema types. A status the endpoint did not declare, or a body of another shape, does not type-check. A status declared without a schema takes an optional message instead.

```typescript
export default endpoint()
  .params({ id: String })
  .returns({ id: String })
  .throws(404, 'No such account', { id: String, reason: String })
  .throws(403, 'Frozen')
  .handle((ctx) => {
    if (ctx.params.id === 'closed') return ctx.error(404, { id: ctx.params.id, reason: 'closed' });
    if (ctx.params.id === 'frozen') return ctx.error(403, 'frozen by support');
    return { id: ctx.params.id };
  });
```

The 404 answers `{ "id": "closed", "reason": "closed" }`: the declared body takes the place of the default `{ statusCode, message, error }` envelope, which the 403 keeps. `ctx.error` throws, so code after it does not run, and middleware sees it as any `HttpException`. Under a first-party client contract the answer keeps the `{ code, error, message, details }` envelope with the body as `details`; pair the status with a `.mayThrow()` code there.

A status declared again takes its last description and body. A generic helper that adds `.throws()` to any builder returns a builder of another state: leave its return type to inference, or widen it, rather than annotate it as the builder it received. A status or schema not known at compile time still documents the error, and types no `ctx.error` for it. The builder's state type, `EndpointState`, carries the declared statuses in a required `errors` member: code that spells a state of its own adds `errors: Record<never, never>`.

#### Problem details: `.problemDetails()`

`.problemDetails()` answers the endpoint's errors as RFC 9457 `application/problem+json`; `http({ problemDetails: true })` does it for every error of the app, unmatched routes included. Without either, errors keep the default envelope.

```typescript
export default endpoint()
  .throws(409, 'Overdrawn', { balance: Int })
  .problemDetails()
  .handle((ctx) => ctx.error(409, { balance: -3 }));
// → 409 application/problem+json
//   { "type": "about:blank", "title": "Conflict", "balance": -3, "status": 409 }
```

A body `ctx.error` declared goes out whole, every member as declared, with `type`, `title` and `status` added where it does not declare them. A `.problemDetails()` endpoint whose declared body uses `type`, `title`, `detail` or `instance` for something other than a string, or `status` for something other than a number, is refused when it is declared. For any other exception, the status phrase is the `title`, the message the `detail` unless it only repeats the title, and the exception's other fields become extension members. Under a first-party client contract, the stable `code` and the `details` stay as members, so its generated clients read them unchanged.

### `.description(text)`

Add a human-readable description to the endpoint. Appears as the `description` field on the OpenAPI operation.

```typescript
export default endpoint()
  .description('List all users with optional pagination')
  .query({ page: Optional(Number), limit: Optional(Number) })
  .handle((ctx) => {
    return { users: [] };
  });
```

### `.cors(options)` / `.rateLimit(options)`

Enable built-in security middleware per route. See `security.md` for full options.

```typescript
import { endpoint } from '@putnami/application';

export default endpoint()
  .cors({ origin: 'https://app.example.com', credentials: true })
  .rateLimit({ max: 10, windowMs: 60_000 })
  .handle(() => ({ ok: true }));
```

### `.use(...middleware)`

Run one or more middlewares on this endpoint's route only, such as a tenant guard or a webhook signature check.

```typescript
import { endpoint, HttpResponse, type HttpMiddleware } from '@putnami/application';

const tenantGuard: HttpMiddleware = async (ctx, next) =>
  ctx.headers.get('x-tenant') ? next() : HttpResponse.json({ error: 'tenant required' }, { status: 400 });

export default endpoint()
  .secure()
  .use(tenantGuard)
  .handle(() => ({ ok: true }));
```

The application's middlewares run first, then the endpoint's own in the order the builder declares them, `.use()`, `.cors()`, `.cache()`, `.rateLimit()` and `.secure()` alike, the first declared outermost, then input validation and the handler. A middleware that returns a response without calling `next()`, an `HttpResponse` or a fetch `Response`, answers the request with its status, headers and body, and the handler does not run. A preset, a function that returns a configured builder such as `const tenantScoped = () => endpoint().use(tenantGuard)`, carries its middleware to every endpoint it starts. `.use(guard).secure()` runs the guard before authentication. On a stream endpoint the middleware only admits or refuses the stream, and the raw WebSocket upgrade of a stream with no first-party client contract runs `.use()`, `.secure()` and `.rateLimit()` in that declared order, not `.cors()` or `.cache()`, and refuses before any socket opens: see [Route-level middleware](/docs/frameworks/typescript/http-and-middleware#route-level-middleware). A route Bun matches stays on its compiled path either way; an endpoint that declares no middleware also keeps its handler unwrapped and its build-compiled validators.

### `.secure(optionsOrGuard?)`

Require authentication and enforce access rules at the route level.

- Pass no argument to require any authenticated user.
- Pass security options for scopes/roles checks.
- Pass a custom guard function for advanced authorization.

```typescript
import { endpoint } from '@putnami/application';

export default endpoint()
  .secure({
    scopes: ['notes:read'],
    roles: ['admin'],
  })
  .handle(() => ({ ok: true }));
```

Use `.secure()` to enforce authentication and access rules on any endpoint.

### `.csrfExempt()`

Skip CSRF token validation for the route this endpoint produces. This is opt-in and scoped to **this endpoint only** — it never widens exemption to sibling routes. Use it for trusted machine-to-machine or webhook endpoints that authenticate with a bearer token or signature rather than a browser session cookie.

```typescript
import { endpoint } from '@putnami/application';

// api({ csrf: true }) enforces CSRF app-wide; this one webhook opts out.
export default endpoint()
  .csrfExempt()
  .body({ event: String })
  .handle(async (ctx) => {
    const body = await ctx.body();
    return { received: body.event };
  });
```

`.csrfExempt()` is sugar over the route's existing `csrfExempt` flag (the same flag `api()` routes set by default) — it does not introduce a separate CSRF code path. Endpoints default to **not** exempt.

### `.maxBodySize(bytes)`

Bound this route's request body at `bytes`, in place of the server's `maxBodySizeBytes` (1 MiB by default): raise it for a route that takes larger uploads, lower it for one that takes small ones. `0` lifts the limit on this route, for a handler that bounds the body itself.

```typescript
import { endpoint } from '@putnami/application';

export default endpoint()
  .maxBodySize(20 * 1024 * 1024)
  .handle(async (ctx) => {
    const form = await ctx.req.formData();
    return { files: form.getAll('file').length };
  });
```

The limit holds for every read of the body: `ctx.body()`, and `ctx.req`'s own `formData()`, `text()`, `json()`, `arrayBuffer()` and `body` stream. A `Content-Length` over it answers 413 before the handler runs; a body sent without a length (chunked) fails its read with the 413 once it passes the limit. A declared raw octet body (`.body(Binary(...))`) takes its declared `maxBytes` as the route's limit, gRPC calls bound each message themselves, and a function registered with `http().native()` reads the raw request outside the pipeline, unbounded.

### `.handle(handler)`

Provide the handler function. This finalises the endpoint definition and must be called last.

When `.body()` or `.returns()` use `Stream()`, `.handle()` produces a `StreamEndpointDefinition` (WebSocket/SSE). Otherwise it produces a standard `EndpointDefinition` (HTTP).

What the handler returns decides the answer:

| Return value | Answer |
|--------------|--------|
| Object or array | 200, serialized for the `Accept` header (see [Content Negotiation](#content-negotiation)) |
| String | 200 `text/plain` |
| `HttpResponse` | Sent as is |
| Fetch `Response` | Its status, headers and body as returned; a streamed body streams as it is produced |
| `undefined` | 204 No Content with no body, or the status set on `ctx.statusCode` when it is not 200; over Connect or gRPC, the empty message |

```typescript
import { endpoint, Uuid } from '@putnami/application';

const items = new Map<string, { name: string }>();

// DELETE /items/:id → 204 No Content
export const DELETE = endpoint()
  .params({ id: Uuid })
  .handle((ctx) => {
    items.delete(ctx.params.id);
  });
```

The empty answer passes through the endpoint's middleware, so `.cors()` or `.cache()` still apply to it.

A library that hands back a standard `Response`, such as the AI SDK's `toUIMessageStreamResponse()` or a proxied `fetch`, is returned as is: the client reads its status, its headers and its body as the library built them, and a streamed body reaches the client as it is produced. The endpoint's middleware decorates it like any other answer, a header it sets replacing the response's own whatever its case, and compression leaves a streamed body unbuffered. A proxied `fetch` is answered with the body `fetch` decoded, without the upstream's `Content-Encoding`. The framework does not read the body, so a `.returns()` schema is not checked against it.

```typescript
import { endpoint } from '@putnami/application';

// GET /upstream/status → the upstream's own status, headers and body
export const GET = endpoint().handle(() => fetch('https://example.com/status'));
```

### Streaming with `Stream()`

Wrap a schema in `Stream()` to mark it as a stream of messages. The streaming mode is derived from which slots are streams:

| `body` | `returns` | Mode | Transport |
| ----------- | ----------- | ------------- | -------------------- |
| `T` | `T` | Unary | REST (standard HTTP) |
| `T` | `Stream(T)` | Server-stream | SSE or WebSocket |
| `Stream(T)` | `T` | Client-stream | WebSocket |
| `Stream(T)` | `Stream(T)` | Bidirectional | WebSocket |

**Server-stream** — push events to the client:

```typescript
// src/api/events/ws.ts
import { endpoint, Stream } from '@putnami/application';

export default endpoint()
  .returns(Stream({ event: String, payload: String }))
  .handle(async (ctx) => {
    ctx.send({ event: 'welcome', payload: 'hello' });
    // handler runs until it returns, then the connection closes
  });
```

**Client-stream** — consume a stream of messages, return a final result:

```typescript
// src/api/upload/ws.ts
import { endpoint, Stream } from '@putnami/application';

export default endpoint()
  .body(Stream({ type: String, data: String }))
  .returns({ result: String })
  .handle(async (ctx) => {
    for await (const msg of ctx.messages()) {
      // process each incoming message
    }
    return { result: 'done' };
  });
```

**Bidirectional** — send and receive concurrently:

```typescript
// src/api/chat/[roomId]/ws.ts
import { endpoint, Stream, Uuid } from '@putnami/application';

export default endpoint()
  .params({ roomId: Uuid })
  .body(Stream({ type: String, data: String }))
  .returns(Stream({ event: String, payload: String }))
  .handle(async (ctx) => {
    ctx.send({ event: 'welcome', payload: ctx.params.roomId });
    for await (const msg of ctx.messages()) {
      ctx.send({ event: 'echo', payload: msg.data });
    }
    // A bidirectional handler ends with its terminal value
    return { event: 'closed', payload: ctx.params.roomId };
  });
```

The handler context adapts based on the streaming mode:

- `ctx.messages()` — available when body is `Stream()`, returns `AsyncIterable<T>`
- `ctx.send(data)` — available when returns is `Stream()`, pushes a message to the client

Schema validation applies to all stream messages automatically. Invalid messages are rejected before reaching the handler.

See [WebSockets & Streaming](websockets.md) for transport details, protocol negotiation, and plain handler objects.

## Full Example

A complete CRUD API using `endpoint()`:

```typescript
// src/api/users/get.ts
import { endpoint, Optional } from '@putnami/application';

export default endpoint()
  .query({ page: Optional(Number), limit: Optional(Number) })
  .handle((ctx) => {
    const { page, limit } = ctx.queryParams();
    return { users: [], page: page ?? 1, limit: limit ?? 20 };
  });
```

```typescript
// src/api/users/post.ts
import { endpoint, Email } from '@putnami/application';

export default endpoint()
  .body({ name: String, email: Email })
  .handle(async (ctx) => {
    const { name, email } = await ctx.body();
    const user = { id: crypto.randomUUID(), name, email };
    return { user };
  });
```

```typescript
// src/api/users/[id]/get.ts
import { endpoint, Uuid } from '@putnami/application';

export default endpoint()
  .params({ id: Uuid })
  .handle((ctx) => {
    return { user: { id: ctx.params.id } };
  });
```

```typescript
// src/api/users/[id]/put.ts
import { endpoint, Uuid, Email, Optional } from '@putnami/application';

export default endpoint()
  .params({ id: Uuid })
  .body({ name: Optional(String), email: Optional(Email) })
  .handle(async (ctx) => {
    const { name, email } = await ctx.body();
    return { user: { id: ctx.params.id, name, email } };
  });
```

```typescript
// src/api/users/[id]/delete.ts
import { endpoint, Uuid } from '@putnami/application';

export default endpoint()
  .params({ id: Uuid })
  .handle((ctx) => {
    return { deleted: true, id: ctx.params.id };
  });
```

## Multi-Method Routes

Use `endpoint()` with named exports in `route.ts` files:

```typescript
// src/api/items/route.ts
import { endpoint, Uuid, Optional } from '@putnami/application';

export const GET = endpoint()
  .query({ category: Optional(String) })
  .handle((ctx) => {
    return { items: [] };
  });

export const POST = endpoint()
  .body({ name: String, price: Number })
  .handle(async (ctx) => {
    const item = await ctx.body();
    return { created: item };
  });
```

## Error Handling

A request whose JSON body does not parse answers `400 Bad Request`, never 500, as soon as the handler or the `.body()` validation reads the body:

```
POST /users
Content-Type: application/json
{"name": 

→ 400 { "statusCode": 400, "message": "Malformed JSON body", "error": "Bad Request" }
```

Under a first-party client contract, the same error leaves as the `{ code, error, message }` envelope. An empty body is no body: `ctx.body()` returns `undefined`, and a declared `.body()` schema reports its required fields.

A declared `.body()` schema with no file field is checked in the async frame that reads the body. With `maxBodySizeBytes: 0`, `ctx.body()` takes as many promise turns as `JSON.parse(await req.text())`. A middleware that reads or replaces `ctx.body` before the check keeps its own accessor, and the check wraps it.

Validation errors return a `400 Bad Request` with a descriptive message and a structured list of issues:

```
POST /users
Content-Type: application/json
{ "name": "John" }

→ 400 { "message": "body.email is required", "errors": [{ "field": "body.email", "message": "body.email is required" }] }
```

```
POST /users
Content-Type: application/json
{ "name": "John", "email": "invalid" }

→ 400 { "message": "body.email must be a valid email address", "errors": [{ "field": "body.email", "message": "body.email must be a valid email address" }] }
```

Multiple validation errors are combined:

```
POST /users
Content-Type: application/json
{}

→ 400 { "message": "body.name is required; body.email is required", "errors": [
  { "field": "body.name", "message": "body.name is required" },
  { "field": "body.email", "message": "body.email is required" }
] }
```

An API whose contract wants another answer to a rejected input, such as `422 {"errors": {"<field>": ["..."]}}`, keeps its `.body()` schema and reshapes the rejection in the global [`onError`](http-server.md#global-error-handler-onerror) of `http()`. The rejection is a `BadRequestException` whose `getResponse()` holds the `errors` above; any other error falls through to the default answer:

```typescript
import { api, application, BadRequestException, http, json, logger } from '@putnami/application';

export const app = () =>
  application()
    .use(
      http({
        onError: (error) => {
          if (!(error instanceof BadRequestException)) return undefined;
          const body = error.getResponse() as { errors?: { field: string; message: string }[] };
          if (!Array.isArray(body?.errors)) return undefined;
          const errors: Record<string, string[]> = {};
          for (const e of body.errors) (errors[e.field.replace(/^body\./, '')] ??= []).push(e.message);
          return json({ errors }, { status: 422 });
        },
      }),
    )
    .use(logger())
    .use(api());
```

With an endpoint `.body({ email: String, password: String })`:

```
POST /signup
Content-Type: application/json
{ "email": "a@b.c" }

→ 422 { "errors": { "password": ["body.password is required"] } }
```

`onError` runs for every route the server answers, before the default answer, so a route under `api({ client })` would lose the `{ code, error, message }` envelope its generated client reads: when the server mixes both, test the request path in `onError` and return `undefined` for the others. Declare the new answer with `.throws(422, 'Validation failed', { errors: MapOf(String, ArrayOf(String)) })` so the OpenAPI document matches.

The 401 and 403 of `.secure()` reshape the same way: see [Shaping the 401 and 403](./authentication.md#shaping-the-401-and-403).

## Content Negotiation

Responses are automatically serialized based on the request's `Accept` header. When a handler returns an object or array, the framework picks the best format:

| Accept Header | Response Format |
|---------------|----------------|
| `application/json` (or `*/*`) | JSON (default) |
| `text/plain` | YAML as plain text (human-readable) |
| `text/html` | JSON wrapped in a minimal HTML page |
| `application/xml` / `text/xml` | Simple XML serialization |
| `application/yaml` / `text/yaml` | YAML serialization |

If the client requests a type that isn't supported, a `406 Not Acceptable` response is returned.

```
GET /users/1
Accept: application/xml

→ 200
Content-Type: application/xml; charset=utf-8
<?xml version="1.0" encoding="UTF-8"?>
<root><id>1</id><name>John</name></root>
```

Handlers that return a `HttpResponse`, a fetch `Response` or a plain string bypass content negotiation — they are sent as-is.

## OpenAPI Spec Generation

Routes defined with `endpoint()` are automatically discoverable. Add the `openapi()` plugin next to `api()` to generate a complete OpenAPI 3.0.3 specification with zero extra annotations; after warmup, `spec()` returns it:

```typescript
import { api, application, openapi } from '@putnami/application';

const openapiPlugin = openapi({
  title: 'My API',
  version: '1.0.0',
  servers: [{ url: 'https://api.example.com' }],
});

application().use(api()).use(openapiPlugin);

// After warmup
const spec = openapiPlugin.spec();
```

The generator maps:
- `.params()` → OpenAPI path parameters
- `.query()` → OpenAPI query parameters
- `.headers()` → OpenAPI header parameters (`in: "header"`)
- `.body()` → OpenAPI request body (`application/json` or `application/x-www-form-urlencoded`)
- `.returns()` → OpenAPI 200 response schema
- `.returns(status, ...)` → OpenAPI multi-status responses
- `.throws(status, ...)` → OpenAPI error responses (4xx/5xx)
- `.description()` → OpenAPI operation `description`
- `.secure()` → OpenAPI `security` requirement + `components.securitySchemes`
- `Desc('...', type)` → OpenAPI property `description`
- `Uuid`, `Email`, `Int` → `format` hints (`uuid`, `email`, `int64`)
- `ArrayOf()` → `type: array` with `items`
- `Optional()` → `required: false`

Security metadata from `.secure(options)` is automatically propagated: when any route has security, a `bearerAuth` (JWT) security scheme is added to `components.securitySchemes`, and each secured operation gets a `security` entry with roles/scopes.

You can also use `generateOpenApiSpec()` directly with an array of `DiscoveredRoute` objects, or access the tracked routes via `apiPlugin.routes`.

### Build-Time Generation

During `putnami build`, the `openapi()` plugin writes the spec to `schema/openapi.json`, a committed path, and registers it as a build asset; `output: false` keeps it in `.gen/schema/openapi.json`. Other tools (Go, Python, Java clients, etc.) can consume it directly:

```typescript
app.use(api()).use(
  openapi({
    title: 'User Service',
    version: '1.0.0',
    description: 'User management API',
    servers: [{ url: 'https://api.example.com' }],
  }),
);
```

## Response Validation

When `NODE_ENV` is not `production`, routes with a `.returns()` schema validate the handler's response at runtime. Contract mismatches are logged as warnings — the response is still delivered so the dev server stays running:

```
WARN [response-validation] /users — response.email is required
```

This catches common issues early:
- Missing required fields in the response
- Wrong value types (returning a number where a string is expected)
- Constraint violations (e.g. returning an invalid UUID)

Response validation is skipped for:
- `HttpResponse` instances (opaque responses)
- `undefined`/`null` returns
- Non-JSON string returns
- Production builds (`NODE_ENV=production`)

## Next Steps

- Learn about [File-based Routing](file-based-routing.md) for route conventions
- See [WebSockets & Streaming](websockets.md) for real-time communication with `Stream()`
- Check [HTTP Server](http-server.md) for middleware and request handling
- See [TypeScript ↔ Go Parity](contributing/go-parity.md) for how these capabilities map to the Go framework
- See [API Reference](api-reference.md) for the complete API
