import { afterAll, beforeAll, describe, expect, it } from 'bun:test';
import { mkdirSync, rmSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { type Application, api, application, HttpPlugin, http, OpenApiPlugin, openapi } from '@putnami/application';
import { generateTypeScriptClient, readOpenApiSource } from '@putnami/client/generator';
import { POST } from '../src/api/photos/post';

// The multipart cell, end to end: the provider declares a File upload, its
// OpenAPI document publishes the multipart body, the TypeScript client is
// generated from that document, and the generated client uploads over a real
// socket.

const CLIENT_DIR = join(import.meta.dir, '..', '.gen', 'photos-client');

const PNG = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 13, 0x49, 0x48, 0x44, 0x52]);
const PDF = new TextEncoder().encode('%PDF-1.7\n');

interface PhotoClient {
  postPhotos(input: {
    body: { caption: string; photo: Blob; scans?: Blob[] };
  }): Promise<{ key: string; caption: string; size: number; scans: number }>;
}

describe('multipart photo upload through the generated client', () => {
  let app: Application;
  let baseUrl: string;
  let client: PhotoClient;

  beforeAll(async () => {
    app = application()
      .use(http({ port: 0 }))
      .use(
        api({
          autoScan: false,
          client: { service: { id: 'storage.photos', audience: 'api://storage.photos' }, credentials: {} },
        }).register('/photos', { POST }, 'POST'),
      )
      .use(openapi({ title: 'Photos', version: '1.0.0' }));
    await app.start();
    baseUrl = `http://localhost:${app.getPlugin(HttpPlugin).getServer()?.port}`;

    const document = JSON.stringify(app.getPlugin(OpenApiPlugin).spec());
    const files = generateTypeScriptClient(readOpenApiSource(document, { mode: 'firstParty' }), {
      packageName: '@example/photos-client',
    });
    rmSync(CLIENT_DIR, { recursive: true, force: true });
    for (const file of files) {
      const path = join(CLIENT_DIR, file.path);
      mkdirSync(dirname(path), { recursive: true });
      writeFileSync(path, file.content);
    }
    const generated = await import(join(CLIENT_DIR, 'src', 'index.ts'));
    client = generated.bindPhotosClient({ url: baseUrl, clientId: 'storage-sample', allowInsecure: true });
  });

  afterAll(async () => {
    await app.stop();
    rmSync(CLIENT_DIR, { recursive: true, force: true });
  });

  it('publishes the upload as a multipart body', () => {
    const document = app.getPlugin(OpenApiPlugin).spec() as unknown as {
      paths: Record<string, { post: { requestBody: { content: Record<string, unknown> } } }>;
    };
    const media = document.paths['/photos'].post.requestBody.content['multipart/form-data'] as {
      schema: { properties: Record<string, unknown> };
      encoding: Record<string, { contentType: string }>;
    };
    expect(media.schema.properties['photo']).toEqual({ type: 'string', format: 'binary' });
    expect(media.encoding['photo']).toEqual({ contentType: 'image/png, image/jpeg' });
  });

  it('uploads a photo and its scans as parts of one form', async () => {
    const answer = await client.postPhotos({
      body: {
        caption: 'Lighthouse',
        photo: new File([PNG], 'lighthouse.png', { type: 'image/png' }),
        scans: [new Blob([PDF]), new Blob([PDF])],
      },
    });
    expect(answer).toEqual({
      key: expect.stringMatching(/^photo-[0-9a-f-]{36}\.png$/),
      caption: 'Lighthouse',
      size: PNG.length,
      scans: 2,
    });
    // A second upload under the same file name gets its own key.
    const again = await client.postPhotos({
      body: { caption: 'Again', photo: new File([PNG], 'lighthouse.png', { type: 'image/png' }) },
    });
    expect(again.key).not.toBe(answer.key);
  });

  it('answers 400 with the field path for a photo that is not an image', async () => {
    // A PDF labeled image/png: the type is read from the leading bytes.
    const fake = new File([PDF], 'fake.png', { type: 'image/png' });
    const failure = await client.postPhotos({ body: { caption: 'Fake', photo: fake } }).then(
      () => undefined,
      (error: unknown) => error,
    );
    expect(String(failure)).toContain('http.bad_request');

    const form = new FormData();
    form.append('caption', 'Fake');
    form.append('photo', fake);
    const res = await fetch(`${baseUrl}/photos`, { method: 'POST', body: form });
    expect(res.status).toBe(400);
    const body = (await res.json()) as { details: { errors: { field: string; message: string }[] } };
    expect(body.details.errors).toEqual([
      { field: 'body.photo', message: 'body.photo must be a file of type image/png, image/jpeg' },
    ]);
  });
});
