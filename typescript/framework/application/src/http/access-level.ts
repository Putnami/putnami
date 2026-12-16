/**
 * Access record levels — the telemetry/request-logs convention, shared with
 * the Go runtime and committed in
 * protocols/telemetry/fixtures/conventions/request-logs.json.
 *
 * An access table maps a status code, such as `404`, or a class, `1xx` to
 * `5xx`, to a level or to `off`, which writes and counts no record. The first
 * table with an entry for a request decides: a directive's `log-access`, then
 * its route's table, then the service's, then the defaults. In a table, a code
 * entry wins over a class entry. Without `logger.directiveMayAddRecords`, a
 * directive entry more visible than the level the other tables give counts as
 * absent: a collector only hides records.
 */

import { currentAccessSettings, directiveMayAddRecords, type LoggerAccessSettings } from '@putnami/runtime';

/** An access level: a log level, or `off`. */
export type AccessLevel = 'off' | 'debug' | 'info' | 'warn' | 'error';

/** A status code or class to its access level. */
export type AccessTable = ReadonlyMap<string, AccessLevel>;

/** The access levels in visibility order, the least visible first. */
export const ACCESS_LEVELS: readonly AccessLevel[] = ['off', 'debug', 'info', 'warn', 'error'];

/** The defaults: 1xx to 3xx at debug, 4xx at info, 499 at debug, 5xx at error. */
export const DEFAULT_ACCESS_TABLE: AccessTable = new Map<string, AccessLevel>([
  ['1xx', 'debug'],
  ['2xx', 'debug'],
  ['3xx', 'debug'],
  ['4xx', 'info'],
  ['499', 'debug'],
  ['5xx', 'error'],
]);

const KEY = /^[1-5](xx|[0-9]{2})$/;

/** A table key, case and spaces ignored: a code from 100 to 599 or a class 1xx to 5xx, else `undefined`. */
export function accessKey(raw: string): string | undefined {
  const key = raw.trim().toLowerCase();
  return KEY.test(key) ? key : undefined;
}

/** An access level, case and spaces ignored, else `undefined`. */
export function accessLevel(raw: unknown): AccessLevel | undefined {
  if (typeof raw !== 'string') return undefined;
  const level = raw.trim().toLowerCase();
  return (ACCESS_LEVELS as readonly string[]).includes(level) ? (level as AccessLevel) : undefined;
}

/** The rank of `level` in {@link ACCESS_LEVELS}. */
export function accessVisibility(level: AccessLevel): number {
  return ACCESS_LEVELS.indexOf(level);
}

/** A table from configuration, such as `logger.access.levels`: an entry with an unknown key or level counts as absent. */
export function accessTableFromConfig(entries: Readonly<Record<string, unknown>> | undefined): AccessTable {
  const table = new Map<string, AccessLevel>();
  for (const [raw, value] of Object.entries(entries ?? {})) {
    const key = accessKey(raw);
    const level = accessLevel(value);
    if (key && level) table.set(key, level);
  }
  return table;
}

/**
 * Parses a `log-access` directive value: entries separated by semicolons, each
 * a key {@link accessKey} accepts, a colon and an access level, case and spaces
 * around parts ignored. Returns `undefined`, which voids the directive, for an
 * empty value or entry, a bad key or level, or a repeated key.
 */
export function parseLogAccess(raw: string): AccessTable | undefined {
  const table = new Map<string, AccessLevel>();
  for (const entry of raw.split(';')) {
    const colon = entry.indexOf(':');
    if (colon < 0) return undefined;
    const key = accessKey(entry.slice(0, colon));
    const level = accessLevel(entry.slice(colon + 1));
    if (!key || !level || table.has(key)) return undefined;
    table.set(key, level);
  }
  return table;
}

/** The table's level for `status`: its code entry, else its class entry. */
export function accessEntry(table: AccessTable | undefined, status: number): AccessLevel | undefined {
  if (!table || table.size === 0) return undefined;
  return (
    table.get(String(status)) ??
    (status >= 100 && status <= 599 ? table.get(`${Math.floor(status / 100)}xx`) : undefined)
  );
}

/**
 * The access level of a request with `status`: the first of `route`,
 * `service` and the defaults with an entry decides, and the directive's entry
 * wins over it. Without `mayAddRecords`, a directive entry more visible than
 * that level counts as absent.
 */
export function resolveAccessLevel(
  status: number,
  directive: AccessTable | undefined,
  route: AccessTable | undefined,
  service: AccessTable | undefined,
  mayAddRecords: boolean,
): AccessLevel {
  const level =
    accessEntry(route, status) ?? accessEntry(service, status) ?? accessEntry(DEFAULT_ACCESS_TABLE, status) ?? 'debug';
  const steered = accessEntry(directive, status);
  if (steered !== undefined && (mayAddRecords || accessVisibility(steered) <= accessVisibility(level))) return steered;
  return level;
}

// accessDirective returns the log-access table of the directive in force.
let accessDirective: (() => AccessTable | undefined) | undefined;

/** Installs the function that returns the `log-access` table of the directive in force; `undefined` removes it. */
export function setAccessDirective(directive: (() => AccessTable | undefined) | undefined): void {
  accessDirective = directive;
}

/** The service's access tables, compiled from `logger.access` once per change. */
interface CompiledAccess {
  readonly source: LoggerAccessSettings | undefined;
  readonly service: AccessTable;
  readonly routes: ReadonlyMap<string, AccessTable> | undefined;
}

let compiled: CompiledAccess = { source: undefined, service: new Map(), routes: undefined };

function compiledAccess(): CompiledAccess {
  const source = currentAccessSettings();
  if (source !== compiled.source) {
    const routes = new Map<string, AccessTable>();
    for (const [route, table] of Object.entries(source?.routes ?? {})) routes.set(route, accessTableFromConfig(table));
    compiled = { source, service: accessTableFromConfig(source?.levels), routes: routes.size > 0 ? routes : undefined };
  }
  return compiled;
}

/** Whether `logger.access.routes` holds a table, so a request's level depends on its route. */
export function hasAccessRoutes(): boolean {
  return compiledAccess().routes !== undefined;
}

/**
 * The access level of a request answered with `status` under `routePath`, as
 * its access record shows it, from the directive in force, `logger.access`
 * and the defaults.
 */
export function requestAccessLevel(status: number, routePath: string): AccessLevel {
  const access = compiledAccess();
  return resolveAccessLevel(
    status,
    accessDirective?.(),
    access.routes?.get(routePath),
    access.service,
    directiveMayAddRecords(),
  );
}
