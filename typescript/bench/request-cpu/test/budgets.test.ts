/**
 * The gate of the allocation budgets: it runs the bench's budget check
 * (`request-cpu.ts --check-budgets`) and fails, with each shape's measured
 * bytes and its budget, when one allocates over its budget. It proves the
 * requirement `typescript/request-allocation-budgets#shapes-stay-within-budget`.
 *
 * Its database is provisioned as a database of its own, and dropped after,
 * from the first of: the test binding `DATABASE_TEST_BINDINGS`, the server
 * `PUTNAMI_TEST_PG_URL` names (the CI's), the server `DATABASE_URL` names.
 * With none, the bench starts a throwaway cluster from local PostgreSQL
 * binaries. The bench declares no `infra/requirements.json`: a TypeScript
 * build writes that file from what an application's plugins declare, and the
 * bench serves its subject from a script, not as an application.
 *
 * The budgets were measured with the server pinned to one CPU apart from its
 * load: a host that allows this process fewer than two CPUs, or has no
 * `taskset`, measures other bytes, so the check does not run there and says
 * why on stderr.
 */

import { describe, expect } from 'bun:test';
import { provision } from '@putnami/database';
import { specTest } from '@putnami/runtime/spectest';
import { spawn } from 'bun';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { allocModeOf, type Budgets, hostPinning } from '../request-cpu';

const BENCH = join(import.meta.dir, '..', 'request-cpu.ts');
const committed = JSON.parse(
  readFileSync(join(import.meta.dir, '..', 'request-cpu.budgets.baseline.json'), 'utf8'),
) as Budgets;
/** Under the 10-minute deadline `putnami test` gives a task. */
const TIMEOUT_MS = 9 * 60_000;

const pinning = hostPinning();
const allocMode = allocModeOf(pinning.canPin, pinning.allowed.length);
const why =
  allocMode !== committed.allocMode
    ? `the budgets were measured ${committed.allocMode}, and this host runs ${allocMode}` +
      (pinning.why ? `: ${pinning.why}` : '')
    : undefined;
if (why) process.stderr.write(`allocation budgets not checked: ${why}\n`);

type Binding = Awaited<ReturnType<typeof provision>>['binding'];
type DatabaseConnectionSpec = NonNullable<NonNullable<NonNullable<Binding['databases']>[string]>['connection']>;

/** The URL of a provisioned connection: its DSN, or one built from its parts. */
function connectionUrl(connection: DatabaseConnectionSpec): string {
  if (connection.dsn?.trim()) return connection.dsn;
  const url = new URL('postgres://localhost');
  url.hostname = connection.host ?? '127.0.0.1';
  if (connection.port) url.port = String(connection.port);
  if (connection.user) url.username = encodeURIComponent(connection.user);
  if (connection.password) url.password = encodeURIComponent(connection.password);
  url.pathname = `/${connection.database ?? ''}`;
  for (const [key, value] of Object.entries(connection.params ?? {})) url.searchParams.set(key, value);
  if (connection.ssl === false && !url.searchParams.has('sslmode')) url.searchParams.set('sslmode', 'disable');
  return url.toString();
}

/** A test binding for the server `dsn` names: a database of its own, no migration. */
function serverBinding(dsn: string): NonNullable<Parameters<typeof provision>[0]>['binding'] {
  return {
    protocolVersion: 1,
    mode: 'require',
    isolation: 'database',
    applyMigrations: false,
    databases: { default: { engine: 'postgres', schema: 'public', connection: { dsn } } },
  };
}

/**
 * The injected test binding, asking for a database of its own. A shared test
 * server binds with schema isolation; the subject migrates its own database at
 * boot, so the check overrides it, as the binding allows a caller to: one
 * CREATE and one DROP DATABASE per run.
 */
function injectedBinding(raw: string): NonNullable<Parameters<typeof provision>[0]>['binding'] {
  const binding = JSON.parse(raw) as NonNullable<Parameters<typeof provision>[0]>['binding'];
  return { ...binding, isolation: 'database', applyMigrations: false } as typeof binding;
}

/** The provisioned database's URL and cleanup, or undefined when nothing names a server. */
async function provisioned(): Promise<{ url: string; cleanup: () => Promise<void> } | undefined> {
  const injected = process.env['DATABASE_TEST_BINDINGS']?.trim();
  // The CI's server first: a developer's DATABASE_URL may name a database they keep.
  const server = process.env['PUTNAMI_TEST_PG_URL']?.trim() || process.env['DATABASE_URL']?.trim();
  if (!injected && !server) return undefined;
  const { binding, cleanup } = await provision({
    sources: [],
    datasources: ['default'],
    binding: injected ? injectedBinding(injected) : serverBinding(server as string),
  });
  const entry = binding.databases?.['default'];
  // Both bindings isolate a database: the subject migrates its own schemas in it.
  if (!entry?.connection) {
    await cleanup();
    throw new Error('the test binding has no default datasource');
  }
  return { url: connectionUrl(entry.connection), cleanup };
}

describe.skipIf(why !== undefined)('the allocation budgets', () => {
  specTest(
    'holds every request shape of bare and matched within its budget of bytes allocated per request',
    {
      feature: 'typescript/request-allocation-budgets',
      requirement: 'shapes-stay-within-budget',
      check: 'every-shape-of-bare-and-matched-allocates-within-its-budget',
    },
    async () => {
      const database = await provisioned();
      try {
        const bench = spawn(
          [
            process.execPath,
            '--no-orphans',
            BENCH,
            '--check-budgets',
            ...(database ? ['--database-url', database.url] : []),
          ],
          { stdout: 'pipe', stderr: 'pipe' },
        );
        // Stopped before the test's own timeout, so its servers and load stop with it.
        const deadline = setTimeout(() => bench.kill('SIGTERM'), TIMEOUT_MS - 30_000);
        const [out, err] = await Promise.all([new Response(bench.stdout).text(), new Response(bench.stderr).text()]);
        await bench.exited;
        clearTimeout(deadline);
        const remeasured = err.split('\n').filter((line) => line.includes('measuring the window again'));
        process.stderr.write(`${out}${remeasured.join('\n')}\n`);
        const failures = err.split('\n').filter((line) => /over its budget|cannot check the budgets/.test(line));
        expect(failures).toEqual([]);
        expect(bench.exitCode, err.slice(-4000)).toBe(0);
      } finally {
        await database?.cleanup().catch((error) => process.stderr.write(`cleanup failed: ${String(error)}\n`));
      }
    },
    TIMEOUT_MS,
  );
});
