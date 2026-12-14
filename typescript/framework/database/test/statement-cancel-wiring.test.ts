import { describe, expect, it } from 'bun:test';
import type { SQL } from 'bun';
import { AbortableStatement } from '../src/abort';
import { createDatasourceClient } from '../src/postgres/datasource-client';
import { createDriverPool, leaseMember, type MemberSharer, memberSharerNow } from '../src/postgres/driver-pool';
import { CapturedQuery, type DriverSql, poolClient, reservedClient } from '../src/postgres/sql-query';
import type { CancelGate } from '../src/postgres/statement-cancel';

/**
 * Where the package hands a cancel to `cancelStatement` and a member back
 * with discard: proved with driver stand-ins, without a database.
 */

/** The error `Bun.SQL` rejects a query with once it dropped it unanswered. */
function driverCancel(): Error {
  return Object.assign(new Error('Query cancelled'), { code: 'ERR_POSTGRES_QUERY_CANCELLED' });
}

/**
 * A sent driver query that settles when the test says, with a native handle
 * under its own `Symbol(handle)` key, as `Bun.SQL` keeps it.
 */
function driverQuery(outcome?: Error) {
  let settle!: (value: unknown) => void;
  let fail!: (reason: unknown) => void;
  const promise = new Promise<unknown>((resolve, reject) => {
    settle = resolve;
    fail = reject;
  });
  let resent!: () => void;
  const counts = {
    cancels: 0,
    resends: 0,
    resent: new Promise<void>((done) => {
      resent = done;
    }),
  };
  const query = Object.assign(promise, {
    execute: () => query,
    values: () => query,
    raw: () => query,
    simple: () => query,
    cancel: () => {
      counts.cancels++;
    },
    [Symbol('handle')]: {
      cancel: () => {
        counts.resends++;
        resent();
      },
    },
  });
  if (outcome !== undefined) fail(outcome);
  return { query, counts, settle: () => settle([]), fail };
}

/** A connection whose statements are the driver queries `next` makes. */
function connection(next: () => ReturnType<typeof driverQuery>['query'], log: unknown[] = []) {
  const conn = Object.assign(
    (strings: TemplateStringsArray) => {
      log.push(strings.join('?'));
      return Object.assign(Promise.resolve([]), { execute: () => conn });
    },
    {
      unsafe: () => next(),
      release: (discard?: boolean) => log.push(`release:${discard === true}`),
    },
  );
  return conn as unknown as DriverSql & { release(discard?: boolean): void };
}

/** A query as a promise, which `expect(...).rejects` reads. */
function promised(query: PromiseLike<unknown>): Promise<unknown> {
  return new Promise((resolve, reject) => query.then(resolve, reject));
}

function countingGate() {
  const state = { held: 0, sole: true };
  const gate: CancelGate = {
    hold: () => state.held++,
    release: () => state.held--,
    sole: () => state.sole,
  };
  return { state, gate };
}

describe('a cancel reaches the statement until it settles', () => {
  it("re-sends the cancel of a captured query, under its member's gate", async () => {
    const sent = driverQuery();
    const { state, gate } = countingGate();
    const member = { release: () => {}, session: { cancelGate: gate } };
    const conn = connection(() => sent.query);
    const captured = new CapturedQuery((query) => query.runOn(conn, false, member), {
      kind: 'unsafe',
      text: 'SELECT pg_sleep(20)',
      parameters: undefined,
    });
    const answer = captured.then(
      () => 'answered',
      () => 'failed',
    );
    captured.cancel();
    captured.cancel();
    expect(sent.counts.cancels).toBe(1);
    expect(state.held).toBe(1);
    // The first cancel was dropped: the statement still runs, and the cancel goes again.
    await sent.counts.resent;
    expect(sent.counts.resends).toBe(1);
    sent.fail(Object.assign(new Error('canceling statement due to user request'), { errno: '57014' }));
    expect(await answer).toBe('failed');
    expect(state.held).toBe(0);
  });

  it("re-sends the cancel of a Repository statement, under its member's gate", async () => {
    const sent = driverQuery();
    const { state, gate } = countingGate();
    const statement = new (class extends AbortableStatement<unknown> {
      read(result: unknown): unknown {
        return result;
      }
      failed(): void {}
    })();
    const released: boolean[] = [];
    const sharer: MemberSharer = {
      share: () => undefined,
      release: (_member, discard) => released.push(discard === true),
    };
    statement.hold(sharer, { sql: {} as SQL, session: { searchPath: '', closes: 0, cancelGate: gate } }, undefined);
    statement.query = sent.query;
    const answer = statement.answer().then(
      () => 'answered',
      () => 'aborted',
    );
    sent.query.then(statement.onResult, statement.onError);
    statement.onAbort();
    expect(await answer).toBe('aborted');
    expect(sent.counts.cancels).toBe(1);
    expect(state.held).toBe(1);
    await sent.counts.resent;
    sent.fail(driverCancel());
    await sent.query.catch(() => {});
    await Promise.resolve();
    // The driver gave the statement up unanswered: its member retires.
    expect(released).toEqual([true]);
    expect(state.held).toBe(0);
  });
});

