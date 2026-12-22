import { describe, expect } from 'bun:test';
import { mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { specTest } from '@putnami/spectest';
import { parse } from '../src/core/ast';
import { buildPlan, configKeys, PORTED_FILE, type Plan, recordPorted, renderPlan } from '../src/plan';
import { unpack } from './fixture';

const feature = 'migration/next-migration';

function write(root: string, path: string, text: string) {
  mkdirSync(dirname(join(root, path)), { recursive: true });
  writeFileSync(join(root, path), text);
}

describe('putnami next plan', () => {
  specTest(
    'lists each route and file with its counterpart, in order',
    { feature, requirement: 'plan-maps-each-file', check: 'the-plan-lists-each-route-with-its-counterpart-in-order' },
    () => {
      const root = unpack('chatbot.txtar', 'apps/chatbot');
      const plan = buildPlan(root, 'apps/chatbot', 'apps/web');
      const history = plan.entries.find((e) => e.path === 'apps/chatbot/app/(chat)/api/history/route.ts');
      expect(history).toMatchObject({
        kind: 'route',
        url: '/api/history',
        methods: ['GET', 'DELETE'],
        target: 'apps/web/src/api/history/route.ts',
        row: 'mapping.md#route-handlers',
        ported: false,
      });
      expect(plan.entries.find((e) => e.path === 'apps/chatbot/app/(chat)/chat/[id]/page.tsx')).toMatchObject({
        kind: 'page',
        url: '/chat/:id',
        target: 'apps/web/src/app/(chat)/chat/[id]/page.tsx',
      });
      expect(plan.entries.find((e) => e.path === 'apps/chatbot/app/(chat)/actions.ts')).toMatchObject({
        kind: 'action',
        row: 'mapping.md#server-actions',
      });
      expect(plan.entries.find((e) => e.path === 'apps/chatbot/proxy.ts')).toMatchObject({
        kind: 'middleware',
        target: 'apps/web/src/lib/proxy.ts',
      });
      expect(plan.entries.find((e) => e.path === 'apps/chatbot/app/(auth)/auth.ts')).toMatchObject({
        kind: 'auth',
        row: 'auth.md',
      });
      expect(plan.entries.find((e) => e.path === 'apps/chatbot/lib/errors.ts')).toMatchObject({
        kind: 'shared',
        target: 'apps/web/src/lib/errors.ts',
      });
      // shared modules first, pages last
      const kinds = plan.entries.map((e) => e.kind);
      expect(kinds.indexOf('shared')).toBeLessThan(kinds.indexOf('route'));
      expect(kinds.lastIndexOf('route')).toBeLessThan(kinds.indexOf('page'));
      expect(plan.done).toBe(false);
      expect(renderPlan(plan)).toContain(
        '| route | `apps/chatbot/app/(chat)/api/history/route.ts` | /api/history (GET, DELETE) | `apps/web/src/api/history/route.ts` |',
      );
      expect(renderPlan(plan)).toContain('its Next.js copy is deleted in the Finish step');
    },
  );

  specTest(
    'names the guided step of a layout, the middleware and a metadata export',
    { feature, requirement: 'plan-maps-each-file', check: 'the-plan-lists-each-route-with-its-counterpart-in-order' },
    () => {
      const root = unpack('chatbot.txtar', 'apps/chatbot');
      const plan = buildPlan(root, 'apps/chatbot', 'apps/web');
      const notesOf = (path: string) => plan.entries.find((e) => e.path === `apps/chatbot/${path}`)?.notes ?? [];
      expect(notesOf('app/(chat)/layout.tsx').some((n) => n.includes('layout().render()'))).toBe(true);
      expect(notesOf('app/layout.tsx')).toContain(
        'exports metadata: render <Title> and <Meta> of @putnami/web: pages.md#layouts',
      );
      const proxy = notesOf('proxy.ts');
      expect(proxy[0]).toContain('middleware.md');
      expect(proxy).toContain('imports next/server: middleware.md');
      expect(proxy.some((n) => n.includes('mapping.md#route-handlers'))).toBe(false);
    },
  );

  specTest(
    'leaves a module outside the app out of the entries',
    { feature, requirement: 'plan-maps-each-file', check: 'the-plan-lists-each-route-with-its-counterpart-in-order' },
    () => {
      const root = unpack('chatbot.txtar', 'apps/chatbot');
      write(root, 'packages/shared/greet.ts', "export const greet = 'hi';\n");
      write(
        root,
        'apps/chatbot/app/api/greet/route.ts',
        'import { greet } from "../../../../../packages/shared/greet";\nexport async function GET() {\n  return Response.json({ greet });\n}\n',
      );
      const plan = buildPlan(root, 'apps/chatbot', 'apps/web');
      expect(plan.entries.some((e) => e.path.startsWith('packages/'))).toBe(false);
      expect(plan.entries.some((e) => e.target.includes('greet.ts'))).toBe(false);
    },
  );

  specTest(
    'lists what has no counterpart',
    {
      feature,
      requirement: 'plan-lists-what-has-no-counterpart',
      check: 'the-plan-lists-the-constructs-with-no-counterpart',
    },
    () => {
      const root = unpack('chatbot.txtar');
      mkdirSync(join(root, 'app/api/files/[...path]'), { recursive: true });
      writeFileSync(
        join(root, 'app/api/files/[...path]/route.ts'),
        'export async function GET() {\n  return new Response();\n}\n',
      );
      mkdirSync(join(root, 'app/docs/[...slug]'), { recursive: true });
      writeFileSync(join(root, 'app/docs/[...slug]/page.tsx'), 'export default function Page() {\n  return null;\n}\n');
      const plan = buildPlan(root, '.', 'apps/web');
      const constructs = plan.noCounterpart.map((g) => g.construct);
      expect(constructs).toContain('a catch-all route handler');
      expect(
        plan.entries
          .find((e) => e.path === 'app/docs/[...slug]/page.tsx')
          ?.notes.some((n) => n.includes("params['*']")),
      ).toBe(true);
      expect(constructs).toContain('next.config images');
      expect(constructs).toContain('next.config reactCompiler');
      // a key with a counterpart is mapped, not listed here
      expect(constructs).not.toContain('next.config redirects');
    },
  );

  specTest(
    'reads the keys of the config next.config exports, and no other object',
    {
      feature,
      requirement: 'plan-lists-what-has-no-counterpart',
      check: 'the-plan-lists-the-constructs-with-no-counterpart',
    },
    () => {
      const keys = (text: string) => configKeys(parse('next.config.ts', text)).sort();
      expect(keys('const x = { headers: 1 };\nconst config = { images: {} };\nexport default config;\n')).toEqual([
        'images',
      ]);
      expect(keys('module.exports = withPlugin({ rewrites: async () => [] }, { headers: 1 });\n')).toEqual([
        'rewrites',
      ]);
      expect(
        keys('export default (phase) => {\n  const inner = { i18n: 1 };\n  return { redirects: 1 };\n};\n'),
      ).toEqual(['redirects']);
      expect(keys('module.exports = async (phase) => {\n  const c = { rewrites: 1 };\n  return c;\n};\n')).toEqual([
        'rewrites',
      ]);
      expect(keys('export default async function config() {\n  return { reactCompiler: true };\n}\n')).toEqual([
        'reactCompiler',
      ]);
    },
  );

  specTest(
    'maps the next.config keys with a counterpart, and the route handlers outside /api',
    {
      feature,
      requirement: 'plan-maps-next-config',
      check: 'the-plan-maps-the-next-config-keys-and-routes-outside-api',
    },
    () => {
      const root = unpack('chatbot.txtar', 'apps/chatbot');
      const route = 'export async function GET() {\n  return Response.json({});\n}\n';
      write(root, 'apps/chatbot/app/(auth)/auth/callback/route.ts', route);
      write(root, 'apps/chatbot/app/api/auth/callback/route.ts', route);
      write(
        root,
        'apps/chatbot/lib/base.ts',
        'export const base = process.env.NEXT_PUBLIC_BASE_PATH ?? "";\nexport const secret = process.env.AUTH_SECRET;\n',
      );
      write(
        root,
        'apps/chatbot/app/base/page.tsx',
        'import { base } from "@/lib/base";\nexport default function Page() {\n  return <p>{base}</p>;\n}\n',
      );
      const plan = buildPlan(root, 'apps/chatbot', 'apps/web');
      const rule = (key: string) => plan.nextConfig.find((c) => c.key === key)?.rule;
      expect(rule('redirects')).toContain('a middleware that answers the redirect');
      expect(rule('basePath')).toContain('services.md#nextconfig-keys');
      expect(rule('env')).toBe(
        'declare NEXT_PUBLIC_BASE_PATH under putnami.react.public in conf/.env.yaml: mapping.md#client-processenv-and-base-path',
      );
      expect(plan.publicEnv).toEqual(['NEXT_PUBLIC_BASE_PATH']);
      expect(plan.entries.find((e) => e.path === 'apps/chatbot/lib/base.ts')?.notes).toContain(
        'reads process.env.NEXT_PUBLIC_BASE_PATH, which Next.js inlined: declare it under putnami.react.public: mapping.md#client-processenv-and-base-path',
      );
      expect(renderPlan(plan)).toContain('## next.config');
      // a route handler outside /api goes to the second scan root, one under
      // it to src/api/: the two never share a counterpart
      const outside = plan.entries.find((e) => e.path === 'apps/chatbot/app/(auth)/auth/callback/route.ts');
      expect(outside?.target).toBe('apps/web/src/routes/auth/callback/route.ts');
      expect(outside?.notes[0]).toContain('api({ scanPath }) without prefix');
      expect(plan.entries.find((e) => e.path === 'apps/chatbot/app/api/auth/callback/route.ts')?.target).toBe(
        'apps/web/src/api/auth/callback/route.ts',
      );
      expect(plan.noCounterpart.some((g) => g.construct.includes('outside /api'))).toBe(false);
      const rewrites = configKeys(parse('next.config.ts', 'export default { rewrites: async () => [] };\n'));
      expect(rewrites).toEqual(['rewrites']);
    },
  );

  specTest(
    'records an entry ported by hand',
    { feature, requirement: 'plan-records-hand-ports', check: 'an-entry-recorded-as-ported-by-hand-reads-ported' },
    () => {
      const root = unpack('chatbot.txtar', 'apps/chatbot');
      const auth = (plan: Plan) => plan.entries.find((e) => e.path === 'apps/chatbot/app/(auth)/auth.ts');
      expect(auth(buildPlan(root, 'apps/chatbot', 'apps/web'))?.ported).toBe(false);
      expect(recordPorted(root, 'apps/chatbot', 'apps/web', ['app/(auth)/auth.ts'])).toEqual([
        'apps/chatbot/app/(auth)/auth.ts',
      ]);
      recordPorted(root, 'apps/chatbot', 'apps/web', ['/api/history']);
      expect(JSON.parse(readFileSync(join(root, 'apps/chatbot', PORTED_FILE), 'utf8'))).toEqual({
        ported: ['app/(auth)/auth.ts', 'app/(chat)/api/history/route.ts'],
      });
      const plan = buildPlan(root, 'apps/chatbot', 'apps/web');
      expect(auth(plan)).toMatchObject({ ported: true, byHand: true });
      expect(renderPlan(plan)).toContain(
        `| auth | \`apps/chatbot/app/(auth)/auth.ts\` |  | \`apps/web/src/app/(auth)/auth.ts\` | auth.md | ${auth(plan)?.modules} | by hand |`,
      );
      expect(plan.unreached.some((u) => u.path.endsWith(PORTED_FILE))).toBe(false);
      expect(() => recordPorted(root, 'apps/chatbot', 'apps/web', ['/nothing'])).toThrow(/names no entry/);
    },
  );

  specTest(
    'lists the files no entry reaches, by kind, and finds routes under hidden directories',
    { feature, requirement: 'plan-lists-unreached-files', check: 'the-plan-lists-the-files-no-entry-reaches-by-kind' },
    () => {
      const root = unpack('chatbot.txtar', 'apps/chatbot');
      const files: Record<string, string> = {
        'public/logo.svg': '<svg/>',
        'public/data/geo.json': '{}',
        'app/favicon.ico': '',
        'drizzle.config.ts': 'export default {};\n',
        'lib/db/migrations/0001_init.sql': 'create table t ();\n',
        'instrumentation.ts': 'export function register() {}\n',
        'docker/proxy.ts': 'export function proxy() {}\n',
        'components/unused.tsx': 'import { helper } from "@/lib/dead";\nexport const Unused = () => helper;\n',
        'lib/dead.ts': 'export const helper = 1;\n',
        'tests/helpers.ts': 'export const login = 1;\n',
        'tests/e2e/chat.test.ts': 'import { login } from "../helpers";\nlogin;\n',
        Dockerfile: 'FROM node\n',
        'app/.well-known/vercel/flags/route.ts': 'export async function GET() {\n  return Response.json({});\n}\n',
      };
      for (const [path, text] of Object.entries(files)) write(root, `apps/chatbot/${path}`, text);
      const plan = buildPlan(root, 'apps/chatbot', 'apps/web');
      const kindOf = (path: string) => plan.unreached.find((u) => u.path === `apps/chatbot/${path}`)?.kind;
      expect(kindOf('public/logo.svg')).toBe('public');
      expect(kindOf('public/data/geo.json')).toBe('public');
      expect(kindOf('app/favicon.ico')).toBe('metadata');
      expect(kindOf('drizzle.config.ts')).toBe('database');
      expect(kindOf('lib/db/migrations/0001_init.sql')).toBe('database');
      expect(kindOf('instrumentation.ts')).toBe('framework');
      expect(kindOf('docker/proxy.ts')).toBe('framework');
      expect(kindOf('components/unused.tsx')).toBe('source');
      expect(kindOf('lib/dead.ts')).toBe('source');
      expect(kindOf('tests/helpers.ts')).toBe('test');
      expect(kindOf('tests/e2e/chat.test.ts')).toBe('test');
      expect(kindOf('Dockerfile')).toBe('config');
      // the files the workspace handles are never listed, nor a reached module
      expect(kindOf('package.json')).toBeUndefined();
      expect(kindOf('next.config.ts')).toBeUndefined();
      expect(kindOf('lib/errors.ts')).toBeUndefined();
      // what only dead code or a test imports is no shared module
      const shared = plan.entries.filter((e) => e.kind === 'shared').map((e) => e.path);
      expect(shared).not.toContain('apps/chatbot/lib/dead.ts');
      expect(shared).not.toContain('apps/chatbot/tests/helpers.ts');
      expect(plan.entries.find((e) => e.path === 'apps/chatbot/app/.well-known/vercel/flags/route.ts')).toMatchObject({
        kind: 'route',
        url: '/.well-known/vercel/flags',
      });
      // the Putnami routers skip a hidden directory: the route is a decision
      expect(
        plan.noCounterpart.find((g) => g.path === 'apps/chatbot/app/.well-known/vercel/flags/route.ts')?.construct,
      ).toContain('hidden directory');
      const md = renderPlan(plan);
      expect(md).toContain('## Files no entry reaches');
      expect(md).toContain('- `apps/chatbot/public/`: 2 file(s)');
      expect(md).toContain('staticFiles()');
    },
  );

  specTest(
    'says when no route is left',
    { feature, requirement: 'plan-says-when-done', check: 'the-plan-is-done-when-no-page-or-route-is-left' },
    () => {
      const root = unpack('chatbot.txtar', 'apps/chatbot');
      rmSync(`${root}/apps/chatbot/app`, { recursive: true });
      const plan = buildPlan(root, 'apps/chatbot', 'apps/web');
      expect(plan.done).toBe(true);
      expect(renderPlan(plan)).toContain('No page, route handler or Pages Router source is left on Next.js');
    },
  );

  specTest(
    'is not done while a Pages Router source or a generated route is left',
    { feature, requirement: 'plan-says-when-done', check: 'the-plan-is-done-when-no-page-or-route-is-left' },
    () => {
      const root = unpack('chatbot.txtar', 'apps/chatbot');
      rmSync(`${root}/apps/chatbot/app`, { recursive: true });
      write(root, 'apps/chatbot/pages/index.tsx', 'export default function Home() {\n  return null;\n}\n');
      const pages = buildPlan(root, 'apps/chatbot', 'apps/web');
      expect(pages.done).toBe(false);
      expect(renderPlan(pages)).not.toContain('is left on Next.js: delete');
      rmSync(`${root}/apps/chatbot/pages`, { recursive: true });
      write(root, 'apps/chatbot/app/sitemap.ts', 'export default function sitemap() {\n  return [];\n}\n');
      expect(buildPlan(root, 'apps/chatbot', 'apps/web').done).toBe(false);
      rmSync(`${root}/apps/chatbot/app/sitemap.ts`);
      expect(buildPlan(root, 'apps/chatbot', 'apps/web').done).toBe(true);
    },
  );
});
