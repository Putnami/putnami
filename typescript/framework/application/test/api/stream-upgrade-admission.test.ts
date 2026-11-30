import { afterEach, describe, expect, it } from 'bun:test';
import { connect } from 'node:net';
import { Stream, resetDefaultLogger, resetLoggerConfig } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { api } from '../../src/api/api.plugin';
import { endpoint } from '../../src/api/route/endpoint';
import type { StreamEndpointDefinition } from '../../src/api/route/stream-endpoint';
import { type Application, application } from '../../src/application';
import type { HttpMiddleware } from '../../src/http/http-middleware.type';
import { HttpResponse } from '../../src/http/http-response';
import { http } from '../../src/http/http.plugin';

const requirement = { feature: 'typescript/http-services', requirement: 'stream-upgrade-admission' } as const;

/** Bearer tokens the test verifier knows: `reader` holds the reader role, `admin` the admin role. */
const principals: Record<string, Record<string, unknown>> = {
  reader: { sub: 'reader', roles: ['reader'] },
  admin: { sub: 'admin', roles: ['admin'] },
};
const verify = (token: string) => principals[token];

type Mode = 'server' | 'client' | 'bidirectional';

/** A stream endpoint of the given mode whose handler answers one frame per run, counting each run. */
function streamOf(mode: Mode, builder: ReturnType<typeof endpoint>, runs: { count: number }): StreamEndpointDefinition {
  if (mode === 'server') {
    return builder.returns(Stream({ who: String })).handle(async (ctx) => {
      runs.count++;
      ctx.send({ who: 'stream' });
    }) as unknown as StreamEndpointDefinition;
  }
  if (mode === 'client') {
    return builder
      .body(Stream({ n: Number }))
      .returns({ who: String })
      .handle(async (ctx) => {
        runs.count++;
        for await (const _message of ctx.messages()) break;
        return { who: 'stream' };
      }) as unknown as StreamEndpointDefinition;
  }
  return builder
    .body(Stream({ n: Number }))
    .returns(Stream({ who: String }))
    .handle(async (ctx) => {
      runs.count++;
      for await (const _message of ctx.messages()) {
        ctx.send({ who: 'stream' });
      }
      return { who: 'done' };
    }) as unknown as StreamEndpointDefinition;
}

/**
 * Sends a raw `Upgrade: websocket` request and settles with the status of the
 * answer's head: 101 when a socket opened, the refusal's status otherwise.
 */
function upgradeStatus(baseUrl: string, path: string, headers: Record<string, string> = {}): Promise<number> {
  const url = new URL(baseUrl);
  return new Promise((resolve, reject) => {
    const socket = connect(Number(url.port), url.hostname, () => {
      const lines = [
        `GET ${path} HTTP/1.1`,
        `Host: ${url.host}`,
        'Upgrade: websocket',
        'Connection: Upgrade',
        'Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==',
        'Sec-WebSocket-Version: 13',
        ...Object.entries(headers).map(([name, value]) => `${name}: ${value}`),
      ];
      socket.write(`${lines.join('\r\n')}\r\n\r\n`);
    });
    let head = '';
    socket.on('data', (chunk) => {
      head += chunk.toString('latin1');
      const end = head.indexOf('\r\n');
      if (end === -1) return;
      socket.destroy();
      resolve(Number(head.slice(0, end).split(' ')[1]));
    });
    socket.on('error', reject);
  });
}

