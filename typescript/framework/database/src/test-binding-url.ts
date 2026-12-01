import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { loadProjectBundle } from './migrations/bundle-sources';
import {
  DATABASE_PROTOCOL_VERSION,
  type DatabaseTestBinding,
  ENV_DATABASE_URL,
  parseDatabaseUrl,
} from './postgres/binding';

/** A datasource the project declares, and the schema it owns. */
export interface DeclaredDatasource {
  name: string;
  schema: string;
}

const DEFAULT_DATASOURCE: DeclaredDatasource = { name: 'default', schema: 'public' };

/**
 * declaredDatasources returns the postgres datasources the project declares,
 * from what its build or generate step wrote: the committed
 * `infra/requirements.json`, which `putnami test` also reads, else the
 * migration bundle under `.gen/migration-bundle/`. Empty when neither names
 * one.
 */
export function declaredDatasources(projectRoot: string): DeclaredDatasource[] {
  const fromRequirements = requirementsDatasources(projectRoot);
  if (fromRequirements.length > 0) {
    return fromRequirements;
  }
  const bundle = loadProjectBundle(projectRoot);
  const byName = new Map<string, string>();
  for (const source of bundle?.sources ?? []) {
    if (!byName.has(source.datasource) || !byName.get(source.datasource)) {
      byName.set(source.datasource, source.schema ?? '');
    }
  }
  return [...byName]
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([name, schema]) => ({ name, schema: schema || 'public' }));
}

/** The postgres datasources the committed `infra/requirements.json` declares, sorted by name. */
export function requirementsDatasources(projectRoot: string): DeclaredDatasource[] {
  let doc: { databases?: Array<{ name?: unknown; engine?: unknown; schemas?: unknown }> };
  try {
    doc = JSON.parse(readFileSync(join(projectRoot, 'infra', 'requirements.json'), 'utf8'));
  } catch {
    return [];
  }
  const out: DeclaredDatasource[] = [];
  for (const db of Array.isArray(doc.databases) ? doc.databases : []) {
    if (typeof db?.name !== 'string' || !db.name || (db.engine !== undefined && db.engine !== 'postgres')) {
      continue;
    }
    const schemas = Array.isArray(db.schemas)
      ? db.schemas.filter((s): s is string => typeof s === 'string' && !!s)
      : [];
    out.push({ name: db.name, schema: schemas[0] ?? 'public' });
  }
  return out.sort((a, b) => a.name.localeCompare(b.name));
}

/**
 * testBindingFromDatabaseUrl builds the test binding `provision()` uses when
 * no `DATABASE_TEST_BINDINGS` is injected, outside the Putnami CLI, and
 * `DATABASE_URL` names a postgres server: the way `bun test` reaches
 * PostgreSQL without the CLI.
 *
 * Its datasources are those the suite requests (`provision({ datasources })`),
 * else those the project declares (see declaredDatasources), else `default`.
 * Each keeps the schema the project declares for it, `public` otherwise, and
 * gets its own database on the URL's server: database isolation and the
 * project's migrations, as the binding `putnami test` hands a suite. The URL's
 * own database is never written.
 *
 * Returns undefined when `url` is empty. A malformed URL throws, naming
 * DATABASE_URL and never its value, which may carry a password.
 */
export function testBindingFromDatabaseUrl(
  url: string | undefined,
  datasources: readonly string[] = [],
  declared: readonly DeclaredDatasource[] = [],
): DatabaseTestBinding | undefined {
  const dsn = url?.trim();
  if (!dsn) {
    return undefined;
  }
  parseDatabaseUrl(dsn, ENV_DATABASE_URL);
  const chosen =
    datasources.length > 0
      ? datasources.map((name) => declared.find((d) => d.name === name) ?? { name, schema: 'public' })
      : declared.length > 0
        ? declared
        : [DEFAULT_DATASOURCE];
  const databases: NonNullable<DatabaseTestBinding['databases']> = {};
  for (const { name, schema } of chosen) {
    databases[name] = { engine: 'postgres', schema, connection: { dsn } };
  }
  return {
    protocolVersion: DATABASE_PROTOCOL_VERSION,
    mode: 'require',
    isolation: 'database',
    applyMigrations: true,
    databases,
  };
}
