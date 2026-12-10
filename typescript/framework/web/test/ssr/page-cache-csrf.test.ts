/**
 * A page served from the page cache, end to end on a real server: each visitor
 * gets the CSRF token of its own cookie in the HTML, never the token of the
 * visitor whose request filled the cache, and the form it posts is accepted.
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
import { action as actionBuilder } from '../../src/ssr/action';
import { page } from '../../src/ssr/page';
import { ReactApplication } from '../../src/ssr/react-application';
import { createMockReactConfig } from '../fixtures/route.fixtures';

const spec = (check: string) => ({
  feature: 'typescript/web-application-delivery',
  requirement: 'cache-isolation',
  check,
});

const BROWSER_ACCEPT = 'text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8';

let renders = 0;
let testApp: TestApp | undefined;
let base = '';

function ContactPage() {
  renders++;
  return React.createElement(
    'form',
    { method: 'post' },
    React.createElement(CsrfInput),
    React.createElement('input', { name: 'message' }),
  );
}

beforeAll(async () => {
  const packageRoot = resolve(import.meta.dir, '..', '..');
  process.env['PUTNAMI_WORKSPACE_ROOT'] = resolve(packageRoot, '..', '..', '..');
  process.env['PUTNAMI_PROJECT_ROOT'] = packageRoot;
  const root = new HttpPlugin({ port: 0, secure: false, csrf: true });
  const react = new ReactApplication(createMockReactConfig({}), new HttpPlugin());
  react.reactPage('/contact', {
    page: { default: page().cache({ ttl: 60_000 }).render(ContactPage) },
    action: { action: actionBuilder(() => ({ sent: true })) },
  });
  root.merge(react.getHttpPlugin());
  // createTestApp builds the application, and the build writes a `./serve`
  // export into the package.json of the project root: build against an empty one.
  const emptyRoot = mkdtempSync(join(tmpdir(), 'putnami-web-page-cache-csrf-'));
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

/** A visitor with its own cookie jar: it keeps the `_csrf` cookie the server sets. */
class Visitor {
  cookie: string | undefined;

  /** Gets the cached page; answers the token its HTML carries. */
  async open(): Promise<string> {
    const response = await fetch(`${base}/contact`, {
      headers: { Accept: BROWSER_ACCEPT, ...(this.cookie ? { Cookie: `_csrf=${this.cookie}` } : {}) },
    });
    expect(response.status).toBe(200);
    const set = /_csrf=([^;]+)/.exec(response.headers.getSetCookie().join('\n'))?.[1];
    if (set) this.cookie = set;
    const token = /name="_csrf" value="([^"]+)"/.exec(await response.text())?.[1];
    expect(token).toBeDefined();
    return token as string;
  }

  /** Posts the form without JavaScript, with the token the page gave it. */
  post(token: string): Promise<Response> {
    return fetch(`${base}/contact`, {
      method: 'POST',
      redirect: 'manual',
      headers: {
        Accept: 'application/json',
        'Content-Type': 'application/x-www-form-urlencoded',
        Cookie: `_csrf=${this.cookie}`,
      },
      body: new URLSearchParams({ _csrf: token, message: 'hello' }),
    });
  }
}

describe('a page served from the page cache', () => {
  specTest(
    'gives each anonymous visitor the CSRF token of its own cookie',
    spec('a-cached-page-carries-the-csrf-token-of-its-visitor'),
    async () => {
      renders = 0;
      const first = new Visitor();
      const second = new Visitor();

      const firstToken = await first.open();
      const secondToken = await second.open();

      expect(renders).toBe(1);
      expect(first.cookie).toBeDefined();
      expect(second.cookie).toBeDefined();
      expect(second.cookie).not.toBe(first.cookie);
      expect(unmaskCsrfToken(firstToken)).toBe(first.cookie as string);
      expect(unmaskCsrfToken(secondToken)).toBe(second.cookie as string);
      expect(secondToken).not.toBe(firstToken);
    },
  );

  it('accepts the form each visitor posts with the token its page carries', async () => {
    const first = new Visitor();
    const second = new Visitor();
    const firstToken = await first.open();
    const secondToken = await second.open();

    const firstPost = await first.post(firstToken);
    const secondPost = await second.post(secondToken);

    expect(firstPost.status).toBe(200);
    expect(secondPost.status).toBe(200);
  });

  it('gives a returning visitor the token of the cookie it holds', async () => {
    const visitor = new Visitor();
    await new Visitor().open();
    await visitor.open();
    const cookie = visitor.cookie;

    const token = await visitor.open();

    expect(visitor.cookie).toBe(cookie as string);
    expect(unmaskCsrfToken(token)).toBe(cookie as string);
  });

  specTest(
    'renders a different mask on each hit, each accepted on a POST',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'csrf-and-csp',
      check: 'each-response-renders-a-fresh-csrf-mask',
    },
    async () => {
      renders = 0;
      const visitor = new Visitor();
      const first = await visitor.open();
      const second = await visitor.open();

      expect(renders).toBeLessThanOrEqual(1);
      expect(second).not.toBe(first);
      expect(first).not.toContain(visitor.cookie as string);
      expect((await visitor.post(first)).status).toBe(200);
      expect((await visitor.post(second)).status).toBe(200);
      expect((await visitor.post(visitor.cookie as string)).status).toBe(200);
    },
  );
});
