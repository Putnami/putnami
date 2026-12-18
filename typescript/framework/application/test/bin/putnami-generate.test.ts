/**
 * The putnami-generate command: a project's generate step with Bun alone.
 *
 * The fixtures are projects with no putnami.workspace.json above them, whose
 * dependencies are fake extension packages: each declares a preBuild hook, a
 * small Bun script that records the context file it receives and answers
 * with a summary. @putnami/web runs the real framework hooks on a copy of a
 * sample (test/generate/standalone-generate.test.ts).
 */
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { afterEach, beforeEach, describe, expect, it } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';

const COMMAND = resolve(import.meta.dir, '../../bin/putnami-generate.ts');
const SPEC = { feature: 'typescript/application-lifecycle', requirement: 'generate-runner' } as const;

interface Run {
  exitCode: number;
  stdout: string;
  stderr: string;
}

function run(args: string[], cwd: string, env: Record<string, string | undefined> = {}): Run {
  const childEnv: Record<string, string> = {};
  for (const [key, value] of Object.entries({ ...process.env, ...env })) {
    if (value !== undefined && !key.startsWith('PUTNAMI_')) childEnv[key] = value;
  }
  for (const [key, value] of Object.entries(env)) if (value !== undefined) childEnv[key] = value;
  const proc = Bun.spawnSync([process.execPath, COMMAND, ...args], { cwd, env: childEnv });
  return { exitCode: proc.exitCode ?? -1, stdout: proc.stdout.toString(), stderr: proc.stderr.toString() };
}

interface FakeHook {
  order?: number;
  /** Body of the hook script: it has `context` (the parsed context file) and `emit(summaryData)`. */
  body: string;
}

/** The context a fake hook received, as it recorded it. */
function recorded(project: string, name: string): Record<string, unknown> & { env: Record<string, string> } {
  return JSON.parse(readFileSync(join(project, `${name.replace('/', '__')}.context.json`), 'utf8'));
}

const COMPLETE = '{ v: 1, state: "complete" }';

function makeProject(root: string, hooks: Record<string, FakeHook>): string {
  const project = join(root, 'app');
  mkdirSync(join(project, 'src'), { recursive: true });
  writeFileSync(join(project, 'src', 'main.ts'), 'export {};\n');
  const dependencies: Record<string, string> = {};
  for (const [name, hook] of Object.entries(hooks)) {
    dependencies[name] = '1.0.0';
    const pkg = join(project, 'node_modules', ...name.split('/'));
    mkdirSync(join(pkg, 'bin'), { recursive: true });
    writeFileSync(join(pkg, 'package.json'), JSON.stringify({ name, version: '1.0.0' }));
    writeFileSync(
      join(pkg, 'putnami.extension.json'),
      JSON.stringify({
        hooks: {
          preBuild: {
            kind: 'command',
            command: 'bun',
            args: ['run', '{extensionRoot}/bin/generate.ts'],
            cwd: '{projectRoot}',
            ...(hook.order !== undefined ? { order: hook.order } : {}),
          },
        },
      }),
    );
    writeFileSync(
      join(pkg, 'bin', 'generate.ts'),
      [
        "import { appendFileSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';",
        "import { join } from 'node:path';",
        "const contextPath = process.argv[process.argv.indexOf('--putnami-context') + 1];",
        "const context = JSON.parse(readFileSync(contextPath, 'utf8'));",
        'const env = { PUTNAMI_PROJECT_ROOT: process.env.PUTNAMI_PROJECT_ROOT, PUTNAMI_WORKSPACE_ROOT: process.env.PUTNAMI_WORKSPACE_ROOT, PUTNAMI_PREBUILD_CONTEXT: process.env.PUTNAMI_PREBUILD_CONTEXT };',
        `writeFileSync(join(context.projectRoot, ${JSON.stringify(`${name.replace('/', '__')}.context.json`)}), JSON.stringify({ ...context, env, cwd: process.cwd() }));`,
        `appendFileSync(join(context.projectRoot, 'order.log'), ${JSON.stringify(`${name}\n`)});`,
        'const emit = (data) => console.log(JSON.stringify({ v: 1, type: "summary", level: "info", message: "done", data }));',
        `console.log(JSON.stringify({ v: 1, type: "log", level: "info", message: ${JSON.stringify(`hello from ${name}`)} }));`,
        hook.body,
      ].join('\n'),
    );
  }
  writeFileSync(join(project, 'package.json'), JSON.stringify({ name: '@example/app', dependencies }, null, 2));
  return project;
}

