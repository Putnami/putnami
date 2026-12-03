import { application, http, logger } from '@putnami/application';
import { provideRepository, sql } from '@putnami/database';
import { react } from '@putnami/web';
import { ItemsTable, itemsMigrations } from './db/items';

export const app = () =>
  application()
    .use(logger())
    .use(http())
    .use(sql({ autoApply: true }))
    .use(itemsMigrations)
    .register(provideRepository(ItemsTable))
    .use(react());
