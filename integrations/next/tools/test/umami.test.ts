// The hand edits two migrations needed, on fixtures shaped like the apps that
// needed them: Umami (testdata/umami.txtar) and the Vercel AI chatbot
// (testdata/chatbot.txtar).
import { describe, expect } from 'bun:test';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { specTest } from '@putnami/spectest';
import { TEMPLATES } from '../src/codemods/templates';
import { migrate } from '../src/migrate';
import { buildPlan, renderPlan } from '../src/plan';
import { unpack } from './fixture';

const feature = 'migration/next-migration';
const app = 'apps/umami';
const project = 'apps/web';

function read(root: string, path: string): string {
  return readFileSync(join(root, path), 'utf8');
}

describe('migrate on an app shaped like Umami', () => {
  specTest(
    "calls a moved route's handlers through a namespace or dynamic import",
    {
      feature,
      requirement: 'migrate-rewrites-imports-of-moved-modules',
      check: 'a-namespace-or-dynamic-import-calls-the-moved-handlers',
    },
    () => {
      const root = unpack('umami.txtar', app);
      migrate(root, app, project, '/api/send', { apply: true });
      migrate(root, app, project, '/api/batch', { apply: true });
      expect(read(root, `${project}/src/api/batch/route.ts`)).toContain('await send.handlePOST(new Request(');
      migrate(root, app, project, '/api/me', { apply: true });
      migrate(root, app, project, 'src/lib/mcp/dispatch.ts', { apply: true });
      expect(read(root, `${project}/src/lib/mcp/dispatch.ts`)).toContain(
        "load: () => import('@/api/me/route').then((m) => ({ ...m, GET: m.handleGET }))",
      );
    },
  );

  specTest(
    "renders a page's title in its layouts' templates, and drops its segment config",
    { feature, requirement: 'migrate-ports-pages-and-client-code', check: 'a-migrated-page-renders-its-title' },
    () => {
      const root = unpack('umami.txtar', app);
      migrate(root, app, project, '/admin/users', { apply: true });
      const users = read(root, `${project}/src/app/(main)/admin/users/page.tsx`);
      expect(users).toContain("export default page().render(withTitle('Users | Admin | Umami', function () {");
      expect(users).toContain("import { withTitle } from '@/lib/page-title';");
      expect(users).not.toContain('metadata');
      expect(users).not.toContain('dynamic');
      expect(users).not.toContain("from 'next'");
      expect(read(root, `${project}/src/lib/page-title.tsx`)).toContain('<Title>{title}</Title>');
      migrate(root, app, project, '/websites', { apply: true });
      expect(read(root, `${project}/src/app/(main)/websites/page.tsx`)).toContain(
        "withTitle('Websites | Umami', function () {",
      );
      // the template of the layout beside a page is not that page's
      mkdirSync(join(root, app, 'src/app/(main)/admin'), { recursive: true });
      writeFileSync(
        join(root, app, 'src/app/(main)/admin/page.tsx'),
        "export const metadata = { title: 'Overview' };\n\nexport default function () {\n  return null;\n}\n",
      );
      migrate(root, app, project, '/admin', { apply: true });
      expect(read(root, `${project}/src/app/(main)/admin/page.tsx`)).toContain(
        'withTitle("Overview | Umami", function () {',
      );
      // a layout's title without a template ends the template above it
      writeFileSync(
        join(root, app, 'src/app/(main)/layout.tsx'),
        "export const metadata = { title: 'Main' };\n\nexport default function MainLayout({ children }: { children: React.ReactNode }) {\n  return <main>{children}</main>;\n}\n",
      );
      mkdirSync(join(root, app, 'src/app/(main)/about'), { recursive: true });
      writeFileSync(
        join(root, app, 'src/app/(main)/about/page.tsx'),
        "export const metadata = { title: 'About' };\n\nexport default function () {\n  return null;\n}\n",
      );
      migrate(root, app, project, '/about', { apply: true });
      // a layout's plain title composes with the template above it
      writeFileSync(
        join(root, app, 'src/app/(main)/admin/users/layout.tsx'),
        "export const metadata = { title: 'People' };\n\nexport default function UsersLayout({ children }: { children: React.ReactNode }) {\n  return <div>{children}</div>;\n}\n",
      );
      migrate(root, app, project, 'src/app/(main)/admin/users/layout.tsx', { apply: true });
      expect(read(root, `${project}/src/app/(main)/admin/users/layout.tsx`)).toContain(
        'withTitle("People | Admin | Umami", function UsersLayout() {',
      );
      expect(read(root, `${project}/src/app/(main)/about/page.tsx`)).toContain('withTitle("About", function () {');
    },
  );

  specTest(
    'renders an outlet in place of the children of a layout',
    { feature, requirement: 'migrate-ports-pages-and-client-code', check: 'a-migrated-layout-renders-an-outlet' },
    () => {
      const root = unpack('umami.txtar', app);
      migrate(root, app, project, 'src/app/(main)/admin/layout.tsx', { apply: true });
      const admin = read(root, `${project}/src/app/(main)/admin/layout.tsx`);
      // as Next.js resolves it, the default title in the template above
      expect(admin).toContain("export default layout().render(withTitle('Admin | Umami | Umami', function () {");
      expect(admin).toContain('return <AdminLayout><Outlet /></AdminLayout>;');
      expect(admin).toContain("import { layout, Outlet } from '@putnami/web';");
      expect(admin).not.toContain('metadata');
      migrate(root, app, project, 'src/app/(main)/layout.tsx', { apply: true });
      expect(read(root, `${project}/src/app/(main)/layout.tsx`)).toContain(
        'export default layout().render(function MainLayout() {\n  return <main className="main"><Outlet /></main>;\n});',
      );
      // the root layout renders the document, which the project's own root layout does
      const rootLayout = migrate(root, app, project, 'src/app/layout.tsx', { apply: false });
      expect(rootLayout.notes.some((n) => n.includes('renders <html> and <body>'))).toBe(true);
    },
  );

  specTest(
    'imports the hooks of next/navigation from the navigation module of the project',
    {
      feature,
      requirement: 'migrate-ports-pages-and-client-code',
      check: 'next-navigation-imports-name-the-project-module',
    },
    () => {
      const root = unpack('umami.txtar', app);
      migrate(root, app, project, '/admin/users', { apply: true });
      expect(read(root, `${project}/src/app/(main)/admin/users/UsersPage.tsx`)).toContain(
        "import { usePathname, useRouter } from '@/lib/navigation';",
      );
      expect(read(root, `${project}/src/lib/navigation.ts`)).toContain('export function useRouter(): AppRouter {');
    },
  );

  specTest(
    'guards process.env in a shared module a page reaches',
    {
      feature,
      requirement: 'migrate-ports-pages-and-client-code',
      check: 'a-module-a-page-reaches-guards-process-env',
    },
    () => {
      const root = unpack('umami.txtar', app);
      // copied with a route first, the module is server code
      mkdirSync(join(root, app, 'src/app/api/demo'), { recursive: true });
      writeFileSync(
        join(root, app, 'src/app/api/demo/route.ts'),
        "import { IS_DEMO } from '@/lib/constants';\n\nexport async function GET() {\n  return Response.json({ IS_DEMO });\n}\n",
      );
      migrate(root, app, project, '/api/demo', { apply: true });
      expect(read(root, `${project}/src/lib/constants.ts`)).toBe(
        "export const IS_DEMO = process.env.IS_DEMO === 'true';",
      );
      // a page that reaches it puts it in the client bundle
      migrate(root, app, project, '/admin/users', { apply: true });
      expect(read(root, `${project}/src/lib/constants.ts`)).toBe(
        'export const IS_DEMO = (typeof process === "undefined" ? undefined : process.env.IS_DEMO) === \'true\';',
      );
      // a module only routes reach stays as it is
      migrate(root, app, project, '/api/me', { apply: true });
      expect(read(root, `${project}/src/lib/prisma.ts`)).toContain('process.env.DATABASE_URL');
    },
  );

  specTest(
    'copies the tests of a module with it',
    { feature, requirement: 'migrate-carries-co-located-files', check: 'a-copied-module-takes-its-tests' },
    () => {
      const root = unpack('umami.txtar', app);
      const result = migrate(root, app, project, '/websites', { apply: true });
      expect(result.moves).toContainEqual({
        from: `${app}/src/lib/format.test.ts`,
        to: `${project}/src/lib/format.test.ts`,
        copy: true,
      });
      expect(read(root, `${project}/src/lib/format.test.ts`)).toContain("import { formatCount } from './format';");
      expect(existsSync(join(root, app, 'src/lib/format.test.ts'))).toBe(true);
    },
  );

  specTest(
    'writes modules that pass the recommended rules of Biome',
    { feature, requirement: 'migrate-moves-and-transforms', check: 'the-written-modules-pass-a-common-lint-preset' },
    async () => {
      const dir = mkdtempSync(join(tmpdir(), 'next-templates-'));
      writeFileSync(
        join(dir, 'biome.json'),
        JSON.stringify({
          root: true,
          linter: { enabled: true, rules: { preset: 'recommended' } },
          formatter: { enabled: false },
        }),
      );
      for (const [name, text] of Object.entries(TEMPLATES)) writeFileSync(join(dir, name.replaceAll('/', '-')), text);
      const biome = Bun.spawn([require.resolve('@biomejs/biome/bin/biome'), 'lint', '.'], {
        cwd: dir,
        stdout: 'pipe',
        stderr: 'pipe',
      });
      const report = (await new Response(biome.stdout).text()) + (await new Response(biome.stderr).text());
      expect(await biome.exited, report).toBe(0);
    },
  );
});

