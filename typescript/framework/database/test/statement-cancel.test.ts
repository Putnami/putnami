import { describe, expect, it } from 'bun:test';
import { createServer, type Socket } from 'node:net';
import { SQL } from 'bun';
import {
  type CancelGate,
  CANCEL_RESEND_FIRST_MS,
  CANCEL_RESEND_MAX_MS,
  CANCEL_RESENDS,
  cancelStatement,
  isDriverCancel,
  resendOf,
} from '../src/postgres/statement-cancel';

/** A scheduler the test runs by hand: each call queues its callback and delay. */
function manualScheduler() {
  const queued: { fn: () => void; ms: number }[] = [];
  return {
    schedule: (fn: () => void, ms: number) => {
      queued.push({ fn, ms });
    },
    delays: () => queued.map((entry) => entry.ms),
    /** Runs the oldest queued callback; false when none is queued. */
    step: (): boolean => {
      const next = queued.shift();
      next?.fn();
      return next !== undefined;
    },
  };
}

/** A sent driver query that settles when the test says, and counts its cancels. */
function pendingQuery() {
  let settle!: () => void;
  const settled = new Promise<void>((resolve) => {
    settle = resolve;
  });
  const query = {
    cancels: 0,
    cancel() {
      query.cancels++;
    },
    // biome-ignore lint/suspicious/noThenProperty: a driver query is awaitable
    then(onfulfilled: () => void, onrejected: () => void) {
      return settled.then(onfulfilled, onrejected);
    },
  };
  return { query, settle };
}

/**
 * A PostgreSQL server that speaks just enough of the protocol for `Bun.SQL`
 * to send a statement: it accepts the session, reads the statement and never
 * answers it, and counts the CancelRequests it receives on connections of
 * their own.
 */
function fakePostgres() {
  let cancels = 0;
  const waiting: { count: number; done: () => void }[] = [];
  let onStatement!: () => void;
  const statement = new Promise<void>((resolve) => {
    onStatement = resolve;
  });
  const sockets = new Set<Socket>();
  const message = (type: string, body: Buffer): Buffer => {
    const header = Buffer.alloc(5);
    header.write(type, 0);
    header.writeInt32BE(body.length + 4, 1);
    return Buffer.concat([header, body]);
  };
  const int32s = (...values: number[]): Buffer => {
    const out = Buffer.alloc(values.length * 4);
    for (const [i, value] of values.entries()) out.writeInt32BE(value, i * 4);
    return out;
  };
  const server = createServer((socket) => {
    sockets.add(socket);
    socket.on('error', () => {});
    socket.on('close', () => sockets.delete(socket));
    let started = false;
    socket.on('data', (chunk: Buffer) => {
      if (started) {
        onStatement();
        return;
      }
      const code = chunk.length >= 8 ? chunk.readInt32BE(4) : 0;
      if (code === 80_877_102) {
        cancels++;
        for (const wait of waiting.filter((entry) => cancels >= entry.count)) wait.done();
        socket.end();
      } else if (code === 80_877_103) {
        socket.write('N');
      } else {
        started = true;
        socket.write(
          Buffer.concat([message('R', int32s(0)), message('K', int32s(4242, 7)), message('Z', Buffer.from('I'))]),
        );
      }
    });
  });
  const listening = new Promise<number>((resolve) => {
    server.listen(0, '127.0.0.1', () => resolve((server.address() as { port: number }).port));
  });
  return {
    listening,
    statement,
    cancels: () => cancels,
    cancelled: (count: number) =>
      new Promise<void>((done) => {
        if (cancels >= count) done();
        else waiting.push({ count, done });
      }),
    close: () => {
      for (const socket of sockets) socket.destroy();
      server.close();
    },
  };
}

