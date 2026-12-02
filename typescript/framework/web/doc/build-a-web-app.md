# Build a web app with a table and forms

You will build a server-rendered reading list: a page that lists the books of a
Postgres table, a form that adds one, its validation, a not-found page, a
health check, the tests and the production build. Each step is a file to write
whole.

It ships at `node_modules/@putnami/web/doc/build-a-web-app.md`; each
`@putnami/*` package's `AI.md` is its quick reference.

## Create the app

```bash
putnami init webapp
putnami deps add @putnami/database --projects webapp
putnami serve webapp
```

The `typescript-web` template creates `webapp/`: `src/main.ts` composes the
application, a folder of `src/app/` is a page. Its example pages, under
`src/app/(examples)/`, can stay: its README says how to remove them. Paths below are under `webapp/`.

## Compose the application

Replace `src/main.ts`. `sql({ autoApply: true })` applies the migrations at
startup, before the app listens; `provideRepository()` lets a loader or an
action inject the table's repository; `api()` serves the endpoints of
`src/api/`, `react()` the pages of `src/app/`.

```ts
// src/main.ts
import { api, application, http, logger } from '@putnami/application';
import { provideRepository, sql } from '@putnami/database';
import { react } from '@putnami/web';
import { BooksTable, booksMigrations } from './db/books';

export const app = () =>
  application()
    .use(logger())
    .use(http())
    .use(sql({ autoApply: true }))
    .use(booksMigrations)
    .register(provideRepository(BooksTable))
    .use(api())
    .use(react());
```

## Declare the table and its migration

Create `src/db/books.ts`. `String`, `Number` and `Boolean` are JavaScript
globals; `Uuid`, `Int`, `Email` and `DateIso` (a `TIMESTAMPTZ` read as an ISO
string) come from `@putnami/database`. A table definition creates no SQL: the
migration owns the table and its defaults. `save()` writes the properties the
row holds, `undefined` as NULL: leave `read` and `createdAt` out and the
database fills them; the `default` option only lets `save(row, { strict: true })` accept a row without them.

```ts
// src/db/books.ts
import { Column, DateIso, Key, Table, Uuid, sqlSourceInline } from '@putnami/database';
import type { InferTable } from '@putnami/database';

export const BooksTable = Table('books', {
  id: Key(Uuid),
  title: Column(String),
  author: Column(String),
  read: Column(Boolean, { default: false }),
  createdAt: Column(DateIso, { default: 'now()' }),
});

export type Book = InferTable<typeof BooksTable>;

export const booksMigrations = {
  name: 'books-migrations',
  migrationSources: () => [
    sqlSourceInline({
      namespace: 'books',
      datasource: { name: 'default', schema: 'public' },
      definitions: [
        {
          name: '20260101000000-create-books',
          sql: `CREATE TABLE books (
            id UUID PRIMARY KEY,
            title TEXT NOT NULL,
            author TEXT NOT NULL,
            read BOOLEAN NOT NULL DEFAULT false,
            created_at TIMESTAMPTZ NOT NULL DEFAULT now()
          );`,
          down: 'DROP TABLE books;',
        },
      ],
    }),
  ],
};
```

A migration runs once, keyed by its name, in the order of the names: add a new
one to change the table, never edit an applied one.

## Configure the port and the pool

Create `conf/.env.yaml`. These are the defaults: the app listens on
`putnami.port`, 3000, and `PORT` wins over it; each datasource keeps a pool of
`database.<name>.poolSize` connections, 10.

```yaml
# conf/.env.yaml
putnami:
  port: 3000
database:
  default:
    poolSize: 10
```

