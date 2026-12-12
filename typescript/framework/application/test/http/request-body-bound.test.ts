import { afterAll, beforeAll, describe, expect, it } from 'bun:test';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { PayloadTooLargeException } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { api } from '../../src/api/api.plugin';
import { Binary } from '../../src/api/route/binary';
import { EndpointBuilder } from '../../src/api/route/endpoint';
import type { Application } from '../../src/application';
import { application } from '../../src/application';
import { CompiledRequest } from '../../src/http/compiled-route';
import { http } from '../../src/http/http.plugin';
import { buildHttpContext, markBodyLengthChecked } from '../../src/http/http-context.builder';
import type { HttpRequestContext, HttpRequestContextInternal } from '../../src/http/http-context.type';
import { HttpDispatcher } from '../../src/http/http-dispatcher';
import { HttpResponse } from '../../src/http/http-response';
import { bodyTooLarge, boundRequestBody, routeBodyLimit } from '../../src/http/request-body-bound';
import { emitRoutes, type GeneratedRoutes } from '../../src/http/route-generation';

const everyRead = {
  feature: 'typescript/http-services',
  requirement: 'request-bounds',
  check: 'every-read-of-the-request-body-is-bounded',
};

const routeLimit = {
  feature: 'typescript/http-services',
  requirement: 'request-bounds',
  check: 'a-route-sets-its-own-body-limit',
};

const generatedBound = {
  feature: 'typescript/generated-routes',
  requirement: 'inlined-protections',
  check: 'a-generated-route-bounds-its-request-body',
};

const LIMIT = 1024;

type Reader = 'formData' | 'text' | 'json' | 'arrayBuffer';

const READERS: Record<Reader, (ctx: HttpRequestContext) => Promise<number>> = {
  formData: async (ctx) => String((await ctx.req.formData()).get('title') ?? '').length,
  text: async (ctx) => (await ctx.req.text()).length,
  json: async (ctx) => JSON.stringify(await ctx.req.json()).length,
  arrayBuffer: async (ctx) => (await ctx.req.arrayBuffer()).byteLength,
};

/** A body of `size` octets of `reader`'s content type. */
function payload(reader: Reader, size: number): { body: string; contentType: string } {
  if (reader === 'formData')
    return { body: `title=${'x'.repeat(size)}`, contentType: 'application/x-www-form-urlencoded' };
  if (reader === 'json') return { body: JSON.stringify({ title: 'x'.repeat(size) }), contentType: 'application/json' };
  return { body: 'x'.repeat(size), contentType: 'text/plain' };
}

/** `body` as a stream, which the client sends chunked, with no `Content-Length`. */
function streamed(body: string): ReadableStream<Uint8Array> {
  const bytes = new TextEncoder().encode(body);
  return new ReadableStream({
    start(controller) {
      for (let i = 0; i < bytes.length; i += 256) controller.enqueue(bytes.slice(i, i + 256));
      controller.close();
    },
  });
}

async function post(url: string, reader: Reader, size: number, chunked: boolean): Promise<Response> {
  const { body, contentType } = payload(reader, size);
  return fetch(url, {
    method: 'POST',
    headers: { 'Content-Type': contentType },
    body: chunked ? streamed(body) : body,
    duplex: 'half',
  } as RequestInit);
}

type ServingPath = 'chain' | 'compiled with forms' | 'compiled with no form' | 'fast' | 'generated';

/**
 * The serving paths of a request: the server options that select each, and
 * the path the request must take, so a change of the defaults that moves a
 * serving to another path fails here rather than leaving that path untested.
 */
