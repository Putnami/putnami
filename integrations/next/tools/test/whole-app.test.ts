// A whole Next.js app moved in few commands: a folder or a kind at once, what
// stays and is named, and what the project needs to build and lint after it.
import { describe, expect } from 'bun:test';
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { specTest } from '@putnami/spectest';
import ts from 'typescript';
import { parse } from '../src/core/ast';
import { isSource, walkFiles } from '../src/core/files';
import { migrate, renderResult } from '../src/migrate';
import { buildPlan, renderPlan } from '../src/plan';
import { unpack } from './fixture';

const migration = 'migration/next-migration';
const leftovers = 'migration/next-leftovers';
const app = 'apps/umami';
const project = 'apps/web';

function read(root: string, path: string): string {
  return readFileSync(join(root, path), 'utf8');
}

function write(root: string, files: Record<string, string>) {
  for (const [path, text] of Object.entries(files)) {
    mkdirSync(dirname(join(root, path)), { recursive: true });
    writeFileSync(join(root, path), text);
  }
}

const PAGE = 'export default function Page() {\n  return <p>x</p>;\n}\n';

describe('a run over many entries', () => {
  specTest(
    'moves the entries of a folder, or those of a kind',
    { feature: migration, requirement: 'migrate-moves-many-in-one-run', check: 'a-folder-or-a-kind-moves-in-one-run' },
    () => {
      const routes = unpack('umami.txtar', app);
      const moved = migrate(routes, app, project, 'route', { apply: true });
      expect(moved.selected.length).toBe(3);
      let plan = buildPlan(routes, app, project);
      expect(plan.entries.filter((e) => e.kind === 'route')).toEqual([]);
      expect(plan.entries.filter((e) => e.kind === 'page').length).toBe(2);
      expect(renderPlan(plan)).toContain('`putnami next migrate src/app --to apps/web`');
      migrate(routes, app, project, 'page', { apply: true });
      plan = buildPlan(routes, app, project);
      expect(plan.done).toBe(true);
      expect(renderPlan(plan)).not.toContain('One command moves them all');

      const whole = unpack('umami.txtar', app);
      migrate(whole, app, project, 'src/app', { apply: true });
      expect(buildPlan(whole, app, project).done).toBe(true);
      expect(existsSync(join(whole, `${project}/src/app/(main)/admin/layout.tsx`))).toBe(true);

      // an entry recorded as ported by hand stays, unless it is what is named,
      // and a module of two counterparts leaves the others to move
      const ported = unpack('umami.txtar', app);
      const users = `${app}/src/app/(main)/admin/users/page.tsx`;
      write(ported, {
        page: 'a file of the workspace, out of the app',
        [`${app}/next-ported.json`]: '{ "ported": ["src/app/(main)/admin/users/page.tsx"] }',
        [`${app}/src/app/(a)/api/x/util.ts`]: 'export const a = 1;\n',
        [`${app}/src/app/(b)/api/x/util.ts`]: 'export const a = 2;\n',
        [`${app}/src/app/(a)/api/x/route.ts`]:
          "import { a } from './util';\nexport async function GET() {\n  return Response.json(a);\n}\n",
      });
      for (const selector of ['page', 'src/app']) {
        const run = migrate(ported, app, project, selector, { apply: false });
        expect(run.selected).not.toContain(users);
        expect(run.left.find((l) => l.path === users)?.why).toContain('ported by hand');
      }
      const run = migrate(ported, app, project, 'src/app', { apply: true });
      expect(run.left.map((l) => l.path)).toContain(`${app}/src/app/(a)/api/x/util.ts`);
      expect(existsSync(join(ported, `${project}/src/api/x/route.ts`))).toBe(true);
      expect(existsSync(join(ported, users))).toBe(true);
      for (const selector of [users, '/admin/users', '/admin/users/'])
        expect(migrate(ported, app, project, selector, { apply: false }).selected).toEqual([users]);

      // a folder of the app named as a kind is that folder
      const folder = unpack('umami.txtar', app);
      write(folder, { [`${app}/page/note.ts`]: 'export {};\n' });
      expect(migrate(folder, app, project, 'page', { apply: false }).selected).toEqual([`${app}/page/note.ts`]);
    },
  );

  specTest(
    'leaves a route whose place has no counterpart, and names it',
    {
      feature: migration,
      requirement: 'migrate-moves-many-in-one-run',
      check: 'a-route-whose-place-has-no-counterpart-stays-and-is-named',
    },
    () => {
      const root = unpack('umami.txtar', app);
      const modal = `${app}/src/app/(main)/websites/@modal`;
      const stay = [
        `${modal}/(.)sessions/page.tsx`,
        `${modal}/page.tsx`,
        `${modal}/default.tsx`,
        `${app}/src/app/.well-known/flags/route.ts`,
        `${app}/src/app/global-error.tsx`,
      ];
      for (const path of stay)
        write(root, {
          [path]: path.endsWith('.ts') ? 'export async function GET() {\n  return new Response();\n}\n' : PAGE,
        });
      const pages = migrate(root, app, project, 'page', { apply: false });
      expect(pages.left.map((l) => l.path)).toContain(`${app}/src/app/global-error.tsx`);
      const result = migrate(root, app, project, 'src/app', { apply: true });
      expect(result.left.map((l) => l.path).sort()).toEqual([...stay].sort());
      expect(renderResult(result, true)).toContain(`${modal}/(.)sessions/page.tsx: an intercepting route`);
      for (const path of stay) expect(existsSync(join(root, path))).toBe(true);
      expect(existsSync(join(root, `${project}/src/app/(main)/websites/page.tsx`))).toBe(true);
      expect(existsSync(join(root, `${project}/src/app/(main)/websites/@modal`))).toBe(false);
      // a run that names nothing else fails
      expect(() => migrate(root, app, project, `${modal}/page.tsx`, { apply: true })).toThrow(/refusing to carry/);
    },
  );

  specTest(
    'parses each file of the app once',
    { feature: migration, requirement: 'migrate-moves-many-in-one-run', check: 'a-run-parses-each-file-once' },
    () => {
      const root = unpack('umami.txtar', app);
      // the tree of a text parsed again would replace the one it had
      const files = walkFiles(root, `${app}/src`).filter(isSource);
      const texts = files.map((path) => `${read(root, path)}// ${root}\n`);
      for (const [i, path] of files.entries()) write(root, { [path]: texts[i] as string });
      const trees = files.map((path, i) => parse(path, texts[i] as string));
      migrate(root, app, project, 'src/app', { apply: true });
      expect(files.length).toBeGreaterThan(10);
      for (const [i, path] of files.entries()) expect(parse(path, texts[i] as string)).toBe(trees[i] as ts.SourceFile);
    },
  );

  specTest(
    'converts or lists every page, layout, loading and error file',
    {
      feature: migration,
      requirement: 'migrate-lists-what-is-left',
      check: 'every-file-of-the-app-router-is-converted-or-listed',
    },
    () => {
      const root = unpack('umami.txtar', app);
      const dir = 'src/app/(main)/pixels';
      write(root, {
        [`${app}/${dir}/page.tsx`]: 'export default async function () {\n  return <p>{await read()}</p>;\n}\n',
        [`${app}/${dir}/layout.tsx`]:
          'export default async function L({ children }) {\n  await read();\n  return children;\n}\n',
        [`${app}/${dir}/loading.tsx`]: PAGE,
        [`${app}/${dir}/error.tsx`]:
          "'use client';\nexport default function E({ reset }) {\n  return <button onClick={reset} />;\n}\n",
        [`${app}/${dir}/not-found.tsx`]: "export { default } from './page';\n",
        [`${app}/${dir}/plain/page.tsx`]: PAGE,
      });
      const { notes } = migrate(root, app, project, 'src/app', { apply: true });
      for (const name of ['page', 'layout', 'loading', 'error', 'not-found'])
        expect(notes.filter((n) => n.startsWith(`${project}/${dir}/${name}.tsx: `))).not.toEqual([]);
      expect(read(root, `${project}/${dir}/plain/page.tsx`)).toContain('page().render(');
    },
  );
});

