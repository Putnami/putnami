import { afterAll, beforeAll, describe, expect, it, setSystemTime } from 'bun:test';
import { application } from '@putnami/application';
import { resetDefaultLogger, setRootLogger } from '@putnami/runtime';
import { MemoryLogger } from '@putnami/runtime/testing';
import { closeAllDatabases, database } from '../src/factory';
import { setDatabaseBindingOverride } from '../src/postgres/binding';
import { setPrimaryDatasource } from '../src/primary-datasource';
import { scheduleLockKey } from '../src/schedule-lock';
import { sql } from '../src/sql.plugin';
import { ensurePostgresContainer, isDockerAvailable, POSTGRES_SETUP_TIMEOUT_MS } from './utils/postgres-helper';

/**
 * Two replicas of one application, sharing a PostgreSQL database, run each
 * occurrence of a scheduled job once: the replica that takes the job's
 * advisory lock runs it, the other skips it. It carries no specTest: it skips
 * without a database, and a skipped attestation would block the enforce gate.
 */
const BINDING = JSON.stringify({
  protocolVersion: 1,
  databases: {
    scheduling: {
      engine: 'postgres',
      schema: 'public',
      connection: { host: '127.0.0.1', port: 6432, database: 'test', user: 'test', password: 'test', ssl: false },
    },
  },
});

async function reachable(): Promise<boolean> {
  const previous = setDatabaseBindingOverride(BINDING);
  try {
    await (await database('scheduling'))`SELECT 1`;
    return true;
  } catch {
    return false;
  } finally {
    await closeAllDatabases();
    setDatabaseBindingOverride(previous);
  }
}

const dockerAvailable = await isDockerAvailable();
const available = dockerAvailable || (await reachable());

function delay(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

describe.skipIf(!available)('scheduled job across two replicas (live)', () => {
  let previousOverride: string | undefined;

  beforeAll(async () => {
    if (dockerAvailable) await ensurePostgresContainer('sql-test');
    // ensurePostgresContainer probes through the `sql-test` datasource, which
    // conf/.env.test.yaml tunes with maxLifetime 5, and leaves its pool open, as
    // may an earlier suite in this process. `scheduling` reaches the same
    // database with the default tuning, and a shared physical pool takes one
    // tuning: end those pools so the binding below opens its own.
    await closeAllDatabases();
    setPrimaryDatasource(undefined);
    previousOverride = setDatabaseBindingOverride(BINDING);
    setRootLogger(new MemoryLogger());
  }, POSTGRES_SETUP_TIMEOUT_MS);

  afterAll(async () => {
    setSystemTime();
    await closeAllDatabases();
    setDatabaseBindingOverride(previousOverride);
    setPrimaryDatasource(undefined);
    resetDefaultLogger();
  });

  it('runs each occurrence once, on the replica that takes the advisory lock', async () => {
    const runs: string[] = [];
    const job = `live-${process.pid}`;
    setSystemTime(new Date('2026-12-01T10:00:59.950Z'));
    const replicas = ['a', 'b'].map((replica) =>
      application()
        .use(sql({ datasource: 'scheduling', preloadedModule: {} }))
        .schedule(
          '* * * * *',
          async (run) => {
            runs.push(`${replica} ${run.occurrence.toISOString()}`);
          },
          { name: job },
        ),
    );
    const db = await database('scheduling');
    const key = scheduleLockKey('scheduling', job);
    // Whether another session holds the job's lock: this one cannot take it.
    const held = async () => {
      const session = await db.reserve();
      try {
        const rows = await session`SELECT pg_try_advisory_lock(hashtext(${key})::bigint) AS locked`;
        if (rows[0]?.['locked'] !== true) return true;
        await session`SELECT pg_advisory_unlock(hashtext(${key})::bigint)`;
        return false;
      } finally {
        session.release();
      }
    };
    try {
      await Promise.all(replicas.map((app) => app.start()));
      setSystemTime(new Date('2026-12-01T10:01:00.000Z'));
      await delay(500);
      expect(runs).toHaveLength(1);
      expect(runs[0]).toMatch(/^[ab] 2026-12-01T10:01:00.000Z$/);
      // The winner holds the lease past its run, for the skew tolerance.
      expect(await held()).toBe(true);
    } finally {
      await Promise.all(replicas.map((app) => app.stop()));
    }
    // Stopping releases the lease and returns its connection.
    expect(await held()).toBe(false);
  }, 15_000);
});
