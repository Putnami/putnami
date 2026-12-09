import { describe, expect, it } from 'bun:test';
import { matchRoutes } from '../../src/shared/router/route-table';
import type { RouteObject } from '../../src/shared/router.types';
import type { ClientRouteNode } from '../../src/shared/route.types';
import { ReactClientGenerator } from '../../src/ssr/generator/react-client.generator';
import { ReactApplication } from '../../src/ssr/react-application';

const layout = { default: () => null } as never;
const notFound = { default: () => null } as never;

/** Every route id of a tree, depth first. */
function ids(nodes: readonly (RouteObject | ClientRouteNode)[]): string[] {
  return nodes.flatMap((node) => [...(node.id ? [node.id] : []), ...ids((node.children ?? []) as RouteObject[])]);
}

/** The route of a scanned `layout.tsx` or `not-found.tsx`, as the generators derive it. */
function routeOf(file: string): string {
  const dir = file.split('/').slice(0, -1).join('/');
  return `/${dir}`;
}

const NOT_FOUND_FILES = ['not-found.tsx', 'docs/not-found.tsx', 'docs/guide/not-found.tsx'];

/**
 * The server route tree and the generated client route table for the same files, registered in
 * the order the generation registers them (layouts first), or not-found pages first.
 */
function routeTables(layouts: string[], notFoundFirst = false) {
  const server = new ReactApplication();
  const client = new ReactClientGenerator('/client.tsx', './src/app', '/scanned');
  const registerLayouts = () => {
    for (const file of layouts) {
      server.reactLayout(routeOf(file), { layout, loader: undefined });
      client.addLayout(file);
    }
  };
  const registerNotFound = () => {
    for (const file of NOT_FOUND_FILES) {
      server.reactNotFound(routeOf(file), { notFound });
      client.addNotFound(file);
    }
  };
  if (notFoundFirst) {
    registerNotFound();
    registerLayouts();
  } else {
    registerLayouts();
    registerNotFound();
  }
  const serverRoutes = (server as unknown as { reactRouter: RouteObject[] }).reactRouter;
  return { server: serverRoutes, client: [client.root] as RouteObject[] };
}

/** The ids of the routes `url` matches, root first. */
function matchedIds(routes: RouteObject[], url: string): string[] {
  return (matchRoutes(routes, url) ?? []).map((match) => match.route.id ?? '');
}

/** The catch-all ids of the server and of the generated client routes for the same files. */
function catchAllIds(layouts: string[]) {
  const { server, client } = routeTables(layouts);
  const catchAll = (all: string[]) => all.filter((id) => id.includes('*')).sort();
  return { server: catchAll(ids(server)), client: catchAll(ids(client)) };
}

const LAYOUT_SETS: Record<string, string[]> = {
  'without a nested layout': ['layout.tsx'],
  'under a nested layout': ['layout.tsx', 'docs/layout.tsx'],
  'under two nested layouts': ['layout.tsx', 'docs/layout.tsx', 'docs/guide/layout.tsx'],
};

const UNKNOWN_URLS: Record<string, string> = {
  '/nope': 'root-*-page',
  '/a/b/c': 'root-*-page',
  '/docs/nope': 'root-docs*-page',
  '/docs/a/b': 'root-docs*-page',
  '/docs/guide/nope': 'root-docs-guide*-page',
};

describe('not-found catch-all route ids', () => {
  it('match the server, and stay unique, for nested not-found pages without a nested layout', () => {
    const { server, client } = catchAllIds(['layout.tsx']);
    expect(client).toEqual(server);
    expect(new Set(client).size).toBe(NOT_FOUND_FILES.length);
  });

  it('match the server for nested not-found pages under a nested layout', () => {
    const { server, client } = catchAllIds(['layout.tsx', 'docs/layout.tsx']);
    expect(client).toEqual(server);
    expect(new Set(client).size).toBe(NOT_FOUND_FILES.length);
  });
});

describe('a nested unknown URL', () => {
  for (const [name, layouts] of Object.entries(LAYOUT_SETS)) {
    for (const notFoundFirst of [false, true]) {
      const order = notFoundFirst ? 'not-found pages first' : 'layouts first';
      for (const [url, notFoundId] of Object.entries(UNKNOWN_URLS)) {
        it(`matches the same routes on the server and the client, ${name}, ${order}: ${url}`, () => {
          const { server, client } = routeTables(layouts, notFoundFirst);
          const onServer = matchedIds(server, url);
          expect(matchedIds(client, url)).toEqual(onServer);
          // The nearest not-found page renders, inside every layout above it.
          expect(onServer.at(-1)).toBe(notFoundId);
          const expectedLayouts = layouts
            .map((file) => routeOf(file))
            .filter((route) => route === '/' || url.startsWith(`${route}/`))
            .map((route) => (route === '/' ? 'root-layout' : `root${route.replaceAll('/', '-')}-layout`));
          expect(onServer.filter((id) => id.endsWith('-layout'))).toEqual(expectedLayouts);
        });
      }
    }
  }
});

describe('a nested not-found catch-all beside a catch-all page', () => {
  const page = { default: () => null } as never;

  /** The id and path of each child of the server's root route. */
  function rootChildren(server: ReactApplication) {
    const [root] = (server as unknown as { reactRouter: RouteObject[] }).reactRouter;
    return (root.children ?? []).map((child) => `${child.id}@${child.path}`).sort();
  }

  it('stays a node of its own, registered before or after the page', () => {
    for (const notFoundFirst of [false, true]) {
      const server = new ReactApplication();
      server.reactLayout('/', { layout, loader: undefined });
      const register = [
        () => server.reactPage('/docs/[...slug]', { page }),
        () => server.reactNotFound('/docs', { notFound }),
      ];
      for (const step of notFoundFirst ? register.reverse() : register) step();
      expect(rootChildren(server)).toEqual(['root-docs*-page@docs/*', 'root-docs-*-page@docs/*']);
    }
  });

  it('keeps an id apart from the page when its route names a param in brackets', () => {
    const server = new ReactApplication();
    server.reactLayout('/', { layout, loader: undefined });
    server.reactLayout('/blog/[slug]', { layout, loader: undefined });
    server.reactPage('/blog/[slug]/[...rest]', { page });
    server.reactNotFound('/blog/[slug]', { notFound });
    const all = ids((server as unknown as { reactRouter: RouteObject[] }).reactRouter);
    expect(all.filter((id) => id.includes('*')).sort()).toEqual(['root-blog-slug*-page', 'root-blog-slug-*-page']);
  });
});
