import { loader } from '@putnami/web';
import { ItemService } from '../items';

export default loader()
  .inject({ items: ItemService })
  .handle(async ({ items }) => ({ items: await items.list() }));
