# Authentication

`authenticate()` turns the credentials of a request into one typed principal on `ctx.user`. It composes **strategies**: small functions that each read one kind of credential and resolve a principal, or nothing. `.secure()` then decides what that principal may do (see [Security](./security.md#access-control-secure)).

## Quick start

Register `authenticate()` before every route, so each endpoint only declares what it requires. The secret lives in one module, `src/jwt.ts`, so the strategy and the signer cannot drift:

```ts
export const JWT_SECRET = process.env['JWT_SECRET'] ?? '';
```

In `src/main.ts`:

```ts
import { application, authenticate, hmacJwtStrategy, http } from '@putnami/application';
import { JWT_SECRET } from './jwt';

export const app = () =>
  application().use(http({ port: 3000 }).prepend(authenticate({ anyOf: [hmacJwtStrategy({ secret: JWT_SECRET })] })));
```

Sign-in issues the token with `signHmacJwt` and the same secret, in `src/app/login/post.ts`:

```ts
import { endpoint, signHmacJwt } from '@putnami/application';
import { JWT_SECRET } from '../../jwt';

export default endpoint()
  .body({ username: String })
  .handle(async (ctx) => {
    const { username } = await ctx.body();
    // Check the credentials first.
    return { token: signHmacJwt({ secret: JWT_SECRET, claims: { sub: username }, expiresIn: 3600 }) };
  });
```

The next request sends `Authorization: Bearer <token>` to `src/app/me/get.ts`:

```ts
import { endpoint } from '@putnami/application';

export default endpoint()
  .secure()
  .handle((ctx) => ({ user: ctx.user?.sub }));
```

A request without a valid token reaches `/me` with `ctx.user` unset, and `.secure()` answers `401`. `signHmacJwt({ secret, claims, expiresIn, issuer?, audience? })` sets `iat` and an `exp` of `expiresIn` seconds, and the `iss` and `aud` the strategy's `issuer` and `audience` check; given the several secrets of a rotation, it signs with the first. A token past its `exp` resolves nothing.

## Shaping the 401 and 403

By default `.secure()` answers `401 {"error":"Unauthorized"}` and `403 {"error":"Forbidden"}`, or problem details under `problemDetails`. An API with a fixed error format keeps `.secure()` and reshapes the refusal in the global [`onError`](./http-server.md#global-error-handler-onerror) of `http()`, as the 422 recipe of the [endpoint builder](./endpoint-builder.md) does for a rejected input. The handler receives a bare `UnauthorizedException` or `ForbiddenException`, which names no scope, role or client; the decision is still logged and counted. Only a response it returns, such as `json(body, { status })`, replaces the refusal: when it returns `undefined`, a plain value or throws, the default body answers, so a catch-all handler never turns a refusal into a 500:

```ts
import { application, ForbiddenException, http, json, UnauthorizedException } from '@putnami/application';

export const app = () =>
  application().use(
    http({
      onError: (error) => {
        if (error instanceof UnauthorizedException) return json({ errors: { token: ['is missing'] } }, { status: 401 });
        if (error instanceof ForbiddenException) return json({ errors: { token: ['is not allowed'] } }, { status: 403 });
        return undefined;
      },
    }),
  );
```

A request to `/me` without a valid token then answers `401 {"errors":{"token":["is missing"]}}`. The handler also sees the exceptions a route throws, and it runs before problem details. A gRPC or Connect call and a first-party WebSocket admission keep their protocol's refusal: the handler does not see it.

## How `authenticate()` composes strategies

`authenticate()` takes exactly one of two combinators:

| Option | Behavior |
| --- | --- |
| `anyOf` | Strategies run in order; the first that resolves a principal wins and the rest are skipped. |
| `allOf` | Every strategy must resolve a principal; the principals are merged in declaration order, a later one winning on a claim collision. If one resolves nothing, the request has no identity. |

It never rejects a request: an unauthenticated request proceeds with `ctx.user` unset, and authorization stays with `.secure()`. It is first-win at the chain level: when an earlier resolver already set `ctx.user`, it does nothing. A strategy that throws counts as "did not authenticate". It throws at startup when neither combinator holds a strategy, or when both do.

Register it with `authenticate()` rather than a hand-written middleware: `authenticate()` records itself on the request, so a first-party WebSocket replays it against the request it rebuilds from its init frame.

## Built-in strategies

| Strategy | Credential | Verifies with |
| --- | --- | --- |
| `hmacJwtStrategy(options)` | `Authorization: <scheme> <jwt>`, or a named cookie, HS256 | A shared HMAC key |
| `bearerJwtStrategy(options?)` | `Authorization: Bearer <jwt>`, RS256 or ES256 | The JWKS of the active [OAuth](./oauth.md) service |
| `apiKeyStrategy(options)` | A static key in a header, `X-Api-Key` by default | A constant-time comparison with the configured keys |
| `introspectionStrategy(options)` | `Authorization: Bearer <token>`, opaque | An RFC 7662 introspection endpoint |

Every strategy fails closed: a missing, malformed or invalid credential resolves nothing.

### HS256 JWTs: `hmacJwtStrategy`

For an application that signs its own tokens with a shared secret, such as an existing API that sends `Authorization: Token <jwt>`:

```ts
import { authenticate, hmacJwtStrategy } from '@putnami/application';

export const identity = authenticate({
  anyOf: [hmacJwtStrategy({ secret: process.env['JWT_SECRET'] ?? '', scheme: 'Token' })],
});
```

| Option | Default | Meaning |
| --- | --- | --- |
| `secret` | required | The HMAC-SHA256 key, or several keys during a rotation: a token signed with any one verifies. An empty key throws at startup. |
| `scheme` | `'Bearer'` | The word before the token in `Authorization`, compared case-insensitively. A value that is not one word throws at startup. |
| `cookie` | none | The name of a cookie that carries the token, read when `Authorization` carries none under the scheme. A value that is not one word throws at startup. |
| `issuer` | none | When set, the `iss` claim must be one of these. |
| `audience` | none | When set, the `aud` claim must contain one of these. |
| `allowMissingExpiration` | `false` | Accepts a token without `exp`. By default such a token is refused, so a leaked token cannot be replayed forever. |
| `clockToleranceSeconds` | `0` | Clock skew tolerated on `exp` and `nbf`. A value that is not a finite number, 0 or more, throws at startup. |

`signHmacJwt` issues such a token from the same `secret`, `issuer` and `audience` (see the [quick start](#quick-start)). Only `HS256` is accepted: a token whose header names `none` or another algorithm resolves nothing. The verified claims become the principal, of kind `user` unless the token carries its own `kind` claim. It is the TypeScript twin of `security.JWT` in the Go framework.

The OpenAPI document still announces a bearer scheme, and the first-party generated clients send `Authorization: Bearer`. To serve them alongside clients that send `Token`, compose two strategies over the same key:

```ts
import { authenticate, hmacJwtStrategy } from '@putnami/application';

const secret = process.env['JWT_SECRET'] ?? '';

export const identity = authenticate({
  anyOf: [hmacJwtStrategy({ secret, scheme: 'Token' }), hmacJwtStrategy({ secret })],
});
```

Server-rendered pages keep the same token in an httpOnly cookie: `cookie` names it, and a request whose `Authorization` header carries no token under the scheme is read from that cookie. `verifyHmacJwt(token, options)` verifies a token given as a string, under the same options but `scheme` and `cookie`, and returns its claims, or `undefined` when it does not verify:

```ts
import { authenticate, hmacJwtStrategy, verifyHmacJwt } from '@putnami/application';

const secret = process.env['JWT_SECRET'] ?? '';

export const identity = authenticate({
  anyOf: [hmacJwtStrategy({ secret, scheme: 'Token', cookie: 'session' })],
});

export const userOf = (token: string) => verifyHmacJwt(token, { secret })?.sub;
```

A browser sends the cookie with cross-site requests too: the [origin guard](./security.md#origin-guard), on by default, refuses a state-changing cross-site request before its handler, so keep it on for routes a cookie authenticates; it admits same-site requests and skips `minimal` routes, which `http({ csrf: true })` covers ([CSRF protection](./security.md#csrf-protection-token-based)).

### JWKS JWTs: `bearerJwtStrategy`

Verifies an RS256 or ES256 bearer token through the active OAuth service and its cached JWKS; it never accepts HS256. Without an active OAuth service it resolves nothing.

```ts
import { authenticate, bearerJwtStrategy } from '@putnami/application';

export const identity = authenticate({
  anyOf: [bearerJwtStrategy({ issuer: 'https://auth.example.com', audience: 'orders-api' })],
});
```

### API keys: `apiKeyStrategy`

```ts
import { apiKeyStrategy, authenticate } from '@putnami/application';

export const identity = authenticate({
  anyOf: [apiKeyStrategy({ keys: [process.env['INGEST_KEY'] ?? ''], header: 'X-Api-Key', scopes: ['ingest'] })],
});
```

A match resolves a principal of kind `apikey` with the configured `subject` (default `apikey`) and `scopes`.

### Opaque tokens: `introspectionStrategy`

Sends the bearer token to an RFC 7662 endpoint, given by `endpoint` or discovered from `issuer`, and trusts only an active answer. It caches active results under a SHA-256 key when given a `cache`, bounds each call with `timeoutMs`, and can shed load through a circuit `breaker`.

```ts
import { authenticate, introspectionStrategy, MemoryIntrospectionCache } from '@putnami/application';

export const identity = authenticate({
  anyOf: [
    introspectionStrategy({
      issuer: 'https://auth.example.com',
      clientId: 'orders-api',
      clientSecret: process.env['INTROSPECTION_SECRET'],
      cache: new MemoryIntrospectionCache(),
    }),
  ],
});
```

## Writing a strategy

A strategy is a function of the request context that returns a `Principal`, `undefined`, or a promise of either:

```ts
import { type AuthStrategy, authenticate, extractAuthorizationToken, timingSafeEqual } from '@putnami/application';

const SERVICE_TOKEN = process.env['SERVICE_TOKEN'] ?? '';

const serviceTokenStrategy: AuthStrategy = (ctx) => {
  const token = extractAuthorizationToken(ctx, 'Service');
  if (!SERVICE_TOKEN || !token || !timingSafeEqual(token, SERVICE_TOKEN)) {
    return undefined;
  }
  return { sub: 'reporting-service' };
};

export const identity = authenticate({ anyOf: [serviceTokenStrategy] });
```

Return `undefined` for a missing or invalid credential rather than throwing, and compare secrets in constant time, as `timingSafeEqual` does.

## See also

- [Security](./security.md) — `.secure()`, CSRF, CORS and rate limiting
- [OAuth](./oauth.md) — the OAuth2 client and the JWKS `bearerJwtStrategy` verifies with
- [Go parity](./contributing/go-parity.md) — the Go counterparts of each strategy
