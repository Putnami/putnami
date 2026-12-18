import type { Repository } from '@putnami/database';
import type { Tag, TagsTable } from './tags.table';

/** The tags domain: the pages call it, and it reads and writes the tags table through its repository. */
export class TagService {
  constructor(private readonly tags: Repository<typeof TagsTable>) {}

  /** Every tag, by name. */
  list(): Promise<Tag[]> {
    return this.tags.find({}, { orderBy: 'name ASC' });
  }

  /** Adds a tag with this name. */
  add(name: string): Promise<Tag> {
    return this.tags.save({ id: crypto.randomUUID(), name });
  }
}
