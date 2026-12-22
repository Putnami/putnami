import { describe, expect } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import type { RouteObject } from '../../../src/shared/router/types';
import { flush, ids, paths, recorded, start } from './helpers';

const check = {
  feature: 'typescript/web-application-delivery',
  requirement: 'rewrites-reach-pages',
  check: 'the-client-router-renders-a-rewritten-page-under-its-url',
} as const;

/** A root layout with a websites page and a not-found catch-all. */
function app() {
  const websites = recorded();
  const routes: RouteObject[] = [
    {
      id: 'root-layout',
      path: '/',
      children: [
        { id: 'index-page', index: true },
        { id: 'websites-page', path: 'websites', loader: websites.loader },
        { id: 'not-found', path: '*' },
      ],
    },
  ];
  return { routes, websites };
}

describe('rewritten pages', () => {
  specTest(
    'matches the page the server rendered for a rewritten URL, requests its data at that URL, and loads a path it has no page for as a document',
    check,
    async () => {
      const { routes, websites } = app();
      const { router, history } = start(routes, '/teams/7/websites?tab=all', {
        hydrationData: { loaderData: { 'websites-page': 'W' }, routedPath: '/websites', rewrites: true },
      });
      // The page the server rendered, under the client's URL, with no loader run.
      expect(ids(router)).toEqual(['root-layout', 'websites-page']);
      expect(router.state.location.pathname).toBe('/teams/7/websites');
      expect(router.state.initialized).toBe(true);

      // A revalidation requests the client's URL, which the server rewrites as it rewrote the page.
      await router.revalidate();
      expect(websites.calls.map(({ request }) => new URL(request.url).pathname + new URL(request.url).search)).toEqual([
        '/teams/7/websites?tab=all',
      ]);

      // Another rewritten URL has no page in the router: the server answers it as a document.
      await router.navigate('/teams/8/websites');
      expect(history.documents).toEqual(['/teams/8/websites']);
      expect(paths(history)).toEqual(['/teams/7/websites?tab=all']);
      // A path the router has a page for still navigates in place.
      await router.navigate('/websites');
      await flush();
      expect(ids(router)).toEqual(['root-layout', 'websites-page']);
      expect(paths(history)).toEqual(['/teams/7/websites?tab=all', '/websites']);
    },
  );

  specTest('keeps the not-found page in the router when the server rewrites nothing', check, async () => {
    const { routes } = app();
    const { router, history } = start(routes, '/', { hydrationData: { loaderData: {} } });
    await router.navigate('/teams/8/websites');
    expect(history.documents).toEqual([]);
    expect(ids(router)).toEqual(['root-layout', 'not-found']);
  });
});
