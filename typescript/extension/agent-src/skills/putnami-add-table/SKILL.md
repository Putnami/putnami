---
name: putnami-add-table
description: Add a Postgres table to a Putnami TypeScript app, with its repository, its migration and the SQL plugin that applies it
---

# Add a table with its repository and migration

## 1. Add the package

```bash
putnami deps add @putnami/database --projects <project>
```

## 2. Declare the table, the repository and the migration

```ts
// src/db/items.ts
import { Column, DateIso, InferTable, Key, Repository, Table, Uuid, sqlSourceInline } from '@putnami/database';

export const ItemsTable = Table('items', {
  id: Key(Uuid),
  name: Column(String),
  createdAt: Column(DateIso, { default: 'now()' }),
});

export type Item = InferTable<typeof ItemsTable>;

export class ItemRepository extends Repository<typeof ItemsTable> {
  constructor() {
    super(ItemsTable);
  }

  latest() {
    return this.find({}, { limit: 50, orderBy: 'createdAt DESC' });
  }
}

export const itemsMigrations = {
  name: 'items-migrations',
  migrationSources: () => [
    sqlSourceInline({
      namespace: 'items',
      datasource: { name: 'default', schema: 'public' },
      definitions: [
        {
          name: '20260101000000-create-items',
          sql: 'CREATE TABLE items (id UUID PRIMARY KEY, name TEXT NOT NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT now());',
          down: 'DROP TABLE items;',
        },
      ],
    }),
  ],
};
```

The table declares no SQL: the migration owns the table. A column named in
camelCase maps to its snake_case column. A later change is a new definition
with a later name; never edit one that ran.

## 3. Connect the application

In `src/main.ts`, add the SQL plugin and the migrations before the plugin
that serves the routes, `api()` in a server and `react()` in a web app, which
stays last. `sql({ autoApply: true })` applies the migrations at startup,
before the server listens:

```ts
// src/main.ts
import { api, application, http, logger } from '@putnami/application';
import { sql } from '@putnami/database';
import { itemsMigrations } from './db/items';

export const app = () =>
  application()
    .use(logger())
    .use(http())
    .use(sql({ autoApply: true }))
    .use(itemsMigrations)
    .use(api()); // a web app: react() of @putnami/web, in place of api()
```

## 4. Build

`putnami build --projects <project>` writes `infra/requirements.json`, which
says the app needs a Postgres database: commit it. `putnami serve` and
`putnami test` read it and give the app a database, so no `DATABASE_URL` is
needed in the workspace. Build again after each new migration.

## Reference

- `node_modules/@putnami/web/doc/build-a-web-app.md`, sections "Compose the
  application" and "Declare the table and its migration", for a web app
- `node_modules/@putnami/database/AI.md`: column types, repository methods,
  filters
- `node_modules/@putnami/database/doc/entities.md`, `doc/repository.md`,
  `doc/migrations.md`
- `node_modules/@putnami/database/doc/build-a-postgres-api.md`
