/**
 * Two pages can match one URL: a catch-all and a page of params, a page and a
 * not-found catch-all at the same path. The page the route tree renders is the
 * one whose own middleware and status answer, whatever the HTTP router ranks
 * first and whatever the order the pages registered in.
 */
import { afterAll, describe, expect } from 'bun:test';
import { application, HttpPlugin } from '@putnami/application';
import { createTestApp, type TestApp } from '@putnami/application/testing';
import { specTest } from '@putnami/runtime/spectest';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { notFound } from '../../src/ssr/not-found';
import { page } from '../../src/ssr/page';
import { ReactApplication } from '../../src/ssr/react-application';
import { createMockReactConfig } from '../fixtures/route.fixtures';

const SPEC = { feature: 'typescript/web-application-delivery', requirement: 'ssr-response' } as const;
const HTML = { headers: { accept: 'text/html,application/xhtml+xml,*/*;q=0.8' } };

const apps: TestApp[] = [];

afterAll(async () => {
  for (const app of apps) await app.stop();
});

/** Serves the pages `register` adds, and answers its base URL. */
async function serve(register: (react: ReactApplication) => void): Promise<string> {
  const packageRoot = resolve(import.meta.dir, '..', '..');
  process.env['PUTNAMI_WORKSPACE_ROOT'] = resolve(packageRoot, '..', '..', '..');
  const root = new HttpPlugin({ port: 0, secure: false });
  const react = new ReactApplication(createMockReactConfig({}), new HttpPlugin());
  register(react);
  root.merge(react.getHttpPlugin());
  // The test build writes a `./serve` export into the project root's package.json: build against an empty one.
  const emptyRoot = mkdtempSync(join(tmpdir(), 'putnami-web-rendered-page-'));
  const previousRoot = process.env['PUTNAMI_PROJECT_ROOT'];
  process.env['PUTNAMI_PROJECT_ROOT'] = emptyRoot;
  try {
    const app = await createTestApp({ app: application().use(root), generate: false });
    apps.push(app);
    return app.baseUrl;
  } finally {
    if (previousRoot === undefined) delete process.env['PUTNAMI_PROJECT_ROOT'];
    else process.env['PUTNAMI_PROJECT_ROOT'] = previousRoot;
    rmSync(emptyRoot, { recursive: true, force: true });
  }
}

