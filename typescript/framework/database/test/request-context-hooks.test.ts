import { afterEach, describe, expect, it } from 'bun:test';
import { application, type Application, http } from '@putnami/application';
import { runInContext } from '@putnami/runtime';
import { type AbortContext, abortableQuery, abortableQueryIn, QueryAbortError, throwIfAborted } from '../src/abort';
import type { SqlQuery } from '../src/sql-client';
// The test configuration names the database session store: its registration
// runs on import, as the package's entry does.
import '../src/session/database.store';

/**
 * The abort hooks of a request served by `@putnami/application`, as the SQL
 * layer reads them: under a versioned key, with their members under
 * `Symbol.for` keys, so a handler that writes `aborted`, `onAbort` or
 * `offAbort` on its context keeps its queries running, and a context that
 * carries only another shape follows its own signal.
 */

/** A query that answers at once, cancelled by no one. */
function answeringQuery(): SqlQuery<[{ ok: number }]> {
  const answered = Promise.resolve([{ ok: 1 }] as [{ ok: number }]);
  return {
    // biome-ignore lint/suspicious/noThenProperty: a query is awaitable by contract
    then: (onfulfilled?: (value: [{ ok: number }]) => unknown, onrejected?: (reason: unknown) => unknown) =>
      answered.then(onfulfilled, onrejected),
    cancel: () => {},
  } as unknown as SqlQuery<[{ ok: number }]>;
}

describe('the abort hooks of a served request', () => {
  let app: Application | undefined;

  afterEach(async () => {
    await app?.stop();
    app = undefined;
  });

  async function serve(handler: (ctx: Record<string, unknown>) => Promise<unknown>): Promise<Response> {
    const plugin = http({ port: 0, requestTimeoutMs: 5000 });
    plugin.get('/q', async (ctx) => handler(ctx as unknown as Record<string, unknown>));
    app = application().use(plugin);
    await app.start();
    return fetch(`http://localhost:${plugin.getServer()?.port}/q`);
  }

  it('runs the queries of a handler that wrote aborted, onAbort and offAbort on its context', async () => {
    const response = await serve(async (ctx) => {
      for (const name of ['aborted', 'onAbort', 'offAbort']) {
        ctx[name] = () => {
          throw new Error(`the SQL layer called the handler's ${name}`);
        };
      }
      throwIfAborted();
      const rows = await abortableQuery(answeringQuery());
      return { rows };
    });
    expect(response.status).toBe(200);
    expect(await response.json()).toEqual({ rows: [{ ok: 1 }] });
  });

  it('refuses a query on a derived context that set its own aborted signal', async () => {
    let refused: unknown;
    const response = await serve(async (ctx) => {
      const derived = Object.create(ctx) as Record<string, unknown>;
      const controller = new AbortController();
      controller.abort();
      derived['signal'] = controller.signal;
      try {
        runInContext(derived, () => throwIfAborted());
      } catch (error) {
        refused = error;
      }
      return { ok: true };
    });
    expect(response.status).toBe(200);
    expect(refused).toBeInstanceOf(QueryAbortError);
  });
});

describe('a context with the hooks of another shape', () => {
  /** A context as an older `@putnami/application` builds it: its signal on its prototype, its hooks string-named under the unversioned key. */
  function legacyContext(signal: AbortSignal): AbortContext {
    const proto = {
      get signal(): AbortSignal {
        return signal;
      },
    };
    const context = Object.create(proto) as Record<PropertyKey, unknown>;
    context[Symbol.for('putnami.request.abortHooks')] = {
      aborted: () => false,
      onAbort: () => {},
      offAbort: () => {},
    };
    return context as AbortContext;
  }

  it('runs a query under the legacy string-named hooks, following its signal', async () => {
    const rows = await abortableQueryIn(answeringQuery(), legacyContext(new AbortController().signal));
    expect([...rows]).toEqual([{ ok: 1 }]);
  });

  it('refuses a query under the legacy hooks once its signal aborted', async () => {
    const controller = new AbortController();
    controller.abort();
    await expect(abortableQueryIn(answeringQuery(), legacyContext(controller.signal))).rejects.toBeInstanceOf(
      QueryAbortError,
    );
  });
});
