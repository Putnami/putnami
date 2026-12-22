import { afterAll, beforeAll, describe, expect } from 'bun:test';
import { application, HttpPlugin } from '@putnami/application';
import { specTest } from '@putnami/runtime/spectest';
import { resolve } from 'node:path';
import React from 'react';
import { useLoaderData } from '../../src/client/hooks';
import { loader as loaderBuilder } from '../../src/ssr/loader';
import { ReactApplication } from '../../src/ssr/react-application';
import { createMockReactConfig } from '../fixtures/route.fixtures';

function Websites() {
  const { team } = useLoaderData<{ team: string }>();
  return React.createElement('h1', null, `websites of ${team}`);
}

describe('a rewrite to a page', () => {
  const packageRoot = resolve(import.meta.dir, '..', '..');
  let server: { stop: () => Promise<void> };
  let origin = '';

  beforeAll(async () => {
    process.env['PUTNAMI_WORKSPACE_ROOT'] = resolve(packageRoot, '..', '..', '..');
    process.env['PUTNAMI_PROJECT_ROOT'] = packageRoot;
    const root = new HttpPlugin({ port: 0, secure: false });
    // Every team-scoped path renders the page of the same path without its team.
    root.rewrite((_req, path) => /^\/teams\/[^/]+(\/websites)$/.exec(path)?.[1]);
    // A rewrite that answers one path for a whole prefix, and one that answers every path, changed or not.
    root.rewrite((_req, path) => (path.startsWith('/orgs/') ? '/websites' : undefined));
    root.rewrite((_req, path) => path.replace(/^\/units\/[^/]+(\/websites)$/, '$1'));
    const app = new ReactApplication(createMockReactConfig({ isDevelopment: true }), new HttpPlugin());
    app.reactPage('/', { page: { default: () => React.createElement('p', null, 'home') } }).reactPage('/websites', {
      page: { default: Websites },
      // The loader reads the client's URL: the team is in it.
      loader: {
        loader: loaderBuilder(({ req }) => ({ team: new URL(req.url).pathname.split('/')[2] ?? 'none' })),
      },
    });
    root.merge(app.getHttpPlugin());
    const composed = application().use(root);
    await composed.start();
    server = composed;
    origin = `http://localhost:${root.getServer()?.port}`;
  });

  afterAll(async () => {
    await server.stop();
  });

  specTest(
    'renders the page it names under the client URL, which the hydration data maps to that page',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'rewrites-reach-pages',
      check: 'a-rewrite-to-a-page-renders-that-page-under-the-client-url',
    },
    async () => {
      const rewritten = await fetch(`${origin}/teams/7/websites`, { headers: { accept: 'text/html' } });
      expect(rewritten.status).toBe(200);
      const html = await rewritten.text();
      expect(html).toContain('websites of 7');
      expect(html).toContain('"routedPath":"/websites"');
      expect(html).toContain('"rewrites":true');

      // Its data, as the client router requests it after hydration: under the client URL, rewritten.
      const data = await fetch(`${origin}/teams/7/websites.data`, {
        headers: { accept: 'application/json', 'x-putnami-loader': '1' },
      });
      expect(data.status).toBe(200);
      const answers = (await data.json()) as Record<string, { body?: string }>;
      expect(JSON.parse(answers['root-websites-page']?.body ?? 'null')).toEqual({ team: '7' });
      for (const [path, team] of [
        ['/orgs/3/websites', '3'],
        ['/units/5/websites', '5'],
      ]) {
        expect(await (await fetch(`${origin}${path}`, { headers: { accept: 'text/html' } })).text()).toContain(
          `websites of ${team}`,
        );
        const answered = await fetch(`${origin}${path}.data`, {
          headers: { accept: 'application/json', 'x-putnami-loader': '1' },
        });
        const body = (await answered.json()) as Record<string, { body?: string }>;
        expect({ path, data: JSON.parse(body['root-websites-page']?.body ?? 'null') }).toEqual({
          path,
          data: { team },
        });
      }

      // The page itself, at its own path: no routed path to name.
      const own = await (await fetch(`${origin}/websites`, { headers: { accept: 'text/html' } })).text();
      expect(own).toContain('websites of none');
      expect(own).not.toContain('routedPath');
      expect(own).toContain('"rewrites":true');

      // A path no rewrite routes stays a 404.
      expect((await fetch(`${origin}/teams/7/settings`, { headers: { accept: 'text/html' } })).status).toBe(404);
    },
  );
});

