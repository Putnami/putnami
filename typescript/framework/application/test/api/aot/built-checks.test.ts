import { afterAll, beforeAll, describe, expect } from 'bun:test';
import { readFileSync, rmSync } from 'node:fs';
import { join } from 'node:path';
import { Constrained, MinLength } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { type ApiPlugin, api } from '../../../src/api/api.plugin';
import { generateApiLoader } from '../../../src/api/api-codegen';
import { endpoint } from '../../../src/api/route/endpoint';
import { application } from '../../../src/application';
import { http } from '../../../src/http/http.plugin';
import { checksBuiltFromSource } from './function-count';

const packageRoot = join(import.meta.dir, '..', '..', '..');
const fixtures = join(import.meta.dir, 'fixtures-checks');
const original = process.env['PUTNAMI_PROJECT_ROOT'];
const requirement = { feature: 'typescript/api-contracts', requirement: 'build-compiled-validators' } as const;

const JSON_TYPE = { 'content-type': 'application/json' };

/** The requests of the parity corpus: valid inputs, and one rejected input of each kind. */
const REQUESTS: { name: string; path: string; init: RequestInit }[] = [
  {
    name: 'valid',
    path: '/items/7?verbose=true',
    init: {
      method: 'POST',
      headers: { 'content-type': 'application/json', 'x-tenant': 'acme' },
      body: JSON.stringify({ email: 'a@b.co', name: 'n' }),
    },
  },
  {
    name: 'invalid param',
    path: '/items/seven',
    init: {
      method: 'POST',
      headers: { 'content-type': 'application/json', 'x-tenant': 'acme' },
      body: JSON.stringify({ email: 'a@b.co', name: 'n' }),
    },
  },
  {
    name: 'invalid query',
    path: '/items/7?verbose=maybe',
    init: {
      method: 'POST',
      headers: { 'content-type': 'application/json', 'x-tenant': 'acme' },
      body: JSON.stringify({ email: 'a@b.co', name: 'n' }),
    },
  },
  {
    name: 'missing header',
    path: '/items/7',
    init: { method: 'POST', headers: JSON_TYPE, body: JSON.stringify({ email: 'a@b.co', name: 'n' }) },
  },
  {
    name: 'multi-method POST',
    path: '/multi',
    init: { method: 'POST', headers: JSON_TYPE, body: JSON.stringify({ name: 'n' }) },
  },
  {
    name: 'multi-method PUT, invalid',
    path: '/multi',
    init: { method: 'PUT', headers: JSON_TYPE, body: JSON.stringify({ count: 'many' }) },
  },
  {
    name: 'invalid body',
    path: '/items/7',
    init: {
      method: 'POST',
      headers: { 'content-type': 'application/json', 'x-tenant': 'acme' },
      body: JSON.stringify({ email: 'nope', name: '' }),
    },
  },
];

/** Serves `plugin` and answers the corpus: each request's status and body. */
async function answers(plugin: ApiPlugin): Promise<{ name: string; status: number; body: unknown }[]> {
  const server = http({ port: 0, secure: false });
  const app = application().use(server).use(plugin);
  await app.start();
  try {
    const base = `http://localhost:${server.getServer()?.port}`;
    const out: { name: string; status: number; body: unknown }[] = [];
    for (const { name, path, init } of REQUESTS) {
      const response = await fetch(`${base}${path}`, init);
      out.push({ name, status: response.status, body: await response.json() });
    }
    return out;
  } finally {
    await app.stop();
  }
}

