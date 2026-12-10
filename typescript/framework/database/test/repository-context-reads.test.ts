import { afterEach, beforeEach, describe, expect, spyOn } from 'bun:test';
import { AsyncLocalStorage } from 'node:async_hooks';
import { DateIso, Logger, Optional, resetDefaultLogger, runInContext, setRootLogger } from '@putnami/runtime';
import { specTest } from '@putnami/spectest';
import { SQL } from 'bun';
import { Column, Key, Repository, Table } from '../src/index';
import { createSqlClient } from '../src/postgres/sql-query';
import type { SqlClient } from '../src/sql-client';
import { __setTransactionConnectionFactory } from '../src/transaction';

/**
 * A Repository operation reads the async context once: its abort check, the
 * connection it resolves, the cancellation of its statements and its query
 * log all use that one read.
 */

const Items = Table('context_read_items', {
  id: Key(String),
  ownerId: Column(String),
  label: Column(Optional(String)),
  createdAt: Column(DateIso, { columnName: 'created_at', default: 'NOW()' }),
});

const CREATED = new Date('2026-01-02T03:04:05.000Z');

/** Builders come from a real driver that never connects; each query answers one row. */
const builders = new SQL({ hostname: '127.0.0.1', port: 1, database: 'x', username: 'x', max: 1 });

function answeringClient(): SqlClient {
  return createSqlClient({
    pool: builders,
    dispatch: (query) => {
      query.build(builders);
      const row = { id: 'i1', ownerId: 'o1', label: null, createdAt: CREATED, total: 1, present: true };
      return Promise.resolve(Object.assign([row], { count: 1, command: 'SELECT' }));
    },
    reserve: () => Promise.reject(new Error('not reserved here')),
    begin: () => Promise.reject(new Error('no transaction here')),
    end: async () => {},
  });
}

beforeEach(() => {
  const client = Promise.resolve(answeringClient());
  __setTransactionConnectionFactory(() => client);
  // The production level: the query log resolves its logger and drops its DEBUG record.
  setRootLogger(new Logger([{ write() {} }]));
});

afterEach(() => {
  __setTransactionConnectionFactory(undefined);
  resetDefaultLogger();
});

describe('Repository context reads', () => {
  specTest(
    'each repository operation reads the async context once',
    {
      feature: 'typescript/relational-persistence',
      requirement: 'one-context-read-per-query',
      check: 'a-repository-operation-reads-the-async-context-once',
    },
    async () => {
      const repository = new Repository(Items);
      expect(new Logger([]).isEnabled('debug')).toBe(false);
      const operations: [string, () => Promise<unknown>][] = [
        ['get', () => repository.get({ id: 'i1' })],
        ['find', () => repository.find({ ownerId: 'o1' })],
        ['count', () => repository.count({ ownerId: 'o1' })],
        ['exists', () => repository.exists({ id: 'i1' })],
        ['save', () => repository.save({ id: 'i1', ownerId: 'o1' })],
        ['saveMany', () => repository.saveMany([{ id: 'i1', ownerId: 'o1' }])],
        ['delete', () => repository.delete({ id: 'i1' })],
        ['deleteMany', () => repository.deleteMany({ ownerId: 'o1' })],
        ['updateWhere', () => repository.updateWhere('label = $1', 'id = $2', 'x', 'i1')],
        ['compareAndSet', () => repository.compareAndSet('id', 'i1', 'label', 'a', 'b')],
        ['consumeOnce', () => repository.consumeOnce('id', 'i1', 'label IS NULL', 'label = $2', 'x')],
      ];
      const reads = spyOn(AsyncLocalStorage.prototype, 'getStore');
      try {
        for (const [name, operation] of operations) {
          const counted = await runInContext({ signal: new AbortController().signal }, async () => {
            reads.mockClear();
            await operation();
            return reads.mock.calls.length;
          });
          expect({ name, reads: counted }).toEqual({ name, reads: 1 });
        }
        // Outside any context, one read too: the empty context it stands for is handed on.
        reads.mockClear();
        await repository.get({ id: 'i1' });
        await repository.save({ id: 'i1', ownerId: 'o1' });
        expect(reads.mock.calls.length).toBe(2);
      } finally {
        reads.mockRestore();
      }
    },
  );
});
