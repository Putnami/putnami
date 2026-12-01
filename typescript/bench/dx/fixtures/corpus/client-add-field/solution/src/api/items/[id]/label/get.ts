import { endpoint } from '@putnami/application';
import { ItemsClient } from '../../../../../clients/items/src';

// GET /items/[id]/label: the consumer side, which reads the item through the generated client.
export const GET = endpoint()
  .params({ id: String })
  .inject({ itemsClient: ItemsClient })
  .returns({ label: String })
  .handle(async (ctx) => {
    const item = await ctx.deps.itemsClient.getItems_id({ path: { id: ctx.params.id } });
    return { label: `${item.name} (${item.category})` };
  });
