import { afterEach, describe, expect, it } from 'bun:test';
import {
  type ContainerContext,
  type DetachedScope,
  resetDefaultLogger,
  type ScopeContext,
  setRootLogger,
  tryContext,
} from '@putnami/runtime';
import { SCOPE_CONTAINER_KEY } from '@putnami/runtime/inject';
import { specTest } from '@putnami/runtime/spectest';
import { MemoryLogger } from '@putnami/runtime/testing';
import type { Application } from '../../src/application';
import { application } from '../../src/application';
import { DeferredTasks, DeferredWork } from '../../src/http/deferred-work';
import {
  attachRequestScope,
  buildHttpContext,
  deferredTasksOf,
  endRequestScope,
  REQUEST_ABORT_HOOKS,
} from '../../src/http/http-context.builder';
import type { HttpRequestContext } from '../../src/http/http-context.type';
import { type HttpPlugin, http } from '../../src/http/http.plugin';
import { HttpResponse } from '../../src/http/http-response';

/** A promise and the function that resolves it. */
function gate(): { opened: Promise<void>; open: () => void } {
  let open = () => {};
  const opened = new Promise<void>((resolve) => {
    open = resolve;
  });
  return { opened, open };
}

/** Resolves once `check` holds, polling each millisecond for up to two seconds. */
async function until(check: () => boolean): Promise<void> {
  const giveUp = Date.now() + 2000;
  while (!check() && Date.now() < giveUp) {
    await new Promise((resolve) => setTimeout(resolve, 1));
  }
  expect(check()).toBe(true);
}

