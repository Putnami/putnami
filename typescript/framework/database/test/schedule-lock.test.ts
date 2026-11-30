import { afterAll, describe, expect } from 'bun:test';
import { application, type Module, ScheduleLock } from '@putnami/application';
import { specTest } from '@putnami/runtime/spectest';
import { setPrimaryDatasource } from '../src/primary-datasource';
import { PostgresScheduleLock, scheduleLockKey } from '../src/schedule-lock';
import type { SqlClient } from '../src/sql-client';
import { sql } from '../src/sql.plugin';

const FEATURE = 'typescript/relational-persistence';
const REQUIREMENT = 'schedule-lock';
const TRY_LOCK = 'SELECT pg_try_advisory_lock(hashtext($)::bigint) AS locked';
const UNLOCK = 'SELECT pg_advisory_unlock(hashtext($)::bigint)';

interface Statement {
  text: string;
  values: unknown[];
}

/** A pool whose reserved connections record their statements; `taken` lists the keys another session holds. */
function fakePool(taken: string[] = []) {
  const statements: Statement[] = [];
  /** Connections, by reservation order, that fail every statement from now on. */
  const broken = new Set<number>();
  let reserved = 0;
  let released = 0;
  const client = {
    reserve: async () => {
      reserved++;
      const id = reserved;
      const connection = (strings: TemplateStringsArray, ...values: unknown[]) => {
        statements.push({ text: strings.join('$'), values });
        if (broken.has(id)) return Promise.reject(new Error('terminating connection due to administrator command'));
        const locked = !taken.includes(String(values[0]));
        return Promise.resolve(strings.join('').includes('pg_try_advisory_lock') ? [{ locked }] : []);
      };
      return Object.assign(connection, {
        release: () => {
          released++;
        },
      });
    },
  } as unknown as SqlClient;
  return { client, statements, broken, counts: () => ({ reserved, released }) };
}

function lockOn(pool: ReturnType<typeof fakePool>): PostgresScheduleLock {
  return new PostgresScheduleLock({ datasource: 'orders', client: async () => pool.client });
}

/** Let the release a lease starts reach the pool. */
async function settle(): Promise<void> {
  for (let index = 0; index < 5; index++) await Promise.resolve();
}

/** The providers a warmup registers on a stand-in owner. */
async function warmupProviders(existing: unknown[] = []): Promise<Map<unknown, () => unknown>> {
  const provided = new Map<unknown, () => unknown>();
  const registrations = existing.map((token) => ({ provider: { token } }));
  const root = {
    getMigrationRegistry: () => ({ registerRunner: () => undefined }),
    getRegistrations: () => registrations,
  };
  const owner = {
    getRoot: () => root,
    getRegistrations: () => [],
    provide: (token: unknown, factory: () => unknown) => {
      provided.set(token, factory);
    },
  } as unknown as Module;
  await sql({ preloadedModule: {} }).warmup?.(owner);
  return provided;
}

afterAll(() => {
  setPrimaryDatasource(undefined);
});

