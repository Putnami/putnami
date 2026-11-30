import { describe, expect } from 'bun:test';
import { Stream } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { toStandardJsonSchema } from '@valibot/to-json-schema';
import * as v from 'valibot';
import { z } from 'zod';
import type { DiscoveredRoute } from '../../src/api';
import { endpoint } from '../../src/api/route/endpoint';
import type { EndpointDefinition } from '../../src/api/route/endpoint.types';
import { generateOpenApiSpec, type OpenApiDocument } from '../../src/openapi/openapi';
import { generateProto } from '../../src/proto/proto';

const feature = 'typescript/api-contracts';
const requirement = 'standard-schema-validators';

const clientOptions = {
  info: { title: 'Shop', version: '1.0.0' },
  client: { service: { id: 'shop', audience: 'api://shop' }, credentials: {} },
};
const firstParty = { client: { security: { alternatives: [{ allOf: [] }] } } } as const;

function route(method: string, path: string, definition: EndpointDefinition, client = true): DiscoveredRoute {
  return {
    method,
    path,
    schemas: definition.schemas,
    ...(definition.responses ? { responses: definition.responses } : {}),
    ...(definition.meta ? { meta: definition.meta } : {}),
    ...(client ? { meta: { ...definition.meta, ...firstParty } } : {}),
  } as DiscoveredRoute;
}

function document(routes: DiscoveredRoute[], client = true): OpenApiDocument {
  return generateOpenApiSpec(routes, client ? clientOptions : { info: clientOptions.info });
}

