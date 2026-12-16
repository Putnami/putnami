import { afterEach, describe, expect, it } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { application, type Application } from '../../src/application';
import { CorsMiddleware } from '../../src/http/cors.middleware';
import { HttpResponse } from '../../src/http/http-response';
import { HttpPlugin, http } from '../../src/http/http.plugin';
import type { ServerOptions } from '../../src/http/server.config';
import { LoggerMiddleware } from '../../src/http/logger.middleware';
import { servedByFetch } from '../../src/http/native-endpoints';
import type { RouteHandler } from '../../src/http/route.type';

type Table = Record<string, Record<string, unknown>>;

const started: Application[] = [];
afterEach(async () => {
  while (started.length > 0) await started.pop()?.stop();
});

/** Starts a server with the routes below, and keeps the table it handed Bun. */
async function start(options: ServerOptions, setup?: (plugin: HttpPlugin) => void, fetchOnly = false) {
  const plugin = http({ port: 0, ...options });
  // `fetchOnly` keeps every route, and so every request, on the pipeline.
  const kept = <H extends RouteHandler>(handler: H): H => (fetchOnly ? servedByFetch(handler) : handler);
  plugin.get(
    '/health',
    kept(() => HttpResponse.json({ ok: true })),
  );
  plugin.get(
    '/text',
    kept(() => 'hello'),
  );
  plugin.get(
    '/users/[id]',
    kept((ctx) => ({ id: ctx.params['id'] })),
  );
  plugin.put(
    '/users/[id]',
    kept((ctx) => ({ put: ctx.params['id'] })),
  );
  plugin.post(
    '/items',
    kept(() => ({ created: true })),
  );
  plugin.get(
    '/fails',
    kept(() => {
      throw new Error('boom');
    }),
  );
  plugin.get(
    '/nothing',
    kept(() => undefined),
  );
  setup?.(plugin);
  const prototype = HttpPlugin.prototype as unknown as { buildNativeRoutes: (...args: unknown[]) => unknown };
  const build = prototype.buildNativeRoutes;
  let table: Table = {};
  prototype.buildNativeRoutes = function (this: unknown, ...args: unknown[]) {
    const built = build.apply(this, args) as Table | undefined;
    table = built ?? {};
    return built;
  };
  const app = application().use(plugin);
  started.push(app);
  try {
    await app.start();
  } finally {
    prototype.buildNativeRoutes = build;
  }
  return { base: `http://localhost:${plugin.getServer()?.port}`, table, plugin };
}

/** Status, headers but the date, and body of an answer. */
async function answerOf(base: string, method: string, path: string, headers?: Record<string, string>) {
  const res = await fetch(base + path, { method, headers });
  const entries = [...res.headers]
    .filter(([name]) => name !== 'date')
    .map(([name, value]): [string, string] =>
      name === 'traceresponse'
        ? [name, value.replace(/^00-[0-9a-f]{32}-[0-9a-f]{16}-/, '00-<trace>-<span>-')]
        : [name, value],
    )
    .sort(([a], [b]) => a.localeCompare(b));
  return { status: res.status, headers: entries, body: await res.text() };
}

const REQUESTS: [string, string][] = [
  ['HEAD', '/health'],
  ['HEAD', '/text'],
  ['HEAD', '/users/7'],
  ['HEAD', '/fails'],
  ['HEAD', '/nothing'],
  ['HEAD', '/items'],
  ['OPTIONS', '/health'],
  ['OPTIONS', '/users/7'],
  ['OPTIONS', '/items'],
  ['POST', '/health'],
  ['DELETE', '/users/7'],
  ['PATCH', '/users/7'],
  ['GET', '/items'],
  ['PUT', '/items'],
  // A param the JS router reads as a dot segment.
  ['HEAD', '/users/%2E%2E'],
  ['OPTIONS', '/users/%2E%2E'],
  ['PATCH', '/users/%2E%2E'],
];

/**
 * Every request answers alike from the server as configured and from the
 * same server with every route kept on the fetch path, which keeps every request
 * on the pipeline.
 */
async function expectSameAnswers(options: ServerOptions, headers?: Record<string, string>) {
  const native = await start(options);
  const pipeline = await start(options, undefined, true);
  expect(Object.keys(pipeline.table)).toEqual([]);
  for (const [method, path] of REQUESTS) {
    const expected = await answerOf(pipeline.base, method, path, headers);
    expect({ method, path, ...(await answerOf(native.base, method, path, headers)) }).toEqual({
      method,
      path,
      ...expected,
    });
  }
  return native.table;
}

const methodsOf = (table: Table, path: string) => Object.keys(table[path] ?? {}).sort();

