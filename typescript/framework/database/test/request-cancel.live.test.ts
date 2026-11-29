import { afterAll, beforeAll, describe, expect, it } from 'bun:test';
import { connect } from 'node:net';
import { type Application, application, http } from '@putnami/application';
import { abortableQuery, QueryAbortError } from '../src/abort';
import { createDatasourceClient } from '../src/postgres/datasource-client';
import { createDriverPool } from '../src/postgres/driver-pool';
import type { SqlClient } from '../src/sql-client';
import { isDockerAvailable } from './utils/postgres-helper';

/**
 * A client that leaves an HTTP request cancels the statement the request
 * runs, at the PostgreSQL protocol level, whether it leaves while the request
 * is on the shared client sweep of `@putnami/application` (the sweep reads
 * `req.signal.aborted`, and no listener was added to `req.signal`) or once
 * the request left the sweep for one `abort` listener on `req.signal`. Each
 * case counts the `abort` listeners `req.signal` gained by the time the
 * statement settled, which tells the path that cancelled it: 0 for the
 * sweep, 1 for the listener. It carries no specTest: it skips without a
 * database, and a skipped attestation would block the enforce gate.
 */
const dockerAvailable = await isDockerAvailable();
const CONNECTION = { hostname: '127.0.0.1', port: 6432, database: 'test', username: 'test', password: 'test' };
const tag = `request_cancel_${Date.now()}_${process.pid}`;

let sql: SqlClient;
let app: Application;
let port = 0;
/** What a statement the route ran settled to, and the `abort` listeners its `req.signal` had gained by then. */
interface Outcome {
  settled: string;
  signalListeners: number;
}

/** What each statement the route ran settled to, by the request's `run` parameter. */
const outcomes = new Map<string, Promise<Outcome>>();
/** Called by the route once it started the statement of a run, as the test asked with {@link started}. */
const onStarted = new Map<string, () => void>();

/** Resolves once the route started the statement of `run`, before the client left. */
function started(run: string): Promise<void> {
  return new Promise((done) => onStarted.set(run, done));
}

/** Counts the `abort` listeners added to `req.signal` from now on. */
function countAbortListeners(req: Request): { added: number } {
  const count = { added: 0 };
  const signal = req.signal;
  const add = signal.addEventListener.bind(signal);
  signal.addEventListener = ((type: string, ...rest: unknown[]) => {
    if (type === 'abort') count.added++;
    return (add as (...args: unknown[]) => void)(type, ...rest);
  }) as typeof signal.addEventListener;
  return count;
}

/** Backends running the route's statement for `run`. */
async function running(run: string): Promise<number> {
  const [row] = await sql`
    SELECT count(*)::int AS n FROM pg_stat_activity
    WHERE datname = current_database() AND state = 'active' AND query LIKE ${`%${tag}:${run}%`}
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

/** Waits for the route to have settled its statement for `run`, and gives what it settled to. */
async function outcome(run: string): Promise<Outcome> {
  await waitFor(async () => outcomes.has(run));
  return outcomes.get(run) as Promise<Outcome>;
}

describe.skipIf(!dockerAvailable)('a statement of an HTTP request whose client leaves (live)', () => {
  beforeAll(async () => {
    sql = createDatasourceClient(createDriverPool({ ...CONNECTION, max: 4 }), {
      datasource: 'request-cancel-live',
      searchPath: undefined,
      onEnd: async () => {},
    });
    await sql`SELECT 1`;
    const plugin = http({ port: 0, requestTimeoutMs: 30_000 });
    plugin.get('/sleep', async (ctx) => {
      const run = new URL(ctx.req.url).searchParams.get('run') ?? '';
      const listeners = countAbortListeners(ctx.req);
      const statement = abortableQuery(sql.unsafe(`SELECT pg_sleep(20), '${tag}:${run}' AS tag`));
      const settled = statement
        .then(
          () => 'answered',
          (error: unknown) => (error instanceof QueryAbortError ? 'aborted' : `failed: ${String(error)}`),
        )
        .then((result) => ({ settled: result, signalListeners: listeners.added }));
      outcomes.set(run, settled);
      onStarted.get(run)?.();
      await settled;
      return { done: true };
    });
    app = application().use(plugin);
    await app.start();
    port = Number(plugin.getServer()?.port);
  }, 30_000);

  afterAll(async () => {
    await app?.stop();
    await sql?.end();
  });

  it('cancels a statement whose client leaves after it ran a while, through the listener on req.signal', async () => {
    const controller = new AbortController();
    const pending = fetch(`http://127.0.0.1:${port}/sleep?run=long`, { signal: controller.signal }).catch(
      () => undefined,
    );
    await waitFor(async () => (await running('long')) === 1);
    // Several sweep intervals: the request listens to its client's signal now.
    await Bun.sleep(50);
    const leftAt = performance.now();
    controller.abort();
    await pending;
    // One listener on req.signal: the sweep had handed the request to it.
    expect(await outcome('long')).toEqual({ settled: 'aborted', signalListeners: 1 });
    expect(performance.now() - leftAt).toBeLessThan(1000);
    await waitFor(async () => (await running('long')) === 0);
  });

  it('cancels a statement whose client leaves at once, through the client sweep', async () => {
    const sent = started('short');
    const socket = connect(port, '127.0.0.1', () => {
      socket.write('GET /sleep?run=short HTTP/1.1\r\nHost: localhost\r\n\r\n');
    });
    socket.on('error', () => {});
    // The client leaves only once the route started its statement, so the
    // check before sending let it through, and well within the sweep's first
    // interval of the request.
    await sent;
    socket.destroy();
    // No listener on req.signal: the sweep, reading req.signal.aborted, stopped the statement.
    expect(await outcome('short')).toEqual({ settled: 'aborted', signalListeners: 0 });
    await waitFor(async () => (await running('short')) === 0);
  });
});
