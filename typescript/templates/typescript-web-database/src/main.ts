import { application, http, logger } from '@putnami/application';
import { provideRepository, repositoryToken, sql } from '@putnami/database';
import { react } from '@putnami/web';
import { ItemService, ItemsTable, itemsMigrations } from './items';
import { TagService, TagsTable, tagsMigrations } from './tags';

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