const SERVINGS: Record<string, { options: Parameters<typeof http>[0]; path: ServingPath; generated?: true }> = {
  // A middleware with no compiled form keeps the chain.
  'the middleware chain': { options: {}, path: 'chain' },
  // The secure defaults act on the compiled route through their forms, under the request deadline.
  'a compiled route with middleware forms and a deadline': { options: {}, path: 'compiled with forms' },
  'a compiled route with middleware forms and no deadline': {
    options: { requestTimeoutMs: 0 },
    path: 'compiled with forms',
  },
  // No form acts on the route, but the request is held to its deadline.
  'a compiled route with a deadline and no form': {
    options: { secure: false, httpMethods: false, contentNegotiation: false },
    path: 'compiled with no form',
  },
  // Neither: the fast path runs the handler at once.
  'a compiled route with no form and no deadline': {
    options: { secure: false, httpMethods: false, contentNegotiation: false, requestTimeoutMs: 0 },
    path: 'fast',
  },
  // The fast path, outside any async context.
  'a compiled route with no form, no deadline and no async context': {
    options: { secure: false, httpMethods: false, contentNegotiation: false, requestTimeoutMs: 0, asyncContext: false },
    path: 'fast',
  },
  // The routes generated for the server's shape run its forms, its deadline and its bound in their own lines.
  'a generated route with middleware forms and a deadline': { options: {}, path: 'generated', generated: true },
  'a generated route with no form and no deadline': {
    options: { secure: false, httpMethods: false, contentNegotiation: false, requestTimeoutMs: 0 },
    path: 'generated',
    generated: true,
  },
};

/**
 * The routes generated for the shape of the application `serve` builds, as
 * a build writes them, each recording that it served a request.
 */
