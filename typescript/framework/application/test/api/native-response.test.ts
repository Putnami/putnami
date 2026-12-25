import { afterEach, describe, expect } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { api } from '../../src/api/api.plugin';
import { endpoint } from '../../src/api/route/endpoint';
import { type Application, application } from '../../src/application';
import { http } from '../../src/http/http.plugin';
import { HttpResponse } from '../../src/http/http-response';

const spec = {
  feature: 'typescript/native-responses',
  requirement: 'returned-response-answers-as-returned',
  check: 'a-returned-response-answers-as-returned',
};

const encoder = new TextEncoder();

/**
 * A streamed `Response`, as the AI SDK's `toUIMessageStreamResponse()` gives:
 * its second event is written only once `release` is called, so a client
 * that reads the first event before releasing proves the body streams.
 */
function streamedResponse(): { response: Response; release: () => void } {
  let release!: () => void;
  const released = new Promise<void>((resolve) => {
    release = resolve;
  });
  const body = new ReadableStream<Uint8Array>({
    async start(controller) {
      controller.enqueue(encoder.encode('data: first\n\n'));
      await released;
      controller.enqueue(encoder.encode('data: second\n\n'));
      controller.close();
    },
  });
  const headers = new Headers({ 'Content-Type': 'text/event-stream', 'X-Stream-Id': 'abc' });
  headers.append('Set-Cookie', 'a=1');
  headers.append('Set-Cookie', 'b=2');
  return { response: new Response(body, { status: 201, headers }), release };
}

async function expectStreamedAsReturned(
  url: string,
  init: RequestInit | undefined,
  release: () => void,
  contentType = 'text/event-stream',
) {
  const res = await fetch(url, init);
  expect(res.status).toBe(201);
  expect(res.headers.get('content-type')).toBe(contentType);
  expect(res.headers.get('x-stream-id')).toBe('abc');
  expect(res.headers.getSetCookie()).toEqual(['a=1', 'b=2']);
  const reader = (res.body as ReadableStream<Uint8Array>).getReader();
  const decoder = new TextDecoder();
  // The first event arrives while the handler's stream still holds the second.
  const first = await reader.read();
  expect(decoder.decode(first.value)).toBe('data: first\n\n');
  release();
  let rest = '';
  for (let chunk = await reader.read(); !chunk.done; chunk = await reader.read()) {
    rest += decoder.decode(chunk.value, { stream: true });
  }
  expect(rest).toBe('data: second\n\n');
  return res;
}

