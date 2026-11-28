import type { InferConfig } from '@putnami/runtime';
import { type EffectiveConfig, effectiveConfig } from './datasource-config';
import type { PostgresConfig } from './postgres/config';
import type { SqlClient } from './sql-client';

/**
 * The datasources `database(name)` opened (see factory.ts), and the lookup a
 * read uses to take an open datasource's client in its own turn.
 */

/**
 * One opened datasource: its logical, datasource-bound client (what
 * `database(name)` hands out) plus the release of its handle on the shared
 * physical pool.
 */
export interface LogicalEntry {
  client: SqlClient;
  connectionName?: string;
  /** The client as a settled promise, made once: what database() answers for an open datasource. */
  ready?: Promise<SqlClient>;
}

/** The registry key of an effective configuration, which effectiveConfig returns unchanged while nothing it reads moves. */
const keyOf = new WeakMap<object, string>();

/**
 * The logical registry: datasource key → opened client. Datasources are
 * logical; physical pools are per database. Two datasources whose effective
 * connections are byte-identical (several owned schemas of one database) get
 * two distinct logical clients over ONE physical pool (see
 * postgres/physical-pool.ts and doc/adr/0003); what differs between them —
 * `search_path` — is set per operation by the client, never as a startup
 * parameter of the shared pool.
 */
export const registry = new Map<string, LogicalEntry>();
/** In-flight first opens of one datasource, so concurrent callers share one open. */
export const loading = new Map<string, Promise<SqlClient>>();

export function buildKey(config: InferConfig<typeof PostgresConfig>, connectionName?: string): string {
  const prefix = connectionName ? `[${connectionName}]` : '';
  return `${prefix}postgres://${config.user ?? ''}@${config.host}:${config.port}/${config.database}`;
}

/** The registry key of `effective`, built once per effective configuration. */
export function registryKey(effective: EffectiveConfig): string {
  let key = keyOf.get(effective);
  if (key === undefined) {
    key = buildKey(effective.conf, effective.connectionName);
    keyOf.set(effective, key);
  }
  return key;
}

/**
 * The client `database(name)` answers when the datasource is open, read in
 * this turn; `undefined` when it is not open yet, or its configuration does
 * not resolve: `database(name)` then opens it, or rejects.
 */
export function openClient(name: string | undefined): SqlClient | undefined {
  let effective: EffectiveConfig;
  try {
    effective = effectiveConfig(name);
  } catch {
    return undefined;
  }
  return registry.get(registryKey(effective))?.client;
}
