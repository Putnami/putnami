import { afterEach, describe, expect } from 'bun:test';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import {
  HttpException,
  type LogEntry,
  Logger,
  resetDefaultLogger,
  resetLoggerConfig,
  setLogLevel,
  setRootLogger,
} from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { MemorySink } from '@putnami/runtime/testing';
import { api } from '../../src/api';
import { endpoint } from '../../src/api/route/endpoint';
import { application, type Application } from '../../src/application';
import { HttpPlugin, http } from '../../src/http/http.plugin';
import { CorsMiddleware } from '../../src/http/cors.middleware';
import type { HttpMiddleware } from '../../src/http/http-middleware.type';
import { HttpResponse } from '../../src/http/http-response';
import { logger } from '../../src/http/logger.plugin';
import { RateLimitMiddleware } from '../../src/http/rate-limit.middleware';
import { emitRoutes, type GeneratedRoutes, type RouteRuntime } from '../../src/http/route-generation';
import { platform } from '../../src/platform';
import type { ServerOptions } from '../../src/http/server.config';
import { PlatformPlugin } from '../../src/platform/platform.plugin';
import * as matchedRoutes from './generated-routes/matched.routes.gen';
import { referenceApp } from './generated-routes/reference-app';

const feature = 'typescript/http-path-costs';

const USER_ID = '3f1c2a4e-8b7d-4c1e-9a2b-5d6e7f8a9b0c';
const seeded = () => new Map([[USER_ID, { id: USER_ID, email: 'ada@example.com', name: 'Ada', age: 36 }]]);

const started: Application[] = [];
afterEach(async () => {
  while (started.length > 0) await started.pop()?.stop();
});

/** The reference application in `matched`, on its compiled routes or on `routes`. */
async function reference(routes: GeneratedRoutes | false) {
  const { app, server } = referenceApp('matched', routes, seeded());
  started.push(app);
  await app.start();
  return `http://localhost:${server.getServer()?.port}`;
}

/** Status, headers but the date, and body of an answer; the request's own ids in traceresponse are masked. */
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

/** `routes`, its runtime counting the calls of `serve` and `otherMethod`. */
function counted(routes: GeneratedRoutes): { routes: GeneratedRoutes; calls: Record<string, number> } {
  const calls: Record<string, number> = { serve: 0, otherMethod: 0 };
  const watch = (rt: RouteRuntime): RouteRuntime =>
    new Proxy(rt, {
      get(target, key, receiver) {
        const value = Reflect.get(target, key, receiver);
        if (key !== 'serve' && key !== 'otherMethod') return value;
        return (...args: unknown[]) => {
          calls[key]++;
          return (value as (...a: unknown[]) => unknown)(...args);
        };
      },
    });
  return { routes: { ...routes, createRoutes: (rt: RouteRuntime) => routes.createRoutes(watch(rt)) }, calls };
}

/** `matched`, as the bench serves it. */
const MATCHED = {
  contentNegotiation: false,
  securityHeaders: { strictTransportSecurity: false },
} satisfies ServerOptions;

/** Refuses a request without an Authorization header with a 401, as an authentication middleware does. */
const REQUIRES_AUTHORIZATION: HttpMiddleware = async (ctx, next) =>
  ctx.headers.get('Authorization') ? next() : HttpResponse.json({ error: 'Unauthorized' }, { status: 401 });

/** A server with `options`, `middlewares` and logger() when `log`, serving `routes` (its compiled routes when false). */
function headApp(
  options: ServerOptions,
  middlewares: () => HttpMiddleware[],
  log: true | undefined,
  routes: GeneratedRoutes | false,
) {
  const server = http({ port: 0, ...options, routes });
  for (const middleware of middlewares()) server.use(middleware);
  server.get('/items/[id]', (ctx) => ({ id: ctx.params['id'] }));
  server.get('/refused', () => {
    throw new HttpException('Forbidden', 403);
  });
  server.get('/slow', async () => {
    await Bun.sleep(250);
    return { late: true };
  });
  const app = application().use(server);
  if (log) app.use(logger());
  app.use(platform());
  return { app, server };
}

/** Starts {@link headApp} and returns its base URL. */
async function headServer(
  options: ServerOptions,
  middlewares: () => HttpMiddleware[],
  log: true | undefined,
  routes: GeneratedRoutes | false,
) {
  const { app, server } = headApp(options, middlewares, log, routes);
  started.push(app);
  await app.start();
  return `http://localhost:${server.getServer()?.port}`;
}

