import { afterEach, describe, expect, it } from 'bun:test';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { Logger, resetDefaultLogger, resetLoggerConfig, setLogLevel, setRootLogger } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { MemorySink } from '@putnami/runtime/testing';
import type { Plugin } from '../../src/application';
import { application } from '../../src/application';
import { http } from '../../src/http/http.plugin';
import type { HttpRequestContext } from '../../src/http/http-context.type';
import { HttpResponse } from '../../src/http/http-response';
import { logger } from '../../src/http/logger.plugin';
import { middlewareFromForm } from '../../src/http/middleware-form';
import {
  emitRoutes,
  type GeneratedRouteShape,
  type GeneratedRoutes,
  type RouteRuntime,
  routeShapeFingerprint,
  type ServerRouteShape,
} from '../../src/http/route-generation';
import { telemetry } from '../../src/telemetry/telemetry.plugin';
import * as bareRoutes from './generated-routes/bare.routes.gen';
import * as matchedRoutes from './generated-routes/matched.routes.gen';
import * as offRoutes from './generated-routes/off.routes.gen';
import { CONFIGS, type ReferenceConfig, referenceApp } from './generated-routes/reference-app';

const requirement = { feature: 'typescript/generated-routes', requirement: 'generated-route' } as const;

/** The golden files: the routes generated for the reference application, written again with UPDATE_GOLDEN=1. */
const GOLDEN = join(import.meta.dir, 'generated-routes');
const golden: Record<'bare' | 'matched' | 'off', GeneratedRoutes> = {
  bare: bareRoutes,
  matched: matchedRoutes,
  off: offRoutes,
};

const USER_ID = '3f1c2a4e-8b7d-4c1e-9a2b-5d6e7f8a9b0c';
const seeded = () =>
  new Map([[USER_ID, { id: USER_ID, email: 'ada@example.com', name: 'Ada', age: 36 }]]) as Map<
    string,
    { id: string; email: string; name: string; age: number }
  >;

const stops: (() => Promise<void>)[] = [];

/** The temporary directories of the modules a test emitted, removed after it. */
const emittedDirs: string[] = [];

/** The module of `code`, written and imported as a build would serve it. */
async function importRoutes(code: string): Promise<GeneratedRoutes> {
  const dir = mkdtempSync(join(tmpdir(), 'generated-routes-'));
  emittedDirs.push(dir);
  const path = join(dir, 'routes.gen.ts');
  writeFileSync(path, code);
  return (await import(path)) as GeneratedRoutes;
}
afterEach(async () => {
  while (stops.length > 0) await stops.pop()?.();
  for (const dir of emittedDirs.splice(0)) rmSync(dir, { recursive: true, force: true });
  resetDefaultLogger();
  resetLoggerConfig();
});

/** Starts the reference application in `config`, serving `routes` when given, and returns its base URL. */
async function start(config: ReferenceConfig, routes?: GeneratedRoutes, plugins: Plugin[] = []) {
  const reference = referenceApp(config, routes, seeded(), plugins);
  await reference.app.start();
  stops.push(() => reference.app.stop());
  return { ...reference, base: `http://localhost:${reference.server.getServer()?.port}` };
}