/** A hook body that writes one route fragment and reports its routes complete. */
function routeHook(fragment: string, path: string): string {
  return [
    "mkdirSync(join(context.projectRoot, '.gen', 'http-routes.d'), { recursive: true });",
    `writeFileSync(join(context.projectRoot, '.gen', 'http-routes.d', ${JSON.stringify(`${fragment}.json`)}), JSON.stringify({ routes: [{ match: 'exact', path: ${JSON.stringify(path)}, methods: ['GET'], publicEdge: true, provenance: { project: context.projectName, package: '@fake/web', sourceKind: 'typed-api', evidencePath: 'src/main.ts' } }] }));`,
    `emit({ exports: {}, assets: {}, httpRoutes: ${COMPLETE} });`,
  ].join('\n');
}

describe('putnami-generate', () => {
  let base: string;
  let root: string;

  // The suite reaches its root through a symbolic link, as on macOS, where the
  // temporary directory lies under `/var`, a link to `/private/var`: a path
  // the CLI is handed keeps the link, a path the OS reports is the real one.
  beforeEach(() => {
    base = realpathSync(mkdtempSync(join(tmpdir(), 'putnami-generate-')));
    mkdirSync(join(base, 'real'));
    root = join(base, 'root');
    symlinkSync(join(base, 'real'), root, 'dir');
  });

  afterEach(() => {
    rmSync(base, { recursive: true, force: true });
  });

  specTest(
    'writes the route inventory of a project that has no workspace',
    { ...SPEC, check: 'a-project-without-a-workspace-generates-its-route-inventory' },
    () => {
      const project = makeProject(root, { '@fake/web': { body: routeHook('web', '/home') } });
      const result = run([], project);
      expect(result.stderr).toContain('1 hook(s)');
      expect(result.exitCode).toBe(0);

      const committed = readFileSync(join(project, 'schema', 'http-routes.json'), 'utf8');
      const generated = JSON.parse(readFileSync(join(project, '.gen', 'schema', 'http-routes.json'), 'utf8'));
      expect(generated.routes.map((route: { path: string }) => route.path)).toEqual(['/home']);
      expect(generated.digest).toMatch(/^sha256:[0-9a-f]{64}$/);
      expect(committed).not.toContain('digest');
      expect(JSON.parse(committed).routes).toEqual(generated.routes);
      // The project is its own workspace root. The default project is the
      // working directory, which the OS reports by its real path.
      expect(recorded(project, '@fake/web')['workspaceRoot']).toBe(realpathSync(project));
    },
  );

  specTest(
    'hands each hook the context and environment the CLI hands it',
    { ...SPEC, check: 'each-hook-receives-the-context-the-cli-hands-it' },
    () => {
      const project = makeProject(root, { '@fake/web': { body: `emit({ httpRoutes: ${COMPLETE} });` } });
      const result = run(['--mode', 'serve', '--debug', '--project', project], root);
      expect(result.exitCode).toBe(0);

      const context = recorded(project, '@fake/web');
      expect(context).toMatchObject({
        workspaceRoot: project,
        projectRoot: project,
        extensionRoot: join(project, 'node_modules', '@fake', 'web'),
        outputRoot: join(project, '.gen'),
        cacheRoot: join(project, '.putnami', 'hooks-cache', '@fake/web'),
        debug: true,
        hook: 'preBuild',
        extension: '@fake/web',
        projectName: '@example/app',
        mode: 'serve',
        // A hook's own working directory is the real path the OS reports.
        cwd: realpathSync(project),
      });
      expect(context.env).toEqual({
        PUTNAMI_PROJECT_ROOT: project,
        PUTNAMI_WORKSPACE_ROOT: project,
        PUTNAMI_PREBUILD_CONTEXT: 'true',
      });
    },
  );

  specTest(
    'takes the workspace root and project name the CLI hands it',
    { ...SPEC, check: 'each-hook-receives-the-context-the-cli-hands-it' },
    () => {
      const project = makeProject(root, { '@fake/web': { body: `emit({ httpRoutes: ${COMPLETE} });` } });
      const result = run(['--hooks-only', '--jsonl'], project, {
        PUTNAMI_WORKSPACE_ROOT: root,
        PUTNAMI_PROJECT_NAME: 'app',
      });
      expect(result.exitCode).toBe(0);
      expect(recorded(project, '@fake/web')).toMatchObject({
        workspaceRoot: root,
        projectName: 'app',
        cacheRoot: join(root, '.putnami', 'hooks-cache', '@fake/web'),
      });
    },
  );

  specTest(
    'runs the hooks in their declared order, then by name',
    { ...SPEC, check: 'hooks-run-in-their-declared-order' },
    () => {
      const complete = `emit({ httpRoutes: ${COMPLETE} });`;
      const project = makeProject(root, {
        '@fake/a-late': { order: 100, body: complete },
        '@fake/b-early': { body: complete },
        '@fake/c-early': { order: 0, body: complete },
      });
      const result = run(['--jsonl', '--hooks-only'], project);
      expect(result.exitCode).toBe(0);
      expect(readFileSync(join(project, 'order.log'), 'utf8')).toBe('@fake/b-early\n@fake/c-early\n@fake/a-late\n');

      const events = result.stdout
        .trim()
        .split('\n')
        .map((line) => JSON.parse(line));
      expect(events.filter((e) => e.type === 'log').map((e) => e.message)).toEqual([
        'hello from @fake/b-early',
        'hello from @fake/c-early',
        'hello from @fake/a-late',
      ]);
      const summary = events.at(-1);
      expect(summary.type).toBe('summary');
      expect(summary.data).toMatchObject({ hookCount: 3, statuses: ['', '', ''], unavailable: [] });
    },
  );

  specTest(
    'refuses two hooks that report one export at two paths',
    { ...SPEC, check: 'conflicting-exports-fail-the-run' },
    () => {
      const project = makeProject(root, {
        '@fake/a': { body: `emit({ exports: { loader: '/x/a.ts' }, httpRoutes: ${COMPLETE} });` },
        '@fake/b': { body: `emit({ exports: { loader: '/x/b.ts' }, httpRoutes: ${COMPLETE} });` },
      });
      const result = run(['--jsonl', '--hooks-only'], project);
      expect(result.exitCode).toBe(1);
      const error = JSON.parse(result.stdout.trim().split('\n').at(-1) ?? '{}');
      expect(error).toMatchObject({
        type: 'error',
        message: 'hook @fake/b: export "loader" conflicts with another hook (/x/a.ts != /x/b.ts)',
      });
    },
  );

  it('names the failed hook and its error', () => {
    const project = makeProject(root, {
      '@fake/a': {
        body: 'console.log(JSON.stringify({ v: 1, type: "error", level: "error", message: "boom" })); process.exit(1);',
      },
    });
    const result = run([], project);
    expect(result.exitCode).toBe(1);
    expect(result.stderr).toContain('putnami-generate: hook @fake/a: hook exited with code 1: boom');
  });

  specTest(
    'keeps the committed inventory when a hook reports its routes unavailable',
    { ...SPEC, check: 'an-unavailable-route-evaluation-keeps-the-committed-inventory' },
    () => {
      const project = makeProject(root, {
        '@fake/a': { body: routeHook('a', '/new') },
        '@fake/b': {
          body: "emit({ httpRoutes: { v: 1, state: 'unavailable', reason: 'the entry point did not load' } });",
        },
        '@fake/c': { body: 'emit({});' },
      });
      mkdirSync(join(project, 'schema'), { recursive: true });
      writeFileSync(join(project, 'schema', 'http-routes.json'), 'committed\n');

      const result = run([], project);
      expect(result.exitCode).toBe(1);
      expect(result.stderr).toContain('cannot tell which routes the project serves');
      expect(result.stderr).toContain('hook @fake/b reported its routes unavailable: the entry point did not load');
      expect(result.stderr).toContain('hook @fake/c reported no route evaluation');
      expect(readFileSync(join(project, 'schema', 'http-routes.json'), 'utf8')).toBe('committed\n');
      expect(existsSync(join(project, '.gen', 'schema', 'http-routes.json'))).toBe(false);

      // --hooks-only reports the causes and leaves the decision to its caller.
      const reported = run(['--jsonl', '--hooks-only'], project);
      expect(reported.exitCode).toBe(0);
      const summary = JSON.parse(reported.stdout.trim().split('\n').at(-1) ?? '{}');
      expect(summary.data.unavailable).toHaveLength(2);
    },
  );

  specTest(
    'removes a committed inventory that no hook produces any more',
    { ...SPEC, check: 'a-project-without-a-workspace-generates-its-route-inventory' },
    () => {
      const project = makeProject(root, { '@fake/a': { body: `emit({ httpRoutes: ${COMPLETE} });` } });
      mkdirSync(join(project, 'schema'), { recursive: true });
      writeFileSync(join(project, 'schema', 'http-routes.json'), 'stale\n');
      mkdirSync(join(project, '.gen', 'infra'), { recursive: true });
      writeFileSync(join(project, '.gen', 'infra', 'old.json'), '{}');
      // The build aggregator's runtime defaults are not a fragment: they stay.
      writeFileSync(join(project, '.gen', 'infra', 'runtime.json'), '{}');

      expect(run([], project).exitCode).toBe(0);
      expect(existsSync(join(project, 'schema', 'http-routes.json'))).toBe(false);
      expect(existsSync(join(project, '.gen', 'infra', 'old.json'))).toBe(false);
      expect(existsSync(join(project, '.gen', 'infra', 'runtime.json'))).toBe(true);
    },
  );

  specTest(
    'refuses a manifest the CLI refuses, whatever hook kind it breaks',
    { ...SPEC, check: 'an-unavailable-route-evaluation-keeps-the-committed-inventory' },
    () => {
      const project = makeProject(root, { '@fake/a': { body: routeHook('a', '/a') } });
      const manifest = join(project, 'node_modules', '@fake', 'a', 'putnami.extension.json');
      const document = JSON.parse(readFileSync(manifest, 'utf8'));
      document.hooks.configExtract = { command: 'bun', args: 'oops' };
      writeFileSync(manifest, JSON.stringify(document));
      mkdirSync(join(project, 'schema'), { recursive: true });
      writeFileSync(join(project, 'schema', 'http-routes.json'), 'committed\n');

      const result = run([], project);
      expect(result.exitCode).toBe(1);
      expect(result.stderr).toContain(
        '@fake/a: putnami.extension.json is malformed: hooks.configExtract.args is not an array of strings',
      );
      expect(readFileSync(join(project, 'schema', 'http-routes.json'), 'utf8')).toBe('committed\n');
    },
  );

  it('fails a hook whose descendant keeps its output open, without waiting for it', () => {
    const project = makeProject(root, {
      '@fake/a': {
        body: [
          "const { spawn } = await import('node:child_process');",
          "spawn('sleep', ['30'], { stdio: 'inherit', detached: true }).unref();",
          `emit({ httpRoutes: ${COMPLETE} });`,
        ].join('\n'),
      },
    });
    const started = Date.now();
    const result = run(['--hooks-only', '--jsonl'], project);
    expect(Date.now() - started).toBeLessThan(20_000);
    // The CLI reports a run whose pipes outlive the wait delay as exit code -1.
    expect(result.exitCode).toBe(1);
    expect(result.stdout).toContain('hook @fake/a: hook exited with code -1');
  }, 30_000);

  it('reports a usage error', () => {
    const result = run(['--mode', 'deploy'], root);
    expect(result.exitCode).toBe(2);
    expect(result.stderr).toContain('--mode must be one of build, test, serve');
  });
});