describe('an endpoint that returns a fetch Response', () => {
  let app: Application | undefined;

  afterEach(async () => {
    await app?.stop();
    app = undefined;
  });

  async function serve(register: (plugin: ReturnType<typeof api>) => void, options: Parameters<typeof http>[0] = {}) {
    const httpPlugin = http({ port: 0, ...options });
    const plugin = api({ autoScan: false });
    register(plugin);
    app = application().use(httpPlugin).use(plugin);
    await app.start();
    return `http://localhost:${httpPlugin.getServer()?.port}`;
  }

  specTest('answers its status, headers and streamed body as returned', spec, async () => {
    const streams: { release: () => void }[] = [];
    const next = () => {
      const stream = streamedResponse();
      streams.push(stream);
      return stream.response;
    };
    const baseUrl = await serve((plugin) => {
      plugin.register('/simple', { default: endpoint(() => next()) }, 'GET');
      plugin.register(
        '/validated',
        {
          default: endpoint()
            .query({})
            .handle(async () => next()),
        },
        'GET',
      );
      // A declared response runs the handler inside the response check, which skips a Response.
      plugin.register(
        '/declared',
        {
          default: endpoint()
            .returns({ id: String })
            .handle(async () => next() as never),
        },
        'GET',
      );
    });

    await expectStreamedAsReturned(`${baseUrl}/simple`, undefined, () => streams[0].release());
    await expectStreamedAsReturned(`${baseUrl}/validated?x=1`, undefined, () => streams[1].release());
    await expectStreamedAsReturned(`${baseUrl}/declared`, undefined, () => streams[2].release());
  });

  specTest('answers one it throws, with or without a middleware of its own', spec, async () => {
    const taken = () => new Response('taken', { status: 409, headers: { 'X-Kept': '1' } });
    const baseUrl = await serve((plugin) => {
      plugin.register(
        '/sync',
        {
          default: endpoint(() => {
            throw taken();
          }),
        },
        'GET',
      );
      plugin.register(
        '/used',
        {
          default: endpoint()
            .use((_ctx, next) => next())
            .handle(async () => {
              throw taken();
            }),
        },
        'GET',
      );
    });
    for (const path of ['/sync', '/used']) {
      const res = await fetch(`${baseUrl}${path}`);
      expect(res.status).toBe(409);
      expect(res.headers.get('x-kept')).toBe('1');
      expect(await res.text()).toBe('taken');
    }
  });

  specTest('a streamed body streams under compression', spec, async () => {
    let stream: ReturnType<typeof streamedResponse> | undefined;
    const baseUrl = await serve(
      (plugin) => {
        plugin.register(
          '/compressed',
          {
            default: endpoint(() => {
              stream = streamedResponse();
              // A type compression compresses: buffering it whole would hold the first event back.
              stream.response.headers.set('content-type', 'application/json');
              return stream.response;
            }),
          },
          'GET',
        );
      },
      { compression: { threshold: 0 } },
    );

    const res = await expectStreamedAsReturned(
      `${baseUrl}/compressed`,
      { headers: { 'Accept-Encoding': 'gzip' } },
      () => stream?.release(),
      'application/json',
    );
    expect(res.headers.get('content-encoding')).toBeNull();
  });

  specTest("its endpoint's middleware decorates the returned Response", spec, async () => {
    let stream: ReturnType<typeof streamedResponse> | undefined;
    const baseUrl = await serve((plugin) => {
      plugin.register(
        '/shared',
        {
          default: endpoint()
            .cors({ origin: 'https://example.com' })
            .handle(() => {
              stream = streamedResponse();
              // A header the middleware sets replaces the Response's own, whatever its case.
              stream.response.headers.set('access-control-allow-origin', '*');
              return stream.response;
            }),
        },
        'GET',
      );
    });

    const res = await expectStreamedAsReturned(
      `${baseUrl}/shared`,
      { headers: { Origin: 'https://example.com' } },
      () => stream?.release(),
    );
    expect(res.headers.get('access-control-allow-origin')).toBe('https://example.com');
  });

  specTest('a proxied fetch of a compressed upstream answers its body decoded', spec, async () => {
    const upstream = Bun.serve({
      port: 0,
      fetch: () =>
        new Response(Bun.gzipSync(JSON.stringify({ hello: 'world' })), {
          headers: { 'Content-Type': 'application/json', 'Content-Encoding': 'gzip' },
        }),
    });
    try {
      const baseUrl = await serve((plugin) => {
        plugin.register('/proxy', { default: endpoint(() => fetch(`http://localhost:${upstream.port}/`)) }, 'GET');
      });

      const res = await fetch(`${baseUrl}/proxy`, { headers: { 'Accept-Encoding': 'gzip' } });
      expect(res.status).toBe(200);
      expect(res.headers.get('content-encoding')).toBeNull();
      expect(await res.json()).toEqual({ hello: 'world' });
    } finally {
      upstream.stop(true);
    }
  });

  specTest('a proxied fetch answers as the upstream answered', spec, async () => {
    const upstream = Bun.serve({
      port: 0,
      fetch: () => new Response('not here', { status: 404, headers: { 'X-Upstream': 'yes' } }),
    });
    try {
      const baseUrl = await serve((plugin) => {
        plugin.register('/proxy', { default: endpoint(() => fetch(`http://localhost:${upstream.port}/`)) }, 'GET');
      });

      const res = await fetch(`${baseUrl}/proxy`);
      expect(res.status).toBe(404);
      expect(res.headers.get('x-upstream')).toBe('yes');
      expect(await res.text()).toBe('not here');
    } finally {
      upstream.stop(true);
    }
  });
});

const handlerSpec = { ...spec, check: 'a-response-of-a-server-handler-answers-as-returned' };

