// src/app/action.ts
import { redirect } from '@putnami/application';
import { repositoryToken } from '@putnami/database';
import { action, invalid } from '@putnami/web';
import { BooksTable } from '../db/books';

export interface AddBookFailure {
  title: string;
  author: string;
  error: string;
}

export default action()
  .body({ title: String, author: String })
  .inject({ books: repositoryToken(BooksTable) })
  .handle(async ({ books }, ctx) => {
    const { title, author } = await ctx.body();
    if (title.trim() === '') {
      return invalid<AddBookFailure>({ title, author, error: 'A title is required.' });
    }
    await books.save({ id: crypto.randomUUID(), title: title.trim(), author: author.trim() });
    return redirect('/', 303);
  });
