import { afterAll, beforeAll, describe, expect, it } from 'bun:test';
import { connect, createServer, type Server, type Socket } from 'node:net';
import { SQL } from 'bun';
import { createDatasourceClient } from '../src/postgres/datasource-client';
import { createDriverPool } from '../src/postgres/driver-pool';
import type { SqlClient } from '../src/sql-client';
import { isDockerAvailable } from './utils/postgres-helper';

/**
 * A cancelled statement whose every CancelRequest is lost still stops: the
 * pool reaches it through `pg_cancel_backend` from another connection.
 *
 * On a loaded machine, the first cancel and its first re-send can both reach
 * the backend before it runs the statement, where PostgreSQL drops them, and
 * the re-send makes `Bun.SQL` give the query up: no later call of its handle
 * sends anything. The test makes that loss certain: the pool connects through
 * a proxy that drops every CancelRequest and holds its connection open, as a
 * slow one is, so the re-send finds it open. The test watches the server on a
 * connection of its own. It carries no specTest: it skips without a
 * database, and a skipped attestation would block the enforce gate.
 */
const dockerAvailable = await isDockerAvailable();
const CONNECTION = { hostname: '127.0.0.1', port: 6432, database: 'test', username: 'test', password: 'test' };
const tag = `dropped_cancel_${Date.now()}_${process.pid}`;
/** The code of a CancelRequest, in the first packet of its connection. */
const CANCEL_REQUEST_CODE = 80_877_102;

let proxy: Server;
let dropped = 0;
let sql: SqlClient;
let watcher: SQL;

/** Forwards each connection to the server, except a CancelRequest: it is dropped, its connection held 300 ms. */
function startProxy(): Promise<number> {
  proxy = createServer((client: Socket) => {
    client.on('error', () => {});
    let upstream: Socket | undefined;
    client.once('data', (first: Buffer) => {
      if (first.length >= 8 && first.readInt32BE(4) === CANCEL_REQUEST_CODE) {
        dropped++;
        setTimeout(() => client.destroy(), 300);
        return;
      }
      upstream = connect(CONNECTION.port, CONNECTION.hostname, () => upstream?.write(first));
      upstream.on('data', (chunk) => client.write(chunk));
      upstream.on('error', () => client.destroy());
      upstream.on('close', () => client.destroy());
      client.on('data', (chunk) => upstream?.write(chunk));
      client.on('close', () => upstream?.destroy());
    });
  });
  return new Promise((listening) =>
    proxy.listen(0, '127.0.0.1', () => listening((proxy.address() as { port: number }).port)),
  );
}

/** Backends running the test's statement, as the test's own connection reads them. */
async function running(): Promise<number> {
  const [row] = await watcher`
    SELECT count(*)::int AS n FROM pg_stat_activity
    WHERE datname = current_database() AND state = 'active' AND query LIKE ${`%${tag}%`}
      AND query NOT LIKE '%pg_stat_activity%'
  `;
  return row?.['n'] as number;
}

async function waitFor(check: () => Promise<boolean>, attempts = 100): Promise<void> {
  for (let attempt = 0; attempt < attempts; attempt++) {
    if (await check()) return;
    await Bun.sleep(20);
  }
  throw new Error('timed out');
}

describe.skipIf(!dockerAvailable)('a cancelled statement whose CancelRequests are lost (live)', () => {
  beforeAll(async () => {
    watcher = new SQL({ ...CONNECTION, max: 1 });
    await watcher`SELECT 1`;
    const port = await startProxy();
    sql = createDatasourceClient(createDriverPool({ ...CONNECTION, port, max: 2 }), {
      datasource: 'dropped-cancel-live',
      searchPath: undefined,
      onEnd: async () => {},
    });
    await sql`SELECT 1`;
  }, 30_000);

  afterAll(async () => {
    await sql?.end();
    await watcher?.end();
    proxy?.close();
  });

  it('stops once the driver gave the query up, from another connection of the pool', async () => {
    const statement = sql.unsafe(`SELECT pg_sleep(20), '${tag}' AS tag`);
    const settled = statement.then(
      () => 'answered',
      () => 'failed',
    );
    await waitFor(async () => (await running()) === 1);
    const cancelledAt = performance.now();
    statement.cancel();
    expect(await settled).toBe('failed');
    await waitFor(async () => (await running()) === 0);
    expect(performance.now() - cancelledAt).toBeLessThan(2000);
    // No CancelRequest reached the server: the cancel went through another connection.
    expect(dropped).toBeGreaterThanOrEqual(1);
    // The pool serves the next statement.
    const [next] = await sql`SELECT 1 AS one`;
    expect(next?.['one']).toBe(1);
  });
});
