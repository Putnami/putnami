import type { InferTable } from '@putnami/database';
import { Column, Key, sqlSourceInline, Table, Uuid } from '@putnami/database';

/** The tags table: its migration below creates it, and TagService reads and writes it. */
export const TagsTable = Table('tags', {
  id: Key(Uuid),
  name: Column(String),
});

export type Tag = InferTable<typeof TagsTable>;

/** The migrations of the tags table, applied at startup and by provision() in the tests. */
export const tagsMigrations = {
  name: 'tags-migrations',
  migrationSources: () => [
    sqlSourceInline({
      namespace: 'tags',
      datasource: { name: 'default', schema: 'public' },
      definitions: [
        {
          name: '20260101000000-create-tags',
          sql: `CREATE TABLE tags (
            id UUID PRIMARY KEY,
            name TEXT NOT NULL
          );`,
          down: 'DROP TABLE tags;',
        },
      ],
    }),
  ],
};