/** The routes generated for the shape of {@link headApp}, as a build writes them. */
async function routesFor(options: ServerOptions, middlewares: () => HttpMiddleware[], log: true | undefined) {
  const { app, server } = headApp(options, middlewares, log, false);
  await app.start();
  const shape = server.routeShape();
  await app.stop();
  if (!shape) throw new Error('the server compiled no route shape');
  const dir = mkdtempSync(join(tmpdir(), 'http-path-costs-'));
  dirs.push(dir);
  const path = join(dir, 'routes.gen.ts');
  writeFileSync(path, emitRoutes(shape));
  return (await import(path)) as GeneratedRoutes;
}

/** `routes` as they served a HEAD before: through the whole pipeline. */
function pipelined(routes: GeneratedRoutes): GeneratedRoutes {
  const serveAll = (rt: RouteRuntime): RouteRuntime =>
    new Proxy(rt, {
      get(target, key, receiver) {
        if (key === 'otherMethod') return (req: Request, server: unknown) => target.serve(req, server as never);
        return Reflect.get(target, key, receiver);
      },
    });
  return { ...routes, createRoutes: (rt: RouteRuntime) => routes.createRoutes(serveAll(rt)) };
}

/** A request's log records, without what differs from one request to the next. */
function records(entries: readonly LogEntry[]) {
  return entries.map((entry) => {
    const http = entry.context?.['http'] as Record<string, unknown> | undefined;
    const { durationMs: _durationMs, ...fields } = http ?? {};
    return { level: entry.level, message: entry.message, http: http === undefined ? undefined : fields };
  });
}

const dirs: string[] = [];
afterEach(() => {
  for (const dir of dirs.splice(0)) rmSync(dir, { recursive: true, force: true });
});

