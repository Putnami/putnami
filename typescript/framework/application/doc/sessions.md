# Sessions

Session management with pluggable storage backends.

## Overview

The Application framework provides a flexible session management system with multiple storage backends: cookie-based, in-memory, and database-backed sessions.

## Basic Usage

```typescript
import { useSession, setSession, deleteSession } from '@putnami/application';

// In a route handler
export async function POST(ctx: HttpRequestContext) {
  // Store a value in the session
  setSession('userId', 123);
  
  // Retrieve a value
  const userId = useSession<number>('userId');
  
  // Delete a specific key
  deleteSession('userId');
  
  return { success: true };
}
```

## Configuration

Configure sessions via YAML:

```yaml
session:
  store: 'cookie'           # 'cookie' | 'memory' | 'database'
  cookieName: 'session'
  cookieSecret: '...'        # Required to use sessions: a 64-character hex key or any secret of 32+ characters
  ttl: 604800                # 1 week in seconds
```

`cookieSecret` is sensitive: `infra/requirements.json` lists it as `session.cookieSecret`, and Cloud publish skips its value in every `conf/env*.yaml` file. Store it as a Cloud secret with `putnami cloud secrets set <app> session.cookieSecret --env <env> --from-stdin`. The app starts without it; the first cookie access fails.

An app that already keeps its secret in an environment variable, such as `AUTH_SECRET`, reads it in one line of `conf/.env.yaml`, through the configuration's [`${VAR}` interpolation](../../runtime/doc/configuration.md#environment-variable-interpolation):

```yaml
session:
  cookieSecret: ${AUTH_SECRET}
```

`putnami serve` reads the variable from the shell, and a compiled executable, which embeds `conf/.env.yaml`, from the host it runs on. A cached `putnami test` holds no variable the project does not declare in `options.test.capabilities`: give the tests their own secret in `conf/.env.test.yaml` instead, which outranks the base file. The committed line holds no secret: Cloud publish skips the field as it skips any value, and `infra/requirements.json` names the key only. When `AUTH_SECRET` is not set, the reference stays as written and the first cookie access fails with `session.cookieSecret is not set: it reads the environment variable AUTH_SECRET, which is not set`, rather than encrypting sessions under the text `${AUTH_SECRET}`.

The `oAuth2()` plugin declares the `session` block in `schema/config.json`. An app that uses sessions without that plugin declares the block itself, for example with `configToken(SessionConfig)` at module level.

### Generating Secrets

`cookieSecret` takes either form:

- A hex key of exactly the cipher's key length, 64 characters for the default `aes-256-gcm`: the key itself.
- Any other secret of at least 32 characters, such as an existing base64 `AUTH_SECRET`: the key is derived from it with HKDF-SHA256, so an app moving its secret keeps it as it is.

HKDF does not slow down guessing: the secret must be random, never a passphrase. A hex key of any other length, or with a stray character, is no key: it is derived like any other secret, into a different key. A shorter secret is refused at the first cookie access. Changing the secret, its form or the algorithm makes the cookies already issued read as empty sessions.

```bash
# Generate cookieSecret (32 bytes)
node -e "console.log(require('crypto').randomBytes(32).toString('base64url'))"
```

## Store Types

### Cookie Store (Default)

Encrypted client-side storage. Data is encrypted and stored in cookies.

**Pros:**
- No server-side storage required
- Works across multiple servers (stateless)
- Automatic expiration

**Cons:**
- Limited size (4KB per cookie)
- Sent with every request

**Configuration:**

```yaml
session:
  store: 'cookie'
  cookieName: 'session'
  cookieSecret: 'your-32-byte-secret'
  ttl: 604800
```

### Memory Store

Server-side storage with TTL expiration. Data is stored in memory.

**Pros:**
- No size limits
- Fast access
- Automatic expiration

**Cons:**
- Lost on server restart
- Not shared across servers

**Configuration:**

```yaml
session:
  store: 'memory'
  ttl: 3600  # 1 hour
```

### Database Store

PostgreSQL-backed storage. Requires `@putnami/database` package.

