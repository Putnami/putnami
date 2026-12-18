/**
 * The generate runner's functions, called in this process. The command's own
 * behavior, end to end and against the CLI's hook loop, is pinned by
 * test/bin/putnami-generate.test.ts.
 */
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it } from 'bun:test';
import {
  discoverHooks,
  generate,
  type HookLogEvent,
  RoutesUnavailableError,
  RUNNER_PROTOCOL,
  resolveProjectName,
  resolveWorkspaceRoot,
  runHooks,
} from '../../src/generate/runner';

const COMPLETE = '{"v":1,"state":"complete"}';

/** A dependency whose preBuild hook runs `body`, with `emit(data)` writing its summary. */
function writeHook(project: string, name: string, body: string, definition: Record<string, unknown> = {}): void {
  const pkg = join(project, 'node_modules', ...name.split('/'));
  mkdirSync(join(pkg, 'bin'), { recursive: true });
  writeFileSync(
    join(pkg, 'putnami.extension.json'),
    JSON.stringify({
      hooks: { preBuild: { command: 'bun', args: ['run', '{extensionRoot}/bin/generate.ts'], ...definition } },
    }),
  );
  writeFileSync(
    join(pkg, 'bin', 'generate.ts'),
    [
      "import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';",
      "import { join } from 'node:path';",
      "const context = JSON.parse(readFileSync(process.argv[process.argv.indexOf('--putnami-context') + 1], 'utf8'));",
      'const emit = (data) => console.log(JSON.stringify({ v: 1, type: "summary", level: "info", message: "done", data }));',
      `console.log(JSON.stringify({ v: 1, type: "log", level: "warn", message: "from ${name}" }));`,
      body,
    ].join('\n'),
  );
}

function writePackage(project: string, dependencies: Record<string, string>, name = '@example/app'): void {
  writeFileSync(join(project, 'package.json'), JSON.stringify({ name, dependencies }));
}

