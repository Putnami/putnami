import { afterEach, describe, expect, it } from 'bun:test';
import { connect } from 'node:net';
import { tryContext } from '@putnami/runtime';
import type { Application } from '../../src/application';
import { application } from '../../src/application';
import { buildHttpContext, requestAbortHooks } from '../../src/http/http-context.builder';
import type { HttpRequestContextInternal } from '../../src/http/http-context.type';
import { type HttpPlugin, http } from '../../src/http/http.plugin';

/**
 * The request context is the framework's one object per request: its abort
 * hooks, its client-sweep entry, its deadline-queue entry and its lifetime.
 * Every member the framework calls on it lives under a symbol or outside
 * it, so a handler that writes any string key leaves its own answer, the
 * other requests' deadlines and its client's cancellation intact.
 * `handleEvent` is the one name it reserves: the context is the listener
 * object on its client's signal.
 */

const sleep = (ms: number) => new Promise((done) => setTimeout(done, ms));

/** The names a handler might write that the framework once called or read on the context. */
const WRITTEN = [
  'aborted',
  'onAbort',
  'offAbort',
  'clientLeft',
  'follow',
  'expire',
  'expiresAt',
  'deadlinePrev',
  'deadlineNext',
  'deadlineQueued',
  'swept',
  'sweepPrev',
  'sweepNext',
  'sweepTick',
  'start',
  'settle',
  'finish',
  'finishFailed',
  'release',
  'respond',
  'fail',
  'timedOut',
  'stopRequest',
  'cold',
  'slot',
  'setSlot',
  'isRequest',
  'lifetimeSignal',
  'abortListeners',
  'scopeSlot',
  '__start',
  '__settle',
  '__finish',
  '__finishFailed',
  '__release',
  '__timedOut',
  '__stopRequest',
];

/** Writes each of {@link WRITTEN} on `ctx`: a function that throws, or a deadline an hour away. */
function poison(ctx: object): void {
  const target = ctx as Record<string, unknown>;
  for (const name of WRITTEN) {
    target[name] = () => {
      throw new Error(`the framework called the handler's ${name}`);
    };
  }
  target['expiresAt'] = Date.now() + 3_600_000;
  target['swept'] = true;
  target['deadlineQueued'] = false;
}

describe('the names a request context leaves to its handler', () => {
  let app: Application | undefined;
  let plugin: HttpPlugin;
  let baseUrl: string;

  async function serve(timeoutMs: number, setup: (plugin: HttpPlugin) => void): Promise<void> {
    plugin = http({ port: 0, requestTimeoutMs: timeoutMs });
    setup(plugin);
    app = application().use(plugin);
    await app.start();
    baseUrl = `http://localhost:${plugin.getServer()?.port}`;
  }

  afterEach(async () => {
    await app?.stop();
    app = undefined;
  });

  it('keeps on the context prototype no string-named member the framework calls, but handleEvent', () => {
    const ctx = buildHttpContext({ req: new Request('http://localhost/a') });
    const prototype = Object.getPrototypeOf(ctx) as object;
    const names = new Set([...Object.getOwnPropertyNames(prototype), ...Object.keys(ctx)]);
    for (const name of WRITTEN) expect(names.has(name)).toBe(false);
    expect(names.has('handleEvent')).toBe(true);
  });

  it('answers a handler that wrote them with its own answer, and other requests at their deadline', async () => {
    await serve(100, (p) => {
      p.get('/poison', async (ctx) => {
        await sleep(5);
        poison(ctx);
        await sleep(5);
        return { ok: true };
      });
      p.get('/slow', async () => {
        await sleep(1500);
        return { slow: true };
      });
    });
    const started = performance.now();
    const [poisoned, slow] = await Promise.all([
      fetch(`${baseUrl}/poison`),
      sleep(20).then(() => fetch(`${baseUrl}/slow`)),
    ]);
    expect(poisoned.status).toBe(200);
    expect(await poisoned.json()).toEqual({ ok: true });
    expect(slow.status).toBe(408);
    expect(performance.now() - started).toBeLessThan(1000);
    // The poisoned request still meets its own deadline.
    await app?.stop();
    await serve(100, (p) => {
      p.get('/poison-slow', async (ctx) => {
        poison(ctx);
        await sleep(1500);
        return { late: true };
      });
    });
    const late = await fetch(`${baseUrl}/poison-slow`);
    expect(late.status).toBe(408);
  });

  it('calls the abort listeners of a handler that wrote them when its client leaves', async () => {
    let left: () => void = () => {};
    const leaving = new Promise<void>((done) => {
      left = done;
    });
    let called = false;
    await serve(10_000, (p) => {
      p.get('/leave', async (ctx) => {
        poison(ctx);
        requestAbortHooks(ctx)?.onAbort(() => {
          called = true;
          left();
        });
        await Promise.race([leaving, sleep(1500)]);
        return { done: true };
      });
    });
    const socket = connect(Number(new URL(baseUrl).port), '127.0.0.1', () => {
      socket.end('GET /leave HTTP/1.1\r\nHost: localhost\r\n\r\n', () => socket.destroy());
    });
    socket.on('error', () => {});
    await Promise.race([leaving, sleep(1500)]);
    expect(called).toBe(true);
  });
});

describe('the behavior changes of the one-object context', () => {
  let app: Application | undefined;

  afterEach(async () => {
    await app?.stop();
    app = undefined;
  });

  it('gives a derived context that sets its signal an own signal, which governs its queries', () => {
    const ctx = buildHttpContext<HttpRequestContextInternal>({ req: new Request('http://localhost/a') });
    const derived = Object.create(ctx) as HttpRequestContextInternal;
    const controller = new AbortController();
    derived.signal = controller.signal;
    // `@putnami/database` follows a context's own signal over the request's hooks.
    expect(Object.hasOwn(derived, 'signal')).toBe(true);
    expect(derived.signal).toBe(controller.signal);
    expect(ctx.signal).not.toBe(controller.signal);
  });

  it("gives deferred work no __endRequest: the request's deadline does not end it", async () => {
    const plugin = http({ port: 0, requestTimeoutMs: 1000 });
    let seen: unknown = 'unset';
    let ran: () => void = () => {};
    const done = new Promise<void>((resolve) => {
      ran = resolve;
    });
    plugin.get('/defer', (ctx) => {
      ctx.defer(() => {
        seen = tryContext<HttpRequestContextInternal>()?.__endRequest;
        ran();
      });
      return { ok: true };
    });
    app = application().use(plugin);
    await app.start();
    const response = await fetch(`http://localhost:${plugin.getServer()?.port}/defer`);
    expect(response.status).toBe(200);
    await Promise.race([done, sleep(1000)]);
    expect(seen).toBeUndefined();
  });
});
