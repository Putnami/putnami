import { afterEach, describe, expect, it } from 'bun:test';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { connect } from 'node:net';
import { join } from 'node:path';
import {
  type LogEntry,
  Logger,
  observeLogRecords,
  resetDefaultLogger,
  resetLoggerConfig,
  setLogLevel,
  setRootLogger,
  HttpException,
  tryContext,
} from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { MemorySink } from '@putnami/runtime/testing';
import { api } from '../../src/api';
import { endpoint } from '../../src/api/route/endpoint';
import type { Plugin } from '../../src/application';
import { application } from '../../src/application';
import { HttpPlugin, http } from '../../src/http/http.plugin';
import { copyRequestContext, REQUEST_ABORT_HOOKS } from '../../src/http/http-context.builder';
import type { HttpRequestContext } from '../../src/http/http-context.type';
import { HttpResponse } from '../../src/http/http-response';
import { logger } from '../../src/http/logger.plugin';
import type { LoggerOptions } from '../../src/http/logger.middleware';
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
import { buildRoutes } from './generated-routes/build-routes';
import { CONFIGS, type ReferenceConfig, referenceApp } from './generated-routes/reference-app';

const requirement = { feature: 'typescript/generated-routes', requirement: 'generated-route' } as const;

/** The golden files: the routes the build writes for the reference application, written again with UPDATE_GOLDEN=1. */
const GOLDEN = join(import.meta.dir, 'generated-routes');
const golden: Record<'bare' | 'matched' | 'off', GeneratedRoutes> = {
  bare: bareRoutes,
  matched: matchedRoutes,
  off: offRoutes,
};

const USER_ID = '3f1c2a4e-8b7d-4c1e-9a2b-5d6e7f8a9b0c';
/** A second seeded user, the one the parity requests delete. */
const OTHER_ID = '7a9e4b2c-1d3f-4e5a-8b6c-9d0e1f2a3b4c';
/** A valid v4 id no user has. */
const UNKNOWN_ID = '00000000-0000-4000-8000-000000000000';
const KNOWN_IDS = new Set([USER_ID, OTHER_ID, UNKNOWN_ID]);
const seeded = () =>
  new Map([
    [USER_ID, { id: USER_ID, email: 'ada@example.com', name: 'Ada', age: 36 }],
    [OTHER_ID, { id: OTHER_ID, email: 'bob@example.com', name: 'Bob', age: 41 }],
  ]) as Map<string, { id: string; email: string; name: string; age: number }>;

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
/**
 * The init of a request whose effects a test counts: the records it logs, the code it enters, the
 * responses it builds. Bun's fetch replays a GET on a new connection when a reused keep-alive socket
 * closes after the request went out, so the server would serve it twice for one answer; a connection
 * of its own makes each count that of its one request.
 */
