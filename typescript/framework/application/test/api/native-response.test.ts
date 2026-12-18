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

  async function expectRefusal(url: string) {
    const res = await fetch(url);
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

  specTest('keeps the markers of the middleware it registers', middlewareSpec, () => {
    const marker = Symbol('marker');
    const middleware = Object.assign(async () => refusal(), { [marker]: 'kept', named: 'kept' });
    const server = http({ port: 0 }).use(middleware);
    const [registered] = (server as unknown as { middlewares: Record<string | symbol, unknown>[] }).middlewares;
    expect(registered?.[marker]).toBe('kept');
    expect(registered?.['named']).toBe('kept');
  });
});
