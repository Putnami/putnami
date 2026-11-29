import { api, application, http, logger, type Plugin } from '@putnami/application';
import { sql, sqlSourceInline } from '@putnami/database';
import type { MigrationContributor } from '@putnami/migration';
import { migration } from './migrations/001-create-notes';

const migrations: Plugin & MigrationContributor = {
  migrationSources: () => [
    sqlSourceInline({
      namespace: 'app',
      datasource: { name: 'default', schema: 'public' },
      definitions: [migration],
    }),
  ],
};

export const app = () =>
  application()
    .use(http())
    .use(logger())
    .use(sql({ autoApply: true }))
    .use(migrations)
    .use(api());