describe("Bun's table answers HEAD, OPTIONS and 405", () => {
  specTest(
    'answers as the pipeline on the secure defaults, OPTIONS and a safe wrong method from the table',
    {
      feature: 'typescript/http-services',
      requirement: 'native-method-answers',
      check: 'native-head-options-and-405-answer-as-the-pipeline',
    },
    async () => {
      const table = await expectSameAnswers({});
      // The origin guard acts on unsafe methods: the table answers them when the guard lets the request
      // through from its headers alone, and hands it to the pipeline otherwise (typescript/http-path-costs).
      expect(methodsOf(table, '/health')).toEqual(['DELETE', 'GET', 'OPTIONS', 'PATCH', 'POST', 'PUT']);
      expect(methodsOf(table, '/items')).toEqual(['DELETE', 'GET', 'OPTIONS', 'PATCH', 'POST', 'PUT']);
      expect(methodsOf(table, '/users/:id')).toEqual(['DELETE', 'GET', 'OPTIONS', 'PATCH', 'POST', 'PUT']);
      // A cross-site request, refused by the guard, and a same-origin one, answer as the pipeline too.
      await expectSameAnswers({}, { Origin: 'https://evil.example' });
      await expectSameAnswers({}, { 'Sec-Fetch-Site': 'cross-site' });
      await expectSameAnswers({}, { 'Sec-Fetch-Site': 'same-origin' });
    },
  );

  specTest(
    'answers as the pipeline with HSTS over https and a forwarded scheme',
    {
      feature: 'typescript/http-services',
      requirement: 'native-method-answers',
      check: 'native-head-options-and-405-answer-as-the-pipeline',
    },
    async () => {
      await expectSameAnswers({}, { 'X-Forwarded-Proto': 'https' });
      await expectSameAnswers({}, { 'X-Forwarded-Proto': 'http' });
    },
  );

  specTest(
    'answers as the pipeline with problem details, without HSTS, and with the security headers off',
    {
      feature: 'typescript/http-services',
      requirement: 'native-method-answers',
      check: 'native-head-options-and-405-answer-as-the-pipeline',
    },
    async () => {
      await expectSameAnswers({ problemDetails: true });
      await expectSameAnswers({ securityHeaders: { strictTransportSecurity: false } });
      await expectSameAnswers({ securityHeaders: false, originGuard: false });
      // CSRF tokens act on every request: the table answers none of them.
      const csrf = await expectSameAnswers({ csrf: true });
      expect(methodsOf(csrf, '/health')).toEqual(['GET']);
    },
  );

  specTest(
    'answers every wrong method from the table with no protection',
    {
      feature: 'typescript/http-services',
      requirement: 'native-method-answers',
      check: 'native-head-options-and-405-answer-as-the-pipeline',
    },
    async () => {
      const bare = await expectSameAnswers({ secure: false });
      expect(methodsOf(bare, '/health')).toEqual(['DELETE', 'GET', 'PATCH', 'POST', 'PUT']);
      const methods = await expectSameAnswers({ secure: false, httpMethods: {} });
      expect(methodsOf(methods, '/health')).toEqual(['DELETE', 'GET', 'OPTIONS', 'PATCH', 'POST', 'PUT']);
    },
  );

  specTest(
    'keeps the pipeline when CORS or the request log acts on those requests',
    {
      feature: 'typescript/http-services',
      requirement: 'native-method-answers',
      check: 'a-middleware-acting-on-them-keeps-the-pipeline-path',
    },
    async () => {
      for (const middleware of [CorsMiddleware({ origin: '*' }), LoggerMiddleware()]) {
        const native = await start({}, (plugin) => plugin.use(middleware));
        expect(methodsOf(native.table, '/health')).toEqual(['GET']);
        expect(methodsOf(native.table, '/items')).toEqual(['POST']);
      }
      // A rewrite may route any request elsewhere.
      const rewritten = await start({}, (plugin) => plugin.rewrite(() => undefined));
      expect(methodsOf(rewritten.table, '/health')).toEqual(['GET']);
      const cors = await start({}, (plugin) => plugin.use(CorsMiddleware({ origin: '*' })));
      const preflight = await answerOf(cors.base, 'OPTIONS', '/health', {
        Origin: 'https://app.example',
        'Access-Control-Request-Method': 'GET',
      });
      expect(preflight.status).toBe(204);
      expect(preflight.headers.some(([name]) => name === 'access-control-allow-origin')).toBe(true);
    },
  );

  it('keeps a path another pattern overlaps on the pipeline', async () => {
    const native = await start({ secure: false, httpMethods: {} }, (plugin) => {
      plugin.post('/users/me', () => ({ me: true }));
    });
    expect(methodsOf(native.table, '/users/:id')).toEqual(['GET', 'PUT']);
    expect((await answerOf(native.base, 'OPTIONS', '/users/7')).headers).toContainEqual([
      'allow',
      'GET, HEAD, OPTIONS, PUT',
    ]);
    expect((await answerOf(native.base, 'POST', '/users/7')).status).toBe(405);
  });

  it('gives a route registered after start its requests', async () => {
    const native = await start({ secure: false, httpMethods: {} });
    expect((await answerOf(native.base, 'DELETE', '/health')).status).toBe(405);
    native.plugin.delete('/health', () => ({ deleted: true }));
    expect(await answerOf(native.base, 'DELETE', '/health')).toMatchObject({ status: 200, body: '{"deleted":true}' });
    expect((await answerOf(native.base, 'OPTIONS', '/health')).headers).toContainEqual([
      'allow',
      'DELETE, GET, HEAD, OPTIONS',
    ]);
  });

  it('runs the GET handler for a HEAD request, with no body', async () => {
    let calls = 0;
    const native = await start({}, (plugin) => {
      plugin.get('/counted', () => {
        calls++;
        return HttpResponse.json({ n: calls });
      });
    });
    const head = await answerOf(native.base, 'HEAD', '/counted');
    expect(head.status).toBe(200);
    expect(head.body).toBe('');
    expect(head.headers).toContainEqual(['content-type', 'application/json']);
    expect(calls).toBe(1);
  });

  it('gives work a HEAD request defers its method, as the pipeline does', async () => {
    const seen: string[] = [];
    for (const fetchOnly of [false, true]) {
      const deferred: RouteHandler = (ctx) => {
        ctx.defer(() => {
          seen.push(ctx.method);
        });
        return { ok: true };
      };
      const server = await start({}, (plugin) => {
        plugin.get('/deferred', fetchOnly ? servedByFetch(deferred) : deferred);
      });
      await answerOf(server.base, 'HEAD', '/deferred');
      await Bun.sleep(20);
    }
    expect(seen).toEqual(['HEAD', 'HEAD']);
  });
});
