import { afterAll, describe, expect, it } from 'bun:test';
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { serverImportChains } from '../../src/ssr/generator/server-imports';

const packageRoot = join(import.meta.dir, '..', '..');
// Under the ignored node_modules: a folder beside the sources joins the package's source binding while it exists.
const testRoot = join(packageRoot, 'node_modules', '.putnami-test');
mkdirSync(testRoot, { recursive: true });
const workRoot = mkdtempSync(join(testRoot, 'server-imports-'));

afterAll(() => rmSync(workRoot, { recursive: true, force: true }));

function writeFiles(root: string, files: Record<string, string>): void {
  for (const [name, content] of Object.entries(files)) {
    mkdirSync(dirname(join(root, name)), { recursive: true });
    writeFileSync(join(root, name), content);
  }
}

/**
 * A project whose pages import from modules of its own that reach a database package, which imports
 * a Node.js builtin, as `@putnami/database` does through `@putnami/runtime`. The package's `browser`
 * export lacks the name its server modules import (`storage`), as the browser entry of the runtime
 * lacks names the database imports: a build for the browser links no better than it scans. Without
 * `bareBuiltin`, the project imports no module of the package that the browser build reaches with a
 * builtin, so that build stops at the missing export and names no builtin.
 */
function project(pages: Record<string, string>, bareBuiltin = true): string {
  const root = mkdtempSync(join(workRoot, 'project-'));
  const routes = Object.keys(pages).map((name) => `() => import('./src/app/${name}/page')`);
  writeFiles(root, {
    'package.json': JSON.stringify({ name: 'app' }),
    'node_modules/db-package/package.json': JSON.stringify({
      name: 'db-package',
      exports: {
        '.': { browser: './dist/index.browser.js', default: './dist/index.js' },
        './context': './dist/context.js',
      },
    }),
    'node_modules/db-package/dist/index.browser.js': `export const connected = false;\n`,
    'node_modules/db-package/dist/index.js': `export * from './context.js';\n`,
    'node_modules/db-package/dist/context.js': [
      `import { AsyncLocalStorage } from 'async_hooks';`,
      `export const storage = new AsyncLocalStorage();`,
      '',
    ].join('\n'),
    'src/db/tasks.ts': [
      `import { storage } from 'db-package';`,
      ...(bareBuiltin ? [`import 'db-package/context';`] : []),
      `export type Task = { id: string; due: string };`,
      `export const formatDue = (due: string): string => String(storage) + due;`,
      '',
    ].join('\n'),
    'src/db/users.ts': [
      `import { storage } from 'db-package';`,
      ...(bareBuiltin ? [`import 'db-package/context';`] : []),
      `export const formatName = (name: string): string => String(storage) + name;`,
      '',
    ].join('\n'),
    'src/lib/format.ts': `export const formatDue = (due: string): string => due.slice(0, 10);\n`,
    ...Object.fromEntries(Object.entries(pages).map(([name, source]) => [`src/app/${name}/page.tsx`, source])),
    // The entry the build hook generates: a route is a dynamic import of its page.
    'client.ts': `const routes = [${routes.join(', ')}];\nexport default routes;\n`,
  });
  return root;
}

/** The client build worker, run as `build.ts` runs it: a Bun process from the workspace root. */
function build(root: string): { exitCode: number; stderr: string } {
  const request = join(root, 'request.json');
  writeFileSync(
    request,
    JSON.stringify({
      entrypoint: join(root, 'client.ts'),
      outdir: join(root, 'out'),
      entryNaming: 'hydrate.main.[hash].[ext]',
      reportPath: join(root, 'report.json'),
      projectRoot: root,
    }),
  );
  const run = Bun.spawnSync([process.execPath, join(packageRoot, 'bin', 'client-build.ts'), request], {
    cwd: join(packageRoot, '..', '..', '..'),
    stdout: 'pipe',
    stderr: 'pipe',
    timeout: 60_000,
  });
  return { exitCode: run.exitCode ?? 1, stderr: run.stderr.toString() };
}

/** A package that imports a builtin in its server entry only: a page that imports it builds for the browser. */
const DUAL_PACKAGE = {
  'node_modules/dual-package/package.json': JSON.stringify({
    name: 'dual-package',
    exports: { '.': { browser: './browser.js', default: './server.js' } },
  }),
  'node_modules/dual-package/browser.js': `export const ok = true;\n`,
  'node_modules/dual-package/server.js': `import { AsyncLocalStorage } from 'async_hooks';\nexport const ok = new AsyncLocalStorage();\n`,
};

