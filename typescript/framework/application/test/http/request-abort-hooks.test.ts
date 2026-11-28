import { afterEach, beforeEach, describe, expect, it } from 'bun:test';
import type { Application } from '../../src/application';
import { application } from '../../src/application';
import { REQUEST_ABORT_HOOKS, type RequestAbortHooks } from '../../src/http/http-context.builder';
import { type HttpPlugin, http } from '../../src/http/http.plugin';

/**
 * The abort hooks of a request with a deadline, as a query of the database
 * uses them: a request holds its one listener in a slot of its own, and a
 * set once it holds two at once. The deadline and the client leaving call
 * every listener the request still holds, once, in the order they came.
 */

const sleep = (ms: number) => new Promise((done) => setTimeout(done, ms));

type Script = (hooks: RequestAbortHooks, calls: string[]) => void;

describe('the abort hooks of a request', () => {
  let app: Application;
  let plugin: HttpPlugin;
  let baseUrl: string;
  let script: Script;
  let calls: string[];
  let held: RequestAbortHooks | undefined;

  /** Serves `/hooks` with a request deadline of `timeoutMs`; the handler runs the test's script. */
  async function serve(timeoutMs: number): Promise<void> {
    plugin = http({ port: 0, requestTimeoutMs: timeoutMs });
    plugin.get('/hooks', async (ctx) => {
      const hooks = (ctx as unknown as Record<symbol, RequestAbortHooks | undefined>)[REQUEST_ABORT_HOOKS];
      if (hooks === undefined) throw new Error('no hooks');
      held = hooks;
      script(hooks, calls);
      await sleep(400);
      return { done: true };
    });
    app = application().use(plugin);
    await app.start();
    baseUrl = `http://localhost:${plugin.getServer()?.port}`;
  }

  beforeEach(async () => {
    calls = [];
    held = undefined;
    script = () => {};
    await serve(150);
  });

  afterEach(async () => {
    await app.stop();
  });

  const listener = (name: string, into: () => string[]) => () => {
    into().push(name);
  };

  it('calls the one listener a request holds at its deadline, once', async () => {
    script = (hooks) => {
      expect(hooks.aborted()).toBe(false);
      hooks.onAbort(listener('a', () => calls));
    };
    const response = await fetch(`${baseUrl}/hooks`);
    expect(response.status).toBe(408);
    expect(calls).toEqual(['a']);
    expect(held?.aborted()).toBe(true);
  });

  it('calls every listener it holds at once, in the order they came, and none it gave back', async () => {
    script = (hooks) => {
      const b = listener('b', () => calls);
      hooks.onAbort(listener('a', () => calls));
      hooks.onAbort(b);
      hooks.onAbort(listener('c', () => calls));
      hooks.offAbort(b);
    };
    expect((await fetch(`${baseUrl}/hooks`)).status).toBe(408);
    expect(calls).toEqual(['a', 'c']);
  });

  it('calls none of the listeners given back, alone or after two were held at once', async () => {
    script = (hooks) => {
      const a = listener('a', () => calls);
      const b = listener('b', () => calls);
      hooks.onAbort(a);
      hooks.offAbort(a);
      hooks.onAbort(b);
      hooks.offAbort(b);
      // Two at once, then none: a later one is still called.
      hooks.onAbort(a);
      hooks.onAbort(b);
      hooks.offAbort(a);
      hooks.offAbort(b);
      hooks.onAbort(listener('c', () => calls));
    };
    expect((await fetch(`${baseUrl}/hooks`)).status).toBe(408);
    expect(calls).toEqual(['c']);
  });

  it('holds a listener added twice once, so that one removal clears it', async () => {
    script = (hooks) => {
      const a = listener('a', () => calls);
      hooks.onAbort(a);
      hooks.onAbort(a);
      hooks.offAbort(a);
      hooks.onAbort(listener('c', () => calls));
    };
    expect((await fetch(`${baseUrl}/hooks`)).status).toBe(408);
    expect(calls).toEqual(['c']);
  });

  it('calls a listener that holds the request alone once, though it gives itself back while it is called', async () => {
    script = (hooks) => {
      const own = () => {
        calls.push('own');
        hooks.offAbort(own);
      };
      hooks.onAbort(own);
    };
    expect((await fetch(`${baseUrl}/hooks`)).status).toBe(408);
    expect(calls).toEqual(['own']);
  });

  it('calls every listener it held when one gives itself back while they are called', async () => {
    script = (hooks) => {
      const own = () => {
        calls.push('own');
        hooks.offAbort(own);
      };
      hooks.onAbort(listener('a', () => calls));
      hooks.onAbort(own);
      hooks.onAbort(listener('b', () => calls));
    };
    expect((await fetch(`${baseUrl}/hooks`)).status).toBe(408);
    expect(calls).toEqual(['a', 'own', 'b']);
  });

  it('does not call, in the dispatch it joined, a listener added while the listeners are called', async () => {
    script = (hooks) => {
      hooks.onAbort(() => {
        calls.push('first');
        hooks.onAbort(listener('late', () => calls));
      });
      hooks.onAbort(listener('second', () => calls));
    };
    expect((await fetch(`${baseUrl}/hooks`)).status).toBe(408);
    expect(calls).toEqual(['first', 'second']);
  });

  it('calls each listener once when one of them throws, and still answers 408', async () => {
    script = (hooks) => {
      hooks.onAbort(() => {
        calls.push('thrower');
        throw new Error('listener failed');
      });
      hooks.onAbort(listener('after', () => calls));
    };
    expect((await fetch(`${baseUrl}/hooks`)).status).toBe(408);
    expect(calls).toEqual(['thrower', 'after']);
  });

  it('calls the listener when the client leaves, before any deadline', async () => {
    await app.stop();
    await serve(10_000);
    let left: () => void = () => {};
    const leaving = new Promise<void>((done) => {
      left = done;
    });
    script = (hooks) => {
      hooks.onAbort(() => {
        calls.push('left');
        left();
      });
    };
    const controller = new AbortController();
    const pending = fetch(`${baseUrl}/hooks`, { signal: controller.signal }).catch(() => undefined);
    for (let turn = 0; turn < 50 && held === undefined; turn++) await sleep(5);
    controller.abort();
    await pending;
    await Promise.race([leaving, sleep(1000)]);
    expect(calls).toEqual(['left']);
  });
});
