# @putnami/database

PostgreSQL integration: declarative tables, repositories, inline migrations
and request-scoped transactions, on `Bun.SQL`.

[Build a Postgres API in TypeScript, steps 2 to 5](doc/build-a-postgres-api.md) is the
quick start: the connection, a folder with the table, its migration and its
service, the SQL plugin and the routes that call the service.

## Methods

| Table builder | Purpose |
|---------|---------|
| `Table(name, columns, { db? })` | Declare a table; `db` names its datasource |
| `Key(type, { autoGenerate? })` | Primary key column; `autoGenerate` and `default` only relax `save(..., { strict: true })`, `save()` still needs a key value |
| `Column(type, { columnName?, default? })` | Column; snake_case column names need no `columnName` |
| `InferTable<typeof T>` | The row type |

A column takes a schema type. Three are JavaScript globals, imported from
nowhere; the others are exports of `@putnami/database`:

| Column type | Import | Row type |
|---|---|---|
| `String` | global | `string` |
| `Number` | global | `number` |
| `Boolean` | global | `boolean` |
| `Int` | `@putnami/database` | `number`, an integer |
| `Uuid` | `@putnami/database` | `string`, a UUID |
| `Email` | `@putnami/database` | `string`, an email address |
| `Url` | `@putnami/database` | `string`, a URL |
| `DateIso` | `@putnami/database` | `string`, an ISO 8601 date |
| `Optional(T)` | `@putnami/database` | `T \| null`, a nullable column |
| `ArrayOf(T)` | `@putnami/database` | `T[]` |
| `Default(T, value)` | `@putnami/database` | `T` |
| `OneOf(...values)` | `@putnami/database` | the union of `values` |
| `MapOf(K, V)` | `@putnami/database` | `Record<K, V>` |

A table definition creates no SQL: the migration owns the table, its types,
constraints and defaults (`read BOOLEAN NOT NULL DEFAULT false`). `save()`
writes the properties the row holds, `null` or `undefined` as NULL: leave a
column out of the row and its `DEFAULT` fills it. A nullable column reads back
`null`, never `undefined`, and a `{ col: null }` filter tests `col IS NULL`.
A web app with a table, forms and tests: `@putnami/web` `doc/build-a-web-app.md`.

| `Repository<typeof T>` | Returns | Description |
|--------|---------|-------------|
| `get(keys)` | `T \| undefined` | Find by primary key |
| `findOne(filters)` | `T \| undefined` | First match |
| `find(filters, { limit?, offset?, orderBy? })` | `T[]` | All matches; throws `TOO_MANY_ROWS` past `maxRowLimit` (10000 by default) rather than return a part: walk a larger set by key, `doc/repository.md` "Read every row". `orderBy` takes property names; end it with the key (`'createdAt DESC, id'`), as equal dates have no order |
| `exists(keys)` | `boolean` | Existence by key: reads only the key properties, ignores the others |
| `save(entity, { strict? })` | `T` | Insert or update (upsert); a rejected row throws `RepositoryError` with `code` (`UNIQUE_VIOLATION`, …), `pgCode` (SQLSTATE) and `constraint` |
| `saveMany(entities)` | `T[]` | Batch upsert |
| `delete(filters)` | `{ success, item? }` | Delete the matching row |
| `this.sql` | `SqlClient` | Raw SQL with no `await` of a connection: each query runs on the request's transaction connection, which its first query opens as `conn()` does, else on the pool |
| `this.conn(mode?)` | `Promise<SqlClient>` | The connection itself, transaction-aware; `'read'` opens no transaction |
| `consumeOnce`, `compareAndSet`, `rotateRow` | `Outcome` | Optimistic concurrency: `applied`, `already-consumed-conflict`, `not-found`, `retryable-serialization-failure` |

Filters take operators (`{ age: { gte: 18 } }`, `in`, `like`, …) and `$or` / `$and`: see
`doc/repository.md`.
A find whose filter compares each property to a value (`get`, `findOne`, `find` without
operators) selects the schema's columns by name when each field reads back under its
property (else `*`, as before): a table that lacks one fails it with SQLSTATE `42703`, so
migrate before the code that reads a new column.

