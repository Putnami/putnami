import { afterEach, describe, expect, it } from 'bun:test';
import { Logger, Stream, resetDefaultLogger, resetLoggerConfig, setLogLevel, setRootLogger } from '@putnami/runtime';
import { MemorySink } from '@putnami/runtime/testing';
import { specTest } from '@putnami/runtime/spectest';
import { api } from '../../src/api/api.plugin';
import { endpoint } from '../../src/api/route/endpoint';
import { type Application, application } from '../../src/application';
import type { HttpMiddleware } from '../../src/http/http-middleware.type';
import { HttpResponse } from '../../src/http/http-response';
import { http } from '../../src/http/http.plugin';

const requirement = { feature: 'typescript/http-services', requirement: 'endpoint-middleware' } as const;

/** A middleware that records its name on the way in, and on the way out or with the error that passes it. */
function tracing(name: string, trace: string[]): HttpMiddleware {
  return async (_ctx, next) => {
    trace.push(`${name}>`);
    try {
      const response = await next();
      trace.push(`<${name}`);
      return response;
    } catch (error) {
      trace.push(`!${name}`);
      throw error;
    }
  };
}

describe('endpoint().use()', () => {
  let app: Application | undefined;

  afterEach(async () => {
    await app?.stop();
    app = undefined;
    resetDefaultLogger();
    resetLoggerConfig();
  });

  async function serve(
    register: (plugin: ReturnType<typeof api>) => void,
    configure?: (httpPlugin: ReturnType<typeof http>) => void,
  ) {
    const httpPlugin = http({ port: 0 });
    configure?.(httpPlugin);
    const plugin = api({ autoScan: false });
    register(plugin);
    app = application().use(httpPlugin).use(plugin);
    await app.start();
    return `http://localhost:${httpPlugin.getServer()?.port}`;
  }

  specTest(
    'a route middleware runs for its own route only',
    { ...requirement, check: 'a-route-middleware-runs-for-its-route-only' },
    async () => {
      const trace: string[] = [];
      const baseUrl = await serve((plugin) => {
        plugin.register(
          '/guarded',
          endpoint()
            .use(tracing('guard', trace))
            .handle(() => ({ route: 'guarded' })),
          'GET',
        );
        plugin.register(
          '/open',
          endpoint().handle(() => ({ route: 'open' })),
          'GET',
        );
      });

      expect(await (await fetch(`${baseUrl}/open`)).json()).toEqual({ route: 'open' });
      expect(trace).toEqual([]);
      expect(await (await fetch(`${baseUrl}/guarded`)).json()).toEqual({ route: 'guarded' });
      expect(trace).toEqual(['guard>', '<guard']);
    },
  );

  specTest(
    'route middlewares run in declaration order, after the application ones',
    { ...requirement, check: 'route-middlewares-run-in-declaration-order-after-the-application-ones' },
    async () => {
      const trace: string[] = [];
      const baseUrl = await serve(
        (plugin) => {
          plugin.register(
            '/ordered',
            endpoint()
              .use(tracing('first', trace))
              .cors({ origin: 'https://app.example.com' })
              .use(tracing('second', trace), tracing('third', trace))
              .query({ n: Number })
              .handle((ctx) => {
                trace.push('handler');
                return { n: ctx.queryParams().n };
              }),
            'GET',
          );
        },
        (httpPlugin) => httpPlugin.use(tracing('app', trace)),
      );

      const res = await fetch(`${baseUrl}/ordered?n=2`, { headers: { Origin: 'https://app.example.com' } });
      expect(await res.json()).toEqual({ n: 2 });
      // CORS sits between the two `.use()` calls: it decorates what `second` and `third` let through.
      expect(res.headers.get('Access-Control-Allow-Origin')).toBe('https://app.example.com');
      expect(trace).toEqual(['app>', 'first>', 'second>', 'third>', 'handler', '<third', '<second', '<first', '<app']);

      // A middleware declared after `.cors()` answers inside it, so CORS decorates its answer;
      // one declared before `.cors()` answers outside it, and its answer carries no CORS header.
      const refuse: HttpMiddleware = async () => HttpResponse.json({ refused: true }, { status: 403 });
      await app?.stop();
      const inner = endpoint()
        .cors({ origin: 'https://app.example.com' })
        .use(refuse)
        .handle(() => ({}));
      const outer = endpoint()
        .use(refuse)
        .cors({ origin: 'https://app.example.com' })
        .handle(() => ({}));
      const corsUrl = await serve((plugin) => {
        plugin.register('/inner', inner, 'GET');
        plugin.register('/outer', outer, 'GET');
      });
      const origin = { Origin: 'https://app.example.com' };
      const innerRes = await fetch(`${corsUrl}/inner`, { headers: origin });
      expect(innerRes.status).toBe(403);
      expect(innerRes.headers.get('Access-Control-Allow-Origin')).toBe('https://app.example.com');
      const outerRes = await fetch(`${corsUrl}/outer`, { headers: origin });
      expect(outerRes.status).toBe(403);
      expect(outerRes.headers.get('Access-Control-Allow-Origin')).toBeNull();
    },
  );

  it('runs validation inside the route middlewares', async () => {
    const trace: string[] = [];
    const baseUrl = await serve(
      (plugin) => {
        plugin.register(
          '/ordered',
          endpoint()
            .use(tracing('first', trace), tracing('second', trace))
            .query({ n: Number })
            .handle((ctx) => ({ n: ctx.queryParams().n })),
          'GET',
        );
      },
      (httpPlugin) => httpPlugin.use(tracing('app', trace)),
    );
    // Validation runs inside the route's middlewares: its 400 passes through each of them as an error,
    // and leaves the route as an answer the application's middleware sees.
    expect((await fetch(`${baseUrl}/ordered?n=x`)).status).toBe(400);
    expect(trace).toEqual(['app>', 'first>', 'second>', '!second', '!first', '<app']);
  });

  specTest(
    'a route middleware answers without next, or calls next and changes the answer',
    { ...requirement, check: 'a-route-middleware-answers-or-calls-next' },
    async () => {
      let handled = 0;
      const signature: HttpMiddleware = async (ctx, next) => {
        if (ctx.headers.get('x-signature') !== 'valid') {
          return HttpResponse.json({ error: 'bad signature' }, { status: 401 });
        }
        const response = await next();
        return response?.setHeader('X-Verified', 'true');
      };
      const baseUrl = await serve((plugin) => {
        plugin.register(
          '/webhook',
          endpoint()
            .use(signature)
            .handle(() => {
              handled++;
              return { received: true };
            }),
          'POST',
        );
      });

      const refused = await fetch(`${baseUrl}/webhook`, { method: 'POST' });
      expect(refused.status).toBe(401);
      expect(await refused.json()).toEqual({ error: 'bad signature' });
      expect(handled).toBe(0);

      const accepted = await fetch(`${baseUrl}/webhook`, { method: 'POST', headers: { 'x-signature': 'valid' } });
      expect(accepted.status).toBe(200);
      expect(accepted.headers.get('X-Verified')).toBe('true');
      expect(await accepted.json()).toEqual({ received: true });
      expect(handled).toBe(1);
    },
  );

  specTest(
    'a preset adds a route middleware',
    { ...requirement, check: 'a-preset-adds-a-route-middleware' },
    async () => {
      const tenantGuard: HttpMiddleware = async (ctx, next) =>
        ctx.headers.get('x-tenant') ? next() : HttpResponse.json({ error: 'tenant required' }, { status: 400 });
      // A preset: a function that returns a configured builder.
      const tenantScoped = () => endpoint().use(tenantGuard);
      const baseUrl = await serve((plugin) => {
        plugin.register(
          '/items/[id]',
          tenantScoped()
            .params({ id: Number })
            .handle((ctx) => ({ id: ctx.params.id, tenant: ctx.headers.get('x-tenant') })),
          'GET',
        );
      });

      expect((await fetch(`${baseUrl}/items/3`)).status).toBe(400);
      const res = await fetch(`${baseUrl}/items/3`, { headers: { 'x-tenant': 'acme' } });
      expect(await res.json()).toEqual({ id: 3, tenant: 'acme' });
    },
  );

  specTest(
    'a route without route middleware keeps its compiled path',
    { ...requirement, check: 'a-route-without-route-middleware-keeps-its-compiled-path' },
    async () => {
      const plain = endpoint().handle(() => ({ plain: true }));
      expect(plain.middleware).toBeUndefined();
      expect(plain.handler).toBe(plain.__rawHandler as typeof plain.handler);
      const guarded = endpoint()
        .use(async (_ctx, next) => next())
        .handle(() => ({ guarded: true }));
      expect(guarded.middleware).toHaveLength(1);
      expect(guarded.handler).not.toBe(guarded.__rawHandler as typeof guarded.handler);

      // A builder reused after `.handle()` does not reach the definition it already built.
      const builder = endpoint()
        .cors()
        .use(async (_ctx, next) => next());
      const first = builder.handle(() => ({}));
      builder.use(async (_ctx, next) => next()).secure({ roles: ['admin'] });
      expect(first.middleware).toHaveLength(2);
      expect(first.meta?.security).toBeUndefined();

      const sink = new MemorySink();
      setRootLogger(new Logger([sink]));
      setLogLevel('debug');
      const baseUrl = await serve((plugin) => {
        plugin.register('/plain', plain, 'GET');
        plugin.register('/guarded', guarded, 'GET');
      });
      expect(await (await fetch(`${baseUrl}/plain`)).json()).toEqual({ plain: true });
      expect(await (await fetch(`${baseUrl}/guarded`)).json()).toEqual({ guarded: true });

      // A route-level middleware runs inside the route's handler, so neither route leaves Bun's compiled path.
      const listed = sink.entries.find((entry) => entry.message === 'compiled routes');
      const compiled = (listed?.data?.[0] as Record<string, unknown> | undefined)?.['compiled'] as string[];
      expect(compiled).toContain('GET /plain');
      expect(compiled).toContain('GET /guarded');
    },
  );
  it('runs a .use() guard before or after .secure() as the builder declares them', async () => {
    let guarded = 0;
    const tenantGuard: HttpMiddleware = async (ctx, next) => {
      guarded++;
      return ctx.headers.get('x-tenant') ? next() : HttpResponse.json({ error: 'tenant required' }, { status: 400 });
    };
    const baseUrl = await serve((plugin) => {
      plugin.register(
        '/guard-first',
        endpoint()
          .use(tenantGuard)
          .secure()
          .handle(() => ({})),
        'GET',
      );
      plugin.register(
        '/auth-first',
        endpoint()
          .secure()
          .use(tenantGuard)
          .handle(() => ({})),
        'GET',
      );
    });

    // `.use(guard).secure()`: the guard answers before authentication runs.
    expect((await fetch(`${baseUrl}/guard-first`)).status).toBe(400);
    expect(guarded).toBe(1);
    // `.secure().use(guard)`: authentication refuses the anonymous request, and the guard never runs.
    expect((await fetch(`${baseUrl}/auth-first`)).status).toBe(401);
    expect(guarded).toBe(1);
  });

  specTest(
    'a raw WebSocket upgrade runs the .use() middleware',
    { ...requirement, check: 'a-raw-websocket-upgrade-runs-the-use-middleware' },
    async () => {
      let guarded = 0;
      const tenantGuard: HttpMiddleware = async (ctx, next) => {
        guarded++;
        return ctx.headers.get('x-tenant') ? next() : HttpResponse.json({ error: 'tenant required' }, { status: 400 });
      };
      const baseUrl = await serve((plugin) => {
        plugin.register(
          '/feed',
          endpoint()
            .use(tenantGuard)
            .returns(Stream({ n: Number }))
            .handle(async (ctx) => {
              ctx.send({ n: 1 });
            }),
          'GET',
        );
        plugin.register(
          '/echo',
          endpoint()
            .use(tenantGuard)
            .body(Stream({ n: Number }))
            .returns(Stream({ n: Number }))
            .handle(async (ctx) => {
              for await (const message of ctx.messages()) {
                ctx.send({ n: message.n });
              }
              return { n: 0 };
            }),
          'GET',
        );
      });
      const wsUrl = baseUrl.replace('http://', 'ws://');

      /** Opens a socket, sends `send` once open, and settles with the first message, or with how it ended. */
      const exchange = (path: string, headers: Record<string, string>, send?: unknown) =>
        new Promise<string>((done) => {
          const socket = new WebSocket(`${wsUrl}${path}`, { headers } as unknown as string[]);
          socket.onopen = () => {
            if (send !== undefined) socket.send(JSON.stringify(send));
          };
          socket.onmessage = (event) => {
            done(String(event.data));
            socket.close();
          };
          socket.onerror = () => done('refused');
          socket.onclose = () => done('closed');
        });

      for (const [path, send] of [
        ['/feed', undefined],
        ['/echo', { n: 7 }],
      ] as const) {
        const before = guarded;
        expect(await exchange(path, {}, send)).toBe('refused');
        expect(guarded).toBe(before + 1);
        const answer = await exchange(path, { 'x-tenant': 'acme' }, send);
        expect(JSON.parse(answer)).toEqual(send ?? { n: 1 });
        expect(guarded).toBe(before + 2);
      }
    },
  );
});
