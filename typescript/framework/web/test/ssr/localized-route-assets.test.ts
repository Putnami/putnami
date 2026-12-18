/**
 * A page loads the stylesheets and chunks of the routes it matches. A route a locale copies,
 * by the id `<id>@<locale>`, loads its source route's; a route whose own id holds an `@` that
 * names no locale loads its own only.
 */
import { afterAll, beforeAll, describe, expect } from 'bun:test';
import { application, HttpPlugin } from '@putnami/application';
import { specTest } from '@putnami/runtime/spectest';
import { resolve } from 'node:path';
import React from 'react';
import { ReactApplication } from '../../src/ssr/react-application';
import { createMockReactConfig } from '../fixtures/route.fixtures';

describe('the assets of a localized application', () => {
  const packageRoot = resolve(import.meta.dir, '..', '..');
  let server: { stop: () => Promise<void> };
  let origin = '';

  beforeAll(async () => {
    process.env['PUTNAMI_WORKSPACE_ROOT'] = resolve(packageRoot, '..', '..', '..');
    process.env['PUTNAMI_PROJECT_ROOT'] = packageRoot;
    const root = new HttpPlugin({ port: 0, secure: false });
    const app = new ReactApplication(createMockReactConfig({}), new HttpPlugin());
    // The assets register before the locales: the page reads the locales when it renders.
    app
      .reactScript('/react/hydrate.main.js', 'hydrate.main.js')
      .reactStylesheets({ 'root-about-page': ['/react/about.css'], 'root-foo-page': ['/react/foo.css'] })
      .reactRouteScripts({ 'root-about-page': ['/react/chunk.about.js'], 'root-foo-page': ['/react/chunk.foo.js'] })
      .i18n({
        settings: {
          locales: ['en', 'fr'],
          defaultLocale: 'en',
          siteUrl: 'https://example.com',
          paths: { fr: { '/about': '/a-propos' } },
        },
      })
      .reactPage('/about', { page: { default: () => React.createElement('p', null, 'about') } })
      .reactPage('/foo', { page: { default: () => React.createElement('p', null, 'foo') } })
      .reactPage('/foo-page@x', { page: { default: () => React.createElement('p', null, 'foo at x') } });
    root.merge(app.getHttpPlugin());
    const composed = application().use(root);
    await composed.start();
    server = composed;
    origin = `http://localhost:${root.getServer()?.port}`;
  });

  afterAll(async () => {
    await server.stop();
  });

  const head = async (path: string) => {
    const response = await fetch(`${origin}${path}`, { headers: { accept: 'text/html' } });
    expect({ path, status: response.status }).toEqual({ path, status: 200 });
    const html = await response.text();
    return html.slice(0, html.indexOf('</head>'));
  };

  specTest(
    'links the stylesheets and preloads the chunks of a localized route from its source route',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'route-chunks-preloaded',
      check: 'a-server-rendered-page-preloads-the-chunks-of-its-matched-routes',
    },
    async () => {
      for (const path of ['/about', '/fr/a-propos']) {
        const html = await head(path);
        expect(html).toContain('href="/react/about.css"');
        expect(html).toContain('href="/react/chunk.about.js"');
      }
    },
  );

  specTest(
    'loads none of the assets of another route for an id whose @ names no locale',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'stylesheets-compile-at-build-time',
      check: 'a-route-links-the-stylesheets-its-modules-import',
    },
    async () => {
      const html = await head('/foo-page@x');
      expect(html).not.toContain('/react/foo.css');
      expect(html).not.toContain('/react/chunk.foo.js');
    },
  );
});
