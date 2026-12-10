/**
 * A page a shared cache may store, end to end on a real server: when its HTML
 * carries the CSRF token of its visitor, it is sent private, so no CDN serves
 * one visitor's token to the others; a page that renders no token keeps its
 * shared Cache-Control.
 */
import { afterAll, beforeAll, describe, expect, it } from 'bun:test';
import { unmaskCsrfToken } from '../fixtures/csrf-mask';
import { application, HttpPlugin } from '@putnami/application';
import { createTestApp, type TestApp } from '@putnami/application/testing';
import { specTest } from '@putnami/runtime/spectest';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import React from 'react';
import { CsrfInput } from '../../src/client/form/csrf-input';
import { page } from '../../src/ssr/page';
import { ReactApplication } from '../../src/ssr/react-application';
import { createMockReactConfig } from '../fixtures/route.fixtures';

const spec = (check: string) => ({
  feature: 'typescript/web-application-delivery',
  requirement: 'cache-isolation',
  check,
});

const BROWSER_ACCEPT = 'text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8';

let testApp: TestApp | undefined;
let base = '';

function ContactPage() {
  return React.createElement(
    'form',
    { method: 'post' },
    React.createElement(CsrfInput),
    React.createElement('input', { name: 'message' }),
  );
}

function ArticlePage() {
  return React.createElement('article', null, 'The same text for every visitor.');
}

/** A form that resolves after the shell: its token is rendered in a late Suspense boundary. */
const LateForm = React.lazy(
  () => new Promise<{ default: typeof ContactPage }>((done) => setTimeout(() => done({ default: ContactPage }), 30)),
);

function LateContactPage() {
  return React.createElement(
    'main',
    null,
    React.createElement('h1', null, 'Contact'),
    React.createElement(
      React.Suspense,
      { fallback: React.createElement('p', null, 'Loading') },
      React.createElement(LateForm),
    ),
  );
}

beforeAll(async () => {
  const packageRoot = resolve(import.meta.dir, '..', '..');
  process.env['PUTNAMI_WORKSPACE_ROOT'] = resolve(packageRoot, '..', '..', '..');
  process.env['PUTNAMI_PROJECT_ROOT'] = packageRoot;
  const root = new HttpPlugin({ port: 0, secure: false, csrf: true });
  const react = new ReactApplication(createMockReactConfig({}), new HttpPlugin());
  react.reactPage('/contact', { page: { default: page().cache({ maxAge: 60, sMaxAge: 600 }).render(ContactPage) } });
  react.reactPage('/cdn-contact', { page: { default: page().cache({ sMaxAge: 600 }).render(ContactPage) } });
  react.reactPage('/late-contact', { page: { default: page().cache({ maxAge: 60 }).render(LateContactPage) } });
  react.reactPage('/article', { page: { default: page().cache({ maxAge: 60, sMaxAge: 600 }).render(ArticlePage) } });
  react.reactPage('/cached-contact', {
    page: { default: page().cache({ ttl: 60_000, maxAge: 60 }).render(ContactPage) },
  });
  react.reactPage('/cached-article', {
    page: { default: page().cache({ ttl: 60_000, maxAge: 60 }).render(ArticlePage) },
  });
  root.merge(react.getHttpPlugin());
  // createTestApp builds the application, and the build writes a `./serve`
  // export into the package.json of the project root: build against an empty one.
  const emptyRoot = mkdtempSync(join(tmpdir(), 'putnami-web-shared-cache-csrf-'));
  process.env['PUTNAMI_PROJECT_ROOT'] = emptyRoot;
  try {
    testApp = await createTestApp({ app: application().use(root), generate: false });
  } finally {
    process.env['PUTNAMI_PROJECT_ROOT'] = packageRoot;
    rmSync(emptyRoot, { recursive: true, force: true });
  }
  base = testApp.baseUrl;
});

afterAll(async () => {
  await testApp?.stop();
});

interface Answer {
  cacheControl: string | null;
  cookie: string | undefined;
  token: string | undefined;
}

/** Gets a page as a browser does, with the `_csrf` cookie of a returning visitor when given. */
async function open(path: string, cookie?: string): Promise<Answer> {
  const response = await fetch(`${base}${path}`, {
    headers: { Accept: BROWSER_ACCEPT, ...(cookie ? { Cookie: `_csrf=${cookie}` } : {}) },
  });
  expect(response.status).toBe(200);
  const set = /_csrf=([^;]+)/.exec(response.headers.getSetCookie().join('\n'))?.[1];
  const token = /name="_csrf" value="([^"]+)"/.exec(await response.text())?.[1];
  return { cacheControl: response.headers.get('Cache-Control'), cookie: set ?? cookie, token };
}

describe('a page a shared cache may store', () => {
  specTest(
    'is sent private when it renders the CSRF token of its visitor',
    spec('a-page-that-renders-a-csrf-token-is-never-stored-by-a-shared-cache'),
    async () => {
      const first = await open('/contact');
      const returning = await open('/contact', first.cookie);

      expect(unmaskCsrfToken(first.token)).toBe(first.cookie as string);
      expect(first.cacheControl).toBe('private, max-age=60');
      expect(unmaskCsrfToken(returning.token)).toBe(first.cookie as string);
      expect(returning.cacheControl).toBe('private, max-age=60');
    },
  );

  it('revalidates in the browser when only a shared cache was allowed to keep it', async () => {
    const answer = await open('/cdn-contact');

    expect(answer.token).toBeDefined();
    expect(answer.cacheControl).toBe('private, no-cache');
  });

  it('is sent private when the token is rendered in a Suspense boundary that resolves after the shell', async () => {
    const answer = await open('/late-contact');

    expect(unmaskCsrfToken(answer.token)).toBe(answer.cookie as string);
    expect(answer.cacheControl).toBe('private, max-age=60');
  });

  it('keeps its shared Cache-Control when it renders no token', async () => {
    const first = await open('/article');
    const returning = await open('/article', first.cookie);

    expect(first.token).toBeUndefined();
    expect(first.cacheControl).toBe('public, max-age=60, s-maxage=600');
    expect(returning.cacheControl).toBe('public, max-age=60, s-maxage=600');
  });

  it('is sent private from the page cache, on the render and on every hit', async () => {
    const miss = await open('/cached-contact');
    const hit = await open('/cached-contact');
    const returning = await open('/cached-contact', miss.cookie);

    for (const answer of [miss, hit, returning]) {
      expect(unmaskCsrfToken(answer.token)).toBe(answer.cookie as string);
      expect(answer.cacheControl).toBe('private, max-age=60');
    }
    expect(hit.token).not.toBe(miss.token);
  });

  it('keeps its shared Cache-Control from the page cache when it renders no token', async () => {
    const miss = await open('/cached-article');
    const hit = await open('/cached-article');

    expect(miss.cacheControl).toBe('public, max-age=60');
    expect(hit.cacheControl).toBe('public, max-age=60');
  });
});
