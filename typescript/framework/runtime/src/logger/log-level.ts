import { getLocalSources, loadGlobalConfig } from '../config/config-source';
import {
  type LoggerAccessSettings,
  normalizeLogLevel,
  setAccessSettings,
  setDirectiveMayAddRecords,
  setLogLevel,
  setNamedLogLevels,
} from './logger.config';

/** The members of the `logger` block a running process re-reads. */
export interface LoggerSettings {
  /** `logger.level`, applied through {@link resolveLogLevel}. */
  readonly level: string;
  /** `logger.levels`: a logger name, as its records show it, to its own minimum level. */
  readonly levels: Readonly<Record<string, string>>;
  /** `logger.directiveMayAddRecords`: whether an export directive may add records. */
  readonly directiveMayAddRecords: boolean;
  /** `logger.access`: the access record table. */
  readonly access: LoggerAccessSettings;
}

const isRecord = (value: unknown): value is Record<string, unknown> =>
  value !== null && typeof value === 'object' && !Array.isArray(value);

/** The string members of `value`, or an empty table. */
const stringTable = (value: unknown): Record<string, string> => {
  const table: Record<string, string> = {};
  if (!isRecord(value)) return table;
  for (const [key, member] of Object.entries(value)) if (typeof member === 'string') table[key] = member;
  return table;
};

/** The settings a `logger` config block holds; a missing or malformed member counts as absent. */
export function loggerSettingsOf(block: unknown): LoggerSettings {
  const logger = isRecord(block) ? block : {};
  const access = isRecord(logger['access']) ? logger['access'] : {};
  const routes: Record<string, Record<string, string>> = {};
  if (isRecord(access['routes'])) {
    for (const [route, table] of Object.entries(access['routes']))
      if (isRecord(table)) routes[route] = stringTable(table);
  }
  return {
    level: typeof logger['level'] === 'string' ? logger['level'] : '',
    levels: stringTable(logger['levels']),
    directiveMayAddRecords: logger['directiveMayAddRecords'] === true,
    access: { levels: stringTable(access['levels']), routes },
  };
}

/**
 * Reads the `logger` block from the sources that load without the network:
 * the `conf/` files and `CONFIG_DATA`.
 */
export function readLocalLoggerSettings(): LoggerSettings {
  return loggerSettingsOf(loadGlobalConfig(getLocalSources())?.['logger']);
}

/**
 * Applies every member of `settings` but the level: the named levels, the
 * opt-in and the access table. The level goes through `setLogLevel`, so a
 * level set since start is kept until the configuration changes.
 */
export function applyLoggerSettings(settings: LoggerSettings): void {
  setNamedLogLevels(settings.levels);
  setDirectiveMayAddRecords(settings.directiveMayAddRecords);
  setAccessSettings(settings.access);
}

/**
 * Reads `logger.level` from the sources that load without the network: the
 * `conf/` files and `CONFIG_DATA`. Returns an empty string when the key is
 * absent.
 */
export function readLocalLogLevel(): string {
  return readLocalLoggerSettings().level;
}

/**
 * Applies the level rule to the value of `logger.level`: a non-empty value
 * wins, then `LOG_LEVEL`, then `info`. An unknown value counts as `info`.
 */
export function resolveLogLevel(configured: string): ReturnType<typeof normalizeLogLevel> {
  return normalizeLogLevel(configured || process.env['LOG_LEVEL'] || undefined);
}

/**
 * Reads `logger.level` with `read` once, then every `intervalSeconds`, and
 * applies a value that differs from the previous read with `setLogLevel`
 * through {@link resolveLogLevel}. The first read only records the value, so
 * a level set since start stays until the configuration changes. A failed read
 * keeps the level and the previous value. With an interval of zero or less,
 * nothing is read.
 *
 * Returns a function that stops the watcher. The timer does not keep the
 * process alive.
 */
export function watchLogLevel(intervalSeconds: number, read: () => string = readLocalLogLevel): () => void {
  return watch(intervalSeconds, read, (last, value) => {
    if (last === undefined || value !== last) setLogLevel(resolveLogLevel(value));
  });
}

/**
 * Reads the `logger` block with `read` once, then every `intervalSeconds`.
 * The first read only records the values. On a later read, a changed level
 * applies with `setLogLevel` through {@link resolveLogLevel}, and changed
 * other members apply with {@link applyLoggerSettings}. A failed read keeps
 * every value. With an interval of zero or less, nothing is read.
 *
 * Returns a function that stops the watcher. The timer does not keep the
 * process alive.
 */
export function watchLoggerSettings(
  intervalSeconds: number,
  read: () => LoggerSettings = readLocalLoggerSettings,
): () => void {
  return watch(intervalSeconds, read, (last, value) => {
    if (last === undefined || value.level !== last.level) setLogLevel(resolveLogLevel(value.level));
    const { level: _lastLevel, ...lastRest } = last ?? { level: '' };
    const { level: _level, ...rest } = value;
    if (last === undefined || JSON.stringify(rest) !== JSON.stringify(lastRest)) applyLoggerSettings(value);
  });
}

/** The re-read loop of the watchers: `apply` gets the previous value, `undefined` when unread, and the new one. */
function watch<T>(intervalSeconds: number, read: () => T, apply: (last: T | undefined, value: T) => void): () => void {
  if (!(intervalSeconds > 0)) {
    return () => {};
  }
  let last: T | undefined;
  try {
    last = read();
  } catch {
    last = undefined;
  }
  const timer = setInterval(() => {
    let value: T;
    try {
      value = read();
    } catch {
      return;
    }
    apply(last, value);
    last = value;
  }, intervalSeconds * 1000);
  timer.unref?.();
  return () => clearInterval(timer);
}
