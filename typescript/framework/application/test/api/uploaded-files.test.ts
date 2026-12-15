import { afterEach, describe, expect } from 'bun:test';
import { ArrayOf, File, Int, Optional } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import type { DiscoveredRoute } from '../../src/api';
import { api } from '../../src/api/api.plugin';
import { endpoint } from '../../src/api/route/endpoint';
import type { EndpointDefinition } from '../../src/api/route/endpoint.types';
import { type Application, application } from '../../src/application';
import { http } from '../../src/http/http.plugin';
import { generateOpenApiSpec } from '../../src/openapi/openapi';
import { OpenApiPlugin, openapi } from '../../src/openapi/openapi.plugin';
import { ProtoPlugin, proto } from '../../src/proto/proto.plugin';
import { grpc } from '../../src/grpc/grpc.plugin';
import { applyInputValidation } from '../../src/api/route/validation';
import { FORM_DATA } from '../../src/http/http-context.builder';
import type { HttpRequestContext } from '../../src/http/http-context.type';
import { MapOf } from '@putnami/runtime';

const feature = 'typescript/api-contracts';
const requirement = 'uploaded-files';

const PNG = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 13, 0x49, 0x48, 0x44, 0x52]);
const PDF = new TextEncoder().encode('%PDF-1.7\n%');

const upload = endpoint()
  .body({
    title: String,
    rank: Optional(Int),
    image: File({ type: ['image/png', 'image/jpeg'], maxBytes: 64 }),
    attachments: Optional(ArrayOf(File({ type: 'application/pdf', maxBytes: 32 }))),
  })
  .handle(async (ctx) => {
    const { title, rank, image, attachments } = await ctx.body();
    // The handler reads each part as the platform's File, typed.
    const name: string = image.name;
    return {
      title,
      rank: rank ?? null,
      image: { name, size: image.size },
      attachments: (attachments ?? []).map((file: File) => file.size),
    };
  });

function form(fields: Record<string, string | Blob | (string | Blob)[]>): FormData {
  const data = new FormData();
  for (const [key, value] of Object.entries(fields)) {
    for (const item of Array.isArray(value) ? value : [value]) data.append(key, item);
  }
  return data;
}

function png(name = 'a.png', size = PNG.length): globalThis.File {
  const content = new Uint8Array(size);
  content.set(PNG.subarray(0, Math.min(size, PNG.length)));
  return new globalThis.File([content], name, { type: 'image/png' });
}

