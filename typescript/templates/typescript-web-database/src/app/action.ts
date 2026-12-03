import { redirect } from '@putnami/application';
import { repositoryToken } from '@putnami/database';
import { action, invalid } from '@putnami/web';
import { ItemsTable } from '../db/items';

export interface AddItemFailure {
  title: string;
  error: string;
}

export default action()
  .body({ title: String })
  .inject({ items: repositoryToken(ItemsTable) })
  .handle(async ({ items }, ctx) => {
    const { title } = await ctx.body();
    if (title.trim() === '') {
      return invalid<AddItemFailure>({ title, error: 'A title is required.' });
    }
    await items.save({ id: crypto.randomUUID(), title: title.trim() });
    return redirect('/', 303);
  });