describe('a handler of the HTTP server that gives a fetch Response', () => {
  let app: Application | undefined;

  afterEach(async () => {
    await app?.stop();
    app = undefined;
  });

  async function serve(configure: (server: ReturnType<typeof http>) => void, options: Parameters<typeof http>[0] = {}) {
    const server = http({ port: 0, ...options });
    configure(server);
    app = application().use(server);
    await app.start();
    return `http://localhost:${server.getServer()?.port}`;
  }

  /** The ways a handler gives a Response: returned or thrown, at once or through a promise. */
  const WAYS: Record<string, (make: () => Response) => () => object | Promise<object>> = {
    'returned at once': (make) => () => make(),
    'returned through a promise': (make) => async () => make(),
    'thrown at once': (make) => () => {
      throw make();
    },
    'thrown through a promise': (make) => async () => {
      throw make();
    },
  };

  for (const [way, giving] of Object.entries(WAYS)) {
    specTest(`${way}, answers its status, headers, cookies and streamed body`, handlerSpec, async () => {
      for (const method of ['get', 'post', 'put', 'patch', 'delete'] as const) {
        const { response, release } = streamedResponse();
        const url = await serve((server) =>
          server[method](
            '/stream',
            giving(() => response),
          ),
        );
        await expectStreamedAsReturned(`${url}/stream`, { method: method.toUpperCase() }, release);
        await app?.stop();
      }
    });

    specTest(`${way}, answers a status without a body`, handlerSpec, async () => {
      const url = await serve((server) => {
        for (const status of [204, 302, 304]) {
          server.get(
            `/${status}`,
            giving(() => {
              const headers = new Headers({ Location: '/x' });
              headers.append('Set-Cookie', 'a=1');
              headers.append('Set-Cookie', 'b=2');
              return new Response(null, { status, headers });
            }),
          );
        }
      });
      for (const status of [204, 302, 304]) {
        const res = await fetch(`${url}/${status}`, { redirect: 'manual' });
        expect(res.status).toBe(status);
        expect(res.headers.get('location')).toBe('/x');
        expect(res.headers.getSetCookie()).toEqual(['a=1', 'b=2']);
        expect(await res.text()).toBe('');
      }
    });
  }

  specTest('answers the body of a redirect', handlerSpec, async () => {
    const url = await serve((server) =>
      server.get('/moved', () => new Response('see /x', { status: 302, headers: { Location: '/x' } })),
    );
    const res = await fetch(`${url}/moved`, { redirect: 'manual' });
    expect(res.status).toBe(302);
    expect(res.headers.get('location')).toBe('/x');
    expect(await res.text()).toBe('see /x');
  });

  specTest('reaches onError as the HttpResponse it gives when thrown', handlerSpec, async () => {
    const seen: unknown[] = [];
    const url = await serve(
      (server) =>
        server.get('/thrown', () => {
          throw new Response('gone', { status: 410 });
        }),
      {
        onError: (error) => {
          seen.push(error);
          return undefined;
        },
      },
    );
    const res = await fetch(`${url}/thrown`);
    expect(res.status).toBe(410);
    expect(await res.text()).toBe('gone');
    expect(seen).toHaveLength(1);
    expect(seen[0]).toBeInstanceOf(HttpResponse);
  });
});

describe('HttpResponse.from', () => {
  specTest('keeps the content headers and leaves the connection ones to the server', spec, () => {
    const answer = HttpResponse.from(
      new Response('body', {
        status: 202,
        headers: { 'Content-Type': 'text/plain', 'Content-Length': '4', Connection: 'close', 'X-Kept': '1' },
      }),
    );
    expect(answer.status).toBe(202);
    expect(answer.getHeaderEntries()).toEqual([
      ['content-type', 'text/plain'],
      ['x-kept', '1'],
    ]);
    // Header names compare ignoring case, as HTTP compares them.
    expect(answer.getHeader('Content-Type')).toBe('text/plain');
    expect(answer.setHeader('X-KEPT', '2').getHeaders('x-kept')).toEqual(['2']);
  });
});

const middlewareSpec = {
  feature: 'typescript/native-responses',
  requirement: 'middleware-response-answers-as-returned',
  check: 'a-middleware-response-answers-as-returned',
};

