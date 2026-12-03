# Build a web app with a table and forms

You will build a server-rendered reading list on a Postgres table: a list with
its form, a page per row with two actions, a health check and the tests, each
step a file to write whole.

## Create the app

```bash
putnami init webapp
putnami deps add @putnami/database --projects webapp
putnami serve webapp
```

The `typescript-web` template creates `webapp/`; its README says how to remove
the example pages of `src/app/(examples)/`. Paths below are under `webapp/`.

## Compose the application

Replace `src/main.ts`. `sql({ autoApply: true })` applies the migrations
before the app listens; `provideRepository()` lets a loader or an action
inject the table's repository; `api()` serves `src/api/`, `react()` `src/app/`.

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

Create `src/db/books.ts`. `Uuid`, `Int`, `Email` and `DateIso` (a
`TIMESTAMPTZ` read as an ISO string) come from `@putnami/database`; `String`,
`Number` and `Boolean` are the JavaScript globals. The migration owns the
table and its defaults: leave `read` and `createdAt` out of `save()` and the
database fills them.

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

A migration runs once, in name order: add one to change the
table, never edit an applied one.

## Configure the port and the pool

Create `conf/.env.yaml`, the defaults; `PORT` wins over `putnami.port`.

```yaml
# conf/.env.yaml
putnami:
  port: 3000
database:
  default:
    poolSize: 10
```