const OWN_CONNECTION = { keepalive: false } as const;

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
      expect(text).toMatch(/\/\/ .*((http|platform|test)\(\{|telemetry\(\)|the route's maxBodySizeBytes)/);
    }
  }
}

/** The routes the build writes for `config`'s reference application, from its source, without serving. */
async function generated(config: ReferenceConfig, plugins: Plugin[] = []): Promise<string> {
  return (await buildRoutes(config, { plugins })).code;
}

/** Where a module's routes of the shape the environment's telemetry gives start. */
const WITH_ENVIRONMENT_TELEMETRY = '\n/**\n * The same server once the environment switches telemetry on at start';

/** The routes of the source's own shape in `code`, without those it carries for the environment's telemetry. */
function sourceRoutes(code: string): string {
  return code.split(WITH_ENVIRONMENT_TELEMETRY)[0] as string;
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
  { name: 'delete', path: `/users/${USER_ID}`, init: { method: 'DELETE' } },
  { name: 'liveness', path: '/livez' },
  { name: 'a synchronous answer', path: '/answers/sync' },
  { name: 'a synchronous answer that reads few fields', path: '/answers/fields/ada' },
  { name: 'a synchronous answer that reads its query', path: '/answers/query?q=1' },
  { name: 'an empty answer', path: '/answers/empty' },
  { name: 'a throw', path: '/answers/throws' },
  { name: 'a thenable', path: '/answers/thenable' },
  { name: 'a plain route', path: '/plain' },
  { name: 'an accepted type', path: '/page', init: { headers: { Accept: 'text/html' } } },
  { name: 'a refused type', path: '/page', init: { headers: { Accept: 'application/json' } } },
];

/** What a response answers, with the generated ids, the date and a development stack (its frames name the route's functions) removed. */
async function answerOf(response: Response) {
  return normalized(response.status, response.headers, new Uint8Array(await response.arrayBuffer()));
}

/**
 * `exact`: the differential corpus compares Content-Length too, the one header a HEAD answer
 * carries its length in, and the body's bytes, not only its decoded text (two invalid UTF-8
 * sequences decode alike), unless the body held a value removed here.
 */
function normalized(status: number, all: Headers, bytes: Uint8Array, exact = false) {
  const text = new TextDecoder().decode(bytes);
  const body = text
    .replace(/"id":"[0-9a-f-]{36}"/g, (id) => (KNOWN_IDS.has(id.slice(6, 42)) ? id : '"id":"<generated>"'))
    .replace(/&quot;id&quot;: &quot;[0-9a-f-]{36}&quot;/g, (id) =>
      KNOWN_IDS.has(id.slice(-42, -6)) ? id : '&quot;id&quot;: <generated>',
    )
    // Any other generated id, in whatever form a negotiated answer writes it.
    // A YAML answer quotes an id or not, by what it looks like: the quotes go with it.
    .replace(/("?)([0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12})\1/g, (id, _quote, bare) =>
      KNOWN_IDS.has(bare) ? id : '<generated>',
    )
    .replace(/"stack":"(?:[^"\\]|\\.)*"/g, '"stack":"<frames>"')
    // The development error page: its stack names the route's functions, its request the server's port.
    .replace(/<h2>Stack Trace<\/h2>[\s\S]*?<\/section>/g, '<h2>Stack Trace</h2><frames></section>')
    .replace(/localhost:\d+/g, 'localhost:<port>');
  const untouched = exact && body === text;
  // traceresponse is masked: each request takes its own ids, and its sampled
  // flag follows the environment's telemetry, which one side of a compare lacks.
  const headers = [...all]
    .filter(([name]) => name !== 'date' && (untouched || name !== 'content-length'))
    .map(([name, value]): [string, string] =>
      name === 'traceresponse'
        ? [name, value.replace(/^00-[0-9a-f]{32}-[0-9a-f]{16}-[0-9a-f]{2}$/, '00-<trace>-<span>-<flags>')]
        : [name, value],
    );
  return untouched ? { status, headers, body, bytes: Bun.hash(bytes).toString(16) } : { status, headers, body };
}

async function answersOf(base: string) {
  const answers: Record<string, unknown> = {};
  for (const { name, path, init } of CORPUS) answers[name] = await answerOf(await fetch(`${base}${path}`, init));
  return answers;
}

/** The modules the build writes for the corpus runs, by {@link corpusModuleKey}, imported as a server imports them. */
async function emittedModules(runs: readonly CorpusRun[]): Promise<Map<string, GeneratedRoutes>> {
  const dir = mkdtempSync(join(tmpdir(), 'generated-routes-'));
  try {
    const modules = new Map<string, GeneratedRoutes>();
    for (const run of runs) {
      const key = corpusModuleKey(run);
      if (modules.has(key)) continue;
      const emitted = join(dir, `${modules.size}.routes.gen.ts`);
      writeFileSync(emitted, await generated(run.config, corpusPlugins(run, 0)));
      modules.set(key, (await import(emitted)) as GeneratedRoutes);
    }
    return modules;
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

/**
 * How long the slow route waits under the `deadline` configuration: well past its 1 s request
 * timeout, so that a loaded runner cannot make it answer in time, nor the timeout cut a fast probe.
 */
const SLOW_MS = 2500;

/**
 * A route beside the reference application's that answers after `waitMs`: the request deadline
 * acts on it. Where no deadline is short, it waits for nothing: the probe stays fast.
 */
function slowRoute(waitMs: number): Plugin {
  return api({ autoScan: false }).register(
    'answers/slow',
    endpoint().handle(async () => {
      if (waitMs > 0) await Bun.sleep(waitMs);
      return { late: true };
    }),
    'GET',
  );
}

/**
 * A request of the differential corpus. `body` is a text, or `oversized` (a JSON user whose name
 * alone fills the 1 MiB default limit, so the whole is past it, sent with its Content-Length) or `streamed` (the same
 * user, chunked without a Content-Length through `fetch`; a raw socket sends it with one).
 * `large` is the parity request's 1.1 MB body.
 * A request whose path `fetch` would rewrite (dot segments) goes on a raw socket, as written.
 */
interface Probe {
  name: string;
  method: string;
  path: string;
  headers?: Record<string, string>;
  body?: string;
}

const LIMIT = 1_048_576;
const JSON_TYPE = { 'Content-Type': 'application/json' };
const GRACE = JSON.stringify({ email: 'grace@example.com', name: 'Grace', age: 45 });
const OVERSIZED = JSON.stringify({ email: 'big@example.com', name: 'x'.repeat(LIMIT), age: 1 });
/** The parity request's body: 1.1 MB of JSON. */
const LARGE = JSON.stringify({ email: 'big@example.com', name: 'x'.repeat(1_100_000), age: 1 });
const CROSS_SITE = { Origin: 'https://elsewhere.example', 'Sec-Fetch-Site': 'cross-site' };

const EVIL = 'https://evil.example';

/**
 * The 22 parity requests of the Elysia comparison, on the reference application's users,
 * in their order: health, create, the body and origin protections, reads, an update and a delete
 * with and without a foreign origin, HEAD, OPTIONS, 405 and 404. `ORIGIN` stands for the
 * server's own origin.
 */
const PARITY: Probe[] = [
  { name: 'health', method: 'GET', path: '/livez' },
  { name: 'create', method: 'POST', path: '/users', headers: JSON_TYPE, body: GRACE },
  { name: 'create with bad JSON', method: 'POST', path: '/users', headers: JSON_TYPE, body: '{' },
  {
    name: 'create with an empty required string',
    method: 'POST',
    path: '/users',
    headers: JSON_TYPE,
    body: JSON.stringify({ email: 'empty@example.com', name: '', age: 20 }),
  },
  { name: 'create with a 1.1 MB body', method: 'POST', path: '/users', headers: JSON_TYPE, body: 'large' },
  {
    name: 'create cross-site',
    method: 'POST',
    path: '/users',
    headers: { ...JSON_TYPE, 'Sec-Fetch-Site': 'cross-site', Origin: EVIL },
    body: GRACE,
  },
  {
    name: 'create from a foreign origin',
    method: 'POST',
    path: '/users',
    headers: { ...JSON_TYPE, Origin: EVIL },
    body: GRACE,
  },
  {
    name: 'create from the same origin',
    method: 'POST',
    path: '/users',
    headers: { ...JSON_TYPE, Origin: 'ORIGIN' },
    body: GRACE,
  },
  { name: 'get by id', method: 'GET', path: `/users/${USER_ID}` },
  { name: 'get an unknown id', method: 'GET', path: `/users/${UNKNOWN_ID}` },
  { name: 'get a bad uuid', method: 'GET', path: '/users/nope' },
  { name: 'list two', method: 'GET', path: '/users?limit=2' },
  { name: 'list none', method: 'GET', path: '/users?limit=0' },
  {
    name: 'update by id',
    method: 'PATCH',
    path: `/users/${USER_ID}`,
    headers: JSON_TYPE,
    body: JSON.stringify({ name: 'Ada Lovelace' }),
  },
  {
    name: 'update from a foreign origin',
    method: 'PATCH',
    path: `/users/${USER_ID}`,
    headers: { ...JSON_TYPE, Origin: EVIL },
    body: JSON.stringify({ name: 'Mallory' }),
  },
  { name: 'delete from a foreign origin', method: 'DELETE', path: `/users/${OTHER_ID}`, headers: { Origin: EVIL } },
  { name: 'delete by id', method: 'DELETE', path: `/users/${OTHER_ID}` },
  { name: 'delete again', method: 'DELETE', path: `/users/${OTHER_ID}` },
  { name: 'head health', method: 'HEAD', path: '/livez' },
  { name: 'options of the collection', method: 'OPTIONS', path: '/users' },
  { name: 'put on the collection', method: 'PUT', path: '/users', headers: JSON_TYPE, body: GRACE },
  { name: 'an unknown path', method: 'GET', path: '/nope' },
];

/**
 * The feature probes: each option a profile switches, probed where it acts, and each answer
 * shape a handler gives.
 */
const PROBES: Probe[] = [
  { name: 'a body the schema refuses', method: 'POST', path: '/users', headers: JSON_TYPE, body: '{"email":"nope"}' },
  { name: 'a query the schema refuses', method: 'GET', path: '/users?limit=many' },
  { name: 'head a user', method: 'HEAD', path: `/users/${USER_ID}` },
  { name: 'options of a user', method: 'OPTIONS', path: `/users/${USER_ID}` },
  { name: 'a cross-site read, a safe method', method: 'GET', path: `/users/${USER_ID}`, headers: CROSS_SITE },
  {
    name: 'a same-origin write without an Origin',
    method: 'POST',
    path: '/users',
    headers: { ...JSON_TYPE, 'Sec-Fetch-Site': 'same-origin' },
    body: GRACE,
  },
  {
    name: 'a cross-site write without an Origin',
    method: 'POST',
    path: '/users',
    headers: { ...JSON_TYPE, 'Sec-Fetch-Site': 'cross-site' },
    body: GRACE,
  },
  { name: 'the request deadline, past it', method: 'GET', path: '/answers/slow' },
  { name: 'the request deadline, head past it', method: 'HEAD', path: '/answers/slow' },
  { name: 'security headers on a JSON answer', method: 'GET', path: '/users' },
  { name: 'security headers on a 204', method: 'GET', path: '/answers/empty' },
  { name: 'security headers on a failure', method: 'GET', path: '/answers/throws' },
  { name: 'a synchronous handler', method: 'GET', path: '/answers/sync' },
  { name: 'a synchronous handler that reads few fields', method: 'GET', path: '/answers/fields/ada' },
  { name: 'a synchronous route that reads its query', method: 'GET', path: '/answers/query?q=a%20b' },
  { name: 'a thenable handler', method: 'GET', path: '/answers/thenable' },
  { name: 'a plain route', method: 'GET', path: '/plain' },
  { name: 'head a plain route', method: 'HEAD', path: '/plain' },
  { name: 'negotiated, accepted', method: 'GET', path: '/page', headers: { Accept: 'text/html' } },
  { name: 'negotiated, refused', method: 'GET', path: '/page', headers: { Accept: 'application/json' } },
  { name: 'negotiated, any', method: 'GET', path: '/page', headers: { Accept: '*/*' } },
  { name: 'body exactly at the limit', method: 'POST', path: '/users', headers: JSON_TYPE, body: 'x'.repeat(LIMIT) },
  {
    name: 'a body of another type',
    method: 'POST',
    path: '/users',
    headers: { 'Content-Type': 'text/plain' },
    body: GRACE,
  },
  { name: 'a null origin', method: 'POST', path: '/users', headers: { ...JSON_TYPE, Origin: 'null' }, body: GRACE },
  { name: 'readiness', method: 'GET', path: '/readyz' },
  { name: 'liveness aggregate', method: 'GET', path: '/healthz' },
  { name: 'version', method: 'GET', path: '/version' },
  { name: 'head readiness', method: 'HEAD', path: '/readyz' },
  { name: 'options of a probe', method: 'OPTIONS', path: '/livez' },
  { name: 'a write on a probe', method: 'POST', path: '/livez', headers: JSON_TYPE, body: '{}' },
];

/** A fixed seed: a difference the drawn corpus finds replays from it. */
const SEED = 0x21_97;
const DRAWN = 240;

/** mulberry32: a small generator whose sequence the seed alone fixes. */
function generator(seed: number) {
  let state = seed >>> 0;
  const next = () => {
    state = (state + 0x6d_2b_79_f5) >>> 0;
    let t = state;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4_294_967_296;
  };
  return <T>(items: readonly T[]): T => items[Math.floor(next() * items.length)] as T;
}

/** Requests drawn from `seed`: encoded and dotted paths, wrong methods, Accept variants, oversized bodies, cross-site origins. */
function drawn(seed: number, count: number): Probe[] {
  const pick = generator(seed);
  const encodedId = USER_ID.replace(/[0-9a-f]/g, (c) => (c === 'f' ? '%66' : c));
  // Most draws take a route of the table with its own method, so that they reach generated code
  // (writes included); the others draw a method and a path apart, and probe the table's edges.
  const routed: [string, string][] = [
    ['GET', '/users'],
    ['GET', '/users?limit=1&offset=1'],
    ['POST', '/users'],
    ['POST', '/users'],
    ['GET', `/users/${USER_ID}`],
    ['GET', `/users/${UNKNOWN_ID}`],
    ['PATCH', `/users/${USER_ID}`],
    ['PATCH', `/users/${OTHER_ID}`],
    ['DELETE', `/users/${OTHER_ID}`],
    ['DELETE', `/users/${UNKNOWN_ID}`],
    ['GET', '/plain'],
    ['GET', '/page'],
    ['GET', '/answers/sync'],
    ['GET', '/answers/empty'],
    ['GET', '/answers/throws'],
    ['GET', '/answers/thenable'],
    ['GET', '/answers/fields/ada'],
    ['GET', '/answers/query?q=1'],
    ['GET', '/livez'],
    ['GET', '/healthz'],
    ['GET', '/readyz'],
    ['GET', '/version'],
    ['HEAD', '/livez'],
  ];
  const paths = [
    '/users',
    '/users/',
    '/Users',
    '//users',
    '/users?limit=1&offset=1',
    '/users?limit=-1',
    '/users?offset=999',
    `/users/${USER_ID}`,
    `/users/${USER_ID}/`,
    `/users/${USER_ID.toUpperCase()}`,
    `/users/${encodedId}`,
    `/users/${UNKNOWN_ID}`,
    '/users/%2e%2e',
    '/users/%2F',
    `/users%2F${USER_ID}`,
    `/users/./${USER_ID}`,
    `/users/../users/${USER_ID}`,
    '/plain/../users',
    '/./plain',
    '/plain?x=%ZZ',
    '/page',
    '/answers/sync',
    '/answers/empty',
    '/answers/throws',
    '/answers/thenable',
    '/answers/fields/ada',
    '/answers/query?q=%20',
    '/livez',
    '/healthz',
    '/readyz',
    '/version',
    '/livez/',
    '//livez',
    '/nowhere',
    '/users/a%20b',
    '/users/%E2%82%AC',
  ];
  const methods = ['GET', 'GET', 'POST', 'PATCH', 'DELETE', 'HEAD', 'OPTIONS', 'PUT', 'PROPFIND'];
  const accepts = [
    undefined,
    '*/*',
    'text/html',
    'application/json',
    'text/html;q=0',
    'application/json, text/html;q=0.9',
    'image/png',
    'text/*',
    '',
  ];
  const origins: (Record<string, string> | undefined)[] = [
    undefined,
    undefined,
    undefined,
    CROSS_SITE,
    { Origin: 'https://elsewhere.example' },
    { 'Sec-Fetch-Site': 'same-site' },
    { 'Sec-Fetch-Site': 'same-origin' },
    { Origin: 'null' },
  ];
  // Valid bodies weigh more, so that drawn writes also succeed in generated code.
  const bodies: (string | undefined)[] = [
    GRACE,
    GRACE,
    GRACE,
    GRACE,
    JSON.stringify({ name: 'Ann' }),
    JSON.stringify({ name: 'Ann' }),
    '{"email":"nope"}',
    '{',
    '',
    'oversized',
    'streamed',
    JSON.stringify({ email: 'ann@example.com', name: 'Ann', age: 'old' }),
    undefined,
  ];
  const types = ['application/json', 'application/json', 'application/json; charset=utf-8', 'text/plain', undefined];
  const probes: Probe[] = [];
  for (let index = 0; index < count; index++) {
    const [method, path] = pick([true, true, false]) ? pick(routed) : [pick(methods), pick(paths)];
    const headers: Record<string, string> = {};
    const accept = pick(accepts);
    if (accept !== undefined) headers['Accept'] = accept;
    Object.assign(headers, pick(origins) ?? {});
    const body = /^(GET|HEAD|OPTIONS)$/i.test(method) ? undefined : pick(bodies);
    const type = body === undefined ? undefined : pick(types);
    if (type) headers['Content-Type'] = type;
    probes.push({
      name: `drawn ${index} of seed ${seed}`,
      method,
      path,
      headers,
      ...(body !== undefined ? { body } : {}),
    });
  }
  return probes;
}

/** Whether `fetch` would send `probe` as written: it resolves dot segments. */
function sentAsWritten(base: string, probe: Probe): boolean {
  const url = new URL(`${base}${probe.path}`);
  return `${url.pathname}${url.search}` === probe.path;
}

/** `probe` with an `ORIGIN` header value replaced by `base`, the origin of the server it goes to. */
function withOrigin(base: string, probe: Probe): Probe {
  if (probe.headers?.['Origin'] !== 'ORIGIN') return probe;
  return { ...probe, headers: { ...probe.headers, Origin: new URL(base).origin } };
}

/** `probe` sent on a raw socket, as written, its answer read until the server closes, or for 10 s at most; status 0 when none came. */
async function sendRaw(base: string, probe: Probe) {
  const { hostname, port } = new URL(base);
  const body = rawBody(probe.body);
  const head = [`${probe.method} ${probe.path} HTTP/1.1`, `Host: ${hostname}:${port}`, 'Connection: close'];
  for (const [name, value] of Object.entries(probe.headers ?? {})) head.push(`${name}: ${value}`);
  if (body !== undefined) head.push(`Content-Length: ${Buffer.byteLength(body)}`);
  let reset = false;
  let timedOut = false;
  const raw = await new Promise<Buffer>((resolve) => {
    const chunks: Buffer[] = [];
    const socket = connect(Number(port), '127.0.0.1', () => socket.write(`${head.join('\r\n')}\r\n\r\n${body ?? ''}`));
    socket.on('data', (chunk: Buffer) => chunks.push(chunk));
    socket.setTimeout(10_000, () => {
      timedOut = true;
      socket.destroy();
    });
    // A reset is part of the answer: the server dropped the connection.
    socket.on('error', () => {
      reset = true;
    });
    socket.on('close', () => resolve(Buffer.concat(chunks)));
  });
  const split = raw.indexOf('\r\n\r\n');
  const headers = new Headers();
  if (reset) headers.set('x-connection', 'reset');
  if (timedOut) headers.set('x-connection', 'no answer in 10 s');
  if (split < 0) return normalized(0, headers, raw, true);
  const [status = '', ...lines] = raw.subarray(0, split).toString('latin1').split('\r\n');
  for (const text of lines) headers.append(text.slice(0, text.indexOf(':')), text.slice(text.indexOf(':') + 1).trim());
  let payload = raw.subarray(split + 4);
  if (headers.get('transfer-encoding') === 'chunked') payload = dechunked(payload);
  headers.delete('transfer-encoding');
  return normalized(Number(status.split(' ')[1]), headers, payload, true);
}

function dechunked(payload: Buffer): Buffer {
  const parts: Buffer[] = [];
  let at = 0;
  for (;;) {
    const end = payload.indexOf('\r\n', at);
    const size = Number.parseInt(payload.subarray(at, end).toString('latin1'), 16);
    if (!size) return Buffer.concat(parts);
    parts.push(payload.subarray(end + 2, end + 2 + size));
    at = end + 2 + size + 2;
  }
}

function rawBody(body: string | undefined): string | undefined {
  if (body === 'large') return LARGE;
  return body === 'oversized' || body === 'streamed' ? OVERSIZED : body;
}

/** What `base` answers `probe`: sent through `fetch` when it sends it as written, on a raw socket otherwise. */
async function send(base: string, written: Probe) {
  const probe = withOrigin(base, written);
  if (!sentAsWritten(base, probe)) return sendRaw(base, probe);
  let body: BodyInit | undefined = rawBody(probe.body);
  if (probe.body === 'streamed') {
    const bytes = new TextEncoder().encode(OVERSIZED);
    body = new ReadableStream({
      start(controller) {
        for (let at = 0; at < bytes.length; at += 65_536) controller.enqueue(bytes.subarray(at, at + 65_536));
        controller.close();
      },
    });
  }
  const response = await fetch(`${base}${probe.path}`, {
    ...OWN_CONNECTION,
    method: probe.method,
    headers: probe.headers,
    body,
    redirect: 'manual',
  });
  return normalized(response.status, response.headers, new Uint8Array(await response.arrayBuffer()), true);
}

/** Which code answered a request the generated server got. */
type Answered = 'generated' | 'serve' | 'negotiated' | 'other method' | 'outside' | 'more than one';

/**
 * `module`, its runtime watched: each request the generated table takes is recorded as its route's
 * generated code (it builds the request's context with its route's factory, or answers its literal), `rt.serve` (the whole pipeline),
 * `rt.negotiated` (the compiled negotiation) or `rt.otherMethod` (the compiled route, for a HEAD Bun hands a GET route). A request
 * it does not record never reached the table.
 */
function watched(module: GeneratedRoutes) {
  const names = new Map<unknown, string>();
  const calls: { answered: Answered; route?: string }[] = [];
  /** The routes of the requests a Response built at start answered. */
  const literals: string[] = [];
  const watch = (rt: RouteRuntime): RouteRuntime =>
    new Proxy(rt, {
      get(target, key) {
        const value = Reflect.get(target, key) as unknown;
        if (typeof value !== 'function') return value;
        const call = (...args: unknown[]) => (value as (...a: unknown[]) => unknown).apply(target, args);
        if (key === 'route') {
          return (method: string, route: string) => {
            const compiled = call(method, route);
            names.set(compiled, `${method} ${route}`);
            return compiled;
          };
        }
        if (key === 'contextOf') {
          return (route: unknown) => {
            const make = call(route) as (...a: unknown[]) => unknown;
            return (...args: unknown[]) => {
              calls.push({ answered: 'generated', route: names.get(route) });
              return make(...args);
            };
          };
        }
        if (key === 'literal') {
          // A literal route answers from the Response it built at start, with no context.
          return (route: unknown) => {
            const answer = call(route) as ((req: Request) => Response | undefined) | undefined;
            if (answer === undefined) return undefined;
            return (req: Request) => {
              const response = answer(req);
              // A request it does not answer goes on to its route's code, which records it.
              if (response !== undefined) {
                calls.push({ answered: 'generated', route: names.get(route) });
                literals.push(names.get(route) as string);
              }
              return response;
            };
          };
        }
        if (key === 'serve') {
          return (...args: unknown[]) => {
            calls.push({ answered: 'serve' });
            return call(...args);
          };
        }
        if (key === 'negotiated') {
          return (...args: unknown[]) => {
            calls.push({ answered: 'negotiated', route: names.get(args[2]) });
            return call(...args);
          };
        }
        if (key === 'otherMethod') {
          return (...args: unknown[]) => {
            calls.push({ answered: 'other method', route: names.get(args[2]) });
            return call(...args);
          };
        }
        return call;
      },
    });
  const telemetryRoutes = module.withEnvironmentTelemetry;
  return {
    module: {
      fingerprint: module.fingerprint,
      createRoutes: (rt) => module.createRoutes(watch(rt)),
      ...(telemetryRoutes !== undefined
        ? {
            withEnvironmentTelemetry: {
              fingerprint: telemetryRoutes.fingerprint,
              createRoutes: (rt: RouteRuntime) => telemetryRoutes.createRoutes(watch(rt)),
            },
          }
        : {}),
    },
    calls,
    literals,
  } as {
    module: GeneratedRoutes;
    calls: { answered: Answered; route?: string }[];
    literals: string[];
  };
}

/** The routes of the reference application's table, with the slow route: the code each probe should reach. */
const TABLE: { method: string; path: RegExp; route: string }[] = [
  { method: 'GET', path: /^\/plain$/, route: 'GET /plain' },
  { method: 'GET', path: /^\/page$/, route: 'GET /page' },
  { method: 'GET', path: /^\/users$/, route: 'GET /users' },
  { method: 'POST', path: /^\/users$/, route: 'POST /users' },
  { method: 'GET', path: /^\/users\/[^/]+$/, route: 'GET /users/[id]' },
  { method: 'PATCH', path: /^\/users\/[^/]+$/, route: 'PATCH /users/[id]' },
  { method: 'DELETE', path: /^\/users\/[^/]+$/, route: 'DELETE /users/[id]' },
  { method: 'GET', path: /^\/answers\/(sync|empty|throws|thenable|slow)$/, route: 'GET /answers/<name>' },
  { method: 'GET', path: /^\/answers\/fields\/[^/]+$/, route: 'GET /answers/fields/[word]' },
  { method: 'GET', path: /^\/answers\/query$/, route: 'GET /answers/query' },
  { method: 'GET', path: /^\/(livez|healthz|readyz|version)$/, route: 'GET /<probe>' },
];

/**
 * The code a probe should reach in `config`. Bun's table matches the path as sent, slashes
 * collapsed; a HEAD goes to its compiled route; a negotiated route goes to its negotiation.
 */
function expectedAnswer(probe: Probe, config: ReferenceConfig): Answered {
  const path = (probe.path.split('?')[0] ?? '').replace(/\/{2,}/g, '/');
  const method = probe.method === 'HEAD' ? 'GET' : probe.method;
  const route = TABLE.find((entry) => entry.method === method && entry.path.test(path));
  if (!route) return 'outside';
  if (probe.method === 'HEAD') return 'other method';
  // The `[id]` of every route is a Uuid: its schema refuses a dot segment, which the route then
  // answers with its 400 instead of handing it to the pipeline (paramsAgree checks no Uuid).
  if (route.route === 'GET /page' && negotiates(config)) return 'negotiated';
  return 'generated';
}

/** Whether the server negotiates content in `config`: the `GET /page` route then keeps its compiled negotiation. */
const negotiates = (config: ReferenceConfig) => config === 'negotiated' || config === 'defaults';

/** Whether the server holds each request to a deadline short enough for the slow route to pass it. */
const deadlined = (config: ReferenceConfig) => config === 'deadline' || config === 'deadline-off';

/**
 * A run of the differential corpus: a reference configuration, started with the telemetry the
 * environment switches on (`OTEL_EXPORTER_OTLP_ENDPOINT`, to a collector no request reaches) when `telemetry`.
 */
interface CorpusRun {
  config: ReferenceConfig;
  telemetry?: boolean;
  /** `logger()` with these options acts on the server: each request then also writes the same log records. */
  logger?: LoggerOptions;
}

/** The plugins a corpus run composes beside the reference application: the slow route, and `logger()` when set. */
function corpusPlugins(run: CorpusRun, waitMs: number): Plugin[] {
  return [slowRoute(waitMs), ...(run.logger ? [logger(run.logger)] : [])];
}

/** The module a corpus run serves: one per configuration and `logger()` options. */
const corpusModuleKey = (run: CorpusRun) => `${run.config} ${JSON.stringify(run.logger ?? null)}`;

/**
 * The log records a request wrote, comparable between two servers: without their time, trace,
 * duration and error stack, which differ from one request to the next.
 */
function requestRecords(entries: readonly LogEntry[]) {
  return entries.map((entry) => {
    const http = entry.context?.['http'] as Record<string, unknown> | undefined;
    const { durationMs: _durationMs, ...httpFields } = http ?? {};
    return {
      level: entry.level,
      message: entry.message,
      logger: entry.logger,
      http: http === undefined ? undefined : httpFields,
      error: entry.error === undefined ? undefined : { name: entry.error.name, message: entry.error.message },
    };
  });
}

/** Puts the seeded users back in `users`, and only them. */
function reseed(users: Map<string, unknown>) {
  users.clear();
  for (const [id, user] of seeded()) users.set(id, user);
}

/**
 * Each probe sent to the compiled server then to the generated one, in order (both stores change
 * alike), and the probes whose answers differ, with both answers. A probe neither server
 * answered counts too: it compared nothing. `before`, when given, runs before each pair: the
 * drawn probes each start from the seeded store, so that a drawn write does not empty the reads
 * after it. `statuses` collects the compiled server's answers, by probe; `answered`, from the
 * watched runtime's `calls`, the code that answered each probe on the generated server.
 */
async function differences(
  compiled: string,
  served: string,
  probes: Probe[],
  before?: () => void,
  statuses?: Map<Probe, number>,
  calls?: { answered: Answered; route?: string }[],
  answered?: Map<Probe, { answered: Answered; route?: string }>,
  sink?: MemorySink,
  logged?: Map<Probe, ReturnType<typeof requestRecords>>,
) {
  const found: { probe: Probe; compiled: unknown; generated: unknown }[] = [];
  for (const probe of probes) {
    before?.();
    // Each server's log records of the request, when `sink` collects them.
    sink?.clear();
    const expected = await send(compiled, probe);
    const compiledRecords = sink ? requestRecords(sink.entries) : undefined;
    sink?.clear();
    const from = calls?.length ?? 0;
    const actual = await send(served, probe);
    const generatedRecords = sink ? requestRecords(sink.entries) : undefined;
    if (generatedRecords) logged?.set(probe, generatedRecords);
    if (!Bun.deepEquals(generatedRecords, compiledRecords)) {
      found.push({
        probe: { ...probe, body: probe.body && probe.body.slice(0, 64) },
        compiled: compiledRecords,
        generated: generatedRecords,
      });
    }
    statuses?.set(probe, expected.status);
    // A request the table takes enters it once: generated code that also hands it on answers in neither.
    const entered = calls?.slice(from) ?? [];
    answered?.set(probe, entered.length > 1 ? { answered: 'more than one' } : (entered[0] ?? { answered: 'outside' }));
    if (expected.status === 0 || !Bun.deepEquals(actual, expected)) {
      found.push({
        probe: { ...probe, body: probe.body && probe.body.slice(0, 64) },
        compiled: expected,
        generated: actual,
      });
    }
  }
  return found;
}

/** The collector the environment names when the test process starts, put back after a run that names another. */
const otelEndpoint = process.env['OTEL_EXPORTER_OTLP_ENDPOINT'];

/**
 * Sends the differential corpus to the compiled and the generated server of each run, and expects
 * them to answer alike, each generated route to answer some of it in its own code.
 */
async function differentialCorpus(runs: readonly CorpusRun[]): Promise<void> {
  const emitted = await emittedModules(runs);
  const fixed = [...PARITY, ...PROBES];
  const draws = drawn(SEED, DRAWN);
  expect(PARITY).toHaveLength(22);
  expect(draws.filter((probe) => !sentAsWritten('http://localhost:1', probe)).length).toBeGreaterThan(0);
  for (const run of runs) {
    const { config } = run;
    if (run.telemetry) process.env['OTEL_EXPORTER_OTLP_ENDPOINT'] = 'http://127.0.0.1:9';
    else delete process.env['OTEL_EXPORTER_OTLP_ENDPOINT'];
    const sink = new MemorySink();
    setRootLogger(new Logger([sink]));
    setLogLevel('debug');
    const wait = deadlined(config) ? SLOW_MS : 0;
    const module = emitted.get(corpusModuleKey(run));
    if (!module) throw new Error(`no routes emitted for ${config}`);
    const { module: routes, calls } = watched(module);
    const compiled = await start(config, undefined, corpusPlugins(run, wait));
    const served = await start(config, routes, corpusPlugins(run, wait));
    // The generated routes serve: a server that refused them would answer as the compiled one, comparing nothing.
    const listed = sink.entries.find((entry) => entry.message === 'generated routes');
    const listedRoutes = (listed?.data?.[0] as Record<string, unknown> | undefined)?.['served'] as string[] | undefined;
    // Every route the server compiled, as Bun's table names it.
    const compiledRoutes = (served.server.routeShape()?.routes ?? []).map(
      (route) => `${route.method} ${route.route.replace(/\[([^\]]+)\]/g, ':$1')}`,
    );
    expect(compiledRoutes).toContain('GET /answers/slow');
    // The environment's telemetry acts on both servers, outermost, as at a deployed start.
    const outermost = (shape: ServerRouteShape | undefined) => shape?.routes[0]?.forms[0]?.option;
    expect({ config, outermost: outermost(served.server.routeShape()) === 'telemetry()' }).toEqual({
      config,
      outermost: run.telemetry === true,
    });
    expect(outermost(compiled.server.routeShape())).toBe(outermost(served.server.routeShape()));
    expect({ config, routes: [...(listedRoutes ?? [])].sort() }).toEqual({ config, routes: compiledRoutes.sort() });
    // The deadline acts where it is on: the slow route answers past it.
    const late = await send(served.base, { name: 'late', method: 'GET', path: '/answers/slow' });
    expect({ config, status: late.status }).toEqual({ config, status: deadlined(config) ? 408 : 200 });
    // A difference names its request: a drawn one replays from SEED and its index.
    const statuses = new Map<Probe, number>();
    const answered = new Map<Probe, { answered: Answered; route?: string }>();
    // With logger(), each request's records are compared too: the access record, its error record.
    const records = run.logger ? sink : undefined;
    const logged = new Map<Probe, ReturnType<typeof requestRecords>>();
    const found = [
      ...(await differences(compiled.base, served.base, fixed, undefined, statuses, calls, answered, records, logged)),
      ...(await differences(
        compiled.base,
        served.base,
        draws,
        () => {
          reseed(compiled.users);
          reseed(served.users);
        },
        statuses,
        calls,
        answered,
        records,
        logged,
      )),
    ];
    if (run.logger) {
      // The records compared are logger()'s: a route it logs writes some, an excluded one none, a throw its error.
      const excluded = new Set(run.logger.exclude ?? []);
      const logs = (path: string) => !excluded.has(path);
      const ofProbe = (path: string) => fixed.find((probe) => probe.method === 'GET' && probe.path === path);
      for (const path of ['/plain', '/answers/sync', '/answers/throws']) {
        const probe = ofProbe(path);
        if (!probe) throw new Error(`the corpus sends no GET ${path}`);
        const http = (logged.get(probe) ?? []).filter((record) => record.logger === 'http');
        expect({ config, path, logged: http.length > 0 }).toEqual({ config, path, logged: logs(path) });
      }
      const thrown = logged.get(ofProbe('/answers/throws') as Probe) ?? [];
      expect({
        config,
        thrown: thrown.some((record) => record.level === 'error' && record.error?.message === 'boom'),
      }).toEqual({
        config,
        thrown: true,
      });
    }
    expect({ config, differences: found }).toEqual({ config, differences: [] });
    // Each probe reached the code it should: generated code, the whole pipeline, the negotiation, or no route.
    const astray = [...fixed, ...draws]
      .map((probe) => ({
        probe: probe.name,
        expected: expectedAnswer(probe, config),
        got: answered.get(probe)?.answered,
      }))
      .filter((entry) => entry.expected !== entry.got);
    expect({ config, astray }).toEqual({ config, astray: [] });
    // Each compiled route answered some probe in its own generated code (the negotiated one, in its negotiation),
    // and so did the drawn probes alone, writes included.
    const byRoute = (probes: Probe[], kind: Answered) =>
      new Set(
        probes.flatMap((probe) => {
          const entry = answered.get(probe);
          return entry?.answered === kind && entry.route ? [entry.route] : [];
        }),
      );
    const negotiatedRoutes = negotiates(config) ? ['GET /page'] : [];
    const generatedRoutes = (served.server.routeShape()?.routes ?? [])
      .map((route) => `${route.method} ${route.route}`)
      .filter((route) => !negotiatedRoutes.includes(route));
    expect({ config, generated: [...byRoute([...fixed, ...draws], 'generated')].sort() }).toEqual({
      config,
      generated: generatedRoutes.sort(),
    });
    expect({ config, negotiated: [...byRoute(fixed, 'negotiated')] }).toEqual({
      config,
      negotiated: negotiatedRoutes,
    });
    const drawnGenerated = [...byRoute(draws, 'generated')].sort();
    expect({ config, drawn: drawnGenerated }).toEqual({
      config,
      drawn: generatedRoutes.filter((route) => route !== 'GET /answers/slow').sort(),
    });
    for (const [method, status] of [
      ['POST', 201],
      ['PATCH', 200],
      ['DELETE', 204],
    ] as const) {
      const written = draws.filter(
        (probe) =>
          probe.method === method && statuses.get(probe) === status && answered.get(probe)?.answered === 'generated',
      );
      expect({ config, method, written: written.length > 0 }).toEqual({ config, method, written: true });
    }
    // The drawn reads compare a found user, not only refusals.
    const foundUser = draws.filter(
      (probe) => probe.method === 'GET' && probe.path.includes(USER_ID) && statuses.get(probe) === 200,
    );
    expect({ config, found: foundUser.length > 0 }).toEqual({ config, found: true });
  }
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
          expect(sourceRoutes(code).match(new RegExp(`function ${route}\\(`, 'g'))).toHaveLength(1);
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
      const bare = sourceRoutes(await generated('bare'));
      for (const option of ['securityHeaders', 'originGuard', 'requestTimeoutMs', 'maxBodySizeBytes', 'rt.form(']) {
        expect(bare).not.toContain(option);
      }
      expect(bare).toContain('http({ asyncContext }): on');
      const off = sourceRoutes(await generated('off'));
      expect(off).not.toContain('inContext');
      expect(off).toContain('http({ asyncContext }): off');
      // The origin guard lets every safe method pass, and only a method that may carry a body has one
      // to bound: both emit on the POST, PATCH and DELETE routes alone.
      const matched = sourceRoutes(await generated('matched'));
      for (const section of matched.split('\n\n')) {
        const unsafe = /\/\/ (POST|PATCH|DELETE) \/users/.test(section);
        expect({ section, guarded: section.includes('originGuard') }).toEqual({ section, guarded: unsafe });
        expect({ section, bounded: section.includes('maxBodySizeBytes') }).toEqual({
          section,
          bounded: unsafe,
        });
      }
    },
  );

  specTest(
    'a literal route answers from a Response built at start, as its compiled route',
    { ...requirement, check: 'a-literal-route-answers-from-a-response-built-at-start-as-its-compiled-route' },
    async () => {
      /** The section of `code` that emits the route whose function is `name`. */
      const section = (code: string, name: string) =>
        code.split('\n\n').find((part) => part.includes(`function ${name}(`)) as string;
      const bare = sourceRoutes(await generated('bare'));
      // `() => ({ plain: true })` and `() => ({ sync: true })`: their Response is built at start.
      for (const name of ['GET_plain', 'GET_answers_sync']) {
        const route = section(bare, name);
        expect(route).toMatch(/const L\d+ = rt\.literal\(R\d+\);/);
        expect(route).toMatch(/const literal = L\d+ === undefined \? undefined : L\d+\(req\);/);
        expect(route).toContain('if (literal !== undefined) return literal;');
        // A request the runtime does not answer from it runs in its async context, as any other.
        expect(route).toContain(`rt.inContext(ctx, run_${name})`);
      }
      // A handler that reads its request builds its context.
      expect(section(bare, 'GET_answers_query')).not.toContain('rt.literal(');
      // Under the security headers and a request deadline, its Response carries the headers, built at start:
      // no code of the application runs per request, so no deadline can pass on it.
      const matched = sourceRoutes(await generated('matched'));
      for (const name of ['GET_plain', 'GET_answers_sync']) {
        const route = section(matched, name);
        expect(route).toContain('with what http({ securityHeaders }) add to it');
        expect(route).toContain('http({ requestTimeoutMs }): answered at once');
      }
      // logger() counts its access record per request: the runtime does it, or the route runs its forms.
      const logged = sourceRoutes(await generated('matched', [logger()]));
      expect(section(logged, 'GET_plain')).toContain('with what http({ securityHeaders }), logger() add to it');
      // Two forms that count per request, or two that add headers, would read or count what the other did:
      // the route runs its forms.
      const twice = sourceRoutes(await generated('matched', [logger(), logger()]));
      expect(section(twice, 'GET_plain')).not.toContain('rt.literal(');
      // With an exclusion, whether logger() passes depends on the request's path: the route runs its forms.
      const excluding = sourceRoutes(await generated('matched', [logger({ exclude: ['/other'] })]));
      expect(section(excluding, 'GET_plain')).not.toContain('rt.literal(');

      // Served, the literal route answers as its compiled route, from the Response built at start:
      // the same status, headers and body, over plain HTTP and, with HSTS on, over HTTPS behind a proxy.
      const requests: RequestInit[] = [{}, { headers: { 'X-Forwarded-Proto': 'https' } }];
      const exact = async (response: Response) =>
        normalized(response.status, response.headers, new Uint8Array(await response.arrayBuffer()), true);
      for (const config of ['bare', 'matched', 'hsts', 'deadline'] as const) {
        const compiled = await start(config);
        const { module, literals } = watched(await importRoutes(await generated(config)));
        const served = await start(config, module);
        for (const path of ['/plain', '/answers/sync']) {
          for (const init of requests) {
            const [want, got] = [
              await fetch(`${compiled.base}${path}`, init),
              await fetch(`${served.base}${path}`, init),
            ];
            expect({ config, path, init, ...(await exact(got)) }).toEqual({
              config,
              path,
              init,
              ...(await exact(want)),
            });
          }
        }
        // Each answered from its Response built at start, with no context.
        expect(literals).toHaveLength(4);
      }
      // HSTS goes to the HTTPS request alone, as the security headers add it.
      const hsts = await start('hsts', watched(await importRoutes(await generated('hsts'))).module);
      expect((await fetch(`${hsts.base}/plain`)).headers.has('strict-transport-security')).toBe(false);
      const secured = await fetch(`${hsts.base}/plain`, { headers: { 'X-Forwarded-Proto': 'https' } });
      expect(secured.headers.has('strict-transport-security')).toBe(true);
    },
  );

  specTest(
    "a literal route answers under the server's defaults and logger() as its compiled route, and counts its records alike",
    {
      feature: 'typescript/generated-routes-default',
      requirement: 'literal-answer',
      check: 'a-literal-route-answers-under-the-defaults-and-logger-as-its-compiled-route-and-counts-its-records-alike',
    },
    async () => {
      const exact = async (response: Response) =>
        normalized(response.status, response.headers, new Uint8Array(await response.arrayBuffer()), true);
      // Accepts the negotiation answers with JSON, and others it answers otherwise or refuses; over HTTP and HTTPS.
      const accepts = [
        undefined,
        '*/*',
        'application/json',
        'text/html',
        'application/xml;q=0.9, */*;q=0.1',
        'image/png',
      ];
      const requests: RequestInit[] = accepts.flatMap((accept) =>
        [false, true].map((https) => ({
          headers: { ...(accept ? { Accept: accept } : {}), ...(https ? { 'X-Forwarded-Proto': 'https' } : {}) },
        })),
      );
      const plugins = [logger()];
      for (const level of ['info', 'debug'] as const) {
        const sink = new MemorySink();
        setRootLogger(new Logger([sink]));
        setLogLevel(level);
        const records: string[] = [];
        const stop = observeLogRecords((logLevel, outcome) => records.push(`${logLevel} ${outcome}`));
        try {
          const compiled = await start('defaults', undefined, plugins);
          const { module, literals } = watched(await importRoutes(await generated('defaults', plugins)));
          const served = await start('defaults', module, plugins);
          for (const path of ['/plain', '/answers/sync']) {
            for (const init of requests) {
              records.length = 0;
              sink.entries.length = 0;
              const want = {
                ...(await exact(await fetch(`${compiled.base}${path}`, { ...init, ...OWN_CONNECTION }))),
                records: [...records],
              };
              const wantLogged = requestRecords(sink.entries);
              records.length = 0;
              sink.entries.length = 0;
              const got = {
                ...(await exact(await fetch(`${served.base}${path}`, { ...init, ...OWN_CONNECTION }))),
                records: [...records],
              };
              expect({ level, path, init, ...got, logged: requestRecords(sink.entries) }).toEqual({
                level,
                path,
                init,
                ...want,
                logged: wantLogged,
              });
            }
          }
          // At info, the Response built at start answers each request the negotiation answers with JSON:
          // 3 Accepts, over HTTP and HTTPS, on 2 routes; at debug, logger() writes each record, through the route.
          expect({ level, literal: literals.length }).toEqual({ level, literal: level === 'info' ? 2 * 3 * 2 : 0 });
        } finally {
          stop();
        }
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

  specTest(
    'the generated and compiled routes answer alike on the differential corpus',
    {
      feature: 'typescript/generated-routes',
      requirement: 'differential-corpus',
      check: 'the-generated-and-compiled-routes-answer-alike-on-the-differential-corpus',
    },
    async () => {
      await differentialCorpus(
        ['bare', 'matched', 'off', 'negotiated', 'deadline', 'deadline-off'].map((config) => ({ config }) as CorpusRun),
      );
    },
    120_000,
  );

  specTest(
    "the server's defaults, with and without the environment's telemetry, answer alike on the differential corpus",
    {
      feature: 'typescript/generated-routes-default',
      requirement: 'default-differential',
      check: 'the-default-shapes-answer-alike-on-the-differential-corpus',
    },
    async () => {
      try {
        await differentialCorpus([{ config: 'defaults' }, { config: 'defaults', telemetry: true }]);
      } finally {
        if (otelEndpoint === undefined) delete process.env['OTEL_EXPORTER_OTLP_ENDPOINT'];
        else process.env['OTEL_EXPORTER_OTLP_ENDPOINT'] = otelEndpoint;
      }
    },
    120_000,
  );

  specTest(
    "the server's defaults with logger(), with and without the environment's telemetry, answer and log alike on the differential corpus",
    {
      feature: 'typescript/generated-routes-default',
      requirement: 'default-differential',
      check: 'the-logged-default-shapes-answer-and-log-alike-on-the-differential-corpus',
    },
    async () => {
      // A route logger() skips, and a throw it skips: the server then logs the error itself.
      // (platform()'s probes are routes no middleware acts on: logger() logs none of them.)
      const excluded: LoggerOptions = { exclude: ['/plain', '/answers/throws'] };
      try {
        await differentialCorpus([
          { config: 'defaults', logger: {} },
          { config: 'defaults', logger: {}, telemetry: true },
          { config: 'defaults', logger: excluded },
          { config: 'defaults', logger: excluded, telemetry: true },
        ]);
      } finally {
        if (otelEndpoint === undefined) delete process.env['OTEL_EXPORTER_OTLP_ENDPOINT'];
        else process.env['OTEL_EXPORTER_OTLP_ENDPOINT'] = otelEndpoint;
      }
    },
    240_000,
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
    const server = http({ ...CONFIGS.bare, ...VARIANTS[variant], port: 0, routes: routes ?? false });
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
      const answer = await answerOf(await fetch(`${base}${path}`, { ...init, headers, ...OWN_CONNECTION }));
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
      for (const text of ['rt.form(R', '.leave(ctx', 'rt.held(ctx, answer)', 'rt.hold(ctx)', 'rt.bound(ctx)']) {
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

  it('holds a request to its deadline through its continuations without async context', async () => {
    // What a form's leave and the handlers read as the current context: nothing, async context being off.
    const contexts: unknown[] = [];
    // Whether the slow route's signal aborted once its deadline answered.
    const aborted: boolean[] = [];
    // The ordered route's pending answers, by the number its path names.
    const ordered = new Map<string, () => void>();
    function unscopedApp(routes?: GeneratedRoutes) {
      const server = http({
        ...CONFIGS.bare,
        requestTimeoutMs: 1000,
        asyncContext: false,
        port: 0,
        routes: routes ?? false,
      });
      // A form that keeps whether it passed: its continuations carry that flag with the request.
      server.use(
        middlewareFromForm({
          option: 'test({ watching })',
          passes: (ctx) => ctx.headers.get('x-pass') === '1',
          leave: (ctx, response) => {
            contexts.push(tryContext());
            response?.setHeader('x-left', ctx.params['n'] ?? ctx.route);
            return response;
          },
        }),
      );
      server.get('/async', async (ctx) => {
        await Promise.resolve();
        contexts.push(tryContext());
        return { async: ctx.params };
      });
      server.get(
        '/ordered/[n]',
        (ctx) =>
          new Promise((resolve) => {
            ordered.set(ctx.params['n'] as string, () => resolve({ n: ctx.params['n'] }));
          }),
      );
      server.get('/conflict', async () => {
        await Promise.resolve();
        throw new HttpException('taken', 409);
      });
      server.get('/fails', async () => {
        await Promise.resolve();
        throw new Error('handler');
      });
      server.get('/throws', () => {
        throw new Error('at once');
      });
      server.get(
        '/slow',
        (ctx) =>
          new Promise((resolve) => {
            ctx.signal?.addEventListener('abort', () => aborted.push(true));
            slowWaiting.push(() => resolve({ slow: true }));
          }),
      );
      return { app: application().use(server), server };
    }
    async function startUnscoped(routes?: GeneratedRoutes) {
      const { app, server } = unscopedApp(routes);
      await app.start();
      stops.push(() => app.stop());
      return `http://localhost:${server.getServer()?.port}`;
    }
    const emitting = unscopedApp();
    await emitting.app.start();
    const shape = emitting.server.routeShape();
    await emitting.app.stop();
    if (!shape) throw new Error('the server compiled no route shape');
    const code = emitRoutes(shape);
    // The continuations settle the held request themselves: no promise chain of its own holds the deadline.
    expect(code).toContain('return rt.hold(ctx); // http({ requestTimeoutMs }): on, 408 past the deadline');
    // Built once per route, they read the request rt.carry carried: no closure per request, and no async context.
    expect(code).toMatch(/if \(p0\) rt\.carry\(ctx, value, answered\d+_passed, failed\d+_passed\);/);
    expect(code).toContain('const ctx = rt.carried(); // http({ asyncContext }): off, the context rt.carry carried');
    expect(code).not.toContain('(settled) =>');
    expect(code).not.toContain('rt.inContext(');
    expectNamedLines(code);
    // Each generated route function that answered, counted: a server that fell back to its compiled routes counts none.
    const ran = new Map<string, number>();
    const module = await importRoutes(code);
    const counted: GeneratedRoutes = {
      fingerprint: module.fingerprint,
      createRoutes(rt) {
        const table = module.createRoutes(rt);
        for (const [path, methods] of Object.entries(table)) {
          for (const [method, route] of Object.entries(methods)) {
            methods[method] = (req, server) => {
              ran.set(`${method} ${path}`, (ran.get(`${method} ${path}`) ?? 0) + 1);
              return route(req, server);
            };
          }
        }
        return table;
      },
    };
    const compiled = await startUnscoped();
    const served = await startUnscoped(counted);
    const answers = async (base: string) => {
      const out: unknown[] = [];
      for (const [path, headers] of [
        ['/async', {}],
        ['/async', { 'x-pass': '1' }],
        ['/conflict', {}],
        ['/conflict', { 'x-pass': '1' }],
        ['/fails', {}],
        ['/throws', {}],
        ['/slow', {}],
      ] as const) {
        const answer = await answerOf(await fetch(`${base}${path}`, { headers }));
        for (const release of slowWaiting.splice(0)) release();
        out.push({ path, headers, answer });
      }
      return out;
    };
    const generatedAnswers = await answers(served);
    for (const route of ['/async', '/conflict', '/fails', '/throws', '/slow']) {
      expect({ route, ran: (ran.get(`GET ${route}`) ?? 0) > 0 }).toEqual({ route, ran: true });
    }
    expect(generatedAnswers).toEqual(await answers(compiled));
    const text = JSON.stringify(generatedAnswers);
    for (const status of [200, 409, 500, 408]) expect(text).toContain(`"status":${status}`);
    // Concurrent requests that settle in the reverse order each answer with their own request.
    const pending = ['1', '2', '3'].map((n) => fetch(`${served}/ordered/${n}`));
    while (ordered.size < 3) await Bun.sleep(5);
    for (const n of ['3', '2', '1']) ordered.get(n)?.();
    const settled = await Promise.all(
      pending.map(async (response) => {
        const answer = await response;
        return { left: answer.headers.get('x-left'), body: await answer.json() };
      }),
    );
    expect(settled).toEqual(['1', '2', '3'].map((n) => ({ left: n, body: { n } })));
    expect(ran.get('GET /ordered/:n')).toBe(3);
    // The deadline stopped the slow request on both servers, and no hook ran in an async context of the app.
    expect(aborted).toEqual([true, true]);
    expect(contexts.length).toBeGreaterThan(0);
    expect(contexts.every((context) => context === undefined)).toBe(true);
  });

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
      rewrites: false,
      routes: [
        {
          method: 'GET',
          route: 'x',
          bunPath: '/x',
          params: [],
          checkedParams: [],
          shadowed: false,
          rest: false,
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
      contextOf: () => () => ({}),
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
      checkedParams: [],
      shadowed: false,
      rest: false,
      forms: [],
      anyAccept: true,
      endpoint: false,
      bodyBound: undefined,
    };
    const shape = (changed: Partial<GeneratedRouteShape>): ServerRouteShape => ({
      asyncContext: true,
      deadlines: false,
      rewrites: false,
      routes: [{ ...route, ...changed }],
    });
    expect(() => emitRoutes(shape({}))).not.toThrow();
    expect(() => emitRoutes(shape({ method: 'GET; process.exit()' }))).toThrow('is not an HTTP method token');
    expect(() => emitRoutes(shape({ route: 'users\nprocess.exit()' }))).toThrow('line terminator');
    expect(() => emitRoutes(shape({ bunPath: '/users\u2028x' }))).toThrow('line terminator');
    expect(() => emitRoutes(shape({ params: ['id = 1'] }))).toThrow('is not a name');
    expect(() => emitRoutes(shape({ params: ['*'] }))).toThrow('is not a name');
    expect(() => emitRoutes(shape({ params: ['*'], rest: true }))).not.toThrow();
    expect(() => emitRoutes(shape({ params: ['id'], checkedParams: ['other'] }))).toThrow('is not one of its params');
  });
});

describe('generated routes of overlapping, wildcard and rewritten routes', () => {
  /** A server with overlapping, wildcard and rewritten routes, serving `routes` when given. */
  async function serveRoutes(routes?: GeneratedRoutes) {
    const plugin = http({ port: 0, routes: routes ?? false })
      .get('/tasks/[id]', (ctx: HttpRequestContext) => ({ id: ctx.params['id'] }))
      .get('/tasks/mine/[view]', (ctx: HttpRequestContext) => ({ view: ctx.params['view'] }))
      .get('/tasks/[id]/notes', (ctx: HttpRequestContext) => ({ notes: ctx.params['id'] }))
      .get('/files/*', (ctx: HttpRequestContext) => ({ rest: ctx.params['*'] }))
      .get('/fr/tasks/[id]', (ctx: HttpRequestContext) => ({ fr: ctx.params['id'] }))
      .rewrite((req, path) => (req.headers.get('host')?.startsWith('fr.') ? `/fr${path}` : undefined));
    const app = application().use(plugin);
    await app.start();
    stops.push(() => app.stop());
    return plugin;
  }

  it('emits the lines that hand a request another route or a rewrite may take to the JS router', async () => {
    const shape = (await serveRoutes()).routeShape();
    if (!shape) throw new Error('the server compiled no route shape');
    const code = emitRoutes(shape);
    expect(code).toContain('if (rt.rewritten(req)) return rt.serve(req, server); // http().rewrite: on');
    expect(code).toContain('const params = rt.rest(req, R3); // wildcard: *, from the URL path');
    expect(code).toContain('if (rt.shadowed(params, R1)) return rt.serve(req, server); // another route may match it');
    // A route nothing else may match checks no other route.
    expect(code.split('rt.shadowed(').length).toBe(2);

    const routes = await importRoutes(code);
    const compiled = await serveRoutes();
    const generatedServer = await serveRoutes(routes);
    for (const [path, host] of [
      ['/tasks/1', 'localhost'],
      ['/tasks/1/notes', 'localhost'],
      ['/tasks/mine/board', 'localhost'],
      ['/tasks/mine/notes', 'localhost'],
      ['/files/a/b', 'localhost'],
      ['/files//a', 'localhost'],
      ['/tasks/1', 'fr.localhost'],
    ] as const) {
      const answer = async (port: number | undefined) => {
        const res = await fetch(`http://127.0.0.1:${port}${path}`, { headers: { host } });
        return `${res.status} ${await res.text()}`;
      };
      expect(await answer(generatedServer.getServer()?.port)).toBe(await answer(compiled.getServer()?.port));
    }
  });

  /**
   * The routing server of the differential corpus, on the server's defaults: overlapping,
   * wildcard and rewritten routes, a route with its own body limit, and an application's
   * middleware form that passes, answers or leaves by the request's headers.
   */
  async function serveRouting(routes: GeneratedRoutes | false) {
    const form = middlewareFromForm<number>({
      option: 'test({ app })',
      passes: (ctx) => ctx.headers.get('x-skip') === '1',
      answer: (ctx) => (ctx.headers.get('x-deny') === '1' ? new HttpResponse('denied', { status: 403 }) : undefined),
      enter: () => 1,
      leave: (_ctx, response) => response,
    });
    const plugin = http({ port: 0, routes })
      .use(form)
      .get('/tasks/[id]', (ctx: HttpRequestContext) => ({ id: ctx.params['id'] }))
      .get('/tasks/mine/[view]', (ctx: HttpRequestContext) => ({ view: ctx.params['view'] }))
      .get('/tasks/[id]/notes', (ctx: HttpRequestContext) => ({ notes: ctx.params['id'] }))
      .get('/files/*', (ctx: HttpRequestContext) => ({ rest: ctx.params['*'] }))
      .get('/fr/tasks/[id]', (ctx: HttpRequestContext) => ({ fr: ctx.params['id'] }))
      .post('/uploads', async (ctx: HttpRequestContext) => ({ size: (await ctx.req.text()).length }), {
        maxBodySizeBytes: 16,
      })
      .rewrite((req, path) => (req.headers.get('x-locale') === 'fr' ? `/fr${path}` : undefined));
    const app = application().use(plugin);
    await app.start();
    stops.push(() => app.stop());
    return { plugin, base: `http://localhost:${plugin.getServer()?.port}` };
  }

  specTest(
    'overlapping, wildcard and rewritten routes, a route body limit and an application form answer alike',
    {
      feature: 'typescript/generated-routes-default',
      requirement: 'default-differential',
      check: 'routing-shapes-answer-alike-on-the-differential-corpus',
    },
    async () => {
      const shaping = await serveRouting(false);
      const shape = shaping.plugin.routeShape();
      if (!shape) throw new Error('the server compiled no route shape');
      expect(shape.rewrites).toBe(true);
      expect(shape.routes.some((route) => route.rest)).toBe(true);
      expect(shape.routes.some((route) => route.shadowed)).toBe(true);
      expect(shape.routes.some((route) => route.bodyBound === 'route')).toBe(true);
      expect(shape.routes.every((route) => route.forms.some((form) => form.option === 'test({ app })'))).toBe(true);
      const { module, calls } = watched(await importRoutes(emitRoutes(shape)));
      const sink = new MemorySink();
      setRootLogger(new Logger([sink]));
      setLogLevel('debug');
      const served = await serveRouting(module);
      expect(sink.entries.some((entry) => entry.message === 'generated routes')).toBe(true);
      const paths = [
        '/tasks/1',
        '/tasks/1/notes',
        '/tasks/mine/board',
        '/tasks/mine/notes',
        '/tasks/mine',
        '/tasks/%6Dine/board',
        '/tasks/a%2Fb',
        '/files/a/b',
        '/files//a',
        '/files/',
        '/files/%2e%2e/x',
        '/fr/tasks/2',
        '/uploads',
        '/nowhere',
      ];
      const headerSets: Record<string, string>[] = [
        {},
        {},
        { 'x-locale': 'fr' },
        { 'x-skip': '1' },
        { 'x-deny': '1' },
        { Accept: 'text/html' },
        { Origin: 'https://elsewhere.example', 'Sec-Fetch-Site': 'cross-site' },
      ];
      const bodies = ['{"a":1}', 'x'.repeat(16), 'x'.repeat(17), 'x'.repeat(4096), ''];
      const pick = generator(SEED);
      const probes: Probe[] = [];
      for (const path of paths) {
        for (const headers of headerSets) {
          const method = path === '/uploads' ? 'POST' : 'GET';
          probes.push({
            name: `${method} ${path} ${JSON.stringify(headers)}`,
            method,
            path,
            headers,
            ...(method === 'POST' ? { body: pick(bodies) } : {}),
          });
        }
      }
      for (let index = 0; index < 120; index++) {
        const method = pick(['GET', 'GET', 'POST', 'HEAD', 'OPTIONS', 'PUT']);
        probes.push({
          name: `drawn ${index} of seed ${SEED}`,
          method,
          path: pick(paths),
          headers: pick(headerSets),
          ...(method === 'POST' || method === 'PUT' ? { body: pick(bodies) } : {}),
        });
      }
      const answered = new Map<Probe, { answered: Answered; route?: string }>();
      const found = await differences(shaping.base, served.base, probes, undefined, undefined, calls, answered);
      expect(found).toEqual([]);
      // Each compiled route answered some probe in its own generated code.
      const generatedRoutes = new Set(
        [...answered.values()].flatMap((entry) => (entry.answered === 'generated' && entry.route ? [entry.route] : [])),
      );
      expect([...generatedRoutes].sort()).toEqual(shape.routes.map((route) => `${route.method} ${route.route}`).sort());
    },
    60_000,
  );
});

describe('a fetch Response of a generated route', () => {
  specTest(
    'answers as on its compiled route',
    {
      feature: 'typescript/native-responses',
      requirement: 'returned-response-answers-as-returned',
      check: 'a-response-answers-alike-on-compiled-and-generated-routes',
    },
    async () => {
      const make = (status: number, body: string | null) => {
        const headers = new Headers({ Location: '/x', 'X-Kept': '1' });
        headers.append('Set-Cookie', 'a=1');
        headers.append('Set-Cookie', 'b=2');
        return new Response(body, { status, headers });
      };
      const PATHS = ['/returned', '/later', '/thrown', '/thrown-later'];
      for (const config of ['bare', 'matched', 'defaults'] as const) {
        const served = async (routes?: GeneratedRoutes) => {
          const server = http({ ...CONFIGS[config], port: 0, routes: routes ?? false });
          server.get('/returned', () => make(302, null));
          server.get('/later', async () => make(201, 'later'));
          server.get('/thrown', () => {
            throw make(302, null);
          });
          server.get('/thrown-later', async () => {
            throw make(409, 'taken');
          });
          const app = application().use(server);
          await app.start();
          stops.push(() => app.stop());
          return { server, base: `http://localhost:${server.getServer()?.port}` };
        };
        const compiled = await served();
        const shape = compiled.server.routeShape();
        if (!shape) throw new Error('the server compiled no route shape');
        const { module, calls } = watched(await importRoutes(emitRoutes(shape)));
        const generated = await served(module);
        const probes = PATHS.map((path) => ({ name: path, method: 'GET', path, headers: {} }));
        const answered = new Map<Probe, { answered: Answered; route?: string }>();
        expect(await differences(compiled.base, generated.base, probes, undefined, undefined, calls, answered)).toEqual(
          [],
        );
        expect([...answered.values()].map((entry) => entry.answered)).toEqual(PATHS.map(() => 'generated'));
        const answers = await Promise.all(
          PATHS.map(async (path) => {
            const res = await fetch(`${generated.base}${path}`, { redirect: 'manual' });
            expect(res.headers.get('x-kept')).toBe('1');
            expect(res.headers.getSetCookie()).toEqual(['a=1', 'b=2']);
            return [res.status, await res.text()];
          }),
        );
        expect(answers).toEqual([
          [302, ''],
          [201, 'later'],
          [302, ''],
          [409, 'taken'],
        ]);
      }
    },
  );
});

describe('generated route contexts', () => {
  const routeContext = { ...requirement, requirement: 'route-context' } as const;

  /** The configurations of the three context classes: plain, followed (a plugin follows the requests), deadlined. */
  const KINDS = {
    plain: { config: 'bare', followed: false },
    followed: { config: 'bare', followed: true },
    deadlined: { config: 'deadline', followed: false },
  } as const;
  type Kind = keyof typeof KINDS;

  /** A server of `kind` that records the contexts its handlers saw, serving `routes` when given. */
  async function served(kind: Kind, routes?: GeneratedRoutes) {
    const seen: HttpRequestContext[] = [];
    const copies: Record<string, unknown>[] = [];
    const { config, followed } = KINDS[kind];
    const server = http({ ...CONFIGS[config], port: 0, routes: routes ?? false });
    server.get('/items/[id]', (ctx) => {
      seen.push(ctx);
      // A copy of the context, as user code makes one: it keeps the route's fields.
      const copy = { ...ctx } as Record<string, unknown>;
      copies.push(copy);
      ctx.defer(() => {});
      return { id: ctx.params['id'], method: copy['method'], route: copy['route'], status: copy['statusCode'] ?? null };
    });
    server.get('/status', (ctx) => {
      seen.push(ctx);
      ctx.statusCode = 201;
      return { route: ctx.route, q: ctx.queryParams()['q'] ?? null, path: ctx.path() };
    });
    const app = application().use(server);
    if (followed) app.use({ name: 'follower', followsRequests: () => true } as never);
    await app.start();
    stops.push(() => app.stop());
    return { server, seen, copies, base: `http://localhost:${server.getServer()?.port}` };
  }

  /** The routes generated for `kind`'s server, imported as a build would serve them. */
  async function generatedFor(kind: Kind): Promise<GeneratedRoutes> {
    const { server } = await served(kind);
    const shape = server.routeShape();
    if (!shape) throw new Error('the server compiled no route shape');
    return importRoutes(emitRoutes(shape));
  }

  /** The fields a generated route's context adds on their first write. */
  const FIRST_WRITE = ['user', 'deadlineAt', '_body', '_queryParams', '_cachedQuery', '_logEntry', '_logStart'];

  /** The field a generated route's context reads from its server's prototype: the run that serves the request. */
  const SERVER_FIELDS = ['Symbol(served)'];

  /** The own keys of a context, symbols included, sorted by their description. */
  const ownKeys = (ctx: object) => Reflect.ownKeys(ctx).map(String).sort();

  specTest(
    'a generated route builds its context in its own shape',
    { ...routeContext, check: 'a-generated-route-builds-its-context-in-its-own-shape' },
    async () => {
      for (const kind of ['plain', 'followed', 'deadlined'] as const) {
        const routes = await generatedFor(kind);
        const compiled = await served(kind);
        const generated = await served(kind, routes);
        for (const path of ['/items/1', '/items/2', '/status', '/status?q=x']) {
          const [left, right] = await Promise.all(
            [compiled, generated].map(async ({ base }) => {
              const response = await fetch(`${base}${path}`);
              return { status: response.status, body: await response.text() };
            }),
          );
          expect({ kind, path, ...right }).toEqual({ kind, path, ...left });
        }
        const [a1, a2, b1] = generated.seen as unknown as Record<string, unknown>[];
        const [c1] = compiled.seen as unknown as Record<string, unknown>[];
        // The same class of context as a compiled route's, for every route: one prototype per class, not one per route.
        const shadow = Object.getPrototypeOf(a1) as Record<string, unknown>;
        expect(Object.getPrototypeOf(b1)).toBe(shadow);
        expect(Object.getPrototypeOf(shadow)).toBe(Object.getPrototypeOf(c1));
        // A field not written yet reads undefined on that prototype, never from Object.prototype.
        for (const field of FIRST_WRITE) {
          expect({ kind, field, shadowed: Object.hasOwn(shadow, field) && shadow[field] === undefined }).toEqual({
            kind,
            field,
            shadowed: true,
          });
        }
        // The route's constants are its own fields, as on a compiled route: a copy keeps them.
        for (const field of ['method', 'route', 'statusCode', 'params', '__matchedHandlers', '__dispatcher']) {
          expect({ kind, field, own: Object.hasOwn(a1, field) }).toEqual({ kind, field, own: true });
        }
        expect(generated.copies[0]?.['method']).toBe('GET');
        expect(generated.copies[0]?.['route']).toBe(compiled.copies[0]?.['route']);
        expect(a1['params']).toEqual({ id: '1' });
        expect(a2['params']).toEqual({ id: '2' });
        // A field a request may never write is added on its first write, not set on every request.
        for (const field of FIRST_WRITE.filter((name) => !(kind === 'deadlined' && name === 'deadlineAt'))) {
          expect({ kind, field, own: Object.hasOwn(a1, field) }).toEqual({ kind, field, own: false });
          expect({ kind, field, compiled: Object.hasOwn(c1, field) }).toEqual({ kind, field, compiled: true });
        }
        expect(Object.hasOwn(b1, '_queryParams')).toBe(true);
        // The request's abort hooks are the request itself, for a context derived from it too, as on a compiled route's.
        expect(a1[REQUEST_ABORT_HOOKS as never]).toBe(a1);
        expect((Object.create(a1) as Record<PropertyKey, unknown>)[REQUEST_ABORT_HOOKS]).toBe(a1);
        expect((Object.create(c1) as Record<PropertyKey, unknown>)[REQUEST_ABORT_HOOKS]).toBe(c1);
        // A spread copy keeps the body limit and the abort hooks, as on a compiled route's.
        const spread = { ...a1 } as Record<PropertyKey, unknown>;
        expect(spread['__maxBodySizeBytes']).toBe(c1['__maxBodySizeBytes']);
        expect(spread[REQUEST_ABORT_HOOKS]).toBe(a1);
        // Exactly the compiled route context's fields, less those added on their first write and the server's run.
        const own = ownKeys(a1);
        const firstWrite = FIRST_WRITE.filter((field) => !(kind === 'deadlined' && field === 'deadlineAt'));
        expect({ kind, extra: own.filter((key) => !ownKeys(c1).includes(key)) }).toEqual({ kind, extra: [] });
        expect({ kind, missing: ownKeys(c1).filter((key) => !own.includes(key)) }).toEqual({
          kind,
          missing: [...firstWrite, ...SERVER_FIELDS].sort(),
        });
        // A copy of the context keeps its body limit and its abort hooks.
        const copy = copyRequestContext(a1 as unknown as HttpRequestContext) as unknown as Record<PropertyKey, unknown>;
        expect(copy['__maxBodySizeBytes']).toBe(c1['__maxBodySizeBytes']);
        expect(copy[REQUEST_ABORT_HOOKS]).toBe(a1);
      }
    },
  );

  /** `module`, its route functions recording whether each answer was a promise, by `METHOD path`. */
  function recording(module: GeneratedRoutes, promised: Map<string, boolean>): GeneratedRoutes {
    return {
      fingerprint: module.fingerprint,
      createRoutes(rt) {
        const table = module.createRoutes(rt);
        for (const [path, methods] of Object.entries(table)) {
          for (const [method, route] of Object.entries(methods)) {
            methods[method] = (req, server) => {
              const answer = route(req, server);
              promised.set(`${req.method} ${path}`, answer instanceof Promise);
              return answer;
            };
          }
        }
        return table;
      },
    };
  }

  specTest(
    'a synchronous handler answers without a promise',
    { ...routeContext, check: 'a-synchronous-handler-answers-without-a-promise' },
    async () => {
      for (const config of ['bare', 'matched', 'off'] as const) {
        const promised = new Map<string, boolean>();
        const { base } = await start(config, recording(golden[config], promised));
        for (const path of ['/answers/sync', '/answers/fields/ada', '/plain', '/users']) {
          await (await fetch(`${base}${path}`)).text();
        }
        expect({ config, promised: Object.fromEntries(promised) }).toEqual({
          config,
          promised: {
            // A synchronous handler: its Response at once, in every configuration, forms included.
            'GET /answers/sync': false,
            'GET /answers/fields/:word': false,
            'GET /plain': false,
            // An asynchronous handler answers through its promise.
            'GET /users': true,
          },
        });
      }
    },
  );
});

describe("platform()'s probes", () => {
  const probeRoutes = { ...requirement, requirement: 'probe-routes' } as const;
  const PROBE_ROUTES = ['GET /healthz', 'GET /livez', 'GET /readyz', 'GET /version'];

  specTest(
    "the platform probes are routes of Bun's table",
    { ...probeRoutes, check: 'the-platform-probes-are-routes-of-buns-table' },
    async () => {
      for (const config of ['bare', 'matched', 'off'] as const) {
        const { module, calls } = watched(golden[config]);
        const served = await start(config, module);
        // Each probe is a compiled route, in the server's shape and its generated module.
        const routes = (served.server.routeShape()?.routes ?? []).map((route) => `${route.method} ${route.route}`);
        expect(routes).toEqual(expect.arrayContaining(PROBE_ROUTES));
        const code = readFileSync(join(GOLDEN, `${config}.routes.gen.ts`), 'utf8');
        for (const name of ['GET_livez', 'GET_healthz', 'GET_readyz', 'GET_version']) {
          expect(code).toContain(`function ${name}(`);
        }
        // Each answers from its generated function, as the compiled route does.
        for (const route of PROBE_ROUTES) {
          const path = route.slice('GET '.length);
          const from = calls.length;
          const response = await fetch(`${served.base}${path}`, OWN_CONNECTION);
          expect({ config, path, status: response.status }).toEqual({ config, path, status: 200 });
          expect({ config, path, calls: calls.slice(from) }).toEqual({
            config,
            path,
            calls: [{ answered: 'generated', route }],
          });
        }
        expect(await (await fetch(`${served.base}/livez`)).json()).toEqual({ status: 'ok' });
      }
    },
  );

  specTest(
    'a HEAD on a probe answers as its GET without a body',
    { ...probeRoutes, check: 'a-head-on-a-probe-answers-as-its-get-without-a-body' },
    async () => {
      for (const config of ['bare', 'matched', 'off'] as const) {
        for (const routes of [undefined, golden[config]]) {
          const { base } = await start(config, routes);
          for (const path of ['/livez', '/healthz', '/readyz', '/version']) {
            const get = await send(base, { name: 'get', method: 'GET', path });
            const head = await send(base, { name: 'head', method: 'HEAD', path });
            const mode = routes === undefined ? 'compiled' : 'generated';
            expect({ config, mode, path, status: head.status }).toEqual({ config, mode, path, status: 200 });
            expect({ config, mode, path, body: head.body }).toEqual({ config, mode, path, body: '' });
            // Its headers are the GET's, but for the length of the body it does not carry, and the
            // `connection: keep-alive` Bun writes in its place when a response has no body.
            const lengthless = (headers: [string, string][]) =>
              headers.filter(
                ([name, value]) => name !== 'content-length' && !(name === 'connection' && value === 'keep-alive'),
              );
            expect({ config, mode, path, headers: lengthless(head.headers) }).toEqual({
              config,
              mode,
              path,
              headers: lengthless(get.headers),
            });
          }
        }
      }
    },
  );

  specTest(
    'only the middlewares ahead of platform() run on a probe',
    { ...probeRoutes, check: 'only-the-middlewares-ahead-of-platform-run-on-a-probe' },
    async () => {
      // An application middleware that refuses every request, and an outermost one that marks every answer.
      const refusing = () =>
        ({
          name: 'refusing',
          warmup: async (owner) => {
            const server = await owner.ensurePlugin(HttpPlugin);
            server.use(async () => new HttpResponse('refused', { status: 401 }));
            server.useOutermost(
              middlewareFromForm({
                option: 'test({ outermost })',
                leave: (_ctx, response) => response?.setHeader('X-Outermost', 'seen'),
              }),
            );
          },
        }) as Plugin;
      for (const config of ['bare', 'matched'] as const) {
        const compiled = await start(config, undefined, [refusing()]);
        const routes = (compiled.server.routeShape()?.routes ?? []).map((route) => `${route.method} ${route.route}`);
        // The refusing middleware has no form: a route it acted on would keep the chain, and leave the shape.
        expect(routes).toEqual(expect.arrayContaining(PROBE_ROUTES));
        expect(routes).not.toContain('GET /users');
        for (const routes of [undefined, await importRoutes(await generated(config, [refusing()]))]) {
          const { base } = routes === undefined ? compiled : await start(config, routes, [refusing()]);
          for (const method of ['GET', 'HEAD']) {
            // `//livez` is no route of Bun's table: the full chain serves it, and answers it ahead of the application.
            for (const path of ['/livez', '//livez', '/readyz']) {
              const answer = await send(base, { name: 'probe', method, path });
              expect({ config, method, path, status: answer.status }).toEqual({ config, method, path, status: 200 });
              expect(answer.headers).toContainEqual(['x-outermost', 'seen']);
            }
          }
          expect((await fetch(`${base}/users`)).status).toBe(401);
        }
      }
    },
  );
});

describe('a generated route that answers a JSON value under the security headers', () => {
  /** Counts the `HttpResponse`s turned into a native `Response` while `run` runs: a native answer builds none. */
  async function built<T>(run: () => Promise<T>): Promise<{ result: T; built: number }> {
    const get = HttpResponse.prototype.get;
    let count = 0;
    HttpResponse.prototype.get = function (this: HttpResponse) {
      count++;
      return get.call(this);
    };
    try {
      return { result: await run(), built: count };
    } finally {
      HttpResponse.prototype.get = get;
    }
  }
  const exact = async (response: Response) =>
    normalized(response.status, response.headers, new Uint8Array(await response.arrayBuffer()), true);
  // A value answered at once and through a promise, one that sets its status, one the route answers 404 and
  // a failed input check, over plain HTTP and, with HSTS on, over HTTPS behind a proxy.
  const paths = [
    `/users/${USER_ID}`,
    '/users/9e8d7c6b-5a4f-4e3d-8c2b-1a0f9e8d7c6b',
    '/users/nope',
    '/answers/sync',
    '/answers/query?q=1',
    '/answers/thenable',
    '/answers/fields/word',
  ];
  const requests: RequestInit[] = [{}, { headers: { 'X-Forwarded-Proto': 'https' } }];

  it('answers with its native Response and the headers the forms add, as its compiled route', async () => {
    for (const config of ['matched', 'hsts', 'deadline'] as const) {
      const compiled = await start(config);
      const served = await start(config, await importRoutes(await generated(config)));
      for (const path of paths) {
        for (const init of requests) {
          const want = await exact(await fetch(`${compiled.base}${path}`, init));
          const got = await exact(await fetch(`${served.base}${path}`, init));
          expect({ config, path, init, ...got }).toEqual({ config, path, init, ...want });
        }
      }
      // A JSON value the route answers with status 200 builds no HttpResponse on the generated route.
      for (const path of [`/users/${USER_ID}`, '/answers/query?q=1', '/answers/thenable']) {
        for (const init of requests) {
          const { result, built: count } = await built(() =>
            fetch(`${served.base}${path}`, { ...init, ...OWN_CONNECTION }),
          );
          expect({ config, path, status: result.status, count }).toEqual({ config, path, status: 200, count: 0 });
          await result.arrayBuffer();
        }
      }
    }
  });

  it('emits the request log leave of a native answer, in a shape an older module does not match', async () => {
    const plugins = [logger()];
    const code = sourceRoutes(await generated('matched', plugins));
    expect(code).toContain('a native answer: only logger() reads its status');
    expect(code).toContain('.leave(ctx, response, undefined); // logger(): leave');
    const served = await start('matched', undefined, plugins);
    const shape = served.server.routeShape();
    if (!shape) throw new Error('the server compiled no route shape');
    const flagged = shape.routes.filter((route) => route.forms.some((form) => form.readsNativeAnswer));
    expect(flagged.length).toBeGreaterThan(0);
    // The same shape without the flag, as a module generated before it: another fingerprint.
    const unflagged: ServerRouteShape = {
      ...shape,
      routes: shape.routes.map((route) => ({
        ...route,
        forms: route.forms.map(({ readsNativeAnswer: _flag, ...form }) => form),
      })),
    };
    expect(routeShapeFingerprint(unflagged)).not.toBe(routeShapeFingerprint(shape));
    // Two loggers act per request each: no form reads the native answer, and the module keeps the HttpResponse.
    expect(sourceRoutes(await generated('matched', [logger(), logger()]))).not.toContain('reads its status');
  });

  it('answers natively under logger(), whose records are those of its compiled route, at info and debug', async () => {
    const plugins = [logger()];
    // Every answer the request log reads: JSON values of 200, a set status, 204, 400, 404 and a 500 it logs as an error.
    const logged = [
      '/users',
      `/users/${USER_ID}`,
      `/users/${UNKNOWN_ID}`,
      '/users/nope',
      '/answers/sync',
      '/answers/query?q=1',
      '/answers/thenable',
      '/answers/fields/word',
      '/answers/empty',
      '/answers/throws',
    ];
    const accepted: RequestInit[] = [
      ...requests,
      { headers: { Accept: 'application/json' } },
      { headers: { Accept: 'text/html' } },
    ];
    for (const config of ['defaults', 'matched'] as const) {
      const module = await importRoutes(await generated(config, plugins));
      for (const level of ['info', 'debug'] as const) {
        const sink = new MemorySink();
        setRootLogger(new Logger([sink]));
        setLogLevel(level);
        const records: string[] = [];
        const stop = observeLogRecords((logLevel, outcome) => records.push(`${logLevel} ${outcome}`));
        try {
          const compiled = await start(config, undefined, plugins);
          const served = await start(config, module, plugins);
          const of = async (base: string, path: string, init: RequestInit) => {
            records.length = 0;
            sink.clear();
            // Its records are those of its one request: a connection of its own (OWN_CONNECTION).
            const answer = await exact(await fetch(`${base}${path}`, { ...init, ...OWN_CONNECTION }));
            return { ...answer, records: [...records], logged: requestRecords(sink.entries) };
          };
          for (const path of logged) {
            for (const init of accepted) {
              const want = await of(compiled.base, path, init);
              const got = await of(served.base, path, init);
              expect({ config, level, path, init, ...got }).toEqual({ config, level, path, init, ...want });
            }
          }
          // A JSON value the route answers with status 200 builds no HttpResponse on the generated route.
          for (const path of ['/users', `/users/${USER_ID}`, '/answers/query?q=1', '/answers/thenable']) {
            for (const init of requests) {
              const { result, built: count } = await built(() =>
                fetch(`${served.base}${path}`, { ...init, ...OWN_CONNECTION }),
              );
              expect({ config, level, path, status: result.status, count }).toEqual({
                config,
                level,
                path,
                status: 200,
                count: 0,
              });
              await result.arrayBuffer();
            }
          }
        } finally {
          stop();
        }
      }
    }
  });
});
