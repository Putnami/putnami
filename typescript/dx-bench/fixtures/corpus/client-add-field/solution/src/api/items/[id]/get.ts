import { endpoint } from '@putnami/application';
import { NotFoundException } from '@putnami/runtime';
import { items } from '../../../store';

// GET /items/[id]: one item of the provider.
export const GET = endpoint()
  .params({ id: String })
  .returns({ id: String, name: String, category: String })
  .handle((ctx) => {
    const item = items.get(ctx.params.id);
    if (!item) {
      throw new NotFoundException('item not found');
    }
    return { id: item.id, name: item.name, category: item.category };
  });
