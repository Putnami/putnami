import { afterAll, afterEach, describe, expect, setDefaultTimeout } from 'bun:test';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { Int } from '@putnami/runtime';
import type { StandardSchemaV1 } from '@putnami/utils';
import { specTest } from '@putnami/runtime/spectest';
import * as v from 'valibot';
import { z } from 'zod';
import { api } from '../../src/api/api.plugin';
import { endpoint } from '../../src/api/route/endpoint';
import type { EndpointDefinition } from '../../src/api/route/endpoint.types';
import { type Application, application } from '../../src/application';
import { http } from '../../src/http/http.plugin';
import type { HttpMethod } from '../../src/http/http-method.type';

// One case spawns processes: give it the time a loaded CI host needs.
setDefaultTimeout(120_000);

const feature = 'typescript/api-contracts';
const requirement = 'standard-schema-validators';

describe('Standard Schema validators', () => {
  let app: Application | undefined;

  afterEach(async () => {
    await app?.stop();
    app = undefined;
  });

  async function serve(routes: Record<string, { method: HttpMethod; definition: EndpointDefinition }>) {
    const httpPlugin = http({ port: 0 });
    const plugin = api({ autoScan: false });
    for (const [path, { method, definition }] of Object.entries(routes)) {
      plugin.register(path, { [method]: definition }, method);
    }
    app = application().use(httpPlugin).use(plugin);
    await app.start();
    return `http://localhost:${httpPlugin.getServer()?.port}`;
  }

  function json(body: unknown): RequestInit {
    return { method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify(body) };
  }

  specTest(
    'a Zod params, query and body validate the request and type the handler',
    { feature, requirement, check: 'a-standard-schema-input-is-validated-and-typed' },
    async () => {
      const definition = endpoint()
        .params(z.object({ id: z.coerce.number().int() }))
        .query(z.object({ verbose: z.enum(['yes', 'no']).optional() }))
        .body(z.object({ name: z.string().min(1), tags: z.array(z.string()).default([]) }))
        .returns(z.object({ id: z.number(), name: z.string(), tags: z.array(z.string()), verbose: z.boolean() }))
        .handle(async (ctx) => {
          const id: number = ctx.params.id;
          const verbose: 'yes' | 'no' | undefined = ctx.queryParams().verbose;
          const body = await ctx.body();
          const name: string = body.name;
          const tags: string[] = body.tags;
          return { id, name, tags, verbose: verbose === 'yes' };
        });
      expect(definition.schemas?.standard?.body).toBeDefined();
      expect(definition.schemas?.body).toBeUndefined();
      const baseUrl = await serve({ '/items/[id]': { method: 'POST', definition } });

      const res = await fetch(`${baseUrl}/items/42?verbose=yes`, json({ name: 'lamp' }));
      expect(res.status).toBe(200);
      expect(await res.json()).toEqual({ id: 42, name: 'lamp', tags: [], verbose: true });
    },
  );

  specTest(
    'a Valibot params and body validate the request and type the handler',
    { feature, requirement, check: 'a-standard-schema-input-is-validated-and-typed' },
    async () => {
      const definition = endpoint()
        .params(v.object({ id: v.pipe(v.string(), v.transform(Number), v.integer()) }))
        .body(v.object({ name: v.pipe(v.string(), v.minLength(1)), count: v.optional(v.number(), 1) }))
        .handle(async (ctx) => {
          const id: number = ctx.params.id;
          const { name, count } = await ctx.body();
          const total: number = count;
          return { id, name, total };
        });
      const baseUrl = await serve({ '/orders/[id]': { method: 'POST', definition } });

      const res = await fetch(`${baseUrl}/orders/7`, json({ name: 'pen' }));
      expect(res.status).toBe(200);
      expect(await res.json()).toEqual({ id: 7, name: 'pen', total: 1 });
    },
  );

  specTest(
    'an asynchronous validator delays the handler until it settles',
    { feature, requirement, check: 'a-standard-schema-input-is-validated-and-typed' },
    async () => {
      const known = z.string().refine(async (value) => value === 'acme', { message: 'unknown tenant' });
      const definition = endpoint()
        .params(z.object({ tenant: known }))
        .query(z.object({ page: z.coerce.number().default(1) }))
        .handle((ctx) => ({ tenant: ctx.params.tenant, page: ctx.queryParams().page }));
      const baseUrl = await serve({ '/tenants/[tenant]': { method: 'GET', definition } });

      const ok = await fetch(`${baseUrl}/tenants/acme?page=3`);
      expect(ok.status).toBe(200);
      expect(await ok.json()).toEqual({ tenant: 'acme', page: 3 });

      const refused = await fetch(`${baseUrl}/tenants/other`);
      expect(refused.status).toBe(400);
      const body = (await refused.json()) as { errors?: { field: string }[] };
      expect(body.errors?.map((error) => error.field)).toEqual(['params.tenant']);
    },
  );

  specTest(
    'a rejected Zod body answers 400 with one error per issue, its field the issue path',
    { feature, requirement, check: 'a-rejected-standard-schema-input-answers-400-with-its-issues' },
    async () => {
      const definition = endpoint()
        .body(z.object({ name: z.string().min(1), items: z.array(z.object({ qty: z.number().positive() })) }))
        .handle(async (ctx) => (await ctx.body()).name);
      const baseUrl = await serve({ '/carts': { method: 'POST', definition } });

      const res = await fetch(`${baseUrl}/carts`, json({ name: '', items: [{ qty: 1 }, { qty: -2 }] }));
      expect(res.status).toBe(400);
      const body = (await res.json()) as { message: string; errors?: { field: string; message: string }[] };
      expect(body.errors?.map((error) => error.field)).toEqual(['body.name', 'body.items[1].qty']);
      expect(body.errors?.every((error) => error.message.startsWith(`${error.field}: `))).toBe(true);
    },
  );

  specTest(
    'a rejected Valibot query and a missing body answer 400',
    { feature, requirement, check: 'a-rejected-standard-schema-input-answers-400-with-its-issues' },
    async () => {
      const search = endpoint()
        .query(v.object({ q: v.pipe(v.string(), v.minLength(3)) }))
        .handle((ctx) => ({ q: ctx.queryParams().q }));
      const create = endpoint()
        .body(v.object({ name: v.string() }))
        .handle(async (ctx) => (await ctx.body()).name);
      const baseUrl = await serve({
        '/search': { method: 'GET', definition: search },
        '/things': { method: 'POST', definition: create },
      });

      const short = await fetch(`${baseUrl}/search?q=ab`);
      expect(short.status).toBe(400);
      expect(((await short.json()) as { errors?: { field: string }[] }).errors?.[0]?.field).toBe('query.q');

      const empty = await fetch(`${baseUrl}/things`, { method: 'POST' });
      expect(empty.status).toBe(400);
    },
  );

  specTest(
    'a Zod headers validator reads the lowercase request headers and types ctx.headerParams()',
    { feature, requirement, check: 'a-standard-schema-headers-validator-is-validated-and-published' },
    async () => {
      const definition = endpoint()
        .headers(z.object({ 'x-tenant': z.string().min(2), 'x-page-size': z.coerce.number().int().default(20) }))
        .handle((ctx) => {
          const { 'x-tenant': tenant, 'x-page-size': size } = ctx.headerParams();
          const pageSize: number = size;
          return { tenant, pageSize, raw: ctx.headers.get('X-Tenant') };
        });
      expect(definition.schemas?.headers).toBeUndefined();
      expect(definition.schemas?.standard?.headers).toBeDefined();
      const baseUrl = await serve({ '/tenants': { method: 'GET', definition } });

      const ok = await fetch(`${baseUrl}/tenants`, { headers: { 'X-Tenant': 'acme', 'X-Page-Size': '5' } });
      expect(ok.status).toBe(200);
      expect(await ok.json()).toEqual({ tenant: 'acme', pageSize: 5, raw: 'acme' });

      const defaulted = await fetch(`${baseUrl}/tenants`, { headers: { 'x-tenant': 'acme' } });
      expect(await defaulted.json()).toEqual({ tenant: 'acme', pageSize: 20, raw: 'acme' });

      const refused = await fetch(`${baseUrl}/tenants`, { headers: { 'x-tenant': 'a' } });
      expect(refused.status).toBe(400);
      const body = (await refused.json()) as { errors?: { field: string }[] };
      expect(body.errors?.map((error) => error.field)).toEqual(['headers.x-tenant']);
      expect((await fetch(`${baseUrl}/tenants`)).status).toBe(400);
    },
  );

  specTest(
    'a native headers schema replaces a Standard Schema one',
    { feature, requirement, check: 'a-standard-schema-headers-validator-is-validated-and-published' },
    () => {
      const replaced = endpoint()
        .headers(z.object({ 'x-tenant': z.string() }))
        .headers({ 'x-tenant': String })
        .handle(() => undefined);
      expect(replaced.schemas?.standard).toBeUndefined();
      expect(replaced.schemas?.headers).toEqual({ 'x-tenant': String });
    },
  );

  specTest(
    'a native slot replaces a Standard Schema validator, and a native endpoint carries none',
    { feature, requirement, check: 'a-native-endpoint-keeps-its-compiled-validation' },
    async () => {
      const native = endpoint()
        .params({ id: Int })
        .handle((ctx) => ({ id: ctx.params.id }));
      expect(native.schemas?.standard).toBeUndefined();
      // The Standard Schema wrapper composes only the endpoints that declare a validator.
      expect(native.handler.name).not.toBe('standardSchemaValidation');
      expect(
        endpoint()
          .params(z.object({ id: z.string() }))
          .handle(() => undefined).handler.name,
      ).toBe('standardSchemaValidation');

      const replaced = endpoint()
        .params(z.object({ id: z.string() }))
        .params({ id: Int })
        .handle((ctx) => ({ id: ctx.params.id }));
      expect(replaced.schemas?.standard).toBeUndefined();
      expect(replaced.schemas?.params).toEqual({ id: Int });

      const baseUrl = await serve({ '/natives/[id]': { method: 'GET', definition: replaced } });
      const res = await fetch(`${baseUrl}/natives/12`);
      expect(res.status).toBe(200);
      expect(await res.json()).toEqual({ id: 12 });
      expect((await fetch(`${baseUrl}/natives/abc`)).status).toBe(400);
    },
  );

  specTest(
    'a stream endpoint refuses a Standard Schema validator',
    { feature, requirement, check: 'a-native-endpoint-keeps-its-compiled-validation' },
    async () => {
      const { Stream } = await import('@putnami/runtime');
      expect(() =>
        endpoint()
          .params(z.object({ id: z.string() }))
          .returns(Stream({ event: String }))
          .handle(() => undefined),
      ).toThrow('a Standard Schema validator is accepted on a unary endpoint only');
    },
  );

  specTest(
    'an endpoint with route middleware validates its Standard Schema input',
    { feature, requirement, check: 'a-standard-schema-input-is-validated-and-typed' },
    async () => {
      const definition = endpoint()
        .cors()
        .body(z.object({ name: z.string() }))
        .handle(async (ctx) => ({ name: (await ctx.body()).name }));
      const baseUrl = await serve({ '/cors': { method: 'POST', definition } });
      const ok = await fetch(`${baseUrl}/cors`, json({ name: 'a' }));
      expect(ok.status).toBe(200);
      expect(await ok.json()).toEqual({ name: 'a' });
      expect((await fetch(`${baseUrl}/cors`, json({ name: 1 }))).status).toBe(400);
    },
  );

  specTest(
    'native and Standard Schema slots mix on one endpoint',
    { feature, requirement, check: 'a-standard-schema-input-is-validated-and-typed' },
    async () => {
      const definition = endpoint()
        .params({ id: Int })
        .query(z.object({ lang: z.enum(['en', 'fr']).default('en') }))
        .body({ name: String })
        .returns(z.object({ id: z.number(), lang: z.string(), name: z.string() }))
        .handle(async (ctx) => {
          const id: number = ctx.params.id;
          const lang: 'en' | 'fr' = ctx.queryParams().lang;
          const { name } = await ctx.body();
          return { id, lang, name };
        });
      expect(definition.schemas?.params).toEqual({ id: Int });
      expect(Object.keys(definition.schemas?.standard ?? {}).sort()).toEqual(['query', 'returns']);
      const baseUrl = await serve({ '/mixed/[id]': { method: 'POST', definition } });

      const ok = await fetch(`${baseUrl}/mixed/5?lang=fr`, json({ name: 'x' }));
      expect(await ok.json()).toEqual({ id: 5, lang: 'fr', name: 'x' });
      expect((await fetch(`${baseUrl}/mixed/abc`, json({ name: 'x' }))).status).toBe(400);
      expect((await fetch(`${baseUrl}/mixed/5?lang=de`, json({ name: 'x' }))).status).toBe(400);
      expect((await fetch(`${baseUrl}/mixed/5`, json({ name: 1 }))).status).toBe(400);
    },
  );

  specTest(
    'a validator that throws answers 500, and a refused slot leaves no unhandled rejection behind',
    { feature, requirement, check: 'a-rejected-standard-schema-input-answers-400-with-its-issues' },
    async () => {
      const throwing = (async: boolean) =>
        ({
          '~standard': {
            version: 1,
            vendor: 'test',
            validate: () => {
              if (async) return Promise.reject(new Error('validator failed'));
              throw new Error('validator failed');
            },
          },
        }) as StandardSchemaV1<unknown, Record<string, string>>;
      const unhandled: unknown[] = [];
      const listener = (reason: unknown) => unhandled.push(reason);
      process.on('unhandledRejection', listener);
      try {
        const baseUrl = await serve({
          '/sync-throw': {
            method: 'GET',
            definition: endpoint()
              .query(throwing(false))
              .handle(() => 'no'),
          },
          '/async-throw': {
            method: 'GET',
            definition: endpoint()
              .query(throwing(true))
              .handle(() => 'no'),
          },
          // The params fail first; the query's rejection still has to be observed.
          '/both/[id]': {
            method: 'GET',
            definition: endpoint()
              .params(z.object({ id: z.string().refine(async () => false, 'refused') }))
              .query(throwing(true))
              .handle(() => 'no'),
          },
          '/returns-throw': {
            method: 'GET',
            definition: endpoint()
              .returns(throwing(false))
              .handle(() => ({ ok: true })),
          },
        });
        expect((await fetch(`${baseUrl}/sync-throw`)).status).toBe(500);
        expect((await fetch(`${baseUrl}/async-throw`)).status).toBe(500);
        expect((await fetch(`${baseUrl}/both/1`)).status).toBe(400);
        // The development check of a response logs a throwing validator, as production answers.
        const answered = await fetch(`${baseUrl}/returns-throw`);
        expect(answered.status).toBe(200);
        expect(await answered.json()).toEqual({ ok: true });
        await Bun.sleep(20);
        expect(unhandled).toEqual([]);
      } finally {
        process.off('unhandledRejection', listener);
      }
    },
  );

  specTest(
    'the composed handler rejects a refused input rather than throwing',
    { feature, requirement, check: 'a-rejected-standard-schema-input-answers-400-with-its-issues' },
    async () => {
      const definition = endpoint()
        .params(z.object({ id: z.string().uuid() }))
        .handle((ctx) => ctx.params.id);
      const call = definition.handler({ params: { id: 'nope' } } as never);
      expect(call).toBeInstanceOf(Promise);
      await expect(call).rejects.toMatchObject({ status: 400 });
    },
  );
});

