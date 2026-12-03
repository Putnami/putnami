// src/app/books/[id]/loader.ts
import { NotFoundException } from '@putnami/application';
import { repositoryToken, Uuid } from '@putnami/database';
import { loader } from '@putnami/web';
import { BooksTable } from '../../../db/books';

export default loader()
  .params({ id: Uuid })
  .inject({ books: repositoryToken(BooksTable) })
  .handle(async ({ books }, ctx) => {
    const book = await books.get({ id: ctx.params.id });
    if (!book) throw new NotFoundException(`No book ${ctx.params.id}`);
    return { book };
  });
