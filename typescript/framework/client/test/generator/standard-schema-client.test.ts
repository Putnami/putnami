import { afterAll, describe, expect, setDefaultTimeout } from 'bun:test';
import { spawnSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { api, application, type DiscoveredRoute, endpoint, generateOpenApiSpec, http } from '@putnami/application';
import { specTest } from '@putnami/runtime/spectest';
import { toStandardJsonSchema } from '@valibot/to-json-schema';
import * as v from 'valibot';
import { z } from 'zod';
import { readOpenApiSource } from '../../src/generator/openapi-reader';
import { generateTypeScriptClient } from '../../src/generator/ts/ts-generator';

// tsc runs in a child process: give it the time a loaded CI host needs.
setDefaultTimeout(120_000);

const WORKSPACE_ROOT = resolve(import.meta.dir, '..', '..', '..', '..', '..');
const CLIENT_ROOT = resolve(import.meta.dir, '..', '..');
const firstParty = { client: { security: { alternatives: [{ allOf: [] }] } } } as const;

/**
 * The client a first-party document generates for two endpoints declared with
 * Standard Schema validators, one Zod and one Valibot: provider declaration,
 * published contract, strict reader, emitted client.
 */
function generatedClient() {
  const createItem = endpoint()
    .params(z.object({ shop: z.string() }))
    .query(z.object({ dryRun: z.enum(['yes', 'no']).optional() }))
    .body(
      z.object({
        name: z.string().min(1),
        price: z.number().positive(),
        tags: z.array(z.string()).default([]),
        note: z.string().nullable(),
      }),
    )
    .returns(z.object({ id: z.uuid(), name: z.string(), count: z.int32(), total: z.int() }))
    .handle(() => ({ id: '00000000-0000-0000-0000-000000000000', name: 'lamp', count: 1, total: 2 }));
  const placeOrder = endpoint()
    .body(toStandardJsonSchema(v.object({ title: v.string(), count: v.optional(v.number(), 1) })))
    .returns(toStandardJsonSchema(v.object({ ok: v.boolean(), kind: v.picklist(['a', 'b']) })))
    .handle(() => ({ ok: true, kind: 'a' as const }));
  const routes: DiscoveredRoute[] = [
    { method: 'POST', path: '/shops/[shop]/items', schemas: createItem.schemas, meta: firstParty },
    { method: 'POST', path: '/orders', schemas: placeOrder.schemas, meta: firstParty },
  ];
  const doc = generateOpenApiSpec(routes, {
    info: { title: 'Shop', version: '1.0.0' },
    client: { service: { id: 'shop', audience: 'api://shop' }, credentials: {} },
  });
  const ir = readOpenApiSource(JSON.stringify(doc), { mode: 'firstParty' });
  return generateTypeScriptClient(ir, { packageName: '@test/shop-client' });
}

/** A consumer of the generated client: it compiles only when the client is typed by the validators. */
const CONSUMER = `
import type { OrdersClient } from './orders-client';
import type { ShopsClient } from './shops-client';

declare const shops: ShopsClient;
declare const orders: OrdersClient;

export async function consume(): Promise<void> {
  const item = await shops.postShops_shopItems({
    path: { shop: 'north' },
    query: { dryRun: 'yes' },
    body: { name: 'lamp', price: 3, note: null },
  });
  const id: string = item.id;
  const count: number = item.count;
  // A Zod int() publishes as int64, which a generated client reads as a bigint, as a native Int.
  const total: bigint = item.total;

  // @ts-expect-error the body's price is a number
  await shops.postShops_shopItems({ path: { shop: 'north' }, body: { name: 'lamp', price: '3', note: null } });
  // @ts-expect-error the body requires its name
  await shops.postShops_shopItems({ path: { shop: 'north' }, body: { price: 3, note: null } });
  // @ts-expect-error dryRun is one of yes or no
  await shops.postShops_shopItems({ path: { shop: 'north' }, query: { dryRun: 'maybe' }, body: { name: 'l', price: 1, note: null } });

  const order = await orders.postOrders({ body: { title: 'pens' } });
  const ok: boolean = order.ok;
  const kind: 'a' | 'b' = order.kind;
  // @ts-expect-error the order's title is a string
  await orders.postOrders({ body: { title: 1 } });
  void [id, count, total, ok, kind];
}
`;

describe('a generated client of a Standard Schema endpoint', () => {
  specTest(
    'types the parameters, the body and the result of a Zod and a Valibot operation',
    {
      feature: 'typescript/api-contracts',
      requirement: 'standard-schema-validators',
      check: 'the-generated-client-types-a-standard-schema-operation',
    },
    () => {
      const files = generatedClient();
      const types = files.find((file) => file.path === 'src/types.ts')?.content ?? '';
      expect(types).toContain(
        'export type PostShopsShopItemsBody = { name: string; price: number; tags?: Array<string>; note: string | null };',
      );
      expect(types).toContain('export type PostOrdersBody = { title: string; count?: number };');

      const root = mkdtempSync(join(tmpdir(), 'clientgen-standard-schema-'));
      try {
        for (const file of files) {
          const destination = join(root, file.path);
          mkdirSync(dirname(destination), { recursive: true });
          writeFileSync(destination, file.content);
        }
        writeFileSync(join(root, 'src', 'consumer.ts'), CONSUMER);
        writeFileSync(
          join(root, 'tsconfig.json'),
          JSON.stringify({
            compilerOptions: {
              noEmit: true,
              strict: true,
              module: 'esnext',
              moduleResolution: 'bundler',
              target: 'esnext',
              lib: ['ESNext', 'DOM'],
              types: [],
              skipLibCheck: true,
              paths: { '@putnami/client': [join(CLIENT_ROOT, 'src/index.ts')] },
            },
            include: ['src/**/*.ts'],
          }),
        );
        const tsc = join(WORKSPACE_ROOT, 'node_modules', '.bin', 'tsc');
        expect(existsSync(tsc), 'workspace TypeScript compiler').toBe(true);
        const result = spawnSync(tsc, ['--project', join(root, 'tsconfig.json')], { cwd: root, encoding: 'utf8' });
        expect(`${result.stdout ?? ''}${result.stderr ?? ''}`).toBe('');
        expect(result.status).toBe(0);
      } finally {
        rmSync(root, { force: true, recursive: true });
      }
    },
  );

  specTest(
    'a union the client decodes to one branch round-trips through a served endpoint, and an overlapping one is refused',
    {
      feature: 'typescript/api-contracts',
      requirement: 'standard-schema-validators',
      check: 'the-generated-client-types-a-standard-schema-operation',
    },
    async () => {
      const contract = {
        info: { title: 'Modes', version: '1.0.0' },
        client: { service: { id: 'modes', audience: 'api://modes' }, credentials: {} },
      };
      // The server accepts 'auto' with both branches; a generated client decodes one branch exactly.
      const overlapping = endpoint()
        .body(z.object({ mode: z.union([z.literal('auto'), z.string()]) }))
        .handle(() => undefined);
      expect(() =>
        generateOpenApiSpec(
          [{ method: 'POST', path: '/modes', schemas: overlapping.schemas, meta: firstParty }],
          contract,
        ),
      ).toThrow('is a union whose branches may overlap (anyOf)');

      const Mode = z.object({
        mode: z.union([z.literal('auto'), z.number()]),
        // Of other JSON types, an array among them: disjoint.
        tags: z.union([z.string(), z.array(z.string())]),
        // A null branch is read on the union node.
        note: z.union([z.string().nullable(), z.number()]),
        label: z.string().nullable(),
        count: z.int32(),
      });
      const modes = endpoint()
        .body(Mode)
        .returns(Mode)
        .handle(async (ctx) => await ctx.body());
      const doc = generateOpenApiSpec(
        [{ method: 'POST', path: '/modes', schemas: modes.schemas, meta: firstParty }],
        contract,
      );
      const files = generateTypeScriptClient(readOpenApiSource(JSON.stringify(doc), { mode: 'firstParty' }), {
        packageName: '@test/modes-client',
      });
      const dir = mkdtempSync(join(testRoot, 'standard-union-'));
      cleanup.push(dir);
      for (const file of files) {
        const destination = join(dir, file.path);
        mkdirSync(dirname(destination), { recursive: true });
        writeFileSync(
          destination,
          file.content.replaceAll("'@putnami/client'", JSON.stringify(join(CLIENT_ROOT, 'src/index.ts'))),
        );
      }

      const httpPlugin = http({ port: 0 });
      const plugin = api({ autoScan: false });
      plugin.register('/modes', { POST: modes }, 'POST');
      const app = application().use(httpPlugin).use(plugin);
      await app.start();
      try {
        const { ModesClient } = (await import(join(dir, 'src', 'modes-client.ts'))) as {
          ModesClient: new (config: {
            baseUrl: string;
            transport: 'http';
          }) => { postModes(input: { body: ModeValue }): Promise<ModeValue> };
        };
        const client = new ModesClient({
          baseUrl: `http://localhost:${httpPlugin.getServer()?.port}`,
          transport: 'http',
        });
        const values: ModeValue[] = [
          { mode: 'auto', tags: ['a', 'b'], note: null, label: null, count: 2 },
          { mode: 3, tags: 'a', note: 'n', label: 'l', count: -1 },
          { mode: 0, tags: [], note: 5, label: null, count: 0 },
        ];
        for (const value of values) {
          // biome-ignore lint/performance/noAwaitInLoops: one call after the other keeps a failure readable
          expect(await client.postModes({ body: value })).toEqual(value);
        }
      } finally {
        await app.stop();
      }
    },
  );
});

type ModeValue = {
  mode: 'auto' | number;
  tags: string | string[];
  note: string | number | null;
  label: string | null;
  count: number;
};

const testRoot = join(CLIENT_ROOT, 'node_modules', '.putnami-test');
mkdirSync(testRoot, { recursive: true });
const cleanup: string[] = [];
afterAll(() => {
  for (const dir of cleanup) rmSync(dir, { recursive: true, force: true });
});
