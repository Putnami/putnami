import { afterAll, beforeAll, describe, expect, it } from 'bun:test';
import { application, HttpPlugin, type HttpRequestContext, type HttpResponse } from '@putnami/application';
import { resolve } from 'node:path';
import React from 'react';
import { renderToString } from 'react-dom/server';
import {
  createStaticHandler,
  createStaticRouter,
  Outlet,
  type RouteObject,
  type StaticHandlerContext,
  StaticRouterProvider,
} from 'react-router';
import { buildHttpContext } from '../../../application/src/http/http-context.builder';
import { fromReactRouterRoutes } from '../../src/shared/react-router.types';
import { runInContext } from '../../../runtime/src/context/context.utils';
import RootHtml from '../../src/ssr/default.html';
import { pageRenderer } from '../../src/ssr/page.renderer';
import { ReactApplication } from '../../src/ssr/react-application';
import {
  createStaticHandlerCache,
  requestStaticRouter,
  type StaticHandlerCache,
} from '../../src/ssr/static-handler.cache';
import { createMockReactConfig } from '../fixtures/route.fixtures';

/** A cache that counts the trees it builds a handler from. */
function countingCache(): { cache: StaticHandlerCache; builds: () => number } {
  const inner = createStaticHandlerCache();
  let builds = 0;
  return {
    cache: {
      handler: (source, key, tree, basename) =>
        inner.handler(
          source,
          key,
          () => {
            builds++;
            return tree();
          },
          basename,
        ),
      invalidate: () => inner.invalidate(),
    },
    builds: () => builds,
  };
}

describe('static handler cache', () => {
  const tree: RouteObject[] = [{ path: '/', element: React.createElement('div', null, 'home') }];

  it('returns the handler it built for the same tree and key', () => {
    const cache = createStaticHandlerCache();
    const first = cache.handler(tree, 'en', () => tree, undefined);
    expect(cache.handler(tree, 'en', () => tree, undefined)).toBe(first);
  });

  it('keeps one handler per key', () => {
    const cache = createStaticHandlerCache();
    const en = cache.handler(tree, 'en', () => tree, undefined);
    const fr = cache.handler(tree, 'fr', () => tree, '/fr');
    expect(fr).not.toBe(en);
    expect(cache.handler(tree, 'en', () => tree, undefined)).toBe(en);
    expect(cache.handler(tree, 'fr', () => tree, '/fr')).toBe(fr);
  });

  it('rebuilds once invalidated or for another tree', () => {
    const cache = createStaticHandlerCache();
    const first = cache.handler(tree, 'en', () => tree, undefined);
    cache.invalidate();
    const second = cache.handler(tree, 'en', () => tree, undefined);
    expect(second).not.toBe(first);
    const other: RouteObject[] = [{ path: '/' }];
    expect(cache.handler(other, 'en', () => other, undefined)).not.toBe(second);
  });

  it('builds the handler of a page renderer once across requests', async () => {
    const { cache, builds } = countingCache();
    const handler = pageRenderer(
      () => fromReactRouterRoutes(tree),
      () => RootHtml,
      () => 'hydrate.js',
      500,
      undefined,
      undefined,
      undefined,
      undefined,
      cache,
    );
    for (let i = 0; i < 3; i++) {
      const ctx = buildHttpContext<HttpRequestContext>({ req: new Request('http://localhost/') });
      Object.assign(ctx, { params: {}, statusCode: 0 });
      // biome-ignore lint/performance/noAwaitInLoops: requests run one after the other
      const response = (await runInContext(ctx, () => handler(ctx))) as HttpResponse;
      expect(await response.get().text()).toContain('<div>home</div>');
    }
    expect(builds()).toBe(1);
  });
});

