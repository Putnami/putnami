import { describe, expect } from 'bun:test';
import { mkdirSync, rmSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { specTest } from '@putnami/spectest';
import { parse } from '../src/core/ast';
import { buildPlan, configKeys, renderPlan } from '../src/plan';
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
      expect(constructs).toContain('next.config redirects');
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
    'lists the route handlers outside /api beside those under it',
    {
      feature,
      requirement: 'plan-lists-what-has-no-counterpart',
      check: 'the-plan-lists-the-constructs-with-no-counterpart',
    },
    () => {
      const root = unpack('chatbot.txtar', 'apps/chatbot');
      const route = 'export async function GET() {\n  return Response.json({});\n}\n';
      write(root, 'apps/chatbot/app/auth/callback/route.ts', route);
      write(root, 'apps/chatbot/app/api/auth/callback/route.ts', route);
      write(root, 'apps/chatbot/app/feed/route.ts', route);
      const gaps = buildPlan(root, 'apps/chatbot', 'apps/web').noCounterpart;
      expect(gaps.find((g) => g.path === 'apps/chatbot/app/auth/callback/route.ts')?.construct).toBe(
        'a route handler outside /api whose counterpart apps/web/src/api/auth/callback/route.ts is that of apps/chatbot/app/api/auth/callback/route.ts too',
      );
      expect(gaps.find((g) => g.path === 'apps/chatbot/app/feed/route.ts')?.construct).toContain(
        "api({ prefix: '/api' }) would serve its counterpart apps/web/src/api/feed/route.ts under /api",
      );
      expect(gaps.some((g) => g.path === 'apps/chatbot/app/api/auth/callback/route.ts')).toBe(false);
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
