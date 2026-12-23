import type { Repository } from '@putnami/database';
import type { Item, ItemsTable } from './items.table';

/** Reads and writes the items table through its repository, for the pages that list and add items. */
export class ItemService {
  constructor(private readonly items: Repository<typeof ItemsTable>) {}

  /** The latest items, newest first. */
  list(): Promise<Item[]> {
    return this.items.find({}, { orderBy: 'createdAt DESC, id', limit: 100 });
  }

  /** Adds an item with this title. */
  add(title: string): Promise<Item> {
    return this.items.save({ id: crypto.randomUUID(), title });
  }
}
