// src/app/loader.ts
import { loader } from '@putnami/web';
import { BookService } from '../books/books.service';

export default loader()
  .inject({ books: BookService })
  .handle(async ({ books }) => ({ books: await books.list() }));
