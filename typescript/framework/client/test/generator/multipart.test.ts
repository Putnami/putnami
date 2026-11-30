import { afterAll, beforeAll, describe, expect } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { readOpenApiSpec } from '../../src/generator/openapi-reader';
import { generateStrictTypeScriptClient } from '../../src/generator/ts/strict-ts-generator';
import { ClientRequestEncodingError } from '../../src/runtime/errors';
import { HttpTransport } from '../../src/runtime/http-transport';
import { multipartBody } from '../../src/runtime/multipart';
import { responseCacheKey } from '../../src/runtime/response-cache';

const feature = 'typescript/service-clients';
const requirement = 'multipart-bodies';

const BINARY: Record<string, unknown> = { type: 'string', format: 'binary' };

function document(properties: Record<string, unknown> = {}) {
  return {
    openapi: '3.0.3',
    info: { title: 'Gallery', version: '1' },
    'x-putnami-client': { protocolVersion: 1, service: { id: 'gallery', audience: 'gallery' }, credentials: {} },
    paths: {
      '/photos': {
        post: {
          operationId: 'postPhotos',
          'x-putnami-client': {
            stream: 'unary',
            transports: [{ protocol: 'rest-json', path: '/photos', encoding: 'json' }],
            security: { alternatives: [{ allOf: [] }] },
            errors: [],
            idempotency: { kind: 'non-idempotent' },
          },
          requestBody: {
            required: true,
            content: {
              'multipart/form-data': {
                schema: {
                  type: 'object',
                  additionalProperties: false,
                  properties: {
                    caption: { type: 'string' },
                    rank: { type: 'integer', format: 'int32' },
                    photo: BINARY,
                    scans: { type: 'array', items: BINARY },
                    ...properties,
                  },
                  required: ['caption', 'photo'],
                },
                encoding: { photo: { contentType: 'image/png, image/jpeg' } },
              },
            },
          },
          responses: {
            '200': {
              description: 'OK',
              content: {
                'application/json': {
                  schema: { type: 'object', properties: { size: { type: 'integer', format: 'int32' } } },
                },
              },
            },
          },
        },
      },
    },
    // biome-ignore lint/suspicious/noExplicitAny: mutable foreign-document boundary fixture
  } as any;
}

describe('multipart request bodies', () => {
  specTest(
    'reads a multipart body of files, lists of files and scalars',
    { feature, requirement, check: 'the-reader-accepts-a-multipart-body-of-files-and-scalars' },
    () => {
      const spec = readOpenApiSpec(document());
      const [content] = spec.services[0].methods[0].request?.content ?? [];
      expect(content?.mediaType).toBe('multipart/form-data');
      const properties = (content?.schema as { properties?: Record<string, unknown> } | undefined)?.properties;
      expect(properties?.['photo']).toEqual(BINARY);
      expect(properties?.['scans']).toEqual({ type: 'array', items: BINARY });
    },
  );

  specTest(
    'refuses a nested object, a free-form body and an encoding for an undeclared part',
    { feature, requirement, check: 'a-nested-object-in-a-multipart-body-is-refused' },
    () => {
      expect(() =>
        readOpenApiSpec(document({ meta: { type: 'object', properties: { a: { type: 'string' } } } })),
      ).toThrow(/nested object has no form encoding/);
      expect(() =>
        readOpenApiSpec(document({ tags: { type: 'array', items: { type: 'array', items: { type: 'string' } } } })),
      ).toThrow(/nested object has no form encoding/);
      const freeForm = document();
      freeForm.paths['/photos'].post.requestBody.content['multipart/form-data'].schema.additionalProperties = true;
      expect(() => readOpenApiSpec(freeForm)).toThrow(/declares each of its parts/);
      const stray = document();
      stray.paths['/photos'].post.requestBody.content['multipart/form-data'].encoding = {
        other: { contentType: 'x/y' },
      };
      expect(() => readOpenApiSpec(stray)).toThrow(/not a part/);
      // A binary string anywhere else in a JSON document stays refused.
      const json = document();
      const media = json.paths['/photos'].post.requestBody.content['multipart/form-data'];
      delete media.encoding;
      json.paths['/photos'].post.requestBody.content = { 'application/json': media };
      expect(() => readOpenApiSpec(json)).toThrow(/not representable inside a JSON document/);
    },
  );

  describe('sending', () => {
    let server: ReturnType<typeof Bun.serve>;
    let received: { contentType: string; fields: [string, string][] } | undefined;

    beforeAll(() => {
      server = Bun.serve({
        port: 0,
        async fetch(req) {
          const form = await req.formData();
          const fields: [string, string][] = [];
          for (const [name, value] of form.entries()) {
            fields.push([name, typeof value === 'string' ? value : `file:${(value as Blob).size}`]);
          }
          received = { contentType: req.headers.get('Content-Type') ?? '', fields };
          return Response.json({ size: fields.length });
        },
      });
    });

    afterAll(() => {
      server.stop(true);
    });

    specTest(
      'the emitted method types files as Blob and sends the body as FormData, each list item a part',
      { feature, requirement, check: 'the-emitted-client-sends-form-data' },
      async () => {
        const source = generateStrictTypeScriptClient(readOpenApiSpec(document()))
          .map((file) => file.content)
          .join('\n');
        expect(source).toContain(
          'export type PostPhotosBody = { caption: string; rank?: number; photo: Blob; scans?: Array<Blob> };',
        );
        expect(source).toContain('body: multipartBody(input.body),');
        expect(source).not.toContain('requestSchema');

        const transport = new HttpTransport(`http://localhost:${server.port}`);
        const body = multipartBody({
          caption: 'Cat',
          rank: 3,
          photo: new Blob([new Uint8Array(5)]),
          scans: [new Blob(['a']), new Blob(['bc'])],
          note: undefined,
        });
        const response = await transport.execute<{ size: number }>({
          method: 'POST',
          path: '/photos',
          headers: new Headers(),
          body,
        });
        expect(response.data).toEqual({ size: 5 });
        expect(received?.contentType).toStartWith('multipart/form-data; boundary=');
        expect(received?.fields).toEqual([
          ['caption', 'Cat'],
          ['rank', '3'],
          ['photo', 'file:5'],
          ['scans', 'file:1'],
          ['scans', 'file:2'],
        ]);
        expect(() => multipartBody({ meta: { a: 1 } as never })).toThrow(ClientRequestEncodingError);

        // An upload is never cached: a JSON rendering of its files would give
        // two different uploads one key. A provider refuses to publish one.
        expect(
          responseCacheKey('postPhotos', { method: 'PUT', path: '/photos', headers: new Headers(), body }),
        ).toBeUndefined();
      },
    );
  });
});
