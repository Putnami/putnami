import { describe, expect, it } from 'bun:test';
import type { RouteObject } from 'react-router';
import type { ClientRouteNode } from '../../src/shared/route.types';
import { ReactClientGenerator } from '../../src/ssr/generator/react-client.generator';
import { ReactApplication } from '../../src/ssr/react-application';

const layout = { default: () => null } as never;
const notFound = { default: () => null } as never;

/** Every route id of a tree, depth first. */
function ids(nodes: readonly (RouteObject | ClientRouteNode)[]): string[] {
  return nodes.flatMap((node) => [...(node.id ? [node.id] : []), ...ids((node.children ?? []) as RouteObject[])]);
}

/** The catch-all ids of the server and of the generated client routes for the same files. */
function catchAllIds(layouts: string[]) {
  const server = new ReactApplication();
  const client = new ReactClientGenerator('/client.tsx', './src/app', '/scanned');
  for (const file of layouts) {
    const route = file === 'layout.tsx' ? '/' : `/${file.replace(/\/layout\.tsx$/, '')}`;
    server.reactLayout(route, { layout, loader: undefined });
    client.addLayout(file);
  }
  for (const [file, route] of [
    ['not-found.tsx', '/'],
    ['docs/not-found.tsx', '/docs'],
  ] as const) {
    server.reactNotFound(route, { notFound });
    client.addNotFound(file);
  }
  const serverRoutes = (server as unknown as { reactRouter: RouteObject[] }).reactRouter;
  const catchAll = (all: string[]) => all.filter((id) => id.includes('*')).sort();
  return { server: catchAll(ids(serverRoutes)), client: catchAll(ids([client.root])) };
}

describe('not-found catch-all route ids', () => {
  it('match the server, and stay unique, for nested not-found pages without a nested layout', () => {
    const { server, client } = catchAllIds(['layout.tsx']);
    expect(client).toEqual(server);
    expect(new Set(client).size).toBe(2);
  });

  it('match the server for nested not-found pages under a nested layout', () => {
    const { server, client } = catchAllIds(['layout.tsx', 'docs/layout.tsx']);
    expect(client).toEqual(server);
    expect(new Set(client).size).toBe(2);
  });
});
