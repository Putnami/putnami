import type { InferTable } from '@putnami/database';
import { Column, DateIso, Key, sqlSourceInline, Table, Uuid } from '@putnami/database';

/** The items table: its migration below creates it, and its repository reads and writes it. */
export const ItemsTable = Table('items', {
  id: Key(Uuid),
  title: Column(String),
  createdAt: Column(DateIso, { default: 'now()' }),
});

export type Item = InferTable<typeof ItemsTable>;

/** The migrations of the items table, applied at startup and by provision() in the tests. */
export const itemsMigrations = {
  name: 'items-migrations',
  migrationSources: () => [
    sqlSourceInline({
      namespace: 'items',
      datasource: { name: 'default', schema: 'public' },
      definitions: [
        {
          name: '20260101000000-create-items',
          sql: `CREATE TABLE items (
            id UUID PRIMARY KEY,
            title TEXT NOT NULL,
            created_at TIMESTAMPTZ NOT NULL DEFAULT now()
          );`,
          down: 'DROP TABLE items;',
        },
      ],
    }),
  ],
};
