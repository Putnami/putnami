import { redirect } from '@putnami/application';
import { action, invalid } from '@putnami/web';
import { ItemService } from '../items/items.service';

export interface AddItemFailure {
  title: string;
  error: string;
}

export default action()
  .body({ title: String })
  .inject({ items: ItemService })
  .handle(async ({ items }, ctx) => {
    const { title } = await ctx.body();
    if (title.trim() === '') {
      return invalid<AddItemFailure>({ title, error: 'A title is required.' });
    }
    await items.add(title.trim());
    return redirect('/', 303);
  });