describe('PostgresScheduleLock', () => {
  specTest(
    'a lease holds a session advisory lock on the job key',
    { feature: FEATURE, requirement: REQUIREMENT, check: 'a-lease-holds-a-session-advisory-lock-on-the-job-key' },
    async () => {
      const pool = fakePool();
      const lease = await lockOn(pool).tryAcquire('purge');
      expect(lease).toBeDefined();
      expect(pool.statements).toEqual([{ text: TRY_LOCK, values: ['putnami.schedule:orders:purge'] }]);
      expect(scheduleLockKey('orders', 'purge')).toBe('putnami.schedule:orders:purge');
      // The connection stays reserved while the lease holds the lock.
      expect(pool.counts()).toEqual({ reserved: 1, released: 0 });
    },
  );

  specTest(
    'a held lock yields no lease and returns the connection',
    { feature: FEATURE, requirement: REQUIREMENT, check: 'a-held-lock-yields-no-lease-and-returns-the-connection' },
    async () => {
      const pool = fakePool(['putnami.schedule:orders:purge']);
      const lock = lockOn(pool);
      expect(await lock.tryAcquire('purge')).toBeUndefined();
      await settle();
      expect(pool.counts()).toEqual({ reserved: 1, released: 1 });
      // A key this lock already holds yields no lease, without a statement:
      // advisory locks are reentrant on one session.
      const free = fakePool();
      const own = lockOn(free);
      expect(await own.tryAcquire('report')).toBeDefined();
      expect(await own.tryAcquire('report')).toBeUndefined();
      expect(free.statements).toHaveLength(1);
    },
  );

  specTest(
    'releasing a lease unlocks and returns the connection',
    { feature: FEATURE, requirement: REQUIREMENT, check: 'releasing-a-lease-unlocks-and-returns-the-connection' },
    async () => {
      const pool = fakePool();
      const lease = await lockOn(pool).tryAcquire('purge');
      await lease?.release();
      await lease?.release();
      await settle();
      expect(pool.statements.map((statement) => statement.text)).toEqual([TRY_LOCK, UNLOCK]);
      expect(pool.statements[1]?.values).toEqual(['putnami.schedule:orders:purge']);
      expect(pool.counts()).toEqual({ reserved: 1, released: 1 });
    },
  );

  specTest(
    'leases share one connection',
    { feature: FEATURE, requirement: REQUIREMENT, check: 'leases-share-one-connection' },
    async () => {
      const pool = fakePool();
      const lock = lockOn(pool);
      const leases = await Promise.all(['a', 'b', 'c'].map((job) => lock.tryAcquire(job)));
      expect(leases.every((lease) => lease !== undefined)).toBe(true);
      expect(pool.counts()).toEqual({ reserved: 1, released: 0 });
      await leases[0]?.release();
      await leases[1]?.release();
      await settle();
      expect(pool.counts()).toEqual({ reserved: 1, released: 0 });
      await leases[2]?.release();
      await settle();
      expect(pool.counts()).toEqual({ reserved: 1, released: 1 });
    },
  );

  specTest(
    'a failed connection is retired and later leases reserve another',
    { feature: FEATURE, requirement: REQUIREMENT, check: 'leases-share-one-connection' },
    async () => {
      const pool = fakePool();
      const lock = lockOn(pool);
      const held = await lock.tryAcquire('long');
      expect(held).toBeDefined();
      // The shared connection drops while the long run still holds its lease.
      pool.broken.add(1);
      await expect(lock.tryAcquire('first')).rejects.toThrow('terminating connection');
      expect(await lock.tryAcquire('second')).toBeDefined();
      expect(pool.counts().reserved).toBe(2);
      // The lost connection's last lease returns it to the pool.
      await expect(held?.release() ?? Promise.resolve()).rejects.toThrow('terminating connection');
      await settle();
      expect(pool.counts().released).toBe(1);
    },
  );

  specTest(
    'sql() provides the schedule lock',
    { feature: FEATURE, requirement: REQUIREMENT, check: 'sql-provides-the-schedule-lock' },
    async () => {
      const provided = await warmupProviders();
      expect(provided.get(ScheduleLock)?.()).toBeInstanceOf(PostgresScheduleLock);
    },
  );

  specTest(
    'sql() keeps a provided schedule lock',
    { feature: FEATURE, requirement: REQUIREMENT, check: 'sql-keeps-a-provided-schedule-lock' },
    async () => {
      expect((await warmupProviders([ScheduleLock])).has(ScheduleLock)).toBe(false);
      // A real application that provides its own lock composes with sql().
      const own: ScheduleLock = { tryAcquire: async () => undefined };
      const app = application()
        .provide(ScheduleLock, () => own)
        .use(sql({ preloadedModule: {} }));
      await app.prepare();
      expect(app.context.get(ScheduleLock)).toBe(own);
      await app.context.close();
    },
  );
});
