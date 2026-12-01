import { badRequest } from '@putnami/application';
import { action } from '@putnami/web';
import { addTodo } from './store';

export default action(async (ctx) => {
  const form = await ctx.req.formData();
  const title = String(form.get('title') ?? '').trim();
  if (title === '') {
    return badRequest({ error: 'A todo needs a title' });
  }
  return { ok: true, todo: addTodo(title) };
});
