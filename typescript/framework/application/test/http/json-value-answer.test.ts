import { afterEach, describe, expect, it } from 'bun:test';
import { tryContext } from '@putnami/runtime';
import { api } from '../../src/api';
import { endpoint } from '../../src/api/route/endpoint';
import { application } from '../../src/application';
import { HttpPlugin, http } from '../../src/http/http.plugin';
import type { HttpRequestContextInternal } from '../../src/http/http-context.type';
import { HttpResponse } from '../../src/http/http-response';
import { logger } from '../../src/http/logger.plugin';
import { middlewareFromForm } from '../../src/http/middleware-form';
import { JSON_HEADERS, jsonResponse, sharedInit } from '../../src/http/response-init';

const sleep = (ms: number) => new Promise((done) => setTimeout(done, ms));

type BunHandler = (req: Request, server: unknown) => Response | Promise<Response>;

/** The requests `call` handed a route: the requests under test of {@link countBuilt}. */
const called = new WeakSet<Request>();

/** Starts `plugin` and keeps the routes table it handed Bun, to call a compiled route as Bun would. */
async function startCapturing(plugin: HttpPlugin, ...modules: Parameters<ReturnType<typeof application>['use']>[0][]) {
  const prototype = HttpPlugin.prototype as unknown as { buildNativeRoutes: (...args: unknown[]) => unknown };
  const build = prototype.buildNativeRoutes;
  let routes: Record<string, Record<string, BunHandler>> = {};
  prototype.buildNativeRoutes = function (this: unknown, ...args: unknown[]) {
    const built = build.apply(this, args) as typeof routes | undefined;
    routes = built ?? {};
    return built;
  };
  let app = application().use(plugin);
  for (const module of modules) app = app.use(module);
  try {
    await app.start();
  } finally {
    prototype.buildNativeRoutes = build;
  }
  const server = plugin.getServer();
  const base = `http://localhost:${server?.port}`;
  return {
    app,
    async call(
      method: string,
      pattern: string,
      path: string,
      init?: RequestInit,
      params?: Record<string, string>,
    ): Promise<Response> {
      const handler = routes[pattern]?.[method];
      if (!handler) throw new Error(`no native route ${method} ${pattern}`);
      const req = new Request(`${base}${path}`, { method, ...init });
      if (params) (req as Request & { params: Record<string, string> }).params = params;
      called.add(req);
      return handler(req, server);
    },
  };
}

/**
 * Counts the `HttpResponse`s turned into a native `Response` while `run`
 * runs, and the JSON ones made: a native answer makes neither. Only those of
 * a request `call` handed a route count: one made in that request's context,
 * and its turning into a `Response`, wherever that runs. What another test's
 * server still answers in the window, its 408 included, is not counted.
 */
async function countBuilt<T>(run: () => Promise<T>): Promise<{ result: T; built: number; made: number }> {
  const get = HttpResponse.prototype.get;
  const json = HttpResponse.json;
  const ours = new WeakSet<HttpResponse>();
  let built = 0;
  let made = 0;
  const underTest = () => {
    const req = tryContext<{ req?: Request }>()?.req;
    return req !== undefined && called.has(req);
  };
  HttpResponse.prototype.get = function (this: HttpResponse) {
    if (ours.has(this) || underTest()) built++;
    return get.call(this);
  };
  HttpResponse.json = (data, init) => {
    const response = json.call(HttpResponse, data, init);
    if (underTest()) {
      made++;
      ours.add(response);
    }
    return response;
  };
  try {
    return { result: await run(), built, made };
  } finally {
    HttpResponse.prototype.get = get;
    HttpResponse.json = json;
  }
}

/** The options of the request-cpu bench's `bare` server: nothing acts on a route's answer. */
const BARE = {
  port: 0,
  secure: false,
  httpMethods: false,
  maxBodySizeBytes: 0,
  requestTimeoutMs: 0,
  contentNegotiation: false,
} as const;

describe('sharedInit', () => {
  it('shares one frozen init per header set and status, with its status text', () => {
    const ok = sharedInit(JSON_HEADERS, 200);
    expect(sharedInit(JSON_HEADERS, 200)).toBe(ok);
    expect(Object.isFrozen(ok)).toBe(true);
    expect(ok.status).toBe(200);
    expect(ok.statusText).toBe('Ok');
    expect(ok.headers).toBe(JSON_HEADERS);

    const created = sharedInit(JSON_HEADERS, 201);
    expect(created).not.toBe(ok);
    expect(created.statusText).toBe('Created');

    const other = new Headers([['Content-Type', 'text/plain']]);
    expect(sharedInit(other, 200)).not.toBe(ok);
    expect(sharedInit(other, 200).headers).toBe(other);
  });

  it('builds an init of its own for a status it keeps none for', () => {
    expect(sharedInit(JSON_HEADERS, 1000)).not.toBe(sharedInit(JSON_HEADERS, 1000));
    expect(Object.isFrozen(sharedInit(JSON_HEADERS, 1000))).toBe(false);
  });

  it('keeps a header set on one answer from reaching the next', async () => {
    const first = jsonResponse({ n: 1 }, 200);
    first.headers.set('X-Late', '1');
    const next = jsonResponse({ n: 2 }, 200);
    expect(next.headers.get('x-late')).toBeNull();
    expect([...next.headers.keys()]).toEqual(['content-type']);
    expect(JSON_HEADERS.get('x-late')).toBeNull();
    expect(await next.json()).toEqual({ n: 2 });
  });
});