interface ParityHook {
  name: string;
  stdout: string;
  stderr?: string;
  exitCode?: number;
  order?: number;
  manifest?: string;
  missing?: boolean;
  link?: boolean;
  sleepMs?: number;
  timeoutMs?: number;
}

interface ParityCase {
  name: string;
  packageJson?: string;
  hooks: ParityHook[];
  expect: {
    exports?: Record<string, string>;
    assets?: Record<string, string>;
    statuses?: string[];
    unavailable?: string[];
    unavailablePrefixes?: string[];
    error?: string;
    errorPrefix?: string;
    order?: string[];
    context?: Record<string, Record<string, unknown>>;
    env?: Record<string, string>;
  };
}

/** The corpus the CLI's Go hook loop replays too (typescript/extension/internal/hooks/parity_test.go); its description gives the schema. */
const PARITY = JSON.parse(readFileSync(resolve(import.meta.dir, '../fixtures/hook-runner-parity.json'), 'utf8')) as {
  cases: ParityCase[];
};

function parityRoot(project: string, hook: ParityHook): string {
  return hook.link
    ? join(project, 'packages', hook.name.split('/').at(-1) ?? hook.name)
    : join(project, 'node_modules', ...hook.name.split('/'));
}

function parityExpand(text: string, project: string, hooks: ParityHook[]): string {
  let out = text;
  for (const hook of hooks) out = out.replaceAll(`{root:${hook.name}}`, parityRoot(project, hook));
  return out.replaceAll('{project}', project);
}