**Pros:**
- Persistent across restarts
- Shared across servers
- No size limits

**Cons:**
- Requires database connection
- Slower than memory/cookie

**Setup:**

1. Install the SQL package:
```bash
putnami deps add @putnami/database
```

2. Import it (auto-registers the store):
```typescript
import '@putnami/database';
```

3. Configure:
```yaml
session:
  store: 'database'
database:
  default:
    host: 'localhost'
    database: 'myapp'
    user: 'postgres'
    password: 'password'
```

## Session API

### Setting Values

```typescript
import { setSession } from '@putnami/application';

// Set a single value
setSession('userId', 123);
setSession('username', 'john');
setSession('preferences', { theme: 'dark' });
```

### Getting Values

```typescript
import { useSession } from '@putnami/application';

// Get a value with type safety
const userId = useSession<number>('userId');
const username = useSession<string>('username');
const preferences = useSession<{ theme: string }>('preferences');
```

### Deleting Values

```typescript
import { deleteSession, deleteSessionAll } from '@putnami/application';

// Delete a specific key
deleteSession('userId');

// Clear entire session
deleteSessionAll();
```

### Getting All Session Data

```typescript
import { useSessionAll } from '@putnami/application';

interface SessionData {
  userId: number;
  username: string;
  preferences: { theme: string };
}

const session = useSessionAll<SessionData>();
```

### Setting All Session Data

```typescript
import { setSessionAll } from '@putnami/application';

setSessionAll({
  userId: 123,
  username: 'john',
  preferences: { theme: 'dark' },
});
```

### Checking Session Existence

```typescript
import { useSession } from '@putnami/application';

const userId = useSession<number>('userId');
if (userId !== undefined) {
  // the session holds a user
}
```

## Use Cases

### User Authentication

```typescript
// src/api/login/post.ts
import type { HttpRequestContext } from '@putnami/application';
import { setSession, unauthorized } from '@putnami/application';

export async function POST(ctx: HttpRequestContext) {
  const { email, password } = await ctx.body<{ email: string; password: string }>();

  // Verify credentials
  const user = await verifyUser(email, password);
  if (!user) {
    return unauthorized();
  }
  
  // Store user in session
  setSession('userId', user.id);
  setSession('email', user.email);
  
  return { success: true, user };
}
```

### Protected Routes

```typescript
// Middleware to check authentication
import type { HttpMiddleware } from '@putnami/application';
import { useSession, unauthorized } from '@putnami/application';

const authMiddleware: HttpMiddleware = async (ctx, next) => {
  const userId = useSession<number>('userId');

  if (!userId) {
    return unauthorized();
  }
  
  // Add user to context
  (ctx as any).user = { id: userId };
  
  return next();
};
```

`ctx.user` is the framework's identity member, which its identity resolver (the `oAuth2()` plugin's, or `authenticate()` with its strategies) sets before `.secure()` checks it ([Security](security.md)); a middleware that writes it by hand, as this sketch does, stands in for that resolver. Per-request data of your own is a request-scoped provider read with `.inject()`.

### Shopping Cart

```typescript
// src/api/cart/get.ts
import type { HttpRequestContext } from '@putnami/application';
import { useSession } from '@putnami/application';

export function GET(ctx: HttpRequestContext) {
  const cart = useSession<Array<{ id: string; quantity: number }>>('cart') || [];
  return { cart };
}

// src/api/cart/post.ts
export async function POST(ctx: HttpRequestContext) {
  const { productId, quantity } = await ctx.body<{ productId: string; quantity: number }>();
  
  const cart = useSession<Array<{ id: string; quantity: number }>>('cart') || [];
  cart.push({ id: productId, quantity });
  
  setSession('cart', cart);
  
  return { cart };
}
```

## Custom Session Store

Create custom session stores by implementing `SessionStore`:

```typescript
import { registerSessionStore, type SessionStore } from '@putnami/application';

class RedisSessionStore implements SessionStore {
  constructor(private redis: RedisClient) {}

  get<T>(sessionId: string, key: string): T | undefined {
    const data = this.redis.get(`${sessionId}:${key}`);
    return data ? JSON.parse(data) : undefined;
  }

  set<T>(sessionId: string, key: string, value: T): void {
    this.redis.set(`${sessionId}:${key}`, JSON.stringify(value));
  }

  delete(sessionId: string, key: string): void {
    this.redis.del(`${sessionId}:${key}`);
  }

  getAll<S>(sessionId: string): S {
    const keys = this.redis.keys(`${sessionId}:*`);
    const data: any = {};
    for (const key of keys) {
      const value = this.redis.get(key);
      data[key.replace(`${sessionId}:`, '')] = JSON.parse(value);
    }
    return data as S;
  }

  setAll<S>(sessionId: string, session: S): void {
    for (const [key, value] of Object.entries(session as Record<string, unknown>)) {
      this.redis.set(`${sessionId}:${key}`, JSON.stringify(value));
    }
  }

  deleteAll(sessionId: string): void {
    this.redis.del(this.redis.keys(`${sessionId}:*`));
  }

  exists(sessionId: string): boolean {
    return this.redis.exists(sessionId) > 0;
  }
}

// Register the store
registerSessionStore('redis', () => new RedisSessionStore(redisClient));

// Use it
// session:
//   store: 'redis'
```

### Asynchronous Stores

A store whose backend answers asynchronously, such as a database, implements `AsyncSessionStore`. The session API stays synchronous:

1. Before the handler runs, the HTTP plugin calls `loadAsync` once with the session ID from the `<cookieName>_id` cookie. A request without that cookie loads nothing.
2. `useSession`, `setSession` and `deleteSession` read and change a copy of the session that belongs to the request. Implement the synchronous methods with `requestSessionData`, `writeRequestSession` and `removeRequestSession`.
3. After the response, even a failed one, the plugin calls `saveAsync`, or `removeAsync` when the session is empty. A request that changed nothing writes nothing.

Each request reads the stored session when it starts, so a value one request wrote is the value the next request sees. The cookie carries only the session ID.

```typescript
import {
  type AsyncSessionStore,
  registerSessionStore,
  removeRequestSession,
  requestSessionData,
  writeRequestSession,
} from '@putnami/application';

class KeyValueSessionStore implements AsyncSessionStore {
  readonly asyncSession = true as const;

  get<T>(id: string, key: string): T | undefined {
    return this.getAll<Record<string, unknown>>(id)[key] as T | undefined;
  }
  set<T>(id: string, key: string, value: T): void {
    this.setAll(id, { ...this.getAll<Record<string, unknown>>(id), [key]: value });
  }
  delete(id: string, key: string): void {
    const { [key]: _removed, ...rest } = this.getAll<Record<string, unknown>>(id);
    this.setAll(id, rest);
  }
  getAll<S>(_id: string): S {
    return requestSessionData<S>();
  }
  setAll<S>(id: string, session: S): void {
    writeRequestSession(id, session as Record<string, unknown>);
  }
  deleteAll(id: string): void {
    removeRequestSession(id);
  }
  exists(id: string): boolean {
    return Object.keys(this.getAll(id)).length > 0;
  }

  async loadAsync(id: string) { return (await kv.get(id)) ?? {}; }
  async saveAsync(id: string, data: Record<string, unknown>) { await kv.set(id, data); }
  async removeAsync(id: string) { await kv.delete(id); }
}

registerSessionStore('kv', () => new KeyValueSessionStore());
```

## Best Practices

1. **Use secure secrets** - Generate strong random secrets for cookie encryption
2. **Set appropriate TTL** - Balance security and user experience
3. **Don't store sensitive data** - Use sessions for identifiers, not secrets
4. **Clear sessions on logout** - Always call `deleteSessionAll()` on logout
5. **Choose the right store** - Cookie for stateless, memory for single-server, database for multi-server

## Next Steps

- Learn about [OAuth](oauth.md) for authentication flows
- Explore [HTTP Server](http-server.md) for middleware
- Check [API Reference](api-reference.md) for complete session API