describe('the HTTP path runs no work its answer does not need', () => {
  specTest(
    "platform()'s /livez answers from a Response built at start on a generated route",
    { feature, requirement: 'constant-probe', check: 'the-liveness-probe-answers-from-a-response-built-at-start' },
    async () => {
      const prototype = PlatformPlugin.prototype as unknown as { livez: () => unknown };
      const livez = prototype.livez;
      let calls = 0;
      prototype.livez = function (this: unknown) {
        calls++;
        return livez.call(this);
      };
      try {
        const compiled = await reference(false);
        const generated = await reference(matchedRoutes);
        for (const accept of [undefined, '*/*', 'application/json', 'text/html', 'image/png']) {
          const headers = accept === undefined ? undefined : { Accept: accept };
          const before = calls;
          const expected = await answerOf(compiled, 'GET', '/livez', headers);
          // The compiled route runs the handler on each request.
          expect(calls).toBe(before + 1);
          expect({ accept, ...(await answerOf(generated, 'GET', '/livez', headers)) }).toEqual({ accept, ...expected });
          // The generated route answers from the Response built at start: the handler does not run.
          expect(calls).toBe(before + 1);
        }
      } finally {
        prototype.livez = livez;
      }
    },
  );

  specTest(
    'a HEAD at a generated GET route is served by its compiled route',
    { feature, requirement: 'head-compiled', check: 'a-head-at-a-generated-route-is-served-by-its-compiled-route' },
    async () => {
      const compiled = await reference(false);
      const { routes, calls } = counted(matchedRoutes);
      const generated = await reference(routes);
      const paths = ['/livez', '/plain', `/users/${USER_ID}`, '/users/00000000-0000-4000-8000-000000000000', '/users'];
      for (const path of paths) {
        const expected = await answerOf(compiled, 'HEAD', path);
        expect({ path, ...(await answerOf(generated, 'HEAD', path)) }).toEqual({ path, ...expected });
      }
      expect(calls).toEqual({ serve: 0, otherMethod: paths.length });
      // A GET runs neither.
      await answerOf(generated, 'GET', '/plain');
      expect(calls).toEqual({ serve: 0, otherMethod: paths.length });
    },
  );

  // Each setup: the server's options and the middlewares acting on its routes.
  const headSetups: { name: string; options: ServerOptions; middlewares: () => HttpMiddleware[]; log?: true }[] = [
    { name: 'matched', options: MATCHED, middlewares: () => [] },
    { name: 'the defaults', options: {}, middlewares: () => [] },
    { name: 'logger()', options: MATCHED, middlewares: () => [], log: true },
    { name: 'CORS', options: MATCHED, middlewares: () => [CorsMiddleware({ origin: 'https://app.example' })] },
    { name: 'a rate limit', options: MATCHED, middlewares: () => [RateLimitMiddleware({ max: 2, windowMs: 60_000 })] },
    { name: 'an authentication', options: MATCHED, middlewares: () => [REQUIRES_AUTHORIZATION] },
    { name: 'a deadline', options: { ...MATCHED, requestTimeoutMs: 100 }, middlewares: () => [] },
  ];
  for (const setup of headSetups) {
    specTest(
      `a HEAD at a generated GET route answers as the whole pipeline answered it, with ${setup.name}: headers, refusals and log records`,
      { feature, requirement: 'head-compiled', check: 'a-head-at-a-generated-route-is-served-by-its-compiled-route' },
      async () => {
        const sink = new MemorySink();
        setRootLogger(new Logger([sink]));
        setLogLevel('debug');
        try {
          const requests: [string, Record<string, string> | undefined][] = [
            ['/items/7', undefined],
            ['/items/7', { Origin: 'https://app.example' }],
            ['/items/7', { Origin: 'https://evil.example', 'Sec-Fetch-Site': 'cross-site' }],
            ['/items/7', { Authorization: 'Bearer t' }],
            ['/items/7', { Accept: 'text/html' }],
            ['/items/7', { 'X-Forwarded-Proto': 'https' }],
            ['/refused', undefined],
            ['/livez', undefined],
            ['/items/7', undefined],
            // Past the deadline when the server has one.
            ...(setup.name === 'a deadline' ? [['/slow', undefined] as [string, undefined]] : []),
          ];
          const module = await routesFor(setup.options, setup.middlewares, setup.log);
          // Before: the generated route handed every HEAD to the whole pipeline.
          const before = await headServer(setup.options, setup.middlewares, setup.log, pipelined(module));
          const { routes, calls } = counted(module);
          const after = await headServer(setup.options, setup.middlewares, setup.log, routes);
          for (const [path, headers] of requests) {
            sink.clear();
            const expected = await answerOf(before, 'HEAD', path, headers);
            const expectedRecords = records(sink.entries);
            sink.clear();
            const actual = await answerOf(after, 'HEAD', path, headers);
            const sent = headers;
            expect({ path, sent, ...actual, records: records(sink.entries) }).toEqual({
              path,
              sent,
              ...expected,
              records: expectedRecords,
            });
            // A HEAD answers as its GET, without the body.
            if (actual.status < 400 && setup.name !== 'a rate limit') {
              const get = await answerOf(after, 'GET', path, headers);
              // But for the length of the body a HEAD does not carry, and the `connection: keep-alive`
              // Bun writes in its place when a response has no body.
              const sansLength = (answer: typeof get) =>
                answer.headers.filter(
                  ([name, value]) => name !== 'content-length' && !(name === 'connection' && value === 'keep-alive'),
                );
              expect({ path, status: actual.status, headers: sansLength(actual), body: actual.body }).toEqual({
                path,
                status: get.status,
                headers: sansLength(get),
                body: '',
              });
            }
          }
          if (setup.name === 'a deadline') {
            expect((await answerOf(after, 'HEAD', '/slow')).status).toBe(408);
          }
          expect(calls['serve']).toBe(0);
        } finally {
          resetDefaultLogger();
          resetLoggerConfig();
        }
      },
    );
  }

  specTest(
    'a wrong method the origin guard lets through is answered 405 from the table, any other keeps the pipeline',
    {
      feature,
      requirement: 'guarded-wrong-method',
      check: 'a-wrong-method-the-origin-guard-lets-through-is-answered-from-the-table',
    },
    async () => {
      const start = async (options: ServerOptions, fetchOnly: boolean, log = false) => {
        const plugin = http({ port: 0, ...options });
        plugin.get('/health', () => ({ ok: true }));
        plugin.get('/users/[id]', (ctx) => ({ id: ctx.params['id'] }));
        plugin.post('/items', () => ({ created: true }));
        const prototype = HttpPlugin.prototype as unknown as { buildNativeRoutes: (...args: unknown[]) => unknown };
        const build = prototype.buildNativeRoutes;
        let table: Record<string, Record<string, unknown>> = {};
        // `fetchOnly` hands Bun no table: every request takes the pipeline.
        prototype.buildNativeRoutes = function (this: unknown, ...args: unknown[]) {
          const built = fetchOnly ? undefined : (build.apply(this, args) as typeof table | undefined);
          table = built ?? {};
          return built;
        };
        const app = application().use(plugin);
        if (log) app.use(logger());
        started.push(app);
        try {
          await app.start();
        } finally {
          prototype.buildNativeRoutes = build;
        }
        return { base: `http://localhost:${plugin.getServer()?.port}`, table };
      };
      const headerSets: (Record<string, string> | undefined)[] = [
        undefined,
        { 'Sec-Fetch-Site': 'same-origin' },
        { 'Sec-Fetch-Site': 'none' },
        { 'Sec-Fetch-Site': 'same-site' },
        { 'Sec-Fetch-Site': 'cross-site' },
        { 'Sec-Fetch-Site': 'cross-site', Origin: 'https://trusted.example' },
        { Origin: 'https://evil.example' },
        { Origin: 'https://trusted.example' },
      ];
      for (const options of [
        {},
        { problemDetails: true },
        { originGuard: { allowSameSite: false, trustedOrigins: ['https://trusted.example'] } },
        { originGuard: { mode: 'report' as const } },
      ] satisfies ServerOptions[]) {
        const native = await start(options, false);
        const pipeline = await start(options, true);
        expect(Object.keys(native.table['/users/:id'] ?? {}).sort()).toEqual([
          'DELETE',
          'GET',
          'OPTIONS',
          'PATCH',
          'POST',
          'PUT',
        ]);
        for (const headers of headerSets) {
          for (const [method, path] of [
            ['PUT', '/users/7'],
            ['DELETE', '/health'],
            ['POST', '/health'],
            ['PATCH', '/users/7'],
            ['GET', '/items'],
            ['PUT', '/items'],
          ] as const) {
            const expected = await answerOf(pipeline.base, method, path, headers);
            const sent = headers;
            expect({ options, sent, method, path, ...(await answerOf(native.base, method, path, headers)) }).toEqual({
              options,
              sent,
              method,
              path,
              ...expected,
            });
          }
        }
        // A cross-site write is refused, as the guard refuses it on the pipeline.
        if (Object.keys(options).length === 0) {
          expect((await answerOf(native.base, 'PUT', '/users/7', { Origin: 'https://evil.example' })).status).toBe(403);
          expect((await answerOf(native.base, 'PUT', '/users/7')).status).toBe(405);
        }
      }
      // With logger(), every answer and its log records are the pipeline's: logger() acts on those requests.
      const sink = new MemorySink();
      setRootLogger(new Logger([sink]));
      setLogLevel('debug');
      try {
        const native = await start({}, false, true);
        const pipeline = await start({}, true, true);
        for (const headers of headerSets) {
          for (const [method, path] of [
            ['PUT', '/users/7'],
            ['DELETE', '/health'],
          ] as const) {
            sink.clear();
            const expected = await answerOf(pipeline.base, method, path, headers);
            const expectedRecords = records(sink.entries);
            sink.clear();
            const actual = await answerOf(native.base, method, path, headers);
            const sent = headers;
            expect({ sent, method, path, ...actual, records: records(sink.entries) }).toEqual({
              sent,
              method,
              path,
              ...expected,
              records: expectedRecords,
            });
          }
        }
      } finally {
        resetDefaultLogger();
        resetLoggerConfig();
      }
    },
  );

  specTest(
    "an endpoint's .inject() map is read when its handler is built",
    { feature, requirement: 'inject-map-at-build', check: 'an-inject-map-is-read-when-the-handler-is-built' },
    async () => {
      class Greeting {
        readonly text = 'hello';
      }
      class Farewell {
        readonly text = 'bye';
      }
      class Missing {}
      const tokens: Record<string, unknown> = { greeting: Greeting };
      const seen: string[][] = [];
      const greet = endpoint()
        .inject(tokens as { greeting: typeof Greeting })
        .handle((ctx) => {
          seen.push(Object.keys(ctx.deps));
          return { text: ctx.deps.greeting.text };
        });
      // Added after the handler was built: not resolved.
      tokens['farewell'] = Farewell;
      const missing = endpoint()
        .inject({ missing: Missing })
        .handle(() => ({ reached: true }));
      const server = http({ port: 0 });
      const app = application()
        .provide(Greeting, () => new Greeting())
        .provide(Farewell, () => new Farewell())
        .use(server)
        .use(api({ autoScan: false }).register('greet', greet, 'GET').register('missing', missing, 'GET'));
      started.push(app);
      await app.start();
      const base = `http://localhost:${server.getServer()?.port}`;
      for (let i = 0; i < 2; i++) {
        const res = await fetch(`${base}/greet`);
        expect({ status: res.status, body: await res.json() }).toEqual({ status: 200, body: { text: 'hello' } });
      }
      expect(seen).toEqual([['greeting'], ['greeting']]);
      // A token no container provides fails the request, as before.
      const failed = await fetch(`${base}/missing`);
      expect(failed.status).toBe(500);
    },
  );
});
