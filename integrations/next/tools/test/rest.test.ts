// The files a migration used to leave in the Next.js app, on fixtures shaped
// like the apps that left them: Umami, which keeps its code under src/, and
// the Vercel AI chatbot, which keeps it at its root.
import { describe, expect } from 'bun:test';
import { existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { specTest } from '@putnami/spectest';
import { migrate, renderResult } from '../src/migrate';
import { buildPlan, moduleTarget, renderPlan } from '../src/plan';
import { TEMPLATES_DIR } from '../src/template';
import { unpack } from './fixture';

const feature = 'migration/next-leftovers';
const app = 'apps/umami';
const project = 'apps/web';

function read(root: string, path: string): string {
  return readFileSync(join(root, path), 'utf8');
}

function write(root: string, files: Record<string, string | Uint8Array>) {
  for (const [path, text] of Object.entries(files)) {
    mkdirSync(dirname(join(root, path)), { recursive: true });
    writeFileSync(join(root, path), text);
  }
}

/** Changes the app's package.json. */
function manifest(root: string, change: (pkg: Record<string, Record<string, string>>) => void) {
  const pkg = JSON.parse(read(root, `${app}/package.json`));
  change(pkg);
  write(root, { [`${app}/package.json`]: JSON.stringify(pkg) });
}

const projectManifest = (root: string) => JSON.parse(read(root, `${project}/package.json`));

describe('migrate --rest', () => {
  specTest(
    'carries every file no route reaches at the path it had, or names it',
    { feature, requirement: 'rest-carries-the-unreached-files', check: 'migrate-rest-carries-every-file-or-names-it' },
    () => {
      const root = unpack('umami.txtar', app);
      const image = new Uint8Array([0x89, 0x50, 0xff, 0xfe, 0x00, 0x0a]);
      write(root, {
        [`${app}/public/logo.png`]: image,
        [`${app}/src/app/icon.png`]: image,
        [`${app}/src/assets/user.svg`]: '<svg/>',
        [`${app}/src/store/teams.test.ts`]: "import { formatCount } from '@/lib/format';\nformatCount(1);\n",
        [`${app}/scripts/build-geo.ts`]: "import { formatCount } from '../src/lib/format';\nformatCount(1);\n",
        [`${app}/prisma/schema.prisma`]: 'model User {}\n',
        [`${app}/rollup.tracker.config.js`]: "export default { input: 'src/tracker/index.ts' };\n",
        [`${app}/tsconfig.tracker.json`]: '{ "extends": "./tsconfig.json" }\n',
        [`${app}/Dockerfile`]: 'FROM node\n',
        [`${app}/.dockerignore`]: 'node_modules\n',
        [`${app}/.env.local`]: 'APP_SECRET=1\n',
        [`${app}/README.md`]: '# Umami\n',
        [`${app}/.npmrc`]: '//registry.example.com/:_authToken=1\n',
        [`${app}/.github/workflows/ci.yml`]: 'on: push\n',
        [`${app}/public/favicon.ico`]: image,
        [`${app}/src/app/favicon.ico`]: 'other',
        [`${app}/types/next-auth.d.ts`]: "import 'next-auth';\ndeclare module 'next-auth' {}\n",
        [`${project}/src/store/kept.ts`]: '// ours\n',
        [`${app}/src/store/kept.ts`]: 'export const kept = 1;\n',
        [`${app}/vercel.json`]: '{}\n',
        [`${app}/postcss.config.js`]: 'export default {};\n',
        [`${app}/src/generated/client.ts`]: 'export {};\n',
        [`${app}/.gitignore`]: '/src/generated\n.env*.local\n!.env.local\n',
      });
      Bun.spawnSync(['git', 'init', '-q', '.'], { cwd: root });
      // a route or a page still on Next.js is named, not carried
      write(root, { [`${app}/src/app/.well-known/flags/route.ts`]: 'export const GET = () => new Response();\n' });
      const early = migrate(root, app, project, '', { apply: false, rest: true });
      expect(early.left.find((l) => l.path.includes('.well-known'))?.why).toContain('serve it from main.ts by hand');
      expect(early.left).toContainEqual({
        path: `${app}/src/app/api/me/route.ts`,
        why: 'a route handler still on Next.js: port it with putnami next migrate src/app/api/me/route.ts',
      });
      rmSync(join(root, app, 'src/app/.well-known'), { recursive: true });
      migrate(root, app, project, 'src/app', { apply: true });
      const preview = migrate(root, app, project, '', { apply: false, rest: true });
      expect(existsSync(join(root, project, 'Dockerfile'))).toBe(false);
      const result = migrate(root, app, project, '', { apply: true, rest: true });
      expect(preview.moves).toEqual(result.moves);
      for (const path of [
        'src/assets/user.svg',
        'src/store/teams.test.ts',
        'prisma/schema.prisma',
        'rollup.tracker.config.js',
        'tsconfig.tracker.json',
        'Dockerfile',
        '.dockerignore',
      ])
        expect(read(root, `${project}/${path}`), path).toBe(read(root, `${app}/${path}`));
      // the script keeps its path, so its import does too
      expect(read(root, `${project}/scripts/build-geo.ts`)).toContain("from '../src/lib/format'");
      expect(new Uint8Array(readFileSync(join(root, project, 'public/logo.png')))).toEqual(image);
      expect(new Uint8Array(readFileSync(join(root, project, 'public/icon.png')))).toEqual(image);
      // the app keeps its files, and git's ignored ones are neither carried nor named
      expect(existsSync(join(root, app, 'Dockerfile'))).toBe(true);
      expect(existsSync(join(root, project, 'src/generated'))).toBe(false);
      expect(result.left.map((l) => l.path)).toEqual([
        `${app}/.env.local`,
        `${app}/.github/workflows/ci.yml`,
        `${app}/.npmrc`,
        `${app}/README.md`,
        `${app}/postcss.config.js`,
        `${app}/src/app/favicon.ico`,
        `${app}/types/next-auth.d.ts`,
        `${app}/vercel.json`,
      ]);
      expect(new Uint8Array(readFileSync(join(root, project, 'public/favicon.ico')))).toEqual(image);
      // the project commits its configuration, which the app's patterns would ignore
      expect(read(root, `${project}/.gitignore`)).toEndWith('\n!/conf/.env.yaml\n');
      // a file of the project's own is named, and kept
      expect(read(root, `${project}/src/store/kept.ts`)).toBe('// ours\n');
      expect(result.notes.find((n) => n.includes('exists and differs'))).toContain(`${project}/src/store/kept.ts`);
      expect(renderResult(result, true)).toContain(
        `Not carried:\n- ${app}/.env.local: values of an environment, a secret maybe`,
      );
      // a second run carries nothing more
      expect(migrate(root, app, project, '', { apply: true, rest: true }).moves).toEqual([]);
      // an app that keeps its code at its root: the code goes under src/
      const target = (path: string) =>
        moduleTarget(project, 'apps/chatbot', 'apps/chatbot/app', `apps/chatbot/${path}`);
      expect(target('lib/db/migrate.ts')).toBe(`${project}/src/lib/db/migrate.ts`);
      expect(target('scripts/seed.ts')).toBe(`${project}/scripts/seed.ts`);
      expect(target('drizzle.config.ts')).toBe(`${project}/drizzle.config.ts`);
      expect(target('instrumentation.ts')).toBe(`${project}/src/instrumentation.ts`);
      // what its tests and scripts name by path stays beside them
      const flat = unpack('chatbot.txtar', 'apps/chatbot');
      write(flat, {
        'apps/chatbot/vitest.config.ts':
          "export default { test: { setupFiles: ['./vitest.setup.ts', './test/setup.ts'] } };\n",
        'apps/chatbot/vitest.setup.ts': 'export {};\n',
        'apps/chatbot/test/setup.ts': 'export {};\n',
        'apps/chatbot/lib/unused.ts': "import { a } from '@/lib/a';\nexport { a };\n",
        // two modules with one counterpart, which the project holds already
        'apps/chatbot/lib/a.ts': 'export const a = 1;\n',
        'apps/chatbot/src/lib/a.ts': 'export const a = 2;\n',
        [`${project}/src/lib/a.ts`]: 'export const a = 3;\n',
        'apps/chatbot/drizzle.config.ts':
          "export default { schema: './lib/db/schema.ts', out: './lib/db/migrations' };\n",
        'apps/chatbot/lib/db/schema.ts': 'export {};\n',
        'apps/chatbot/lib/db/migrations/0000.sql': 'select 1;\n',
        'apps/chatbot/lib/session.ts': "import { auth } from '@/app/(auth)/auth';\n\nexport const session = auth;\n",
        'apps/chatbot/package.json': JSON.stringify({
          name: 'chatbot',
          scripts: { 'db:migrate': 'npx tsx lib/db/schema.ts' },
          dependencies: { next: '16.2.10' },
        }),
        [`${project}/package.json`]: '{ "name": "web" }',
      });
      const rest = migrate(flat, 'apps/chatbot', project, '', { apply: true, rest: true });
      expect(rest.left.find((l) => l.path === 'apps/chatbot/lib/a.ts')?.why).toContain('rename one');
      expect(read(flat, `${project}/src/lib/a.ts`)).toBe('export const a = 3;\n');
      // an entry still to port stays, whatever imports it
      const auth = 'apps/chatbot/app/(auth)/auth.ts';
      expect(rest.left.find((l) => l.path === auth)?.why).toEndWith("putnami next migrate 'app/(auth)/auth.ts'");
      expect(existsSync(join(flat, project, 'src/app/(auth)/auth.ts'))).toBe(false);
      expect(rest.notes).toContain(
        `${project}/src/lib/session.ts: imports ${auth}, which stays in the app: port it, and the import follows`,
      );
      // a path a config or a script writes to code that lies under src/ now
      expect(rest.notes).toContain(
        `${project}/drizzle.config.ts: names lib/db/schema.ts, lib/db/migrations, under src/ in the project: edit the paths`,
      );
      expect(rest.notes).toContain(
        `${project}/package.json: the db:migrate script: names lib/db/schema.ts, under src/ in the project: edit the path`,
      );
      for (const path of ['vitest.config.ts', 'vitest.setup.ts', 'test/setup.ts', 'src/lib/unused.ts'])
        expect(existsSync(join(flat, project, path)), path).toBe(true);
    },
  );

  specTest(
    'carries the scripts that do not run Next.js, with the packages whose commands they run',
    {
      feature,
      requirement: 'rest-carries-the-scripts',
      check: 'migrate-rest-carries-the-scripts-and-their-tools',
    },
    () => {
      const root = unpack('umami.txtar', app);
      manifest(root, (pkg) => {
        pkg['scripts'] = {
          dev: 'dotenv run -- next dev',
          build: 'npm-run-all build:db build:app',
          'build:app': 'next build --turbo',
          'build:db': 'prisma generate',
          'next:check': 'node scripts/check-next.js',
          test: 'vitest run',
          postinstall: 'node patch.js',
        };
        Object.assign(pkg['devDependencies'] as object, { prisma: '^6.0.0', rollup: '^4.0.0' });
      });
      write(root, {
        [`${project}/package.json`]: '{ "name": "web", "scripts": { "dev": "putnami-dev", "build": "putnami-build" } }',
        [`${app}/node_modules/prisma/package.json`]: '{ "version": "6.19.0", "bin": { "prisma": "build/index.js" } }',
        [`${app}/node_modules/rollup/package.json`]: '{ "version": "4.1.0", "bin": { "rollup": "bin/rollup" } }',
        [`${app}/node_modules/vitest/package.json`]: '{ "version": "4.0.1", "bin": "./vitest.mjs" }',
      });
      const { notes, done } = migrate(root, app, project, '', { apply: true, rest: true });
      expect(done).toContain(`${project}/package.json: took the scripts build:db, next:check, test of the app`);
      expect(notes.some((n) => n.includes('the postinstall script of the app'))).toBe(true);
      const pkg = projectManifest(root);
      expect(pkg.scripts).toEqual({
        dev: 'putnami-dev',
        build: 'putnami-build',
        'build:db': 'prisma generate',
        'next:check': 'node scripts/check-next.js',
        test: 'vitest run',
      });
      expect(pkg.devDependencies).toMatchObject({ prisma: '6.19.0', vitest: '4.0.1' });
      expect(pkg.devDependencies.rollup).toBeUndefined();
      // the generated client imports it
      expect(pkg.dependencies['@prisma/client']).toBe('6.19.0');
      expect(notes).toContain(
        `${project}/package.json: the scripts dev, build:app of the app run Next.js: not carried`,
      );
      expect(notes).toContain(
        `${project}/package.json: keeps its own build script, where the app's ran \`npm-run-all build:db build:app\`: run its steps before the build: services.md#steps-before-the-build`,
      );
    },
  );

  specTest(
    'points the mocks and imports of a test at the migrated modules',
    { feature, requirement: 'tests-follow-the-code', check: 'the-mocks-of-a-test-follow-the-code' },
    () => {
      const root = unpack('umami.txtar', app);
      write(root, {
        // Umami's /q/[slug], a route outside /api with its test beside it
        [`${app}/src/app/(collect)/q/[slug]/route.ts`]:
          "import { POST } from '@/app/api/send/route';\n\nexport async function GET(request: Request) {\n  return POST(request);\n}\n",
        [`${app}/src/app/(collect)/q/[slug]/route.test.ts`]:
          "import { POST } from '@/app/api/send/route';\nimport { GET } from './route';\n\nvi.mock('@/app/api/send/route', () => ({\n  POST: vi.fn(),\n}));\n\nGET(POST);\n",
        [`${app}/src/lib/saved.test.ts`]:
          "import * as send from '@/app/api/send/route';\nimport { vi } from 'vitest';\n\nvi.mock('next/navigation', () => ({ useRouter: vi.fn() }));\nvi.mock('next/headers', () => ({}));\nconst actual = await vi.importActual<typeof import('@/app/api/send/route')>('@/app/api/send/route');\nrun(send, actual);\n",
        [`${app}/src/lib/config.test.ts`]:
          "import { unstable_doesMiddlewareMatch } from 'next/experimental/testing/server';\n",
        [`${app}/src/app/(main)/websites/page.test.tsx`]: "import Page from './page';\n\nrender(<Page />);\n",
      });
      migrate(root, app, project, '/api/send', { apply: true });
      migrate(root, app, project, '/q/:slug', { apply: true });
      const beside = read(root, `${project}/src/routes/q/[slug]/route.test.ts`);
      expect(beside).toContain("import { handlePOST as POST } from '@/api/send/route';");
      expect(beside).toContain("import { handleGET as GET } from './route';");
      expect(beside).toContain("vi.mock('@/api/send/route', () => ({\n  handlePOST: vi.fn(),\n}));");
      const pages = migrate(root, app, project, '/websites', { apply: true });
      const page = `${project}/src/app/(main)/websites/page`;
      expect(pages.notes).toContain(
        `${page}.test.tsx: renders the default export of ${page}.tsx, a builder of @putnami/web now, at line 1: export its component by name for the test: tooling.md#the-projects-own-tests`,
      );

      const { notes } = migrate(root, app, project, '', { apply: true, rest: true });
      const saved = read(root, `${project}/src/lib/saved.test.ts`);
      expect(saved).toContain("import * as sendRoute from '@/api/send/route';");
      expect(saved).toContain('const send = { ...sendRoute, POST: sendRoute.handlePOST };');
      expect(saved).toContain("vi.mock('@/lib/navigation', () => ({ useRouter: vi.fn() }));");
      expect(saved).toContain(
        "await vi.importActual<typeof import('@/api/send/route')>('@/api/send/route').then((m) => ({ ...m, POST: m.handlePOST }))",
      );
      expect(existsSync(join(root, project, 'src/lib/navigation.ts'))).toBe(true);
      expect(notes).toContain(
        `${project}/src/lib/saved.test.ts: mocks next/headers at line 6, which the migrated code no longer imports: mock what it imports: tooling.md#the-projects-own-tests`,
      );
      expect(notes.some((n) => n.startsWith(`${project}/src/lib/config.test.ts: imports next/experimental/`))).toBe(
        true,
      );
    },
  );
});

describe('migrate', () => {
  specTest(
    "replaces the template's not-found page with the app's",
    {
      feature,
      requirement: 'a-template-file-gives-way',
      check: 'the-not-found-page-of-the-app-replaces-the-template-one',
    },
    () => {
      const root = unpack('umami.txtar', app);
      const template =
        "import { notFound } from '@putnami/web';\n\nexport default notFound().render(() => <h1>404</h1>);\n";
      const target = `${project}/src/app/not-found.tsx`;
      const source = `${app}/src/app/not-found.tsx`;
      write(root, {
        [source]: 'export default function NotFound() {\n  return <p>Umami</p>;\n}\n',
        [target]: template,
        [`${TEMPLATES_DIR}/typescript-web/src/app/not-found.tsx`]: template,
      });
      const ported = () => buildPlan(root, app, project).entries.find((e) => e.path === source)?.ported;
      expect(ported()).toBe(false);
      migrate(root, app, project, 'src/app/not-found.tsx', { apply: true });
      expect(read(root, target)).toContain('notFound().render(function NotFound() {\n  return <p>Umami</p>;');
      // an edited one is the project's
      write(root, {
        [source]: 'export default function NotFound() {\n  return null;\n}\n',
        [target]: template.replace('404', 'Gone'),
      });
      expect(ported()).toBe(true);
      const kept = migrate(root, app, project, 'src/app/not-found.tsx', { apply: true });
      expect(read(root, target)).toContain('Gone');
      expect(kept.notes).toContain(`${source}: ${target} exists already; nothing written`);
    },
  );

  specTest(
    'takes the ambient declarations and the module type of the app with the first move',
    {
      feature,
      requirement: 'the-project-takes-what-types-and-runs-the-code',
      check: 'the-first-move-takes-declarations-and-the-module-type',
    },
    () => {
      const root = unpack('umami.txtar', app);
      manifest(root, (pkg) => Object.assign(pkg, { type: 'module', version: '3.5.1' }));
      write(root, {
        [`${app}/src/declaration.d.ts`]: "declare module 'next-intl' {\n  interface AppConfig {}\n}\n",
        [`${app}/next-env.d.ts`]: '/// <reference types="next" />\n',
        [`${project}/package.json`]: '{ "name": "web", "private": true, "scripts": {} }',
      });
      migrate(root, app, project, '/api/me', { apply: true });
      expect(read(root, `${project}/src/declaration.d.ts`)).toContain("declare module 'use-intl' {");
      expect(existsSync(join(root, project, 'next-env.d.ts'))).toBe(false);
      expect(Object.keys(projectManifest(root)).slice(0, 4)).toEqual(['name', 'private', 'type', 'scripts']);
      // the version the code reads is the app's
      write(root, {
        [`${app}/src/lib/version.ts`]: "import pkg from '../../package.json';\n\nexport const version = pkg.version;\n",
      });
      migrate(root, app, project, 'src/lib/version.ts', { apply: true });
      expect(read(root, `${project}/src/lib/version.ts`)).toContain("from '../../package.json'");
      expect(projectManifest(root).version).toBe('3.5.1');
      // a type the project gives stays
      write(root, { [`${project}/package.json`]: '{ "name": "web", "type": "commonjs" }' });
      migrate(root, app, project, '/websites', { apply: true });
      expect(projectManifest(root).type).toBe('commonjs');
    },
  );

  specTest(
    'replaces next-intl with use-intl at the version the app installs',
    {
      feature,
      requirement: 'next-intl-becomes-use-intl',
      check: 'next-intl-becomes-use-intl-at-its-version',
    },
    () => {
      const root = unpack('umami.txtar', app);
      manifest(root, (pkg) => Object.assign(pkg['dependencies'] as object, { 'next-intl': '^4.0.0' }));
      write(root, {
        [`${project}/package.json`]: '{ "name": "web" }',
        [`${app}/node_modules/next-intl/package.json`]: '{ "version": "4.14.9" }',
        [`${app}/src/lib/Providers.tsx`]:
          'import { NextIntlClientProvider, useTranslations } from \'next-intl\';\n\nexport const Providers = ({ children }) => (\n  <NextIntlClientProvider locale="en">{children}</NextIntlClientProvider>\n);\nexport { useTranslations };\n',
        [`${app}/src/lib/aliased.tsx`]:
          'import { NextIntlClientProvider as Intl } from \'next-intl\';\n\nexport const A = () => <Intl locale="en" />;\n',
        [`${app}/src/lib/bare.tsx`]:
          "import { NextIntlClientProvider } from 'next-intl';\n\nexport const B = () => <NextIntlClientProvider />;\nexport { NextIntlClientProvider };\nexport { useLocale } from 'next-intl';\n",
        [`${app}/src/lib/reexport.ts`]: "export { NextIntlClientProvider } from 'next-intl';\n",
        [`${app}/src/lib/server.ts`]:
          "import { getTranslations } from 'next-intl/server';\nexport { getTranslations };\n",
        [`${app}/src/i18n/request.ts`]:
          "import { getRequestConfig } from 'next-intl/server';\n\nexport default getRequestConfig(async () => ({ locale: 'en' }));\n",
      });
      expect(buildPlan(root, app, project).unreached.some((u) => u.path === `${app}/src/i18n/request.ts`)).toBe(true);
      const result = migrate(root, app, project, '', { apply: true, rest: true });
      const providers = read(root, `${project}/src/lib/Providers.tsx`);
      expect(providers).toContain("import { IntlProvider, useTranslations } from 'use-intl';");
      expect(providers).toContain('<IntlProvider locale="en">{children}</IntlProvider>');
      expect(read(root, `${project}/src/lib/aliased.tsx`)).toContain(
        "import { IntlProvider as Intl } from 'use-intl';",
      );
      // the names a module exports stay
      expect(read(root, `${project}/src/lib/reexport.ts`)).toContain(
        "export { IntlProvider as NextIntlClientProvider } from 'use-intl';",
      );
      expect(read(root, `${project}/src/lib/bare.tsx`)).toContain('export { IntlProvider as NextIntlClientProvider };');
      expect(result.notes).toContain(
        `${project}/src/lib/bare.tsx: <IntlProvider> takes its locale and messages as props, which next-intl read from its request configuration: mapping.md#next-intl`,
      );
      expect(projectManifest(root).dependencies).toMatchObject({ 'use-intl': '4.14.9' });
      expect(projectManifest(root).dependencies['next-intl']).toBeUndefined();
      expect(result.notes).toContain(`${project}/src/lib/server.ts: imports next-intl/server: mapping.md#next-intl`);
      expect(result.left.find((l) => l.path === `${app}/src/i18n/request.ts`)?.why).toContain('<IntlProvider>');
    },
  );

  specTest(
    'adds a package the app installs under the name of a builtin',
    {
      feature,
      requirement: 'a-package-named-as-a-builtin-is-added',
      check: 'a-package-named-as-a-builtin-is-added',
    },
    () => {
      const root = unpack('umami.txtar', app);
      manifest(root, (pkg) => Object.assign(pkg['dependencies'] as object, { punycode: '2.3.1' }));
      write(root, {
        [`${project}/package.json`]: '{ "name": "web" }',
        [`${app}/src/lib/domain.ts`]:
          "import { join } from 'path';\nimport { toUnicode } from 'punycode';\n\nexport const domain = (d: string) => join(toUnicode(d));\n",
      });
      migrate(root, app, project, 'src/lib/domain.ts', { apply: true });
      expect(projectManifest(root).dependencies).toEqual({ punycode: '2.3.1' });
    },
  );
});

describe('plan', () => {
  specTest(
    'names the headers Putnami sends by default and the steps of the build script',
    {
      feature,
      requirement: 'plan-names-what-the-platform-changes',
      check: 'the-plan-names-default-headers-and-build-steps',
    },
    () => {
      const root = unpack('umami.txtar', app);
      manifest(root, (pkg) => {
        pkg['scripts'] = {
          prebuild: 'node check.js',
          build: 'npm-run-all check:env build:app && pnpm run build:geo && next build',
          'build:app': 'next build --turbo',
        };
      });
      const plan = buildPlan(root, app, project);
      expect(plan.buildSteps).toEqual(['prebuild', 'check:env', 'pnpm run build:geo']);
      const rendered = renderPlan(plan);
      expect(rendered).toContain('runs `prebuild`, `check:env`, `pnpm run build:geo` beside `next build`');
      // the headers of the framework this workspace builds
      const defaults = readFileSync(
        join(import.meta.dir, '../node_modules/@putnami/application/src/http/security-headers.middleware.ts'),
        'utf8',
      );
      const names = [...(/const headerMap[^{]*\{([^}]*)\}/.exec(defaults)?.[1] ?? '').matchAll(/'([^']+)'/g)];
      expect(names.length).toBeGreaterThan(5);
      for (const [, name] of names) expect(rendered).toContain(`\`${name}`);
    },
  );

  specTest(
    'follows a call a module makes when it loads',
    {
      feature: 'migration/next-migration',
      requirement: 'plan-lists-runtime-needs',
      check: 'the-plan-follows-a-call-at-load',
    },
    () => {
      const root = unpack('umami.txtar', app);
      write(root, {
        // Umami's client: made in a function the module calls
        [`${app}/src/lib/prisma.ts`]:
          "import { PrismaClient } from '@prisma/client';\n\nfunction url() {\n  return process.env.DATABASE_URL;\n}\nfunction getClient() {\n  return new PrismaClient({ url: url() });\n}\nconst later = () => process.env.LATER;\nconst client = globalThis.client || getClient();\nexport default { client, later };\n",
      });
      const notes = buildPlan(root, app, project).entries.find((e) => e.path === `${app}/src/lib/prisma.ts`)?.notes;
      expect(notes?.some((n) => n.startsWith('reads process.env.DATABASE_URL when it loads'))).toBe(true);
      expect(notes?.some((n) => n.startsWith('makes a PrismaClient of @prisma/client when it loads'))).toBe(true);
    },
  );
});
