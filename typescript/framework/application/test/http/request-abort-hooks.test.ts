import { afterEach, beforeEach, describe, expect, it } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { connect } from 'node:net';
import type { Application } from '../../src/application';
import { application } from '../../src/application';
import { CLIENT_SWEEP_INTERVAL_MS, clientSweep, SWEEP_PREV, SWEEP_TICK } from '../../src/http/client-sweep';
import { type RequestAbortHooks, type RequestLifetime, requestAbortHooks } from '../../src/http/http-context.builder';
import { type HttpPlugin, http } from '../../src/http/http.plugin';
import { DEADLINE_AT, DEADLINE_PREV, DEADLINE_QUEUED } from '../../src/http/request-deadlines';

/**
 * The abort hooks of a request, as a query of the database uses them; a
 * request served with no deadline has them too, with the client alone to end
 * it: a request holds its one listener in a slot of its own, and a
 * set once it holds two at once. The deadline and the client leaving call
 * every listener the request still holds, once, in the order they came.
 * The client leaving reaches them through the shared client sweep while the
 * request held them for less than one sweep interval, and through one
 * listener on `req.signal` afterwards. The sweep follows the requests of a
 * server some plugin declared it follows (`followsRequests`), as the SQL
 * layer does; a server with neither a deadline nor such a plugin builds no
 * follower, and a listener added anyway listens to `req.signal` at once.
 */

const sleep = (ms: number) => new Promise((done) => setTimeout(done, ms));

type Script = (hooks: RequestAbortHooks, calls: string[], req: Request) => void;

