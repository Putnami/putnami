/**
 * An optional catch-all page, `[[...slug]]/page.tsx`, renders the URL of its folder too:
 * a layout at that URL, the root's always, would match it alone first, and the HTTP router
 * matches a splat only with a rest, so the generation also registers the page as its
 * folder's index, on the server and the client, unless another page answers that URL.
 */
import { describe, expect, it } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { matchRoutes } from '../../src/shared/router/route-table';
import type { RouteObject } from '../../src/shared/router.types';
import { ReactClientGenerator } from '../../src/ssr/generator/react-client.generator';
import { ReactApplication } from '../../src/ssr/react-application';
import { asRoute, asTreeRoute, folderIndexRoute, optionalCatchAllIndexes } from '../../src/ssr/react-ssr.utils';

const SPEC = { feature: 'typescript/web-application-delivery', requirement: 'route-graph' } as const;
const layout = { default: () => null } as never;
const page = { default: () => null } as never;

/** The server and the generated client route trees for `pageFiles` under `layoutFiles`, as the generation registers them. */
function routeTrees(layoutFiles: string[], pageFiles: string[]) {
  const server = new ReactApplication();
  const client = new ReactClientGenerator('/client.tsx', './src/app', '/scanned');
  for (const file of layoutFiles) {
    server.reactLayout(asTreeRoute(file), { layout, loader: undefined });
    client.addLayout(file);
  }
  const indexes = new Set(
    optionalCatchAllIndexes(pageFiles.map((file) => ({ file, route: asRoute(file) }))).map(({ file }) => file),
  );
  for (const file of pageFiles) {
    server.reactPage(asTreeRoute(file), { page });
    client.addPage(file);
    if (indexes.has(file)) {
      server.reactPage(folderIndexRoute(asTreeRoute(file)), { page });
      client.addPage(file, { folderIndex: true });
    }
  }
  const serverRoutes = (server as unknown as { reactRouter: RouteObject[] }).reactRouter;
  return { server: serverRoutes, client: [client.root] as RouteObject[] };
}

/** The ids of the routes `url` matches, root first. */
const matchedIds = (routes: RouteObject[], url: string) =>
  (matchRoutes(routes, url) ?? []).map((match) => match.route.id ?? '');

describe('an optional catch-all page', () => {
  specTest(
    'renders at / on the server and the client, unless a root page exists, and a required one does not',
    { ...SPEC, check: 'a-root-optional-catch-all-page-renders-at-the-root' },
    () => {
      const optional = routeTrees(['layout.tsx'], ['[[...slug]]/page.tsx']);
      for (const routes of [optional.server, optional.client]) {
        expect(matchedIds(routes, '/')).toEqual(['root-layout', 'root-page']);
        expect(matchedIds(routes, '/a/b')).toEqual(['root-layout', 'root-*-page']);
      }

      // A root page answers `/` itself.
      const withIndex = routeTrees(['layout.tsx'], ['page.tsx', '[[...slug]]/page.tsx']);
      expect(matchedIds(withIndex.server, '/')).toEqual(['root-layout', 'root-page']);
      expect(matchedIds(withIndex.client, '/')).toEqual(matchedIds(withIndex.server, '/'));

      // A required catch-all needs a segment at the root.
      const required = routeTrees(['layout.tsx'], ['[...slug]/page.tsx']);
      for (const routes of [required.server, required.client]) {
        expect(matchedIds(routes, '/')).toEqual(['root-layout']);
      }
    },
  );

  it('indexes its folder, across scan roots and route groups, unless a page answers that URL', () => {
    const indexed = (pages: { file: string; route?: string }[]) =>
      optionalCatchAllIndexes(pages.map(({ file, route }) => ({ file, route: route ?? asRoute(file) }))).map(
        ({ file }) => file,
      );
    expect(indexed([{ file: '[[...slug]]/page.tsx' }])).toEqual(['[[...slug]]/page.tsx']);
    expect(indexed([{ file: '[...slug]/page.tsx' }])).toEqual([]);
    expect(indexed([{ file: 'page.tsx' }, { file: '[[...slug]]/page.tsx' }])).toEqual([]);
    // A page in a route group answers the same URL; a catch-all in a group indexes its URL.
    expect(indexed([{ file: '(m)/page.tsx' }, { file: '[[...slug]]/page.tsx' }])).toEqual([]);
    expect(indexed([{ file: '(g)/[[...slug]]/page.tsx' }])).toEqual(['(g)/[[...slug]]/page.tsx']);
    expect(indexed([{ file: 'shop/[[...c]]/page.tsx' }])).toEqual(['shop/[[...c]]/page.tsx']);
    // A page whose param is named otherwise answers the same URLs.
    expect(indexed([{ file: 'blog/[slug]/page.tsx' }, { file: 'blog/[id]/[[...rest]]/page.tsx' }])).toEqual([]);
    // A page of another scan root, under its prefix, answers the folder's URL.
    expect(
      indexed([
        { file: '[[...slug]]/page.tsx', route: '/admin/*' },
        { file: 'admin/page.tsx', route: '/admin' },
      ]),
    ).toEqual([]);
    expect(folderIndexRoute('/*')).toBe('/');
    expect(folderIndexRoute('/(g)/shop/*')).toBe('/(g)/shop');
  });
});