describe('the contract of a Standard Schema endpoint', () => {
  specTest(
    'a Zod endpoint publishes its parameters, body and response from the JSON Schema the validator declares',
    { feature, requirement, check: 'the-contract-publishes-the-validators-json-schema' },
    () => {
      const create = endpoint()
        .params(z.object({ shop: z.string() }))
        .query(z.object({ dryRun: z.enum(['yes', 'no']).optional(), page: z.coerce.number().int().default(1) }))
        .body(
          z.object({
            name: z.string().min(1),
            id: z.uuid(),
            kind: z.literal('item'),
            note: z.string().nullable(),
            tags: z.array(z.string()).default([]),
            price: z.number().gt(0),
          }),
        )
        .returns(z.object({ id: z.uuid(), count: z.int32(), extra: z.unknown() }))
        .handle(() => undefined);
      const doc = document([route('POST', '/shops/[shop]/items', create)]);
      const operation = doc.paths['/shops/{shop}/items']['post'];

      expect(operation.parameters).toEqual([
        { name: 'shop', in: 'path', required: true, schema: { type: 'string' } },
        { name: 'dryRun', in: 'query', required: false, schema: { type: 'string', enum: ['yes', 'no'] } },
        {
          name: 'page',
          in: 'query',
          required: false,
          schema: {
            type: 'integer',
            format: 'int64',
            minimum: -9_007_199_254_740_991,
            maximum: 9_007_199_254_740_991,
            default: 1,
          },
        },
      ]);
      const body = operation.requestBody?.content['application/json'].schema;
      expect(body?.required).toEqual(['name', 'id', 'kind', 'note', 'price']);
      expect(body?.properties?.['kind']).toEqual({ type: 'string', enum: ['item'] });
      expect(body?.properties?.['note']).toEqual({ type: 'string', nullable: true });
      expect(body?.properties?.['price']).toMatchObject({ type: 'number', minimum: 0, exclusiveMinimum: true });
      expect(body?.properties?.['id']).toMatchObject({ type: 'string', format: 'uuid' });
      expect(body?.properties?.['tags']).toEqual({ type: 'array', items: { type: 'string' }, default: [] });

      const returned = operation.responses['200'].content?.['application/json'].schema;
      expect(returned?.additionalProperties).toBe(false);
      expect(returned?.properties?.['count']).toEqual({
        type: 'integer',
        format: 'int32',
        minimum: -2_147_483_648,
        maximum: 2_147_483_647,
      });
      expect(returned?.properties?.['extra']).toEqual({ 'x-putnami-json': 'any' } as never);
      expect(operation['x-putnami-client']?.stream).toBe('unary');
    },
  );

  specTest(
    'a Standard Schema headers validator publishes header parameters, and a framework-owned one is refused',
    { feature, requirement, check: 'a-standard-schema-headers-validator-is-validated-and-published' },
    () => {
      const list = endpoint()
        .headers(z.object({ 'x-tenant': z.string(), 'x-page-size': z.coerce.number().int().optional() }))
        .handle(() => undefined);
      const operation = document([route('GET', '/tenants', list)]).paths['/tenants']['get'];
      expect(operation.parameters).toEqual([
        { name: 'x-tenant', in: 'header', required: true, schema: { type: 'string' } },
        expect.objectContaining({ name: 'x-page-size', in: 'header', required: false }),
      ]);

      const owned = endpoint()
        .headers(z.object({ authorization: z.string() }))
        .handle(() => undefined);
      expect(() => document([route('GET', '/owned', owned)])).toThrow(
        "header parameter 'authorization' is framework-owned",
      );

      const mixed = endpoint()
        .headers(z.object({ 'X-Tenant': z.string() }))
        .handle(() => undefined);
      expect(() => document([route('GET', '/mixed', mixed)], false)).toThrow('declare "X-Tenant" as "x-tenant"');
    },
  );

  specTest(
    'a Valibot endpoint wrapped for JSON Schema publishes its body and response',
    { feature, requirement, check: 'the-contract-publishes-the-validators-json-schema' },
    () => {
      const order = endpoint()
        .body(
          toStandardJsonSchema(v.object({ title: v.string(), count: v.optional(v.number(), 1), kind: v.literal('x') })),
        )
        .returns(toStandardJsonSchema(v.object({ ok: v.boolean() })))
        .handle(() => ({ ok: true }));
      const operation = document([route('POST', '/orders', order)]).paths['/orders']['post'];
      expect(operation.requestBody?.content['application/json'].schema).toEqual({
        type: 'object',
        properties: {
          title: { type: 'string' },
          count: { type: 'number', default: 1 },
          kind: { type: 'string', enum: ['x'] },
        },
        required: ['title', 'kind'],
      });
      expect(operation.responses['200'].content?.['application/json'].schema).toEqual({
        type: 'object',
        properties: { ok: { type: 'boolean' } },
        required: ['ok'],
      });
    },
  );

  specTest(
    'a document without a client contract keeps the OpenAPI 3.0 keywords a contract could not carry',
    { feature, requirement, check: 'the-contract-publishes-the-validators-json-schema' },
    () => {
      const lenient = endpoint()
        .body(z.object({ size: z.number().multipleOf(5), any: z.unknown() }))
        .handle(() => undefined);
      const schema = document([route('PUT', '/sizes', lenient, false)], false).paths['/sizes']['put'].requestBody
        ?.content['application/json'].schema;
      expect(schema?.properties).toEqual({ size: { type: 'number', multipleOf: 5 }, any: {} } as never);
    },
  );

  specTest(
    'a response declared with .response() keeps the primary Standard Schema response',
    { feature, requirement, check: 'the-contract-publishes-the-validators-json-schema' },
    () => {
      const created = endpoint()
        .returns(z.object({ id: z.string() }))
        .response(201, 'Created', { id: String })
        .handle(() => undefined);
      const responses = document([route('POST', '/things', created, false)], false).paths['/things']['post'].responses;
      // Both responses carry one shape, which the document promotes to one component.
      expect(responses['201'].content?.['application/json'].schema).toEqual(
        responses['200'].content?.['application/json'].schema as never,
      );
      expect(responses['200'].content?.['application/json'].schema.$ref).toStartWith('#/components/schemas/');
    },
  );

  specTest(
    'a cache key field may name a property of a Standard Schema input',
    { feature, requirement, check: 'the-contract-publishes-the-validators-json-schema' },
    () => {
      const cached = endpoint()
        .params(z.object({ id: z.string() }))
        .query(z.object({ lang: z.string().optional() }))
        .returns(z.object({ id: z.string(), version: z.string() }))
        .handle(() => undefined);
      const policy = (keyFields: string[]) => ({
        client: {
          ...firstParty.client,
          resilience: { cache: { freshMs: 1000, staleMs: 2000, maxEntries: 10, keyFields } },
        },
      });
      const publish = (keyFields: string[]) =>
        document([{ ...route('GET', '/docs/[id]', cached), meta: policy(keyFields) } as DiscoveredRoute]);
      expect(() => publish(['path.id', 'query.lang'])).not.toThrow();
      expect(() => publish(['query.missing'])).toThrow("keyFields entry 'query.missing' names no request input");

      const body = endpoint()
        .body(z.object({ term: z.string() }))
        .handle(() => undefined);
      const search = (keyFields: string[]) =>
        document([
          {
            ...route('POST', '/search', body),
            meta: { client: { ...policy(keyFields).client, idempotency: { kind: 'safe' } } },
          } as DiscoveredRoute,
        ]);
      expect(() => search(['body', 'body.term'])).not.toThrow();
      expect(() => search(['body.other'])).toThrow("keyFields entry 'body.other' names no request input");
    },
  );
});

