import { badRequest } from '@putnami/application';
import { action } from '@putnami/web';
import { addBook } from './store';

export default action(async (ctx) => {
  const form = await ctx.req.formData();
  const title = String(form.get('title') ?? '').trim();
  const author = String(form.get('author') ?? '').trim();
  if (title === '' || title.length > 200 || author === '') {
    return badRequest({ error: 'A book needs a title of at most 200 characters and an author' });
  }
  return { ok: true, book: await addBook(title, author) };
});
