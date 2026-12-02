// src/app/loader.ts
import { repositoryToken } from '@putnami/database';
import { loader } from '@putnami/web';
import { BooksTable } from '../db/books';

export default loader()
  .inject({ books: repositoryToken(BooksTable) })
  .handle(async ({ books }) => ({
    books: await books.find({}, { orderBy: 'createdAt DESC', limit: 100 }),
  }));
