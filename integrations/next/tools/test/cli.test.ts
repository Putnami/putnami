import { afterEach, beforeEach, describe, expect, type Mock, spyOn } from 'bun:test';
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { specTest } from '@putnami/spectest';
import { PLAN_FILE, run } from '../src/cli';
import { positionals, resolveApp, stringFlags, workspacePath } from '../src/context';
import { unpack } from './fixture';

const feature = 'migration/next-migration';
const app = 'apps/chatbot';
const project = 'apps/web';

function write(root: string, path: string, text: string) {
  mkdirSync(dirname(join(root, path)), { recursive: true });
  writeFileSync(join(root, path), text);
}

describe('putnami next', () => {
  let log: Mock<typeof console.log>;
  beforeEach(() => {
    log = spyOn(console, 'log').mockImplementation(() => {});
  });
  afterEach(() => log.mockRestore());

  specTest(
    'writes only inside the workspace, into a project',
    { feature, requirement: 'migrate-previews-then-applies', check: 'a-migrate-writes-only-into-the-project' },
    () => {
      const root = unpack('chatbot.txtar', app);
      expect(() => run(root, app, ['migrate', '/api/history', '--to', '../x', '--apply'], {})).toThrow(
        /--to \.\.\/x leaves the workspace/,
      );
      expect(() => run(root, app, ['migrate', '/api/history', '--to', 'web', '--apply'], {})).toThrow(
        /--to web holds no putnami.json/,
      );
      expect(() => run(root, app, ['migrate', '/api/history', '--to', app, '--apply'], {})).toThrow(
        /names the Next.js app/,
      );
      expect(() => run(root, app, ['migrate', '/api/history', '--to', '.'], {})).toThrow(/workspace root/);
      expect(() => run(root, app, ['plan', '--md', '../plan.md'], {})).toThrow(/--md \.\.\/plan.md leaves/);
      expect(existsSync(join(root, 'web'))).toBe(false);
      expect(existsSync(join(root, '..', 'plan.md'))).toBe(false);
      expect(run(root, app, ['migrate', '/api/history'], {})).toBe(2);

      write(root, `${project}/putnami.json`, '{"name":"web"}\n');
      // a bare app names the app directory, and --codemod repeats
      expect(
        run(
          root,
          app,
          ['migrate', 'app', '--to', `/${project}`, '--codemod', 'route-handlers', '--codemod', 'server-only'],
          {},
        ),
      ).toBe(0);
      expect(existsSync(join(root, project, 'src'))).toBe(false);
      expect(run(root, app, ['migrate', '/api/history', '--apply'], { params: { to: project } })).toBe(0);
      expect(existsSync(join(root, project, 'src/api/history/route.ts'))).toBe(true);

      expect(run(root, app, ['plan', '--to', project, '--md', 'docs/plan.md'], {})).toBe(0);
      expect(readFileSync(join(root, 'docs/plan.md'), 'utf8')).toContain('# Migration plan of apps/chatbot');
      expect(JSON.parse(readFileSync(join(root, PLAN_FILE), 'utf8')).project).toBe(project);
      expect(run(root, app, ['nothing'], {})).toBe(2);
    },
  );

  specTest(
    'reads its flags and positionals',
    { feature, requirement: 'migrate-previews-then-applies', check: 'a-migrate-writes-only-into-the-project' },
    () => {
      const valued = ['app', 'to', 'md', 'codemod'];
      expect(positionals(['migrate', 'app', '--to', 'apps/web', '--apply'], valued)).toEqual(['migrate', 'app']);
      expect(positionals(['migrate', 'to', '--to=apps/web', '--putnamiContext', 'ctx.json'], valued)).toEqual([
        'migrate',
        'to',
      ]);
      expect(stringFlags(['--codemod', 'pages,next-imports', '--codemod=server-only'], {}, 'codemod')).toEqual([
        'pages',
        'next-imports',
        'server-only',
      ]);
      expect(stringFlags([], { params: { codemod: ['pages', 'fetch-cache'] } }, 'codemod')).toEqual([
        'pages',
        'fetch-cache',
      ]);
      const root = unpack('chatbot.txtar', app);
      expect(workspacePath(root, 'to', '/apps/web/')).toBe('apps/web');
      expect(workspacePath(root, 'to', join(root, 'apps/web'))).toBe('apps/web');
      expect(() => workspacePath(root, 'to', '/elsewhere/../../x')).toThrow(/leaves the workspace/);
      expect(resolveApp(root, {}, [])).toBe(app);
      expect(resolveApp(root, {}, ['--app', `/${app}`])).toBe(app);
      expect(() => resolveApp(root, {}, ['--app', '../other'])).toThrow(/leaves the workspace/);
    },
  );
});
