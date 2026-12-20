import { describe, expect, it } from 'bun:test';
import {
  canonicalizeHttpRoutes,
  type GeneratedHttpRoute,
  type HttpRoute,
  parseAndValidateHttpRoutes,
  serializeCanonicalHttpRoutes,
} from '@putnami/application/http-routes';
import { specTest } from '@putnami/runtime/spectest';
import { buildWebAssetHttpRoutes, buildWebPageHttpRoutes } from '../../src/ssr/http-routes';

/**
 * Stamp project identity as writeHttpRoutesFragment does, serialize the
 * canonical putnami.http-routes.v1 bytes, and return the routes the strict
 * parser reads back from those bytes.
 */
function committedRoutes(routes: readonly GeneratedHttpRoute[]): HttpRoute[] {
  const canonical = canonicalizeHttpRoutes(
    routes.map((route) => ({ ...route, provenance: { project: 'example/web', ...route.provenance } })),
  );
  expect(canonical.diagnostics).toEqual([]);
  if (!canonical.manifest) throw new Error('no canonical inventory');
  const serialized = serializeCanonicalHttpRoutes({ routes: canonical.manifest.routes });
  if (serialized.text === undefined) throw new Error('no canonical bytes');
  const parsed = parseAndValidateHttpRoutes(serialized.text);
  expect(parsed.diagnostics).toEqual([]);
  if (!parsed.manifest) throw new Error('the strict parser rejected the canonical bytes');
  return parsed.manifest.routes;
}

/**
 * The page and action rule of protocols/http-routes: a file-route with GET and
 * HEAD is a page, a file-route with POST at the same match and path as a page
 * is its action, and page files are the distinct evidence paths of pages.
 */
function classify(routes: readonly HttpRoute[]) {
  const key = (route: HttpRoute) => `${route.match} ${route.path}`;
  const fileRoutes = routes.filter((route) => route.provenance.sourceKind === 'file-route');
  const pages = fileRoutes.filter((route) => route.methods.join(',') === 'GET,HEAD');
  const pageKeys = new Set(pages.map(key));
  const actions = fileRoutes.filter((route) => route.methods.join(',') === 'POST' && pageKeys.has(key(route)));
  return { pages, actions, pageFiles: new Set(pages.map((route) => route.provenance.evidencePath)) };
}