const TASKS_PAGE = `import { formatDue } from '../../db/tasks';\nexport default () => formatDue('2026-01-01');\n`;
const USERS_PAGE = `import { formatName } from '../../db/users';\nexport default () => formatName('ada');\n`;

describe('a page that reaches server-only code', () => {
  it('fails the client build naming the page, the import chain and the fix', () => {
    const { exitCode, stderr } = build(project({ tasks: TASKS_PAGE }));
    expect(exitCode).toBe(1);
    expect(stderr).toContain('The client build failed: a page imports server-only code');
    expect(stderr).toContain('src/app/tasks/page.tsx reaches the Node.js builtin "async_hooks"');
    // The chain: the page, the module of the project, the package (its modules collapsed), the builtin.
    expect(stderr).toMatch(
      /src\/app\/tasks\/page\.tsx\n\s+-> src\/db\/tasks\.ts\n\s+-> db-package\n\s+-> async_hooks \(Node\.js builtin\)/,
    );
    expect(stderr).toContain('a page imports types and pure helpers only');
    expect(stderr).toContain('its data reaches it through its loader');
    expect(stderr).toContain('src/lib/');
    expect(stderr).toContain('"src/db/tasks.ts"');
    // Bun's own message, which points into the package, gives way to the chain.
    expect(stderr).not.toContain('Browser build cannot import');
  });

  it('names the page when the browser build stops at a name the browser entry of a package lacks', () => {
    const { exitCode, stderr } = build(project({ tasks: TASKS_PAGE }, false));
    expect(exitCode).toBe(1);
    expect(stderr).toContain('The client build failed: a page imports server-only code');
    // The chain ends on the module that imports the absent name, not on a builtin of the server build.
    expect(stderr).toMatch(
      /src\/app\/tasks\/page\.tsx reaches server-only code:\n\s+src\/app\/tasks\/page\.tsx\n\s+-> src\/db\/tasks\.ts\n\s+\(imports "storage", which db-package lacks in its browser build\)/,
    );
    expect(stderr).not.toContain('Node.js builtin');
    expect(stderr).toContain('"src/db/tasks.ts"');
    expect(stderr).not.toContain('No matching export');
  });

  it('names the package when the page itself imports the name its browser entry lacks', () => {
    const { exitCode, stderr } = build(
      project({ tasks: `import { storage } from 'db-package';\nexport default () => String(storage);\n` }, false),
    );
    expect(exitCode).toBe(1);
    expect(stderr).toMatch(
      /src\/app\/tasks\/page\.tsx reaches server-only code:\n\s+src\/app\/tasks\/page\.tsx\n\s+\(imports "storage", which db-package lacks in its browser build\)/,
    );
  });

  it('names the chain the browser takes when the page also imports a package with a clean browser entry', () => {
    const root = project({
      tasks: `import { ok } from 'dual-package';\nimport { formatDue } from '../../db/tasks';\nexport default () => String(ok) + formatDue('x');\n`,
    });
    writeFiles(root, DUAL_PACKAGE);
    const { exitCode, stderr } = build(root);
    expect(exitCode).toBe(1);
    // The shortest way to a builtin in the server build is through `dual-package`; the browser takes the other.
    expect(stderr).toMatch(
      /src\/app\/tasks\/page\.tsx\n\s+-> src\/db\/tasks\.ts\n\s+-> db-package\n\s+-> async_hooks \(Node\.js builtin\)/,
    );
    expect(stderr).not.toContain('dual-package');
    expect(stderr).toContain('"src/db/tasks.ts"');
    expect(stderr).not.toContain('Browser build cannot import');
  });

  it('does not name a page whose package has a browser entry that is clean', () => {
    // `dual-package` imports a builtin in its server entry only: the page that imports it builds for the browser.
    const root = project({
      tasks: TASKS_PAGE,
      other: `import { ok } from 'dual-package';\nexport default () => String(ok);\n`,
    });
    writeFiles(root, DUAL_PACKAGE);
    const { exitCode, stderr } = build(root);
    expect(exitCode).toBe(1);
    expect(stderr).toContain('src/app/tasks/page.tsx reaches the Node.js builtin "async_hooks"');
    expect(stderr).not.toContain('src/app/other/page.tsx');
    expect(stderr).not.toContain('dual-package');
  });

  it('leaves the message of Bun for a missing export in code that reaches no server code', () => {
    const { exitCode, stderr } = build(
      project({
        tasks: `import { formatDate } from '../../lib/format';\nexport default () => formatDate('2026-01-01');\n`,
      }),
    );
    expect(exitCode).toBe(1);
    expect(stderr).toContain('No matching export');
    expect(stderr).toContain('formatDate');
    expect(stderr).not.toContain('a page imports server-only code');
  });

  it('leaves the message of Bun for a name a browser entry lacks when the server entry reaches no builtin', () => {
    const root = project({ tasks: `import { limit } from 'plain-package';\nexport default () => limit;\n` });
    writeFiles(root, {
      'node_modules/plain-package/package.json': JSON.stringify({
        name: 'plain-package',
        exports: { '.': { browser: './browser.js', default: './server.js' } },
      }),
      'node_modules/plain-package/browser.js': `export const other = 1;\n`,
      'node_modules/plain-package/server.js': `export const limit = 10;\n`,
    });
    const { exitCode, stderr } = build(root);
    expect(exitCode).toBe(1);
    expect(stderr).toContain('No matching export');
    expect(stderr).toContain('limit');
    expect(stderr).not.toContain('a page imports server-only code');
  });

  it('names every page that reaches server code, and every module to split', () => {
    const { exitCode, stderr } = build(project({ tasks: TASKS_PAGE, people: USERS_PAGE }));
    expect(exitCode).toBe(1);
    expect(stderr).toMatch(/src\/app\/tasks\/page\.tsx\n\s+-> src\/db\/tasks\.ts\n\s+-> db-package/);
    expect(stderr).toMatch(/src\/app\/people\/page\.tsx\n\s+-> src\/db\/users\.ts\n\s+-> db-package/);
    expect(stderr).toContain('"src/db/tasks.ts", "src/db/users.ts"');
  });

  it('builds when the page imports only types from that module', () => {
    const root = project({
      tasks: `import type { Task } from '../../db/tasks';\nexport default (props: { task?: Task }) => props.task?.id ?? '';\n`,
    });
    const { exitCode, stderr } = build(root);
    expect(stderr).toBe('');
    expect(exitCode).toBe(0);
    expect(JSON.parse(readFileSync(join(root, 'report.json'), 'utf8')).metafile.inputs).toBeDefined();
  });

  it('builds when the page imports its helper from a module that imports no server code', () => {
    const root = project({
      tasks: `import { formatDue } from '../../lib/format';\nexport default () => formatDue('2026-01-01');\n`,
    });
    const { exitCode, stderr } = build(root);
    expect(stderr).toBe('');
    expect(exitCode).toBe(0);
  });
});

