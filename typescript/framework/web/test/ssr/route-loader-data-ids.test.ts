/**
 * `useRouteLoaderData(routeId)` reads a route's loader data by the id the route tree gives it:
 * `root-layout` for the root layout, `root-<folders>-layout` for a folder's layout.
 */
import { afterAll, beforeAll, describe, expect, it } from 'bun:test';
import { application, HttpPlugin } from '@putnami/application';
import { resolve } from 'node:path';
import React from 'react';
import { Outlet } from '../../src/client/bindings/provider';
import { useRouteLoaderData } from '../../src/client/hooks/use-route-loader-data.hook';
import { loader } from '../../src/ssr/loader';
import { ReactApplication } from '../../src/ssr/react-application';
import { createMockReactConfig } from '../fixtures/route.fixtures';

function Settings() {
  const root = useRouteLoaderData<{ user: string } | undefined>('root-layout');
  const dashboard = useRouteLoaderData<{ plan: string } | undefined>('root-dashboard-layout');
  // `root` names no route: the root layout's id is `root-layout`.
  const bare = useRouteLoaderData('root');
  return React.createElement('p', null, `user=${root?.user} plan=${dashboard?.plan} bare=${String(bare)}`);
}

/** A page that shows the loader data of its own route, read by the id `id`. */
const ownData = (id: string) => () => {
  const data = useRouteLoaderData<{ own: string } | undefined>(id);
  return React.createElement('p', null, `own=${data?.own}`);
};

describe('the route ids the guides name', () => {
  const packageRoot = resolve(import.meta.dir, '..', '..');
  let server: { stop: () => Promise<void> };
  let origin = '';

  beforeAll(async () => {
    process.env['PUTNAMI_WORKSPACE_ROOT'] = resolve(packageRoot, '..', '..', '..');
    process.env['PUTNAMI_PROJECT_ROOT'] = packageRoot;
    const root = new HttpPlugin({ port: 0, secure: false });
    const app = new ReactApplication(createMockReactConfig({}), new HttpPlugin());
    const layout = { default: () => React.createElement(Outlet) };
    app
      .reactLayout('/', { layout, loader: { loader: loader(() => ({ user: 'Ada' })) } })
      .reactLayout('/dashboard', { layout, loader: { loader: loader(() => ({ plan: 'team' })) } })
      .reactPage('/dashboard/settings', { page: { default: Settings } })
      .reactPage('/docs/*', {
        page: { default: ownData('root-docs-*-page') },
        loader: { loader: loader(() => ({ own: 'docs' })) },
      })
      .reactPage('/(marketing)/about', {
        page: { default: ownData('root-about-page') },
        loader: { loader: loader(() => ({ own: 'about' })) },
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

  it('reads the root layout and a folder layout loader data by root-layout and root-<folders>-layout', async () => {
    const response = await fetch(`${origin}/dashboard/settings`, { headers: { accept: 'text/html' } });
    expect(response.status).toBe(200);
    expect(await response.text()).toContain('user=Ada plan=team bare=undefined');
  });

  it('reads a catch-all page by root-<folders>-*-page and a page of a group without a layout by its folders', async () => {
    for (const [path, own] of [
      ['/docs/a/b', 'docs'],
      ['/about', 'about'],
    ] as const) {
      const response = await fetch(`${origin}${path}`, { headers: { accept: 'text/html' } });
      expect({ path, status: response.status }).toEqual({ path, status: 200 });
      expect(await response.text()).toContain(`own=${own}`);
    }
  });
});
