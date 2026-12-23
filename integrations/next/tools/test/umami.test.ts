// The hand edits two migrations needed, on fixtures shaped like the apps that
// needed them: Umami (testdata/umami.txtar) and the Vercel AI chatbot
// (testdata/chatbot.txtar).
import { describe, expect } from 'bun:test';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { specTest } from '@putnami/spectest';
import { TEMPLATES } from '../src/codemods/templates';
import { migrate, renderResult } from '../src/migrate';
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
    "composes a title with a layout's template below a generateMetadata, and reads the one it returns",
    {
      feature,
      requirement: 'migrate-ports-pages-and-client-code',
      check: 'a-readable-title-below-a-generated-one-wins',
    },
    () => {
      const generated = (body: string) =>
        `import type { Metadata } from 'next';\n\nexport default function RootLayout({ children }: { children: React.ReactNode }) {\n  return <div>{children}</div>;\n}\n\nexport async function generateMetadata(): Promise<Metadata> {\n${body}}\n`;
      const title = (root: string, page: string) =>
        /withTitle\(["']([^"']+)["']/.exec(read(root, `${project}/src/app/${page}`))?.[1];
      // Umami: the root layout computes its metadata around a literal template
      const root = unpack('umami.txtar', app);
      const layout = join(root, app, 'src/app/layout.tsx');
      writeFileSync(
        layout,
        generated(
          "  const headerStore = await headers();\n  const names = ['a'].map((n) => {\n    return n;\n  });\n\n  return {\n    metadataBase: getBaseUrl(headerStore, names),\n    title: { template: '%s | Umami', default: 'Umami' },\n  };\n",
        ),
      );
      migrate(root, app, project, '/websites', { apply: true });
      expect(title(root, '(main)/websites/page.tsx')).toBe('Websites | Umami');
      // a title that cannot be read, above a layout with a literal one
      writeFileSync(layout, generated('  return { title: await siteName() };\n'));
      migrate(root, app, project, '/admin/users', { apply: true });
      expect(title(root, '(main)/admin/users/page.tsx')).toBe('Users | Admin | Umami');
    },
  );

  specTest(
    'says why it keeps a metadata export',
    { feature, requirement: 'migrate-ports-pages-and-client-code', check: 'a-kept-metadata-export-says-why' },
    () => {
      const root = unpack('umami.txtar', app);
      const page = `${project}/src/app/(main)/websites/page.tsx`;
      const ofPage = (result: { notes: string[] }) =>
        result.notes.filter((n) => n.startsWith(`${page}: exports metadata`));
      const layout = join(root, app, 'src/app/layout.tsx');
      // two returns that give two titles, and a spread that may replace the title
      for (const body of [
        "  if (a) return { title: { template: '%s | A', default: 'A' } };\n  return { title: { template: '%s | B', default: 'B' } };\n",
        "  return { title: { template: '%s | A', default: 'A' }, ...rest };\n",
      ]) {
        writeFileSync(
          layout,
          `export default function L({ children }) {\n  return <p>{children}</p>;\n}\nexport function generateMetadata() {\n${body}}\n`,
        );
        expect(ofPage(migrate(root, app, project, '/websites', { apply: false }))).toEqual([
          `${page}: exports metadata, whose title takes the template of ${app}/src/app/layout.tsx, which migrate cannot read: render <Title> of @putnami/web, the title in that template: pages.md#layouts`,
        ]);
      }
      // a page that needs a loader keeps its export: the step gives the whole title
      writeFileSync(
        layout,
        "export const metadata = { title: { template: '%s | Umami', default: 'Umami' } };\nexport default function L({ children }) {\n  return <p>{children}</p>;\n}\n",
      );
      writeFileSync(
        join(root, app, 'src/app/(main)/websites/page.tsx'),
        "export const metadata = { title: 'Websites' };\n\nexport default async function () {\n  return <p>{await count()}</p>;\n}\n",
      );
      expect(ofPage(migrate(root, app, project, '/websites', { apply: false }))).toEqual([
        `${page}: exports metadata, whose title reads "Websites | Umami" in the templates of its layouts: render it with <Title> of @putnami/web: pages.md#pages`,
      ]);
    },
  );

  specTest(
    'renames the props of next/link, or keeps them where a module passes them on',
    { feature, requirement: 'migrate-ports-pages-and-client-code', check: 'a-link-keeps-its-props' },
    () => {
      const root = unpack('umami.txtar', app);
      const page = (name: string, text: string) => {
        mkdirSync(join(root, app, `src/app/${name}`), { recursive: true });
        writeFileSync(join(root, app, `src/app/${name}/page.tsx`), text);
        const result = migrate(root, app, project, `/${name}`, { apply: true });
        return { text: read(root, `${project}/src/app/${name}/page.tsx`), notes: result.notes };
      };
      const direct = page(
        'direct',
        `import Link from 'next/link';\n\nexport default function Page() {\n  const warm = Math.random() > 0.5;\n  return (\n    <nav>\n      <Link href="/a" prefetch={false} scroll={false} replace>A</Link>\n      <Link href="/b" prefetch scroll passHref>B</Link>\n      <Link href="/c" prefetch={warm} scroll={warm}>C</Link>\n      <Link href="https://umami.is" className="x">D</Link>\n    </nav>\n  );\n}\n`,
      );
      expect(direct.text).toContain("import { page, Link } from '@putnami/web';");
      expect(direct.text).toContain('<Link to="/a" prefetch="none" preventScrollReset replace>A</Link>');
      expect(direct.text).toContain('<Link to="/b" prefetch="intent">B</Link>');
      expect(direct.text).toContain(
        '<Link to="/c" prefetch={(warm) === false ? "none" : "intent"} preventScrollReset={(warm) === false}>C</Link>',
      );
      expect(direct.text).toContain('<Link to="https://umami.is" className="x">D</Link>');
      expect(direct.notes.filter((n) => n.includes('link'))).toEqual([]);
      expect(existsSync(join(root, project, 'src/lib/link.tsx'))).toBe(false);

      // Umami: a component that wraps the link and passes its props on
      mkdirSync(join(root, app, 'src/components'), { recursive: true });
      const wrapper = `import NextLink from 'next/link';\nimport { type ComponentPropsWithoutRef, forwardRef } from 'react';\n\nexport type LinkProps = ComponentPropsWithoutRef<typeof NextLink>;\n\nexport const Link = forwardRef<HTMLAnchorElement, LinkProps>(function Link({ prefetch, ...props }, ref) {\n  return <NextLink ref={ref} prefetch={prefetch ?? false} {...props} />;\n});\n`;
      writeFileSync(join(root, app, 'src/components/Link.tsx'), wrapper);
      migrate(root, app, project, 'src/components/Link.tsx', { apply: true });
      expect(read(root, `${project}/src/components/Link.tsx`)).toBe(wrapper.replace('next/link', '@/lib/link'));
      expect(read(root, `${project}/src/lib/link.tsx`)).toContain('to={path(href)}');
      // a variable may hold an object, whose query `to` would drop
      const variable = page(
        'variable',
        `import Link from 'next/link';\n\nexport default function Page() {\n  const href = { pathname: '/a', query: { q: 'x' } };\n  return <Link href={href}>A</Link>;\n}\n`,
      );
      expect(variable.text).toContain("import Link from '@/lib/link';");
      expect(variable.text).toContain('<Link href={href}>');
      const object = page(
        'object',
        `import Link from 'next/link';\n\nexport default function Page() {\n  return <Link href={{ pathname: '/a', query: { q: 1 } }} locale="fr">A</Link>;\n}\n`,
      );
      expect(object.text).toContain("import Link from '@/lib/link';");
      expect(object.text).toContain("href={{ pathname: '/a', query: { q: 1 } }}");
      expect(object.notes).toContain(
        `${project}/src/app/object/page.tsx: the locale prop of next/link at line 5 has no counterpart: mapping.md#nextnavigation-nextlink-and-friends`,
      );
    },
  );

  specTest(
    'makes the router follow the history calls of the app',
    {
      feature,
      requirement: 'migrate-ports-pages-and-client-code',
      check: 'the-router-follows-the-history-calls-of-the-app',
    },
    () => {
      const root = unpack('umami.txtar', app);
      // the chatbot: a chat that starts names its URL itself
      writeFileSync(
        join(root, app, 'src/lib/chat.ts'),
        "'use client';\nimport { format } from './format';\n\nexport const open = (id: string) => window.history.pushState({}, '', `/chat/${format(id)}`);\n",
      );
      // the tracker replaces the methods, and calls neither
      writeFileSync(
        join(root, app, 'src/lib/tracker.ts'),
        'export const hook = (f: typeof history.pushState) => {\n  history.pushState = f;\n};\n',
      );
      migrate(root, app, project, 'src/lib/tracker.ts', { apply: true });
      expect(existsSync(join(root, project, 'src/lib/history.ts'))).toBe(false);
      migrate(root, app, project, 'src/lib/chat.ts', { apply: true });
      expect(read(root, `${project}/src/lib/chat.ts`)).toContain("import '@/lib/history';");
      // another object's history is not the browser's
      writeFileSync(join(root, app, 'src/lib/undo.ts'), 'export const undo = (s) => s.history.pushState({});\n');
      migrate(root, app, project, 'src/lib/undo.ts', { apply: true });
      expect(read(root, `${project}/src/lib/undo.ts`)).not.toContain('@/lib/history');

      // what the module does to a window
      const events: string[] = [];
      const location = { href: 'https://chat.test/' };
      const set = (state: unknown, _: string, url?: string) => {
        window.history.state = state;
        if (url) location.href = new URL(url, location.href).href;
      };
      const window = {
        location,
        history: { state: { usr: null, key: 'first' } as unknown, pushState: set, replaceState: set },
        dispatchEvent: (event: { type: string }) => events.push(event.type),
      };
      class PopStateEvent {
        constructor(readonly type: string) {}
      }
      const js = new Bun.Transpiler({ loader: 'ts' })
        .transformSync(TEMPLATES['lib/history.ts'])
        .replace(/export\s*\{\s*\};?/, '');
      new Function('window', 'PopStateEvent', js)(window, PopStateEvent);
      new Function('window', 'PopStateEvent', js)(window, PopStateEvent);
      window.history.pushState({ chat: 1 }, '', '/chat/1');
      expect(events).toHaveLength(1);
      // the app's state stays, under a key of its own
      expect(window.history.state).toMatchObject({ chat: 1, key: expect.any(String) });
      // the router's own entries carry a new key, or the one of the URL they keep
      window.history.pushState({ usr: null, key: 'second' }, '', '/');
      window.history.replaceState({ usr: null, key: 'second' }, '', '/');
      expect(events).toHaveLength(1);
      // a copy of history.state holds the current key
      window.history.replaceState({ ...(window.history.state as object), tab: 2 }, '', '/?tab=2');
      expect(events).toHaveLength(2);
      expect(window.history.state).toMatchObject({ tab: 2 });
      expect((window.history.state as { key: string }).key).not.toBe('second');
      // a state without a URL is the app's alone
      window.history.replaceState({ open: true }, '');
      expect(events).toHaveLength(2);
    },
  );

  specTest(
    "maps the app's alias in the project's tsconfig.json with the first move",
    { feature, requirement: 'migrate-moves-and-transforms', check: 'the-first-move-maps-the-alias-of-the-app' },
    () => {
      const move = (tsconfig: string | null) => {
        const root = unpack('umami.txtar', app);
        mkdirSync(join(root, project), { recursive: true });
        writeFileSync(join(root, 'tsconfig.json'), '{ "compilerOptions": { "strict": true } }\n');
        if (tsconfig !== null) writeFileSync(join(root, project, 'tsconfig.json'), tsconfig);
        const { notes } = migrate(root, app, project, '/admin/users', { apply: true });
        return {
          text: tsconfig === null ? '' : read(root, `${project}/tsconfig.json`),
          notes: notes.filter((n) => n.includes('tsconfig')),
        };
      };
      // the template's
      const template = `{\n  // ours\n  "extends": "../../tsconfig.json",\n  "compilerOptions": { "rootDir": "." },\n  "include": ["src/**/*.ts"]\n}\n`;
      const written = move(template);
      expect(written.text).toBe(template.replace('"."', '".", "paths": { "@/*": ["./src/*"], "~/*": ["./src/*"] }'));
      expect(written.notes).toEqual([]);
      expect(move('{ "compilerOptions": { "paths": { "@/*": ["./lib/*"] } } }').text).toBe(
        '{ "compilerOptions": { "paths": { "@/*": ["./lib/*"], "~/*": ["./src/*"] } } }',
      );
      expect(move('{}').text).toBe('{ "compilerOptions": { "paths": { "@/*": ["./src/*"], "~/*": ["./src/*"] } } }');
      expect(move(null).notes).toEqual([
        `${project}/tsconfig.json: map "@/*": ["./src/*"], "~/*": ["./src/*"] under compilerOptions.paths: tooling.md#typescript`,
      ]);
    },
  );

  specTest(
    'lists a guided step once, under the run that writes the file, apart from what it did',
    { feature, requirement: 'migrate-lists-what-is-left', check: 'a-guided-step-is-listed-once' },
    () => {
      const root = unpack('umami.txtar', app);
      writeFileSync(
        join(root, app, 'src/lib/constants.ts'),
        "export const IS_DEMO = process.env.IS_DEMO === 'true';\nexport const url = process.env.NEXT_PUBLIC_URL;\n",
      );
      const step = `${project}/src/lib/constants.ts: reads NEXT_PUBLIC_URL, which Next.js inlined: declare each under putnami.react.public in conf/.env.yaml (mapping.md#client-processenv-and-base-path)`;
      // a route copies the module, which is server code until a page reaches it
      mkdirSync(join(root, app, 'src/app/api/demo'), { recursive: true });
      writeFileSync(
        join(root, app, 'src/app/api/demo/route.ts'),
        "import { IS_DEMO } from '@/lib/constants';\n\nexport async function GET() {\n  return Response.json({ IS_DEMO });\n}\n",
      );
      const mount = `${project}/src/main.ts: mount src/api with api({ prefix: '/api' }): mapping.md#route-handlers`;
      const demo = migrate(root, app, project, '/api/demo', { apply: true });
      expect(demo.notes).not.toContain(step);
      expect(demo.notes).toContain(mount);
      expect(demo.done).toContain(`${project}/src/api/demo/route.ts: 1 handler(s) made endpoints`);
      const users = migrate(root, app, project, '/admin/users', { apply: true });
      expect(users.notes.filter((n) => n === step)).toHaveLength(1);
      expect(users.done.some((d) => d.includes('dropped the route segment config `dynamic`'))).toBe(true);
      expect(renderResult(users, true)).toMatch(/Done:\n- [\s\S]*Left by hand:\n- /);
      const websites = migrate(root, app, project, '/websites', { apply: true });
      expect(websites.notes).not.toContain(step);
      // a directory names in one line the modules whose counterpart differs
      const lib = migrate(root, app, project, 'src/lib', { apply: true });
      expect(lib.notes.filter((n) => n.includes('exists and differs'))).toEqual([
        `1 module(s) of src/lib not written, whose counterpart exists and differs, ported by an earlier migrate or written for the project: compare the second: ${project}/src/lib/constants.ts`,
      ]);
      expect(lib.notes.some((n) => n.includes('exists already'))).toBe(false);
      // a read no codemod guards is still a step
      const other = unpack('umami.txtar', app);
      writeFileSync(
        join(other, app, 'src/lib/constants.ts'),
        "'use client';\nexport const IS_DEMO = process.env.IS_DEMO === 'true';\n",
      );
      const unguarded = `${project}/src/lib/constants.ts: reads process.env in client code: mapping.md#client-processenv-and-base-path`;
      const constants = 'src/lib/constants.ts';
      expect(migrate(other, app, project, constants, { apply: false, codemods: ['pages'] }).notes).toContain(unguarded);
      expect(migrate(other, app, project, constants, { apply: false }).notes).not.toContain(unguarded);
      expect(migrate(root, app, project, '/api/me', { apply: true }).notes).not.toContain(mount);
    },
  );

  specTest(
    'leaves out the steps the project settles already',
    { feature, requirement: 'migrate-lists-what-is-left', check: 'a-settled-step-is-not-listed' },
    () => {
      const root = unpack('umami.txtar', app);
      writeFileSync(
        join(root, app, 'src/lib/constants.ts'),
        'export const IS_DEMO = process.env.demo;\nexport const url = process.env.NEXT_PUBLIC_URL;\n',
      );
      writeFileSync(join(root, app, 'next.config.ts'), "export default { env: { demo: process.env.DEMO ?? '' } };\n");
      const write = (path: string, text: string) => {
        mkdirSync(join(root, project, path, '..'), { recursive: true });
        writeFileSync(join(root, project, path), text);
      };
      write('conf/.env.yaml', 'putnami:\n  react:\n    public:\n      demo: ""\n');
      write(
        'src/main.ts',
        "// api({ scanPath })\nexport const app = () => application().use(api({ prefix: '/api' }));\n",
      );
      const plan = buildPlan(root, app, project);
      expect(plan.nextConfig.filter((c) => c.key === 'env')).toEqual([]);
      expect(plan.entries.find((e) => e.path === `${app}/src/lib/constants.ts`)?.notes).toContain(
        'reads process.env.NEXT_PUBLIC_URL, which Next.js inlined: declare it under putnami.react.public: mapping.md#client-processenv-and-base-path',
      );
      expect(migrate(root, app, project, '/admin/users', { apply: true }).notes).toContain(
        `${project}/src/lib/constants.ts: reads NEXT_PUBLIC_URL, which Next.js inlined: declare each under putnami.react.public in conf/.env.yaml (mapping.md#client-processenv-and-base-path)`,
      );
      expect(migrate(root, app, project, '/api/me', { apply: true }).notes.some((n) => n.includes('main.ts'))).toBe(
        false,
      );
      // a comment that names scanPath serves nothing
      mkdirSync(join(root, app, 'src/app/feed'), { recursive: true });
      writeFileSync(join(root, app, 'src/app/feed/route.ts'), "export const GET = () => new Response('');\n");
      expect(migrate(root, app, project, '/feed', { apply: true }).notes).toContain(
        `${project}/src/main.ts: serve src/routes with api({ scanPath }) without prefix: mapping.md#route-handlers`,
      );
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
