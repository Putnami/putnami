/**
 * A page that loads client JavaScript preloads the React file its entry
 * imports, so the browser fetches both at once instead of finding React only
 * once the entry is parsed. A page with no client JavaScript preloads nothing.
 */
import { describe, expect, it } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import React from 'react';
import { SsrDocumentHelper } from '../../src/client/document/document-ssr.helper';
import { island } from '../../src/client/island/island';
import type { StaticContext } from '../../src/shared/router/static-handler';
import type { RouteObject } from '../../src/shared/router.types';
import { wrapInHtmlDocument } from '../../src/ssr/page.renderer';
import { renderStaticDocument } from '../../src/ssr/static-render';

const SPEC = {
  feature: 'typescript/web-application-delivery',
  requirement: 'react-file-cached-across-deploys',
  check: 'a-page-that-loads-client-javascript-preloads-the-react-file',
} as const;

const REACT_FILE = '/react-vendor/react.0123456789ab.js';

const routerContext = (): StaticContext => ({
  basename: '/',
  location: { pathname: '/', search: '', hash: '', state: null, key: 'default' },
  matches: [],
  loaderData: {},
  actionData: null,
  errors: null,
  statusCode: 200,
  loaderHeaders: {},
  actionHeaders: {},
});

/** A rendered page: the document around a React body. */
async function renderPage(reactVendorScript?: string, nonce?: string): Promise<string> {
  const chunks = ['<main>Body</main>'];
  const readable = await wrapInHtmlDocument(
    {
      allReady: Promise.resolve(),
      getReader: () => ({
        read: async () =>
          chunks.length > 0
            ? { done: false, value: new TextEncoder().encode(chunks.shift()) }
            : { done: true, value: undefined },
      }),
    } as never,
    new SsrDocumentHelper(),
    { release: () => {}, context: routerContext(), hydrateScript: 'hydrate.js', reactVendorScript, nonce },
  );
  return new Response(readable).text();
}

const head = (html: string) => html.slice(0, html.indexOf('</head>'));

const Counter = island().render(function Counter() {
  return React.createElement('button', { type: 'button' }, 'Count');
});

const staticRoutes = (withIsland: boolean): RouteObject[] => [
  {
    path: '/',
    element: React.createElement('main', null, 'Static', withIsland ? React.createElement(Counter) : null),
  },
];

describe('the React file preload', () => {
  specTest('a rendered page preloads the React file in its head, with its nonce', SPEC, async () => {
    const html = await renderPage(REACT_FILE, 'nonce-1');
    expect(head(html)).toContain(`<link rel="modulepreload" nonce="nonce-1" href="${REACT_FILE}">`);
    expect(html).toContain('src="/hydrate.js"');
  });

  it('preloads nothing on a rendered page whose bundle holds React', async () => {
    expect(await renderPage()).not.toContain('modulepreload');
  });

  specTest('a static page with islands preloads the React file the islands entry imports', SPEC, async () => {
    const result = await renderStaticDocument({
      routes: staticRoutes(true),
      route: '/',
      pathname: '/',
      islandsScript: '/react-islands/islands.js',
      reactVendorScript: REACT_FILE,
    });
    expect(head(result.html)).toContain(`<link rel="modulepreload" href="${REACT_FILE}">`);
    expect(result.html).toContain('<script type="module" src="/react-islands/islands.js"></script>');
  });

  it('preloads nothing on a static page without islands, which ships no JavaScript', async () => {
    const result = await renderStaticDocument({
      routes: staticRoutes(false),
      route: '/',
      pathname: '/',
      islandsScript: '/react-islands/islands.js',
      reactVendorScript: REACT_FILE,
    });
    expect(result.html).not.toContain('modulepreload');
    expect(result.html).not.toContain('<script');
  });
});