describe('generate runner', () => {
  let root: string;
  let project: string;

  beforeEach(() => {
    root = mkdtempSync(join(tmpdir(), 'putnami-runner-'));
    project = join(root, 'app');
    mkdirSync(project);
  });

  afterEach(() => {
    rmSync(root, { recursive: true, force: true });
  });

  describe('resolveWorkspaceRoot', () => {
    it('takes PUTNAMI_WORKSPACE_ROOT, then the nearest workspace file, then the project', () => {
      expect(resolveWorkspaceRoot(project, { PUTNAMI_WORKSPACE_ROOT: '/ws' })).toBe('/ws');
      expect(resolveWorkspaceRoot(project, {})).toBe(project);
      writeFileSync(join(root, 'putnami.workspace.json'), '{}');
      expect(resolveWorkspaceRoot(project, {})).toBe(root);
    });
  });

  describe('resolveProjectName', () => {
    it('takes PUTNAMI_PROJECT_NAME, then putnami.json, then package.json', () => {
      expect(resolveProjectName(project, {})).toBeUndefined();
      writePackage(project, {});
      expect(resolveProjectName(project, {})).toBe('@example/app');
      writeFileSync(join(project, 'putnami.json'), JSON.stringify({ name: 'app' }));
      expect(resolveProjectName(project, {})).toBe('app');
      expect(resolveProjectName(project, { PUTNAMI_PROJECT_NAME: 'named' })).toBe('named');
    });
  });

  describe('discoverHooks', () => {
    it('orders the hooks by order, then by name, and reports the manifests it cannot use', () => {
      writePackage(project, { '@x/late': '1', '@x/early': '1', '@x/broken': '1', '@x/plain': '1' });
      writeHook(project, '@x/late', '', { order: 100 });
      writeHook(project, '@x/early', '');
      writeHook(project, '@x/broken', '', { order: '1' });
      mkdirSync(join(project, 'node_modules', '@x', 'plain'), { recursive: true });

      const discovery = discoverHooks(project, project);
      expect(discovery.hooks.map((h) => h.name)).toEqual(['@x/early', '@x/late']);
      expect(discovery.unavailable).toEqual([
        '@x/broken: putnami.extension.json is malformed: hooks.preBuild.order is not an integer',
      ]);
    });

    it('fails when a declared dependency is not installed, and reads a missing package.json as a gap', () => {
      expect(discoverHooks(project, project)).toEqual({ hooks: [], unavailable: ['package.json is missing'] });
      writePackage(project, { '@x/gone': '1' });
      expect(() => discoverHooks(project, project)).toThrow('declares @x/gone, which no node_modules');
    });

    it('resolves a dependency from a directory above the project, up to the workspace root', () => {
      writePackage(project, { '@x/hoisted': '1' });
      writeHook(root, '@x/hoisted', '');
      expect(() => discoverHooks(project, project)).toThrow('declares @x/hoisted');
      expect(discoverHooks(root, project).hooks.map((h) => h.extensionRoot)).toEqual([
        join(root, 'node_modules', '@x', 'hoisted'),
      ]);
    });
  });

  describe('runHooks and generate', () => {
    it('runs the hooks, passes their logs on, and merges what they report', async () => {
      writePackage(project, { '@x/a': '1' });
      writeHook(
        project,
        '@x/a',
        `emit({ exports: { loader: '/l.ts' }, assets: { a: '/a' }, status: 'fresh', httpRoutes: ${COMPLETE} });`,
      );
      const logs: HookLogEvent[] = [];
      const result = await runHooks({ workspaceRoot: project, projectRoot: project, onLog: (log) => logs.push(log) });
      expect(result).toEqual({
        exports: { loader: '/l.ts' },
        assets: { a: '/a' },
        hookCount: 1,
        statuses: ['fresh'],
        unavailable: [],
      });
      expect(logs.map((log) => `${log.extension} ${log.level} ${log.message}`)).toEqual(['@x/a warn from @x/a']);
    });

    it('writes the route inventory, and keeps the committed one when a hook reports its routes unavailable', async () => {
      writePackage(project, { '@x/a': '1' });
      writeHook(
        project,
        '@x/a',
        [
          "mkdirSync(join(context.projectRoot, '.gen', 'http-routes.d'), { recursive: true });",
          "writeFileSync(join(context.projectRoot, '.gen', 'http-routes.d', 'a.json'), JSON.stringify({ routes: [{ match: 'exact', path: '/a', methods: ['get'], publicEdge: true, provenance: { project: 'app', package: '@x/a', sourceKind: 'typed-api', evidencePath: 'src/a.ts' } }] }));",
          `emit({ httpRoutes: ${COMPLETE} });`,
        ].join('\n'),
      );
      const result = await generate({ workspaceRoot: project, projectRoot: project });
      expect(result.httpRoutes).toBe(join(project, '.gen', 'schema', 'http-routes.json'));
      expect(result.assets['schema/http-routes.json']).toBe(result.httpRoutes as string);
      const committed = readFileSync(join(project, 'schema', 'http-routes.json'), 'utf8');
      expect(JSON.parse(committed).routes[0].methods).toEqual(['GET']);

      // A second run with the same bytes leaves the committed file as it is.
      await generate({ workspaceRoot: project, projectRoot: project, clear: true });
      expect(readFileSync(join(project, 'schema', 'http-routes.json'), 'utf8')).toBe(committed);

      writeHook(project, '@x/a', "emit({ httpRoutes: { v: 1, state: 'unavailable', reason: 'no entry' } });");
      const failure = generate({ workspaceRoot: project, projectRoot: project });
      await expect(failure).rejects.toBeInstanceOf(RoutesUnavailableError);
      await expect(failure).rejects.toThrow('hook @x/a reported its routes unavailable: no entry');
      expect(readFileSync(join(project, 'schema', 'http-routes.json'), 'utf8')).toBe(committed);
    });

    it('refuses a route fragment that is not an inventory fragment', async () => {
      writePackage(project, { '@x/a': '1' });
      writeHook(
        project,
        '@x/a',
        [
          "mkdirSync(join(context.projectRoot, '.gen', 'http-routes.d'), { recursive: true });",
          "writeFileSync(join(context.projectRoot, '.gen', 'http-routes.d', 'a.json'), JSON.stringify({ routes: 'none' }));",
          `emit({ httpRoutes: ${COMPLETE} });`,
        ].join('\n'),
      );
      await expect(generate({ workspaceRoot: project, projectRoot: project })).rejects.toThrow(
        'parse HTTP route fragment a.json: routes is not an array',
      );
      expect(existsSync(join(project, 'schema', 'http-routes.json'))).toBe(false);
    });

    it('names the source file of a route the inventory refuses', async () => {
      writePackage(project, { '@x/a': '1' });
      const route = (path: string, evidencePath?: string) => ({
        match: 'exact',
        path,
        methods: ['GET'],
        publicEdge: true,
        provenance: {
          project: 'app',
          package: '@x/a',
          sourceKind: 'file-route',
          ...(evidencePath ? { evidencePath } : {}),
        },
      });
      const routes = [route('/a', 'src/app/a/page.tsx'), route('/share/*', 'src/app/share/[[...path]]/page.tsx')];
      writeHook(
        project,
        '@x/a',
        [
          "mkdirSync(join(context.projectRoot, '.gen', 'http-routes.d'), { recursive: true });",
          `writeFileSync(join(context.projectRoot, '.gen', 'http-routes.d', 'a.json'), ${JSON.stringify(JSON.stringify({ routes }))});`,
          `emit({ httpRoutes: ${COMPLETE} });`,
        ].join('\n'),
      );
      await expect(generate({ workspaceRoot: project, projectRoot: project })).rejects.toThrow(
        '[http_routes.unsupported_pattern] routes[1].path (src/app/share/[[...path]]/page.tsx): wildcards',
      );
    });

    it('kills a hook at its timeout and reports exit code -1', async () => {
      writePackage(project, { '@x/slow': '1' });
      writeHook(project, '@x/slow', 'await Bun.sleep(10_000);', { timeoutMs: 200 });
      await expect(runHooks({ workspaceRoot: project, projectRoot: project })).rejects.toThrow(
        'hook @x/slow: hook exited with code -1',
      );
    });
  });
});

describe('the runner protocol', () => {
  it('is the one package.json declares for the CLI to read', () => {
    const pkg = JSON.parse(readFileSync(join(import.meta.dir, '../../package.json'), 'utf8'));
    expect(pkg.putnami.generateRunnerProtocol).toBe(RUNNER_PROTOCOL);
    expect(pkg.bin['putnami-generate']).toBe('./bin/putnami-generate.ts');
  });
});