describe('ctx.defer', () => {
  let app: Application | undefined;
  let memory: MemoryLogger | undefined;

  afterEach(async () => {
    await app?.stop();
    app = undefined;
    if (memory) resetDefaultLogger();
    memory = undefined;
  });

  async function serve(plugin: HttpPlugin): Promise<string> {
    app = application().use(plugin);
    await app.start();
    return `http://localhost:${plugin.getServer()?.port}`;
  }

  specTest(
    'runs deferred work after the response, in registration order',
    {
      feature: 'typescript/http-services',
      requirement: 'deferred-work',
      check: 'deferred-work-runs-after-the-response-in-order',
    },
    async () => {
      const ran: string[] = [];
      const release = gate();
      const plugin = http({ port: 0 });
      plugin.get('/audit', (ctx) => {
        ctx.defer(async () => {
          await release.opened;
          ran.push('first');
        });
        ctx.defer(() => {
          ran.push('second');
        });
        ran.push('handler');
        return new HttpResponse('ok');
      });
      const baseUrl = await serve(plugin);

      const res = await fetch(`${baseUrl}/audit`);
      expect(await res.text()).toBe('ok');
      // The client has its answer while the first task still waits.
      expect(ran).toEqual(['handler']);
      release.open();
      await until(() => ran.length === 3);
      expect(ran).toEqual(['handler', 'first', 'second']);
    },
  );

  specTest(
    'a failed deferred task is logged with the request context and changes no response',
    {
      feature: 'typescript/http-services',
      requirement: 'deferred-work',
      check: 'a-deferred-failure-is-logged-in-the-request-context',
    },
    async () => {
      memory = new MemoryLogger();
      setRootLogger(memory);
      const contexts: unknown[] = [];
      let served: HttpRequestContext | undefined;
      const plugin = http({ port: 0 });
      plugin.get('/evict', (ctx) => {
        served = ctx;
        ctx.logContext = { audit: 'evict' };
        ctx.defer(() => {
          throw new Error('cache unreachable');
        });
        ctx.defer(() => {
          contexts.push(tryContext());
        });
        return new HttpResponse('evicted', { status: 202 });
      });
      const baseUrl = await serve(plugin);

      const res = await fetch(`${baseUrl}/evict`);
      expect(res.status).toBe(202);
      expect(await res.text()).toBe('evicted');
      await until(() => contexts.length === 1);
      // The work runs in a context derived from the request's own.
      expect(Object.getPrototypeOf(contexts[0])).toBe(served);
      const failure = memory.entries.find((entry) => entry.message === 'Deferred work failed');
      expect(failure?.level).toBe('error');
      expect(failure?.context).toMatchObject({ audit: 'evict' });
    },
  );

  it('runs work deferred by a failed request, and work deferred while it runs', async () => {
    const ran: string[] = [];
    const plugin = http({ port: 0 });
    plugin.get('/fails', (ctx) => {
      ctx.defer(() => {
        ran.push('first');
        ctx.defer(() => {
          ran.push('nested');
        });
      });
      throw new Error('boom');
    });
    memory = new MemoryLogger();
    setRootLogger(memory);
    const baseUrl = await serve(plugin);

    const res = await fetch(`${baseUrl}/fails`);
    expect(res.status).toBe(500);
    await until(() => ran.length === 2);
    expect(ran).toEqual(['first', 'nested']);
  });

  specTest(
    'a graceful stop waits for pending deferred work',
    {
      feature: 'typescript/http-services',
      requirement: 'deferred-work',
      check: 'a-graceful-stop-waits-for-deferred-work',
    },
    async () => {
      const release = gate();
      let started = false;
      let finished = false;
      const plugin = http({ port: 0 });
      plugin.get('/slow-audit', (ctx) => {
        ctx.defer(async () => {
          started = true;
          await release.opened;
          finished = true;
        });
        return new HttpResponse('ok');
      });
      const baseUrl = await serve(plugin);
      expect((await fetch(`${baseUrl}/slow-audit`)).status).toBe(200);
      await until(() => started);

      let stopped = false;
      const stopping = (app as Application).stop().then(() => {
        stopped = true;
      });
      app = undefined;
      await new Promise((resolve) => setTimeout(resolve, 30));
      expect(stopped).toBe(false);
      release.open();
      await stopping;
      expect(finished).toBe(true);
    },
  );

  specTest(
    'a graceful stop past its deadline logs the deferred work it abandons',
    {
      feature: 'typescript/http-services',
      requirement: 'deferred-work',
      check: 'a-stop-past-its-deadline-logs-abandoned-deferred-work',
    },
    async () => {
      memory = new MemoryLogger();
      setRootLogger(memory);
      let started = false;
      const plugin = http({ port: 0 });
      (plugin as unknown as { drainTimeoutMs: number }).drainTimeoutMs = 50;
      plugin.get('/stuck', (ctx) => {
        ctx.logContext = { audit: 'stuck' };
        ctx.defer(() => {
          started = true;
          return new Promise(() => {});
        });
        return new HttpResponse('ok');
      });
      const baseUrl = await serve(plugin);
      expect((await fetch(`${baseUrl}/stuck`)).status).toBe(200);
      await until(() => started);

      const stopping = (app as Application).stop();
      app = undefined;
      await stopping;
      const abandoned = memory.entries.filter((entry) => entry.message === 'Deferred work abandoned at shutdown');
      expect(abandoned).toHaveLength(1);
      expect(abandoned[0]?.level).toBe('warn');
      expect(abandoned[0]?.data).toEqual([{ drainTimeoutMs: 50 }]);
      // Logged in the abandoned run's own context.
      expect(abandoned[0]?.context).toMatchObject({ audit: 'stuck' });
    },
  );

  specTest(
    'a request that defers nothing builds no deferred work',
    {
      feature: 'typescript/http-services',
      requirement: 'deferred-work',
      check: 'a-request-that-defers-nothing-builds-nothing',
    },
    () => {
      const ctx = buildHttpContext<HttpRequestContext>({ req: new Request('http://localhost/') });
      expect(deferredTasksOf(ctx)).toBeUndefined();
      ctx.defer(() => {});
      expect(deferredTasksOf(ctx)).toBeInstanceOf(DeferredTasks);
      // A context derived from the request defers to the request's own work.
      const derived = Object.create(ctx) as HttpRequestContext;
      derived.defer(() => {});
      expect(Object.hasOwn(derived, '_deferred')).toBe(false);
      expect(() => ctx.defer('not a function' as unknown as () => void)).toThrow(TypeError);
    },
  );

  it('starts a task deferred after the response went out, with nothing deferred before', async () => {
    const ran: string[] = [];
    let served: HttpRequestContext | undefined;
    const plugin = http({ port: 0 });
    plugin.get('/late', (ctx) => {
      served = ctx;
      return new HttpResponse('ok');
    });
    const baseUrl = await serve(plugin);
    expect(await (await fetch(`${baseUrl}/late`)).text()).toBe('ok');
    await new Promise((resolve) => setTimeout(resolve, 10));

    // A stream or background work defers through a detached `defer`.
    const { defer } = served as HttpRequestContext;
    defer(async () => {
      await new Promise((resolve) => setTimeout(resolve, 20));
      ran.push('first');
    });
    defer(() => {
      ran.push('second');
    });
    await until(() => ran.length === 2);
    expect(ran).toEqual(['first', 'second']);
  });

  it('runs the work of a request that timed out with a signal of its own', async () => {
    const seen: { signalAborted?: boolean; hooks?: unknown; deadlineAt?: number }[] = [];
    let served: HttpRequestContext | undefined;
    const plugin = http({ port: 0, requestTimeoutMs: 50 });
    plugin.get('/timed-out', async (ctx) => {
      served = ctx;
      ctx.defer(() => {
        const context = tryContext<HttpRequestContext & { [REQUEST_ABORT_HOOKS]?: unknown }>();
        seen.push({
          signalAborted: context?.signal?.aborted,
          hooks: context?.[REQUEST_ABORT_HOOKS],
          deadlineAt: context?.deadlineAt,
        });
      });
      await new Promise((resolve) => setTimeout(resolve, 120));
      return new HttpResponse('late');
    });
    const baseUrl = await serve(plugin);

    expect((await fetch(`${baseUrl}/timed-out`)).status).toBe(408);
    await until(() => seen.length === 1);
    expect(served?.signal?.aborted).toBe(true);
    expect(seen[0]).toEqual({ signalAborted: false, hooks: undefined, deadlineAt: undefined });
  });

  it('runs tasks added in one turn after a run one at a time, and ends the scope after each run', async () => {
    const events: string[] = [];
    const work = new DeferredWork();
    const ctx = buildHttpContext<HttpRequestContext>({ req: new Request('http://localhost/') });
    const slow = (name: string) => async () => {
      events.push(`${name} start`);
      await new Promise((resolve) => setTimeout(resolve, 10));
      events.push(`${name} end`);
    };
    ctx.defer(slow('a'));
    work.start(deferredTasksOf(ctx) as DeferredTasks, () => ({
      context: ctx,
      after: () => {
        events.push('scope closed');
      },
    }));
    // Added before the first run starts: the same run takes it.
    ctx.defer(slow('b'));
    await until(() => events.includes('scope closed'));
    // Added after the run ended: one new run, the two tasks one after the other.
    ctx.defer(slow('c'));
    ctx.defer(slow('d'));
    await until(() => events.filter((event) => event === 'scope closed').length === 2);
    expect(events).toEqual([
      'a start',
      'a end',
      'b start',
      'b end',
      'scope closed',
      'c start',
      'c end',
      'd start',
      'd end',
      'scope closed',
    ]);
    expect(await work.settle(new Promise(() => {}))).toEqual([]);
  });

  specTest(
    'the request scope closes after the deferred work, and a later run closes the scope it opens',
    {
      feature: 'typescript/http-services',
      requirement: 'deferred-work',
      check: 'deferred-work-runs-before-the-request-scope-closes',
    },
    async () => {
      const counters = { created: 0, closed: 0 };
      // Each scope a distinct object, so a read of the wrong one shows.
      const scopes: ScopeContext[] = [];
      const containerContext = {
        // A provider is scoped: each request scope, and each later run's, is its own.
        unitScopeSync(): DetachedScope {
          return containerContext.createScopeSync();
        },
        createScopeSync(): DetachedScope {
          counters.created++;
          const scope = { id: counters.created } as unknown as ScopeContext;
          scopes.push(scope);
          return {
            scope,
            close: async () => {
              counters.closed++;
            },
          } as unknown as DetachedScope;
        },
      } as unknown as ContainerContext;
      const work = new DeferredWork();
      const ctx = buildHttpContext<HttpRequestContext>({ req: new Request('http://localhost/') });
      attachRequestScope(ctx, containerContext);
      const seen: { scope: unknown; closed: number }[] = [];
      const record = () => {
        const context = tryContext<Record<symbol, unknown>>();
        // A context derived from the run's (a telemetry span) resolves the run's scope first.
        const nested = Object.create(context ?? null) as Record<symbol, unknown>;
        seen.push({ scope: nested[SCOPE_CONTAINER_KEY], closed: counters.closed });
        expect(context?.[SCOPE_CONTAINER_KEY]).toBe(nested[SCOPE_CONTAINER_KEY]);
      };
      const scope = (ctx as unknown as Record<symbol, unknown>)[SCOPE_CONTAINER_KEY];
      expect(scope).toBe(scopes[0]);
      ctx.defer(record);

      expect(endRequestScope(ctx, work)).toBeUndefined();
      await until(() => counters.closed === 1);
      expect(seen).toEqual([{ scope, closed: 0 }]);
      expect(counters.created).toBe(1);

      // Deferred once the scope closed: the run opens a scope of its own and closes it.
      ctx.defer(record);
      await until(() => counters.closed === 2);
      expect(seen[1]).toEqual({ scope: scopes[1], closed: 1 });
      expect(seen[1]?.scope).not.toBe(scope);
      expect(counters.created).toBe(2);
      // The request's own scope stays the closed one: reading it opens no new scope.
      expect((ctx as unknown as Record<symbol, unknown>)[SCOPE_CONTAINER_KEY]).toBe(scope);
      expect(counters.created).toBe(2);
      expect(await work.settle(Promise.resolve())).toEqual([]);
    },
  );

  it('settles with no pending work at once, and counts the runs it abandons', async () => {
    const work = new DeferredWork();
    expect(await work.settle(new Promise(() => {}))).toEqual([]);

    const ctx = buildHttpContext<HttpRequestContext>({ req: new Request('http://localhost/') });
    ctx.defer(() => new Promise(() => {}));
    let closed = false;
    work.start(deferredTasksOf(ctx) as DeferredTasks, () => ({
      context: ctx,
      after: () => {
        closed = true;
      },
    }));
    expect(work.size).toBe(1);
    expect(await work.settle(Promise.resolve())).toEqual([ctx]);
    expect(closed).toBe(false);
  });
});
