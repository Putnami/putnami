import { afterEach, describe, expect, it } from 'bun:test';
import { application, type Application, http, registerModuleLoader } from '@putnami/application';
import { runInContext } from '@putnami/runtime';
import { abortableQuery, QueryAbortError, setRequestAbort, throwIfAborted } from '../src/abort';
import { setPrimaryDatasource } from '../src/primary-datasource';
import type { SqlClient, SqlQuery } from '../src/sql-client';
import { sql } from '../src/sql.plugin';
import { __setTransactionConnectionFactory, useTxConnection } from '../src/transaction';
// The test configuration names the database session store: its registration
// runs on import, as the package's entry does.
import '../src/session/database.store';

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
  it('declares that it follows no request, so the HTTP server builds no client follower', () => {
    expect(sql({ requestAbort: false }).followsRequests()).toBe(false);
    expect(sql().followsRequests()).toBe(true);
    expect(sql({ requestAbort: true }).followsRequests()).toBe(true);
  });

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

describe('the request context of a server with sql()', () => {
  let app: Application | undefined;

  afterEach(async () => {
    await app?.stop();
    app = undefined;
  });

  /** The own keys of the context of one request a server with no request deadline and `sql(config)` serves. */
  async function contextKeys(config: Parameters<typeof sql>[0]): Promise<PropertyKey[]> {
    let keys: PropertyKey[] = [];
    const plugin = http({ port: 0, requestTimeoutMs: 0 });
    plugin.get('/keys', (ctx) => {
      keys = Reflect.ownKeys(ctx);
      return { ok: true };
    });
    app = application().use(plugin).use(sql(config));
    await app.start();
    const response = await fetch(`http://localhost:${plugin.getServer()?.port}/keys`);
    expect(response.status).toBe(200);
    return keys;
  }

  const swept = (keys: PropertyKey[]) => keys.some((key) => typeof key === 'symbol' && key.description === 'sweepTick');

  it('builds no client sweep entry when sql({ requestAbort: false }) follows no request', async () => {
    expect(swept(await contextKeys({ requestAbort: false }))).toBe(false);
  });

  it('builds the client sweep entry when sql() follows the requests', async () => {
    expect(swept(await contextKeys({}))).toBe(true);
  });
});

describe('sql({ unitOfWork })', () => {
  let app: Application | undefined;

  afterEach(async () => {
    await app?.stop();
    app = undefined;
  });

  /** Whether the requests of a server with `sql(config)` share one DI scope: no provider is request-scoped. */
  async function sharesRequestScope(config: Parameters<typeof sql>[0]): Promise<boolean> {
    app = application()
      .use(http({ port: 0, requestTimeoutMs: 0 }))
      .use(sql(config));
    await app.start();
    const context = app.getActiveContext();
    if (context === undefined) throw new Error('the application has no DI context');
    return context.unitScopeSync().shared === true;
  }

  it('off, the default, registers no request-scoped provider: the requests share one DI scope', async () => {
    expect(await sharesRequestScope({})).toBe(true);
  });

  it('on, provides the request-scoped UnitOfWork: each request builds its own DI scope', async () => {
    expect(await sharesRequestScope({ unitOfWork: true })).toBe(false);
  });
});