/** The lines that run a feature: each names the option that switched it on. */
const RUNS_A_FEATURE =
  /rt\.(inContext|form|bound|refusal|held)\(|performance\.now|F\d+_\d+\.(passes|answer|enter|leave|fail)\(/;

/** Expects each line of `code` that runs a feature to name the option that switched it on. */
function expectNamedLines(code: string): void {
  for (const text of code.split('\n')) {
    if (RUNS_A_FEATURE.test(text)) {
      expect(text).toMatch(/\/\/ .*((http|platform|test)\(\{|the route's maxBodySizeBytes)/);
    }
  }
}

/** The routes `config`'s reference application generates. */
async function generated(config: ReferenceConfig, plugins: Plugin[] = []): Promise<string> {
  const { server } = await start(config, undefined, plugins);
  const shape = server.routeShape();
  if (!shape) throw new Error('the server compiled no route shape');
  return emitRoutes(shape);
}

/** The requests both servers answer, each with what may differ between two runs removed. */
const CORPUS: { name: string; path: string; init?: RequestInit }[] = [
  { name: 'list', path: '/users' },
  { name: 'list a page', path: '/users?limit=1&offset=0' },
  { name: 'list with an invalid query', path: '/users?limit=many' },
  { name: 'get', path: `/users/${USER_ID}` },
  { name: 'get an unknown user', path: '/users/00000000-0000-4000-8000-000000000000' },
  { name: 'get an invalid id', path: '/users/not-a-uuid' },
  { name: 'get an encoded id', path: `/users/${USER_ID.replace('3f', '%33f')}` },
  { name: 'head', path: `/users/${USER_ID}`, init: { method: 'HEAD' } },
  {
    name: 'create',
    path: '/users',
    init: {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ email: 'grace@example.com', name: 'Grace', age: 45 }),
    },
  },
  {
    name: 'create an invalid user',
    path: '/users',
    init: { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: '{"email":"nope"}' },
  },
  {
    name: 'create cross-site',
    path: '/users',
    init: {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        Origin: 'https://elsewhere.example',
        'Sec-Fetch-Site': 'cross-site',
      },
      body: JSON.stringify({ email: 'eve@example.com', name: 'Eve', age: 30 }),
    },
  },
  { name: 'delete, a method no route serves', path: `/users/${USER_ID}`, init: { method: 'DELETE' } },
  { name: 'liveness', path: '/livez' },
  { name: 'a synchronous answer', path: '/answers/sync' },
  { name: 'an empty answer', path: '/answers/empty' },
  { name: 'a throw', path: '/answers/throws' },
  { name: 'a thenable', path: '/answers/thenable' },
  { name: 'a plain route', path: '/plain' },
  { name: 'an accepted type', path: '/page', init: { headers: { Accept: 'text/html' } } },
  { name: 'a refused type', path: '/page', init: { headers: { Accept: 'application/json' } } },
];

/** What a response answers, with the generated ids, the date and a development stack (its frames name the route's functions) removed. */
async function answerOf(response: Response) {
  const headers = [...response.headers].filter(([name]) => name !== 'date' && name !== 'content-length');
  const body = (await response.text())
    .replace(/"id":"[0-9a-f-]{36}"/g, (id) => (id.includes(USER_ID) ? id : '"id":"<generated>"'))
    .replace(/"stack":"(?:[^"\\]|\\.)*"/g, '"stack":"<frames>"');
  return { status: response.status, headers, body };
}

async function answersOf(base: string) {
  const answers: Record<string, unknown> = {};
  for (const { name, path, init } of CORPUS) answers[name] = await answerOf(await fetch(`${base}${path}`, init));
  return answers;
}

describe('generated routes', () => {
  specTest(
    'each route compiles to one function that names its options',
    { ...requirement, check: 'each-route-compiles-to-one-function-that-names-its-options' },
    async () => {
      for (const config of ['bare', 'matched', 'off'] as const) {
        const code = await generated(config);
        const path = join(GOLDEN, `${config}.routes.gen.ts`);
        if (process.env['UPDATE_GOLDEN'] === '1') writeFileSync(path, code);
        // The golden file is the code the reference application generates: a change to it shows in its diff.
        expect(code).toBe(readFileSync(path, 'utf8'));
        for (const route of ['GET_users', 'POST_users', 'GET_users_id', 'GET_answers_thenable', 'GET_plain']) {
          expect(code.match(new RegExp(`function ${route}\\(`, 'g'))).toHaveLength(1);
        }
        expectNamedLines(code);
      }
      expect(await generated('matched')).toContain('http({ securityHeaders }): leave');
      // The framework's other forms name their plugin too.
      const observed = await generated('bare', [
        logger(),
        telemetry({ enabled: true, endpoint: 'http://127.0.0.1:9' }),
      ]);
      expect(observed).toContain('logger()');
      expect(observed).toContain('telemetry()');
      expect(observed).not.toContain('a middleware of the application');
    },
  );

  specTest(
    'a switched-off feature emits no line',
    { ...requirement, check: 'a-switched-off-feature-emits-no-line' },
    async () => {
      const bare = await generated('bare');
      for (const option of ['securityHeaders', 'originGuard', 'requestTimeoutMs', 'maxBodySizeBytes', 'rt.form(']) {
        expect(bare).not.toContain(option);
      }
      expect(bare).toContain('http({ asyncContext }): on');
      const off = await generated('off');
      expect(off).not.toContain('inContext');
      expect(off).toContain('http({ asyncContext }): off');
      // The origin guard lets every safe method pass, and only a method with a body has one to bound:
      // both emit on the POST route alone.
      const matched = await generated('matched');
      for (const section of matched.split('\n\n')) {
        const post = section.includes('// POST /users');
        expect(section.includes('originGuard')).toBe(post);
        expect(section.includes('maxBodySizeBytes')).toBe(post);
      }
    },
  );

  specTest(
    'a generated route answers as the compiled route',
    { ...requirement, check: 'a-generated-route-answers-as-the-compiled-route' },
    async () => {
      // A module emitted now, served as a build would serve it: the routes of the negotiating server.
      const negotiated = await generated('negotiated');
      expect(negotiated).toContain('rt.negotiated(');
      const modules = { ...golden, negotiated: await importRoutes(negotiated) };
      for (const config of ['bare', 'matched', 'off', 'negotiated'] as const) {
        const sink = new MemorySink();
        setRootLogger(new Logger([sink]));
        setLogLevel('debug');
        const compiled = await start(config);
        const served = await start(config, modules[config]);
        const listed = sink.entries.find((entry) => entry.message === 'generated routes');
        expect((listed?.data?.[0] as Record<string, unknown> | undefined)?.['served']).toContain('GET /users/:id');
        expect(await answersOf(served.base)).toEqual(await answersOf(compiled.base));
      }
    },
  );

  specTest(
    'another server shape keeps the compiled route and logs why',
    { ...requirement, check: 'another-server-shape-keeps-the-compiled-route-and-logs-why' },
    async () => {
      expect(bareRoutes.fingerprint).not.toBe(matchedRoutes.fingerprint);
      const sink = new MemorySink();
      setRootLogger(new Logger([sink]));
      setLogLevel('debug');
      const compiled = await start('matched');
      // The routes of the bare server, given to the matched one: it serves its compiled routes.
      const served = await start('matched', bareRoutes);
      const refused = sink.entries.find(
        (entry) => entry.message === 'generated routes not served: the compiled routes answer',
      );
      expect(refused?.level).toBe('warn');
      expect(String((refused?.data?.[0] as Record<string, unknown> | undefined)?.['reason'])).toContain(
        bareRoutes.fingerprint,
      );
      expect(sink.entries.some((entry) => entry.message === 'generated routes')).toBe(false);
      expect(await answersOf(served.base)).toEqual(await answersOf(compiled.base));

      // A module whose fingerprint matches but whose routes the server did not compile: the same fallback.
      const shape = compiled.server.routeShape();
      if (!shape) throw new Error('the server compiled no route shape');
      const stray: GeneratedRoutes = {
        fingerprint: routeShapeFingerprint(shape),
        createRoutes: (rt) => {
          rt.route('GET', '/nowhere');
          return {};
        },
      };
      const strayServed = await start('matched', stray);
      const reasons = sink.entries
        .filter((entry) => entry.message === 'generated routes not served: the compiled routes answer')
        .map((entry) => String((entry.data?.[0] as Record<string, unknown> | undefined)?.['reason']));
      expect(reasons.at(-1)).toBe('the server compiled no route GET /nowhere');
      expect((await fetch(`${strayServed.base}/users/${USER_ID}`)).status).toBe(200);
    },
  );
});

describe('generated routes with forms and a deadline', () => {
  const inlined = { ...requirement, requirement: 'inlined-protections' } as const;

  /**
   * What the forms did, in order, as `<request> <form>.<hook>`: a request is
   * named by its `x-id` header, so a hook that runs late (the slow route
   * after its 408) is not counted on another request.
   */
  const events: string[] = [];
  /** Records that `name`'s `hook` ran on `ctx`'s request. */
  const record = (ctx: HttpRequestContext, event: string) => events.push(`${ctx.headers.get('x-id')} ${event}`);
  /** The slow route's pending answers, released by the test once its 408 answered. */
  const slowWaiting: (() => void)[] = [];

  /**
   * A form that runs every hook and records it; the request's `x-throw`
   * header names the hook that throws (`outer.leave`), its `x-answer` the
   * form that answers before the handler.
   */
  const recording = (name: string) =>
    middlewareFromForm<string>({
      option: `test({ ${name} })`,
      passes: (ctx) => {
        record(ctx, `${name}.passes`);
        if (ctx.headers.get('x-throw') === `${name}.passes`) throw new Error(`${name}.passes`);
        return ctx.headers.get('x-pass') === name;
      },
      answer: (ctx) => {
        record(ctx, `${name}.answer`);
        if (ctx.headers.get('x-throw') === `${name}.answer`) throw new Error(`${name}.answer`);
        if (ctx.headers.get('x-answer') !== name) return undefined;
        const early = HttpResponse.json({ answeredBy: name }, { status: 202 });
        return ctx.headers.get('x-async') === '1' ? Promise.resolve(early) : early;
      },
      enter: (ctx) => {
        record(ctx, `${name}.enter`);
        if (ctx.headers.get('x-throw') === `${name}.enter`) throw new Error(`${name}.enter`);
        return `${name}-state`;
      },
      leave: (ctx, response, state) => {
        record(ctx, `${name}.leave(${state})`);
        if (ctx.headers.get('x-throw') === `${name}.leave`) throw new Error(`${name}.leave`);
        response?.setHeader(`x-${name}`, String(state));
        return response;
      },
      fail: (ctx, error, state) => {
        record(ctx, `${name}.fail(${state}, ${error instanceof Error ? error.message : String(error)})`);
        if (ctx.headers.get('x-throw') === `${name}.fail`) throw new Error(`${name}.fail`);
      },
    });

  /** The servers the forms run on: with a deadline in an async context, with neither, and with no async context. */
  const VARIANTS = {
    // Wide enough for every other request on a loaded runner: only the slow route reaches it.
    deadline: { requestTimeoutMs: 1000 },
    'no deadline': { requestTimeoutMs: 0 },
    'no async context': { requestTimeoutMs: 0, asyncContext: false },
  } as const;
  type Variant = keyof typeof VARIANTS;

  /** An application whose routes run two recording forms, on the server of `variant`. */
  function formsApp(variant: Variant, routes?: GeneratedRoutes) {
    const server = http({ ...CONFIGS.bare, ...VARIANTS[variant], port: 0, ...(routes ? { routes } : {}) });
    server.use(recording('outer')).use(recording('inner'));
    server.get('/sync', () => ({ sync: true }));
    server.get('/async', async () => ({ async: true }));
    server.get('/throws', () => {
      throw new Error('handler');
    });
    server.get(
      '/slow',
      () =>
        new Promise((resolve) => {
          slowWaiting.push(() => resolve({ slow: true }));
        }),
    );
    server.post('/echo', async (ctx) => ({ echo: await ctx.req.text() }));
    return { app: application().use(server), server };
  }

  async function startForms(variant: Variant, routes?: GeneratedRoutes) {
    const { app, server } = formsApp(variant, routes);
    await app.start();
    stops.push(() => app.stop());
    return `http://localhost:${server.getServer()?.port}`;
  }

  /** Each request of the corpus: what it answers, and what the forms did. */
  async function formsAnswers(base: string, variant: Variant) {
    const requests: [string, RequestInit][] = [
      ['/sync', {}],
      ['/async', {}],
      ['/throws', {}],
    ];
    if (variant === 'deadline') requests.push(['/slow', {}]);
    requests.push(['/echo', { method: 'POST', body: 'hello' }]);
    for (const form of ['outer', 'inner']) {
      requests.push(['/sync', { headers: { 'x-pass': form } }]);
      requests.push(['/sync', { headers: { 'x-answer': form } }]);
      requests.push(['/async', { headers: { 'x-answer': form, 'x-async': '1' } }]);
      for (const hook of ['passes', 'answer', 'enter', 'leave', 'fail']) {
        requests.push(['/sync', { headers: { 'x-throw': `${form}.${hook}` } }]);
        requests.push(['/throws', { headers: { 'x-throw': `${form}.${hook}` } }]);
      }
    }
    const answers: unknown[] = [];
    for (const [index, [path, init]] of requests.entries()) {
      const id = String(index);
      const headers = { ...(init.headers as Record<string, string> | undefined), 'x-id': id };
      const answer = await answerOf(await fetch(`${base}${path}`, { ...init, headers }));
      // The slow route answered its 408: its handler is released, and its late hooks are tagged with its own id.
      for (const release of slowWaiting.splice(0)) release();
      const own = events.filter((event) => event.startsWith(`${id} `)).map((event) => event.slice(id.length + 1));
      answers.push({ path, init, answer, events: own });
    }
    events.length = 0;
    return answers;
  }

  specTest(
    'a generated route runs its forms and deadline in its own lines',
    { ...inlined, check: 'a-generated-route-runs-its-forms-and-deadline-in-its-own-lines' },
    async () => {
      // The compiled path is not called: the forms, the deadline and the bound are the route's own lines.
      const matched = readFileSync(join(GOLDEN, 'matched.routes.gen.ts'), 'utf8');
      expect(matched).not.toContain('rt.compiled');
      for (const text of ['rt.form(R', '.leave(ctx', 'rt.held(ctx, answer, arrivedAt)', 'rt.bound(ctx)']) {
        expect(matched).toContain(text);
      }
      for (const variant of Object.keys(VARIANTS) as Variant[]) {
        const emitting = formsApp(variant);
        await emitting.app.start();
        const shape = emitting.server.routeShape();
        await emitting.app.stop();
        if (!shape) throw new Error('the server compiled no route shape');
        const code = emitRoutes(shape);
        for (const hook of ['passes', 'answer', 'enter', 'leave', 'fail']) {
          expect(code).toContain(`test({ inner }): ${hook}`);
        }
        expect(code).toContain(variant === 'deadline' ? 'rt.held(' : 'rt.finish(');
        expectNamedLines(code);
        const routes = await importRoutes(code);
        const compiled = await startForms(variant);
        const served = await startForms(variant, routes);
        // Each hook runs, answers and fails as on the compiled route; the slow route answers 408 on both.
        const answers = await formsAnswers(served, variant);
        expect(answers).toEqual(await formsAnswers(compiled, variant));
        if (variant === 'deadline') expect(JSON.stringify(answers)).toContain('"status":408');
      }
    },
  );

  it('names the limit that bounds a body, and emits no bound when none does', async () => {
    /** The lines of the POST route a server with `limit` generates, with `own` as the route's limit. */
    async function postLines(limit: number, own?: number): Promise<string[]> {
      const server = http({ ...CONFIGS.bare, maxBodySizeBytes: limit, port: 0 });
      server.post('/upload', () => ({ ok: true }), own === undefined ? undefined : { maxBodySizeBytes: own });
      const app = application().use(server);
      await app.start();
      const shape = server.routeShape();
      await app.stop();
      if (!shape) throw new Error('the server compiled no route shape');
      return emitRoutes(shape)
        .split('\n')
        .filter((text) => /rt\.(bound|refusal)\(/.test(text));
    }
    // A server whose limit bounds nothing, and a route that sets none: no line, as with the bound off.
    for (const limit of [0, -1, Number.POSITIVE_INFINITY]) expect(await postLines(limit)).toEqual([]);
    expect(await postLines(0, 0)).toEqual([]);
    // The server's limit, named as its option.
    const server = await postLines(1024);
    expect(server).toHaveLength(2);
    for (const text of server) expect(text).toContain('// http({ maxBodySizeBytes }): on');
    // The route's own limit, with the server's bound lifted or not, and a route that lifts the server's.
    for (const [limit, own] of [
      [0, 64],
      [Number.POSITIVE_INFINITY, 64],
      [1024, 64],
      [1024, 0],
    ] as const) {
      const lines = await postLines(limit, own);
      expect(lines).toHaveLength(2);
      for (const text of lines) expect(text).toContain("// the route's maxBodySizeBytes: on");
    }
  });

  it("settles a form's answer past the forms' block: their fail hooks run once", async () => {
    // Three forms, outermost first: `a` fails, `b` leaves by throwing and fails, `c` answers.
    const shape: ServerRouteShape = {
      asyncContext: false,
      deadlines: false,
      routes: [
        {
          method: 'GET',
          route: 'x',
          bunPath: '/x',
          params: [],
          forms: [
            { option: 'test({ a })', hooks: ['fail'] },
            { option: 'test({ b })', hooks: ['leave', 'fail'] },
            { option: 'test({ c })', hooks: ['answer'] },
          ],
          anyAccept: true,
          endpoint: false,
          bodyBound: undefined,
        },
      ],
    };
    const calls: string[] = [];
    const form = (name: string) => ({
      passes: () => false,
      answer: () => {
        calls.push(`${name}.answer`);
        return HttpResponse.json({ early: true });
      },
      enter: () => undefined,
      leave: () => {
        calls.push(`${name}.leave`);
        throw new Error(`${name}.leave`);
      },
      fail: (_ctx: unknown, error: unknown) => {
        calls.push(`${name}.fail(${(error as Error).message})`);
      },
    });
    const forms = [form('a'), form('b'), form('c')];
    const rt = {
      route: () => ({ handler: () => ({}) }),
      form: (_route: unknown, index: number) => forms[index],
      context: () => ({}),
      // The answer of the error fails at once, as an answer whose body cannot be written.
      answerError: (_ctx: unknown, error: unknown) => {
        calls.push(`answerError(${(error as Error).message})`);
        throw new Error('unanswerable');
      },
      finish: (_ctx: unknown, answer: unknown) => answer,
    } as unknown as RouteRuntime;
    const routes = await importRoutes(emitRoutes(shape));
    const table = routes.createRoutes(rt);
    const answer = table['/x']?.['GET']?.({ method: 'GET' } as never, {} as never);
    await expect(answer).rejects.toThrow('unanswerable');
    // As CompiledRequest runs them: `b` leaves, `a` sees its error, and the error's answer fails once.
    expect(calls).toEqual(['c.answer', 'b.leave', 'a.fail(b.leave)', 'answerError(b.leave)']);
  });

  it('emitRoutes refuses a route text it cannot write', () => {
    const route: GeneratedRouteShape = {
      method: 'GET',
      route: 'users',
      bunPath: '/users',
      params: [],
      forms: [],
      anyAccept: true,
      endpoint: false,
      bodyBound: undefined,
    };
    const shape = (changed: Partial<GeneratedRouteShape>): ServerRouteShape => ({
      asyncContext: true,
      deadlines: false,
      routes: [{ ...route, ...changed }],
    });
    expect(() => emitRoutes(shape({}))).not.toThrow();
    expect(() => emitRoutes(shape({ method: 'GET; process.exit()' }))).toThrow('is not an HTTP method token');
    expect(() => emitRoutes(shape({ route: 'users\nprocess.exit()' }))).toThrow('line terminator');
    expect(() => emitRoutes(shape({ bunPath: '/users\u2028x' }))).toThrow('line terminator');
    expect(() => emitRoutes(shape({ params: ['id = 1'] }))).toThrow('is not a name');
  });
});