describe('cancelling a sent statement', () => {
  it('sends the cancel again while the statement has not settled, at doubling intervals', () => {
    const { query } = pendingQuery();
    const timers = manualScheduler();
    let resent = 0;
    cancelStatement(query, undefined, timers.schedule, () => resent++);
    expect(query.cancels).toBe(1);
    expect(resent).toBe(0);
    // A first cancel the server dropped: the next ones go until the budget is spent.
    while (timers.step()) {}
    expect(resent).toBe(CANCEL_RESENDS);
    expect(query.cancels).toBe(1);
  });

  it('schedules each re-send after the delay of its rank', () => {
    const { query } = pendingQuery();
    const timers = manualScheduler();
    cancelStatement(query, undefined, timers.schedule, () => {});
    const seen: number[] = [];
    for (let rank = 0; rank < CANCEL_RESENDS; rank++) {
      seen.push(...timers.delays());
      timers.step();
    }
    expect(seen[0]).toBe(CANCEL_RESEND_FIRST_MS);
    expect(seen).toEqual([50, 100, 200, 400, 800, 1000, 1000, 1000, 1000, 1000, 1000, 1000, 1000, 1000, 1000, 1000]);
    expect(Math.max(...seen)).toBe(CANCEL_RESEND_MAX_MS);
    expect(timers.delays()).toEqual([]);
  });

  it('stops sending once the statement settled', async () => {
    const { query, settle } = pendingQuery();
    const timers = manualScheduler();
    let resent = 0;
    cancelStatement(query, undefined, timers.schedule, () => resent++);
    timers.step();
    timers.step();
    expect(resent).toBe(2);
    // The second cancel reached the running statement: it settles with 57014.
    settle();
    await Promise.resolve();
    await Promise.resolve();
    timers.step();
    expect(resent).toBe(2);
    expect(timers.delays()).toEqual([]);
  });

  it('keeps new operations off the member, and re-sends only while the statement is alone on it', async () => {
    const { query, settle } = pendingQuery();
    const timers = manualScheduler();
    const gate = { held: 0, sole: false };
    const memberGate: CancelGate = {
      hold: () => gate.held++,
      release: () => gate.held--,
      sole: () => gate.sole,
    };
    let resent = 0;
    cancelStatement(query, memberGate, timers.schedule, () => resent++);
    expect(gate.held).toBe(1);
    // Another request's statement shares the member: no re-send may reach it.
    timers.step();
    timers.step();
    expect(resent).toBe(0);
    gate.sole = true;
    timers.step();
    expect(resent).toBe(1);
    settle();
    await Promise.resolve();
    await Promise.resolve();
    expect(gate.held).toBe(0);
    timers.step();
    expect(resent).toBe(1);
  });

  it('gives the member back to sharing once the re-sends are spent', () => {
    const { query } = pendingQuery();
    const timers = manualScheduler();
    let held = 0;
    cancelStatement(query, { hold: () => held++, release: () => held--, sole: () => false }, timers.schedule, () => {});
    expect(held).toBe(1);
    while (timers.step()) {}
    expect(held).toBe(0);
  });

  it('cancels once a query it cannot cancel again, or that is no promise', () => {
    const timers = manualScheduler();
    const { query } = pendingQuery();
    cancelStatement(query, undefined, timers.schedule, undefined);
    expect(query.cancels).toBe(1);
    const plain = { cancels: 0, cancel: () => plain.cancels++ };
    cancelStatement(plain, undefined, timers.schedule, () => {});
    expect(plain.cancels).toBe(1);
    expect(timers.delays()).toEqual([]);
    cancelStatement(undefined, undefined, timers.schedule);
  });

  it('stops when the driver refuses a cancel', () => {
    const timers = manualScheduler();
    const throwing = {
      cancel: () => {
        throw new Error('closed');
      },
      // biome-ignore lint/suspicious/noThenProperty: a driver query is awaitable
      then: () => {},
    };
    cancelStatement(throwing, undefined, timers.schedule, () => {});
    expect(timers.delays()).toEqual([]);
    const { query } = pendingQuery();
    let resent = 0;
    cancelStatement(query, undefined, timers.schedule, () => {
      resent++;
      throw new Error('gone');
    });
    while (timers.step()) {}
    expect(resent).toBe(1);
  });

  it('once the driver gave the statement up, cancels it from another connection until its backend is gone', async () => {
    const { query } = pendingQuery();
    let drop!: (error: unknown) => void;
    const given = new Promise<void>((_, reject) => {
      drop = reject;
    });
    const dropped = {
      ...query,
      // biome-ignore lint/suspicious/noThenProperty: a driver query is awaitable
      then: (onfulfilled: () => void, onrejected: (error: unknown) => void) => given.then(onfulfilled, onrejected),
    };
    const timers = manualScheduler();
    let held = 0;
    const alive = [true, true, false];
    let fromAnother = 0;
    let resent = 0;
    const gate: CancelGate = {
      hold: () => held++,
      release: () => held--,
      sole: () => true,
      cancelBackend: async () => alive[fromAnother++] as boolean,
    };
    cancelStatement(dropped, gate, timers.schedule, () => {
      resent++;
      // The re-send makes the driver give the query up.
      drop(Object.assign(new Error('cancelled'), { code: 'ERR_POSTGRES_QUERY_CANCELLED' }));
    });
    timers.step();
    expect(resent).toBe(1);
    await Bun.sleep(0);
    // The handle sends nothing any more: each next attempt goes from another connection.
    for (let attempt = 1; attempt <= 3; attempt++) {
      expect(timers.step()).toBe(true);
      await Bun.sleep(0);
      expect(fromAnother).toBe(attempt);
    }
    // The backend is gone: no more attempts, and the member takes operations again.
    expect(timers.delays()).toEqual([]);
    expect(resent).toBe(1);
    expect(held).toBe(0);
  });

  it('stops at a dropped statement when the gate cannot cancel it from another connection', async () => {
    const timers = manualScheduler();
    const failing = (cancelBackend?: () => Promise<boolean>) => {
      const query = {
        cancel() {},
        // biome-ignore lint/suspicious/noThenProperty: a driver query is awaitable
        then: (_: () => void, onrejected: (error: unknown) => void) =>
          Promise.reject(Object.assign(new Error('cancelled'), { code: 'ERR_POSTGRES_QUERY_CANCELLED' })).catch(
            onrejected,
          ),
      };
      const gate: CancelGate = { hold() {}, release() {}, sole: () => true };
      if (cancelBackend) gate.cancelBackend = cancelBackend;
      cancelStatement(query, gate, timers.schedule, () => {});
    };
    failing();
    await Bun.sleep(0);
    timers.step();
    expect(timers.delays()).toEqual([]);
    // A gate whose cancel throws stops the attempts too.
    failing(() => {
      throw new Error('closed');
    });
    await Bun.sleep(0);
    timers.step();
    expect(timers.delays()).toEqual([]);
  });

  it('sends a CancelRequest of a Bun.SQL query at each call of its native handle', async () => {
    const server = fakePostgres();
    const port = await server.listening;
    const sql = new SQL({ hostname: '127.0.0.1', port, database: 'none', username: 'none', max: 1, tls: false });
    const query = sql.unsafe('SELECT pg_sleep(60)').simple();
    expect(resendOf(query)).toBeUndefined();
    query.execute();
    const settled = query.then(
      () => 'answered',
      () => 'failed',
    );
    // The fake backend read the statement and never answers it: it runs.
    await server.statement;
    query.cancel();
    await server.cancelled(1);
    // Query.cancel() sends no second CancelRequest: the handle does.
    query.cancel();
    const resend = resendOf(query);
    expect(typeof resend).toBe('function');
    resend?.();
    await server.cancelled(2);
    expect(server.cancels()).toBe(2);
    await sql.close({ timeout: 0 }).catch(() => {});
    expect(await settled).toBe('failed');
    server.close();
    expect(resendOf({})).toBeUndefined();
    expect(resendOf({ [Symbol('handle')]: null })).toBeUndefined();
  });

  it("tells the driver's own cancel from the server's", () => {
    expect(isDriverCancel({ code: 'ERR_POSTGRES_QUERY_CANCELLED' })).toBe(true);
    expect(isDriverCancel({ code: '57014' })).toBe(false);
    expect(isDriverCancel(null)).toBe(false);
    expect(isDriverCancel('ERR_POSTGRES_QUERY_CANCELLED')).toBe(false);
  });
});