describe('the page that renders a URL answers it', () => {
  specTest(
    'runs the own middleware of the page the route tree renders, not of a page the HTTP router ranks first',
    { ...SPEC, check: 'a-page-answers-under-the-middleware-of-the-page-that-renders' },
    async () => {
      for (const docsFirst of [true, false]) {
        const base = await serve((react) => {
          react.reactPage('/', { page: { default: page().render(() => 'home') } });
          const docs = () => react.reactPage('/docs/*', { page: { default: page().render(() => 'docs page') } });
          const secret = () =>
            react.reactPage('/[org]/[project]/[doc]', {
              page: {
                default: page()
                  .secure()
                  .render(() => 'secret document'),
              },
            });
          if (docsFirst) {
            docs();
            secret();
          } else {
            secret();
            docs();
          }
        });
        // The route tree renders the page of params here: its `.secure()` refuses.
        const refused = await fetch(`${base}/docs/x/y`, HTML);
        expect(refused.status).toBe(401);
        expect(await refused.text()).not.toContain('secret document');
        // Only the catch-all matches a path of two segments.
        const docs = await fetch(`${base}/docs/x`, HTML);
        expect(docs.status).toBe(200);
        expect(await docs.text()).toContain('docs page');
      }
    },
  );

  specTest(
    'answers a root catch-all page with its status and body, whether the root not-found page registers first or last',
    { ...SPEC, check: 'a-page-and-a-not-found-catch-all-at-one-route-answer-with-the-page' },
    async () => {
      for (const notFoundFirst of [true, false]) {
        const base = await serve((react) => {
          const catchAll = () => react.reactPage('/*', { page: { default: page().render(() => 'catch-all page') } });
          const missing = () =>
            react.reactNotFound('/', { notFound: { default: notFound().render(() => 'no such page') } });
          if (notFoundFirst) {
            missing();
            catchAll();
          } else {
            catchAll();
            missing();
          }
        });
        const response = await fetch(`${base}/any/path`, HTML);
        expect(response.status).toBe(200);
        const body = await response.text();
        expect(body).toContain('catch-all page');
        expect(body).not.toContain('no such page');
      }
    },
  );

  specTest(
    'runs the own middleware of the rendered page of a group whose layout registers after it',
    { ...SPEC, check: 'a-page-answers-under-the-middleware-of-the-page-that-renders' },
    async () => {
      const base = await serve((react) => {
        react.reactLayout('/', { layout: { default: () => null } as never });
        react.reactPage('/docs/*', { page: { default: page().render(() => 'docs page') } });
        react.reactPage('/(g)/[org]/[project]/[doc]', {
          page: {
            default: page()
              .secure()
              .render(() => 'secret document'),
          },
        });
        // The group's layout renames the page's node in the route tree.
        react.reactLayout('/(g)', { layout: { default: () => null } as never });
      });
      const refused = await fetch(`${base}/docs/x/y`, HTML);
      expect(refused.status).toBe(401);
      expect(await refused.text()).not.toContain('secret document');
    },
  );

  specTest(
    'hands a URL only the route table matches to the rendered page to that page, under its own middleware',
    { ...SPEC, check: 'a-page-answers-under-the-middleware-of-the-page-that-renders' },
    async () => {
      const base = await serve((react) => {
        react.reactPage('/about', {
          page: {
            default: page()
              .secure()
              .render(() => 'about page'),
          },
        });
        react.reactPage('/[slug]', { page: { default: page().render(() => 'slug page') } });
        react.reactPage('/docs/*', {
          page: {
            default: page()
              .secure()
              .render(() => 'docs page'),
          },
        });
        react.reactPage('/café', {
          page: {
            default: page()
              .secure()
              .render(() => 'cafe page'),
          },
        });
        react.reactNotFound('/', { notFound: { default: notFound().render(() => 'no such page') } });
      });
      // The route table matches `/ABOUT` to `/about` whatever its case, `/docs` to `/docs/*` with
      // no rest, and `/caf%C3%A9` to `/café` once decoded; the HTTP router matches none of them
      // to those pages, and the page it chose hands the request to the page that renders.
      for (const [path, content] of [
        ['/ABOUT', 'about page'],
        ['/caf%C3%A9', 'cafe page'],
        ['/docs', 'docs page'],
      ] as const) {
        const response = await fetch(`${base}${path}`, HTML);
        expect({ path, status: response.status }).toEqual({ path, status: 401 });
        expect(await response.text()).not.toContain(content);
      }
    },
  );

  specTest(
    'answers a URL only the route table matches with the status of the page that renders it',
    { ...SPEC, check: 'a-page-answers-under-the-middleware-of-the-page-that-renders' },
    async () => {
      const base = await serve((react) => {
        react.reactPage('/about', { page: { default: page().render(() => 'about page') } });
        react.reactPage('/docs/*', { page: { default: page().render(() => 'docs page') } });
        react.reactNotFound('/', { notFound: { default: notFound().render(() => 'no such page') } });
      });
      for (const [path, content] of [
        ['/ABOUT', 'about page'],
        ['/docs', 'docs page'],
      ] as const) {
        const response = await fetch(`${base}${path}`, HTML);
        expect({ path, status: response.status }).toEqual({ path, status: 200 });
        const body = await response.text();
        expect(body).toContain(content);
        expect(body).not.toContain('no such page');
      }
    },
  );

  specTest(
    'redirects a URL a locale renders with a page it excludes, under any spelling, and leaks none of it',
    { ...SPEC, check: 'a-page-answers-under-the-middleware-of-the-page-that-renders' },
    async () => {
      const settings = { locales: ['en', 'fr'], defaultLocale: 'en', siteUrl: 'https://example.com' };
      const admin = await serve((react) => {
        react.i18n({ settings: { ...settings, exclude: ['/admin'] } });
        react.reactPage('/admin', {
          page: {
            default: page()
              .secure()
              .render(() => 'admin page'),
          },
        });
        react.reactPage('/[slug]', { page: { default: page().render(() => 'slug page') } });
      });
      const docs = await serve((react) => {
        react.i18n({ settings: { ...settings, exclude: ['/docs/**'] } });
        react.reactPage('/docs/*', {
          page: {
            default: page()
              .secure()
              .render(() => 'docs page'),
          },
        });
        react.reactNotFound('/', { notFound: { default: notFound().render(() => 'no such page') } });
      });
      for (const [base, path, content] of [
        [admin, '/fr/ADMIN', 'admin page'],
        [admin, '/fr/%61dmin', 'admin page'],
        [docs, '/fr/docs', 'docs page'],
      ] as const) {
        const response = await fetch(`${base}${path}`, { ...HTML, redirect: 'manual' });
        expect({ path, status: response.status }).toEqual({ path, status: 308 });
        expect(await response.text()).not.toContain(content);
      }
    },
  );

  specTest(
    'hands a URL only the route table matches to the rendered page under a locale prefix',
    { ...SPEC, check: 'a-page-answers-under-the-middleware-of-the-page-that-renders' },
    async () => {
      const base = await serve((react) => {
        react.i18n({ settings: { locales: ['en', 'fr'], defaultLocale: 'en', siteUrl: 'https://example.com' } });
        react.reactPage('/about', {
          page: {
            default: page()
              .secure()
              .render(() => 'about page'),
          },
        });
        react.reactPage('/[slug]', { page: { default: page().render(() => 'slug page') } });
      });
      const response = await fetch(`${base}/fr/ABOUT`, HTML);
      expect(response.status).toBe(401);
      expect(await response.text()).not.toContain('about page');
    },
  );
});