describe('uploaded files', () => {
  let app: Application | undefined;

  afterEach(async () => {
    await app?.stop();
    app = undefined;
  });

  async function serve(definition: EndpointDefinition): Promise<string> {
    const httpPlugin = http({ port: 0 });
    const plugin = api({ autoScan: false });
    plugin.register('/uploads', { POST: definition }, 'POST');
    app = application().use(httpPlugin).use(plugin);
    await app.start();
    return `http://localhost:${httpPlugin.getServer()?.port}/uploads`;
  }

  async function errorsOf(res: Response): Promise<{ field: string; message: string }[]> {
    expect(res.status).toBe(400);
    return ((await res.json()) as { errors: { field: string; message: string }[] }).errors;
  }

  specTest(
    'a declared file reaches the handler typed, beside coerced form fields',
    { feature, requirement, check: 'a-declared-file-is-validated-and-typed' },
    async () => {
      // No content type option: the File field makes the body multipart.
      expect(upload.schemas?.bodyContentType).toBe('multipart/form-data');
      const url = await serve(upload);
      const res = await fetch(url, { method: 'POST', body: form({ title: 'Cat', rank: '3', image: png('cat.png') }) });
      expect(res.status).toBe(200);
      expect(await res.json()).toEqual({
        title: 'Cat',
        rank: 3,
        image: { name: 'cat.png', size: PNG.length },
        attachments: [],
      });
    },
  );

  specTest(
    'a list field receives every part its name carries, and a single part as a list of one',
    { feature, requirement, check: 'a-list-of-files-receives-every-part' },
    async () => {
      const url = await serve(upload);
      const pdf = (size: number) => new Blob([PDF, new Uint8Array(size - PDF.length)], { type: 'application/pdf' });
      const many = await fetch(url, {
        method: 'POST',
        body: form({ title: 'Docs', image: png(), attachments: [pdf(12), pdf(20), pdf(16)] }),
      });
      expect(((await many.json()) as { attachments: number[] }).attachments).toEqual([12, 20, 16]);
      const one = await fetch(url, {
        method: 'POST',
        body: form({ title: 'Doc', image: png(), attachments: pdf(14) }),
      });
      expect(((await one.json()) as { attachments: number[] }).attachments).toEqual([14]);
    },
  );

  specTest(
    'a file past its bound, a missing file or text in a file field answers 400 with the field path',
    { feature, requirement, check: 'a-file-outside-its-bounds-answers-400-with-its-path' },
    async () => {
      const url = await serve(upload);
      expect(
        await errorsOf(await fetch(url, { method: 'POST', body: form({ title: 'Big', image: png('big.png', 65) }) })),
      ).toEqual([{ field: 'body.image', message: 'body.image must be at most 64 bytes' }]);
      expect(await errorsOf(await fetch(url, { method: 'POST', body: form({ title: 'None' }) }))).toEqual([
        { field: 'body.image', message: 'body.image is required' },
      ]);
      expect(
        await errorsOf(await fetch(url, { method: 'POST', body: form({ title: 'Text', image: 'not a file' }) })),
      ).toEqual([{ field: 'body.image', message: 'body.image must be of type file' }]);
    },
  );

  specTest(
    'the type is read from the leading bytes, not from the part content type',
    { feature, requirement, check: 'the-type-is-detected-from-the-leading-bytes' },
    async () => {
      const url = await serve(upload);
      // A PDF labeled image/png is still a PDF.
      const disguised = new globalThis.File([PDF], 'cat.png', { type: 'image/png' });
      const pdfAsPng = await fetch(url, { method: 'POST', body: form({ title: 'Fake', image: disguised }) });
      expect(await errorsOf(pdfAsPng)).toEqual([
        { field: 'body.image', message: 'body.image must be a file of type image/png, image/jpeg' },
      ]);
      // A PNG labeled octet-stream is a PNG; a list item is named by its index.
      const labeled = new globalThis.File([PNG], 'x.bin', { type: 'application/octet-stream' });
      const res = await fetch(url, {
        method: 'POST',
        body: form({ title: 'Mixed', image: labeled, attachments: [new Blob([PDF]), new Blob([PNG])] }),
      });
      expect(await errorsOf(res)).toEqual([
        { field: 'body.attachments[1]', message: 'body.attachments[1] must be a file of type application/pdf' },
      ]);
      // A declared detector names a text format the built-in one cannot.
      const csv = endpoint()
        .body({
          table: File({
            type: 'text/csv',
            maxBytes: 64,
            detect: (head) => (new TextDecoder().decode(head).includes(',') ? 'text/csv' : undefined),
          }),
        })
        .handle(async (ctx) => (await ctx.body()).table.size);
      await app?.stop();
      const csvUrl = await serve(csv);
      expect(
        await (await fetch(csvUrl, { method: 'POST', body: form({ table: new Blob(['a,b\n1,2']) }) })).json(),
      ).toBe(7);
      expect((await fetch(csvUrl, { method: 'POST', body: form({ table: new Blob(['plain']) }) })).status).toBe(400);
    },
  );

  specTest(
    'a File outside a multipart body, or below its top level, is refused where it is declared',
    { feature, requirement, check: 'a-declared-file-is-validated-and-typed' },
    () => {
      const image = File({ maxBytes: 8 });
      expect(() => endpoint().body({ image }, { contentType: 'application/json' })).toThrow(
        /only in a multipart\/form-data body/,
      );
      expect(() => endpoint().body({ nested: { image } })).toThrow(/top level of the body/);
      expect(() => endpoint().query({ image })).toThrow(/.query\(\) cannot declare one/);
      expect(() => endpoint().params({ image })).toThrow(/.params\(\) cannot declare one/);
      expect(() => endpoint().headers({ image })).toThrow(/.headers\(\) cannot declare one/);
      expect(() => endpoint().returns({ image })).toThrow(/.returns\(\) cannot declare one/);
      expect(() => endpoint().response(201, { image })).toThrow(/.response\(\) cannot declare one/);
      expect(() => endpoint().throws(409, 'Conflict', { image })).toThrow(/.throws\(\) cannot declare one/);
      // A multipart part is a scalar, a file or a list of them.
      expect(() => endpoint().body({ image, meta: { a: String } })).toThrow(/nested object or a map/);
      expect(() => endpoint().body({ image, tags: MapOf(String, String) })).toThrow(/nested object or a map/);
      const scalars = endpoint()
        .body({ name: String }, { contentType: 'multipart/form-data' })
        .handle(() => undefined);
      expect(scalars.schemas?.bodyContentType).toBe('multipart/form-data');
    },
  );

  specTest(
    'the OpenAPI document publishes a multipart body with binary parts and their types',
    { feature, requirement, check: 'the-contract-publishes-a-multipart-body' },
    () => {
      const route = { method: 'POST', path: '/uploads', schemas: upload.schemas } as DiscoveredRoute;
      const doc = generateOpenApiSpec([route], { info: { title: 'Gallery', version: '1.0.0' } });
      expect(doc.paths['/uploads']['post'].requestBody).toEqual({
        required: true,
        content: {
          'multipart/form-data': {
            schema: {
              type: 'object',
              additionalProperties: false,
              properties: {
                title: { type: 'string' },
                rank: expect.objectContaining({ type: 'integer' }),
                image: { type: 'string', format: 'binary' },
                attachments: { type: 'array', items: { type: 'string', format: 'binary' } },
              },
              required: ['title', 'image'],
            },
            encoding: {
              image: { contentType: 'image/png, image/jpeg' },
              attachments: { contentType: 'application/pdf' },
            },
          },
        },
      });

      // A response cache keys its entries by the body; a file has no key, so
      // a provider refuses to publish a cache on an upload.
      const cached = {
        ...route,
        method: 'PUT',
        meta: {
          client: {
            security: { alternatives: [{ allOf: [] }] },
            idempotency: { kind: 'idempotent' },
            resilience: { cache: { freshMs: 5000 } },
          },
        },
      } as unknown as DiscoveredRoute;
      expect(() =>
        generateOpenApiSpec([cached], {
          info: { title: 'Gallery', version: '1.0.0' },
          client: { service: { id: 'gallery', audience: 'api://gallery' }, credentials: {} },
        }),
      ).toThrow(/cannot key a multipart upload by its files/);
    },
  );

  specTest(
    'an empty file input is no file, and a body without a content type still checks its files',
    { feature, requirement, check: 'a-file-outside-its-bounds-answers-400-with-its-path' },
    async () => {
      const url = await serve(upload);
      // The part a browser sends for an unfilled optional file input.
      const empty = new globalThis.File([], '', { type: 'application/octet-stream' });
      const res = await fetch(url, {
        method: 'POST',
        body: form({ title: 'No scans', image: png(), attachments: empty }),
      });
      expect(res.status).toBe(200);
      expect(((await res.json()) as { attachments: number[] }).attachments).toEqual([]);

      // A single-file field sent as an empty part beside a file reads as that file.
      const beside = await fetch(url, {
        method: 'POST',
        body: form({ title: 'Beside', image: [empty, png('cat.png')] }),
      });
      expect(beside.status).toBe(200);
      expect(((await beside.json()) as { image: { name: string } }).image.name).toBe('cat.png');

      // A web action validates its form through the same pipeline without
      // declaring a content type: its files are still checked by their bytes.
      const schema = { image: File({ type: 'image/png', maxBytes: 64 }) };
      const parsed = new FormData();
      parsed.append('image', new globalThis.File([PDF], 'x.png', { type: 'image/png' }));
      const raw = Object.defineProperty({ image: parsed.get('image') }, FORM_DATA, { value: parsed });
      const ctx = { body: async () => raw } as unknown as HttpRequestContext;
      applyInputValidation(ctx, { body: schema });
      await expect(ctx.body()).rejects.toThrow(/body.image must be a file of type image\/png/);
    },
  );

  specTest(
    'a malformed form answers 400, and a single-file field sent twice is refused',
    { feature, requirement, check: 'a-file-outside-its-bounds-answers-400-with-its-path' },
    async () => {
      const url = await serve(upload);
      const cut = await fetch(url, {
        method: 'POST',
        headers: { 'Content-Type': 'multipart/form-data; boundary=XyZ' },
        body: '--XyZ\r\nContent-Disposition: form-data; name="title"\r\n\r\nCut',
      });
      expect(cut.status).toBe(400);
      const noBoundary = await fetch(url, {
        method: 'POST',
        headers: { 'Content-Type': 'multipart/form-data' },
        body: 'title=x',
      });
      expect(noBoundary.status).toBe(400);
      expect(
        await errorsOf(await fetch(url, { method: 'POST', body: form({ title: 'Two', image: [png(), png()] }) })),
      ).toEqual([{ field: 'body.image', message: 'body.image must be a single file' }]);
    },
  );

  specTest(
    'an upload has no RPC: proto, gRPC and the contract keep it on REST alone',
    { feature, requirement, check: 'the-contract-publishes-a-multipart-body' },
    async () => {
      const lookup = endpoint()
        .params({ id: Int })
        .returns({ id: Int })
        .handle((ctx) => ({ id: ctx.params.id }));
      const httpPlugin = http({ port: 0 });
      const plugin = api({
        autoScan: false,
        client: { service: { id: 'gallery', audience: 'api://gallery' }, credentials: {} },
      });
      plugin.register('/uploads', { POST: upload }, 'POST');
      plugin.register('/lookups/[id]', { GET: lookup }, 'GET');
      app = application()
        .use(httpPlugin)
        .use(plugin)
        .use(proto({ packageName: 'gallery.v1' }))
        .use(grpc())
        .use(openapi({ title: 'Gallery', version: '1.0.0' }));
      await app.start();
      const rpcs = Object.values(app.getPlugin(ProtoPlugin).proto()?.services ?? {}).flat();
      expect(rpcs.some((rpc) => rpc.toLowerCase().includes('lookup'))).toBe(true);
      expect(rpcs.some((rpc) => rpc.toLowerCase().includes('upload'))).toBe(false);
      const doc = app.getPlugin(OpenApiPlugin).spec() as unknown as {
        paths: Record<string, Record<string, { 'x-putnami-client': { transports: { protocol: string }[] } }>>;
      };
      expect(doc.paths['/uploads']['post']['x-putnami-client'].transports.map((t) => t.protocol)).toEqual([
        'rest-json',
      ]);
      expect(doc.paths['/lookups/{id}']['get']['x-putnami-client'].transports.map((t) => t.protocol)).toContain(
        'connect',
      );
      const base = `http://localhost:${httpPlugin.getServer()?.port}`;
      const res = await fetch(`${base}/uploads`, { method: 'POST', body: form({ title: 'Cat', image: png() }) });
      expect(res.status).toBe(200);
    },
  );
});
