import { describe, expect, mock } from 'bun:test';
import type { HttpPlugin } from '@putnami/application';
import { HttpException, NotFoundException, shouldExposeErrorStack } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import React from 'react';
import { Outlet } from '../../src/client/bindings/provider';
// putnami:allow-import white-box: reads the source module, not the package entry
import { runInContext } from '../../../runtime/src/context/context.utils';
import { error } from '../../src/ssr/error';
import { layout } from '../../src/ssr/layout';
import { loader } from '../../src/ssr/loader';
import { notFound } from '../../src/ssr/not-found';
import { ReactApplication } from '../../src/ssr/react-application';

// A loader error renders at the route whose loader threw, inside the layouts
// above it, with the nearest not-found or error page: the place the generated
// client routes give it, whatever order the files register in.

const placement = {
  feature: 'typescript/web-application-delivery',
  requirement: 'loader-errors-render-inside-layouts',
} as const;

/** A layout module that wraps its outlet in an element naming it. */
function shell(name: string) {
  return {
    default: layout().render(() => React.createElement('div', { 'data-layout': name }, React.createElement(Outlet))),
  };
}

/** A loader module whose loader throws `failure`, or answers when there is none. */
function throwing(failure: unknown) {
  return {
    loader: loader(() => {
      if (failure !== undefined) throw failure;
      return {};
    }),
  };
}

/** A page module showing `text`. */
function showing(text: string) {
  return { default: () => React.createElement('p', null, text) };
}

/** What each loader of the fixture site throws; nothing when absent. */
interface Failures {
  root?: unknown;
  docsLayout?: unknown;
  docsPage?: unknown;
  guidePage?: unknown;
}

/**
 * The fixture site: a root layout that declares the not-found and error pages,
 * a `/docs` layout that declares neither, a `/guides` layout that declares its
 * own not-found page, and one page under each. Its layouts register first, as
 * generation registers them; then the pages and the error and not-found pages,
 * in the order generation uses (pages, error pages, not-found pages), or with
 * `boundariesFirst` the other way round.
 */
function site(failures: Failures, boundariesFirst = false) {
  const http = { get: mock(), post: mock() };
  const app = new ReactApplication(undefined, http as unknown as HttpPlugin);
  app.reactLayout('/', { layout: shell('root'), loader: failures.root ? throwing(failures.root) : undefined });
  app.reactLayout('/docs', { layout: shell('docs'), loader: throwing(failures.docsLayout) });
  app.reactLayout('/guides', { layout: shell('guides') });
  const pages = () => {
    app.reactPage('/docs/[...page]', { page: showing('Doc page'), loader: throwing(failures.docsPage) });
    app.reactPage('/guides/[slug]', { page: showing('Guide page'), loader: throwing(failures.guidePage) });
  };
  const errorPages = () => {
    app.reactError('/', { error: { default: error().render(() => React.createElement('p', null, 'Error page')) } });
  };
  const notFoundPages = () => {
    app.reactNotFound('/', {
      notFound: { default: notFound().render(() => React.createElement('p', null, 'Not found')) },
    });
    app.reactNotFound('/guides', {
      notFound: { default: notFound().render(() => React.createElement('p', null, 'Guide not found')) },
    });
  };
  for (const register of boundariesFirst ? [notFoundPages, errorPages, pages] : [pages, errorPages, notFoundPages]) {
    register();
  }
  return { app, http };
}

/**
 * A site with a root and a `/docs` layout and a docs page whose loader throws
 * `failure`, and no not-found page; with `docsErrorPage`, `/docs` declares an
 * error page, else no layout declares one.
 */
function bareSite(failure: unknown, docsErrorPage = false) {
  const http = { get: mock(), post: mock() };
  const app = new ReactApplication(undefined, http as unknown as HttpPlugin);
  app.reactLayout('/', { layout: shell('root') });
  app.reactLayout('/docs', { layout: shell('docs') });
  app.reactPage('/docs/[...page]', { page: showing('Doc page'), loader: throwing(failure) });
  if (docsErrorPage) {
    app.reactError('/docs', {
      error: { default: error().render(() => React.createElement('p', null, 'Docs error page')) },
    });
  }
  return { app, http };
}

/** The status, the `#root` markup and the route ids of the errors a page carries in its hydration data. */
interface RenderedPage {
  status: number;
  root: string;
  errorRouteIds: string[];
}

/** Render `url` through the page route registered at `httpRoute`, as a request does. */
async function render(http: { get: ReturnType<typeof mock> }, httpRoute: string, url: string): Promise<RenderedPage> {
  const call = http.get.mock.calls.find((c: unknown[]) => c[0] === httpRoute);
  if (!call) throw new Error(`no page route registered at ${httpRoute}`);
  const ctx = {
    req: new Request(`http://localhost${url}`),
    method: 'GET',
    headers: new Headers(),
    params: {},
    queryParams: () => ({}),
    body: async () => undefined,
    path: () => url,
    statusCode: 0,
  };
  const response = await runInContext(ctx as never, async () => call[1](ctx));
  return parse(response.status, await response.get().text());
}