describe('web HTTP route generation', () => {
  it('emits parameterized pages and actions with file provenance', () => {
    const routes = buildWebPageHttpRoutes([
      {
        route: '/blog/:slug',
        evidencePath: 'src/app/blog/[slug]/page.tsx',
        hasAction: true,
      },
    ]);

    expect(routes).toEqual([
      expect.objectContaining({ match: 'template', path: '/blog/{slug}', methods: ['GET', 'HEAD'] }),
      expect.objectContaining({
        match: 'template',
        path: '/blog/{slug}',
        methods: ['POST'],
        provenance: expect.objectContaining({ evidencePath: 'src/app/blog/[slug]/action.ts' }),
      }),
    ]);
  });

  it('writes slash-separated page and action provenance from a Windows-separated scan path', () => {
    const routes = buildWebPageHttpRoutes([
      { route: '/users', evidencePath: 'src\\app\\users\\page.tsx', hasAction: true },
    ]);

    expect(routes.map((route) => route.provenance?.evidencePath)).toEqual([
      'src/app/users/page.tsx',
      'src/app/users/action.ts',
    ]);
  });

  it('names no evidence for a page of a pages folder outside the project, and the inventory admits it', () => {
    const routes = buildWebPageHttpRoutes([
      { route: '/items', evidencePath: '../../lib/src/app/items/page.tsx', hasAction: true },
    ]);

    expect(routes.map((route) => route.provenance)).toEqual([
      { package: '@putnami/web', sourceKind: 'file-route' },
      { package: '@putnami/web', sourceKind: 'file-route' },
    ]);
    expect(committedRoutes(routes).map((route) => route.path)).toEqual(['/items', '/items']);
  });

  it('expands a finite static catch-all into deterministic exact routes', () => {
    const routes = buildWebPageHttpRoutes([
      {
        route: '/docs/*',
        evidencePath: 'src/app/docs/[...page]/page.tsx',
        hasAction: false,
        expandedPaths: ['/docs/reference/config', '/docs/getting-started', '/docs/getting-started'],
      },
    ]);

    expect(routes).toEqual([
      expect.objectContaining({ match: 'exact', path: '/docs/getting-started', methods: ['GET', 'HEAD'] }),
      expect.objectContaining({ match: 'exact', path: '/docs/reference/config', methods: ['GET', 'HEAD'] }),
    ]);
  });

  specTest(
    'lists a catch-all page without paths as a named catch-all route, its action too',
    {
      feature: 'typescript/web-catch-all-pages',
      requirement: 'dynamic-catch-all-listed',
      check: 'a-catch-all-page-without-paths-is-listed-as-a-named-catch-all',
    },
    () => {
      const routes = committedRoutes(
        buildWebPageHttpRoutes([
          { route: '/share/:slug/*', evidencePath: 'src/app/share/[slug]/[[...path]]/page.tsx', hasAction: true },
          // The optional catch-all's folder URL, which generation lists beside it.
          { route: '/share/:slug', evidencePath: 'src/app/share/[slug]/[[...path]]/page.tsx', hasAction: true },
          // A locale's copy of the same page.
          {
            route: '/fr/share/:slug/*',
            evidencePath: 'src\\app\\share\\[slug]\\[[...path]]\\page.tsx',
            hasAction: false,
          },
          { route: '/docs/*', evidencePath: 'src/app/docs/[...page]/page.tsx', hasAction: false, expandedPaths: [] },
          { route: '/*', evidencePath: 'src/app/[...rest]/page.tsx', hasAction: false },
        ]),
      );
      expect(routes.map((route) => [route.match, route.path, route.methods.join(',')]).sort()).toEqual(
        [
          ['template', '/share/{slug}/{path...}', 'GET,HEAD'],
          ['template', '/share/{slug}/{path...}', 'POST'],
          ['template', '/share/{slug}', 'GET,HEAD'],
          ['template', '/share/{slug}', 'POST'],
          ['template', '/fr/share/{slug}/{path...}', 'GET,HEAD'],
          ['template', '/docs/{page...}', 'GET,HEAD'],
          ['template', '/{rest...}', 'GET,HEAD'],
        ].sort(),
      );
    },
  );

  it('refuses a page below a catch-all folder, and a catch-all name that is not an identifier, naming the page', () => {
    expect(() =>
      buildWebPageHttpRoutes([{ route: '/*/edit', evidencePath: 'src/app/[...slug]/edit/page.tsx', hasAction: false }]),
    ).toThrow('src/app/[...slug]/edit/page.tsx: a catch-all folder matches the rest of the URL');
    expect(() =>
      buildWebPageHttpRoutes([
        { route: '/blog/*', evidencePath: 'src/app/blog/[...post-slug]/page.tsx', hasAction: false },
      ]),
    ).toThrow(
      "src/app/blog/[...post-slug]/page.tsx: the catch-all name 'post-slug' is not an identifier: rename the folder [...post_slug]",
    );
    expect(() =>
      buildWebPageHttpRoutes([{ route: '/blog/*', evidencePath: 'src/app/blog/[...]/page.tsx', hasAction: false }]),
    ).toThrow('rename the folder [...path]');
    // Whatever its paths prerender.
    expect(() =>
      buildWebPageHttpRoutes([
        {
          route: '/*/edit',
          evidencePath: 'src/app/[...slug]/edit/page.tsx',
          hasAction: false,
          expandedPaths: ['/a/edit'],
        },
      ]),
    ).toThrow('src/app/[...slug]/edit/page.tsx: a catch-all folder matches the rest of the URL');
  });

  it("lists a static optional catch-all's folder URL beside its template in each locale whose paths list none", () => {
    const routes = buildWebPageHttpRoutes([
      {
        route: '/docs/*',
        evidencePath: 'src/app/docs/[[...page]]/page.tsx',
        hasAction: false,
        folderIndex: true,
        expandedPaths: ['/docs', '/docs/intro'],
      },
      { route: '/fr/docs/*', evidencePath: 'src/app/docs/[[...page]]/page.tsx', hasAction: false, folderIndex: true },
    ]);
    expect(routes.map((route) => route.path)).toEqual(['/docs', '/docs/intro', '/fr/docs/{page...}', '/fr/docs']);
  });

  specTest(
    'commits a page and its action as one GET,HEAD and one POST file-route at the same path',
    {
      feature: 'http-routes/route-inventory-contract',
      requirement: 'producers-emit-valid-inventories',
      check: 'the-web-routes-pass-the-strict-parser',
    },
    () => {
      const routes = committedRoutes([
        ...buildWebPageHttpRoutes([
          { route: '/', evidencePath: 'src/app/page.tsx', hasAction: false },
          { route: '/blog/:slug', evidencePath: 'src/app/blog/[slug]/page.tsx', hasAction: true },
        ]),
        ...buildWebAssetHttpRoutes('public', ['/react/hydrate.ABC123.js']),
      ]);

      const blog = routes.filter((route) => route.path === '/blog/{slug}');
      expect(blog).toEqual([
        expect.objectContaining({
          match: 'template',
          methods: ['GET', 'HEAD'],
          provenance: expect.objectContaining({
            sourceKind: 'file-route',
            evidencePath: 'src/app/blog/[slug]/page.tsx',
          }),
        }),
        expect.objectContaining({
          match: 'template',
          methods: ['POST'],
          provenance: expect.objectContaining({
            sourceKind: 'file-route',
            evidencePath: 'src/app/blog/[slug]/action.ts',
          }),
        }),
      ]);

      const { pages, actions, pageFiles } = classify(routes);
      expect(pages.map((route) => route.path)).toEqual(['/', '/blog/{slug}']);
      expect(actions.map((route) => [route.path, route.provenance.evidencePath])).toEqual([
        ['/blog/{slug}', 'src/app/blog/[slug]/action.ts'],
      ]);
      expect([...pageFiles]).toEqual(['src/app/page.tsx', 'src/app/blog/[slug]/page.tsx']);
      // The hashed-asset prefix serves GET and HEAD too, and is no page.
      expect(routes).toContainEqual(
        expect.objectContaining({
          match: 'prefix',
          path: '/react/',
          methods: ['GET', 'HEAD'],
          provenance: expect.objectContaining({ sourceKind: 'static-mount' }),
        }),
      );
    },
  );

  specTest(
    'counts one page file for every route a static expansion produces',
    {
      feature: 'http-routes/route-inventory-contract',
      requirement: 'producers-emit-valid-inventories',
      check: 'the-web-routes-pass-the-strict-parser',
    },
    () => {
      const routes = committedRoutes(
        buildWebPageHttpRoutes([
          {
            route: '/docs/*',
            evidencePath: 'src/app/docs/[...page]/page.tsx',
            hasAction: true,
            expandedPaths: ['/docs/getting-started', '/docs/reference/config', '/docs/reference/cli'],
          },
        ]),
      );

      const { pages, actions, pageFiles } = classify(routes);
      expect(pages.map((route) => route.path)).toEqual([
        '/docs/getting-started',
        '/docs/reference/cli',
        '/docs/reference/config',
      ]);
      expect(pageFiles).toEqual(new Set(['src/app/docs/[...page]/page.tsx']));
      expect(actions.map((route) => route.path)).toEqual(pages.map((route) => route.path));
      expect(new Set(actions.map((route) => route.provenance.evidencePath))).toEqual(
        new Set(['src/app/docs/[...page]/action.ts']),
      );
    },
  );

  it('collapses hashed build assets to bounded prefixes', () => {
    expect(buildWebAssetHttpRoutes('public', ['/react/hydrate.ABC123.js', '/react/chunk.DEF456.js'])).toEqual([
      expect.objectContaining({
        match: 'prefix',
        path: '/react/',
        methods: ['GET', 'HEAD'],
        provenance: expect.objectContaining({ sourceKind: 'static-mount', evidencePath: '.gen/public/react' }),
      }),
    ]);
  });
});
