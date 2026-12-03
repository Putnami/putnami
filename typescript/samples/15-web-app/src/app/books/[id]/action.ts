// src/app/books/[id]/action.ts
import { NotFoundException, redirect } from '@putnami/application';
import { OneOf, Optional, repositoryToken, Uuid } from '@putnami/database';
import { action } from '@putnami/web';
import { BooksTable } from '../../../db/books';

export default action()
  .params({ id: Uuid })
  .body({ intent: OneOf('toggle', 'rename'), title: Optional(String) })
  .inject({ books: repositoryToken(BooksTable) })
  .handle(async ({ books }, ctx) => {
    const book = await books.get({ id: ctx.params.id });
    if (!book) throw new NotFoundException(`No book ${ctx.params.id}`);
    const { intent, title } = await ctx.body();
    const change = intent === 'toggle' ? { read: !book.read } : { title: title?.trim() || book.title };
    await books.save({ ...book, ...change });
    return redirect(`/books/${book.id}`, 303);
  });