describe('input validators compiled at build', () => {
  beforeAll(() => {
    process.env['PUTNAMI_PROJECT_ROOT'] = packageRoot;
  });
  afterAll(() => {
    if (original === undefined) delete process.env['PUTNAMI_PROJECT_ROOT'];
    else process.env['PUTNAMI_PROJECT_ROOT'] = original;
    rmSync(join(packageRoot, '.gen', 'test', 'api', 'aot'), { recursive: true, force: true });
  });

  specTest(
    'a scanned endpoint validates its params, query, headers and body with the checks the build wrote, as the generic validator does',
    { ...requirement, check: 'a-scanned-endpoint-validates-with-the-checks-compiled-at-build' },
    async () => {
      // api({ aot }) is on by default: the loader holds the check of each input.
      const { apiLoaderPath } = await generateApiLoader(fixtures, undefined);
      const source = readFileSync(apiLoaderPath, 'utf8');
      for (const input of ['params', 'query', 'headers', 'body']) expect(source).toContain(`${input}: { digest: '`);
      // A multi-method module gets the checks of each method's endpoint.
      expect(source).toContain('{ methods: { POST: { checks: { body: {');
      expect(source).toContain('PUT: { checks: { body: {');
      const loader = (await import(apiLoaderPath)) as { default: ApiPlugin };
      const built = await answers(loader.default);
      const fixture = (await import(join(fixtures, 'items', '[id]', 'post.ts'))) as { default: object };
      const multi = (await import(join(fixtures, 'multi', 'route.ts'))) as object;
      const generic = await answers(
        api({ autoScan: false }).register('items/[id]', fixture, 'POST').register('multi', multi),
      );
      expect(built).toEqual(generic);
      expect(built[0]).toEqual({
        name: 'valid',
        status: 200,
        body: {
          params: { id: 7 },
          query: { verbose: true },
          headers: { 'x-tenant': 'acme' },
          body: { email: 'a@b.co', name: 'n', age: 30 },
        },
      });
      expect(built.slice(1).map(({ status }) => status)).toEqual([400, 400, 400, 200, 400, 400]);
    },
  );

  specTest(
    'a server built with the checks validates its inputs without building a function from source',
    { ...requirement, check: 'a-built-server-builds-no-validator-from-source' },
    async () => {
      const { apiLoaderPath } = await generateApiLoader(fixtures, undefined, false, true, true, undefined, 'built');
      const loader = (await import(`${apiLoaderPath}?no-function`)) as { default: ApiPlugin };
      let served: Awaited<ReturnType<typeof answers>> = [];
      const built = await checksBuiltFromSource(async () => {
        // Twice each request: validateSchema compiles a schema at its second validation.
        served = await answers(loader.default);
        served = await answers(loader.default);
      });
      expect(served.map(({ status }) => status)).toEqual([200, 400, 400, 400, 200, 400, 400]);
      expect(built).toBe(0);
      // The count sees a check built from source: the same endpoint, without the build's checks.
      const fresh = endpoint()
        .body({ name: Constrained(MinLength(1)) })
        .handle(async (ctx) => ({ body: await ctx.body() }));
      const server = http({ port: 0, secure: false });
      const app = application()
        .use(server)
        .use(api({ autoScan: false }).register('names', { POST: fresh }, 'POST'));
      // It is compiled when the server starts, not on the request.
      const atStart = await checksBuiltFromSource(() => app.start());
      const onRequest = await checksBuiltFromSource(async () => {
        const response = await fetch(`http://localhost:${server.getServer()?.port}/names`, {
          method: 'POST',
          headers: JSON_TYPE,
          body: JSON.stringify({ name: 'n' }),
        });
        await response.arrayBuffer();
      });
      await app.stop();
      expect([atStart, onRequest]).toEqual([1, 0]);
    },
  );

  specTest(
    'an endpoint whose schema changed since the build compiles its validator again',
    { ...requirement, check: 'an-endpoint-changed-since-the-build-compiles-its-validator-again' },
    async () => {
      const today = endpoint()
        .body({ name: Constrained(MinLength(3)) })
        .handle(async (ctx) => ({ body: await ctx.body() }));
      // A check the build wrote for another schema: used, it would accept anything.
      const stale = { checks: { body: { digest: '00000000', create: () => () => ({ stale: true }) } } };
      const server = http({ port: 0, secure: false });
      const app = application()
        .use(server)
        .use(api({ autoScan: false }).register('names', { POST: today }, 'POST', stale));
      await app.start();
      try {
        const base = `http://localhost:${server.getServer()?.port}/names`;
        const short = await fetch(base, { method: 'POST', headers: JSON_TYPE, body: JSON.stringify({ name: 'ab' }) });
        expect(short.status).toBe(400);
        await short.arrayBuffer();
        const long = await fetch(base, { method: 'POST', headers: JSON_TYPE, body: JSON.stringify({ name: 'abc' }) });
        expect(await long.json()).toEqual({ body: { name: 'abc' } });
      } finally {
        await app.stop();
      }
    },
  );
});
