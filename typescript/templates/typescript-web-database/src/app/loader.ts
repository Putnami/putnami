import { repositoryToken } from '@putnami/database';
import { loader } from '@putnami/web';
import { ItemsTable } from '../db/items';

export default loader()
  .inject({ items: repositoryToken(ItemsTable) })
  .handle(async ({ items }) => ({
    items: await items.find({}, { orderBy: 'createdAt DESC', limit: 100 }),
  }));