function writeParityProject(project: string, parity: ParityCase): void {
  const dependencies: Record<string, string> = {};
  mkdirSync(project, { recursive: true });
  for (const hook of parity.hooks) {
    dependencies[hook.name] = hook.link ? 'workspace:*' : '1.0.0';
    if (hook.missing) continue;
    const pkg = parityRoot(project, hook);
    mkdirSync(join(pkg, 'bin'), { recursive: true });
    const definition: Record<string, unknown> = { command: 'bun', args: ['run', '{extensionRoot}/bin/generate.ts'] };
    if (hook.order !== undefined) definition['order'] = hook.order;
    if (hook.timeoutMs !== undefined) definition['timeoutMs'] = hook.timeoutMs;
    writeFileSync(
      join(pkg, 'putnami.extension.json'),
      hook.manifest ?? JSON.stringify({ hooks: { preBuild: definition } }),
    );
    writeFileSync(join(pkg, 'hook.json'), JSON.stringify(hook));
    writeFileSync(
      join(pkg, 'bin', 'generate.ts'),
      [
        "import { appendFileSync, readFileSync, writeFileSync } from 'node:fs';",
        "const hook = JSON.parse(readFileSync(new URL('../hook.json', import.meta.url), 'utf8'));",
        "const contextPath = process.argv[process.argv.indexOf('--putnami-context') + 1];",
        "const context = JSON.parse(readFileSync(contextPath, 'utf8'));",
        "const env = Object.fromEntries(['PUTNAMI_PROJECT_ROOT', 'PUTNAMI_WORKSPACE_ROOT', 'PUTNAMI_PREBUILD_CONTEXT'].map((k) => [k, process.env[k]]));",
        "writeFileSync(new URL('../seen.json', import.meta.url), JSON.stringify({ context, env }));",
        "appendFileSync(context.projectRoot + '/order.log', hook.name + '\\n');",
        'if (hook.sleepMs) await Bun.sleep(hook.sleepMs);',
        'process.stdout.write(hook.stdout);',
        "process.stderr.write(hook.stderr ?? '');",
        'process.exitCode = hook.exitCode ?? 0;',
      ].join('\n'),
    );
    if (hook.link) {
      const link = join(project, 'node_modules', ...hook.name.split('/'));
      mkdirSync(join(link, '..'), { recursive: true });
      symlinkSync(pkg, link);
    }
  }
  writeFileSync(join(project, 'package.json'), parity.packageJson ?? JSON.stringify({ name: 'app', dependencies }));
}