describe('the abort hooks of a request', () => {
  let app: Application;
  let plugin: HttpPlugin;
  let baseUrl: string;
  let script: Script;
  let calls: string[];
  let held: RequestAbortHooks | undefined;
  /** The context of the request the handler last served. */
  let heldContext: object | undefined;
  /** What the handler awaits once its script ran, before it answers. */
  let hold: () => Promise<unknown>;
  /** Ends a handler that awaits {@link handlerReleased}. */
  let releaseHandler: () => void;
  let handlerReleased: Promise<void>;

  /**
   * Serves `/hooks` with a request deadline of `timeoutMs`; the handler runs
   * the test's script. `followed`: a plugin declares that it follows the
   * requests, as `sql()` does.
   */
  async function serve(timeoutMs: number, followed = true): Promise<void> {
    plugin = http({ port: 0, requestTimeoutMs: timeoutMs });
    plugin.get('/hooks', async (ctx) => {
      const hooks = requestAbortHooks(ctx);
      if (hooks === undefined) throw new Error('no hooks');
      held = hooks;
      heldContext = ctx;
      script(hooks, calls, ctx.req);
      await hold();
      return { done: true };
    });
    app = application().use(plugin);
    const follower = { name: 'follower', followsRequests: () => true };
    if (followed) app.use(follower);
    await app.start();
    baseUrl = `http://localhost:${plugin.getServer()?.port}`;
  }

  beforeEach(async () => {
    calls = [];
    held = undefined;
    script = () => {};
    hold = () => sleep(400);
    handlerReleased = new Promise<void>((done) => {
      releaseHandler = done;
    });
    await serve(150);
  });

  afterEach(async () => {
    releaseHandler();
    await app.stop();
  });

  /** Counts the abort listeners added to `req.signal` from now on, and tells `onAdded` of each. */
  function countSignalListeners(req: Request, onAdded: () => void = () => {}): { added: number } {
    const count = { added: 0 };
    const signal = req.signal;
    const add = signal.addEventListener.bind(signal);
    signal.addEventListener = ((type: string, ...rest: unknown[]) => {
      if (type === 'abort') {
        count.added++;
        onAdded();
      }
      return (add as (...args: unknown[]) => void)(type, ...rest);
    }) as typeof signal.addEventListener;
    return count;
  }

  /** Counts the reads of `req.signal` from now on: Bun builds the signal on the first one. */
  function countSignalReads(req: Request): { reads: number } {
    const count = { reads: 0 };
    const read = Object.getOwnPropertyDescriptor(Request.prototype, 'signal')?.get;
    if (read === undefined) throw new Error('Request.prototype.signal is not a getter');
    Object.defineProperty(req, 'signal', {
      get() {
        count.reads++;
        return read.call(req);
      },
    });
    return count;
  }

  /** Sends one request on a raw socket and closes it at once: the client leaves while the request runs. */
  function sendAndLeave(path: string): void {
    const socket = connect(Number(new URL(baseUrl).port), '127.0.0.1', () => {
      socket.end(`GET ${path} HTTP/1.1\r\nHost: localhost\r\n\r\n`, () => socket.destroy());
    });
    socket.on('error', () => {});
  }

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

  it('adds no listener to the client signal for a listener given back within a sweep interval', async () => {
    let count: { added: number } = { added: 0 };
    script = (hooks, _calls, req) => {
      count = countSignalListeners(req);
      for (let statement = 0; statement < 3; statement++) {
        const own = listener('own', () => calls);
        hooks.onAbort(own);
        hooks.offAbort(own);
      }
    };
    await app.stop();
    await serve(10_000);
    expect((await fetch(`${baseUrl}/hooks`)).status).toBe(200);
    expect(count.added).toBe(0);
    expect(calls).toEqual([]);
    expect(clientSweep.size).toBe(0);
  });

  it('calls the listener through the sweep when the client leaves within its first interval', async () => {
    await app.stop();
    await serve(10_000);
    let count: { added: number } = { added: 0 };
    let addedAtCall = -1;
    let left: () => void = () => {};
    const leaving = new Promise<void>((done) => {
      left = done;
    });
    script = (hooks, _calls, req) => {
      count = countSignalListeners(req);
      hooks.onAbort(() => {
        addedAtCall = count.added;
        calls.push('left');
        left();
      });
    };
    sendAndLeave('/hooks');
    await Promise.race([leaving, sleep(1000)]);
    expect(calls).toEqual(['left']);
    expect(addedAtCall).toBe(0);
    expect(clientSweep.size).toBe(0);
  });

  it('listens to the client signal once a listener outlived a sweep interval, and once only', async () => {
    await app.stop();
    await serve(10_000);
    let count: { added: number } = { added: 0 };
    let hooksHeld: RequestAbortHooks | undefined;
    let left: () => void = () => {};
    const leaving = new Promise<void>((done) => {
      left = done;
    });
    let listened: () => void = () => {};
    const listening = new Promise<void>((done) => {
      listened = done;
    });
    script = (hooks, _calls, req) => {
      count = countSignalListeners(req, listened);
      hooksHeld = hooks;
      hooks.onAbort(listener('first', () => calls));
    };
    // The handler holds its request until the test ends, whatever the load:
    // the client leaves while it runs.
    hold = () => handlerReleased;
    const controller = new AbortController();
    const pending = fetch(`${baseUrl}/hooks`, { signal: controller.signal }).catch(() => undefined);
    // Wait on events, not delays: the sweep hands the request to a listener
    // on its client's signal once the listener outlived a sweep interval.
    await listening;
    // A few more intervals: the request still listens once only.
    await sleep(CLIENT_SWEEP_INTERVAL_MS * 4);
    expect(count.added).toBe(1);
    expect(clientSweep.size).toBe(0);
    // A later listener rides the listener the request holds: none more, no sweep.
    hooksHeld?.onAbort(() => {
      calls.push('second');
      left();
    });
    expect(clientSweep.size).toBe(0);
    controller.abort();
    await pending;
    await leaving;
    expect(calls).toEqual(['first', 'second']);
    expect(count.added).toBe(1);
  });

  it('goes back on the sweep for its next listener when it could not listen to the client signal', async () => {
    await app.stop();
    await serve(10_000);
    let refused = 0;
    let left: () => void = () => {};
    const leaving = new Promise<void>((done) => {
      left = done;
    });
    script = (hooks, _calls, req) => {
      const signal = req.signal;
      const add = signal.addEventListener.bind(signal);
      signal.addEventListener = ((type: string, ...rest: unknown[]) => {
        if (type !== 'abort') return (add as (...args: unknown[]) => void)(type, ...rest);
        refused++;
        throw new Error('listener refused');
      }) as typeof signal.addEventListener;
      hooks.onAbort(listener('first', () => calls));
    };
    const controller = new AbortController();
    const pending = fetch(`${baseUrl}/hooks`, { signal: controller.signal }).catch(() => undefined);
    for (let turn = 0; turn < 100 && refused === 0; turn++) await sleep(5);
    // The sweep tried to hand the request to a listener, which failed, and dropped it.
    expect(refused).toBe(1);
    expect(clientSweep.size).toBe(0);
    // The request does not count as listening: its next listener puts it back on the sweep.
    held?.onAbort(() => {
      calls.push('second');
      left();
    });
    expect(clientSweep.size).toBe(1);
    controller.abort();
    await pending;
    await Promise.race([leaving, sleep(1000)]);
    expect(calls).toEqual(['first', 'second']);
  });

  it('gives a request served with no deadline hooks that follow its client through the sweep', async () => {
    await app.stop();
    await serve(0);
    let count: { added: number } = { added: 0 };
    let addedAtCall = -1;
    let left: () => void = () => {};
    const leaving = new Promise<void>((done) => {
      left = done;
    });
    script = (hooks, _calls, req) => {
      count = countSignalListeners(req);
      expect(hooks.aborted()).toBe(false);
      hooks.onAbort(() => {
        addedAtCall = count.added;
        calls.push(hooks.aborted() ? 'left' : 'not left');
        left();
      });
    };
    sendAndLeave('/hooks');
    await Promise.race([leaving, sleep(1000)]);
    expect(calls).toEqual(['left']);
    expect(addedAtCall).toBe(0);
    expect(clientSweep.size).toBe(0);
  });

  it('adds no listener to the client signal of a request with no deadline for a listener given back within a sweep interval', async () => {
    let count: { added: number } = { added: 0 };
    script = (hooks, _calls, req) => {
      count = countSignalListeners(req);
      for (let statement = 0; statement < 3; statement++) {
        const own = listener('own', () => calls);
        hooks.onAbort(own);
        hooks.offAbort(own);
      }
    };
    await app.stop();
    await serve(0);
    expect((await fetch(`${baseUrl}/hooks`)).status).toBe(200);
    expect(count.added).toBe(0);
    expect(calls).toEqual([]);
    expect(clientSweep.size).toBe(0);
  });

  it('does not read the client signal to tell whether a request ended, and sees a client that left through the sweep', async () => {
    await app.stop();
    await serve(0);
    let count: { reads: number } = { reads: 0 };
    let readsBeforeListener = -1;
    const seen: boolean[] = [];
    let left: () => void = () => {};
    const leaving = new Promise<void>((done) => {
      left = done;
    });
    script = (_hooks, _calls, req) => {
      count = countSignalReads(req);
    };
    hold = async () => {
      // The client is gone by now: the hooks do not read its signal to tell.
      await sleep(50);
      const hooks = held as RequestAbortHooks;
      seen.push(hooks.aborted());
      readsBeforeListener = count.reads;
      hooks.onAbort(() => {
        seen.push(hooks.aborted());
        left();
      });
      await Promise.race([leaving, sleep(1000)]);
    };
    sendAndLeave('/hooks');
    await Promise.race([leaving, sleep(1000)]);
    expect(readsBeforeListener).toBe(0);
    expect(seen).toEqual([false, true]);
  });

  it('tells at once that the client left once the request built its signal', async () => {
    await app.stop();
    await serve(10_000);
    const seen: boolean[] = [];
    let looked: () => void = () => {};
    const looking = new Promise<void>((done) => {
      looked = done;
    });
    script = (hooks) => {
      (hooks as unknown as RequestLifetime).signal();
    };
    hold = async () => {
      await sleep(50);
      seen.push((held as RequestAbortHooks).aborted());
      looked();
    };
    sendAndLeave('/hooks');
    await Promise.race([looking, sleep(1000)]);
    expect(seen).toEqual([true]);
  });
  specTest(
    'builds no client follower for a request of a server nothing follows, and listens to its client once a listener comes',
    {
      feature: 'typescript/http-services',
      requirement: 'switched-off-feature-costs-nothing',
      check: 'a-request-nothing-follows-carries-no-client-follower',
    },
    async () => {
      await app.stop();
      await serve(0, false);
      let count: { added: number } = { added: 0 };
      let own: PropertyKey[] = [];
      let addedAtOnAbort = -1;
      let left: () => void = () => {};
      const leaving = new Promise<void>((done) => {
        left = done;
      });
      script = (hooks, _calls, req) => {
        count = countSignalListeners(req);
        own = Reflect.ownKeys(heldContext as object);
        hooks.onAbort(() => {
          calls.push(hooks.aborted() ? 'left' : 'not left');
          left();
        });
        addedAtOnAbort = count.added;
      };
      sendAndLeave('/hooks');
      await Promise.race([leaving, sleep(1000)]);
      // No field of the client sweep on the context, and no deadline state.
      expect(own).not.toContain(SWEEP_TICK);
      expect(own).not.toContain(SWEEP_PREV);
      expect(own).not.toContain(DEADLINE_AT);
      expect(own).not.toContain(DEADLINE_QUEUED);
      // The listener listens to the client's signal at once, never through the sweep.
      expect(addedAtOnAbort).toBe(1);
      expect(clientSweep.size).toBe(0);
      expect(calls).toEqual(['left']);
    },
  );

  specTest(
    'builds no deadline state for a request of a server without a request deadline',
    {
      feature: 'typescript/http-services',
      requirement: 'switched-off-feature-costs-nothing',
      check: 'a-request-without-deadline-carries-no-deadline-state',
    },
    async () => {
      await app.stop();
      await serve(0);
      let own: PropertyKey[] = [];
      script = () => {
        own = Reflect.ownKeys(heldContext as object);
      };
      hold = async () => {};
      expect((await fetch(`${baseUrl}/hooks`)).status).toBe(200);
      // The client sweep's entry, which a plugin that follows the requests needs.
      expect(own).toContain(SWEEP_TICK);
      // No deadline: no entry in the deadline queue and no answer it settles.
      expect(own).not.toContain(DEADLINE_AT);
      expect(own).not.toContain(DEADLINE_PREV);
      expect(own).not.toContain(DEADLINE_QUEUED);
      expect((heldContext as { deadlineAt?: number }).deadlineAt).toBeUndefined();
    },
  );

  it('builds the deadline state for a request of a server with a request deadline', async () => {
    let own: PropertyKey[] = [];
    script = () => {
      own = Reflect.ownKeys(heldContext as object);
    };
    hold = async () => {};
    expect((await fetch(`${baseUrl}/hooks`)).status).toBe(200);
    expect(own).toContain(SWEEP_TICK);
    expect(own).toContain(DEADLINE_AT);
    expect(own).toContain(DEADLINE_QUEUED);
  });

  it('calls a listener added once the client left, on a request nothing follows', async () => {
    await app.stop();
    await serve(0, false);
    const seen: string[] = [];
    let called: () => void = () => {};
    const calling = new Promise<void>((done) => {
      called = done;
    });
    hold = async () => {
      // The client is gone by now, and nothing listened to it yet.
      for (let turn = 0; turn < 100 && !(heldContext as { req: Request }).req.signal.aborted; turn++) {
        await sleep(5);
      }
      // The client left before the listener came: it is called in a microtask, not at once.
      expect((heldContext as { req: Request }).req.signal.aborted).toBe(true);
      (held as RequestAbortHooks).onAbort(() => {
        seen.push('late');
        called();
      });
      seen.push('added');
      await Promise.race([calling, sleep(1000)]);
    };
    sendAndLeave('/hooks');
    await Promise.race([calling, sleep(1000)]);
    expect(seen).toEqual(['added', 'late']);
  });

  it('removes a listener of a request nothing follows, which then is not called', async () => {
    await app.stop();
    await serve(0, false);
    let left: () => void = () => {};
    const leaving = new Promise<void>((done) => {
      left = done;
    });
    script = (hooks) => {
      const gone = listener('gone', () => calls);
      hooks.onAbort(gone);
      hooks.offAbort(gone);
      hooks.onAbort(() => {
        calls.push('kept');
        left();
      });
    };
    sendAndLeave('/hooks');
    await Promise.race([leaving, sleep(1000)]);
    expect(calls).toEqual(['kept']);
  });
});
