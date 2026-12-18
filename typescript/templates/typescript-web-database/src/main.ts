import { application, http, logger } from '@putnami/application';
import { provideRepository, repositoryToken, sql } from '@putnami/database';
import { react } from '@putnami/web';
import { ItemService } from './items/items.service';
import { ItemsTable, itemsMigrations } from './items/items.table';
import { TagService } from './tags/tags.service';
import { TagsTable, tagsMigrations } from './tags/tags.table';

export const app = () =>
  application()
    .use(logger())
    .use(http())
    .use(sql({ autoApply: true }))
    .use(itemsMigrations)
    .use(tagsMigrations)
    .register(provideRepository(ItemsTable))
    .provide(ItemService, { deps: [repositoryToken(ItemsTable)] })
    .register(provideRepository(TagsTable))
    .provide(TagService, { deps: [repositoryToken(TagsTable)] })
    .use(react());