describe('plan on apps shaped like Umami and the chatbot', () => {
  specTest(
    'lists the runtime reads a module makes when it loads',
    { feature, requirement: 'plan-lists-runtime-needs', check: 'the-plan-lists-load-time-reads' },
    () => {
      const plan = buildPlan(unpack('umami.txtar', app), app, project);
      const notes = (path: string) => plan.entries.find((e) => e.path === `${app}/${path}`)?.notes ?? [];
      expect(notes('src/lib/prisma.ts')).toContain(
        'reads process.env.DATABASE_URL when it loads: the build loads the route modules, so read it on first use, behind a function or a getter: services.md#runtime-reads-at-load',
      );
      expect(
        notes('src/lib/prisma.ts').some((n) => n.startsWith('makes a PrismaClient of @prisma/client when it loads')),
      ).toBe(true);
      expect(notes('src/lib/constants.ts').some((n) => n.startsWith('reads process.env.IS_DEMO when it loads'))).toBe(
        true,
      );
      // a read inside a function happens on use
      expect(notes('src/app/api/me/route.ts').some((n) => n.includes('when it loads'))).toBe(false);
    },
  );

  specTest(
    'lists the hosts and inline scripts a page policy must allow, with a suggested policy',
    { feature, requirement: 'plan-lists-runtime-needs', check: 'the-plan-suggests-a-page-policy' },
    () => {
      const plan = buildPlan(unpack('umami.txtar', app), app, project);
      const sources = plan.csp.map((c) => `${c.directive} ${c.source}`);
      expect(sources).toContain('img-src https://avatars.example.com');
      expect(sources).toContain('img-src https://cdn.example.com');
      expect(sources).toContain("script-src 'sha256-<hash of its inline script>'");
      expect(sources).toContain('font-src data:');
      expect(sources).toContain('img-src https://*.gravatar.com:8443');
      expect(sources).toContain('img-src https://tiles.example.net');
      expect(sources.some((s) => s.startsWith('img-src https://.') || s === 'img-src https:')).toBe(false);
      const rendered = renderPlan(plan);
      expect(rendered).toContain('## Content security policy');
      expect(rendered).toContain(
        "img-src 'self' data: https://avatars.example.com https://*.gravatar.com:8443 https://cdn.example.com https://tiles.example.net;",
      );
      expect(rendered).toContain("font-src 'self' data:;");
      // the chatbot loads Pyodide with next/script
      const chatbot = buildPlan(unpack('chatbot.txtar', 'apps/chatbot'), 'apps/chatbot', project);
      expect(chatbot.csp).toContainEqual({
        directive: 'script-src',
        source: 'https://cdn.jsdelivr.net',
        path: 'apps/chatbot/app/(chat)/layout.tsx',
        why: 'a <Script> loads from it',
      });
    },
  );

  specTest(
    'counts the modules each entry pulls and names the heaviest',
    { feature, requirement: 'plan-maps-each-file', check: 'the-plan-counts-the-modules-each-entry-pulls' },
    () => {
      const plan = buildPlan(unpack('umami.txtar', app), app, project);
      const users = plan.entries.find((e) => e.path === `${app}/src/app/(main)/admin/users/page.tsx`);
      expect(users?.modules).toBe(2);
      expect(renderPlan(plan)).toContain(`\`${app}/src/app/(main)/admin/users/page.tsx\` pulls the most, 2`);
    },
  );

  specTest(
    "names the runner of the app's tests",
    { feature, requirement: 'plan-lists-runtime-needs', check: 'the-plan-names-the-test-runner' },
    () => {
      const plan = buildPlan(unpack('umami.txtar', app), app, project);
      expect(plan.testRunner).toEqual({ name: 'Vitest', script: 'vitest run' });
      expect(renderPlan(plan)).toContain(
        "The app's tests run with Vitest (`vitest run`). `putnami test` runs the runner the project's `test` script names",
      );
    },
  );
});
