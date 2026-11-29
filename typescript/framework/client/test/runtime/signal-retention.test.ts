import { afterAll, afterEach, beforeAll, describe, expect, it } from 'bun:test';
import { AsyncLocalStorage } from 'node:async_hooks';
import { createEnvelope } from '@putnami/application/grpc';
import { runInContext } from '@putnami/runtime';
import { ConnectTransport } from '../../src/runtime/connect-transport';
import { retryInterceptor } from '../../src/runtime/retry';
import { serviceDeadlineInterceptor } from '../../src/runtime/service-resilience';
import type { ClientRequest, ClientResponse } from '../../src/runtime/transport.type';

// Bun keeps a signal AbortSignal.any builds, listeners included, alive while
// one of its sources is alive and not aborted. A call made while a request is
// served, and that settles, aborts neither the served request's signal nor
// its own timeout: a listener on the call's signal that reaches the served
// request would keep the request alive. Each scene serves requests that make
// one call, leaves such a listener on the call's signal, and counts the
// requests a full collection leaves behind.

const SERVED = 50;
/**
 * Served requests a correct run may still see alive: the server can hold the
 * last ones a little longer, and a collection can miss a few under load. A
 * leak keeps every one of the SERVED, so this tolerance still fails a leak
 * by a wide margin.
 */
const LIVE = 10;
const encoder = new TextEncoder();

/**
 * Counts the requests still alive, collecting until the count stops falling:
 * several forced collections with a macrotask turn between each, at most ten.
 */
async function aliveAfterCollection(refs: readonly WeakRef<Request>[]): Promise<number> {
  const alive = () => refs.filter((ref) => ref.deref() !== undefined).length;
  let previous = Number.POSITIVE_INFINITY;
  let count = alive();
  for (let pass = 0; pass < 10 && (count < previous || pass < 3); pass++) {
    Bun.gc(true);
    // biome-ignore lint/performance/noAwaitInLoops: each collection lets finalizers run before the next
    await Bun.sleep(10);
    previous = count;
    count = alive();
    if (count === 0) break;
  }
  return count;
}

/**
 * Serves `SERVED` requests, each answered once `call` settles, and returns
 * how many of the served requests a full collection leaves alive.
 */
async function retainedAfterServing(call: (served: Request) => Promise<unknown>): Promise<number> {
  const served: WeakRef<Request>[] = [];
  const front = Bun.serve({
    port: 0,
    async fetch(request) {
      served.push(new WeakRef(request));
      await call(request);
      return new Response('ok');
    },
  });
  try {
    for (let i = 0; i < SERVED; i++) {
      // biome-ignore lint/performance/noAwaitInLoops: requests are served one after the other
      const response = await fetch(`http://localhost:${front.port}/`);
      expect(await response.text()).toBe('ok');
    }
    await Bun.sleep(20);
    expect(served).toHaveLength(SERVED);
    return await aliveAfterCollection(served);
  } finally {
    front.stop(true);
  }
}

/** A `next` that answers at once and leaves a listener reaching the served request on the call's signal. */
function answeringNext(served: Request) {
  return (request: ClientRequest): Promise<ClientResponse> => {
    request.signal?.addEventListener('abort', () => served.url);
    return Promise.resolve({ data: {}, status: 200, headers: new Headers() });
  };
}

/** The same, failing. */
function failingNext(served: Request) {
  return (request: ClientRequest): Promise<ClientResponse> => {
    request.signal?.addEventListener('abort', () => served.url);
    return Promise.reject(new Error('provider failed'));
  };
}

/** The same, answering a streamed body of two chunks. */
function streamingNext(served: Request) {
  return (request: ClientRequest): Promise<ClientResponse> => {
    request.signal?.addEventListener('abort', () => served.url);
    const body = new ReadableStream<Uint8Array>({
      start(controller) {
        controller.enqueue(new Uint8Array([1]));
        controller.enqueue(new Uint8Array([2]));
        controller.close();
      },
    });
    return Promise.resolve({ data: body, status: 200, headers: new Headers() });
  };
}

/** Reads a streamed answer to its end. */
async function readToEnd(response: ClientResponse): Promise<void> {
  expect(await new Response(response.data as ReadableStream<Uint8Array>).bytes()).toEqual(new Uint8Array([1, 2]));
}

const unaryRequest = (streamedResponse = false) =>
  ({
    method: 'GET',
    path: '/items',
    headers: new Headers(),
    clientOperation: { stream: 'unary', idempotency: { kind: 'idempotent' }, errors: [] },
    ...(streamedResponse ? { streamedResponse: true } : {}),
  }) as unknown as ClientRequest;

