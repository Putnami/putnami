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
