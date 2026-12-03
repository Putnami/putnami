---
name: putnami-test-with-database
description: Write a test of a Putnami TypeScript app that runs it against an isolated, migrated Postgres database
---

# Write a test with a database

`putnami test` starts a throwaway Postgres, in Docker or from a local
install, unless `PUTNAMI_TEST_PG_URL` names a server, which it uses
instead. In the test, `provision()` creates an isolated database for the
suite and applies the migrations the build bundled; `createTestApp({ app })`
starts the application of `src/main.ts` on an ephemeral port, as in
production.

```ts
// test/items.test.ts
import { afterAll, beforeAll, expect, it } from 'bun:test';
import { createTestApp, type TestApp } from '@putnami/application/testing';
import { provision } from '@putnami/database';
import { app } from '../src/main';
import { ItemRepository } from '../src/db/items';

let db: Awaited<ReturnType<typeof provision>>;
let testApp: TestApp;

beforeAll(async () => {
  db = await provision();
  testApp = await createTestApp({ app });
});

afterAll(async () => {
  await testApp?.stop();
  await db?.cleanup();
});

it('renders an item page from the database', async () => {
  const item = await new ItemRepository().save({ id: crypto.randomUUID(), name: 'apple' });
  const response = await testApp.fetch(`/items/${item.id}`);
  expect(response.status).toBe(200);
  expect(await response.text()).toContain('apple');
});

it('answers an invalid form with the page and its message', async () => {
  // As a browser without JavaScript posts it: asks for HTML, CSRF cookie and field included.
  const response = await testApp.submitForm('/items', { name: '' });
  expect(response.status).toBe(422);
  expect(await response.text()).toContain('A name is required.');
});

it('answers 404 for an unknown item', async () => {
  const response = await testApp.fetch(`/items/${crypto.randomUUID()}`);
  expect(response.status).toBe(404);
});
```

Run it, and read the counts and the database it used:

```bash
putnami test --projects <project>
```

- To use a PostgreSQL server you already run, set `PUTNAMI_TEST_PG_URL` to its
  URL: `PUTNAMI_TEST_PG_URL="$DATABASE_URL" putnami test --projects <project>`.
  `putnami test` never reads `DATABASE_URL` itself.
- `testApp.submitForm(path, fields)` posts a form as a browser does (urlencoded,
  `Accept: text/html`, the CSRF cookie and field of the page). A `fetch` POST
  without `Accept` gets the action's JSON, not the page.
- Order: `provision()` before `createTestApp()`, so the app connects to the
  test database; `stop()` before `cleanup()`.
- The database needs `infra/requirements.json`: `putnami build` writes it,
  and `provision()` regenerates it when the project changed.
- `bun test` does not check types: `putnami test` and `putnami build` do.
- A test without a database skips `provision()`; the template's `test/` has
  one.

## Reference

- `node_modules/@putnami/web/doc/build-a-web-app.md`, section "Test", for a web
  app
- `node_modules/@putnami/database/doc/test-database.md`
- `node_modules/@putnami/application/doc/testing.md`