describe('a middleware that returns a fetch Response', () => {
  let app: Application | undefined;

  afterEach(async () => {
    await app?.stop();
    app = undefined;
  });

  const refusal = () => Response.json({ error: 'teapot' }, { status: 418, headers: { 'X-Refused-By': 'middleware' } });

  async function serve(configure: (server: ReturnType<typeof http>, plugin: ReturnType<typeof api>) => void) {
    const httpPlugin = http({ port: 0 });
    const plugin = api({ autoScan: false });
    configure(httpPlugin, plugin);
    app = application().use(httpPlugin).use(plugin);
    await app.start();
    return `http://localhost:${httpPlugin.getServer()?.port}`;
  }

  async function expectRefusal(url: string, init?: RequestInit) {
    const res = await fetch(url, init);
    expect(res.status).toBe(418);
    expect(res.headers.get('x-refused-by')).toBe('middleware');
    expect(res.headers.get('content-type')).toContain('application/json');
    expect(await res.json()).toEqual({ error: 'teapot' });
    return res;
  }

  specTest(
    'of the server answers its status, headers and body, under the security headers',
    middlewareSpec,
    async () => {
      const baseUrl = await serve((server, plugin) => {
        server.use(async () => refusal());
        plugin.register('/items', { default: endpoint().handle(() => ({ ok: true })) }, 'GET');
      });

      const res = await expectRefusal(`${baseUrl}/items`);
      // The security headers middleware around it reads the Response as any other answer.
      expect(res.headers.get('x-content-type-options')).toBe('nosniff');
    },
  );

  specTest(
    "of an endpoint answers its status, headers and body, and the endpoint's handler does not run",
    middlewareSpec,
    async () => {
      let handled = false;
      const baseUrl = await serve((_server, plugin) => {
        plugin.register(
          '/items',
          {
            default: endpoint()
              .use(async () => refusal())
              .handle(() => {
                handled = true;
                return { ok: true };
              }),
          },
          'GET',
        );
      });

      await expectRefusal(`${baseUrl}/items`);
      expect(handled).toBe(false);
    },
  );

  specTest(
    'that throws it answers its status, headers and body, whether the server or an endpoint uses it',
    { ...middlewareSpec, check: 'a-response-a-middleware-throws-answers' },
    async () => {
      const outer: unknown[] = [];
      const baseUrl = await serve((server, plugin) => {
        server.use(async (_ctx, next) => {
          try {
            return await next();
          } catch (error) {
            outer.push(error);
            throw error;
          }
        });
        server.use(async (ctx, next) => {
          if (ctx.headers.get('x-refuse') === 'later') throw refusal();
          return next();
        });
        server.use((ctx, next) => {
          if (ctx.headers.get('x-refuse') === 'at once') throw refusal();
          return next();
        });
        plugin.register(
          '/items',
          {
            default: endpoint()
              .use(async () => {
                throw refusal();
              })
              .handle(() => ({ ok: true })),
          },
          'GET',
        );
      });

      await expectRefusal(`${baseUrl}/items`);
      expect(outer).toEqual([]);
      for (const when of ['later', 'at once']) {
        await expectRefusal(`${baseUrl}/items`, { headers: { 'x-refuse': when } });
        // The middleware around it catches what a thrown redirect() is: an HttpResponse.
        expect(outer.splice(0)).toEqual([expect.any(HttpResponse)]);
      }
    },
  );

  specTest(
    'and an onError handler that returns one answer it as returned',
    { ...middlewareSpec, check: 'a-response-onerror-returns-answers' },
    async () => {
      const server = http({ port: 0, onError: () => refusal() }).get('/fails', () => {
        throw new Error('failed');
      });
      const plugin = api({ autoScan: false }).register(
        '/private',
        endpoint()
          .secure()
          .handle(() => ({})),
        'GET',
      );
      app = application().use(server).use(plugin);
      await app.start();
      const baseUrl = `http://localhost:${server.getServer()?.port}`;
      await expectRefusal(`${baseUrl}/fails`);
      await expectRefusal(`${baseUrl}/private`);
    },
  );

  specTest('keeps the markers of the middleware it registers', middlewareSpec, () => {
    const marker = Symbol('marker');
    const middleware = Object.assign(async () => refusal(), { [marker]: 'kept', named: 'kept' });
    const server = http({ port: 0 }).use(middleware);
    const [registered] = (server as unknown as { middlewares: Record<string | symbol, unknown>[] }).middlewares;
    expect(registered?.[marker]).toBe('kept');
    expect(registered?.['named']).toBe('kept');
  });
});