async function generatedRoutes(
  serve: () => { app: Application; plugin: ReturnType<typeof http> },
): Promise<GeneratedRoutes> {
  const emitting = serve();
  await emitting.app.start();
  const shape = emitting.plugin.routeShape();
  await emitting.app.stop();
  if (!shape) throw new Error('the server compiled no route shape');
  const dir = mkdtempSync(join(tmpdir(), 'request-body-bound-'));
  const path = join(dir, 'routes.gen.ts');
  writeFileSync(path, emitRoutes(shape));
  let module: GeneratedRoutes;
  try {
    module = (await import(path)) as GeneratedRoutes;
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
  return {
    fingerprint: module.fingerprint,
    createRoutes: (rt) => {
      const table = module.createRoutes(rt);
      for (const methods of Object.values(table)) {
        for (const [method, route] of Object.entries(methods)) {
          methods[method] = (req, server) => {
            taken.push('generated');
            return route(req, server);
          };
        }
      }
      return table;
    },
  };
}

/** The paths requests took since the last read, recorded by the spies below. */
const taken: string[] = [];
const chainHandle = HttpDispatcher.prototype.handle;
const compiledRun = CompiledRequest.prototype.run;
const routeRun = HttpDispatcher.prototype.runRoute;

beforeAll(() => {
  HttpDispatcher.prototype.handle = function (this: HttpDispatcher, ...args: Parameters<typeof chainHandle>) {
    taken.push('chain');
    return chainHandle.apply(this, args);
  };
  CompiledRequest.prototype.run = function (this: CompiledRequest<unknown>, ...args: Parameters<typeof compiledRun>) {
    const forms = (this as unknown as { forms: readonly unknown[] }).forms;
    taken.push(forms.length > 0 ? 'compiled with forms' : 'compiled with no form');
    return compiledRun.apply(this, args);
  };
  HttpDispatcher.prototype.runRoute = function (this: HttpDispatcher, ...args: Parameters<typeof routeRun>) {
    taken.push('route');
    return routeRun.apply(this, args) as ReturnType<typeof routeRun>;
  } as typeof routeRun;
});

afterAll(() => {
  HttpDispatcher.prototype.handle = chainHandle;
  CompiledRequest.prototype.run = compiledRun;
  HttpDispatcher.prototype.runRoute = routeRun;
});

/** The path of the requests served since the last call: a compiled route that runs no CompiledRequest took the fast path. */
function pathTaken(): ServingPath | undefined {
  const paths = new Set(taken);
  taken.length = 0;
  if (paths.has('chain')) return 'chain';
  if (paths.has('generated')) return 'generated';
  if (paths.has('compiled with forms')) return 'compiled with forms';
  if (paths.has('compiled with no form')) return 'compiled with no form';
  return paths.has('route') ? 'fast' : undefined;
}

// Every path that serves a request bounds its body.
for (const [served, { options, path, generated }] of Object.entries(SERVINGS)) {
  describe(`request body bound, served by ${served}`, () => {
    let app: Application;
    let baseUrl: string;
    const ran: string[] = [];

    /** The served application, serving `routes` when given. */
    const serve = (routes?: GeneratedRoutes) => {
      const plugin = http({ port: 0, ...options, maxBodySizeBytes: LIMIT, routes: routes ?? false });
      for (const reader of Object.keys(READERS) as Reader[]) {
        plugin.post(`/${reader}`, async (ctx) => {
          ran.push(reader);
          return HttpResponse.json({ read: await READERS[reader](ctx) });
        });
      }
      plugin.post(
        '/raised',
        async (ctx) => {
          ran.push('raised');
          return HttpResponse.json({ read: (await ctx.req.text()).length });
        },
        { maxBodySizeBytes: 8 * LIMIT },
      );
      plugin.post(
        '/raised-body',
        async (ctx) => HttpResponse.json({ read: String((await ctx.body<{ title: string }>())?.title).length }),
        { maxBodySizeBytes: 8 * LIMIT },
      );
      plugin.post(
        '/lowered',
        async (ctx) => {
          ran.push('lowered');
          return HttpResponse.json({ read: (await ctx.req.text()).length });
        },
        { maxBodySizeBytes: 64 },
      );
      plugin.post('/unbounded', async (ctx) => HttpResponse.json({ read: (await ctx.req.text()).length }), {
        maxBodySizeBytes: 0,
      });
      plugin.post(
        '/unbounded-body',
        async (ctx) => HttpResponse.json({ read: String((await ctx.body<{ title: string }>())?.title).length }),
        { maxBodySizeBytes: 0 },
      );
      plugin.post('/body-twice', async (ctx) => {
        ran.push('body-twice');
        const read = async () =>
          ctx.body<{ title: string }>().then(
            (body) => body?.title.length,
            (error: unknown) => (error instanceof PayloadTooLargeException ? 413 : String(error)),
          );
        const first = await read();
        return HttpResponse.json({ first, second: await read() });
      });
      plugin.post('/stream', async (ctx) => {
        let read = 0;
        const reader = ctx.req.body?.getReader();
        while (reader) {
          // biome-ignore lint/performance/noAwaitInLoops: the test reads the body chunk by chunk
          const { done, value } = await reader.read();
          if (done) break;
          read += value.byteLength;
        }
        return HttpResponse.json({ read });
      });
      if (served === 'the middleware chain') {
        plugin.use(async function chained(_ctx, next) {
          return next();
        });
      }
      return { app: application().use(plugin), plugin };
    };

    beforeAll(async () => {
      const routes = generated ? await generatedRoutes(serve) : undefined;
      const served = serve(routes);
      app = served.app;
      await app.start();
      baseUrl = `http://localhost:${served.plugin.getServer()?.port}`;
    });

    afterAll(async () => {
      await app.stop();
    });

    it(`serves its requests on ${path === 'fast' ? 'the fast path' : `the ${path} path`}`, async () => {
      pathTaken();
      const res = await post(`${baseUrl}/text`, 'text', 32, false);
      expect(res.status).toBe(200);
      expect(pathTaken()).toBe(path);
    });

    if (generated) {
      specTest('a generated route refuses a body over its limit before its handler runs', generatedBound, async () => {
        for (const chunked of [false, true]) {
          ran.length = 0;
          pathTaken();
          // biome-ignore lint/performance/noAwaitInLoops: one request at a time
          const res = await post(`${baseUrl}/text`, 'text', 4 * LIMIT, chunked);
          expect(res.status).toBe(413);
          expect(pathTaken()).toBe('generated');
          // A body over the limit with its length is refused before the handler; streamed, at its read.
          if (!chunked) expect(ran).toEqual([]);
        }
        expect((await post(`${baseUrl}/lowered`, 'text', 512, false)).status).toBe(413);
        expect((await post(`${baseUrl}/raised`, 'text', 4 * LIMIT, true)).status).toBe(200);
      });
    }

    for (const reader of Object.keys(READERS) as Reader[]) {
      specTest(`ctx.req.${reader}() over the limit answers 413 from its Content-Length`, everyRead, async () => {
        ran.length = 0;
        const res = await post(`${baseUrl}/${reader}`, reader, 4 * LIMIT, false);
        expect(res.status).toBe(413);
        expect(await res.text()).toContain('Payload Too Large');
        // Refused before the handler ran.
        expect(ran).toEqual([]);
      });

      specTest(`ctx.req.${reader}() over the limit answers 413 without a Content-Length`, everyRead, async () => {
        const res = await post(`${baseUrl}/${reader}`, reader, 4 * LIMIT, true);
        expect(res.status).toBe(413);
        expect(await res.text()).toContain('Payload Too Large');
      });

      it(`ctx.req.${reader}() under the limit reads the body unchanged, with or without a Content-Length`, async () => {
        for (const chunked of [false, true]) {
          // biome-ignore lint/performance/noAwaitInLoops: one request at a time
          const res = await post(`${baseUrl}/${reader}`, reader, 512, chunked);
          expect(res.status).toBe(200);
          const { read } = (await res.json()) as { read: number };
          expect(read).toBeGreaterThanOrEqual(512);
        }
      });
    }

    specTest('ctx.body() over the limit answers 413, with or without a Content-Length', everyRead, async () => {
      // Over its declared length: refused before the handler runs.
      ran.length = 0;
      const declared = await post(`${baseUrl}/body-twice`, 'json', 4 * LIMIT, false);
      expect(declared.status).toBe(413);
      expect(await declared.text()).toContain('Payload Too Large');
      expect(ran).toEqual([]);
      // Chunked, with no declared length, the read fails with the 413 once the body grows past the limit.
      // The handler catches it here, and reads the body again: the second read fails with it too.
      const res = await post(`${baseUrl}/body-twice`, 'json', 4 * LIMIT, true);
      expect(res.status).toBe(200);
      expect(await res.json()).toEqual({ first: 413, second: 413 });
    });

    specTest(
      'ctx.body() under the limit reads the body once, with or without a Content-Length',
      everyRead,
      async () => {
        for (const chunked of [false, true]) {
          // biome-ignore lint/performance/noAwaitInLoops: one request at a time
          const res = await post(`${baseUrl}/body-twice`, 'json', 512, chunked);
          expect(res.status).toBe(200);
          const { first, second } = (await res.json()) as { first: unknown; second: unknown };
          expect(first).toBe(512);
          // A second read finds the body used, as a second read of the native request does.
          expect(String(second)).toContain('ERR_BODY_ALREADY_USED');
        }
      },
    );

    specTest('a stream read of ctx.req.body over the limit answers 413', everyRead, async () => {
      const res = await post(`${baseUrl}/stream`, 'text', 4 * LIMIT, true);
      expect(res.status).toBe(413);
    });

    specTest("a route's own limit raises the server's", routeLimit, async () => {
      for (const chunked of [false, true]) {
        // biome-ignore lint/performance/noAwaitInLoops: one request at a time
        const res = await post(`${baseUrl}/raised`, 'text', 4 * LIMIT, chunked);
        expect(res.status).toBe(200);
        expect(((await res.json()) as { read: number }).read).toBe(4 * LIMIT);
        const over = await post(`${baseUrl}/raised`, 'text', 16 * LIMIT, chunked);
        expect(over.status).toBe(413);
      }
      // ctx.body() takes the route's limit too.
      const res = await post(`${baseUrl}/raised-body`, 'json', 4 * LIMIT, false);
      expect(res.status).toBe(200);
      expect(((await res.json()) as { read: number }).read).toBe(4 * LIMIT);
    });

    specTest("a route's own limit lowers the server's", routeLimit, async () => {
      ran.length = 0;
      const res = await post(`${baseUrl}/lowered`, 'text', 512, false);
      expect(res.status).toBe(413);
      expect(ran).toEqual([]);
      expect((await post(`${baseUrl}/lowered`, 'text', 512, true)).status).toBe(413);
      expect((await post(`${baseUrl}/lowered`, 'text', 32, true)).status).toBe(200);
    });

    specTest('a route limit of 0 lifts the bound on that route', routeLimit, async () => {
      for (const chunked of [false, true]) {
        // biome-ignore lint/performance/noAwaitInLoops: one request at a time
        const res = await post(`${baseUrl}/unbounded`, 'text', 16 * LIMIT, chunked);
        expect(res.status).toBe(200);
        expect(((await res.json()) as { read: number }).read).toBe(16 * LIMIT);
      }
      // ctx.body() takes the lifted limit too.
      const res = await post(`${baseUrl}/unbounded-body`, 'json', 4 * LIMIT, false);
      expect(res.status).toBe(200);
      expect(((await res.json()) as { read: number }).read).toBe(4 * LIMIT);
    });
  });
}

describe('request body bound with CSRF', () => {
  it("reads a form-body token up to the route's own limit", async () => {
    const plugin = http({ port: 0, csrf: true, maxBodySizeBytes: LIMIT });
    plugin.get('/form', () => HttpResponse.json({ ok: true }));
    plugin.post('/upload', async (ctx) => HttpResponse.json({ read: (await ctx.req.formData()).has('payload') }), {
      maxBodySizeBytes: 8 * LIMIT,
    });
    const app = application().use(plugin);
    await app.start();
    try {
      const baseUrl = `http://localhost:${plugin.getServer()?.port}`;
      const token = (await fetch(`${baseUrl}/form`)).headers.get('Set-Cookie')?.match(/_csrf=([^;]+)/)?.[1];
      expect(token).toBeTruthy();
      const form = new URLSearchParams();
      form.set('_csrf', token as string);
      form.set('payload', 'x'.repeat(4 * LIMIT));
      const res = await fetch(`${baseUrl}/upload`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/x-www-form-urlencoded', Cookie: `_csrf=${token}` },
        body: form.toString(),
      });
      expect(res.status).toBe(200);
      expect(await res.json()).toEqual({ read: true });
    } finally {
      await app.stop();
    }
  });
});

