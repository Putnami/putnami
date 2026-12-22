// src/app/books/[id]/action.ts
import { redirect } from '@putnami/application';
import { OneOf, Optional, Uuid } from '@putnami/database';
import { action } from '@putnami/web';
import { BookService } from '../../../books/books.service';

export default action()
  .params({ id: Uuid })
  .body({ intent: OneOf('toggle', 'rename'), title: Optional(String) })
  .inject({ books: BookService })
  .handle(async ({ books }, ctx) => {
    const book = await books.get(ctx.params.id);
    const { intent, title } = await ctx.body();
    const change = intent === 'toggle' ? { read: !book.read } : { title: title?.trim() || book.title };
    await books.update({ ...book, ...change });
    return redirect(`/books/${book.id}`, 303);
  });
