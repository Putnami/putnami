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