describe('serverImportChains', () => {
  const graph = {
    inputs: {
      'client.ts': {
        imports: [
          { path: './chunk-a.js', kind: 'dynamic-import', original: './a', entryPoint: 'a/page.tsx', external: true },
          { path: './chunk-b.js', kind: 'dynamic-import', original: './b', entryPoint: 'b/page.tsx', external: true },
        ],
      },
      'a/page.tsx': { imports: [{ path: 'a/lib.ts', kind: 'import-statement', original: './lib' }] },
      'a/lib.ts': { imports: [{ path: 'b/page.tsx', kind: 'import-statement', original: '../b/page' }] },
      'b/page.tsx': { imports: [{ path: 'b/server.ts', kind: 'import-statement', original: './server' }] },
      'b/server.ts': { imports: [{ path: 'node:fs', kind: 'import-statement', external: true }] },
    },
  };

  it('answers the shortest chain of each route module that reaches the builtin', () => {
    const chains = serverImportChains(graph, '/w/client.ts', [{ builtin: 'fs', importer: '/w/other.ts' }], '/w');
    expect(chains.map((chain) => chain.modules.map((module) => module.path))).toEqual([
      ['/w/a/page.tsx', '/w/a/lib.ts', '/w/b/page.tsx', '/w/b/server.ts'],
      ['/w/b/page.tsx', '/w/b/server.ts'],
    ]);
  });

  it('answers nothing when no module imports the builtin', () => {
    expect(serverImportChains(graph, '/w/client.ts', [{ builtin: 'net', importer: '/w/other.ts' }], '/w')).toEqual([]);
  });
});