describe('putnami-generate reports what the CLI hook loop reports', () => {
  let root: string;

  beforeEach(() => {
    root = mkdtempSync(join(tmpdir(), 'putnami-generate-parity-'));
  });

  afterEach(() => {
    rmSync(root, { recursive: true, force: true });
  });

  for (const parity of PARITY.cases) {
    it(parity.name, () => {
      // Real paths, as discovery resolves a workspace: link (macOS keeps
      // temporary directories under a symlinked /var).
      const project = join(realpathSync(root), 'app');
      writeParityProject(project, parity);
      const { expect: want } = parity;

      const result = run(['--hooks-only', '--jsonl', '--project', project], root, { PUTNAMI_PROJECT_NAME: 'app' });
      const last = JSON.parse(result.stdout.trim().split('\n').at(-1) ?? '{}');

      if (want.order !== undefined) {
        const logged = existsSync(join(project, 'order.log'))
          ? readFileSync(join(project, 'order.log'), 'utf8').trim().split('\n').filter(Boolean)
          : [];
        expect(logged).toEqual(want.order);
      }
      for (const [hook, members] of Object.entries(want.context ?? {})) {
        const hookDef = parity.hooks.find((h) => h.name === hook);
        if (!hookDef) throw new Error(`no hook ${hook} in the case`);
        const seen = JSON.parse(readFileSync(join(parityRoot(project, hookDef), 'seen.json'), 'utf8'));
        for (const [key, value] of Object.entries(members)) {
          expect(seen.context[key]).toEqual(
            typeof value === 'string' ? parityExpand(value, project, parity.hooks) : value,
          );
        }
        for (const [key, value] of Object.entries(want.env ?? {})) {
          expect(seen.env[key]).toBe(parityExpand(value, project, parity.hooks));
        }
      }
      if (want.error !== undefined || want.errorPrefix !== undefined) {
        expect(result.exitCode).toBe(1);
        expect(last.type).toBe('error');
        if (want.error !== undefined) expect(last.message).toBe(parityExpand(want.error, project, parity.hooks));
        if (want.errorPrefix !== undefined) expect(last.message.startsWith(want.errorPrefix)).toBe(true);
        return;
      }
      expect(result.exitCode).toBe(0);
      expect(last.type).toBe('summary');
      expect(last.data).toMatchObject({
        protocol: 1,
        exports: want.exports,
        assets: want.assets,
        statuses: want.statuses,
      });
      if (want.unavailablePrefixes !== undefined) {
        expect(last.data.unavailable).toHaveLength(want.unavailablePrefixes.length);
        want.unavailablePrefixes.forEach((prefix, index) => {
          expect(last.data.unavailable[index].startsWith(prefix)).toBe(true);
        });
      } else {
        expect(last.data.unavailable).toEqual(want.unavailable);
      }
    }, 30_000);
  }
});