/** Opens a WebSocket with the given headers and settles with the first message, or with how the attempt ended. */
function firstMessage(baseUrl: string, path: string, headers: Record<string, string>, send?: unknown): Promise<string> {
  return new Promise((done) => {
    const socket = new WebSocket(`${baseUrl.replace('http://', 'ws://')}${path}`, { headers } as unknown as string[]);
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
}

/** The status an SSE request with the given headers answers. */
async function sseStatus(baseUrl: string, path: string, headers: Record<string, string>): Promise<number> {
  const response = await fetch(`${baseUrl}${path}`, { headers: { accept: 'text/event-stream', ...headers } });
  await response.body?.cancel();
  return response.status;
}

const bearer = (token: string) => ({ authorization: `Bearer ${token}` });

describe('raw WebSocket upgrade admission', () => {
  let app: Application | undefined;

  afterEach(async () => {
    await app?.stop();
    app = undefined;
    resetDefaultLogger();
    resetLoggerConfig();
  });

  async function serve(routes: Record<string, StreamEndpointDefinition>): Promise<string> {
    const httpPlugin = http({ port: 0 });
    const plugin = api({ autoScan: false });
    for (const [path, definition] of Object.entries(routes)) plugin.register(path, definition, 'GET');
    app = application().use(httpPlugin).use(plugin);
    await app.start();
    return `http://localhost:${httpPlugin.getServer()?.port}`;
  }

  for (const mode of ['server', 'client', 'bidirectional'] as const) {
    const send = mode === 'server' ? undefined : { n: 1 };

    specTest(
      `a ${mode} stream upgrade refuses what .secure() refuses, before the socket opens`,
      { ...requirement, check: 'a-raw-websocket-upgrade-refuses-what-secure-refuses' },
      async () => {
        const runs = { count: 0 };
        const baseUrl = await serve({
          '/any': streamOf(mode, endpoint().secure({ verify }), runs),
          '/admins': streamOf(mode, endpoint().secure({ verify, roles: ['admin'] }), runs),
        });

        expect(await upgradeStatus(baseUrl, '/any')).toBe(401);
        expect(await upgradeStatus(baseUrl, '/any', bearer('forged'))).toBe(401);
        expect(await upgradeStatus(baseUrl, '/admins', bearer('reader'))).toBe(403);
        expect(runs.count).toBe(0);
        if (mode === 'server') {
          expect(await sseStatus(baseUrl, '/any', {})).toBe(401);
          expect(await sseStatus(baseUrl, '/any', bearer('forged'))).toBe(401);
          expect(await sseStatus(baseUrl, '/admins', bearer('reader'))).toBe(403);
          expect(runs.count).toBe(0);
        }

        expect(await upgradeStatus(baseUrl, '/any', bearer('reader'))).toBe(101);
        expect(JSON.parse(await firstMessage(baseUrl, '/any', bearer('reader'), send))).toEqual({ who: 'stream' });
        expect(JSON.parse(await firstMessage(baseUrl, '/admins', bearer('admin'), send))).toEqual({ who: 'stream' });
      },
    );

    specTest(
      `a ${mode} stream upgrade runs .use() and .secure() in builder order`,
      { ...requirement, check: 'a-raw-websocket-upgrade-runs-admission-in-builder-order' },
      async () => {
        const runs = { count: 0 };
        let guarded = 0;
        const tenantGuard: HttpMiddleware = async (ctx, next) => {
          guarded++;
          return ctx.headers.get('x-tenant')
            ? next()
            : HttpResponse.json({ error: 'tenant required' }, { status: 400 });
        };
        const baseUrl = await serve({
          '/guard': streamOf(mode, endpoint().use(tenantGuard), runs),
          '/guard-first': streamOf(mode, endpoint().use(tenantGuard).secure({ verify }), runs),
          '/auth-first': streamOf(mode, endpoint().secure({ verify }).use(tenantGuard), runs),
        });
        const tenant = { 'x-tenant': 'acme' };

        // `.use()` alone admits on its own answer, with no identity required.
        expect(await upgradeStatus(baseUrl, '/guard')).toBe(400);
        expect(guarded).toBe(1);
        expect(JSON.parse(await firstMessage(baseUrl, '/guard', tenant, send))).toEqual({ who: 'stream' });
        expect(guarded).toBe(2);

        // `.use(guard).secure()`: the guard answers first, then authentication refuses.
        expect(await upgradeStatus(baseUrl, '/guard-first')).toBe(400);
        expect(guarded).toBe(3);
        expect(await upgradeStatus(baseUrl, '/guard-first', tenant)).toBe(401);
        expect(guarded).toBe(4);
        expect(
          JSON.parse(await firstMessage(baseUrl, '/guard-first', { ...tenant, ...bearer('reader') }, send)),
        ).toEqual({ who: 'stream' });

        // `.secure().use(guard)`: authentication refuses before the guard runs.
        guarded = 0;
        expect(await upgradeStatus(baseUrl, '/auth-first')).toBe(401);
        expect(await upgradeStatus(baseUrl, '/auth-first', tenant)).toBe(401);
        expect(guarded).toBe(0);
        expect(await upgradeStatus(baseUrl, '/auth-first', bearer('reader'))).toBe(400);
        expect(guarded).toBe(1);
        expect(
          JSON.parse(await firstMessage(baseUrl, '/auth-first', { ...tenant, ...bearer('reader') }, send)),
        ).toEqual({ who: 'stream' });

        if (mode === 'server') {
          expect(await sseStatus(baseUrl, '/guard-first', {})).toBe(400);
          expect(await sseStatus(baseUrl, '/guard-first', tenant)).toBe(401);
          expect(await sseStatus(baseUrl, '/auth-first', tenant)).toBe(401);
          expect(await sseStatus(baseUrl, '/auth-first', bearer('reader'))).toBe(400);
        }
        // Each socket that opened ran the handler once; no refusal reached it.
        expect(runs.count).toBe(3);
      },
    );
  }

  specTest(
    'a raw WebSocket upgrade counts against the rate limit, in builder order',
    { ...requirement, check: 'a-raw-websocket-upgrade-counts-against-the-rate-limit' },
    async () => {
      const runs = { count: 0 };
      const baseUrl = await serve({
        '/limited': streamOf('server', endpoint().rateLimit({ max: 1 }), runs),
        '/limit-first': streamOf('bidirectional', endpoint().rateLimit({ max: 1 }).secure({ verify }), runs),
        '/auth-first': streamOf('bidirectional', endpoint().secure({ verify }).rateLimit({ max: 1 }), runs),
      });

      expect(await upgradeStatus(baseUrl, '/limited')).toBe(101);
      expect(await upgradeStatus(baseUrl, '/limited')).toBe(429);

      // The limit runs before authentication: an anonymous upgrade spends it.
      expect(await upgradeStatus(baseUrl, '/limit-first')).toBe(401);
      expect(await upgradeStatus(baseUrl, '/limit-first', bearer('reader'))).toBe(429);

      // Authentication runs first: a refused upgrade never reaches the limit.
      expect(await upgradeStatus(baseUrl, '/auth-first')).toBe(401);
      expect(await upgradeStatus(baseUrl, '/auth-first')).toBe(401);
      expect(await upgradeStatus(baseUrl, '/auth-first', bearer('reader'))).toBe(101);
      expect(await upgradeStatus(baseUrl, '/auth-first', bearer('reader'))).toBe(429);
    },
  );

  specTest(
    'a raw WebSocket upgrade runs neither .cors() nor .cache()',
    { ...requirement, check: 'a-raw-websocket-upgrade-runs-no-cors-or-cache' },
    async () => {
      const runs = { count: 0 };
      const decorated = streamOf(
        'server',
        endpoint()
          .cors({ origin: ['https://allowed.example'] })
          .cache({ maxAge: 60, etag: true }),
        runs,
      );
      // Both act only on a response, which a 101 never reaches: the evidence is that the upgrade holds neither.
      expect(decorated.middleware).toHaveLength(2);
      expect(decorated.upgradeMiddleware).toBeUndefined();
    },
  );

  specTest(
    'a stream without admission middleware upgrades with no chain',
    { ...requirement, check: 'a-stream-without-admission-upgrades-with-no-chain' },
    async () => {
      const runs = { count: 0 };
      const bare = streamOf('server', endpoint(), runs);
      expect(bare.middleware).toBeUndefined();
      expect(bare.upgradeMiddleware).toBeUndefined();

      const guarded = streamOf('server', endpoint().secure({ verify }).cors(), runs);
      expect(guarded.middleware).toHaveLength(2);
      expect(guarded.upgradeMiddleware).toHaveLength(1);
      expect(guarded.upgradeMiddleware?.[0]).toBe(guarded.middleware?.[0] as HttpMiddleware);

      const baseUrl = await serve({ '/bare': bare });
      expect(JSON.parse(await firstMessage(baseUrl, '/bare', {}))).toEqual({ who: 'stream' });
    },
  );

  it('keeps one rate-limit store across the SSE request and the upgrade', async () => {
    const runs = { count: 0 };
    const baseUrl = await serve({ '/shared': streamOf('server', endpoint().rateLimit({ max: 1 }), runs) });
    expect(await sseStatus(baseUrl, '/shared', {})).toBe(200);
    expect(await upgradeStatus(baseUrl, '/shared')).toBe(429);
  });
});