The connection is `DATABASE_URL`, or `database.default.url` in
`conf/.env.local.yaml`, which Git ignores; add `?sslmode=disable` for a remote
server without TLS. Once the build wrote `infra/requirements.json` (see
[Test](#test)), `putnami serve webapp` gives the app a database.

## Set the title and the language

Replace `src/app/layout.tsx`, which wraps every page. `<Title>` and `<Lang>`
set `<title>` and `<html lang>` (default `en`) from a layout or a page; the
framework renders `<html>`, `<head>` and `<body>`.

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

`src/app/not-found.tsx` renders, with status 404, a path no route matches or
a loader that throws `NotFoundException`. The template has one:

```tsx
// src/app/not-found.tsx
import { notFound } from '@putnami/web';

export default notFound().render(function NotFoundPage() {
  return <h1>Page not found</h1>;
});
```

## Load the rows

Create `src/app/loader.ts`: it runs on the server before the page, which
reads its result with `useLoaderData()`. A handler takes its injected deps,
then the context.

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

Besides `@putnami/web`'s client API, a page imports types and pure helpers only (shared ones in `src/lib/`): importing a database module fails its client build.

## Handle the form

Create `src/app/action.ts` for the POST of the page's form. `.body()`
validates the fields, `await ctx.body()` returns them typed. `invalid(data)`
answers 422 and renders the page with `data` as `useActionData()`;
`redirect('/', 303)` goes back to the list. Actions are CSRF-checked: keep
`<CsrfInput />` in each form.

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

## Render the table and the form

Replace `src/app/page.tsx`. `useActionData()` is `undefined` before a post;
`result.ok` narrows it. `<Link to>` of `@putnami/web` navigates without a
reload.

```tsx
// src/app/page.tsx
import { CsrfInput, Form, Link, page, useActionData, useLoaderData } from '@putnami/web';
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
              <td>
                <Link to={`/books/${book.id}`}>{book.title}</Link>
              </td>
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

## Show one row

A folder `[id]` is a route parameter: `src/app/books/[id]/` answers
`/books/<id>`. `.params({ id: Uuid })` types `ctx.params.id` and answers 400 for an id that is not a UUID; without it, `ctx.params['id']` is a string, always defined.
`NotFoundException` of `@putnami/application` answers 404 with the not-found page.

```ts
// src/app/books/[id]/loader.ts
import { NotFoundException } from '@putnami/application';
import { repositoryToken, Uuid } from '@putnami/database';
import { loader } from '@putnami/web';
import { BooksTable } from '../../../db/books';

export default loader()
  .params({ id: Uuid })
  .inject({ books: repositoryToken(BooksTable) })
  .handle(async ({ books }, ctx) => {
    const book = await books.get({ id: ctx.params.id });
    if (!book) throw new NotFoundException(`No book ${ctx.params.id}`);
    return { book };
  });
```

## Run several actions on one page

A page has one `action.ts`: each form's button names its intent, which
`OneOf('toggle', 'rename')` checks, and the action branches on it.

```ts
// src/app/books/[id]/action.ts
import { NotFoundException, redirect } from '@putnami/application';
import { OneOf, Optional, repositoryToken, Uuid } from '@putnami/database';
import { action } from '@putnami/web';
import { BooksTable } from '../../../db/books';

export default action()
  .params({ id: Uuid })
  .body({ intent: OneOf('toggle', 'rename'), title: Optional(String) })
  .inject({ books: repositoryToken(BooksTable) })
  .handle(async ({ books }, ctx) => {
    const book = await books.get({ id: ctx.params.id });
    if (!book) throw new NotFoundException(`No book ${ctx.params.id}`);
    const { intent, title } = await ctx.body();
    const change = intent === 'toggle' ? { read: !book.read } : { title: title?.trim() || book.title };
    await books.save({ ...book, ...change });
    return redirect(`/books/${book.id}`, 303);
  });
```

```tsx
// src/app/books/[id]/page.tsx
import { CsrfInput, Form, Link, page, useLoaderData } from '@putnami/web';
import type { Book } from '../../../db/books';

export default page().render(function BookPage() {
  const { book } = useLoaderData<{ book: Book }>();
  return (
    <>
      <h1>{book.title}</h1>
      <Form method='post'>
        <CsrfInput />
        <button type='submit' name='intent' value='toggle'>
          {book.read ? 'Mark unread' : 'Mark read'}
        </button>
      </Form>
      <Form method='post'>
        <CsrfInput />
        <input name='title' defaultValue={book.title} required />
        <button type='submit' name='intent' value='rename'>
          Rename
        </button>
      </Form>
      <Link to='/'>All books</Link>
    </>
  );
});
```

## Add a health check

Create `src/api/health/get.ts`, which answers `GET /health` with a 200
`text/plain`. `platform()` of `@putnami/application` adds `/livez` and `/readyz`.

```ts
// src/api/health/get.ts
import { endpoint } from '@putnami/application';

export default endpoint(() => 'ok');
```

## Test

Replace `test/app.test.ts`. `provision()` creates an isolated, migrated
database for the suite; `createTestApp({ app })` starts the app on a free port.
`testApp.submitForm(path, fields)` posts a form as a browser does, CSRF included; a bare `fetch` POST gets the action's JSON.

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

it('adds a book and lists it', async () => {
  const added = await testApp.submitForm('/', { title: 'The Left Hand of Darkness', author: 'Ursula K. Le Guin' });
  expect(added.status).toBe(303);

  const html = await (await testApp.fetch('/')).text();
  expect(html).toContain('<title>Reading list</title>');
  expect(html).toContain('<html lang="en"');
  expect(html).toContain('The Left Hand of Darkness');
  expect(html).toContain('<td>no</td>');
});

it('answers an empty title with the form and its message', async () => {
  const refused = await testApp.submitForm('/', { title: ' ', author: 'Anonymous' });
  expect(refused.status).toBe(422);
  expect(await refused.text()).toContain('A title is required.');
});

it('marks a book read and renames it from its page', async () => {
  await testApp.submitForm('/', { title: 'Kindred', author: 'Octavia E. Butler' });
  const id = /href="\/books\/([^"]+)"/.exec(await (await testApp.fetch('/')).text())?.[1];
  expect((await testApp.submitForm(`/books/${id}`, { intent: 'toggle' })).status).toBe(303);
  await testApp.submitForm(`/books/${id}`, { intent: 'rename', title: 'Kindred (1979)' });
  const html = await (await testApp.fetch(`/books/${id}`)).text();
  expect(html).toContain('Mark unread');
  expect(html).toContain('<h1>Kindred (1979)</h1>');
});

it('answers an unknown path or book with the not-found page, a malformed id with 400', async () => {
  for (const path of ['/no-such-page', `/books/${crypto.randomUUID()}`]) {
    const missing = await testApp.fetch(path);
    expect(missing.status).toBe(404);
    expect(await missing.text()).toContain('Page not found');
  }
  expect((await testApp.fetch('/books/not-a-uuid')).status).toBe(400);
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

The build writes `infra/requirements.json` (commit it), which says the app
needs Postgres, and the migrations `provision()` applies. `putnami test`
starts a throwaway Postgres, in Docker or from a local install.
`PUTNAMI_TEST_PG_URL` names a server to use instead: `putnami test` never reads `DATABASE_URL`, which `bun test` without the CLI uses.

## Build and start

`putnami build --projects webapp` type-checks the app: Bun runs code with a
type error. `--compile` writes the production executable, `putnami package`
its image (`@putnami/database` `doc/build-a-postgres-api.md`, steps 8 and 9).
Start it with `DATABASE_URL` and `PORT`.

## Where the rest is

- `@putnami/web`: `AI.md`, `doc/file-based-routing.md`, `doc/data-loading.md`, `doc/forms-and-actions.md`, `doc/document-management.md`
- `@putnami/database`: `AI.md`, `doc/entities.md`, `doc/migrations.md`, `doc/connections.md`, `doc/test-database.md`
- `@putnami/application`: `AI.md`, `doc/health.md`
