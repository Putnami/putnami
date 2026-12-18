import { loader } from '@putnami/web';
import { ItemService } from '../items/items.service';

export default loader()
  .inject({ items: ItemService })
  .handle(async ({ items }) => ({ items: await items.list() }));