/**
 * A `returns` validator checks the answer in development only. The check reads
 * `NODE_ENV` when its module loads, so each case runs in its own process.
 */
describe('the Standard Schema .returns() check', () => {
  const packageRoot = join(import.meta.dir, '..', '..');
  const testRoot = join(packageRoot, 'node_modules', '.putnami-test');
  mkdirSync(testRoot, { recursive: true });
  const probeDir = mkdtempSync(join(testRoot, 'standard-returns-'));
  const probe = join(probeDir, 'probe.ts');
  writeFileSync(
    probe,
    `import { z } from 'zod';
import { endpoint } from ${JSON.stringify(join(packageRoot, 'src', 'index.ts'))};
import { buildHttpEndpointHandler } from ${JSON.stringify(join(packageRoot, 'src', 'api', 'route', 'endpoint-helpers.ts'))};
const def = endpoint().returns(z.object({ id: z.number() })).handle(() => ({ id: 'not a number' }));
const result = await buildHttpEndpointHandler(def as never)({ route: '/probe' } as never);
console.log('ANSWERED ' + JSON.stringify(result));
`,
  );
  afterAll(() => rmSync(probeDir, { recursive: true, force: true }));

  function run(nodeEnv: string): string {
    const result = Bun.spawnSync([process.execPath, probe], {
      cwd: packageRoot,
      env: { ...process.env, NODE_ENV: nodeEnv },
      stdout: 'pipe',
      stderr: 'pipe',
      timeout: 60_000,
    });
    const output = result.stdout.toString() + result.stderr.toString();
    if (result.exitCode !== 0) throw new Error(`the probe failed:\n${output}`);
    expect(output).toContain('ANSWERED {"id":"not a number"}');
    return output;
  }

  specTest(
    'warns on an answer outside the validator in development and stays silent in production',
    { feature, requirement, check: 'a-standard-schema-input-is-validated-and-typed' },
    () => {
      expect(run('development')).toContain('[response-validation] /probe — response.id: ');
      expect(run('production')).not.toContain('[response-validation]');
    },
  );
});
