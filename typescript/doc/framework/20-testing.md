# Testing

Putnami uses Bun's native test runner for fast, integrated testing. Run tests with the CLI to automatically detect impacted projects and optimize test execution.

## Running tests

### Basic commands

```bash
# Run tests for impacted projects only
putnami test --impacted

# Run all tests
putnami test --all

# Run tests for specific project
putnami test my-project

# Watch mode
putnami test . --watch
```

### Test files run in parallel

The test files of a project run in parallel, in as many processes as the task's CPU budget grants, up to 8. Each file starts with its own globals and its own modules, so import what a file needs in that file: nothing another file loaded, registered or mocked is there.

Two files must not write the same database, port or path. `provision()` gives each file that calls it a database of its own (see [Testing with database](#testing-with-database)). The files run one after the other, in one process:

- in a project with a database, when a test file can reach it without `provision()`: neither the file nor a local module it imports imports `provision`, and one of them imports `@putnami/database` or another driver, or starts the application with `createTestApp`. Two such files would share its tables;
- when the project says so, for another resource its files share:

```json
{
  "options": {
    "@putnami/typescript:test": { "parallel": "false" }
  }
}
```

`"parallel": "true"` or a number of processes, there or as `--parallel=<n>`, runs the files in parallel whatever they import. Vitest and Jest keep their own setting.

### Tests without the CLI

`bun test` alone runs a project's tests, a web app's included. When the test app reads a generated output (the route modules `react()` serves) that is missing or stale, `createTestApp` runs the generate step in process before the build; under `putnami test` the CLI has already run it. The first run can take longer than Bun's 5-second hook timeout, so give the `beforeAll` that creates the app a larger one:

```ts
import { beforeAll } from 'bun:test';
import { createTestApp, type TestApp } from '@putnami/application/testing';
import { react } from '@putnami/web';

let app: TestApp;

beforeAll(async () => {
  app = await createTestApp({ plugins: [react()] });
}, 120_000);
```

What counts as stale, the lock concurrent runs share and `generate: false` are in the [testing guide](https://github.com/putnami/putnami/blob/main/typescript/framework/application/doc/testing.md#tests-without-the-cli).

### Test file patterns

Tests are discovered by these patterns:

- `**/*.test.ts`
- `**/*.spec.ts`
- `test/**/*.ts`

## Unit testing

### Testing services with a forked context

Register the production providers in a `ContainerContext` once. In each test,
fork it and override the providers you replace with test doubles. The fork
leaves the original untouched:

```ts
// src/users/users.service.test.ts
import { describe, test, expect, mock } from 'bun:test';
import { ContainerContext, provide } from '@putnami/runtime';
import { UserService } from './users.service';
import { UserRepository } from './users.repository';

const base = new ContainerContext('test');
base.register(provide(UserRepository));
base.register(provide(UserService, { deps: [UserRepository] }));

describe('UserService', () => {
  test('getUser returns user by id', async () => {
    await using ctx = base.fork().override(UserRepository, () => ({
      findOne: mock(() => Promise.resolve({ id: '1', name: 'Test' })),
    }));
    await ctx.start();

    const user = await ctx.get(UserService).getUser('1');

    expect(user).toEqual({ id: '1', name: 'Test' });
  });
});
```

To test through HTTP with a test double, start the application with
`createTestApp` from `@putnami/application/testing`, and register the double
in its `configure` callback: `configure: (app) => app.provide(...)`.

### Testing services with a standalone context

You can also create a self-contained `ContainerContext` for tests:

```ts
import { describe, test, expect, mock } from 'bun:test';
import { ContainerContext, provide } from '@putnami/runtime';
import { UserService } from './users.service';
import { UserRepository } from './users.repository';

describe('UserService', () => {
  test('getUser returns user by id', async () => {
    const ctx = new ContainerContext('test');
    ctx.register(provide(UserRepository, () => ({
      findOne: mock(() => Promise.resolve({ id: '1', name: 'Test' })),
      save: mock((data) => Promise.resolve({ id: '1', ...data })),
      delete: mock(() => Promise.resolve()),
    })));
    ctx.register(provide(UserService, { deps: [UserRepository] }));

    await ctx.start();

    const service = ctx.get(UserService);
    const user = await service.getUser('1');

    expect(user).toEqual({ id: '1', name: 'Test' });

    await ctx.close();
  });
});
```

### Testing utilities

```ts
// src/lib/validators.test.ts
import { describe, test, expect } from 'bun:test';
import { isValidEmail, formatCurrency } from './validators';

describe('isValidEmail', () => {
  test('accepts valid emails', () => {
    expect(isValidEmail('user@example.com')).toBe(true);
    expect(isValidEmail('user.name@domain.co.uk')).toBe(true);
  });

  test('rejects invalid emails', () => {
    expect(isValidEmail('invalid')).toBe(false);
    expect(isValidEmail('missing@')).toBe(false);
    expect(isValidEmail('@nodomain.com')).toBe(false);
  });
});

describe('formatCurrency', () => {
  test('formats USD correctly', () => {
    expect(formatCurrency(1234.56, 'USD')).toBe('$1,234.56');
  });

  test('handles zero', () => {
    expect(formatCurrency(0, 'USD')).toBe('$0.00');
  });
});
```

## Testing API routes

### Route handler tests

Test API routes by creating a test context with mock providers:

```ts
// src/api/users/get.test.ts
import { describe, test, expect, mock } from 'bun:test';
import { ContainerContext, provide } from '@putnami/runtime';
import { UserRepository } from '../../users/users.repository';

describe('GET /api/users', () => {
  test('returns list of users', async () => {
    const ctx = new ContainerContext('test');
    ctx.register(provide(UserRepository, () => ({
      find: mock(() => Promise.resolve([
        { id: '1', name: 'User 1' },
        { id: '2', name: 'User 2' },
      ])),
    })));

    await ctx.start();

    const repo = ctx.get(UserRepository);
    const users = await repo.find();

    expect(users).toHaveLength(2);
    expect(users[0].name).toBe('User 1');

    await ctx.close();
  });
});
```

## Testing with database

`putnami test` starts a throwaway Postgres for a project that uses `sql()` and
passes it to the tests in `DATABASE_TEST_BINDINGS`. `provision()` creates an
isolated database for the suite, applies the project's migrations, and points
`DATABASE_BINDINGS` at it. `cleanup()` drops it. The migrations come from the
bundle `putnami build` writes under `.gen/migration-bundle/`: run
`putnami build` once, and again after you change a migration; `provision()`
warns when the bundle is missing or older than `src/`. Pass
`provision({ sources })` to choose the sources, or `provision({ sources: [] })`
to apply none. Start the application with `sql()`: the database is already
migrated.

### Integration tests

Start the application on the provisioned database with `createTestApp`, and
test it through HTTP:

```ts
// test/users.integration.test.ts
import { afterAll, beforeAll, beforeEach, describe, expect, test } from 'bun:test';
import { api } from '@putnami/application';
import { createTestApp, type TestApp } from '@putnami/application/testing';
import { closeAllDatabases, database, provision, sql } from '@putnami/database';

describe('users (integration)', () => {
  let db: Awaited<ReturnType<typeof provision>>;
  let testApp: TestApp;

  beforeAll(async () => {
    db = await provision();
    testApp = await createTestApp({
      plugins: [sql(), api({ scanPath: 'src/api' })],
    });
  });

  afterAll(async () => {
    await testApp?.stop();
    await closeAllDatabases();
    await db?.cleanup();
  });

  beforeEach(async () => {
    const client = await database();
    await client`TRUNCATE users CASCADE`;
  });

  test('creates and retrieves a user', async () => {
    const created = await testApp.fetch('/users', {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ name: 'Test User', email: 'test@example.com' }),
    });
    expect(created.status).toBe(200);
    const { id } = await created.json();

    const res = await testApp.fetch(`/users/${id}`);
    expect((await res.json()).email).toBe('test@example.com');
  });
});
```

`database()` is async: await it before you run a query. The migration source
and plugin come from your project; see
[Persistence](/docs/frameworks/typescript/persistence#migrations).

## Testing React components

### Loader tests

```ts
// src/app/users/loader.test.ts
import { describe, test, expect, mock } from 'bun:test';
import { application } from '@putnami/application';
import { UserService } from '../../users/users.service';
import { loader } from './loader';

describe('users loader', () => {
  test('returns users from service', async () => {
    const app = application()
      .provide(UserService, () => ({
        listUsers: async () => [
          { id: '1', name: 'User 1' },
          { id: '2', name: 'User 2' },
        ],
      }));

    await app.start();

    const mockContext = {
      queryParams: () => new URLSearchParams(),
    };

    const result = await loader(mockContext as any);

    expect(result.users).toHaveLength(2);

    await app.stop();
  });
});
```

## Browser tests with Playwright

`putnami test` runs Bun's test runner, not a browser. `putnami test --e2e` also runs the project's Playwright suite, against the project served for it, and fails when a test fails. Its line gives the tests passed, failed and skipped, such as `41/43 passed, 1 failed, 1 skipped`:

```bash
putnami deps add @playwright/test --dev --projects web
putnami test web --e2e
```

The step runs for a project with a `playwright.config.ts` (or `.js`, `.mjs`, `.cjs`, `.mts`, `.cts`). A project with a database gets a fresh one for each run, on the test database server `putnami test` uses, which the step starts itself on CI when the pipeline supplies none: the step makes it, applies the project's migrations, and drops it when the suite ends, whether it passed, failed or was interrupted, so two runs never see each other's data. The step then starts the project's serve entrypoint without watch on a free port, with that database as `DATABASE_BINDINGS`, and runs the project's own `playwright test` with:

- `BASE_URL` set to the served address, which the config hands to `use.baseURL`;
- `NODE_PATH` set to the `node_modules` that holds `@playwright/test`, so a suite outside the project, or outside the workspace, imports it;
- its results, and the HTML report of a config that uses the `html` reporter, under `.putnami/out/e2e/<project>/`, which no watch reads.

While the suite runs, a line names its results folder, each failed attempt prints as it ends, and the task counts the tests done. Select tests by name with `-t`, as for the unit tests: `putnami test web --e2e -t "sign in"`. For a second suite, name its config: `putnami test web --e2e --e2e-config playwright.smoke.config.ts`.

It stops the server once the suite ends. The step is not cached, and it is off by default, so `putnami test` and the `--impacted` gate start no browser. Playwright's browsers, and `node`, which runs Playwright's program, must be installed on the machine. A project on the `node` runtime fails the step.

Keep the suite under `e2e/` and name its files `*.e2e.ts`: `putnami test` runs every `*.test.ts` and `*.spec.ts` of the project, Playwright's default names included, and fails on them. The config declares no `webServer`, since the step serves the project:

```ts nocheck
// playwright.config.ts
import { defineConfig } from '@playwright/test';

export default defineConfig({
  testDir: './e2e',
  testMatch: '**/*.e2e.ts',
  use: { baseURL: process.env['BASE_URL'] },
});
```

The address changes with each run, so a suite that needs another one, such as the API's, derives it from `BASE_URL` in the config, before any test reads it:

```ts nocheck
// playwright.config.ts
import { defineConfig } from '@playwright/test';

const baseURL = process.env['BASE_URL'] ?? 'http://localhost:3000';
// The config runs in Playwright's process and in each worker: the tests read this variable.
process.env['API_URL'] = new URL('/api', baseURL).href;

export default defineConfig({
  testDir: './e2e',
  testMatch: '**/*.e2e.ts',
  use: { baseURL },
});
```

```ts nocheck
// e2e/home.e2e.ts
import { expect, test } from '@playwright/test';

test('the home page shows its heading', async ({ page }) => {
  await page.goto('/');
  await expect(page.getByRole('heading', { level: 1 })).toBeVisible();
});
```

The `test~types` step of `putnami test` type-checks every TypeScript file of the project, the config and the suite included, and every file they import; the `include` of the tsconfig does not narrow it. With `@playwright/test` in the project they check like any other file. A config that imports a file `@playwright/test` does not resolve from, such as a shared base outside the workspace, stays out of the check when the `exclude` of the project's `tsconfig.json` lists it: `"exclude": ["playwright.config.ts"]`.

A suite several apps share can stay outside the project, or outside the workspace: name its directory in `testDir`, and run it with the same `putnami test <project> --e2e`. The step's `NODE_PATH` resolves its `import '@playwright/test'` from the project's packages.

## Mocking

### Using Bun's mock

```ts nocheck
import { mock, spyOn } from 'bun:test';

// Create a mock function
const mockFn = mock(() => 'mocked value');

// Call it
mockFn('arg1', 'arg2');

// Assertions
expect(mockFn).toHaveBeenCalled();
expect(mockFn).toHaveBeenCalledWith('arg1', 'arg2');
expect(mockFn).toHaveBeenCalledTimes(1);

// Mock implementation
const mockAsync = mock(async () => ({ data: 'value' }));

// Spy on existing method
const obj = { method: () => 'original' };
const spy = spyOn(obj, 'method').mockReturnValue('mocked');
```

### Mocking modules

```ts
import { mock } from 'bun:test';

// Mock at module level
mock.module('./email-client', () => ({
  sendEmail: mock(async () => ({ success: true })),
}));

// Now imports will use the mock
import { sendEmail } from './email-client';
```

### Mocking fetch

```ts nocheck
import { mock } from 'bun:test';

const originalFetch = global.fetch;

beforeEach(() => {
  global.fetch = mock(async (url: string) => {
    if (url.includes('/api/users')) {
      return new Response(JSON.stringify([{ id: '1', name: 'User' }]));
    }
    return new Response('Not found', { status: 404 });
  });
});

afterEach(() => {
  global.fetch = originalFetch;
});
```

## Test patterns

### Arrange-Act-Assert

```ts
test('user can be created', async () => {
  // Arrange
  const service = get(UserService);
  const input = { name: 'Test', email: 'test@example.com' };

  // Act
  const result = await service.createUser(input);

  // Assert
  expect(result.name).toBe('Test');
  expect(result.email).toBe('test@example.com');
  expect(result.id).toBeDefined();
});
```

### Test fixtures

```ts nocheck
// test/fixtures/users.ts
export const testUsers = {
  admin: {
    id: 'admin-1',
    name: 'Admin User',
    email: 'admin@example.com',
    role: 'admin',
  },
  regular: {
    id: 'user-1',
    name: 'Regular User',
    email: 'user@example.com',
    role: 'user',
  },
};

// In tests
import { testUsers } from '../../test/fixtures/users';

test('admin can access dashboard', async () => {
  // Use fixture
  const result = await checkAccess(testUsers.admin, '/dashboard');
  expect(result.allowed).toBe(true);
});
```

### Factory functions

```ts
// test/factories/user.factory.ts
let counter = 0;

export function createTestUser(overrides: Partial<User> = {}): User {
  counter++;
  return {
    id: `test-user-${counter}`,
    name: `Test User ${counter}`,
    email: `test${counter}@example.com`,
    createdAt: new Date(),
    ...overrides,
  };
}

// In tests
test('lists users', async () => {
  const users = [createTestUser(), createTestUser(), createTestUser()];
  // ...
});
```

## Coverage

### Enabling coverage

Coverage is enabled by default in Putnami. View coverage reports after running tests:

```bash
putnami test --all

# Coverage report is generated in ./coverage/
```

### Coverage configuration

```json
// package.json
{
  "putnami": {
    "test": {
      "coverage": true,
      "coverageThreshold": {
        "lines": 80,
        "functions": 80,
        "branches": 70
      }
    }
  }
}
```

## Best practices

### Test isolation

Each test should be independent. Use `await using` or fresh `ContainerContext` instances:

```ts
import { ContainerContext, provide } from '@putnami/runtime';

test('isolated test', async () => {
  await using ctx = new ContainerContext('test');
  ctx.register(provide(MyService));

  await ctx.start();
  // test with ctx.get(MyService)
});
// ctx is automatically cleaned up via Symbol.asyncDispose
```

### Descriptive test names

```ts
// Good
test('createUser throws ConflictException when email exists', async () => {});
test('getUser returns null when user not found', async () => {});

// Bad
test('test1', async () => {});
test('should work', async () => {});
```

### Test behavior, not implementation

```ts
// Good - tests behavior
test('user can log in with valid credentials', async () => {
  const result = await authService.login('user@example.com', 'password');
  expect(result.success).toBe(true);
});

// Bad - tests implementation details
test('login calls bcrypt.compare', async () => {
  // ...
});
```

### Keep tests fast

```ts
// Use mocks for external services via provide()
provide(EmailService, () => ({ send: async () => {} }))

// Use in-memory database for unit tests
// Use real database only for integration tests
```

## Related guides

- [Dependency Injection](/docs/frameworks/typescript/dependency-injection)
- [Configuration](/docs/frameworks/typescript/configuration)
