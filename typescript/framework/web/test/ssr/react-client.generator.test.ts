import { afterAll, beforeEach, describe, expect, it, mock } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import type { RouteObject } from '../../src/shared/router.types';
import { createMemoryRouter } from '../utils/memory-router';

const realUtils = { ...(await import('@putnami/utils')) };
// The development entry writes files under the project root: a directory of its own.
const projectRoot = mkdtempSync(join(tmpdir(), 'react-client-generator-'));
const mockAppend = mock();
const mockAppendHead = mock();
const mockAddImportModule = mock((file: string) => `mod_${file.replace(/[^\w]/g, '_')}`);
const mockWrite = mock();
const mockFileExists = mock((_path: string) => false);

mock.module('@putnami/utils', () => ({
  fileExists: mockFileExists,
  GeneratorHelper: class {
    constructor(public fileName: string) {}

    normalizeImport(file: string) {
      let moduleSource = file.replace(/\.(ts|tsx|js|jsx)$/, '');
      if (moduleSource.charAt(0) === '/') {
        moduleSource = `.${moduleSource}`;
      } else if (moduleSource.charAt(0) !== '.') {
        moduleSource = `./${moduleSource}`;
      }
      return moduleSource;
    }

    appendHead(line: string) {
      mockAppendHead(line);
      return this;
    }

    append(line: string) {
      mockAppend(line);
      return this;
    }

    addImportModule(file: string, _relativeTo = '') {
      return mockAddImportModule(file);
    }

    write() {
      mockWrite(this.fileName);
      return this.fileName;
    }
  },
  getDirectoryName: (path: string) => path.split('/').slice(0, -1).join('/'),
  getProjectRoot: () => projectRoot,
  joinPath: (...parts: string[]) =>
    parts
      .filter(Boolean)
      .join('/')
      .replace(/\/\.\//g, '/')
      .replace(/\/+/g, '/'),
  joinPosixPath: realUtils.joinPosixPath,
  relativePath: (_from: string, to: string) => to,
  toPosixPath: realUtils.toPosixPath,
}));

const { ReactClientGenerator } = await import('../../src/ssr/generator/react-client.generator');
const { exportedNames, interfaceKeys } = await import('../utils/package-api');

type Generator = InstanceType<typeof ReactClientGenerator>;

/** Addresses the generated `actionHandler` was posted to. */
const posted: string[] = [];

/**
 * Evaluate the routes a generator writes, with the route components left out
 * and `actionHandler` recording the address it was posted to.
 */
function generatedRoutes(generator: Generator): RouteObject[] {
  mockAppend.mockReset();
  generator.write();
  const source = mockAppend.mock.calls
    .map(([line]) => String(line))
    .filter((line) => !/^\s*(lazy|fromModule|errorElement):/.test(line))
    .filter((line) => !line.startsWith('hydratePage('))
    .join('\n');
  const code = new Bun.Transpiler({ loader: 'ts' }).transformSync(`${source}\nreturn routes;`);
  const actionHandler = async ({ request }: { request: Request }) => {
    posted.push(new URL(request.url).pathname);
    return { ok: true };
  };
  return new Function('actionHandler', 'routeLoaderHandler', code)(actionHandler, () => () => null) as RouteObject[];
}

/**
 * Submit a fetcher post through the routes, as `useFetcher().submit` does,
 * and answer the address the action saw, or the status of the error.
 */
async function submit(routes: RouteObject[], href: string): Promise<{ posted?: string; status?: number }> {
  posted.length = 0;
  const router = createMemoryRouter(routes, { initialEntries: [href.split('?')[0] ?? '/'] });
  const settled = new Promise<void>((resolve) => {
    const unsubscribe = router.subscribe((state) => {
      if (state.fetchers.get('submit')?.state === 'idle' || Object.keys(state.errors ?? {}).length > 0) {
        unsubscribe();
        resolve();
      }
    });
  });
  const leaf = router.state.matches.at(-1)?.route.id ?? 'root';
  await router.fetch('submit', leaf, href, { formMethod: 'post', formData: new FormData() });
  await settled;
  const error = Object.values(router.state.errors ?? {})[0] as { status?: number } | undefined;
  router.dispose();
  return { posted: posted[0], status: error?.status };
}

describe('ReactClientGenerator', () => {
  afterAll(() => {
    mock.module('@putnami/utils', () => realUtils);
    rmSync(projectRoot, { recursive: true, force: true });
  });

  beforeEach(() => {
    mockAppend.mockReset();
    mockAppendHead.mockReset();
    mockAddImportModule.mockReset();
    mockAddImportModule.mockImplementation((file: string) => `mod_${file.replace(/[^\w]/g, '_')}`);
    mockWrite.mockReset();
    mockFileExists.mockReset();
    mockFileExists.mockReturnValue(false);
  });

  it('initializes with a root route', () => {
    const generator = new ReactClientGenerator('/client.tsx', './src/app', '/scanned');
    expect(generator.root).toEqual({ path: '/', id: 'root' });
  });

  it('adds layouts and nested layouts to the route tree', () => {
    const generator = new ReactClientGenerator('/client.tsx', './src/app', '/scanned');

    generator.addLayout('dashboard/layout.tsx');
    generator.addLayout('dashboard/settings/layout.tsx');

    expect(generator.root.children?.[0]?.path).toBe('dashboard');
    expect(generator.root.children?.[0]?.children?.[0]?.path).toBe('settings');
  });

  it('nests a page inside a layout whose parent path has no layout', () => {
    const generator = new ReactClientGenerator('/client.tsx', './src/app', '/scanned');

    generator.addLayout('w/[workspace]/layout.tsx');
    generator.addPage('w/[workspace]/settings/page.tsx');

    const w = generator.root.children?.[0];
    const workspace = w?.children?.[0];
    expect(generator.root.children).toHaveLength(1);
    expect({ path: w?.path, id: w?.id }).toEqual({ path: 'w', id: 'root-w' });
    expect({ path: workspace?.path, id: workspace?.id }).toEqual({ path: ':workspace', id: 'root-w-workspace-layout' });
    expect(workspace?.children?.map((c) => ({ path: c.path, id: c.id }))).toEqual([
      { path: 'settings', id: 'root-w-workspace-settings-page' },
    ]);
  });

  it('moves an existing page under a layout and wires the layout loader', () => {
    mockFileExists.mockImplementation((path: string) => path.endsWith('/dashboard/layout.loader.ts'));
    const generator = new ReactClientGenerator('/client.tsx', './src/app', '/scanned');

    generator.addPage('dashboard/page.tsx');
    generator.addLayout('dashboard/layout.tsx');

    const dashboardNode = generator.root.children?.find((child) => child.path === 'dashboard');
    const indexChild = dashboardNode?.children?.find((child) => child.path === '');

    // The layout loads through the route data endpoint, by the id written with it.
    expect(dashboardNode?.loader).toBe('routeLoaderHandler');
    // A page without loader.ts has no loader, as when the layout registers first.
    expect(indexChild?.id).toBe('root-dashboard-page');
    expect(indexChild?.loader).toBeUndefined();
  });

  it('adds pages with colocated loader and action handlers', () => {
    mockFileExists.mockImplementation(
      (path: string) => path.endsWith('/tasks/loader.ts') || path.endsWith('/tasks/action.ts'),
    );
    const generator = new ReactClientGenerator('/client.tsx', './src/app', '/scanned');

    generator.addPage('tasks/page.tsx');

    const pageNode = generator.root.children?.find((child) => child.path === 'tasks');
    expect(pageNode?.loader).toBe('routeLoaderHandler');
    expect(pageNode?.action).toBe('/tasks/action.ts');
  });

  it('supports route prefixes, errors, not-found routes, and route groups', () => {
    const generator = new ReactClientGenerator('/client.tsx', './src/app', '/scanned');

    generator.addPage('page.tsx', { routePrefix: '/projects' });
    generator.addLayout('admin/layout.tsx');
    generator.addError('admin/error.tsx');
    generator.addNotFound('admin/not-found.tsx');
    generator.addPage('(auth)/login/page.tsx');

    expect(generator.root.children?.find((child) => child.path === 'projects')).toBeDefined();
    expect(generator.root.children?.find((child) => child.path === 'login')).toBeDefined();
    const adminNode = generator.root.children?.find((child) => child.path === 'admin');
    expect(adminNode?.error).toBe('admin/error.tsx');
    expect(adminNode?.children?.some((child) => child.path === '*')).toBe(true);
  });

  it('writes imports, lazy routes, loaders, actions, and not-found error boundaries', () => {
    mockFileExists.mockImplementation(
      (path: string) =>
        path.endsWith('/dashboard/layout.loader.ts') ||
        path.endsWith('/dashboard/loader.ts') ||
        path.endsWith('/dashboard/action.ts'),
    );
    const generator = new ReactClientGenerator('/client.tsx', './src/app', '/scanned');

    generator.addLayout('dashboard/layout.tsx');
    generator.addPage('dashboard/page.tsx');
    generator.addError('dashboard/error.tsx');
    generator.addNotFound('dashboard/not-found.tsx');
    generator.write();

    expect(
      mockAppend.mock.calls.some(([line]) => String(line).includes("lazy: () => import('src/app/dashboard/layout')")),
    ).toBe(true);
    expect(
      mockAppend.mock.calls.some(([line]) =>
        String(line).includes('loader: routeLoaderHandler("root-dashboard-layout")'),
      ),
    ).toBe(true);
    expect(
      mockAppend.mock.calls.some(([line]) =>
        String(line).includes('loader: routeLoaderHandler("root-dashboard-page")'),
      ),
    ).toBe(true);
    expect(mockAppend.mock.calls.some(([line]) => String(line).includes('action: actionHandler'))).toBe(true);
    expect(mockAppend.mock.calls.some(([line]) => String(line).includes('NotFoundErrorBoundary'))).toBe(true);
    expect(mockWrite).toHaveBeenCalledWith('/client.tsx');
  });

  it('renders a page through the page boundary, and a layout or a not-found page as a plain component', () => {
    const generator = new ReactClientGenerator('/client.tsx', './src/app', '/scanned');

    // The dashboard page is added before its layout, so the layout moves it.
    generator.addPage('dashboard/page.tsx');
    generator.addLayout('dashboard/layout.tsx');
    generator.addPage('dashboard/settings/page.tsx');
    generator.addNotFound('dashboard/not-found.tsx');
    generator.write();

    // A route's lazy line names the function that reads its module, declared in the head.
    const lazyLine = (file: string) => {
      const lazy = mockAppend.mock.calls
        .map(([line]) => String(line))
        .find((line) => line.includes(`import('src/app/${file}')`));
      const name = /\.then\((\w+)\)/.exec(lazy ?? '')?.[1];
      return mockAppendHead.mock.calls.map(([line]) => String(line)).find((line) => line.startsWith(`const ${name} =`));
    };
    const pageElement = 'element: createPageElement(d?.component ?? d)';
    const plainComponent = 'Component: d?.component ?? d';

    expect(lazyLine('dashboard/page')).toContain(pageElement);
    expect(lazyLine('dashboard/settings/page')).toContain(pageElement);
    expect(lazyLine('dashboard/layout')).toContain(plainComponent);
    expect(lazyLine('dashboard/not-found')).toContain(plainComponent);
    expect(mockAppendHead.mock.calls.some(([line]) => String(line).includes('createPageElement,'))).toBe(true);
  });

  specTest(
    'imports only what the package exports, in the production and the development entry',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'router-api',
      check: 'the-generated-client-imports-only-package-exports',
    },
    () => {
      const exported = {
        '@putnami/web': exportedNames('@putnami/web (browser)'),
        '@putnami/web/dev': exportedNames('@putnami/web/dev'),
      };
      for (const dev of [false, true]) {
        mockAppendHead.mockReset();
        mockAppend.mockReset();
        const generator = new ReactClientGenerator('/client.tsx', './src/app', '/scanned', dev);
        generator.routeStylesheets = true;
        generator.addLayout('layout.tsx');
        generator.addPage('page.tsx');
        generator.write();

        const imported = mockAppendHead.mock.calls.flatMap(([line]) =>
          [...String(line).matchAll(/import\s*\{([^}]*)\}\s*from\s*'(@putnami\/web(?:\/dev)?)'/g)].flatMap(
            ([, names, from]) =>
              (names ?? '')
                .split(',')
                .map((name) => name.replace(/^\s*type\s+/, '').trim())
                .filter(Boolean)
                .map((name) => ({ name, from: from as keyof typeof exported })),
          ),
        );

        expect(imported.length).toBeGreaterThan(0);
        // Every module the head imports is the package's, React Refresh's or the application's own.
        const sources = mockAppendHead.mock.calls.flatMap(([line]) =>
          [...String(line).matchAll(/(?:from|import)\s*['"]([^'"]+)['"]/g)].map(([, from]) => from as string),
        );
        expect(
          sources.filter(
            (from) =>
              !['@putnami/web', '@putnami/web/dev', 'react-refresh/runtime'].includes(from) && !from.startsWith('.'),
          ),
        ).toEqual([]);
        expect(imported.filter(({ name, from }) => !exported[from].includes(name))).toEqual([]);

        // Each field the routes set is one the package's route type declares.
        const keys = interfaceKeys('@putnami/web (browser)', 'RouteObject');
        const written = mockAppend.mock.calls.flatMap(([line]) => {
          const field = /^\s*(\w+):/.exec(String(line))?.[1];
          return field ? [field] : [];
        });
        expect(written.length).toBeGreaterThan(0);
        expect([...new Set(written)].filter((field) => !keys.includes(field))).toEqual([]);
      }
    },
    30_000,
  );

  it('writes forward-slash lazy imports and routes from Windows-separated paths', () => {
    // On Windows the scan and the generated directory carry native separators.
    // A backslash in a specifier is an escape sequence (`\n` in `..\not-found`).
    const generator = new ReactClientGenerator('/client.tsx', '..\\..\\..\\src\\app', '/scanned');

    generator.addPage('page.tsx');
    generator.addPage('blog\\[slug]\\page.tsx');
    generator.addNotFound('not-found.tsx');
    generator.write();

    const lines = mockAppend.mock.calls.map(([line]) => String(line));
    expect(lines.some((line) => line.includes("lazy: () => import('../../../src/app/page')"))).toBe(true);
    expect(lines.some((line) => line.includes("lazy: () => import('../../../src/app/blog/[slug]/page')"))).toBe(true);
    expect(lines.some((line) => line.includes("lazy: () => import('../../../src/app/not-found')"))).toBe(true);
    expect(lines.some((line) => line.includes("path: 'blog/:slug'"))).toBe(true);
    expect(lines.filter((line) => line.includes('\\'))).toEqual([]);
  });

  describe('a route graph built from two scan roots', () => {
    // The layout comes from one scan root, the pages and the action from the
    // other, so either root may register first.
    const layoutRoot = { scannedDir: '/scanned-a', relativeGenDir: './src/a' };
    const pageRoot = { scannedDir: '/scanned-b', relativeGenDir: './src/b' };
    const addLayouts = (g: Generator) => g.addLayout('w/[workspace]/layout.tsx', layoutRoot);
    const addPages = (g: Generator) => {
      g.addPage('w/page.tsx', pageRoot);
      g.addPage('w/[workspace]/page.tsx', pageRoot);
      g.addPage('w/[workspace]/settings/page.tsx', pageRoot);
    };
    const orders = [
      { name: 'the layout root first', add: (g: Generator) => (addLayouts(g), addPages(g)) },
      { name: 'the page root first', add: (g: Generator) => (addPages(g), addLayouts(g)) },
    ];

    type Shape = { path?: string; id?: string; index?: boolean; action?: string; children?: Shape[] };
    // React Router ranks sibling routes by their paths, not by their order.
    const shape = (node: Shape): Shape => ({
      path: node.path,
      id: node.id,
      ...(node.index ? { index: true } : {}),
      ...(node.action ? { action: node.action } : {}),
      ...(node.children?.length
        ? { children: node.children.map(shape).sort((a, b) => String(a.id).localeCompare(String(b.id))) }
        : {}),
    });

    for (const order of orders) {
      specTest(
        `nests each page under its layout at a multi-segment address, with ${order.name}`,
        {
          feature: 'typescript/web-application-delivery',
          requirement: 'route-graph',
          check: 'the-route-graph-does-not-depend-on-the-registration-order',
        },
        async () => {
          mockFileExists.mockImplementation((path: string) => path === '/scanned-b/w/[workspace]/action.ts');
          const generator = new ReactClientGenerator('/client.tsx', './src/app', '/scanned');
          order.add(generator);

          expect(shape(generator.root)).toEqual({
            path: '/',
            id: 'root',
            children: [
              {
                path: 'w',
                id: 'root-w',
                children: [
                  { path: '', id: 'root-w-page', index: true },
                  {
                    path: ':workspace',
                    id: 'root-w-workspace-layout',
                    action: '/w/:workspace/action.ts',
                    children: [
                      { path: '', id: 'root-w-workspace-page', index: true, action: '/w/:workspace/action.ts' },
                      { path: 'settings', id: 'root-w-workspace-settings-page' },
                    ],
                  },
                ],
              },
            ],
          });

          const routes = generatedRoutes(generator);
          const router = createMemoryRouter(routes, { initialEntries: ['/w/42/settings'] });
          expect(router.state.matches.map((m) => m.route.id)).toEqual([
            'root',
            'root-w',
            'root-w-workspace-layout',
            'root-w-workspace-settings-page',
          ]);
          router.dispose();
          expect(await submit(routes, '/w/42')).toEqual({ posted: '/w/42', status: undefined });
          expect(await submit(routes, '/w/42?index')).toEqual({ posted: '/w/42', status: undefined });
        },
      );
    }
  });

  describe('a route group layout', () => {
    const addLayouts = (g: Generator) => {
      g.addLayout('layout.tsx');
      g.addLayout('(chat)/layout.tsx');
    };
    const addPages = (g: Generator) => {
      g.addPage('page.tsx');
      g.addPage('(chat)/chat/page.tsx');
      g.addPage('(chat)/chat/[id]/page.tsx');
      g.addPage('about/page.tsx');
    };
    const orders = [
      { name: 'the layouts first', add: (g: Generator) => (addLayouts(g), addPages(g)) },
      { name: 'the pages first', add: (g: Generator) => (addPages(g), addLayouts(g)) },
    ];

    for (const order of orders) {
      specTest(
        `nests inside the root layout and wraps the pages of its group only, with ${order.name}`,
        {
          feature: 'typescript/web-application-delivery',
          requirement: 'route-graph',
          check: 'a-route-group-layout-nests-inside-the-layouts-above-it',
        },
        () => {
          const generator = new ReactClientGenerator('/client.tsx', './src/app', '/scanned');
          order.add(generator);

          const routes = generatedRoutes(generator);
          const matched = (href: string) => {
            const router = createMemoryRouter(routes, { initialEntries: [href] });
            const ids = router.state.matches.map((m) => m.route.id);
            router.dispose();
            return ids;
          };
          expect(matched('/chat')).toEqual(['root-layout', 'root-(chat)-layout', 'root-(chat)-chat-page']);
          expect(matched('/chat/7')).toEqual(['root-layout', 'root-(chat)-layout', 'root-(chat)-chat-id-page']);
          expect(matched('/about')).toEqual(['root-layout', 'root-about-page']);
          // The group's node has no path: it matches no URL of its own.
          expect(matched('/')).toEqual(['root-layout', 'root-page']);
        },
      );
    }

    it('answers unknown URLs with one catch-all, outside the group layout whose folder declares a not-found page', () => {
      for (const rootFirst of [true, false]) {
        const generator = new ReactClientGenerator('/client.tsx', './src/app', '/scanned');
        generator.addLayout('layout.tsx');
        generator.addLayout('(app)/layout.tsx');
        generator.addPage('(app)/dash/page.tsx');
        if (rootFirst) {
          generator.addNotFound('not-found.tsx');
          generator.addNotFound('(app)/not-found.tsx');
        } else {
          generator.addNotFound('(app)/not-found.tsx');
          generator.addNotFound('not-found.tsx');
        }

        const group = generator.root.children?.find((child) => child.id === 'root-(app)-layout');
        expect(group?.notFound).toBe('(app)/not-found.tsx');
        // The first registered answers the URLs both catch-alls would, as on the server.
        const catchAlls = generator.root.children?.filter((child) => child.id === 'root*-page') ?? [];
        expect({ rootFirst, elements: catchAlls.map((child) => child.element) }).toEqual({
          rootFirst,
          elements: [rootFirst ? 'not-found.tsx' : '(app)/not-found.tsx'],
        });
        const routes = generatedRoutes(generator);
        const router = createMemoryRouter(routes, { initialEntries: ['/zzz'] });
        expect({ rootFirst, ids: router.state.matches.map((m) => m.route.id) }).toEqual({
          rootFirst,
          ids: ['root-layout', 'root*-page'],
        });
        router.dispose();
      }
    });

    it("places the error and not-found pages of a group folder under its folder's layout", () => {
      const generator = new ReactClientGenerator('/client.tsx', './src/app', '/scanned');
      generator.addLayout('layout.tsx');
      generator.addLayout('(app)/dashboard/layout.tsx');
      generator.addError('(app)/dashboard/error.tsx');
      generator.addNotFound('(app)/dashboard/not-found.tsx');
      generator.addPage('(app)/dashboard/page.tsx');
      generator.addPage('about/page.tsx');

      const group = generator.root.children?.find((child) => child.id === 'root-(app)');
      const dashboard = group?.children?.find((child) => child.id === 'root-(app)-dashboard-layout');
      expect(dashboard?.error).toBe('(app)/dashboard/error.tsx');
      expect(dashboard?.notFound).toBe('(app)/dashboard/not-found.tsx');
      expect(generator.root.error).toBeUndefined();

      const routes = generatedRoutes(generator);
      const router = createMemoryRouter(routes, { initialEntries: ['/dashboard/unknown'] });
      expect(router.state.matches.map((m) => m.route.id)).toEqual([
        'root-layout',
        'root-(app)',
        'root-(app)-dashboard-layout',
        'root-(app)-dashboard*-page',
      ]);
      router.dispose();
    });
  });

  describe('a layout that shares its address with a page', () => {
    // Each directory holds layout.tsx, page.tsx and action.ts, and `href` is
    // the address a form in the page posts to. Generation adds a scan root's
    // layouts before its pages, so a page comes first only from another scan
    // root.
    const directories = [
      { name: 'a plain directory', dir: 'n/', href: '/n' },
      { name: 'the root directory', dir: '', href: '/' },
      { name: 'a parameter directory', dir: 'r/[run]/', href: '/r/42' },
    ];
    const orders = [
      {
        name: 'the layout first',
        add: (g: Generator, dir: string) => (g.addLayout(`${dir}layout.tsx`), g.addPage(`${dir}page.tsx`)),
      },
      {
        name: 'the page first',
        add: (g: Generator, dir: string) => (g.addPage(`${dir}page.tsx`), g.addLayout(`${dir}layout.tsx`)),
      },
    ];

    for (const { name, dir, href } of directories) {
      for (const order of orders) {
        specTest(
          `routes a post to ${name} to its page action, with ${order.name}`,
          {
            feature: 'typescript/web-application-delivery',
            requirement: 'route-graph',
            check: 'a-post-to-a-layout-address-reaches-its-index-page-action',
          },
          async () => {
            mockFileExists.mockImplementation((path: string) => path.endsWith(`/scanned/${dir}action.ts`));
            const generator = new ReactClientGenerator('/client.tsx', './src/app', '/scanned');
            order.add(generator, dir);

            const routes = generatedRoutes(generator);
            expect(await submit(routes, href)).toEqual({ posted: href, status: undefined });
            expect(await submit(routes, `${href}?index`)).toEqual({ posted: href, status: undefined });
          },
        );
      }

      specTest(
        `answers 405 to a post to ${name} whose page has no action`,
        {
          feature: 'typescript/web-application-delivery',
          requirement: 'route-graph',
          check: 'a-layout-without-an-index-page-action-answers-405',
        },
        async () => {
          for (const order of orders) {
            const generator = new ReactClientGenerator('/client.tsx', './src/app', '/scanned');
            order.add(generator, dir);

            const routes = generatedRoutes(generator);
            expect(await submit(routes, href)).toEqual({ posted: undefined, status: 405 });
            expect(await submit(routes, `${href}?index`)).toEqual({ posted: undefined, status: 405 });
          }
        },
      );
    }

    it('gives the layout its index page action in both registration orders, and no other page action', () => {
      mockFileExists.mockImplementation((path: string) => path.endsWith('/action.ts'));
      for (const order of orders) {
        const generator = new ReactClientGenerator('/client.tsx', './src/app', '/scanned');
        order.add(generator, 'n/');
        generator.addPage('n/settings/page.tsx');

        const layout = generator.root.children?.find((child) => child.path === 'n');
        const index = layout?.children?.find((child) => child.index === true);
        const settings = layout?.children?.find((child) => child.path === 'settings');
        expect(layout?.action).toBe('/n/action.ts');
        expect(index?.action).toBe('/n/action.ts');
        expect(settings?.action).toBe('/n/settings/action.ts');
      }
    });
  });
});