describe('request body bound of a declared raw octet body', () => {
  it("takes the declared maxBytes as the route's limit, past the server's", async () => {
    const plugin = api({ autoScan: false });
    plugin.register(
      '/blob',
      new EndpointBuilder()
        .body(Binary({ mediaType: 'application/octet-stream', maxBytes: 4 * LIMIT }))
        .handle(async (ctx) => ({ read: ((await ctx.body()) as Uint8Array).byteLength })),
      'POST',
    );
    const server = http({ port: 0, maxBodySizeBytes: LIMIT });
    const app = application().use(server).use(plugin);
    await app.start();
    try {
      const url = `http://localhost:${server.getServer()?.port}/blob`;
      const headers = { 'Content-Type': 'application/octet-stream' };
      const res = await fetch(url, { method: 'POST', headers, body: new Uint8Array(2 * LIMIT) });
      expect(res.status).toBe(200);
      expect(await res.json()).toEqual({ read: 2 * LIMIT });
      const over = await fetch(url, { method: 'POST', headers, body: new Uint8Array(8 * LIMIT) });
      expect(over.status).toBe(413);
    } finally {
      await app.stop();
    }
  });

  it('refuses with the framework exception whose wire code is http.payload_too_large', () => {
    const refusal = bodyTooLarge(LIMIT);
    expect(refusal).toBeInstanceOf(PayloadTooLargeException);
    expect(refusal.getStatus()).toBe(413);
  });
});