describe('request static router', () => {
  const routes: RouteObject[] = [
    {
      path: '/',
      element: React.createElement(Outlet),
      children: [
        { index: true, element: React.createElement('div', null, 'home'), loader: () => ({ page: 'home' }) },
        { path: 'users/:id', element: React.createElement('div', null, 'user'), loader: () => ({ page: 'user' }) },
      ],
    },
  ];

  async function contextOf(handler: ReturnType<typeof createStaticHandler>, url: string) {
    return (await handler.query(new Request(url))) as StaticHandlerContext;
  }

  it('carries the state React Router builds for the same request', async () => {
    const handler = createStaticHandler(routes, { basename: '/app' });
    const context = await contextOf(handler, 'http://localhost/app/users/7?tab=1');
    const reference = createStaticRouter(handler.dataRoutes, context);
    const router = requestStaticRouter(handler, context);

    expect(router.basename).toBe(reference.basename);
    expect(router.state).toEqual(reference.state);
    expect(router.state.matches.map((match) => match.route)).toEqual(reference.state.matches.map((m) => m.route));
    // Every match points at the router's own converted route, as React Router maps it.
    for (const match of router.state.matches) expect(router.manifest[match.route.id]).toBe(match.route);
    expect(router.routes).toEqual(reference.routes);
    expect(router.future).toEqual(reference.future);
    expect(router.createHref(new URL('http://localhost/app/users/8'))).toBe(
      reference.createHref(new URL('http://localhost/app/users/8')),
    );
  });

  it('carries the state React Router builds for a path no route matches and for a failed loader', async () => {
    const failing: RouteObject[] = [
      {
        path: '/',
        element: React.createElement(Outlet),
        children: [
          {
            path: 'broken',
            element: React.createElement('div'),
            loader: () => {
              throw new Error('loader failed');
            },
          },
        ],
      },
    ];
    const handler = createStaticHandler(failing);
    for (const url of ['http://localhost/missing', 'http://localhost/broken']) {
      // biome-ignore lint/performance/noAwaitInLoops: one request after the other
      const context = await contextOf(handler, url);
      expect(context.errors).not.toBeNull();
      const reference = createStaticRouter(handler.dataRoutes, context);
      expect(requestStaticRouter(handler, context).state).toEqual(reference.state);
    }
  });

  it('renders a lazy route that resolves after another request made the router', async () => {
    const lazyRoutes: RouteObject[] = [
      {
        path: '/',
        element: React.createElement(Outlet),
        children: [
          { path: 'a', lazy: async () => ({ element: React.createElement('div', null, 'A-lazy') }) },
          { path: 'b', lazy: async () => ({ element: React.createElement('div', null, 'B-lazy') }) },
        ],
      },
    ];
    const handler = createStaticHandler(lazyRoutes);
    const render = async (url: string) => {
      const context = await contextOf(handler, url);
      return renderToString(
        React.createElement(StaticRouterProvider, {
          context,
          router: requestStaticRouter(handler, context),
          hydrate: false,
        }),
      );
    };

    expect(await render('http://localhost/a')).toContain('A-lazy');
    expect(await render('http://localhost/b')).toContain('B-lazy');
  });

  it('converts the routes once per handler and gives each request its own state', async () => {
    const handler = createStaticHandler(routes);
    const home = requestStaticRouter(handler, await contextOf(handler, 'http://localhost/'));
    const user = requestStaticRouter(handler, await contextOf(handler, 'http://localhost/users/3'));

    expect(user.routes).toBe(home.routes);
    expect(home.state.location.pathname).toBe('/');
    expect(user.state.location.pathname).toBe('/users/3');
    expect(home.state.loaderData).not.toEqual(user.state.loaderData);
    expect(user.state.matches.at(-1)?.params).toEqual({ id: '3' });
    // React Router's `state` getter gives every read its own maps.
    expect(user.state.fetchers).not.toBe(home.state.fetchers);
    expect(user.state.blockers).not.toBe(home.state.blockers);
    expect(
      requestStaticRouter(createStaticHandler(routes), await contextOf(handler, 'http://localhost/')).routes,
    ).not.toBe(home.routes);
  });
});

describe('application route tree changes', () => {
  const packageRoot = resolve(import.meta.dir, '..', '..');
  let server: { stop: () => Promise<void> };
  let origin = '';
  let app: ReactApplication;

  beforeAll(async () => {
    process.env['PUTNAMI_WORKSPACE_ROOT'] = resolve(packageRoot, '..', '..', '..');
    process.env['PUTNAMI_PROJECT_ROOT'] = packageRoot;
    const root = new HttpPlugin({ port: 0, secure: false });
    app = new ReactApplication(createMockReactConfig({ isDevelopment: true }), new HttpPlugin());
    app.reactPage('/', { page: { default: () => React.createElement('p', null, 'home') } });
    root.merge(app.getHttpPlugin());
    const composed = application().use(root);
    await composed.start();
    server = composed;
    origin = `http://localhost:${root.getServer()?.port}`;
  });

  afterAll(async () => {
    await server.stop();
  });

  const get = async (path: string) => {
    const response = await fetch(`${origin}${path}`, { headers: { accept: 'text/html' } });
    return { status: response.status, html: await response.text() };
  };

  it('renders a layout registered after the first render', async () => {
    expect((await get('/')).html).toContain('<p>home</p>');
    app.reactLayout('/', {
      layout: {
        default: () => React.createElement('section', { id: 'shell' }, React.createElement(Outlet)),
      },
    });
    expect((await get('/')).html).toContain('<section id="shell">');
  });
});
