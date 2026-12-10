import { afterEach, describe, expect, it, spyOn } from 'bun:test';
import { AsyncLocalStorage } from 'node:async_hooks';
import { runInContext } from '@putnami/runtime';
import { specTest } from '@putnami/spectest';
import { SQL } from 'bun';
import { QueryAbortError } from '../src/abort';
import { Column, Key, Repository, Table } from '../src/index';
import { CapturedQuery, createSqlClient, type Dispatch, queryCancelledError } from '../src/postgres/sql-query';
import type { ReservedSqlClient, SqlClient } from '../src/sql-client';
import { __setTransactionConnectionFactory, commit, rollback, withTransaction } from '../src/transaction';

/**
 * The sql tag of a Repository builds a query with no await, and the query
 * chooses its connection when it runs: the request's transaction connection,
 * which its first query opens, else the pool's; an aborted request sends
 * nothing.
 */

const Items = Table('sql_tag_items', { id: Key(String), name: Column(String) });

/** Builders come from a real driver that never connects. */
const builders = new SQL({ hostname: '127.0.0.1', port: 1, database: 'x', username: 'x', max: 1 });

/** Every statement sent, with the client it went to: `pool` or `reserved`. */
let sent: { on: string; text: string }[] = [];

function textOf(query: CapturedQuery): string {
  const template = query.template;
  return template.kind === 'template' ? template.strings.join('?') : template.kind === 'unsafe' ? template.text : '';
}

function recording(on: string, extra?: Record<string, unknown>): SqlClient {
  const dispatch: Dispatch = (query) => {
    query.build(builders);
    sent.push({ on, text: textOf(query) });
    return Promise.resolve(Object.assign([{ id: 'i1' }], { count: 1, command: 'SELECT' }));
  };
  return createSqlClient({
    pool: builders,
    dispatch,
    reserve: async () =>
      recording('reserved', { release: () => sent.push({ on: 'reserved', text: 'release' }) }) as ReservedSqlClient,
    begin: () => Promise.reject(new Error('no begin here')),
    end: async () => {},
    extra,
  });
}

function usePool(): void {
  const pool = Promise.resolve(recording('pool'));
  __setTransactionConnectionFactory(() => pool);
}

afterEach(() => {
  __setTransactionConnectionFactory(undefined);
  sent = [];
});

class Items_ extends Repository<typeof Items> {
  constructor() {
    super(Items);
  }

  /** A custom method: one await, on the query itself. */
  named(name: string) {
    return this.sql`SELECT id FROM sql_tag_items WHERE name = ${name}`;
  }
}