describe('a datasource query that waited for its member', () => {
  it('holds the member off other operations while its cancel goes again', async () => {
    let sends = 0;
    const answered = driverQuery();
    const pending = driverQuery();
    const factory = (): SQL =>
      Object.assign(
        connection(() => (sends++ === 0 ? answered : pending).query),
        { close: async () => {}, end: async () => {} },
      ) as unknown as SQL;
    const pool = createDriverPool({ max: 1 }, factory);
    const sql = createDatasourceClient(pool, { datasource: 'gate', searchPath: undefined, onEnd: async () => {} });
    // The first query sets the member's path, and answers.
    const first = sql.unsafe('SELECT 1');
    const settledFirst = promised(first);
    answered.settle();
    await settledFirst;
    // The member is leased alone: the next query waits, then shares it under its path.
    const lease = await leaseMember(pool);
    const waiting = sql.unsafe('SELECT pg_sleep(20)');
    const answer = promised(waiting).catch(() => 'aborted');
    lease?.release();
    await Promise.resolve();
    await Promise.resolve();
    const sharer = memberSharerNow(pool) as MemberSharer;
    waiting.cancel();
    // While its cancel goes again, no other operation joins the member.
    expect(sharer.share('')).toBeUndefined();
    pending.fail(Object.assign(new Error('canceling statement due to user request'), { errno: '57014' }));
    expect(await answer).toBe('aborted');
    await Promise.resolve();
    const joined = sharer.share('');
    expect(joined).toBeDefined();
    sharer.release(joined as NonNullable<typeof joined>);
  });
});

describe('a member whose statement the driver gave up on never serves again', () => {
  it('discards the member a captured query ran on, and only on the driver cancel', async () => {
    const released: boolean[] = [];
    const member = { release: (discard?: boolean) => released.push(discard === true) };
    const run = async (outcome: Error) => {
      const conn = connection(() => driverQuery(outcome).query);
      const captured = new CapturedQuery((query) => query.runOn(conn, false, member), {
        kind: 'unsafe',
        text: 'SELECT 1',
        parameters: undefined,
      });
      await captured.then(
        () => undefined,
        () => undefined,
      );
    };
    await run(driverCancel());
    await run(new Error('connection reset'));
    expect(released).toEqual([true, false]);
  });

  it('retires the member of a datasource query, whether its path was set first or not', async () => {
    const created: { ended: boolean }[] = [];
    const factory = (): SQL => {
      const state = { ended: false };
      created.push(state);
      const member = connection(() => driverQuery(driverCancel()).query);
      return Object.assign(member, {
        close: async () => {
          state.ended = true;
        },
        end: async () => {
          state.ended = true;
        },
      }) as unknown as SQL;
    };
    const sql = createDatasourceClient(createDriverPool({ max: 1 }, factory), {
      datasource: 'wiring',
      searchPath: undefined,
      onEnd: async () => {},
    });
    // A new member: the client sets its path first, then sends the query.
    await expect(promised(sql.unsafe('SELECT 1'))).rejects.toMatchObject({ code: 'ERR_POSTGRES_QUERY_CANCELLED' });
    expect(created.map((member) => member.ended)).toEqual([true]);
    await expect(promised(sql.unsafe('SELECT 1'))).rejects.toMatchObject({ code: 'ERR_POSTGRES_QUERY_CANCELLED' });
    expect(created.map((member) => member.ended)).toEqual([true, true]);
    expect(created).toHaveLength(2);
  });

  it('discards a reserved connection once a statement on it was given up on', async () => {
    const log: unknown[] = [];
    const conn = connection(() => driverQuery(driverCancel()).query, log);
    const pinned = { pool: conn, debug: false, reserve: async () => reservedClient(conn, pinned) };
    const reserved = reservedClient(conn, pinned);
    await expect(promised(reserved.unsafe('SELECT 1'))).rejects.toMatchObject({ code: 'ERR_POSTGRES_QUERY_CANCELLED' });
    reserved.release();
    expect(log).toEqual(['release:true']);

    const kept: unknown[] = [];
    const healthy = connection(() => driverQuery(new Error('syntax')).query, kept);
    const other = reservedClient(healthy, { ...pinned, pool: healthy });
    await expect(promised(other.unsafe('SELEC 1'))).rejects.toThrow('syntax');
    other.release();
    expect(kept).toEqual(['release:false']);
  });

  it('discards the connection a pool client query was given up on', async () => {
    const log: unknown[] = [];
    const conn = connection(() => driverQuery(driverCancel()).query, log);
    const pool = Object.assign(() => undefined, { reserve: async () => conn }) as unknown as DriverSql;
    const client = poolClient(pool);
    await expect(promised(client.unsafe('SELECT 1'))).rejects.toMatchObject({ code: 'ERR_POSTGRES_QUERY_CANCELLED' });
    expect(log).toEqual(['release:true']);
  });
});
