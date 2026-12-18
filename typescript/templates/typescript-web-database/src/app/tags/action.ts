import { redirect } from '@putnami/application';
import { action, invalid } from '@putnami/web';
import { TagService } from '../../tags/tags.service';

export interface AddTagFailure {
  name: string;
  error: string;
}

export default action()
  .body({ name: String })
  .inject({ tags: TagService })
  .handle(async ({ tags }, ctx) => {
    const { name } = await ctx.body();
    if (name.trim() === '') {
      return invalid<AddTagFailure>({ name, error: 'A name is required.' });
    }
    await tags.add(name.trim());
    return redirect('/tags', 303);
  });
