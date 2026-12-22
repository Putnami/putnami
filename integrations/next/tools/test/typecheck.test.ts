// Type-checks what migrate writes against @putnami/application and
// @putnami/web of this workspace, under the workspace's TypeScript settings,
// the project mapping the app's `@/*` alias on `./src/*`.
import { describe, expect } from 'bun:test';
import { readFileSync, symlinkSync } from 'node:fs';
import { join } from 'node:path';
import { specTest } from '@putnami/spectest';
import ts from 'typescript';
import { walkFiles } from '../src/core/files';
import { migrate } from '../src/migrate';
import { unpack } from './fixture';

const feature = 'migration/next-migration';
const app = 'apps/site';
const project = 'apps/web';
const tools = join(import.meta.dir, '..');

describe('the migrated code', () => {
  specTest(
    'type-checks against the framework',
    {
      feature,
      requirement: 'migrate-moves-and-transforms',
      check: 'the-migrated-code-type-checks-against-the-framework',
    },
    () => {
      const root = unpack('typecheck.txtar', app);
      for (const selector of [
        '/api/items/:id',
        '/api/legacy/:id',
        '/api/typed/:id',
        '/api/list',
        '/api/relay',
        '/search',
        '/docs/:slug',
        '/admin/users',
        'app/admin/layout.tsx',
        '/api/feed',
      ])
        migrate(root, app, project, selector, { apply: true });
      const dir = join(root, project);
      // the project resolves the packages as this one does
      symlinkSync(join(tools, 'node_modules'), join(dir, 'node_modules'), 'dir');
      const files = walkFiles(root, `${project}/src`).map((f) => join(root, f));
      expect(files.length).toBeGreaterThanOrEqual(7);

      const parsed = ts.parseJsonConfigFileContent(
        {
          extends: join(tools, 'tsconfig.json'),
          compilerOptions: {
            paths: { '@/*': ['./src/*'] },
            types: [],
            noEmit: true,
            declaration: false,
            sourceMap: false,
          },
          files: [],
        },
        ts.sys,
        dir,
      );
      const program = ts.createProgram({ rootNames: files, options: { ...parsed.options, rootDir: undefined } });
      const diagnostics = files.flatMap((file) => {
        const sf = program.getSourceFile(file);
        return sf ? [...program.getSyntacticDiagnostics(sf), ...program.getSemanticDiagnostics(sf)] : [];
      });
      const report = ts.formatDiagnostics(diagnostics, {
        getCanonicalFileName: (f) => f,
        getCurrentDirectory: () => dir,
        getNewLine: () => '\n',
      });
      expect(report).toBe('');

      // the alias import of a module of app/ names its copy, which keeps its path
      const items = readFileSync(join(dir, 'src/api/items/[id]/route.ts'), 'utf8');
      expect(items).toContain('from "@/app/(auth)/session"');
      // a route that calls a moved route calls its handler
      expect(readFileSync(join(dir, 'src/api/relay/route.ts'), 'utf8')).toContain(
        'import { handleGET as item } from "@/api/items/[id]/route";',
      );
      expect(items).toContain('from "@/lib/format"');
      // params as the handler types them: a promise, or a plain object
      expect(items).toContain(
        'handleGET(ctx.req, { params: Promise.resolve(ctx.params) } as unknown as Parameters<typeof handleGET>[1])',
      );
      expect(readFileSync(join(dir, 'src/api/legacy/[id]/route.ts'), 'utf8')).toContain(
        'handleGET(ctx.req, { params: ctx.params } as unknown as Parameters<typeof handleGET>[1])',
      );
      expect(readFileSync(join(dir, 'src/api/list/route.ts'), 'utf8')).toContain(
        'export const POST = endpoint().handle((ctx) => handler(ctx.req));',
      );
      expect(readFileSync(join(dir, 'src/app/admin/users/page.tsx'), 'utf8')).toContain(
        'export default page().render(withTitle("Users | Admin", function Page() {',
      );
      expect(readFileSync(join(dir, 'src/app/admin/layout.tsx'), 'utf8')).toContain('<section><Outlet /></section>');
      expect(readFileSync(join(dir, 'src/app/admin/users/nav.tsx'), 'utf8')).toContain('from "@/lib/navigation"');
      expect(readFileSync(join(dir, 'src/app/search/page.tsx'), 'utf8')).toContain(
        '(Object.fromEntries(useSearchParams()[0]) as { q?: string })',
      );
    },
    { timeout: 120_000 },
  );
});