| Function | Purpose |
|--------|---------|
| `sql({ autoApply?, datasource? })` | The SQL plugin; `autoApply` applies migrations at startup |
| `sqlSourceInline({ namespace, datasource, definitions })` | A migration source; contribute it from a plugin's `migrationSources()` |
| `await database(name?)` | A promise of the datasource-bound client for raw SQL: `const db = await database();` then ``await db`SELECT 1` `` |
| `runInTransaction(fn)` | Commit on success, roll back on error; repositories join it; needs no request, so a test or a script calls it as is |
| `withTransaction()`, `commit()`, `rollback()` | Low-level transaction primitives |
| `UnitOfWork`, `UnitOfWorkMiddleware` | The request is the transaction |
| `provideRepository(T, { scope?, visibility?, tags? })`, `repositoryToken(T)` | Register and inject a repository; `visibility: 'private'` keeps it to its module |
| `module(...).use(ownTables(T, ...))` | The module owns the tables: another module's repository of one, or migration naming one, fails the build and the start |
| `PostgresScheduleLock` | The `ScheduleLock` `sql()` provides: a scheduled job of `@putnami/application` runs an occurrence once across replicas through a session advisory lock |
| `provision({ sources?, datasources? })` | An isolated, migrated test database ([test database](doc/test-database.md)); outside a CLI task, it runs the generate step first when the project changed since its last test generation and, with no injected binding, reads `DATABASE_URL`. `putnami test` uses the server `PUTNAMI_TEST_PG_URL` names, with its URL's `sslmode`, and otherwise starts one |
| `sqlBundleContributions(sources)` | Migration-bundle operations, identical to Go's |

## Canonical example

```ts
import { application, endpoint } from '@putnami/application';
import {
  Column, DateIso, Email, Key, Repository, Table, Uuid, database,
  provideRepository, repositoryToken, runInTransaction, sql, sqlSourceInline,
} from '@putnami/database';
import type { InferTable } from '@putnami/database';

export const UsersTable = Table('users', {
  id:        Key(Uuid),
  email:     Column(Email),
  name:      Column(String),
  createdAt: Column(DateIso),
});

export type User = InferTable<typeof UsersTable>;

export class UserRepository extends Repository<typeof UsersTable> {
  constructor() {
    super(UsersTable);
  }

  async findByEmail(email: string) {
    return this.findOne({ email });
  }

  async countActive() {
    // A read: `conn('read')` opens no transaction; it joins one the request already opened.
    const conn = await this.conn('read');
    const [row] = await conn<[{ count: number }]>`
      SELECT COUNT(*)::int AS count FROM users WHERE name <> ''
    `;
    return row.count;
  }

  async rename(id: string, name: string) {
    await this.sql`UPDATE users SET name = ${name} WHERE id = ${id}`;
  }
}

// The migration owns the table: a table definition creates no SQL.
export const usersMigrations = {
  name: 'users-migrations',
  migrationSources: () => [
    sqlSourceInline({
      namespace: 'users',
      datasource: { name: 'default', schema: 'public' },
      definitions: [
        {
          name: '20260101000000-create-users',
          sql: 'CREATE TABLE users (id UUID PRIMARY KEY, email TEXT UNIQUE NOT NULL, name TEXT NOT NULL, created_at TIMESTAMPTZ NOT NULL);',
          down: 'DROP TABLE users;',
        },
      ],
    }),
  ],
};

// autoApply applies the migrations at startup, before the service listens.
export const app = () =>
  application().use(sql({ autoApply: true })).use(usersMigrations).register(provideRepository(UsersTable));

export const listUsers = endpoint()
  .inject({ users: repositoryToken(UsersTable) })
  .handle(async (ctx) => ({ users: await ctx.deps.users.find({}, { limit: 10, orderBy: 'createdAt DESC, id' }) }));

// database() returns a promise: await it before the tagged query.
const db = await database();
await db`SELECT 1`;

await runInTransaction(async () => {
  await new UserRepository().save({ id: crypto.randomUUID(), email: 'ada@example.com', name: 'Ada', createdAt: new Date().toISOString() });
});
```