describe('ctx.body() after the bound', () => {
  /** A context over a request that declares `declared` octets for a body of 7. */
  const context = (declared: number) => {
    const req = new Request('http://localhost/', {
      method: 'POST',
      headers: { 'content-type': 'application/json', 'content-length': String(declared) },
      body: '{"a":1}',
    });
    return buildHttpContext<HttpRequestContext>({ req, method: 'POST', url: req.url, maxBodySizeBytes: LIMIT });
  };

  it('checks the declared length itself on a context the bound did not mark', async () => {
    await expect(context(4 * LIMIT).body()).rejects.toBeInstanceOf(PayloadTooLargeException);
  });

  it('checks no length again once the bound found it within the limit', async () => {
    const ctx = context(4 * LIMIT);
    markBodyLengthChecked(ctx);
    expect(await ctx.body<{ a: number }>()).toEqual({ a: 1 });
  });

  /** A context the bound held to `LIMIT`, over a request that declares `length` for a body of 7. */
  const bounded = (length: string) => {
    const req = new Request('http://localhost/', {
      method: 'POST',
      headers: { 'content-type': 'application/json', 'content-length': length },
      body: '{"a":1}',
    });
    const ctx = buildHttpContext<HttpRequestContext>({ req, method: 'POST', url: req.url, maxBodySizeBytes: LIMIT });
    boundRequestBody(ctx as HttpRequestContextInternal, LIMIT);
    return ctx;
  };

  it('reads the body without checking its length again once the bound found it within the limit', async () => {
    expect(await bounded('7').body<{ a: number }>()).toEqual({ a: 1 });
  });

  it('checks a declared length that is not a count of octets itself, as before the bound', async () => {
    for (const length of ['', '.5', '-Infinity']) {
      const ctx = bounded(length);
      expect((ctx as HttpRequestContextInternal).__bodyRefusal).toBeUndefined();
      // biome-ignore lint/performance/noAwaitInLoops: one request at a time
      expect(await ctx.body<{ a: number }>()).toEqual({ a: 1 });
    }
  });
});