describe('HttpResponse built with a shared init', () => {
  it('answers the status of its init and its status text', () => {
    const created = HttpResponse.json({ id: 1 }, { status: 201 }).get();
    expect(created.status).toBe(201);
    expect(created.statusText).toBe('Created');
    expect(created.headers.get('content-type')).toBe('application/json');
    const ok = HttpResponse.json({ id: 1 }).get();
    expect(ok.status).toBe(200);
    expect(ok.statusText).toBe('Ok');
  });
});

describe('a compiled route that answers a JSON value', () => {
  let stop: (() => Promise<void>) | undefined;
  afterEach(async () => {
    await stop?.();
    stop = undefined;
  });

  it('answers with Response.json and no HttpResponse when nothing acts on the answer', async () => {
    const plugin = http(BARE);
    plugin.get('/items/[id]', (ctx) => ({ id: ctx.params?.['id'] }));
    plugin.get('/later', async () => [1, 2]);
    // A number answers JSON too, though a typed handler returns none.
    plugin.get('/count', (() => 3) as never);
    plugin.get('/wrapped', () => HttpResponse.json({ wrapped: true }, { status: 202 }));
    const served = await startCapturing(plugin);
    stop = () => served.app.stop();

    const sync = await countBuilt(() => served.call('GET', '/items/:id', '/items/7', undefined, { id: '7' }));
    expect(sync.built).toBe(0);
    expect(sync.made).toBe(0);
    expect(sync.result.status).toBe(200);
    expect(sync.result.statusText).toBe('Ok');
    expect(sync.result.headers.get('content-type')).toBe('application/json');
    expect(await sync.result.json()).toEqual({ id: '7' });

    const later = await countBuilt(() => served.call('GET', '/later', '/later'));
    expect(later.built).toBe(0);
    expect(later.made).toBe(0);
    expect(await later.result.json()).toEqual([1, 2]);

    const count = await countBuilt(() => served.call('GET', '/count', '/count'));
    expect(count.built).toBe(0);
    expect(await count.result.text()).toBe('3');

    // A handler that answers an HttpResponse keeps it.
    const wrapped = await countBuilt(() => served.call('GET', '/wrapped', '/wrapped'));
    expect(wrapped.built).toBe(1);
    expect(wrapped.result.status).toBe(202);
    expect(await wrapped.result.json()).toEqual({ wrapped: true });
  });

  it('answers an endpoint value natively, and its empty answer with the route status', async () => {
    const plugin = http(BARE);
    const served = await startCapturing(
      plugin,
      api({ autoScan: false })
        .register(
          'things',
          endpoint().handle(() => ({ things: [] })),
          'GET',
        )
        .register(
          'things',
          endpoint().handle(() => undefined),
          'DELETE',
        ),
    );
    stop = () => served.app.stop();

    const value = await countBuilt(() => served.call('GET', '/things', '/things'));
    expect(value.built).toBe(0);
    expect(value.made).toBe(0);
    expect(value.result.status).toBe(200);
    expect(await value.result.json()).toEqual({ things: [] });

    const empty = await countBuilt(() => served.call('DELETE', '/things', '/things'));
    expect(empty.built).toBe(1);
    expect(empty.result.status).toBe(204);
  });

  it('answers a value JSON cannot serialize with the error answer, as before', async () => {
    const plugin = http(BARE);
    plugin.get('/cyclic', () => {
      const cyclic: Record<string, unknown> = {};
      cyclic['self'] = cyclic;
      return cyclic;
    });
    const served = await startCapturing(plugin);
    stop = () => served.app.stop();
    const res = await served.call('GET', '/cyclic', '/cyclic');
    expect(res.status).toBe(500);
  });

  it('keeps the HttpResponse when a callback changes the answer', async () => {
    const plugin = http(BARE);
    plugin.get('/cookie', (ctx) => {
      const internal = ctx as HttpRequestContextInternal;
      internal.__callbacks ??= [];
      internal.__callbacks.push((response) => response.pushHeader('Set-Cookie', 'a=1'));
      return { ok: true };
    });
    const served = await startCapturing(plugin);
    stop = () => served.app.stop();
    const res = await countBuilt(() => served.call('GET', '/cookie', '/cookie'));
    expect(res.built).toBe(1);
    expect(res.result.headers.get('set-cookie')).toBe('a=1');
    expect(await res.result.json()).toEqual({ ok: true });
  });

  it('keeps the HttpResponse when a middleware form leaves with the answer', async () => {
    const plugin = http({ ...BARE, secure: true });
    plugin.get('/secured', () => ({ ok: true }));
    const served = await startCapturing(plugin);
    stop = () => served.app.stop();
    const res = await countBuilt(() => served.call('GET', '/secured', '/secured'));
    expect(res.built).toBe(1);
    expect(res.result.headers.get('x-content-type-options')).toBe('nosniff');
    expect(res.result.headers.get('content-type')).toBe('application/json');
  });

  it('keeps the HttpResponse when the logger leaves with the answer', async () => {
    const plugin = http(BARE);
    plugin.get('/logged', () => ({ ok: true }));
    const served = await startCapturing(plugin, logger());
    stop = () => served.app.stop();
    const res = await countBuilt(() => served.call('GET', '/logged', '/logged'));
    expect(res.built).toBe(1);
    expect(await res.result.json()).toEqual({ ok: true });
  });

  it('answers natively on a server a plugin follows requests on, with no deadline', async () => {
    const plugin = http(BARE);
    plugin.get('/followed', () => ({ ok: true }));
    const served = await startCapturing(plugin, { name: 'follower', followsRequests: () => true } as never);
    stop = () => served.app.stop();
    const res = await countBuilt(() => served.call('GET', '/followed', '/followed'));
    expect(res.built).toBe(0);
    expect(res.result.status).toBe(200);
    expect(await res.result.json()).toEqual({ ok: true });
  });

  it('answers natively through a form that only enters', async () => {
    const plugin = http(BARE);
    let entered = 0;
    plugin.use(
      middlewareFromForm({
        enter: () => {
          entered++;
          return undefined;
        },
      }),
    );
    plugin.get('/entered', () => ({ ok: true }));
    const served = await startCapturing(plugin);
    stop = () => served.app.stop();
    const res = await countBuilt(() => served.call('GET', '/entered', '/entered'));
    expect(entered).toBe(1);
    expect(res.built).toBe(0);
    expect(await res.result.json()).toEqual({ ok: true });
  });

  it('answers the HttpResponse a form of another copy of the framework answers', async () => {
    // Another copy's HttpResponse: not an instance of this one, and no native Response.
    class ForeignResponse {
      get(): Response {
        return new Response('not ready', { status: 503 });
      }
    }
    const plugin = http(BARE);
    plugin.use(middlewareFromForm({ answer: () => new ForeignResponse() as unknown as HttpResponse }));
    plugin.get('/ready', () => ({ ok: true }));
    const served = await startCapturing(plugin);
    stop = () => served.app.stop();
    const res = await served.call('GET', '/ready', '/ready');
    expect(res.status).toBe(503);
    expect(await res.text()).toBe('not ready');
  });

  it('answers natively through the forms of a route held to its deadline', async () => {
    // A deadline no request of this test reaches, even on a loaded runner.
    const plugin = http({ ...BARE, requestTimeoutMs: 10_000 });
    plugin.get('/now', () => ({ at: 'now' }));
    plugin.get('/soon', async () => {
      await sleep(5);
      return { at: 'soon' };
    });
    const served = await startCapturing(plugin);
    stop = () => served.app.stop();

    const now = await countBuilt(() => served.call('GET', '/now', '/now'));
    expect(now.result.status).toBe(200);
    expect(now.built + now.made).toBe(0);
    expect(await now.result.json()).toEqual({ at: 'now' });

    const soon = await countBuilt(() => served.call('GET', '/soon', '/soon'));
    expect(soon.result.status).toBe(200);
    expect(soon.built + soon.made).toBe(0);
    expect(await soon.result.json()).toEqual({ at: 'soon' });
  });

  it('answers 408 past the deadline, whatever the handler gives after', async () => {
    const plugin = http({ ...BARE, requestTimeoutMs: 100 });
    let release: (() => void) | undefined;
    plugin.get('/late', async () => {
      // Held until the test releases it, past its 408.
      await new Promise<void>((resolve) => {
        release = resolve;
      });
      return { at: 'late' };
    });
    const served = await startCapturing(plugin);
    stop = () => served.app.stop();

    const late = await served.call('GET', '/late', '/late');
    expect(late.status).toBe(408);
    expect(await late.json()).toEqual({ error: 'Request Timeout', statusCode: 408 });
    release?.();
  });

  it('negotiates as before: JSON natively for a JSON Accept, another type through HttpResponse', async () => {
    const plugin = http({ ...BARE, contentNegotiation: true });
    plugin.get('/doc', () => ({ name: 'a' }));
    const served = await startCapturing(plugin);
    stop = () => served.app.stop();

    for (const accept of [undefined, '*/*', 'application/json']) {
      const res = await countBuilt(() =>
        served.call('GET', '/doc', '/doc', accept ? { headers: { Accept: accept } } : undefined),
      );
      expect(res.built).toBe(0);
      expect(res.result.headers.get('content-type')).toBe('application/json');
      expect(await res.result.json()).toEqual({ name: 'a' });
    }

    const yaml = await countBuilt(() =>
      served.call('GET', '/doc', '/doc', { headers: { Accept: 'application/yaml' } }),
    );
    expect(yaml.built).toBe(1);
    expect(yaml.result.headers.get('content-type')).toContain('yaml');
  });
});
