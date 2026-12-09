import { describe, expect, it } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import {
  createRouteTable,
  matchPath,
  matchRoutes,
  parseSegments,
  rendersPage,
  stripBasename,
  tableOf,
} from '../../../src/shared/router/route-table';
import type { RouteMatch, RouteObject } from '../../../src/shared/router/types';
import { localeRoutes } from '../../../src/shared/i18n/route-aliases';
import type { RouteObject as PageRouteObject } from '../../../src/shared/router.types';
import { reactRouterAnswers } from '../../utils/react-router-answers';

const asReactRouter = reactRouterAnswers('route-table');

/** A tree with the shapes the generated route graph produces, ids included. */
function tree(): RouteObject[] {
  return [
    {
      id: 'root-layout',
      path: '/',
      children: [
        { id: 'index-page', index: true },
        { id: 'users-new-page', path: 'users/new' },
        { id: 'users-id-page', path: 'users/:id' },
        { id: 'lang-about-page', path: ':lang?/about' },
        { id: 'docs-page', path: 'docs/*' },
        { id: 'Case-page', path: 'Case', caseSensitive: true },
        {
          id: 'w-workspace-layout',
          path: 'w/:workspace',
          children: [
            { id: 'w-workspace-index-page', index: true },
            { id: 'w-workspace-settings-page', path: 'settings' },
            { id: 'w-workspace-files-page', path: 'files/*' },
          ],
        },
        { id: 'abs-page', path: '/abs/:x' },
        { id: 'not-found', path: '*' },
      ],
    },
  ];
}

const urls = [
  '/',
  '/users/new',
  '/users/42',
  '/USERS/new',
  '/users/42/',
  '/users/a%2Fb',
  '/users/%E2%82%AC',
  '/users/%E0%A4%A',
  '/about',
  '/fr/about',
  '/docs',
  '/docs/a/b/c',
  '/docs/a%2Fb',
  '/Case',
  '/case',
  '/w/acme',
  '/w/acme/',
  '/w/acme/settings',
  '/w/acme/files/x/y',
  '/abs/1',
  '/nothing/here',
  '/w',
  '/users//new',
  '/docs//a',
  '//users/new',
  '/w/acme//',
];

const shape = (
  matches: { route: { id?: string }; params: object; pathname: string; pathnameBase: string }[] | null | undefined,
) =>
  matches?.map((m) => ({
    id: m.route.id,
    params: { ...m.params },
    pathname: m.pathname,
    pathnameBase: m.pathnameBase,
  })) ?? null;

