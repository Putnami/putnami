/**
 * A stored object's `url()`, end to end on a real server: an application with
 * pages and a root not-found page answers it with the object the storage
 * server serves, not with its 404 page.
 */
import { afterAll, beforeAll, describe, expect } from 'bun:test';
import { application, HttpPlugin } from '@putnami/application';
import { createTestApp, type TestApp } from '@putnami/application/testing';
import { specTest } from '@putnami/runtime/spectest';
import { Bucket, FileBackend, storageServer } from '@putnami/storage';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { notFound } from '../../src/ssr/not-found';
import { page } from '../../src/ssr/page';
import { ReactApplication } from '../../src/ssr/react-application';
import { createMockReactConfig } from '../fixtures/route.fixtures';

const BROWSER_IMAGE_ACCEPT = 'image/avif,image/webp,image/apng,image/svg+xml,image/*,*/*;q=0.8';
const BROWSER_PAGE_ACCEPT = 'text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8';
const SPECIFIC_ACCEPT = 'text/plain';

const dataDir = mkdtempSync(join(tmpdir(), 'putnami-web-storage-url-'));
const backend = new FileBackend(dataDir, 'storage-url-secret');
let testApp: TestApp | undefined;
let base = '';

beforeAll(async () => {
  const packageRoot = resolve(import.meta.dir, '..', '..');
  process.env['PUTNAMI_WORKSPACE_ROOT'] = resolve(packageRoot, '..', '..', '..');
  process.env['PUTNAMI_PROJECT_ROOT'] = packageRoot;
  Bucket('web-storage-url-avatars', { public: true });
  await backend.put('web-storage-url-avatars', 'user 1/photo.txt', Buffer.from('pixels'), {
    contentType: 'text/plain',
  });
  await backend.put('web-storage-url-avatars', 'logo.txt', Buffer.from('logo'), { contentType: 'text/plain' });

  const root = new HttpPlugin({ port: 0, secure: false });
  const react = new ReactApplication(createMockReactConfig({}), new HttpPlugin());
  react.reactPage('/', { page: { default: page().render(() => 'home') } });
  // A page of params only, as deep as `/_storage/<bucket>/<key>` with a one-segment key.
  react.reactPage('/[org]/[project]/[doc]', { page: { default: page().render(() => 'a document') } });
  react.reactNotFound('/', { notFound: { default: notFound().render(() => 'no such page') } });
  root.merge(react.getHttpPlugin());
  // createTestApp builds the application, and the build writes a `./serve`
  // export into the package.json of the project root: build against an empty one.
  const emptyRoot = mkdtempSync(join(tmpdir(), 'putnami-web-storage-url-root-'));
  process.env['PUTNAMI_PROJECT_ROOT'] = emptyRoot;
  try {
    testApp = await createTestApp({
      app: application()
        .use(root)
        .use(storageServer({ dataDir, tokenSecret: 'storage-url-secret' })),
      generate: false,
    });
  } finally {
    process.env['PUTNAMI_PROJECT_ROOT'] = packageRoot;
    rmSync(emptyRoot, { recursive: true, force: true });
  }
  base = testApp.baseUrl;
});

afterAll(async () => {
  await testApp?.stop();
  rmSync(dataDir, { recursive: true, force: true });
});

describe("a file backend object's url() in an application with pages", () => {
  specTest(
    'answers the stored object, not the root not-found page',
    {
      feature: 'typescript/object-storage',
      requirement: 'served-url',
      check: 'an-application-with-pages-serves-the-file-backend-url',
    },
    async () => {
      const url = backend.url('web-storage-url-avatars', 'user 1/photo.txt');
      for (const accept of [BROWSER_IMAGE_ACCEPT, BROWSER_PAGE_ACCEPT, SPECIFIC_ACCEPT, undefined]) {
        const response = await fetch(`${base}${url}`, accept ? { headers: { accept } } : {});
        expect(response.status).toBe(200);
        expect(response.headers.get('content-type')).toBe('text/plain');
        expect(await response.text()).toBe('pixels');
      }
      // A page of params only matches the object's path too: the storage
      // route's literal prefix ranks it first, whatever the request accepts.
      for (const accept of [SPECIFIC_ACCEPT, '*/*', BROWSER_IMAGE_ACCEPT, BROWSER_PAGE_ACCEPT]) {
        const logo = await fetch(`${base}${backend.url('web-storage-url-avatars', 'logo.txt')}`, {
          headers: { accept },
        });
        expect(logo.status).toBe(200);
        expect(await logo.text()).toBe('logo');
      }
      // A path no page and no object answers still gets the not-found page.
      const missing = await fetch(`${base}/nowhere`, { headers: { accept: BROWSER_PAGE_ACCEPT } });
      expect(missing.status).toBe(404);
      expect(await missing.text()).toContain('no such page');
    },
  );
});