describe('Repository.sql', () => {
  it('builds a query with no await, and sends it only when it is awaited', async () => {
    usePool();
    const repository = new Items_();
    await runInContext({}, async () => {
      const query = repository.named('a');
      expect(query).toBeInstanceOf(CapturedQuery);
      expect(sent).toEqual([]);
      const rows = await query;
      expect([...rows]).toEqual([{ id: 'i1' }]);
      expect(sent).toEqual([{ on: 'pool', text: 'SELECT id FROM sql_tag_items WHERE name = ?' }]);
    });
  });

  specTest(
    'runs on the transaction connection, which its first query opens',
    {
      feature: 'typescript/relational-persistence',
      requirement: 'repository-sql-tag',
      check: 'the-sql-tag-runs-on-the-transaction-connection',
    },
    async () => {
      usePool();
      const repository = new Items_();
      await runInContext({}, async () => {
        withTransaction();
        await repository.named('a');
        await repository.sql.unsafe('UPDATE sql_tag_items SET name = $1', ['b']);
        await commit();
      });
      expect(sent).toEqual([
        { on: 'reserved', text: 'BEGIN' },
        { on: 'reserved', text: 'SELECT id FROM sql_tag_items WHERE name = ?' },
        { on: 'reserved', text: 'UPDATE sql_tag_items SET name = $1' },
        { on: 'reserved', text: 'COMMIT' },
        { on: 'reserved', text: 'release' },
      ]);

      // Once the transaction ended, a query it held fails instead of running outside it.
      sent = [];
      await runInContext({}, async () => {
        withTransaction();
        await repository.named('a');
        const held = repository.named('late');
        await rollback();
        expect(await Promise.resolve(held).catch((error: Error) => error.message)).toBe(
          'Transaction was committed or rolled back before this query ran',
        );
      });
      expect(sent.map((statement) => statement.text)).toEqual([
        'BEGIN',
        'SELECT id FROM sql_tag_items WHERE name = ?',
        'ROLLBACK',
        'release',
      ]);
    },
  );

  specTest(
    'refuses a query once the request is aborted, and sends nothing',
    {
      feature: 'typescript/relational-persistence',
      requirement: 'repository-sql-tag',
      check: 'the-sql-tag-refuses-a-query-after-abort',
    },
    async () => {
      usePool();
      const repository = new Items_();
      const controller = new AbortController();
      const query = runInContext({ signal: controller.signal }, () => {
        const pending = repository.named('a');
        controller.abort();
        return Promise.resolve(pending).catch((error: unknown) => error);
      });
      expect(await query).toBeInstanceOf(QueryAbortError);
      expect(sent).toEqual([]);

      // Aborted while its transaction's connection is reserved: rejected at the abort, never sent.
      let reserveGate!: () => void;
      const reserved = new Promise<void>((resolve) => {
        reserveGate = resolve;
      });
      const base = recording('pool');
      const slowReserve = Object.assign(
        (...args: unknown[]) => (base as unknown as (...a: unknown[]) => unknown)(...args),
        base,
        {
          reserve: async () => {
            await reserved;
            return base.reserve();
          },
        },
      ) as unknown as SqlClient;
      __setTransactionConnectionFactory(() => Promise.resolve(slowReserve));
      const during = new AbortController();
      const inTransaction = await runInContext({ signal: during.signal }, async () => {
        withTransaction();
        const pending = Promise.resolve(repository.sql`INSERT INTO sql_tag_items VALUES (${'x'})`).catch(
          (error: unknown) => error,
        );
        await new Promise((resolve) => setTimeout(resolve, 0));
        during.abort();
        const outcome = await pending;
        reserveGate();
        await new Promise((resolve) => setTimeout(resolve, 5));
        await rollback();
        return outcome;
      });
      expect(inTransaction).toBeInstanceOf(QueryAbortError);
      expect(sent.map((statement) => statement.text)).not.toContain('INSERT INTO sql_tag_items VALUES (?)');

      // Aborted while it waits for a pool member: rejected at the abort, cancelled, never sent.
      sent = [];
      let memberGate!: () => void;
      const member = new Promise<void>((resolve) => {
        memberGate = resolve;
      });
      const saturated = createSqlClient({
        pool: builders,
        dispatch: async (waiting) => {
          await member;
          if (waiting.cancelled) throw queryCancelledError();
          sent.push({ on: 'pool', text: textOf(waiting) });
          return Object.assign([], { count: 0, command: 'DELETE' });
        },
        reserve: () => Promise.reject(new Error('not reserved here')),
        begin: () => Promise.reject(new Error('no begin here')),
        end: async () => {},
      });
      __setTransactionConnectionFactory(() => Promise.resolve(saturated));
      const waiting = new AbortController();
      const onPool = await runInContext({ signal: waiting.signal }, async () => {
        const pending = Promise.resolve(repository.sql`DELETE FROM sql_tag_items`).catch((error: unknown) => error);
        await new Promise((resolve) => setTimeout(resolve, 0));
        waiting.abort();
        return pending;
      });
      expect(onPool).toBeInstanceOf(QueryAbortError);
      memberGate();
      await new Promise((resolve) => setTimeout(resolve, 5));
      expect(sent).toEqual([]);
    },
  );

  it('reads the async context once per query', async () => {
    usePool();
    const repository = new Items_();
    const reads = spyOn(AsyncLocalStorage.prototype, 'getStore');
    try {
      const counted = await runInContext({}, async () => {
        reads.mockClear();
        await repository.named('a');
        await repository.sql.unsafe('SELECT 1');
        return reads.mock.calls.length;
      });
      expect(counted).toBe(2);
    } finally {
      reads.mockRestore();
    }
  });

  it('builds fragments before the datasource is open', () => {
    const repository = new Items_();
    const query = repository.sql`SELECT ${repository.sql('createdAt')} FROM ${repository.sql('sql_tag_items')}`;
    expect(query).toBeInstanceOf(CapturedQuery);
    expect(repository.sql.json({ a: 1 })).toBeDefined();
    expect(repository.sql.array([1, 2], 'INT4')).toBeDefined();
  });

  it('fails a query built while its commit waits for the BEGIN in flight', async () => {
    let open!: () => void;
    const opened = new Promise<void>((resolve) => {
      open = resolve;
    });
    const base = recording('pool');
    const pool = Object.assign(
      (...args: unknown[]) => (base as unknown as (...a: unknown[]) => unknown)(...args),
      base,
      {
        reserve: async () => {
          await opened;
          return base.reserve();
        },
      },
    ) as unknown as SqlClient;
    __setTransactionConnectionFactory(() => Promise.resolve(pool));
    const repository = new Items_();
    await runInContext({}, async () => {
      withTransaction();
      // A first query whose BEGIN is in flight: the commit started meanwhile fails it, as before.
      const first = Promise.resolve(repository.named('a')).catch((error: Error) => error.message);
      await new Promise((resolve) => setTimeout(resolve, 0));
      const ending = commit();
      const built = repository.named('during');
      open();
      expect(await first).toBe('Transaction was committed or rolled back before this query ran');
      await ending.catch(() => {});
      // Built while the commit waited, it never runs outside the transaction.
      expect(await Promise.resolve(built).catch((error: Error) => error.message)).toBe(
        'Transaction was committed or rolled back before this query ran',
      );
    });
    expect(sent.filter((statement) => statement.text.startsWith('SELECT'))).toEqual([]);
  });

  it('lets a conn() override call super.conn()', async () => {
    usePool();
    class Wrapped extends Items_ {
      calls = 0;
      override conn(mode?: 'read' | 'write'): Promise<SqlClient> {
        this.calls++;
        return super.conn(mode);
      }
    }
    const repository = new Wrapped();
    await runInContext({}, async () => {
      await repository.get({ id: 'i1' });
      await repository.named('a');
    });
    expect(repository.calls).toBe(2);
    expect(sent.map((statement) => statement.on)).toEqual(['pool', 'pool']);
  });

  it('keeps the connection of a subclass that overrides conn()', async () => {
    const own = recording('own');
    class Own extends Items_ {
      override conn(): Promise<SqlClient> {
        return Promise.resolve(own);
      }
    }
    usePool();
    await runInContext({}, async () => {
      await new Own().named('a');
    });
    expect(sent).toEqual([{ on: 'own', text: 'SELECT id FROM sql_tag_items WHERE name = ?' }]);
  });
});
