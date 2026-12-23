# Build a web app with a table and forms

A server-rendered reading list on a Postgres table: a list with its form, a
page per row with two actions, a health check and the tests.

## Create the app

```bash
putnami init webapp --template typescript-web-database
putnami serve webapp
```

Each block below is a whole file under `webapp/`, its path on the first line.
Delete the template's `src/items/`, `src/tags/` and `src/app/tags/`. From
`typescript-web`, remove the examples as its README says, then `putnami deps
add @putnami/database`.

What changes together sits in one folder: `src/books/` holds the table, its
migration and its service; `src/app/` holds the pages, `src/api/` the
endpoints. It is a starting point: change it as the app grows.

## Reach the app from a test

`putnami serve webapp` ends with the addresses of the app, such as
`http://127.0.0.1:25796` and `http://webapp.localhost:3000/`. A test runner, a
script or a Playwright request context takes the first one: Node does not
resolve `.localhost` names, and `http://localhost:3000` is an index of the
members, or the app with `putnami serve webapp --port 3000`.

## Compose the application

`sql({ autoApply: true })` applies the migrations before the app listens;
`provideRepository()` and `.provide()` let a route inject the repository and
the service.

```ts
// src/main.ts
import { api, application, http, logger } from '@putnami/application';
import { provideRepository, repositoryToken, sql } from '@putnami/database';
import { react } from '@putnami/web';
import { BookService } from './books/books.service';
import { BooksTable, booksMigrations } from './books/books.table';

export const app = () =>
  application()
    .use(logger())
    .use(http())
    .use(sql({ autoApply: true }))
    .use(booksMigrations)
    .register(provideRepository(BooksTable))
    .provide(BookService, { deps: [repositoryToken(BooksTable)] })
    .use(api())
    .use(react());
```

`putnami build` imports this file and the routes, and calls `app()`: a module
that throws on import, such as a `DATABASE_URL` check, fails it.

## Declare the table and its migration

`Uuid`, `Int`, `Email` and `DateIso` (a `TIMESTAMPTZ` read as an ISO string)
come from `@putnami/database`; `String`, `Number` and `Boolean` are globals.
The migration owns the defaults: leave `read` and `createdAt` out of `save()`.

```ts
// src/books/books.table.ts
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

A migration runs once, in name order: add one to change the table, never
edit an applied one. The `migration` schema records them: to start over, drop
the tables and that schema, `DROP SCHEMA migration CASCADE`.

## Share the logic of the routes

The page and the action of a book both read it and answer 404 without it: the
service holds that once. A route with no logic to share can inject the
repository instead: `.inject({ books: repositoryToken(BooksTable) })`.

```ts
// src/books/books.service.ts
import { NotFoundException } from '@putnami/application';
import type { Repository } from '@putnami/database';
import type { Book, BooksTable } from './books.table';

export class BookService {
  constructor(private readonly books: Repository<typeof BooksTable>) {}

  list() {
    return this.books.find({}, { orderBy: 'createdAt DESC, id', limit: 100 });
  }

  async get(id: string) {
    const book = await this.books.get({ id });
    if (!book) throw new NotFoundException(`No book ${id}`);
    return book;
  }

  add(title: string, author: string) {
    return this.books.save({ id: crypto.randomUUID(), title, author });
  }

  update(book: Book) {
    return this.books.save(book);
  }
}
```

## Configure the port and the pool

`PORT` wins over `putnami.port`.

```yaml
# conf/.env.yaml
putnami:
  port: 3000
  react:
    public:
      siteName: Books # process.env.siteName
database:
  default:
    poolSize: 10
```

Once `putnami build` wrote `infra/requirements.json`, `putnami serve` gives
the app a database; else set `DATABASE_URL`, or `database.default.url` in
`conf/.env.local.yaml`, which Git ignores.

## Set the title and the language

`<Title>` and `<Lang>` set `<title>` and `<html lang>` (default `en`) from a
page or layout.

```tsx
// src/app/layout.tsx
import { Lang, layout, Outlet, Title } from '@putnami/web';

export default layout().render(function RootLayout() {
  return (
    <>
      <Lang>en</Lang>
      <Title>Reading list</Title>
      <main>
        <Outlet />
      </main>
    </>
  );
});
```

## Allow a stylesheet, a font, an image or a script from elsewhere

The page's Content-Security-Policy lets the browser load from the app's own
origin only: it silently refuses a CDN stylesheet, a web font, an avatar on
another host, or an inline script. Write the whole policy with what the page
needs added, and hand it to `react()`:

```ts
// src/main.ts: .use(react({ securityHeaders: { contentSecurityPolicy } }))
const contentSecurityPolicy = [
  "default-src 'self'",
  "script-src 'self'", // an inline script: 'sha256-…', the hash the browser's console prints
  "style-src 'self' 'unsafe-inline' https://fonts.googleapis.com", // a stylesheet
  "font-src 'self' https://fonts.gstatic.com", // the fonts that stylesheet loads
  "img-src 'self' data: https:", // images on any HTTPS host
  "connect-src 'self'",
  "frame-ancestors 'none'",
  "base-uri 'self'",
  "form-action 'self'",
].join('; ');
```

An inline script you write needs no hash in `<Script>`, which stamps the
request's nonce. `putnami serve` logs what a page's head loads and the policy
refuses, in a block apart from the request lines; an image or a script of the
page body shows in the browser's console only.

## Answer an unknown path

The template's `src/app/not-found.tsx` answers 404 for a path no route matches
or a loader that throws `NotFoundException`.

## Load the rows

A loader runs on the server, and its page reads the result with
`useLoaderData()`. A handler takes its injected deps, then the context.

```ts
// src/app/loader.ts
import { loader } from '@putnami/web';
import { BookService } from '../books/books.service';