describe('routeBodyLimit', () => {
  const candidate = (maxBodySizeBytes?: number) => ({ maxBodySizeBytes }) as never;

  it("takes the server's limit for a route that sets none, and for no match", () => {
    expect(routeBodyLimit(undefined, LIMIT)).toBe(LIMIT);
    expect(routeBodyLimit([], LIMIT)).toBe(LIMIT);
    expect(routeBodyLimit([candidate()], LIMIT)).toBe(LIMIT);
  });

  it('takes the largest of several candidates, and none when one lifts it', () => {
    expect(routeBodyLimit([candidate(64), candidate()], LIMIT)).toBe(LIMIT);
    expect(routeBodyLimit([candidate(64), candidate(4 * LIMIT)], LIMIT)).toBe(4 * LIMIT);
    expect(routeBodyLimit([candidate(64), candidate(0)], LIMIT)).toBe(0);
  });
});

describe('endpoint().maxBodySize()', () => {
  it("sets the route's limit on the definition", () => {
    const definition = new EndpointBuilder().maxBodySize(20 * LIMIT).handle(() => ({ ok: true }));
    expect(definition.maxBodySizeBytes).toBe(20 * LIMIT);
    expect(new EndpointBuilder().handle(() => ({ ok: true })).maxBodySizeBytes).toBeUndefined();
  });

  it('refuses a limit that is not a byte count', () => {
    expect(() => new EndpointBuilder().maxBodySize(-1)).toThrow('maxBodySize');
    expect(() => new EndpointBuilder().maxBodySize(Number.NaN)).toThrow('maxBodySize');
  });
});
