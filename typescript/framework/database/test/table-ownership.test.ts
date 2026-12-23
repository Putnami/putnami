import { describe, expect, it } from 'bun:test';
import { application, composeModules, module } from '@putnami/application';
import { specTest } from '@putnami/spectest';
import { Column, Key, Table, Uuid } from '../src';
import { sqlSourceInline } from '../src/migrations/sql-source';
import { provideRepository } from '../src/repository/repository-di';
import { ownTables, tablesNamed } from '../src/table-ownership';

const check = (name: string) => ({ feature: 'typescript/sql-migrations', requirement: 'table-ownership', check: name });

const UsersTable = Table('users', { id: Key(Uuid), name: Column(String) });
const FollowsTable = Table('follows', { followerId: Key(Uuid), followeeId: Key(Uuid) });

/** A plugin contributing one migration in `namespace`. */
function migrations(namespace: string, name: string, sql: string, datasource = 'default') {
  return {
    name: `${namespace}-migrations`,
    migrationSources: () => [
      sqlSourceInline({ namespace, datasource: { name: datasource, schema: 'public' }, definitions: [{ name, sql }] }),
    ],
  };
}

const identityModule = () =>
  module('identity')
    .use(ownTables(UsersTable))
    .use(migrations('identity', '20260101000000_users', 'CREATE TABLE users (id UUID PRIMARY KEY, name TEXT);'))
    .register(provideRepository(UsersTable, { visibility: 'private' }));

async function build(...modules: Parameters<ReturnType<typeof application>['use']>[0][]): Promise<void> {
  const app = application();
  for (const child of modules) app.use(child);
  await app.build({ publishCapabilityManifest: false, publishMigrationArtifacts: false, writeRoutes: false });
}

describe('table ownership', () => {
  specTest(
    'refuses a repository another module registers over an owned table, naming the owner',
    check('another-module-repository-of-an-owned-table-fails'),
    async () => {
      const profiles = module('profiles').register(provideRepository(UsersTable));
      await expect(build(identityModule(), profiles)).rejects.toThrow(
        "Module 'profiles' registers a repository of table \"users\", which module 'identity' owns",
      );
      // A table with the same name, declared again, is the same table.
      const again = Table('users', { id: Key(Uuid) });
      await expect(build(identityModule(), module('copy').register(provideRepository(again)))).rejects.toThrow(
        "which module 'identity' owns",
      );
      // Inside a composition, and on the application itself, too.
      await expect(
        build(composeModules([identityModule(), module('p').register(provideRepository(again))])),
      ).rejects.toThrow("Module 'p' registers a repository");
    },
  );

  specTest(
    'refuses a migration of another module whose SQL names an owned table',
    check('another-module-migration-naming-an-owned-table-fails'),
    async () => {
      const profiles = module('profiles').use(
        migrations(
          'profiles',
          '20260101000100_follows',
          'CREATE TABLE follows (follower_id UUID REFERENCES "public"."users"(id));',
        ),
      );
      await expect(build(identityModule(), profiles)).rejects.toThrow(
        'Migration "profiles/20260101000100_follows" of module \'profiles\' names table "users", which module \'identity\' owns',
      );
      const twice = module('accounts').use(ownTables(UsersTable));
      await expect(build(identityModule(), twice)).rejects.toThrow(
        "Modules 'identity' and 'accounts' both own table \"users\"",
      );
    },
  );

  specTest(
    'lets the owner, its nested modules and other modules on other tables build',
    check('the-owner-and-its-nested-modules-use-their-tables'),
    async () => {
      const nested = identityModule().use(
        module('sessions').use(
          migrations('sessions', '20260101000200_s', 'ALTER TABLE users ADD COLUMN seen TIMESTAMPTZ;'),
        ),
      );
      const profiles = module('profiles')
        .use(ownTables(FollowsTable))
        .use(
          migrations(
            'profiles',
            '20260101000100_follows',
            "-- users stay in identity\nCREATE TABLE follows (follower_id UUID NOT NULL); COMMENT ON TABLE follows IS 'not users';",
          ),
        )
        .register(provideRepository(FollowsTable));
      // A table of the same name on another datasource is another table.
      const billing = module('billing').use(
        migrations('billing', '20260101000300_users', 'CREATE TABLE users (id UUID PRIMARY KEY);', 'billing'),
      );
      await expect(build(nested, profiles, billing)).resolves.toBeUndefined();
    },
  );

  it('reports a crossing with no frame of the framework, which the build would print after the message', async () => {
    const twice = module('accounts').use(ownTables(UsersTable));
    const migration = module('m').use(migrations('m', '20260101000100_m', 'ALTER TABLE users ADD COLUMN x INT;'));
    for (const other of [module('profiles').register(provideRepository(UsersTable)), twice, migration]) {
      const error = await build(identityModule(), other).then(
        () => undefined,
        (reason: Error) => reason,
      );
      expect(error?.stack).toBe(`Error: ${error?.message}`);
    }
  });

  it('refuses the crossing when the application starts, not only when it builds', async () => {
    const app = application()
      .use(identityModule())
      .use(module('profiles').register(provideRepository(UsersTable)));
    await expect(app.prepare()).rejects.toThrow('Module \'profiles\' registers a repository of table "users"');
  });

  it('reads the tables a statement names, not its comments and strings', () => {
    expect(
      [
        ...tablesNamed(
          `CREATE TABLE IF NOT EXISTS app."Orders" (id int REFERENCES items(id));
         /* FROM ghosts */ INSERT INTO audit VALUES ('FROM strings');
         UPDATE ONLY stock SET n = 1; DELETE FROM carts; SELECT * FROM a JOIN b ON true;
         TRUNCATE logs; CREATE INDEX i ON public.lines (id); DO $body$ BEGIN PERFORM 1 FROM hidden; END $body$;`,
        ),
      ].sort(),
    ).toEqual(['a', 'audit', 'b', 'carts', 'items', 'lines', 'logs', 'orders', 'stock', 'true']);
  });
});
