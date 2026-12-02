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
