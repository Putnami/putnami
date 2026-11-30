# Structure business logic with DI

You will create a service layer with dependency injection, organize it into a module, and inject it into API endpoints.

## Steps

### 1) Define a service

Services are plain classes. Dependencies come through the constructor:

```ts
// src/services/user.service.ts
export class UserService {
  constructor(private db: DatabaseService) {}

  async getUser(id: string) {
    return this.db.query(`SELECT * FROM users WHERE id = $1`, [id]);
  }

  async listUsers() {
    return this.db.query(`SELECT * FROM users`);
  }
}
```

No decorators, no framework imports — just a class.

### 2) Register providers

In `src/main.ts`, register services with explicit dependencies:

```ts
import { application, http, api } from '@putnami/application';

export const app = () =>
  application()
    .use(http())
    .use(api())
    .provide(DatabaseService)
    .provide(UserService, { deps: [DatabaseService] });
```

The `deps` array tells the DI container what to pass to the constructor, in order.

### 3) Inject into endpoints

Use `.inject()` on `endpoint()`, `loader()`, or `action()` builders. An endpoint handler reads the resolved dependencies on `ctx.deps`; a loader or action handler receives them as its first argument, `(deps, ctx)`:

```ts
// src/api/users/get.ts
import { endpoint } from '@putnami/application';
import { UserService } from '../../services/user.service';

export default endpoint()
  .inject({ users: UserService })
  .handle(async (ctx) => {
    return { users: await ctx.deps.users.listUsers() };
  });
```

```ts
// src/api/users/[id]/get.ts
import { endpoint, Uuid } from '@putnami/application';
import { UserService } from '../../../services/user.service';

export default endpoint()
  .params({ id: Uuid })
  .inject({ users: UserService })
  .handle(async (ctx) => {
    const user = await ctx.deps.users.getUser(ctx.params.id);
    if (!user) throw new HttpException('User not found', 404);
    return { user };
  });
```

### 4) Group into modules

When your service layer grows, group related providers into modules with explicit contracts:

```ts
// src/modules/auth.module.ts
import { module } from '@putnami/application';

export const authModule = module('auth')
  .require(DatabaseService)                              // Must exist in parent
  .provide(AuthService, { deps: [DatabaseService] })     // Public — usable by endpoints
  .provide(TokenValidator, { visibility: 'private' });   // Private — internal to module
```

Mount the module in your application:

```ts
export const app = () =>
  application()
    .use(http())
    .use(api())
    .provide(DatabaseService)
    .use(authModule);
```

### 5) Use scoped providers for per-request state

Mark providers as `scoped` to get a fresh instance per HTTP request:

```ts
export const app = () =>
  application()
    .provide(RequestContext, { scope: 'scoped' })
    .provide(AuditLogger, { deps: [RequestContext] });
```

Scoped providers are automatically resolved per request when injected into endpoints.

Data computed from the request, such as the caller's tenant, is a scoped provider too: its factory reads the request, and the handler reads the value, typed, on `ctx.deps`:

```ts
import { application, endpoint, type HttpRequestContext } from '@putnami/application';
import { useContext } from '@putnami/runtime';

class Tenant {
  constructor(readonly id: string) {}
}

export const app = () =>
  application().provide(
    Tenant,
    () => new Tenant(useContext<HttpRequestContext>().req.headers.get('x-tenant') ?? 'public'),
    { scope: 'scoped' },
  );

// src/api/whoami/get.ts
export default endpoint()
  .inject({ tenant: Tenant })
  .handle((ctx) => ({ tenant: ctx.deps.tenant.id }));
```

The factory is synchronous, and no application middleware adds typed members to `ctx` beyond the framework's `ctx.user`; see [Request-scoped context](/docs/frameworks/typescript/dependency-injection#request-scoped-context). Options several routes share, such as a guard and the services they inject, are an [endpoint preset](/docs/frameworks/typescript/api#endpoint-presets).

### 6) Test with fork

Fork the DI context and override providers for test isolation:

```ts
import { describe, test, expect } from 'bun:test';
import { ContainerContext, provide } from '@putnami/runtime';

describe('UserService', () => {
  test('lists users', async () => {
    await using ctx = new ContainerContext('test');
    ctx.register(provide(DatabaseService, () => ({
      query: async () => [{ id: '1', name: 'Alice' }],
    })));
    ctx.register(provide(UserService, { deps: [DatabaseService] }));
    await ctx.start();

    const users = ctx.get(UserService);
    const result = await users.listUsers();
    expect(result).toHaveLength(1);
  });
});
```

## Next steps

- See the [Dependency Injection reference](/docs/frameworks/typescript/dependency-injection) for scopes, tags, lazy providers, and tracing
- Add [persistence](/docs/how-to/add-persistence) for database-backed services
- Add [authentication](/docs/how-to/add-authentication) to protect injected endpoints

> **Companion sample:** [`typescript/samples/05-dependency-injection`](https://github.com/putnami/putnami/tree/main/typescript/samples/05-dependency-injection) — run `putnami serve @example/05-dependency-injection` to see DI in action.

You now have a service layer with dependency injection, organized into modules, injected into type-safe endpoints, and testable in isolation.