describe('the project after the run', () => {
  specTest(
    "keeps the app's strictness",
    {
      feature: leftovers,
      requirement: 'the-project-takes-what-types-and-runs-the-code',
      check: 'the-first-move-keeps-the-strictness-of-the-app',
    },
    () => {
      const root = unpack('umami.txtar', app);
      write(root, {
        [`${app}/tsconfig.json`]:
          '{ "compilerOptions": { "strict": false, "noImplicitAny": true, "noImplicitReturns": true, "paths": { "@/*": ["./src/*"], "~/*": ["./src/*"] } } }',
        'tsconfig.json':
          '{ "compilerOptions": { "strict": true, "noImplicitReturns": true, "noImplicitOverride": true, "noPropertyAccessFromIndexSignature": true } }',
        [`${project}/tsconfig.json`]:
          '{\n  "extends": "../../tsconfig.json",\n  // ours\n  "compilerOptions": { "noImplicitOverride": true }\n}\n',
      });
      const { done } = migrate(root, app, project, 'src/app/api', { apply: true });
      const { config } = ts.parseConfigFileTextToJson('tsconfig.json', read(root, `${project}/tsconfig.json`));
      expect(config.compilerOptions.strictNullChecks).toBe(false);
      expect(config.compilerOptions.noPropertyAccessFromIndexSignature).toBe(false);
      // on in the app, or set by the project
      expect(config.compilerOptions.noImplicitReturns).toBeUndefined();
      expect(config.compilerOptions.noImplicitAny).toBeUndefined();
      expect(config.compilerOptions.noImplicitOverride).toBe(true);
      expect(read(root, `${project}/tsconfig.json`)).toContain('// ours');
      // an app on TypeScript 5 that sets no strict has none of its checks on
      const loose = unpack('umami.txtar', app);
      const pkg = JSON.parse(read(loose, `${app}/package.json`));
      write(loose, {
        [`${app}/package.json`]: JSON.stringify({ ...pkg, devDependencies: { typescript: '^5.8.2' } }),
        [`${project}/tsconfig.json`]: '{ "compilerOptions": { "strict": true } }\n',
      });
      const said = () => migrate(loose, app, project, 'src/app/api', { apply: false }).done.join('\n');
      expect(said()).toContain('turned off noImplicitAny, strictNullChecks');
      write(loose, { [`${app}/node_modules/typescript/package.json`]: '{ "version": "6.0.3" }' });
      expect(said()).not.toContain('turned off');
      // TypeScript 6 refuses alwaysStrict: false
      expect(config.compilerOptions.alwaysStrict).toBeUndefined();
      expect(done.filter((d) => d.includes('turned off strictNullChecks, ')).length).toBe(1);
      expect(migrate(root, app, project, 'page', { apply: true }).done.join('\n')).not.toContain('turned off');
    },
  );

  specTest(
    "reads the app's Biome config with its own paths",
    {
      feature: leftovers,
      requirement: 'rest-carries-a-lint-config-that-works',
      check: 'the-biome-config-of-the-app-reads-the-project',
    },
    () => {
      const root = unpack('chatbot.txtar', 'apps/chatbot');
      write(root, {
        'apps/chatbot/components/ui/button.tsx': 'export const Button = () => null;\n',
        'apps/chatbot/app/ui/page.tsx':
          "import { Button } from '@/components/ui/button';\nexport default function Page() {\n  return <Button />;\n}\n",
        'apps/chatbot/scripts/run.ts': 'export {};\n',
        'apps/chatbot/biome.jsonc':
          '{\n  // ours\n  "extends": ["ultracite/biome/core", "ultracite/biome/next"],\n  "files": { "includes": ["**/*", "!components/ui", "!lib/utils.ts", "!scripts"] },\n  "overrides": [{ "includes": ["components/**/*.tsx"] }]\n}\n',
      });
      migrate(root, 'apps/chatbot', project, 'app', { apply: true });
      migrate(root, 'apps/chatbot', project, '--rest', { apply: true, rest: true });
      const text = read(root, `${project}/biome.jsonc`);
      expect(text).toContain('// ours');
      const { config } = ts.parseConfigFileTextToJson('biome.jsonc', text);
      expect(config.extends).toEqual(['ultracite/biome/core']);
      expect(config.files.includes).toEqual([
        '**/*',
        '!src/components/ui',
        '!src/lib/utils.ts',
        '!scripts',
        '!.gen',
        '!infra',
        '!schema',
      ]);
      expect(config.overrides).toEqual([{ includes: ['src/components/**/*.tsx'] }]);
    },
  );

  specTest(
    'is what the suite at the root imports',
    { feature: leftovers, requirement: 'tests-follow-the-code', check: 'the-suite-at-the-root-names-the-project' },
    () => {
      const root = unpack('umami.txtar', app);
      const other = "import { formatCount } from '../../apps/umami/src/lib/format';\n";
      write(root, {
        'package.json': '{}\n',
        'packages/kit/package.json': '{}\n',
        'packages/kit/index.ts': other,
        'tests/e2e/helpers.ts': other,
        'tests/e2e/send.spec.ts':
          "import { POST } from '../../apps/umami/src/app/api/send/route';\nconst dir = 'apps/umami/src/app';\n",
      });
      migrate(root, app, project, 'src/app', { apply: true });
      expect(read(root, 'tests/e2e/helpers.ts')).toBe(other);
      const preview = migrate(root, app, project, '', { apply: false, rest: true });
      expect(preview.changes.some((c) => c.path === 'tests/e2e/helpers.ts')).toBe(true);
      expect(read(root, 'tests/e2e/helpers.ts')).toBe(other);
      const { notes } = migrate(root, app, project, '', { apply: true, rest: true });
      expect(read(root, 'tests/e2e/helpers.ts')).toBe(other.replace('umami', 'web'));
      expect(read(root, 'tests/e2e/send.spec.ts')).toContain(
        "import { handlePOST as POST } from '../../apps/web/src/api/send/route';",
      );
      expect(notes).toContain(
        'tests/e2e/send.spec.ts: names the Next.js app at line 2: point it at apps/web before apps/umami goes',
      );
      expect(read(root, 'packages/kit/index.ts')).toBe(other);
    },
  );

  specTest(
    'refuses requests Next.js took, which the plan names',
    {
      feature: leftovers,
      requirement: 'plan-names-what-the-platform-changes',
      check: 'the-plan-names-the-origin-guard-and-the-body-limit',
    },
    () => {
      const rendered = renderPlan(buildPlan(unpack('umami.txtar', app), app, project));
      expect(rendered).toContain('http({ originGuard: { trustedOrigins: [ … ] } })');
      expect(rendered).toContain('A request body over 1 MiB answers 413: `http({ maxBodySizeBytes })`');
    },
  );
});
