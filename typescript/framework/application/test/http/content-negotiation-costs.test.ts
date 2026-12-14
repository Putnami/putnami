import { afterEach, describe, expect } from 'bun:test';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { specTest } from '@putnami/runtime/spectest';
import { application, type Application } from '../../src/application';
import { chosenTypesKept } from '../../src/http/content-negotiation';
import { http } from '../../src/http/http.plugin';
import { servedByFetch } from '../../src/http/native-endpoints';
import { emitRoutes, type GeneratedRoutes, type RouteRuntime } from '../../src/http/route-generation';
import type { RouteHandler } from '../../src/http/route.type';
import type { ServerOptions } from '../../src/http/server.config';

const feature = 'typescript/content-negotiation-costs';

const started: Application[] = [];
const dirs: string[] = [];
afterEach(async () => {
  while (started.length > 0) await started.pop()?.stop();
  for (const dir of dirs.splice(0)) rmSync(dir, { recursive: true, force: true });
});

/**
 * A server with a route that reads its request and a literal endpoint. With
 * `pipeline`, each route is kept on the fetch path: its value is negotiated as
 * the pipeline negotiates it.
 */
function negotiatingApp(options: ServerOptions, routes: GeneratedRoutes | false, pipeline: boolean) {
  const kept = <H extends RouteHandler>(handler: H): H => (pipeline ? servedByFetch(handler) : handler);
  const server = http({ port: 0, ...options, routes });
  server.get(
    '/value',
    kept((ctx) => ({ path: ctx.path(), n: 1 })),
  );
  // A literal handler: a generated route answers it from the Response built at start.
  server.get(
    '/literal',
    kept(() => ({ ok: true })),
  );
  const app = application().use(server);
  return { app, server };
}

async function startApp(options: ServerOptions, routes: GeneratedRoutes | false, pipeline: boolean) {
  const { app, server } = negotiatingApp(options, routes, pipeline);
  started.push(app);
  await app.start();
  return `http://localhost:${server.getServer()?.port}`;
}

/** The routes generated for the shape of {@link negotiatingApp}, as a build writes them. */
async function generatedFor(options: ServerOptions): Promise<GeneratedRoutes> {
  const { app, server } = negotiatingApp(options, false, false);
  await app.start();
  const shape = server.routeShape();
  await app.stop();
  if (!shape) throw new Error('the server compiled no route shape');
  const dir = mkdtempSync(join(tmpdir(), 'negotiation-costs-'));
  dirs.push(dir);
  const path = join(dir, 'routes.gen.ts');
  writeFileSync(path, emitRoutes(shape));
  return (await import(path)) as GeneratedRoutes;
}

/** `routes`, counting the requests its literal answers answer. */
function countingLiterals(routes: GeneratedRoutes): { routes: GeneratedRoutes; answered: () => number } {
  let answered = 0;
  const watch = (rt: RouteRuntime): RouteRuntime =>
    new Proxy(rt, {
      get(target, key, receiver) {
        const value = Reflect.get(target, key, receiver);
        if (key !== 'literal') return value;
        return (route: unknown) => {
          const answer = (value as (r: unknown) => ((req: Request) => Response | undefined) | undefined)(route);
          if (answer === undefined) return undefined;
          return (req: Request) => {
            const response = answer(req);
            if (response !== undefined) answered++;
            return response;
          };
        };
      },
    });
  return {
    routes: { ...routes, createRoutes: (rt: RouteRuntime) => routes.createRoutes(watch(rt)) },
    answered: () => answered,
  };
}

/** What negotiation decides of an answer: status, Content-Type, Vary and body. */
async function negotiated(base: string, path: string, accept: string | undefined) {
  const res = await fetch(base + path, { headers: accept === undefined ? {} : { Accept: accept } });
  return {
    status: res.status,
    contentType: res.headers.get('content-type'),
    vary: res.headers.get('vary'),
    body: await res.text(),
  };
}

const ACCEPTS: (string | undefined)[] = [
  undefined,
  '*/*',
  'application/json',
  'application/json, text/plain, */*',
  'application/json;q=0.9, application/yaml;q=0.5',
  'text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8',
  'text/html',
  'text/plain',
  'application/xml',
  'application/yaml',
  'image/png',
  'image/png, */*;q=0.1',
];

describe('content negotiation costs', () => {
  for (const [name, options] of [
    ['the defaults', {}],
    ['negotiation without the protections', { secure: false, requestTimeoutMs: 0 }],
  ] as const) {
    specTest(
      `an Accept that chooses JSON is answered natively, as the pipeline answers it, under ${name}`,
      {
        feature,
        requirement: 'json-chosen-natively',
        check: 'an-accept-that-chooses-json-is-answered-natively-as-the-pipeline-answers-it',
      },
      async () => {
        const pipeline = await startApp(options, false, true);
        const compiled = await startApp(options, false, false);
        const { routes, answered } = countingLiterals(await generatedFor(options));
        const generated = await startApp(options, routes, false);
        for (const accept of ACCEPTS) {
          for (const path of ['/value', '/literal']) {
            const expected = await negotiated(pipeline, path, accept);
            for (const [served, base] of [
              ['compiled', compiled],
              ['generated', generated],
            ] as const) {
              expect({ served, path, accept, ...(await negotiated(base, path, accept)) }).toEqual({
                served,
                path,
                accept,
                ...expected,
              });
            }
          }
        }
        // The literal route answers from its Response built at start each request whose Accept chooses JSON.
        const before = answered();
        await negotiated(generated, '/literal', 'application/json, text/plain, */*');
        await negotiated(generated, '/literal', 'text/html');
        expect(answered() - before).toBe(1);
        // The chosen types are kept by header value: a bounded cache.
        expect(chosenTypesKept()).toBeLessThanOrEqual(64);
      },
    );
  }
});
