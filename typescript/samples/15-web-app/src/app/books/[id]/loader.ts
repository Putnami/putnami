// src/app/books/[id]/loader.ts
import { Uuid } from '@putnami/database';
import { loader } from '@putnami/web';
import { BookService } from '../../../books/books.service';

export default loader()
  .params({ id: Uuid })
  .inject({ books: BookService })
  .handle(async ({ books }, ctx) => ({ book: await books.get(ctx.params.id) }));