A migration is `{ name, sql, down? }`, named `YYYYMMDDHHMMSS-description`.
TypeScript declares migrations inline; a `.sql` file joins only as text you
import (`with { type: 'text' }`), see `doc/migrations.md`. A `provideRepository` declaration also names the data path in the design
graph; a `new Repository(T)` inside a service still joins the transaction, but
the graph does not see it.

## Connection

One Postgres URL: `DATABASE_URL`, or `database.<name>.url` in `conf/`. Each
datasource has its own key under `database`; `default` is the one used when
none is named, and `DATABASE_URL` sets only the primary datasource. TLS is on
except for localhost and Unix sockets: add `?sslmode=disable` for a server
without TLS. A binding a deploy target or `provision()` injects wins over both.
Tuning keys apply in every case: `database.<name>.poolSize` sets the pool, 10
connections by default (`?pool_max_conns=` in the URL sets it too), and
`maxRowLimit` caps a `find()`, 10000 rows by default, and fails one that matches more. Datasources of one
database share one pool. See `doc/connections.md`.

## Facts to rely on

- Transactional mode is lazy: nothing is reserved and no `BEGIN` is issued
  until the first write.
- The request-scoped `UnitOfWork` is the sole committer. A nested
  `runInTransaction()` joins the outer unit; `setRollbackOnly()` fails a unit
  while still returning a response.
- Multi-datasource units are best-effort, not two-phase commit. A partial
  commit is raised as an error (an `AggregateError` when several failed).
- Each migration runs once, keyed by name, in byte order of its basename (the
  name after `<namespace>/`), then of its name, whatever the namespace. Editing
  an applied migration's SQL aborts with a drift error: add a new migration.
- Rows from `this.sql` and `this.conn()` come back camelCase, and a row type is read so: `sql<{ created_at: string }[]>` rows have `createdAt`; a server error's `code` is the
  SQLSTATE. The client needs Bun 1.4.5 or later and has no `cursor()`,
  `forEach()` or COPY streams.
- A join stays raw SQL: `sql.columns(T, 'a', props?)` selects a table's columns,
  `sql.nested('author', T, 'u', props?, { optional? })` a joined row as one object
  (`null` when absent, with `optional`) and
  `sql.alias('total', Int)` a computed column; the rows are typed from the tables
  and read as their entities are (ISO dates, converters, `null`). No relation, no
  lazy loading: `doc/advanced-queries.md`.
- Rollback telemetry carries a classified cause code only: never add an error
  message, bound parameter or row value to a transaction record.
- In a sampled trace, each query and transaction records a span with the
  `protocols/telemetry` database convention: `db.query.text` holds
  placeholders, every inline literal as `?`, never a bound value.

## Where the rest is

| Topic | Page |
|-------|------|
| Table definitions, column types | `doc/entities.md` |
| Repository API, operators, custom queries | `doc/repository.md` |
| Migrations, bundles, rollback | `doc/migrations.md` |
| Transactions, the unit of work, optimistic concurrency | `doc/transactions.md` |
| Connections, bindings, pools, Cloud SQL | `doc/connections.md` |
| Raw SQL, joins, the SQL client | `doc/advanced-queries.md` |
| The test database provider, `provision()` | `doc/test-database.md` |
| Query logging, metrics and trace spans | `doc/observability.md` |
| Database-backed sessions | `doc/session-store.md` |
| Scheduled jobs that run once across replicas | `@putnami/application` `doc/scheduled-jobs.md` |

## Maintained contract

This public package is `stable` in the workspace [support
catalog](../../../putnami.support.json). It owns the
[relational-persistence](specs/relational-persistence.json) and
[SQL-migrations](specs/sql-migrations.json) specifications, with the
[order-is-the-name](doc/adr/migration-order-is-the-name-not-the-clock.md)
ADR. Before v1.0, follow the workspace
[migration-based compatibility policy](../../../RELEASE.md).