describe('a locale domain beside a not-found catch-all', () => {
  const packageRoot = resolve(import.meta.dir, '..', '..');
  let server: { stop: () => Promise<void> };
  let origin = '';

  beforeAll(async () => {
    process.env['PUTNAMI_WORKSPACE_ROOT'] = resolve(packageRoot, '..', '..', '..');
    process.env['PUTNAMI_PROJECT_ROOT'] = packageRoot;
    const root = new HttpPlugin({ port: 0, secure: false });
    const app = new ReactApplication(createMockReactConfig({ isDevelopment: true }), new HttpPlugin());
    app
      .i18n({
        settings: {
          locales: ['en', 'fr'],
          defaultLocale: 'en',
          siteUrl: 'https://example.com',
          domains: { fr: 'https://example.fr' },
        },
      })
      .reactPage('/', {
        page: { default: () => React.createElement('p', null, 'home') },
        // The routed path names the data route that answered.
        loader: { loader: loaderBuilder((ctx) => ({ routed: new URL(ctx.url).pathname })) },
      })
      .reactNotFound('/', { notFound: { default: () => React.createElement('p', null, 'missing') } });
    root.merge(app.getHttpPlugin());
    const composed = application().use(root);
    await composed.start();
    server = composed;
    origin = `http://localhost:${root.getServer()?.port}`;
  });

  afterAll(async () => {
    await server.stop();
  });

  specTest(
    "routes the domain's root data to its locale's root data route, not to the catch-all",
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'rewrites-reach-pages',
      check: 'a-rewrite-to-a-page-renders-that-page-under-the-client-url',
    },
    async () => {
      const data = await fetch(`${origin}/_root.data`, {
        headers: { accept: 'application/json', 'x-putnami-loader': '1', host: 'example.fr' },
      });
      expect(data.status).toBe(200);
      const answers = (await data.json()) as Record<string, { body?: string }>;
      const bodies = Object.values(answers).map((answer) => JSON.parse(answer.body ?? 'null'));
      expect(bodies).toContainEqual({ routed: '/fr/_root.data' });
    },
  );
});

describe('a prefix rewrite to an ordinary page beside pattern routes', () => {
  const packageRoot = resolve(import.meta.dir, '..', '..');
  let server: { stop: () => Promise<void> };
  let origin = '';

  beforeAll(async () => {
    process.env['PUTNAMI_WORKSPACE_ROOT'] = resolve(packageRoot, '..', '..', '..');
    process.env['PUTNAMI_PROJECT_ROOT'] = packageRoot;
    const root = new HttpPlugin({ port: 0, secure: false });
    root.rewrite((req, path) => (new URL(req.url).hostname === 'fr.example.com' ? `/fr${path}` : undefined));
    const routed = loaderBuilder((ctx) => ({ routed: new URL(ctx.url).pathname }));
    const app = new ReactApplication(createMockReactConfig({ isDevelopment: true }), new HttpPlugin());
    app
      .reactPage('/fr', { page: { default: () => React.createElement('p', null, 'fr') }, loader: { loader: routed } })
      .reactPage('/fr/[slug]', {
        page: { default: () => React.createElement('p', null, 'slug') },
        loader: { loader: routed },
      })
      .reactNotFound('/', { notFound: { default: () => React.createElement('p', null, 'missing') } });
    root.merge(app.getHttpPlugin());
    const composed = application().use(root);
    await composed.start();
    server = composed;
    origin = `http://localhost:${root.getServer()?.port}`;
  });

  afterAll(async () => {
    await server.stop();
  });

  specTest(
    "routes the root data to the page's own data route, which a route names literally",
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'rewrites-reach-pages',
      check: 'a-rewrite-to-a-page-renders-that-page-under-the-client-url',
    },
    async () => {
      const data = await fetch(`${origin}/_root.data`, {
        headers: { accept: 'application/json', 'x-putnami-loader': '1', host: 'fr.example.com' },
      });
      expect(data.status).toBe(200);
      const answers = (await data.json()) as Record<string, { body?: string }>;
      expect(Object.values(answers).map((answer) => JSON.parse(answer.body ?? 'null'))).toEqual([
        { routed: '/fr.data' },
      ]);
    },
  );
});