describe('a Standard Schema endpoint the contract cannot publish', () => {
  specTest(
    'a validator without the Standard JSON Schema interface fails with the route named',
    { feature, requirement, check: 'a-validator-without-a-json-schema-fails-publication' },
    () => {
      const plain = endpoint()
        .body(v.object({ title: v.string() }))
        .handle(() => undefined);
      expect(() => document([route('POST', '/orders', plain)])).toThrow(
        'endpoint POST /orders body: the valibot validator does not implement the Standard JSON Schema interface',
      );
    },
  );

  specTest(
    'a response the validator cannot convert fails with the route and the reason named',
    { feature, requirement, check: 'a-validator-without-a-json-schema-fails-publication' },
    () => {
      const transformed = endpoint()
        .returns(z.object({ id: z.string().transform(Number) }))
        .handle(() => undefined);
      expect(() => document([route('GET', '/ids', transformed)])).toThrow(
        "endpoint GET /ids returns: the validator's output cannot be converted to JSON Schema",
      );
    },
  );

  specTest(
    'a keyword the first-party contract cannot carry fails with the keyword named',
    { feature, requirement, check: 'a-validator-without-a-json-schema-fails-publication' },
    () => {
      const multiple = endpoint()
        .body(z.object({ size: z.number().multipleOf(5) }))
        .handle(() => undefined);
      expect(() => document([route('PUT', '/sizes', multiple)])).toThrow(
        'endpoint PUT /sizes body at size: the schema uses multipleOf, which a first-party contract cannot carry',
      );

      type Node = { name: string; children: Node[] };
      const node: z.ZodType<Node> = z.object({
        name: z.string(),
        get children() {
          return z.array(node);
        },
      });
      const recursive = endpoint()
        .body(node)
        .handle(() => undefined);
      expect(() => document([route('POST', '/trees', recursive)])).toThrow('is recursive');
    },
  );

  specTest(
    'params that are not an object of named properties fail',
    { feature, requirement, check: 'a-validator-without-a-json-schema-fails-publication' },
    () => {
      const scalar = endpoint()
        .query(z.string())
        .handle(() => undefined);
      expect(() => document([route('GET', '/scalars', scalar, false)], false)).toThrow(
        'a Standard Schema validator of query must describe an object with named properties',
      );
    },
  );

  specTest(
    'a protobuf descriptor refuses a Standard Schema endpoint rather than publishing an empty message',
    { feature, requirement, check: 'a-validator-without-a-json-schema-fails-publication' },
    () => {
      const zod = endpoint()
        .body(z.object({ name: z.string() }))
        .handle(() => undefined);
      expect(() => generateProto([route('POST', '/items', zod, false)], { packageName: 'shop.v1' })).toThrow(
        'declares a Standard Schema validator, which a protobuf message cannot carry',
      );
      // A stream keeps its native declaration and stays publishable.
      const stream = endpoint()
        .returns(Stream({ event: String }))
        .handle(() => undefined);
      expect(stream.schemas?.returns).toEqual({ event: String });
    },
  );
});
