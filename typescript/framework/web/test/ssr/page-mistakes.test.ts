import { afterEach, describe, expect, it, mock } from 'bun:test';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { formatMistake, mistakeOf } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
// putnami:allow-import white-box: reads the source module, not the package entry
import { runInContext } from '../../../runtime/src/context/context.utils';
import { assertPageExport, misnamedReactRouteFiles, PageWithoutExportError } from '../../src/ssr/page-mistakes';
import { ReactApplication } from '../../src/ssr/react-application';
import { resolvePageComponent } from '../../src/ssr/route-module.utils';

const check = (name: string) => ({
  feature: 'typescript/web-application-delivery',
  requirement: 'page-mistakes-name-their-fix',
  check: name,
});
const ROUTING_DOCS = 'https://putnami.dev/docs/frameworks/typescript/react-routing#route-files';

const originalProjectRoot = process.env['PUTNAMI_PROJECT_ROOT'];
const tempDirs: string[] = [];

afterEach(() => {
  if (originalProjectRoot === undefined) delete process.env['PUTNAMI_PROJECT_ROOT'];
  else process.env['PUTNAMI_PROJECT_ROOT'] = originalProjectRoot;
  while (tempDirs.length > 0) rmSync(tempDirs.pop()!, { recursive: true, force: true });
});

function project(files: Record<string, string>): string {
  const root = mkdtempSync(join(tmpdir(), 'putnami-page-mistakes-'));
  tempDirs.push(root);
  process.env['PUTNAMI_PROJECT_ROOT'] = root;
  for (const [file, content] of Object.entries(files)) {
    mkdirSync(join(root, file, '..'), { recursive: true });
    writeFileSync(join(root, file), content);
  }
  return root;
}

function thrown(run: () => unknown): unknown {
  try {
    run();
  } catch (error) {
    return error;
  }
  return undefined;
}

describe('a misnamed React route file', () => {
  specTest(
    'generation warns once on route files with another extension, naming each file, its name and the page',
    check('a-misnamed-page-file-names-its-fix-and-page'),
    async () => {
      const root = project({
        'src/app/users/page.ts': 'export default function Users() {\n  return <main>Users</main>;\n}\n',
        'src/app/loader.tsx': 'export default {};\n',
        'src/app/page.tsx': '',
      });
      const mistake = misnamedReactRouteFiles([join(root, 'src/app')]);
      expect(mistake?.message).toContain('src/app/loader.tsx is not a route file name');
      expect(formatMistake(mistake!)).toContain('Fix: rename it to src/app/loader.ts');
      expect(mistake).toMatchObject({
        code: 'web.misnamed-route-file',
        docs: ROUTING_DOCS,
        also: [{ file: 'src/app/users/page.ts', fix: 'rename it to src/app/users/page.tsx' }],
      });
    },
  );

  it('reads a parameter written as a file that exports a component', async () => {
    const root = project({
      'src/app/users/[id].tsx': "import { page } from '@putnami/web';\nexport default page(() => null);\n",
    });
    expect(misnamedReactRouteFiles([join(root, 'src/app')])).toMatchObject({
      file: 'src/app/users/[id].tsx',
      fix: 'rename it to src/app/users/[id]/page.tsx',
    });
  });

  specTest(
    'a component or helper with a route-like name is left alone',
    check('a-component-with-a-route-like-name-is-left-alone'),
    async () => {
      const root = project({
        'src/app/components/Page.tsx': 'export default function Page() { return null; }\n',
        'src/app/components/loader.tsx': 'export default function Loader() { return null; }\n',
        'src/app/components/action.tsx': 'export function Action() { return null; }\n',
        'src/app/lib/page.ts':
          "// from 'react'\nexport const paginate = <T,>(items: T[], n: number) => items.slice(0, n);\n",
        'src/app/theme/layout.ts': 'export const columns = <number>12;\n',
        'src/app/hooks/layout.ts':
          "import { useLayoutEffect } from 'react';\nexport function useLayout() { useLayoutEffect(() => {}); }\n",
        'src/app/users/[id].ts':
          "import { useParams } from '@putnami/web';\nexport const useId = () => useParams().id;\n",
        'src/app/users/error.ts': 'export default function format() { return ""; }\n',
        'src/app/users/card.island.tsx': '',
        'src/app/home/page.tsx': '',
        'src/app/home/page.ts': 'export default () => <main />;\n',
      });
      expect(misnamedReactRouteFiles([join(root, 'src/app')])).toBeUndefined();
    },
  );
});

describe('a page without export', () => {
  specTest(
    'generation fails on a page that exports only a named component, naming the export to write and the page',
    check('a-page-without-export-names-its-fix-and-page'),
    async () => {
      const root = project({ 'src/app/users/page.tsx': 'export function UsersPage() { return null; }\n' });
      const error = await assertPageExport(join(root, 'src/app/users/page.tsx'), 'src/app/users/page.tsx').then(
        () => undefined,
        (e: unknown) => e,
      );
      expect(error).toBeInstanceOf(PageWithoutExportError);
      const message = (error as Error).message;
      expect(message).toContain('src/app/users/page.tsx exports no page component');
      expect(message).toContain('it exports UsersPage');
      expect(message).toContain('Fix: export the component as the default export: `export default UsersPage;`');
      expect(message).toContain(`Docs: ${ROUTING_DOCS}`);
      expect(mistakeOf(error)).toMatchObject({ code: 'web.page-without-export', file: 'src/app/users/page.tsx' });
    },
  );

  it('accepts a default or a page export, and leaves a module that fails to import to the build', async () => {
    const root = project({
      'src/app/a/page.tsx': 'export default function A() { return null; }\n',
      'src/app/b/page.tsx': 'export const page = () => null;\n',
      'src/app/c/page.tsx': 'throw new Error("boom");\n',
    });
    for (const name of ['a', 'b', 'c']) {
      await expect(assertPageExport(join(root, `src/app/${name}/page.tsx`), name)).resolves.toBeUndefined();
    }
    expect(mistakeOf(thrown(() => resolvePageComponent({} as never)))?.fix).toContain('export default page(Component)');
  });

  specTest(
    'a page module without export reaching the server fails its first render with the fix',
    check('a-page-module-without-export-fails-its-first-render-with-the-fix'),
    async () => {
      const httpPluginMock = { get: mock(), post: mock() };
      const app = new ReactApplication(
        undefined,
        httpPluginMock as unknown as import('@putnami/application').HttpPlugin,
      );
      app.reactPage('/users', { page: async () => ({ UsersPage: () => null }) as never });
      const pageCall = httpPluginMock.get.mock.calls.find((call: unknown[]) => call[0] === '/users');
      expect(pageCall).toBeDefined();

      const ctx = {
        req: new Request('http://localhost/users'),
        method: 'GET',
        headers: new Headers(),
        params: {},
        queryParams: () => ({}),
        body: async () => undefined,
        path: () => '/users',
        statusCode: 0,
      } as never;
      const error = await runInContext(ctx, async () => pageCall?.[1](ctx)).then(
        () => undefined,
        (e: unknown) => e,
      );
      expect(error).toBeInstanceOf(PageWithoutExportError);
      expect((error as Error).message).toContain('the page of /users exports no page component');
      expect(mistakeOf(error)?.fix).toContain('export default UsersPage;');
    },
  );
});
