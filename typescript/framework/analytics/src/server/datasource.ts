import { useRawConfigSection } from '@putnami/runtime';

/**
 * Resolves the datasource the analytics tables live in, without opening a
 * connection (`database(name)` connects eagerly, so it can never be used as a
 * presence check).
 *
 * A configured name is honoured when it is declared in the `database` config
 * section, in a merged `database.databases` binding, or in the
 * `DATABASE_BINDINGS` environment binding. Otherwise the resolution falls back
 * to the primary datasource `sql({ datasource })` declares, then to `default`.
 *
 * The primary comes before `default` because the configured name can be the
 * schema default (`analytics`) rather than a choice: a published config that
 * carries that default overrides the `datasource` option given in code, and a
 * workload that declares only its own datasource has no binding named
 * `default` to fall back to.
 *
 * @param configured - The `analytics.datasource` value.
 * @param primary - The name of the primary datasource `sql()` declares, if any.
 * @returns The datasource name to use.
 */
export function resolveAnalyticsDatasource(configured: string, primary?: string): string {
  if (configured === 'default') {
    return 'default';
  }
  return isDeclared(configured) ? configured : primary || 'default';
}

/** Whether a config section or a binding declares the datasource `name`. */
function isDeclared(name: string): boolean {
  const section = useRawConfigSection('database');
  const inConfig = typeof section?.[name] === 'object' && section?.[name] !== null;
  const merged = section?.['databases'] as Record<string, unknown> | undefined;
  const inMergedBinding = typeof merged?.[name] === 'object' && merged?.[name] !== null;
  let inEnvBinding = false;
  const raw = process.env['DATABASE_BINDINGS']?.trim();
  if (raw) {
    try {
      const parsed = JSON.parse(raw) as { databases?: Record<string, unknown> } | null;
      inEnvBinding = typeof parsed?.databases?.[name] === 'object' && parsed?.databases?.[name] !== null;
    } catch {
      inEnvBinding = false;
    }
  }
  return inConfig || inMergedBinding || inEnvBinding;
}
