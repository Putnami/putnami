import { afterEach, describe, expect } from 'bun:test';
import { mkdtempSync, readFileSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { Logger, resetDefaultLogger, resetLoggerConfig, setLogLevel, setRootLogger } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { MemorySink } from '@putnami/runtime/testing';
import type { Plugin } from '../../src/application';
import { logger } from '../../src/http/logger.plugin';
import { emitRoutes, type GeneratedRoutes, routeShapeFingerprint } from '../../src/http/route-generation';
import { telemetry } from '../../src/telemetry/telemetry.plugin';
import * as bareRoutes from './generated-routes/bare.routes.gen';
import * as matchedRoutes from './generated-routes/matched.routes.gen';
import * as offRoutes from './generated-routes/off.routes.gen';
import { type ReferenceConfig, referenceApp } from './generated-routes/reference-app';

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
afterEach(async () => {
  while (stops.length > 0) await stops.pop()?.();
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
        // Each line that runs a feature names the option that switched it on.
        for (const text of code.split('\n')) {
          if (/rt\.(inContext|compiled)\(/.test(text)) expect(text).toMatch(/\/\/ .*(http|platform)\(\{/);
        }
      }
      expect(await generated('matched')).toContain('http({ securityHeaders }): passes, leave');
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
      for (const option of ['securityHeaders', 'originGuard', 'requestTimeoutMs', 'rt.compiled']) {
        expect(bare).not.toContain(option);
      }
      expect(bare).toContain('http({ asyncContext }): on');
      const off = await generated('off');
      expect(off).not.toContain('inContext');
      expect(off).toContain('http({ asyncContext }): off');
      // The origin guard lets every safe method pass: it emits on the POST route alone.
      const matched = await generated('matched');
      expect(matched.match(/originGuard/g)).toHaveLength(1);
    },
  );

  specTest(
    'a generated route answers as the compiled route',
    { ...requirement, check: 'a-generated-route-answers-as-the-compiled-route' },
    async () => {
      // A module emitted now, served as a build would serve it: the routes of the negotiating server.
      const emitted = join(mkdtempSync(join(tmpdir(), 'generated-routes-')), 'negotiated.routes.gen.ts');
      writeFileSync(emitted, await generated('negotiated'));
      const modules = { ...golden, negotiated: (await import(emitted)) as GeneratedRoutes };
      expect(readFileSync(emitted, 'utf8')).toContain('rt.negotiated(');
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