describe('route table', () => {
  it('matches every URL as React Router does: route ids, params, pathnames and bases', () => {
    const ours = tree();
    for (const url of urls) asReactRouter(`tree ${url}`, shape(matchRoutes(ours, url)));
  });

  it('matches under a basename as React Router does, and nothing outside it', () => {
    const ours = tree();
    for (const basename of ['/app', '/app/'])
      for (const url of ['/app', '/app/', '/APP/users/1', '/app/w/a/settings', '/application', '/', '/users/1'])
        asReactRouter(`basename ${basename} ${url}`, shape(matchRoutes(ours, url, basename)));
    expect(stripBasename('/app', '/app')).toBe('/');
    expect(stripBasename('/x', '/')).toBe('/x');
    expect(stripBasename('/apps', '/app')).toBeUndefined();
  });

  it('ranks optional segments against their siblings as React Router does', () => {
    const trees: RouteObject[][] = [
      [
        {
          path: '/',
          children: [
            { id: 'about', path: 'about' },
            { id: 'lang-about', path: ':lang?/about' },
          ],
        },
      ],
      [
        {
          path: '/',
          children: [
            { id: 'lang-about', path: ':lang?/about' },
            { id: 'about', path: 'about' },
          ],
        },
      ],
      [
        {
          path: '/',
          children: [
            { id: 'opt', path: 'w/:id?' },
            { id: 'slug', path: 'w/:slug' },
          ],
        },
      ],
      [
        {
          path: '/',
          children: [
            { id: 'slug', path: 'w/:slug' },
            { id: 'opt', path: 'w/:id?' },
          ],
        },
      ],
      [
        {
          path: '/',
          children: [
            { id: 'a', path: 'a?/b?/c' },
            { id: 'n', path: ':x/c' },
            { id: 's', path: '*' },
          ],
        },
      ],
      [
        {
          id: 'l',
          path: ':lang?',
          children: [
            { id: 'i', index: true },
            { id: 'p', path: 'p' },
            { id: 'q', path: ':q' },
          ],
        },
        { id: 'all', path: '*' },
      ],
    ];
    for (const routes of trees)
      for (const url of [
        '/',
        '/about',
        '/fr/about',
        '/w',
        '/w/5',
        '/a/b/c',
        '/b/c',
        '/c',
        '/x/c',
        '/fr',
        '/fr/p',
        '/p',
        '/fr/x',
        '/x/y/z',
      ])
        asReactRouter(`ranking ${trees.indexOf(routes)} ${url}`, shape(matchRoutes(routes, url)));
  });

  it('numbers routes without ids by their position, as React Router does', () => {
    const routes: RouteObject[] = [
      { path: '/', children: [{ index: true }, { path: 'a', children: [{ path: 'b' }] }] },
    ];
    const table = createRouteTable(routes);
    expect([...table.byId.keys()]).toEqual(['0', '0-0', '0-1', '0-1-0']);
    expect(matchRoutes(table, '/a/b')?.map((m) => m.route.id)).toEqual(['0', '0-1', '0-1-0']);
  });

  it('gives the server and the browser the same ids for the same tree', () => {
    const server = createRouteTable(tree());
    const browser = createRouteTable(tree());
    expect([...server.byId.keys()]).toEqual([...browser.byId.keys()]);
  });

  specTest(
    'ranks a static segment over a dynamic one whatever the registration order',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'route-graph',
      check: 'the-route-graph-does-not-depend-on-the-registration-order',
    },
    () => {
      const a: RouteObject[] = [
        {
          path: '/',
          children: [
            { id: 'dyn', path: ':id' },
            { id: 'static', path: 'new' },
          ],
        },
      ];
      const b: RouteObject[] = [
        {
          path: '/',
          children: [
            { id: 'static', path: 'new' },
            { id: 'dyn', path: ':id' },
          ],
        },
      ];
      expect(matchRoutes(a, '/new')?.at(-1)?.route.id).toBe('static');
      expect(matchRoutes(b, '/new')?.at(-1)?.route.id).toBe('static');
      expect(matchRoutes(a, '/x')?.at(-1)?.route.id).toBe('dyn');
    },
  );

  it('refuses two routes with one id and an index route with children', () => {
    expect(() =>
      createRouteTable([
        { id: 'a', path: '/' },
        { id: 'a', path: '/b' },
      ]),
    ).toThrow('share the id');
    expect(() => createRouteTable([{ index: true, children: [{ path: 'x' }] }])).toThrow('cannot have children');
  });

  it('matches the path aliases of a locale tree beside their source routes', () => {
    // The generated routes, in the type the package exports and `localeRoutes` takes.
    const routes: PageRouteObject[] = [
      {
        id: 'root-layout',
        path: '/',
        children: [
          { id: 'about-page', path: 'about' },
          { id: 'index-page', index: true },
        ],
      },
    ];
    const settings = { paths: { fr: { '/about': '/a-propos' } } } as unknown as Parameters<typeof localeRoutes>[1];
    const fr = localeRoutes(routes, settings, 'fr');
    expect(matchRoutes(fr, '/a-propos')?.map((m) => m.route.id)).toEqual(['root-layout', 'about-page@fr']);
    expect(matchRoutes(fr, '/about')?.map((m) => m.route.id)).toEqual(['root-layout', 'about-page']);
  });

  it('compiles a tree once and accepts a compiled table', () => {
    const routes = tree();
    const table = tableOf(routes);
    expect(tableOf(routes)).toBe(table);
    expect(tableOf(table)).toBe(table);
    expect(matchRoutes(routes, { pathname: '/users/1' })?.length).toBe(2);
    expect(matchRoutes(routes, '/users/1?x=1#h')?.at(-1)?.params).toEqual({ id: '1' });
  });

  it('matches a whole pathname against a single pattern with the params React Router reads', () => {
    const cases: [string | { path: string; caseSensitive?: boolean }, string][] = [
      ['/w/:id', '/w/a%20b'],
      ['/w/:id', '/w'],
      [{ path: '/W', caseSensitive: true }, '/w'],
      ['/w/:id?', '/w'],
      ['/w/:id', '/w/1/'],
      ['/docs/*', '/docs/a/b'],
    ];
    for (const [pattern, pathname] of cases)
      asReactRouter(`matchPath ${JSON.stringify(pattern)} ${pathname}`, matchPath(pattern, pathname)?.params ?? null);
    expect(parseSegments('/a/:b?/c?/*')).toEqual([
      [0, 'a', false],
      [2, 'b'],
      [4, 'c', false],
      [3, '*'],
    ]);
  });

  it('tells a router page from a path the server owns', () => {
    const routes = tree();
    const leaf = (url: string): RouteMatch[] | undefined => matchRoutes(routes, url);
    expect(rendersPage(leaf('/users/1'))).toBe(true);
    expect(rendersPage(leaf('/nothing/here'))).toBe(false);
    expect(rendersPage(undefined)).toBe(false);
    const catchAll: RouteObject[] = [{ id: 'root-layout', path: '/', children: [{ id: 'all-page', path: '*' }] }];
    expect(rendersPage(matchRoutes(catchAll, '/x'))).toBe(true);
  });
});

/** Whether two types are the same type, each assignable to the other. */
type Same<A, B> = [A] extends [B] ? ([B] extends [A] ? true : false) : false;

describe('the route type', () => {
  it('is one type for the generated route table, the core and the API', () => {
    // The core reads the public route type: an application's routes reach the core unconverted.
    const one: Same<RouteObject, PageRouteObject> = true;
    const compiled: Same<RouteMatch['route'], PageRouteObject & { id: string }> = true;
    expect([one, compiled]).toEqual([true, true]);
  });
});
