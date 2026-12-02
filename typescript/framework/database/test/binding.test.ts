import { afterEach, describe, expect, it } from 'bun:test';
import { readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { type InferConfig, resetConfigLoader } from '@putnami/runtime';
import { specTest } from '@putnami/spectest';
import {
  ENV_DATABASE_BINDINGS,
  parseDatabaseBinding,
  resolveBindingEntry,
  resolveDatabaseBinding,
  setDatabaseBindingOverride,
} from '../src/postgres/binding';
import type { PostgresConfig } from '../src/postgres/config';
import { __setIdentityResolverForTests, applyConnectionParams, buildOptions } from '../src/postgres/options';

const baseConfig: InferConfig<typeof PostgresConfig> = {
  host: 'localhost',
  port: 5432,
  database: 'app',
  ssl: false,
  poolSize: 10,
  debug: false,
  maxRowLimit: 10_000,
  slowQueryThresholdMs: 0,
  statementTimeoutMs: 30_000,
  idleInTransactionTimeoutMs: 300_000,
  connectTimeout: 10,
  idleTimeout: 60,
  maxLifetime: 0,
};

// The binding fixtures of the database protocol: valid/ holds the documents every
// implementation accepts, invalid/ the documents every implementation refuses.
const BINDING_FIXTURES = join(__dirname, '../../../../protocols/database/fixtures/binding');

function fixtures(verdict: 'valid' | 'invalid'): Array<{ name: string; raw: string }> {
  const dir = join(BINDING_FIXTURES, verdict);
  return readdirSync(dir)
    .filter((name) => name.endsWith('.json'))
    .sort()
    .map((name) => ({ name, raw: readFileSync(join(dir, name), 'utf8') }));
}

function binding(databases: Record<string, unknown>): string {
  return JSON.stringify({ protocolVersion: 1, databases });
}

afterEach(() => {
  __setIdentityResolverForTests(null);
  delete process.env[ENV_DATABASE_BINDINGS];
});

describe('parseDatabaseBinding', () => {
  specTest(
    'gives every valid fixture of the protocol the accept verdict',
    {
      feature: 'database/datasource-contract',
      requirement: 'the-typescript-adapter-reads-the-binding',
      check: 'the-typescript-parser-gives-each-binding-the-protocol-verdict',
    },
    () => {
      const valid = fixtures('valid');
      expect(valid.length).toBeGreaterThan(0);
      const refused: string[] = [];
      for (const { name, raw } of valid) {
        try {
          parseDatabaseBinding(raw);
        } catch (err) {
          refused.push(`${name}: ${err instanceof Error ? err.message : String(err)}`);
        }
      }
      expect(refused).toEqual([]);
    },
  );

  specTest(
    'gives every invalid fixture of the protocol the refuse verdict, with a database error code',
    {
      feature: 'database/datasource-contract',
      requirement: 'the-typescript-adapter-reads-the-binding',
      check: 'the-typescript-parser-gives-each-binding-the-protocol-verdict',
    },
    () => {
      const invalid = fixtures('invalid');
      expect(invalid.length).toBeGreaterThan(0);
      const accepted: string[] = [];
      const uncoded: string[] = [];
      for (const { name, raw } of invalid) {
        try {
          parseDatabaseBinding(raw);
          accepted.push(name);
        } catch (err) {
          const message = err instanceof Error ? err.message : String(err);
          if (!/: database\.[a-z_]+: /.test(message)) {
            uncoded.push(`${name}: ${message}`);
          }
        }
      }
      expect(accepted).toEqual([]);
      expect(uncoded).toEqual([]);
    },
  );

  specTest(
    'refuses an unknown member at the document, entry and connection levels with database.unknown_field',
    {
      feature: 'database/datasource-contract',
      requirement: 'the-typescript-adapter-reads-the-binding',
      check: 'the-typescript-parser-gives-each-binding-the-protocol-verdict',
    },
    () => {
      const entry = { engine: 'postgres', schema: 'iam', connection: { host: 'h', database: 'auth' } };
      const document = JSON.stringify({ protocolVersion: 1, pool: 10, databases: { auth: entry } });
      const inEntry = binding({ auth: { ...entry, pool: 10 } });
      const inConnection = binding({ auth: { ...entry, connection: { ...entry.connection, pool: 10 } } });
      for (const raw of [document, inEntry, inConnection]) {
        expect(() => parseDatabaseBinding(raw)).toThrow(/database\.unknown_field/);
      }
    },
  );

  specTest(
    'refuses a schema outside the identifier pattern with database.invalid_schema',
    {
      feature: 'database/datasource-contract',
      requirement: 'the-typescript-adapter-reads-the-binding',
      check: 'the-typescript-parser-gives-each-binding-the-protocol-verdict',
    },
    () => {
      for (const schema of ['9iam', 'ia m', 'iam-core', ' iam']) {
        expect(() =>
          parseDatabaseBinding(
            binding({ auth: { engine: 'postgres', schema, connection: { host: 'h', database: 'auth' } } }),
          ),
        ).toThrow(/database\.invalid_schema/);
      }
      expect(() =>
        parseDatabaseBinding(
          binding({ auth: { engine: 'postgres', schema: '_iam$1', connection: { host: 'h', database: 'auth' } } }),
        ),
      ).not.toThrow();
    },
  );

  specTest(
    'accepts a valid multi-datasource binding',
    {
      feature: 'database/datasource-contract',
      requirement: 'the-typescript-adapter-reads-the-binding',
      check: 'the-typescript-parser-gives-each-binding-the-protocol-verdict',
    },
    () => {
      const doc = parseDatabaseBinding(
        binding({
          auth: { engine: 'postgres', schema: 'iam', connection: { host: 'h', database: 'auth' } },
          billing: { engine: 'postgres', schema: 'billing', connection: { instance: 'p:r:b', database: 'billing' } },
        }),
      );
      expect(Object.keys(doc.databases ?? {}).sort()).toEqual(['auth', 'billing']);
    },
  );

  specTest(
    'rejects an unsupported protocolVersion',
    {
      feature: 'database/datasource-contract',
      requirement: 'the-typescript-adapter-reads-the-binding',
      check: 'the-typescript-parser-gives-each-binding-the-protocol-verdict',
    },
    () => {
      expect(() => parseDatabaseBinding(JSON.stringify({ protocolVersion: 2, databases: {} }))).toThrow();
    },
  );

  specTest(
    'rejects a connection with more than one transport strategy',
    {
      feature: 'database/datasource-contract',
      requirement: 'the-typescript-adapter-reads-the-binding',
      check: 'the-typescript-parser-gives-each-binding-the-protocol-verdict',
    },
    () => {
      expect(() =>
        parseDatabaseBinding(
          binding({ auth: { engine: 'postgres', schema: 'iam', connection: { dsn: 'postgres://x/a', host: 'h' } } }),
        ),
      ).toThrow();
    },
  );

  specTest(
    'rejects a dsn connection carrying ssl',
    {
      feature: 'database/datasource-contract',
      requirement: 'the-typescript-adapter-reads-the-binding',
      check: 'the-typescript-parser-gives-each-binding-the-protocol-verdict',
    },
    () => {
      expect(() =>
        parseDatabaseBinding(
          binding({ auth: { engine: 'postgres', schema: 'iam', connection: { dsn: 'postgres://x/a', ssl: true } } }),
        ),
      ).toThrow();
    },
  );

  specTest(
    'rejects a non-postgres engine',
    {
      feature: 'database/datasource-contract',
      requirement: 'the-typescript-adapter-reads-the-binding',
      check: 'the-typescript-parser-gives-each-binding-the-protocol-verdict',
    },
    () => {
      expect(() =>
        parseDatabaseBinding(
          binding({ auth: { engine: 'mysql', schema: 'iam', connection: { host: 'h', database: 'a' } } }),
        ),
      ).toThrow();
    },
  );

  specTest(
    'rejects a missing schema',
    {
      feature: 'database/datasource-contract',
      requirement: 'the-typescript-adapter-reads-the-binding',
      check: 'the-typescript-parser-gives-each-binding-the-protocol-verdict',
    },
    () => {
      expect(() =>
        parseDatabaseBinding(binding({ auth: { engine: 'postgres', connection: { host: 'h', database: 'a' } } })),
      ).toThrow();
    },
  );

  specTest(
    'rejects a non-canonical datasource name',
    {
      feature: 'database/datasource-contract',
      requirement: 'the-typescript-adapter-reads-the-binding',
      check: 'the-typescript-parser-gives-each-binding-the-protocol-verdict',
    },
    () => {
      expect(() =>
        parseDatabaseBinding(
          binding({ 'Not A Name': { engine: 'postgres', schema: 'iam', connection: { host: 'h', database: 'a' } } }),
        ),
      ).toThrow();
    },
  );
});

describe('resolveBindingEntry', () => {
  it('resolves a structured TCP datasource with ssl and physical database', () => {
    const doc = parseDatabaseBinding(
      binding({
        auth: {
          engine: 'postgres',
          schema: 'iam',
          connection: {
            host: 'db.internal',
            port: 5432,
            database: 'auth_db',
            user: 'app',
            password: 's3cret',
            ssl: true,
          },
        },
      }),
    );
    const resolved = resolveBindingEntry(doc, 'auth');
    expect(resolved.searchPath).toBe('iam');
    expect(resolved.config).toEqual({
      host: 'db.internal',
      port: 5432,
      database: 'auth_db',
      user: 'app',
      password: 's3cret',
      ssl: true,
    });
  });

  it('resolves a Cloud SQL instance to a /cloudsql socket host', () => {
    const doc = parseDatabaseBinding(
      binding({
        billing: {
          engine: 'postgres',
          schema: 'billing',
          connection: { instance: 'my-project:us-central1:billing-db', database: 'billing_db', user: 'app' },
        },
      }),
    );
    const resolved = resolveBindingEntry(doc, 'billing');
    expect(resolved.config.host).toBe('/cloudsql/my-project:us-central1:billing-db');
    expect(resolved.config.database).toBe('billing_db');
    expect(resolved.config.port).toBeUndefined();
  });

  it('parses a DSN into structured config and maps sslmode', () => {
    const doc = parseDatabaseBinding(
      binding({
        events: {
          engine: 'postgres',
          schema: 'events',
          connection: { dsn: 'postgres://app:s3cret@10.0.0.5:5432/analytics?sslmode=require&application_name=svc' },
        },
      }),
    );
    const resolved = resolveBindingEntry(doc, 'events');
    expect(resolved.searchPath).toBe('events');
    expect(resolved.config).toEqual({
      host: '10.0.0.5',
      port: 5432,
      database: 'analytics',
      user: 'app',
      password: 's3cret',
      ssl: true,
    });
    expect(resolved.connectionParams).toEqual({ application_name: 'svc' });
  });

  it('takes the pgx pool parameters out of a DSN and maps the size', () => {
    const doc = parseDatabaseBinding(
      binding({
        primary: {
          engine: 'postgres',
          schema: 'app',
          connection: {
            dsn: 'postgres://u:p@h:5432/db?pool_max_conns=2&pool_min_conns=0&pool_max_conn_idle_time=5s&application_name=svc',
          },
        },
      }),
    );
    const resolved = resolveBindingEntry(doc, 'primary');
    expect(resolved.config.poolSize).toBe(2);
    expect(resolved.connectionParams).toEqual({ application_name: 'svc' });
  });

  it('honors the Cloud SQL ?host= form in a DSN', () => {
    const doc = parseDatabaseBinding(
      binding({
        platform: {
          engine: 'postgres',
          schema: 'public',
          connection: { dsn: 'postgres:///platform?host=/cloudsql/p:r:i' },
        },
      }),
    );
    const resolved = resolveBindingEntry(doc, 'platform');
    expect(resolved.config.host).toBe('/cloudsql/p:r:i');
    expect(resolved.config.database).toBe('platform');
  });

  it('maps sslmode=disable to ssl:false', () => {
    const doc = parseDatabaseBinding(
      binding({
        a: { engine: 'postgres', schema: 's', connection: { dsn: 'postgres://u:p@h:5432/a?sslmode=disable' } },
      }),
    );
    expect(resolveBindingEntry(doc, 'a').config.ssl).toBe(false);
  });

  it('fails for a datasource absent from the binding, listing the available ones', () => {
    const doc = parseDatabaseBinding(
      binding({
        auth: { engine: 'postgres', schema: 'iam', connection: { host: 'h', database: 'auth' } },
        billing: { engine: 'postgres', schema: 'b', connection: { host: 'h', database: 'billing' } },
      }),
    );
    expect(() => resolveBindingEntry(doc, 'ledger')).toThrow(/ledger.*auth.*billing|auth.*billing/);
  });
});

describe('resolveDatabaseBinding (env)', () => {
  specTest(
    'returns undefined when DATABASE_BINDINGS is unset',
    {
      feature: 'database/datasource-contract',
      requirement: 'the-typescript-adapter-reads-the-binding',
      check: 'the-typescript-adapter-resolves-the-injected-binding',
    },
    () => {
      expect(resolveDatabaseBinding('auth', undefined)).toBeUndefined();
      expect(resolveDatabaseBinding('auth', '   ')).toBeUndefined();
    },
  );

  specTest(
    'reads the injected binding from the environment',
    {
      feature: 'database/datasource-contract',
      requirement: 'the-typescript-adapter-reads-the-binding',
      check: 'the-typescript-adapter-resolves-the-injected-binding',
    },
    () => {
      process.env[ENV_DATABASE_BINDINGS] = binding({
        auth: {
          engine: 'postgres',
          schema: 'iam',
          connection: { host: 'db', port: 5432, database: 'auth', user: 'u', password: 'p', ssl: false },
        },
      });
      const resolved = resolveDatabaseBinding('auth');
      expect(resolved?.searchPath).toBe('iam');
      expect(resolved?.config.host).toBe('db');
    },
  );
});

describe('resolveDatabaseBinding (config section)', () => {
  // The managed document as the control plane's resolve overlay merges it into
  // the workload's `database` config section: protocol keys next to
  // non-colliding operator-authored keys.
  const managedSection = {
    operatorKey: 'keep-me',
    protocolVersion: 1,
    databases: {
      auth: {
        engine: 'postgres',
        schema: 'iam',
        connection: { host: 'cfg-db', port: 5432, database: 'auth_cfg', user: 'cu', password: 'cp', ssl: false },
      },
    },
  };

  function setConfigSection(database: unknown): void {
    process.env.CONFIG_DATA = JSON.stringify({ database });
    resetConfigLoader();
  }

  afterEach(() => {
    delete process.env.CONFIG_DATA;
    resetConfigLoader();
  });

  it('wins over DATABASE_BINDINGS when both are present', () => {
    setConfigSection(managedSection);
    process.env[ENV_DATABASE_BINDINGS] = binding({
      auth: { engine: 'postgres', schema: 'iam_env', connection: { host: 'env-db', database: 'auth_env' } },
    });

    const resolved = resolveDatabaseBinding('auth');
    expect(resolved?.config.host).toBe('cfg-db');
    expect(resolved?.config.database).toBe('auth_cfg');
    expect(resolved?.searchPath).toBe('iam');
  });

  it('is authoritative: a datasource missing from the config document never falls through to env', () => {
    setConfigSection({
      protocolVersion: 1,
      databases: { billing: { engine: 'postgres', schema: 'billing', connection: { dsn: 'postgres://cfg/billing' } } },
    });
    process.env[ENV_DATABASE_BINDINGS] = binding({
      auth: { engine: 'postgres', schema: 'iam', connection: { host: 'env-db', database: 'auth_env' } },
    });

    expect(() => resolveDatabaseBinding('auth')).toThrow(/no binding for datasource "auth".*billing/);
  });

  it('falls back to env when the section carries no databases key', () => {
    setConfigSection({ operatorKey: 'keep-me', default: { host: 'localhost', database: 'app' } });
    process.env[ENV_DATABASE_BINDINGS] = binding({
      auth: { engine: 'postgres', schema: 'iam', connection: { host: 'env-db', database: 'auth_env' } },
    });

    const resolved = resolveDatabaseBinding('auth');
    expect(resolved?.config.host).toBe('env-db');
  });

  it('falls back to env when the databases key is empty', () => {
    setConfigSection({ protocolVersion: 1, databases: {} });
    process.env[ENV_DATABASE_BINDINGS] = binding({
      auth: { engine: 'postgres', schema: 'iam', connection: { host: 'env-db', database: 'auth_env' } },
    });

    expect(resolveDatabaseBinding('auth')?.config.host).toBe('env-db');
  });

  it('fails loudly on a non-object databases key instead of degrading to env', () => {
    setConfigSection({ protocolVersion: 1, databases: 'not-an-object' });
    process.env[ENV_DATABASE_BINDINGS] = binding({
      auth: { engine: 'postgres', schema: 'iam', connection: { host: 'env-db', database: 'auth_env' } },
    });

    expect(() => resolveDatabaseBinding('auth')).toThrow(/malformed managed binding/);
  });

  it('applies the same protocol validation as the env transport', () => {
    setConfigSection({ ...managedSection, protocolVersion: 2 });
    expect(() => resolveDatabaseBinding('auth')).toThrow(/unsupported protocolVersion 2/);
  });

  it('lets an explicitly passed raw document bypass the config transport', () => {
    setConfigSection(managedSection);
    const raw = binding({
      auth: { engine: 'postgres', schema: 'iam_raw', connection: { host: 'raw-db', database: 'auth_raw' } },
    });

    const resolved = resolveDatabaseBinding('auth', raw);
    expect(resolved?.config.host).toBe('raw-db');
    expect(resolved?.searchPath).toBe('iam_raw');
  });

  it('a pinned override (the test provider) beats both the config section and env', () => {
    setConfigSection(managedSection);
    process.env[ENV_DATABASE_BINDINGS] = binding({
      auth: { engine: 'postgres', schema: 'iam_env', connection: { host: 'env-db', database: 'auth_env' } },
    });
    const prev = setDatabaseBindingOverride(
      binding({
        auth: { engine: 'postgres', schema: 'iam_iso', connection: { host: 'iso-db', database: 'auth_iso_4f' } },
      }),
    );
    try {
      expect(prev).toBeUndefined();
      const resolved = resolveDatabaseBinding('auth');
      expect(resolved?.config.host).toBe('iso-db');
      expect(resolved?.config.database).toBe('auth_iso_4f');
      expect(resolved?.searchPath).toBe('iam_iso');
    } finally {
      setDatabaseBindingOverride(prev);
    }

    // Cleared override → the config section is back in charge.
    expect(resolveDatabaseBinding('auth')?.config.host).toBe('cfg-db');
  });
});

describe('binding → driver options', () => {
  it('applies the owning schema as the session search_path', async () => {
    const resolved = resolveDatabaseBinding(
      'auth',
      binding({
        auth: {
          engine: 'postgres',
          schema: 'iam',
          connection: { host: 'db.internal', database: 'auth_db', user: 'app', password: 'p', ssl: true },
        },
      }),
    );
    expect(resolved).toBeDefined();
    const options = await buildOptions({ ...baseConfig, ...resolved?.config });
    applyConnectionParams(options, resolved?.searchPath, resolved?.connectionParams);
    expect((options.connection as Record<string, string>)['search_path']).toBe('iam');
    expect(options.host).toBe('db.internal');
    expect(options.ssl).toBe('require');
  });

  // dbtestenv puts pool_max_conns / pool_min_conns / pool_max_conn_idle_time in
  // every test binding, for Go and TypeScript projects alike. The driver turns
  // `connection` into the STARTUP packet, and PostgreSQL refuses a startup
  // parameter it does not know, so leaving them there would fail every
  // connection this adapter opens with
  // `unrecognized configuration parameter "pool_max_conns"`.
  it('keeps the pgx pool parameters out of the connection startup params', async () => {
    const resolved = resolveDatabaseBinding(
      'primary',
      binding({
        primary: {
          engine: 'postgres',
          schema: 'app',
          connection: {
            host: 'db.internal',
            database: 'app_test',
            user: 'u',
            password: 'p',
            params: {
              pool_max_conns: '2',
              pool_min_conns: '0',
              pool_max_conn_idle_time: '5s',
              sslmode: 'disable',
            },
          },
        },
      }),
    );
    const options = await buildOptions({ ...baseConfig, ...resolved?.config });
    applyConnectionParams(options, resolved?.searchPath, resolved?.connectionParams);
    const connection = options.connection as Record<string, string>;
    for (const key of ['pool_max_conns', 'pool_min_conns', 'pool_max_conn_idle_time']) {
      expect(connection[key]).toBeUndefined();
    }
    // sslmode is a client option, not a startup parameter: it turns TLS off
    // instead. The size the connection asked for reaches the driver pool as its
    // ceiling.
    expect(connection?.['sslmode']).toBeUndefined();
    expect(options.ssl).toBeUndefined();
    expect(options.max).toBe(2);
  });

  // PUTNAMI_TEST_PG_URL's query becomes a structured connection's params: a
  // server that refuses TLS, on a host other than loopback, is reached with
  // TLS off when the URL says sslmode=disable.
  it('maps a structured connection sslmode param onto the ssl flag', async () => {
    const structured = (params: Record<string, string>, ssl?: boolean) =>
      resolveDatabaseBinding(
        'primary',
        binding({
          primary: {
            engine: 'postgres',
            schema: 'app',
            connection: { host: 'db.internal', database: 'app', user: 'u', password: 'p', ssl, params },
          },
        }),
      );
    const disabled = structured({ sslmode: 'disable', application_name: 'svc' });
    expect(disabled?.config.ssl).toBe(false);
    expect(disabled?.connectionParams).toEqual({ application_name: 'svc' });
    const options = await buildOptions({ ...baseConfig, ...disabled?.config });
    expect(options.ssl).toBeUndefined();

    expect(structured({ sslmode: 'require' })?.config.ssl).toBe(true);
    expect(structured({ sslmode: 'disable' }, true)?.config.ssl).toBe(false);
    expect(structured({ sslmode: 'disable' })?.connectionParams).toBeUndefined();
    expect(structured({ application_name: 'svc' }, true)?.config.ssl).toBe(true);
  });

  it('carries extra DSN params (application_name) into connection startup params', async () => {
    const resolved = resolveDatabaseBinding(
      'events',
      binding({
        events: {
          engine: 'postgres',
          schema: 'events',
          connection: { dsn: 'postgres://u:p@h:5432/db?application_name=svc' },
        },
      }),
    );
    const options = await buildOptions({ ...baseConfig, ...resolved?.config });
    applyConnectionParams(options, resolved?.searchPath, resolved?.connectionParams);
    const connection = options.connection as Record<string, string>;
    expect(connection['application_name']).toBe('svc');
    expect(connection['search_path']).toBe('events');
  });
});
