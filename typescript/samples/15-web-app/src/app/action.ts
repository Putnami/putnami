// src/app/action.ts
import { redirect } from '@putnami/application';
import { action, invalid } from '@putnami/web';
import { BookService } from '../books/books.service';

export interface AddBookFailure {
  title: string;
  author: string;
  error: string;
}

export default action()
  .body({ title: String, author: String })
  .inject({ books: BookService })
  .handle(async ({ books }, ctx) => {
    const { title, author } = await ctx.body();
    if (title.trim() === '') {
      return invalid<AddBookFailure>({ title, author, error: 'A title is required.' });
    }
    await books.add(title.trim(), author.trim());
    return redirect('/', 303);
  });