/** The parts of a server document a test reads. */
function parse(status: number, html: string): RenderedPage {
  const start = html.indexOf('<div id="root">') + '<div id="root">'.length;
  // What follows the root: the live region of a page that hydrates, the end of a pre-rendered one.
  const end = html.search(/<\/div>(<div id="putnami-route-announcer"|<\/body>)/);
  const data = /window\.__staticRouterHydrationData = (\{.*?\});<\/script>/.exec(html)?.[1];
  const errors = data ? (JSON.parse(data) as { errors: Record<string, unknown> | null }).errors : null;
  return { status, root: html.slice(start, end), errorRouteIds: Object.keys(errors ?? {}) };
}

describe('loader error placement', () => {
  specTest(
    'renders a page loader 404 as the nearest not-found page, inside every layout above the page',
    { ...placement, check: 'a-page-loader-404-renders-the-nearest-not-found-page-inside-its-layouts' },
    async () => {
      for (const boundariesFirst of [false, true]) {
        const { http } = site(
          { docsPage: new Response('missing', { status: 404 }), guidePage: new NotFoundException('No guide') },
          boundariesFirst,
        );

        // `/docs` declares no not-found page: the root's renders inside both layouts.
        const doc = await render(http, '/docs/[...page]', '/docs/nope-x');
        expect({ boundariesFirst, page: doc }).toEqual({
          boundariesFirst,
          page: {
            status: 404,
            root: '<div data-layout="root"><div data-layout="docs"><p>Not found</p></div></div>',
            errorRouteIds: ['root-docs-*-page'],
          },
        });

        // `/guides` declares its own.
        const guide = await render(http, '/guides/[slug]', '/guides/no-such-guide');
        expect({ boundariesFirst, page: guide }).toEqual({
          boundariesFirst,
          page: {
            status: 404,
            root: '<div data-layout="root"><div data-layout="guides"><p>Guide not found</p></div></div>',
            errorRouteIds: ['root-guides-slug-page'],
          },
        });
      }
    },
  );

  specTest(
    'renders any other page loader error as the nearest error page, inside every layout above the page',
    { ...placement, check: 'a-page-loader-error-renders-the-nearest-error-page-inside-its-layouts' },
    async () => {
      const { http } = site({
        docsPage: new HttpException('Upstream unavailable', 503),
        guidePage: new HttpException('Upstream unavailable', 503),
      });

      const doc = await render(http, '/docs/[...page]', '/docs/getting-started');
      expect(doc.status).toBe(503);
      expect(doc.root).toBe('<div data-layout="root"><div data-layout="docs"><p>Error page</p></div></div>');

      // `/guides` declares a not-found page alone: any other error falls back to the root's error page.
      const guide = await render(http, '/guides/[slug]', '/guides/intro');
      expect(guide.status).toBe(503);
      expect(guide.root).toBe('<div data-layout="root"><div data-layout="guides"><p>Error page</p></div></div>');

      // Where no layout declares an error or not-found page, the default error page renders, as on the client.
      for (const [failure, status, detail] of [
        [new HttpException('Upstream unavailable', 503), 503, '503 Service Unavailable: Upstream unavailable'],
        [new Response('missing', { status: 404 }), 404, '404 Not Found'],
      ] as const) {
        const bare = await render(bareSite(failure).http, '/docs/[...page]', '/docs/getting-started');
        const heading = shouldExposeErrorStack() ? detail : 'An unexpected error occurred';
        expect(bare).toEqual({
          status,
          root: `<div data-layout="root"><div data-layout="docs"><h2>Oups, we met an issue!</h2><div><h3>${heading}</h3></div></div></div>`,
          errorRouteIds: ['root-docs-*-page'],
        });
      }

      // A 404 below no not-found page renders the nearest error page, here the one `/docs` declares.
      const errorOnly = await render(
        bareSite(new Response('missing', { status: 404 }), true).http,
        '/docs/[...page]',
        '/docs/nope-x',
      );
      expect(errorOnly).toEqual({
        status: 404,
        root: '<div data-layout="root"><div data-layout="docs"><p>Docs error page</p></div></div>',
        errorRouteIds: ['root-docs-*-page'],
      });
    },
  );

  specTest(
    'renders a layout loader error in place of that layout, inside the layouts above it',
    { ...placement, check: 'a-layout-loader-error-renders-in-place-of-that-layout' },
    async () => {
      const nested = await render(
        site({ docsLayout: new NotFoundException('No docs') }).http,
        '/docs/[...page]',
        '/docs/getting-started',
      );
      expect(nested).toEqual({
        status: 404,
        root: '<div data-layout="root"><p>Not found</p></div>',
        errorRouteIds: ['root-docs-layout'],
      });

      // The root layout's own loader leaves no layout to render inside.
      const root = await render(
        site({ root: new NotFoundException('No site') }).http,
        '/docs/[...page]',
        '/docs/getting-started',
      );
      expect(root).toEqual({ status: 404, root: '<p>Not found</p>', errorRouteIds: ['root-layout'] });
    },
  );

  specTest(
    'pre-renders a page loader 404 inside its layouts, as SSR renders it',
    { ...placement, check: 'a-pre-rendered-page-places-a-loader-error-as-ssr-does' },
    async () => {
      const { app } = site({ docsPage: new Response('missing', { status: 404 }) });

      const result = await app.prerender('/docs/nope-x', { page: 'nope-x' }, '/docs/[...page]');

      expect(result.status).toBe(404);
      expect(parse(result.status, result.html).root).toBe(
        '<div data-layout="root"><div data-layout="docs"><p>Not found</p></div></div>',
      );
    },
  );
});