The connection is `DATABASE_URL`, or `database.default.url` in
`conf/.env.local.yaml`, which Git ignores; add `?sslmode=disable` for a server
without TLS other than `localhost`. Once the build wrote
`infra/requirements.json` (see [Test](#test)), `putnami serve webapp` creates a
database for the app and hands it its connection.

## Set the title and the language

Replace `src/app/layout.tsx`. The layout wraps every page. `<Title>` and
`<Lang>` set the document's `<title>` and `<html lang>`, from a layout or a
page; without them the document has no title and `lang="en"`. The framework renders `<html>`, `<head>` and `<body>`: a layout
renders only what goes inside.

```tsx
// src/app/layout.tsx
import { Lang, layout, Outlet, Title } from '@putnami/web';

export default layout().render(function RootLayout() {
  return (
    <>
      <Lang>en</Lang>
      <Title>Reading list</Title>
      <header>
        <a href='/'>Reading list</a>
      </header>
      <main>
        <Outlet />
      </main>
    </>
  );
});
```

## Answer an unknown path

`src/app/not-found.tsx` renders the page of a path no route matches, with
status 404. The template has one; this is its shape:

```tsx
// src/app/not-found.tsx
import { notFound } from '@putnami/web';

export default notFound().render(function NotFoundPage() {
  return <h1>Page not found</h1>;
});
```

## Load the rows

Create `src/app/loader.ts` beside the page: it runs on the server before the
page renders, and the page reads what it returns with `useLoaderData()`. A
loader or action handler takes its injected deps first, then the context.

```ts
// src/app/loader.ts
import { repositoryToken } from '@putnami/database';
import { loader } from '@putnami/web';
import { BooksTable } from '../db/books';

export default loader()
  .inject({ books: repositoryToken(BooksTable) })
  .handle(async ({ books }) => ({
    books: await books.find({}, { orderBy: 'createdAt DESC', limit: 100 }),
  }));
```

Besides the framework's client API, a page imports types and pure helpers
only: data reaches it through its loader, and a helper it shares with server
code lives apart from the server modules, such as in `src/lib/`. A page that
imports a module reaching the database fails the client build.

## Handle the form

Create `src/app/action.ts`: it answers the POST of the page's form.
`.body()` validates the form fields and `await ctx.body()` returns them typed.
`invalid(data)` fails with status 422 and renders the page again with `data`
as `useActionData()`; `redirect('/', 303)` sends the browser back to the list.

```ts
// src/app/action.ts
import { redirect } from '@putnami/application';
import { repositoryToken } from '@putnami/database';
import { action, invalid } from '@putnami/web';
import { BooksTable } from '../db/books';

export interface AddBookFailure {
  title: string;
  author: string;
  error: string;
}

export default action()
  .body({ title: String, author: String })
  .inject({ books: repositoryToken(BooksTable) })
  .handle(async ({ books }, ctx) => {
    const { title, author } = await ctx.body();
    if (title.trim() === '') {
      return invalid<AddBookFailure>({ title, author, error: 'A title is required.' });
    }
    await books.save({ id: crypto.randomUUID(), title: title.trim(), author: author.trim() });
    return redirect('/', 303);
  });
```

Actions are CSRF-checked: `<CsrfInput />` puts the token in a form that a
browser posts without JavaScript, and `<Form>` sends it as a header when
JavaScript runs.

## Render the table and the form

Replace `src/app/page.tsx`. The result of `useActionData()` is `undefined`
before a post; `result.ok` narrows it to the success or to the failure data.

```tsx
// src/app/page.tsx
import { CsrfInput, Form, page, useActionData, useLoaderData } from '@putnami/web';
import type { Book } from '../db/books';
import type { AddBookFailure } from './action';

export default page().render(function BooksPage() {
  const { books } = useLoaderData<{ books: Book[] }>();
  const result = useActionData<unknown, AddBookFailure>();
  const failed = result && !result.ok ? result : undefined;

  return (
    <>
      <h1>Books</h1>
      <table>
        <thead>
          <tr>
            <th>Title</th>
            <th>Author</th>
            <th>Read</th>
          </tr>
        </thead>
        <tbody>
          {books.map((book) => (
            <tr key={book.id}>
              <td>{book.title}</td>
              <td>{book.author}</td>
              <td>{book.read ? 'yes' : 'no'}</td>
            </tr>
          ))}
        </tbody>
      </table>
      <Form method='post'>
        <CsrfInput />
        <input name='title' placeholder='Title' defaultValue={failed?.title} />
        <input name='author' placeholder='Author' defaultValue={failed?.author} />
        {failed && <p role='alert'>{failed.error}</p>}
        <button type='submit'>Add</button>
      </Form>
    </>
  );
});
```

## Add a health check

Create `src/api/health/get.ts`, which answers `GET /health`. A handler that
returns a string answers 200 `text/plain`.

```ts
// src/api/health/get.ts
import { endpoint } from '@putnami/application';

export default endpoint(() => 'ok');
```

For deployment probes, `.use(platform())` of `@putnami/application` adds
`/livez`, `/readyz` (503 until the app started), `/healthz` and `/version`,
which answer JSON.

## Test

Replace `test/app.test.ts`, which tests the home page the template had.
`provision()` creates an isolated database for the suite and applies the
migrations; `createTestApp({ app })` starts the app of `src/main.ts` on a free
port.

```ts
// test/app.test.ts
import { afterAll, beforeAll, expect, it } from 'bun:test';
import { createTestApp, type TestApp } from '@putnami/application/testing';
import { provision } from '@putnami/database';
import { app } from '../src/main';

let db: Awaited<ReturnType<typeof provision>>;
let testApp: TestApp;

beforeAll(async () => {
  db = await provision();
  testApp = await createTestApp({ app });
}, 120_000);

afterAll(async () => {
  await testApp?.stop();
  await db?.cleanup();
});

/** Posts the form as a browser without JavaScript does: the CSRF cookie and its hidden field. */
async function postForm(fields: Record<string, string>) {
  const page = await testApp.fetch('/');
  const token = /name="_csrf" value="([^"]+)"/.exec(await page.text())?.[1] ?? '';
  return testApp.fetch('/', {
    method: 'POST',
    headers: { 'Content-Type': 'application/x-www-form-urlencoded', Cookie: `_csrf=${token}` },
    body: new URLSearchParams({ ...fields, _csrf: token }),
    redirect: 'manual',
  });
}

it('adds a book and lists it', async () => {
  const added = await postForm({ title: 'The Left Hand of Darkness', author: 'Ursula K. Le Guin' });
  expect(added.status).toBe(303);

  const html = await (await testApp.fetch('/')).text();
  expect(html).toContain('<title>Reading list</title>');
  expect(html).toContain('<html lang="en"');
  expect(html).toContain('The Left Hand of Darkness');
  expect(html).toContain('<td>no</td>');
});

it('answers an empty title with the form and its message', async () => {
  const refused = await postForm({ title: ' ', author: 'Anonymous' });
  expect(refused.status).toBe(422);
  expect(await refused.text()).toContain('A title is required.');
});

it('answers an unknown path with the not-found page', async () => {
  const missing = await testApp.fetch('/no-such-page');
  expect(missing.status).toBe(404);
  expect(await missing.text()).toContain('Page not found');
});

it('answers the health check in plain text', async () => {
  const health = await testApp.fetch('/health');
  expect(health.status).toBe(200);
  expect(await health.text()).toBe('ok');
});
```

```bash
putnami build --projects webapp
putnami test --projects webapp
```

The build writes `infra/requirements.json`, which says the app needs Postgres,
and the migration bundle `provision()` applies; commit
`infra/requirements.json`. `putnami test` starts a throwaway Postgres, in
Docker or from a local install. Without the CLI, `DATABASE_URL=... bun test`
uses the server that URL names.

## Build and start

```bash
putnami build --projects webapp
```

It type-checks the app, which Bun does not do when it runs it, and writes no
executable: `--compile` compiles the production one, and
`putnami package` its image, as steps 8 and 9 of `@putnami/database`
`doc/build-a-postgres-api.md` show. Start it with `DATABASE_URL` and `PORT`.

## Where the rest is

| Topic | Pages |
|-------|-------|
| Routing, loaders, forms, the document head | `@putnami/web`: `doc/file-based-routing.md`, `doc/data-loading.md`, `doc/forms-and-actions.md`, `doc/document-management.md` |
| Tables, migrations, pools, the test database | `@putnami/database`: `doc/entities.md`, `doc/migrations.md`, `doc/connections.md`, `doc/test-database.md` |
| Endpoints, configuration, health | `@putnami/application`: `AI.md`, `doc/health.md` |