describe('request-path client signals', () => {
  it('the service deadline retains no served request once its call settles', async () => {
    const interceptor = serviceDeadlineInterceptor();
    const retained = await retainedAfterServing(
      async (served) =>
        await runInContext({ signal: served.signal }, () => interceptor(unaryRequest(), answeringNext(served))),
    );
    expect(retained).toBeLessThanOrEqual(LIVE);
  });

  it('the service deadline retains no served request once its call fails', async () => {
    const interceptor = serviceDeadlineInterceptor();
    const retained = await retainedAfterServing(
      async (served) =>
        await runInContext({ signal: served.signal }, () =>
          interceptor(unaryRequest(), failingNext(served)).then(
            () => expect.unreachable(),
            () => undefined,
          ),
        ),
    );
    expect(retained).toBeLessThanOrEqual(LIVE);
  });

  it('the service deadline retains no served request once a streamed answer is read', async () => {
    const interceptor = serviceDeadlineInterceptor();
    const retained = await retainedAfterServing(async (served) => {
      const response = await runInContext({ signal: served.signal }, () =>
        interceptor(unaryRequest(true), streamingNext(served)),
      );
      await readToEnd(response);
    });
    expect(retained).toBeLessThanOrEqual(LIVE);
  });

  it('a retry attempt retains no served request once it settles', async () => {
    const interceptor = retryInterceptor({ maxRetries: 0 }, { timeoutMs: 60_000 });
    const retained = await retainedAfterServing((served) =>
      interceptor(
        { method: 'GET', path: '/items', headers: new Headers(), signal: served.signal },
        answeringNext(served),
      ),
    );
    expect(retained).toBeLessThanOrEqual(LIVE);
  });

  it('retry attempts retain no served request once they fail', async () => {
    const interceptor = retryInterceptor({ maxRetries: 1, baseDelayMs: 1, jitter: false }, { timeoutMs: 60_000 });
    const retained = await retainedAfterServing((served) =>
      interceptor(
        { method: 'GET', path: '/items', headers: new Headers(), signal: served.signal },
        failingNext(served),
      ).then(
        () => expect.unreachable(),
        () => undefined,
      ),
    );
    expect(retained).toBeLessThanOrEqual(LIVE);
  });

  it('a retry attempt retains no served request once a streamed answer is read', async () => {
    const interceptor = retryInterceptor({ maxRetries: 0 }, { timeoutMs: 60_000 });
    const retained = await retainedAfterServing(async (served) => {
      const response = await interceptor(
        { method: 'GET', path: '/items', headers: new Headers(), signal: served.signal, streamedResponse: true },
        streamingNext(served),
      );
      await readToEnd(response);
    });
    expect(retained).toBeLessThanOrEqual(LIVE);
  });

  describe('a Connect server stream', () => {
    let backend: ReturnType<typeof Bun.serve>;
    const realFetch = globalThis.fetch;
    const servedRequest = new AsyncLocalStorage<Request>();

    beforeAll(() => {
      backend = Bun.serve({
        port: 0,
        fetch: () =>
          new Response(new Blob([createEnvelope(0x02, encoder.encode('{}')) as Uint8Array<ArrayBuffer>]), {
            headers: { 'Content-Type': 'application/connect+json', 'Connect-Protocol-Version': '1' },
          }),
      });
    });

    afterEach(() => {
      globalThis.fetch = realFetch;
    });

    afterAll(() => {
      backend.stop(true);
    });

    it('retains no served request once the stream ends', async () => {
      // The fetch the stream makes leaves a listener reaching the served request on its signal.
      globalThis.fetch = Object.assign(
        (input: RequestInfo | URL, init?: RequestInit) => {
          const served = servedRequest.getStore();
          if (served) init?.signal?.addEventListener('abort', () => served.url);
          return realFetch(input, init);
        },
        { preconnect: realFetch.preconnect },
      );
      const transport = new ConnectTransport(`http://localhost:${backend.port}`, 'test.v1');
      const retained = await retainedAfterServing((served) =>
        servedRequest.run(
          served,
          () =>
            new Promise<void>((resolve, reject) => {
              const stream = transport.stream('/test.v1.ItemsService/WatchItems', { signal: served.signal });
              stream.onComplete(() => resolve());
              stream.onError(reject);
            }),
        ),
      );
      expect(retained).toBeLessThanOrEqual(LIVE);
    });
  });
});
