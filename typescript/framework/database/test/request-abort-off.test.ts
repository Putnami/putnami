import { afterEach, describe, expect, it } from 'bun:test';
import { registerModuleLoader } from '@putnami/application';
import { runInContext } from '@putnami/runtime';
import { abortableQuery, QueryAbortError, setRequestAbort, throwIfAborted } from '../src/abort';
import { setPrimaryDatasource } from '../src/primary-datasource';
import type { SqlClient, SqlQuery } from '../src/sql-client';
import { sql } from '../src/sql.plugin';
import { __setTransactionConnectionFactory, useTxConnection } from '../src/transaction';

/**
 * A request that ended, as an HTTP request context shows it: its signal
 * aborted and its abort hooks ended. It counts every read of either, since
 * Bun builds a request's signal on its first read.
 */
function endedRequest() {
  const controller = new AbortController();
  controller.abort();
  let reads = 0;
  const context = {
    get signal(): AbortSignal {
      reads++;
      return controller.signal;
    },
    get [Symbol.for('putnami.request.abortHooks.v2')]() {
      reads++;
      return {
        [Symbol.for('putnami.request.aborted')]: () => true,
        [Symbol.for('putnami.request.onAbort')]: () => {},
        [Symbol.for('putnami.request.offAbort')]: () => {},
      };
    },
  };
  return { context, reads: () => reads };
}

afterEach(() => {
  setRequestAbort(true);
  __setTransactionConnectionFactory(undefined);
});

describe('sql({ requestAbort: false })', () => {
  it('reads no request signal before or around a query, and refuses none after the request ended', async () => {
    const client = (() => undefined) as unknown as SqlClient;
    __setTransactionConnectionFactory(() => Promise.resolve(client));
    const rows = Object.assign([], { count: 0, command: 'SELECT' });
    const request = endedRequest();

    setRequestAbort(false);
    await runInContext(request.context, async () => {
      expect(() => throwIfAborted()).not.toThrow();
      expect(await useTxConnection('db', 'read')).toBe(client);
      const answered: unknown = await abortableQuery(Promise.resolve(rows) as unknown as SqlQuery<[]>);
      expect(answered).toBe(rows);
    });
    expect(request.reads()).toBe(0);

    setRequestAbort(true);
    await runInContext(request.context, async () => {
      expect(() => throwIfAborted()).toThrow(QueryAbortError);
      await expect(useTxConnection('db', 'read')).rejects.toBeInstanceOf(QueryAbortError);
    });
    expect(request.reads()).toBeGreaterThan(0);
  });

  it('is set at warmup, and a warmup without it follows the request again', async () => {
    registerModuleLoader('react-loader', async () => ({}));
    const registry = { registerRunner: () => undefined };
    const owner = {
      getRoot: () => ({ getMigrationRegistry: () => registry, getRegistrations: () => [] }),
      getRegistrations: () => [],
      provide: () => undefined,
    };
    const request = endedRequest();
    try {
      // biome-ignore lint/suspicious/noExplicitAny: a minimal Module stand-in
      await sql({ requestAbort: false }).warmup?.(owner as any);
      await runInContext(request.context, () => expect(() => throwIfAborted()).not.toThrow());
      expect(request.reads()).toBe(0);

      // biome-ignore lint/suspicious/noExplicitAny: a minimal Module stand-in
      await sql().warmup?.(owner as any);
      await runInContext(request.context, () => expect(() => throwIfAborted()).toThrow(QueryAbortError));
    } finally {
      setPrimaryDatasource(undefined);
    }
  });
});
