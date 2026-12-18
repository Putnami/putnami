import { afterEach, beforeEach, describe, expect } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { application, clearCache, HttpPlugin } from '@putnami/application';
import { resolve } from 'node:path';
import { loader } from '../../src/ssr/loader';
import { ReactApplication } from '../../src/ssr/react-application';
import type { RouteDataAnswer } from '../../src/ssr/route-data';
import { createMockReactConfig } from '../fixtures/route.fixtures';

/**
 * A layout and its index page answer one URL: each loader that caches on the
 * server keeps its own entry, so neither is served the other's data. Routed
 * apps register their loaders lazily, so both registrations are covered.
 */
describe.each([
  ['eager', false],
  ['lazy', true],
])('loader cache owner, %s loaders', (_mode, lazy) => {
  const packageRoot = resolve(import.meta.dir, '..', '..');
  const workspaceRoot = resolve(packageRoot, '..', '..', '..');
  const layoutId = 'root-docs-layout';
  const pageId = 'root-docs-page';

  let runs: Record<string, number>;
  let stop: () => Promise<void>;
  let origin: string;

  beforeEach(async () => {
    process.env['PUTNAMI_WORKSPACE_ROOT'] = workspaceRoot;
    process.env['PUTNAMI_PROJECT_ROOT'] = packageRoot;
    process.env['PWD'] = packageRoot;
    await clearCache();
    runs = {};

    const cachedLoader = (owner: string) => {
      const module = {
        loader: loader()
          .cache({ ttl: 60_000 })
          .handle(() => {
            runs[owner] = (runs[owner] ?? 0) + 1;
            return { owner };
          }),
      };
      return { loader: lazy ? async () => module : module };
    };

    const reactApp = new ReactApplication(createMockReactConfig(), new HttpPlugin());
    reactApp.reactLayout('/', { layout: { default: () => null } });
    reactApp.reactLayout('/docs', { layout: { default: () => null }, ...cachedLoader('layout') });
    reactApp.reactPage('/docs', { page: { default: () => 'docs' }, ...cachedLoader('page') });

    const plugin = new HttpPlugin({ port: 0, secure: false });
    plugin.merge(reactApp.getHttpPlugin());
    const app = application().use(plugin);
    await app.start();
    origin = `http://localhost:${plugin.getServer()?.port}`;
    stop = () => app.stop();
  });

  afterEach(async () => {
    await stop();
  });

  /** The bodies of one route data request for `/docs`, naming `routes`, by route id. */
  const routeData = async (routes: string[]) => {
    const response = await fetch(`${origin}/docs.data`, {
      headers: { Accept: 'application/json', 'X-Putnami-Loader': routes.join(',') },
    });
    expect(response.status).toBe(200);
    const answers = (await response.json()) as Record<string, RouteDataAnswer>;
    return Object.fromEntries(
      Object.entries(answers).map(([id, answer]) => [
        id,
        answer.body === undefined ? undefined : JSON.parse(answer.body),
      ]),
    );
  };

  specTest(
    'serves a layout loader and its index page loader their own data, cold and from cache',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'cache-isolation',
      check: 'a-layout-loader-and-its-index-page-loader-cache-apart',
    },
    async () => {
      const cold = await routeData([layoutId, pageId]);
      expect(cold).toEqual({ [layoutId]: { owner: 'layout' }, [pageId]: { owner: 'page' } });

      const cached = await routeData([layoutId, pageId]);
      expect(cached).toEqual({ [layoutId]: { owner: 'layout' }, [pageId]: { owner: 'page' } });
      expect(runs).toEqual({ layout: 1, page: 1 });
    },
  );

  specTest(
    'does not serve the page the data a layout cached first at the same URL',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'cache-isolation',
      check: 'a-layout-loader-and-its-index-page-loader-cache-apart',
    },
    async () => {
      expect(await routeData([layoutId])).toEqual({ [layoutId]: { owner: 'layout' } });
      expect(await routeData([pageId])).toEqual({ [pageId]: { owner: 'page' } });
      expect(await routeData([layoutId])).toEqual({ [layoutId]: { owner: 'layout' } });
      expect(runs).toEqual({ layout: 1, page: 1 });
    },
  );
});