export default loader()
  .inject({ books: BookService })
  .handle(async ({ books }) => ({ books: await books.list() }));
```

Besides `@putnami/web`, a page imports types and pure helpers only (shared
ones in `src/lib/`): a database module fails its client build.

## Handle the form

The action answers the POST of the page's form. `.body()` validates the
fields, `await ctx.body()` returns them typed. `invalid(data)` answers 422 and
renders the page with `data` as `useActionData()`. Actions are CSRF-checked:
keep `<CsrfInput />` in each form.

```ts
// src/app/action.ts
import { redirect } from '@putnami/application';
import { action, invalid } from '@putnami/web';
import { BookService } from '../books/books.service';

export interface AddBookFailure {
  title: string;
  author: string;
  error: string;
}

export default action()
  .body({ title: String, author: String })
  .inject({ books: BookService })
  .handle(async ({ books }, ctx) => {
    const { title, author } = await ctx.body();
    if (title.trim() === '') {
      return invalid<AddBookFailure>({ title, author, error: 'A title is required.' });
    }
    await books.add(title.trim(), author.trim());
    return redirect('/', 303);
  });
```

## Render the table and the form

`useActionData()` is `undefined` before a post; `result.ok` narrows it.
`Done: {n}` renders `Done: <!-- -->3`: for a test, write ``{`Done: ${n}`}``.

```tsx
// src/app/page.tsx
import { CsrfInput, Form, Link, page, useActionData, useLoaderData } from '@putnami/web';
import type { Book } from '../books/books.table';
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

A folder `[id]` is a route parameter, here of `/books/<id>`.
`.params({ id: Uuid })` types `ctx.params.id` and answers 400 for a non-UUID id.

```ts
// src/app/books/[id]/loader.ts
import { Uuid } from '@putnami/database';
import { loader } from '@putnami/web';
import { BookService } from '../../../books/books.service';

export default loader()
  .params({ id: Uuid })
  .inject({ books: BookService })
  .handle(async ({ books }, ctx) => ({ book: await books.get(ctx.params.id) }));
```

## Run several actions on one page

A page has one `action.ts`: each form's button names its intent, and the
action branches on it.

```ts
// src/app/books/[id]/action.ts
import { redirect } from '@putnami/application';
import { OneOf, Optional, Uuid } from '@putnami/database';
import { action } from '@putnami/web';
import { BookService } from '../../../books/books.service';

export default action()
  .params({ id: Uuid })
  .body({ intent: OneOf('toggle', 'rename'), title: Optional(String) })
  .inject({ books: BookService })
  .handle(async ({ books }, ctx) => {
    const book = await books.get(ctx.params.id);
    const { intent, title } = await ctx.body();
    const change = intent === 'toggle' ? { read: !book.read } : { title: title?.trim() || book.title };
    await books.update({ ...book, ...change });
    return redirect(`/books/${book.id}`, 303);
  });
```

```tsx
// src/app/books/[id]/page.tsx
import { CsrfInput, Form, Link, page, useLoaderData } from '@putnami/web';
import type { Book } from '../../../books/books.table';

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

`GET /health` answers 200 `text/plain`:

```ts
// src/api/health/get.ts
import { endpoint } from '@putnami/application';

export default endpoint(() => 'ok');
```

## Test

`provision()` creates an isolated, migrated database for the suite;
`createTestApp({ app })` starts the app on a free port; `submitForm()` posts
as a browser does, CSRF included, and a bare `fetch` POST gets the action's
JSON.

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

The build writes `infra/requirements.json` (commit it), which declares
Postgres. `putnami test` starts a throwaway Postgres, or uses the server
`PUTNAMI_TEST_PG_URL` names, never `DATABASE_URL`, which `bun test` reads.

## Build and start

`putnami build --projects webapp` type-checks, `--compile` writes the
executable, `putnami package` its image (steps 8 and 9 of `@putnami/database`
`doc/build-a-postgres-api.md`). Start it with `DATABASE_URL` and `PORT`.

## Where the rest is

Each `@putnami/*` package ships an `AI.md`, its reference, and guides under
`doc/`: `putnami context pack --project webapp` prints their paths.
