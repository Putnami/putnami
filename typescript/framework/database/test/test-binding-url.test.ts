/**
 * provision() without the Putnami CLI: DATABASE_URL names the server when no
 * DATABASE_TEST_BINDINGS is injected and no CLI task runs the tests.
 */
import { afterEach, beforeEach, describe, expect, it, setDefaultTimeout } from 'bun:test';
import { mkdirSync, mkdtempSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { emitMigrationBundle } from '@putnami/migration';
import { specTest } from '@putnami/spectest';
import { restoreEnv } from '@putnami/utils';
import { closeAllDatabases, database } from '../src/factory';
import { SQLSource } from '../src/migrations/sql-source';
import { parseTestBinding } from '../src/postgres/binding';
import { declaredDatasources, testBindingFromDatabaseUrl } from '../src/test-binding-url';
import { defaultSources, planDatabases, provision, TestProviderSkip } from '../src/test-provider';
import { ensurePostgresContainer, isDockerAvailable, POSTGRES_SETUP_TIMEOUT_MS } from './utils/postgres-helper';

// The live case creates, migrates and drops databases: leave room for a loaded CI host.
setDefaultTimeout(120_000);

const SPEC = { feature: 'typescript/sql-migrations', requirement: 'test-database-from-url' } as const;

/** A URL whose port nothing listens on: reaching it fails at once. */
const CLOSED = 'postgres://app:secret-pw@127.0.0.1:1/shop?sslmode=disable&connect_timeout=1';

const VARIABLES = ['DATABASE_URL', 'DATABASE_TEST_BINDINGS', 'PUTNAMI_PROJECT_ROOT'] as const;
const saved = Object.fromEntries(VARIABLES.map((name) => [name, process.env[name]])) as Record<
  (typeof VARIABLES)[number],
  string | undefined
>;

function migration(datasource: string, schema: string, table: string): SQLSource {
  return new SQLSource({
    namespace: table,
    datasource: { name: datasource, schema },
    definitions: [
      {
        name: `20260101000000_create_${table}`,
        sql: `CREATE TABLE ${table} (id INT PRIMARY KEY);`,
        down: `DROP TABLE ${table};`,
      },
    ],
  });
}

/** A project whose build wrote `sources` into its migration bundle, and optionally its infra requirements. */
async function project(sources: SQLSource[], requirements?: unknown): Promise<string> {
  const root = mkdtempSync(join(tmpdir(), 'provision-url-'));
  await emitMigrationBundle(sources, 'url-api', root);
  if (requirements !== undefined) {
    mkdirSync(join(root, 'infra'));
    writeFileSync(join(root, 'infra', 'requirements.json'), JSON.stringify(requirements));
  }
  return root;
}

/** The URL of a connection spec, as a developer would write it. */
function urlOf(c: { host?: string; port?: number; user?: string; password?: string; database?: string; dsn?: string }) {
  if (c.dsn) return c.dsn;
  const auth = `${encodeURIComponent(c.user ?? 'postgres')}:${encodeURIComponent(c.password ?? '')}`;
  return `postgres://${auth}@${c.host ?? 'localhost'}:${c.port ?? 5432}/${c.database ?? 'postgres'}?sslmode=disable`;
}

/**
 * The server of the live case: DATABASE_URL, else the server of an injected
 * DATABASE_TEST_BINDINGS, else the container the other live suites use.
 */
async function liveUrl(): Promise<string | undefined> {
  if (saved.DATABASE_URL?.trim()) return saved.DATABASE_URL;
  if (saved.DATABASE_TEST_BINDINGS?.trim()) {
    const entry = Object.values(parseTestBinding(saved.DATABASE_TEST_BINDINGS).databases ?? {})[0];
    if (entry?.connection) return urlOf(entry.connection);
  }
  if (await isDockerAvailable()) {
    return urlOf(await ensurePostgresContainer('sql-test'));
  }
  return undefined;
}

describe('a test binding from DATABASE_URL', () => {
  beforeEach(() => {
    for (const name of VARIABLES) delete process.env[name];
  });

  afterEach(() => {
    for (const name of VARIABLES) restoreEnv(name, saved[name]);
  });

  specTest(
    'provision() connects to the DATABASE_URL server when no test binding is set',
    { ...SPEC, check: 'provision-reads-the-database-url-when-no-test-binding-is-set' },
    async () => {
      const projectRoot = await project([]);
      await expect(provision({ sources: [], projectRoot })).rejects.toThrow(/DATABASE_TEST_BINDINGS, or DATABASE_URL/);
      process.env['DATABASE_URL'] = CLOSED;
      // It goes past the binding check and fails on the server the URL names.
      const failure = await provision({ sources: [], projectRoot }).then(
        () => undefined,
        (error: Error) => error,
      );
      expect(failure).toBeInstanceOf(Error);
      expect(failure?.message).not.toContain('no test database binding');
      expect(failure?.message).not.toContain('secret-pw');
    },
  );

  specTest(
    'an injected DATABASE_TEST_BINDINGS wins over DATABASE_URL, and under the CLI the URL is never read',
    { ...SPEC, check: 'an-injected-test-binding-wins-over-the-database-url' },
    async () => {
      const projectRoot = await project([]);
      process.env['DATABASE_URL'] = CLOSED;
      process.env['DATABASE_TEST_BINDINGS'] = JSON.stringify({ protocolVersion: 1, mode: 'skip' });
      await expect(provision({ sources: [], projectRoot })).rejects.toBeInstanceOf(TestProviderSkip);
      // putnami test injected none (--infra-down, or no database declared): fail closed.
      delete process.env['DATABASE_TEST_BINDINGS'];
      process.env['PUTNAMI_PROJECT_ROOT'] = projectRoot;
      await expect(provision({ sources: [], projectRoot })).rejects.toThrow(
        /no test database binding: this project declares no database: .*modules its entry point exports.*not in the generated file/,
      );
    },
  );

  it('under the CLI, a project that declares its database is told the run provisioned no server, not to declare it', async () => {
    const projectRoot = await project([], {
      protocolVersion: 2,
      databases: [{ name: 'default', engine: 'postgres', schemas: ['public'] }],
    });
    process.env['PUTNAMI_PROJECT_ROOT'] = projectRoot;
    const failure = await provision({ sources: [], projectRoot }).then(
      () => undefined,
      (error: Error) => error,
    );
    expect(failure?.message).toContain('infra/requirements.json declares default, but this run provisioned no server');
    expect(failure?.message).not.toContain('this project declares no database');
    // It names how to point the run at a server the developer already runs.
    expect(failure?.message).toContain('set PUTNAMI_TEST_PG_URL to the URL of a PostgreSQL server you already run');
  });

  specTest(
    'the binding isolates and migrates the datasources the project declares',
    { ...SPEC, check: 'a-database-url-test-binding-isolates-and-migrates-the-declared-datasources' },
    async () => {
      const binding = testBindingFromDatabaseUrl(CLOSED);
      expect(binding).toEqual({
        protocolVersion: 1,
        mode: 'require',
        isolation: 'database',
        applyMigrations: true,
        databases: { default: { engine: 'postgres', schema: 'public', connection: { dsn: CLOSED } } },
      });
      if (!binding) throw new Error('no binding');
      // Each suite gets its own database beside the one the URL names.
      const [plan] = planDatabases(binding, () => '0123456789abcdef');
      expect(plan?.isoDB).toBe('shop_t_0123456789abcdef');

      // A non-default datasource: read from the migration bundle the generate step wrote.
      const bundled = await project([migration('app', 'inventory', 'items')]);
      expect(declaredDatasources(bundled)).toEqual([{ name: 'app', schema: 'inventory' }]);
      const app = testBindingFromDatabaseUrl(CLOSED, [], declaredDatasources(bundled));
      expect(app?.databases).toEqual({ app: { engine: 'postgres', schema: 'inventory', connection: { dsn: CLOSED } } });
      expect(defaultSources(app ?? binding, bundled).sources).toHaveLength(1);

      // The committed infra requirements win over the bundle.
      const required = await project([migration('app', 'inventory', 'items')], {
        databases: [
          { name: 'orders', engine: 'postgres', schemas: ['sales'] },
          { name: 'cache', engine: 'redis' },
        ],
      });
      expect(declaredDatasources(required)).toEqual([{ name: 'orders', schema: 'sales' }]);

      // The suite's own datasources win over both.
      expect(testBindingFromDatabaseUrl(CLOSED, ['orders', 'audit'], declaredDatasources(required))?.databases).toEqual(
        {
          orders: { engine: 'postgres', schema: 'sales', connection: { dsn: CLOSED } },
          audit: { engine: 'postgres', schema: 'public', connection: { dsn: CLOSED } },
        },
      );
      expect(declaredDatasources(await project([]))).toEqual([]);
    },
  );

  it('reads nothing from an empty URL, and names DATABASE_URL, never its value, when it is malformed', () => {
    expect(testBindingFromDatabaseUrl(undefined)).toBeUndefined();
    expect(testBindingFromDatabaseUrl('  ')).toBeUndefined();
    expect(() => testBindingFromDatabaseUrl('mysql://u:hidden@h/db')).toThrow(
      /DATABASE_URL is not a valid postgres URL/,
    );
    expect(() => testBindingFromDatabaseUrl('mysql://u:hidden@h/db')).not.toThrow(/hidden/);
  });
});

// A live server. It carries no specTest: it skips without a server, and a
// skipped attestation would block the enforce gate.
const LIVE_URL = await liveUrl().catch(() => undefined);

describe.skipIf(!LIVE_URL)('a test binding from DATABASE_URL (live)', () => {
  beforeEach(() => {
    for (const name of VARIABLES) delete process.env[name];
    process.env['DATABASE_URL'] = LIVE_URL;
  });

  afterEach(() => {
    for (const name of VARIABLES) restoreEnv(name, saved[name]);
  });

  it(
    'provisions a migrated database for a non-default datasource and drops it',
    async () => {
      const projectRoot = await project([migration('app', 'inventory', 'items')]);
      const result = await provision({ projectRoot });
      try {
        expect(Object.keys(result.binding.databases ?? {})).toEqual(['app']);
        const sql = await database('app');
        await sql`INSERT INTO items (id) VALUES (1)`;
        const [{ count }] = await sql<{ count: number }[]>`SELECT count(*)::int AS count FROM items`;
        expect(count).toBe(1);
        const [{ schema }] = await sql<{ schema: string }[]>`SELECT current_schema() AS schema`;
        expect(schema).toBe('inventory');
      } finally {
        await closeAllDatabases();
        await result.cleanup();
      }
    },
    POSTGRES_SETUP_TIMEOUT_MS,
  );
});
