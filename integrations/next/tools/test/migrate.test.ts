import { describe, expect } from 'bun:test';
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { specTest } from '@putnami/spectest';
import { migrate, renderResult } from '../src/migrate';
import { walkFiles } from '../src/core/files';
import { buildPlan, moduleTarget } from '../src/plan';
import { unpack } from './fixture';

const feature = 'migration/next-migration';
const app = 'apps/chatbot';
const project = 'apps/web';

function read(root: string, path: string): string {
  return readFileSync(join(root, path), 'utf8');
}

function write(root: string, path: string, text: string) {
  mkdirSync(dirname(join(root, path)), { recursive: true });
  writeFileSync(join(root, path), text);
}

describe('putnami next migrate', () => {
  specTest(
    "previews a route's move and writes nothing",
    { feature, requirement: 'migrate-previews-then-applies', check: 'a-migrate-without-apply-writes-nothing' },
    () => {
      const root = unpack('chatbot.txtar', app);
      const result = migrate(root, app, project, '/api/history', { apply: false });
      expect(result.selected).toEqual([`${app}/app/(chat)/api/history/route.ts`]);
      expect(result.moves).toContainEqual({
        from: `${app}/app/(chat)/api/history/route.ts`,
        to: `${project}/src/api/history/route.ts`,
        copy: false,
      });
      expect(result.moves).toContainEqual({
        from: `${app}/lib/errors.ts`,
        to: `${project}/src/lib/errors.ts`,
        copy: true,
      });
      expect(existsSync(join(root, project))).toBe(false);
      expect(renderResult(result, false)).toContain('Nothing was written');
    },
  );

  specTest(
    'moves a route handler and makes it an endpoint',
    {
      feature,
      requirement: 'migrate-moves-and-transforms',
      check: 'a-migrated-route-handler-is-an-endpoint-at-its-putnami-path',
    },
    () => {
      const root = unpack('chatbot.txtar', app);
      const result = migrate(root, app, project, `app/(chat)/api/history/route.ts`, { apply: true });
      const route = read(root, `${project}/src/api/history/route.ts`);
      expect(route).toContain('import { endpoint } from "@putnami/application";');
      expect(route).toContain('async function handleGET(request: Request)');
      expect(route).toContain('export const GET = endpoint().handle((ctx) => handleGET(ctx.req));');
      expect(route).not.toContain('next/server');
      // the route left the Next.js app; the module it imports was copied
      expect(existsSync(join(root, `${app}/app/(chat)/api/history/route.ts`))).toBe(false);
      expect(existsSync(join(root, `${app}/lib/errors.ts`))).toBe(true);
      expect(read(root, `${project}/src/lib/errors.ts`)).toBe(read(root, `${app}/lib/errors.ts`));
      expect(result.notes.some((n) => n.includes("api({ prefix: '/api' })"))).toBe(true);
      // the plan reports it moved; a second run moves nothing
      expect(
        buildPlan(root, app, project).entries.find((e) => e.target === `${project}/src/api/history/route.ts`),
      ).toBeUndefined();
      expect(() => migrate(root, app, project, '/api/history', { apply: true })).toThrow(/names no route or file/);
    },
  );

  specTest(
    'rewrites the relative imports a move breaks',
    {
      feature,
      requirement: 'migrate-moves-and-transforms',
      check: 'a-migrated-route-handler-is-an-endpoint-at-its-putnami-path',
    },
    () => {
      const root = unpack('chatbot.txtar', app);
      write(root, `${app}/app/api/ping/helper.ts`, "export const pong = 'pong';\n");
      write(
        root,
        `${app}/app/api/ping/route.ts`,
        `import { pong } from "./helper";\nimport { ChatbotError } from "../../../lib/errors";\nexport async function GET() {\n  return Response.json({ pong, e: ChatbotError.name });\n}\n`,
      );
      migrate(root, app, project, '/api/ping', { apply: true });
      const route = read(root, `${project}/src/api/ping/route.ts`);
      // the helper beside the route, which nothing else imports, moved with it
      expect(route).toContain(`from "./helper"`);
      expect(existsSync(join(root, `${project}/src/api/ping/helper.ts`))).toBe(true);
      expect(existsSync(join(root, `${app}/app/api/ping/helper.ts`))).toBe(false);
      expect(route).toContain(`from "../../lib/errors"`);
      expect(route).toContain('export const GET = endpoint().handle(() => handleGET());');
    },
  );

  specTest(
    'points imports at the copies an earlier migrate made, require calls included',
    {
      feature,
      requirement: 'migrate-moves-and-transforms',
      check: 'a-migrated-route-handler-is-an-endpoint-at-its-putnami-path',
    },
    () => {
      const root = unpack('chatbot.txtar', app);
      write(root, `${app}/lib/mock.ts`, 'export const mock = 1;\n');
      write(
        root,
        `${app}/app/api/one/route.ts`,
        `import { ChatbotError } from "../../../lib/errors";\nexport async function GET() {\n  return Response.json({ e: ChatbotError.name });\n}\n`,
      );
      write(
        root,
        `${app}/app/api/two/route.ts`,
        `import { ChatbotError } from "../../../lib/errors";\nconst { mock } = require("../../../lib/mock");\nexport async function GET() {\n  return Response.json({ e: ChatbotError.name, mock });\n}\n`,
      );
      migrate(root, app, project, '/api/one', { apply: true });
      migrate(root, app, project, '/api/two', { apply: true });
      const two = read(root, `${project}/src/api/two/route.ts`);
      expect(two).toContain(`from "../../lib/errors"`);
      expect(two).toContain(`require("../../lib/mock")`);
      expect(two).not.toContain('chatbot');
    },
  );

  specTest(
    'keeps modules beside their route and names what blocks a move',
    { feature, requirement: 'migrate-lists-what-is-left', check: 'a-migrate-lists-the-guided-steps-left' },
    () => {
      const root = unpack('chatbot.txtar', app);
      write(root, `${project}/src/app/layout.tsx`, 'export default function Layout() { return null; }\n');
      const plan = buildPlan(root, app, project);
      expect(plan.entries.find((e) => e.path === `${app}/app/(chat)/api/chat/schema.ts`)?.target).toBe(
        `${project}/src/api/chat/schema.ts`,
      );
      const layout = migrate(root, app, project, `app/layout.tsx`, { apply: false });
      expect(layout.notes.some((n) => n.includes("project template's root layout"))).toBe(true);
      const actions = migrate(root, app, project, `app/(chat)/actions.ts`, { apply: false });
      expect(actions.notes.some((n) => n.includes('mapping.md#server-actions'))).toBe(true);
    },
  );

  specTest(
    'wraps a page and reads its awaited params with hooks',
    {
      feature,
      requirement: 'migrate-moves-and-transforms',
      check: 'a-migrated-route-handler-is-an-endpoint-at-its-putnami-path',
    },
    () => {
      const root = unpack('chatbot.txtar', app);
      write(
        root,
        `${app}/app/docs/[slug]/page.tsx`,
        `import Link from "next/link";\nexport default async function Page({ params }: { params: Promise<{ slug: string }> }) {\n  const { slug } = await params;\n  return <Link href={"/docs/" + slug}>{slug}</Link>;\n}\n`,
      );
      const result = migrate(root, app, project, '/docs/:slug', { apply: true });
      const page = read(root, `${project}/src/app/docs/[slug]/page.tsx`);
      expect(page).toContain('export default page().render(');
      expect(page).toContain('useParams<{ slug: string }>()');
      expect(page).toContain('<Link to=');
      expect(page).toContain('@putnami/web');
      expect(page).not.toContain('next/link');
      expect(result.changes.map((c) => c.path)).toContain(`${project}/src/app/docs/[slug]/page.tsx`);
    },
  );

  specTest(
    'rewrites the alias imports whose target lands elsewhere',
    {
      feature,
      requirement: 'migrate-moves-and-transforms',
      check: 'a-migrated-route-handler-is-an-endpoint-at-its-putnami-path',
    },
    () => {
      const root = unpack('chatbot.txtar', app);
      migrate(root, app, project, '/api/history', { apply: true });
      const route = read(root, `${project}/src/api/history/route.ts`);
      // a module of app/ keeps its path under src/app/, so its alias import holds
      expect(route).toContain('import { auth } from "@/app/(auth)/auth";');
      expect(route).toContain('import { ChatbotError } from "@/lib/errors";');
      expect(read(root, `${project}/src/app/(auth)/auth.ts`)).toContain('from "./auth.config"');
      // a module of the api folder lands beside its routes, under src/api/
      write(
        root,
        `${app}/app/(chat)/limits/page.tsx`,
        'import { postRequestBodySchema } from "@/app/(chat)/api/chat/schema";\nexport default function Page() {\n  return <p>{String(postRequestBodySchema)}</p>;\n}\n',
      );
      migrate(root, app, project, '/limits', { apply: true });
      expect(read(root, `${project}/src/app/(chat)/limits/page.tsx`)).toContain('from "@/api/chat/schema"');
    },
  );

  specTest(
    'moves route handlers and pages, and copies every other entry',
    {
      feature,
      requirement: 'migrate-moves-and-transforms',
      check: 'a-migrate-moves-route-handlers-and-pages-and-copies-the-rest',
    },
    () => {
      const root = unpack('chatbot.txtar', app);
      const shared = migrate(root, app, project, 'lib/errors.ts', { apply: true });
      expect(shared.moves).toEqual([{ from: `${app}/lib/errors.ts`, to: `${project}/src/lib/errors.ts`, copy: true }]);
      expect(shared.done.some((n) => n.includes('the Finish step deletes it from the app'))).toBe(true);
      for (const selector of ['app/(auth)/auth.ts', 'proxy.ts', 'app/(chat)/layout.tsx', 'app/(chat)/actions.ts']) {
        const result = migrate(root, app, project, selector, { apply: true });
        expect(result.moves.length).toBeGreaterThan(0);
        expect(result.moves.every((m) => m.copy)).toBe(true);
        expect(existsSync(join(root, app, selector))).toBe(true);
      }
      // next/script lost its strategy prop, and nothing else of its element
      const layout = read(root, `${project}/src/app/(chat)/layout.tsx`);
      expect(layout).toContain('src="https://cdn.jsdelivr.net/pyodide/v0.23.4/full/pyodide.js"');
      expect(layout).not.toContain('strategy=');
      expect(layout).toContain('import { auth } from "../(auth)/auth";');
      const plan = buildPlan(root, app, project);
      expect(plan.entries.find((e) => e.path === `${app}/lib/errors.ts`)?.ported).toBe(true);
      expect(plan.entries.find((e) => e.path === `${app}/proxy.ts`)?.ported).toBe(true);
      // a page moves out of the app
      const home = migrate(root, app, project, '/', { apply: true });
      expect(home.selected).toEqual([`${app}/app/(chat)/page.tsx`]);
      expect(home.moves).toEqual([
        { from: `${app}/app/(chat)/page.tsx`, to: `${project}/src/app/(chat)/page.tsx`, copy: false },
      ]);
      expect(existsSync(join(root, `${app}/app/(chat)/page.tsx`))).toBe(false);
    },
  );

  specTest(
    'takes a URL for its page or route handler, and a path only when it names one',
    {
      feature,
      requirement: 'migrate-moves-and-transforms',
      check: 'a-migrate-moves-route-handlers-and-pages-and-copies-the-rest',
    },
    () => {
      const root = unpack('chatbot.txtar', app);
      const selected = (selector: string) => migrate(root, app, project, selector, { apply: false }).selected;
      expect(selected('/')).toEqual([`${app}/app/(chat)/page.tsx`]);
      expect(selected('/chat/:id')).toEqual([`${app}/app/(chat)/chat/[id]/page.tsx`]);
      expect(selected('/api/history/')).toEqual([`${app}/app/(chat)/api/history/route.ts`]);
      expect(selected(`/${app}/lib/errors.ts`)).toEqual([`${app}/lib/errors.ts`]);
      expect(() => selected('/nothing/here')).toThrow(/names no route or file/);
      expect(() => selected('./')).toThrow(/names no route or file/);
      expect(() => selected('../x')).toThrow(/names no route or file/);
    },
  );

  specTest(
    'strips next/image and next/script props from their elements only',
    {
      feature,
      requirement: 'migrate-moves-and-transforms',
      check: 'a-migrated-route-handler-is-an-endpoint-at-its-putnami-path',
    },
    () => {
      const root = unpack('chatbot.txtar', app);
      write(
        root,
        `${app}/app/gallery/page.tsx`,
        `import Image from "next/image";\nimport Script from "next/script";\n\nexport default function Page() {\n  return (\n    <div>\n      <Image src="/a.png" alt="a" width={10} height={10} priority />\n      <Image\n        src="/b.png" alt="logo" priority\n        width={10} height={10} />\n      <Image priority src="/c.png" alt="c" />\n      <Script src="https://x.test/s.js" strategy="afterInteractive" />\n    </div>\n  );\n}\n`,
      );
      migrate(root, app, project, '/gallery', { apply: true });
      const page = read(root, `${project}/src/app/gallery/page.tsx`);
      expect(page).toContain('      <img src="/a.png" alt="a" width={10} height={10} />\n');
      expect(page).toContain('      <img\n        src="/b.png" alt="logo"\n        width={10} height={10} />\n');
      expect(page).toContain('      <img src="/c.png" alt="c" />\n');
      expect(page).toContain('      <Script src="https://x.test/s.js" />\n');
      expect(page).toContain('import { page, Script } from "@putnami/web";');
    },
  );

  specTest(
    'makes the handlers of a local export list endpoints, and names those it cannot',
    { feature, requirement: 'migrate-lists-what-is-left', check: 'a-migrate-lists-the-guided-steps-left' },
    () => {
      const root = unpack('chatbot.txtar', app);
      write(
        root,
        `${app}/app/api/named/route.ts`,
        'import type { NextRequest } from "next/server";\n\nasync function GET(request: NextRequest) {\n  const { nextUrl } = request;\n  return Response.json({ path: nextUrl.pathname });\n}\n\nexport { GET };\n',
      );
      write(
        root,
        `${app}/app/api/both/route.ts`,
        'const handlers = { GET: async () => Response.json({}), POST: async () => Response.json({}) };\nexport const { GET, POST } = handlers;\n',
      );
      const named = migrate(root, app, project, '/api/named', { apply: true });
      const route = read(root, `${project}/src/api/named/route.ts`);
      expect(route).toContain('async function handleGET(request: Request)');
      expect(route).toContain('export const GET = endpoint().handle((ctx) => handleGET(ctx.req));');
      expect(route).not.toContain('export { GET }');
      expect(route).not.toContain('next/server');
      expect(named.notes).toContain(
        `${project}/src/api/named/route.ts: destructures nextUrl at line 4: read new URL(request.url) in its place`,
      );
      const both = migrate(root, app, project, '/api/both', { apply: false });
      expect(both.notes).toContain(
        `${project}/src/api/both/route.ts: GET is destructured from \`handlers\`: make it an endpoint by hand`,
      );
      expect(both.notes).toContain(
        `${project}/src/api/both/route.ts: POST is destructured from \`handlers\`: make it an endpoint by hand`,
      );
    },
  );

  specTest(
    'leaves a module outside the app where it is',
    {
      feature,
      requirement: 'migrate-moves-and-transforms',
      check: 'a-migrate-moves-route-handlers-and-pages-and-copies-the-rest',
    },
    () => {
      const root = unpack('chatbot.txtar', app);
      write(root, 'packages/shared/greet.ts', "export const greet = 'hi';\n");
      write(
        root,
        `${app}/app/(chat)/api/greet/route.ts`,
        'import { greet } from "../../../../../../packages/shared/greet";\nexport async function GET() {\n  return Response.json({ greet });\n}\n',
      );
      const result = migrate(root, app, project, '/api/greet', { apply: true });
      expect(result.moves.map((m) => m.from)).toEqual([`${app}/app/(chat)/api/greet/route.ts`]);
      expect(read(root, `${project}/src/api/greet/route.ts`)).toContain(
        'import { greet } from "../../../../../packages/shared/greet";',
      );
      expect(result.notes.some((n) => n.includes('outside the app, which stays where it is'))).toBe(true);
      expect(result.changes.every((c) => c.path.startsWith(`${project}/`))).toBe(true);
      expect(existsSync(join(root, 'packages/shared/greet.ts'))).toBe(true);
    },
  );

  specTest(
    'lists the guided step of a layout, the middleware and a metadata export',
    { feature, requirement: 'migrate-lists-what-is-left', check: 'a-migrate-lists-the-guided-steps-left' },
    () => {
      const root = unpack('chatbot.txtar', app);
      write(
        root,
        `${app}/app/settings/layout.tsx`,
        'export default async function Layout({ children }: { children: React.ReactNode }) {\n  return <>{children}</>;\n}\n',
      );
      const layout = migrate(root, app, project, 'app/settings/layout.tsx', { apply: false });
      expect(
        layout.notes.some(
          (n) =>
            n.startsWith(
              `${project}/src/app/settings/layout.tsx: a layout: wrap its default export in layout().render()`,
            ) && n.endsWith('pages.md#layouts'),
        ),
      ).toBe(true);
      // a layout the codemod ports keeps the steps of its server reads
      const chat = migrate(root, app, project, 'app/(chat)/layout.tsx', { apply: false });
      expect(chat.notes).toContain(`${project}/src/app/(chat)/layout.tsx: imports next/headers: pages.md`);
      const proxy = migrate(root, app, project, 'proxy.ts', { apply: false });
      expect(proxy.notes).toContain(
        `${project}/src/lib/proxy.ts: a middleware: make it an http() middleware that main.ts registers: middleware.md`,
      );
      expect(proxy.notes).toContain(`${project}/src/lib/proxy.ts: imports next/server: middleware.md`);
      write(
        root,
        `${app}/app/about/page.tsx`,
        'export const metadata = { title: "About", description: "Who we are" };\n\nexport default function Page() {\n  return null;\n}\n',
      );
      const about = migrate(root, app, project, '/about', { apply: false });
      expect(about.notes).toContain(
        `${project}/src/app/about/page.tsx: exports metadata, which holds more than a title of string literals: render <Title> and <Meta> of @putnami/web: pages.md#layouts`,
      );
    },
  );

  specTest(
    'lists what is left by hand',
    { feature, requirement: 'migrate-lists-what-is-left', check: 'a-migrate-lists-the-guided-steps-left' },
    () => {
      const root = unpack('chatbot.txtar', app);
      const result = migrate(root, app, project, '/api/files/upload', { apply: false });
      expect(result.notes.some((n) => n.includes('maxBodySize'))).toBe(true);
      expect(result.notes.some((n) => n.includes('auth.md') || n.includes('imports next-auth'))).toBe(false);
    },
  );

  specTest(
    'moves the files beside a route with it, and copies those the app still imports',
    { feature, requirement: 'migrate-carries-co-located-files', check: 'a-moved-route-takes-its-co-located-files' },
    () => {
      const root = unpack('chatbot.txtar', app);
      const dir = `${app}/app/api/send`;
      write(root, `${dir}/schema.ts`, 'export const schema = 1;\n');
      write(root, `${dir}/contract.ts`, 'export const contract = { path: "/api/send" };\n');
      write(root, `${dir}/route.test.ts`, 'import { POST } from "./route";\nPOST;\n');
      write(
        root,
        `${dir}/route.ts`,
        'import { schema } from "./schema";\nexport async function POST() {\n  return Response.json({ schema });\n}\n',
      );
      write(root, `${dir}/fields.ts`, 'export const fields = 1;\n');
      // a page left on Next.js still imports the schema, and a file beside
      // the route that the route does not import
      write(
        root,
        `${app}/app/form/page.tsx`,
        'import { schema } from "../api/send/schema";\nimport { fields } from "../api/send/fields";\nexport default function Page() {\n  return <p>{schema}{fields}</p>;\n}\n',
      );
      const result = migrate(root, app, project, '/api/send', { apply: true });
      expect(result.moves).toEqual([
        { from: `${dir}/route.ts`, to: `${project}/src/api/send/route.ts`, copy: false },
        { from: `${dir}/contract.ts`, to: `${project}/src/api/send/contract.ts`, copy: false },
        { from: `${dir}/fields.ts`, to: `${project}/src/api/send/fields.ts`, copy: true },
        { from: `${dir}/route.test.ts`, to: `${project}/src/api/send/route.test.ts`, copy: false },
        { from: `${dir}/schema.ts`, to: `${project}/src/api/send/schema.ts`, copy: true },
      ]);
      expect(existsSync(join(root, `${dir}/route.test.ts`))).toBe(false);
      expect(existsSync(join(root, `${dir}/schema.ts`))).toBe(true);
      expect(read(root, `${project}/src/api/send/route.test.ts`)).toContain('from "./route"');
    },
  );

  specTest(
    'gives a module one counterpart, whichever move copies it',
    { feature, requirement: 'migrate-carries-co-located-files', check: 'a-module-has-one-counterpart' },
    () => {
      const root = unpack('chatbot.txtar', app);
      write(root, `${app}/app/(main)/reports/chart.tsx`, 'export const Chart = () => null;\n');
      write(root, `${app}/public/geo.json`, '{}\n');
      write(
        root,
        `${app}/app/(main)/reports/page.tsx`,
        'import { Chart } from "./chart";\nexport default function Page() {\n  return <Chart />;\n}\n',
      );
      write(
        root,
        `${app}/app/(main)/reports/layout.tsx`,
        'import { Chart } from "./chart";\nexport default function Layout() {\n  return <Chart />;\n}\n',
      );
      write(
        root,
        `${app}/app/dashboard/page.tsx`,
        'import { Chart } from "@/app/(main)/reports/chart";\nimport geo from "@/public/geo.json";\nexport default function Page() {\n  return <Chart data={geo} />;\n}\n',
      );
      const first = migrate(root, app, project, '/dashboard', { apply: true });
      expect(first.moves).toContainEqual({
        from: `${app}/app/(main)/reports/chart.tsx`,
        to: `${project}/src/app/(main)/reports/chart.tsx`,
        copy: true,
      });
      // a file of public/ goes where the folder goes
      expect(first.moves).toContainEqual({
        from: `${app}/public/geo.json`,
        to: `${project}/public/geo.json`,
        copy: true,
      });
      // the page beside it reaches the same copy, through another path
      const second = migrate(root, app, project, '/reports', { apply: true });
      expect(second.moves.map((m) => m.to)).toEqual([`${project}/src/app/(main)/reports/page.tsx`]);
      expect(walkFiles(root, project).filter((f) => f.endsWith('chart.tsx'))).toEqual([
        `${project}/src/app/(main)/reports/chart.tsx`,
      ]);
      // a name a Putnami router reads as a route file goes where none looks
      const target = (path: string) => moduleTarget(project, app, `${app}/app`, `${app}/${path}`);
      expect(target('app/api/items/get.ts')).toBe(`${project}/src/lib/api/items/get.ts`);
      expect(target('app/(main)/reports/loader.ts')).toBe(`${project}/src/lib/main/reports/loader.ts`);
      // two modules with one counterpart are listed and never carried
      write(root, `${app}/app/(admin)/api/util.ts`, 'export const who = "admin";\n');
      write(root, `${app}/app/(public)/api/util.ts`, 'export const who = "public";\n');
      write(
        root,
        `${app}/app/(public)/api/two/route.ts`,
        'import { who } from "../util";\nexport async function GET() {\n  return Response.json({ who });\n}\n',
      );
      expect(
        buildPlan(root, app, project).noCounterpart.find((g) => g.path === `${app}/app/(admin)/api/util.ts`)?.construct,
      ).toBe(`its counterpart ${project}/src/api/util.ts is that of ${app}/app/(public)/api/util.ts too: rename one`);
      expect(() => migrate(root, app, project, '/api/two', { apply: false })).toThrow(/refusing to carry/);
      // nor one placed under src/lib/ that meets a file of the app's lib/
      write(root, `${app}/app/api/items/get.ts`, 'export const get = "route folder";\n');
      write(root, `${app}/lib/api/items/get.ts`, 'export const get = "lib";\n');
      expect(
        buildPlan(root, app, project).noCounterpart.some(
          (g) => g.path === `${app}/lib/api/items/get.ts` && g.construct.includes(`${app}/app/api/items/get.ts`),
        ),
      ).toBe(true);
    },
  );

  specTest(
    "rewrites the project's imports of a moved route, and names the app files left that import it",
    {
      feature,
      requirement: 'migrate-rewrites-imports-of-moved-modules',
      check: 'a-migrate-rewrites-the-imports-of-a-moved-module',
    },
    () => {
      const root = unpack('chatbot.txtar', app);
      write(
        root,
        `${app}/app/api/send/route.ts`,
        'export async function POST(request: Request) {\n  return Response.json({ url: request.url });\n}\n',
      );
      write(
        root,
        `${app}/lib/dispatch.ts`,
        'import { POST } from "@/app/api/send/route";\nexport const send = POST;\nexport const load = () => import("@/app/api/send/route");\n',
      );
      write(
        root,
        `${app}/app/api/batch/route.ts`,
        'import { POST as send } from "@/app/api/send/route";\nexport async function POST(request: Request) {\n  return send(request);\n}\n',
      );
      // an earlier copy points at the route in the app
      migrate(root, app, project, 'lib/dispatch.ts', { apply: true });
      expect(read(root, `${project}/src/lib/dispatch.ts`)).toContain('"../../../chatbot/app/api/send/route"');
      const send = migrate(root, app, project, '/api/send', { apply: true });
      const dispatch = read(root, `${project}/src/lib/dispatch.ts`);
      expect(dispatch).toContain('import { handlePOST as POST } from "../api/send/route";');
      expect(dispatch).toContain('import("../api/send/route").then((m) => ({ ...m, POST: m.handlePOST }))');
      expect(send.notes).toContain(
        `${app}/app/api/batch/route.ts: imports ${app}/app/api/send/route.ts, which moved to ${project}/src/api/send/route.ts: migrate it too, or import the moved file`,
      );
      expect(read(root, `${project}/src/api/send/route.ts`)).toContain('export async function handlePOST(');
      // a namespace import reads the handlers
      write(
        root,
        `${app}/app/api/ns/route.ts`,
        'import * as send from "@/app/api/send/route";\nexport async function GET(request: Request) {\n  return send.POST(request);\n}\n',
      );
      migrate(root, app, project, '/api/ns', { apply: true });
      expect(read(root, `${project}/src/api/ns/route.ts`)).toContain('return send.handlePOST(request);');
      // one used as a whole keeps the endpoints, which migrate names
      write(
        root,
        `${app}/app/api/whole/route.ts`,
        'import * as send from "@/app/api/send/route";\nexport async function GET() {\n  return Response.json(Object.keys(send));\n}\n',
      );
      const whole = migrate(root, app, project, '/api/whole', { apply: false });
      expect(whole.notes.some((n) => n.includes('as a module, at line 1: call its handle<METHOD> exports'))).toBe(true);
      // a route moved later finds the route that left the app
      migrate(root, app, project, '/api/batch', { apply: true });
      expect(read(root, `${project}/src/api/batch/route.ts`)).toContain(
        'import { handlePOST as send } from "@/api/send/route";',
      );
    },
  );

  specTest(
    'adds the packages the moved code imports to the project, at the version installed for the app',
    { feature, requirement: 'migrate-adds-dependencies', check: 'a-migrate-adds-the-imported-packages-to-the-project' },
    () => {
      const root = unpack('chatbot.txtar', app);
      write(
        root,
        `${app}/package.json`,
        JSON.stringify({
          name: 'chatbot',
          dependencies: {
            next: '16.2.10',
            sonner: '^2.0.0',
            zod: '^4.0.0',
            '@ai-sdk/react': '^2.0.0',
            lodash: '^4.0.0',
            '@acme/ui': 'workspace:*',
            'my-lodash': 'npm:lodash@^4.17.0',
            local: 'file:../local',
          },
          devDependencies: { '@types/lodash': '^4.0.0' },
        }),
      );
      write(root, `${app}/node_modules/sonner/package.json`, '{"name":"sonner","version":"2.0.7"}');
      write(root, 'node_modules/@ai-sdk/react/package.json', '{"name":"@ai-sdk/react","version":"2.0.30"}');
      write(
        root,
        `${project}/package.json`,
        '{\n  "name": "web",\n  "dependencies": {\n    "zod": "catalog:"\n  }\n}\n',
      );
      write(
        root,
        `${app}/app/api/toast/route.ts`,
        'import { readFileSync } from "node:fs";\nimport { ui } from "@acme/ui";\nimport my from "my-lodash";\nimport local from "local";\nimport { toast } from "sonner";\nimport { z } from "zod";\nimport { useChat } from "@ai-sdk/react/hooks";\nimport { chunk } from "lodash";\nimport { left } from "left-pad";\nimport { NextResponse } from "next/server";\nexport async function GET() {\n  return NextResponse.json({ toast, z, useChat, chunk, left, readFileSync, ui, my, local });\n}\n',
      );
      const preview = migrate(root, app, project, '/api/toast', { apply: false });
      // a spec that names no registry version is kept as the app wrote it
      expect(preview.dependencies).toEqual([
        { name: '@acme/ui', version: 'workspace:*', dev: false },
        { name: '@ai-sdk/react', version: '2.0.30', dev: false },
        { name: 'lodash', version: '^4.0.0', dev: false },
        { name: '@types/lodash', version: '^4.0.0', dev: true },
        { name: 'my-lodash', version: 'npm:lodash@^4.17.0', dev: false },
        { name: 'sonner', version: '2.0.7', dev: false },
      ]);
      expect(preview.notes.some((n) => n.includes('local (file:../local, a path from the app)'))).toBe(true);
      expect(renderResult(preview, false)).toContain('add sonner@2.0.7');
      expect(read(root, `${project}/package.json`)).not.toContain('sonner');
      const result = migrate(root, app, project, '/api/toast', { apply: true });
      expect(JSON.parse(read(root, `${project}/package.json`))).toEqual({
        name: 'web',
        dependencies: {
          '@acme/ui': 'workspace:*',
          '@ai-sdk/react': '2.0.30',
          lodash: '^4.0.0',
          'my-lodash': 'npm:lodash@^4.17.0',
          sonner: '2.0.7',
          zod: 'catalog:',
        },
        devDependencies: { '@types/lodash': '^4.0.0' },
      });
      expect(
        result.notes.some((n) =>
          n.includes('left-pad, local (file:../local, a path from the app), which apps/chatbot/package.json'),
        ),
      ).toBe(true);
    },
  );

  specTest(
    'refuses a route handler for a framework that answers a returned Response as JSON',
    {
      feature,
      requirement: 'migrate-checks-the-framework',
      check: 'a-migrate-refuses-a-route-handler-for-an-older-framework',
    },
    () => {
      const route = `${app}/app/(chat)/api/history/route.ts`;
      for (const [installed, needs] of [
        ['0.7.1', 'installs @putnami/application 0.7.1'],
        ['0.7.2-20261218091544-4c544c661', 'installs @putnami/application 0.7.2-20261218091544-4c544c661'],
        [null, 'has no @putnami/application installed'],
      ] as const) {
        const root = unpack('chatbot.txtar', app, installed);
        for (const apply of [false, true]) expect(() => migrate(root, app, project, route, { apply })).toThrow(needs);
        expect(existsSync(join(root, project, 'src'))).toBe(false);
        expect(existsSync(join(root, route))).toBe(true);
        // what a route handler does not run through passes: a page, and a
        // migrate that skips the route-handlers codemod
        expect(() => migrate(root, app, project, route, { apply: false, codemods: ['server-only'] })).not.toThrow();
      }
      for (const installed of [
        '0.7.2-20261218102647-98d5f3345',
        '0.7.2-20261218203319-7bc665411',
        '0.7.2-20261219120029-c50acfb7f',
        '0.7.2',
        '0.8.0',
      ]) {
        const root = unpack('chatbot.txtar', app, installed);
        expect(() => migrate(root, app, project, route, { apply: false })).not.toThrow();
      }
      // the installed copy nearest the project wins
      const root = unpack('chatbot.txtar', app, '0.8.0');
      write(root, `${project}/node_modules/@putnami/application/package.json`, '{"version":"0.7.1"}');
      expect(() => migrate(root, app, project, route, { apply: false })).toThrow('0.7.1');
    },
  );
});
