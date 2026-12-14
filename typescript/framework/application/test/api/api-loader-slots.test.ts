import { afterAll, describe, expect } from 'bun:test';
import { mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, relative } from 'node:path';
import { specTest } from '@putnami/runtime/spectest';
import type { GenerateResult } from '../../src/application';
import { generate } from '../../src/generate/runner';
import { HttpPlugin } from '../../src/http/http.plugin';

/**
 * A workload with several api() plugins: one that only registers routes, one
 * that names a second scan root, one that mounts a workspace library's route
 * folder outside the project, and the default one next to its entry point.
 *
 * The packaged serve entrypoint registers every generated loader under its
 * export key and each plugin looks its own up. Inside the package there is no
 * route folder and `import.meta.dir` names the bundle, so the key cannot come
 * from a scan path. A shared key made the second plugin overwrite the first and
 * every plugin — the registered-only one included — resolve the survivor,
 * dropping a whole route surface from the packaged workload while
 * `putnami serve` still showed it.
 */

const PACKAGE_ROOT = join(import.meta.dir, '..', '..');
const PACKAGED_TIMEOUT_MS = 60_000;
const REPORT_MARKER = 'api-loader-slots-report:';
const originalProjectRoot = process.env['PUTNAMI_PROJECT_ROOT'];
const temporaryRoots: string[] = [];

/** A workspace library that exports its route folder, the way a library names one. */
const LIBRARY = `import { resolve } from 'node:path';
export const apiRoutes = resolve(import.meta.dir, 'api');
`;

const MAIN = `import { resolve } from 'node:path';
import { api, application, endpoint, http } from '@putnami/application';
import { apiRoutes } from '../../../lib/src/index';

export const app = () =>
  application()
    .use(http({ port: 0 }))
    // Registered, not scanned: this plugin owns no generated loader.
    .use(api({ autoScan: false }).register('/jwks', endpoint(() => ({ keys: [] })), 'GET'))
    // A second scan root, named the way a workload names one.
    .use(api({ scanPath: resolve(import.meta.dir, 'internal-api') }))
    // A scan root outside the project: a workspace library's route folder.
    .use(api({ scanPath: apiRoutes, prefix: '/lib' }))
    // The default scan root, found next to this file.
    .use(api());
`;

interface BuiltWorkload {
  workspaceRoot: string;
  projectRoot: string;
  mainPath: string;
  loaders: Record<string, string>;
}

interface PackagedReport {
  packagedRoot: string;
  status: Record<string, number>;
  plugins: Array<{ scanPath: string | null; routes: string[] }>;
}

afterAll(() => {
  if (originalProjectRoot === undefined) delete process.env.PUTNAMI_PROJECT_ROOT;
  else process.env['PUTNAMI_PROJECT_ROOT'] = originalProjectRoot;
  for (const root of temporaryRoots.splice(0)) rmSync(root, { recursive: true, force: true });
});

function routeModule(scope: string): string {
  return `import { endpoint } from '@putnami/application';\nexport default endpoint(() => ({ scope: ${JSON.stringify(scope)} }));\n`;
}

function temporaryRoot(prefix: string): string {
  // Real path: the entry point's import.meta.dir is resolved, and a project
  // root spelled through a symlink would relativize scan paths out of it.
  const root = realpathSync(mkdtempSync(join(tmpdir(), prefix)));
  temporaryRoots.push(root);
  return root;
}

/** The loader exports of a build, the way the packaged entrypoint consumes them. */
function loaderExports(result: GenerateResult): Record<string, string> {
  return Object.fromEntries(
    Object.entries(result.exports ?? {})
      .filter(([key]) => key.endsWith('-loader') && !key.endsWith('client-loader'))
      .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0)),
  );
}

let built: Promise<BuiltWorkload> | undefined;

/**
 * Lay the workload out outside the framework tree — a caller under
 * `typescript/framework/` counts as framework code, so the default api() would
 * never find its folder — and build it once.
 */
function builtWorkload(): Promise<BuiltWorkload> {
  built ??= (async () => {
    // The workspace holds the project and a library beside it, each with its
    // own node_modules: a loader written anywhere but under the project
    // cannot resolve the framework.
    const workspaceRoot = temporaryRoot('putnami-api-loader-slots-');
    const projectRoot = join(workspaceRoot, 'apps', 'app');
    const libraryRoot = join(workspaceRoot, 'lib');
    const mainPath = join(projectRoot, 'src', 'main.ts');
    for (const root of [projectRoot, libraryRoot]) {
      mkdirSync(join(root, 'node_modules', '@putnami'), { recursive: true });
      symlinkSync(PACKAGE_ROOT, join(root, 'node_modules', '@putnami', 'application'), 'dir');
    }
    mkdirSync(join(libraryRoot, 'src', 'api', 'items'), { recursive: true });
    writeFileSync(join(libraryRoot, 'src', 'index.ts'), LIBRARY);
    writeFileSync(join(libraryRoot, 'src', 'api', 'items', 'get.ts'), routeModule('library'));
    mkdirSync(join(projectRoot, 'src', 'internal-api', 'revocations'), { recursive: true });
    mkdirSync(join(projectRoot, 'src', 'api', 'tokens'), { recursive: true });
    writeFileSync(mainPath, MAIN);
    writeFileSync(
      join(projectRoot, 'package.json'),
      JSON.stringify({ name: 'app', main: 'src/main.ts', dependencies: { '@putnami/application': 'workspace:*' } }),
    );
    writeFileSync(join(projectRoot, 'src', 'internal-api', 'revocations', 'get.ts'), routeModule('internal'));
    writeFileSync(join(projectRoot, 'src', 'api', 'tokens', 'get.ts'), routeModule('public'));

    process.env['PUTNAMI_PROJECT_ROOT'] = projectRoot;
    const { app } = (await import(mainPath)) as {
      app: () => { build(options?: object): Promise<GenerateResult> };
    };
    const result = await app().build({ publishCapabilityManifest: false, publishDesignGraph: false });
    return { workspaceRoot, projectRoot, mainPath, loaders: loaderExports(result) };
  })();
  return built;
}

/**
 * The packaged serve entrypoint of the TypeScript extension (GenerateBundledServe):
 * the app first, then one static import and one registration per loader key.
 * Instead of serving forever it calls every route once and reports what each
 * api() plugin ended up owning.
 */
function packagedEntrypoint(entryDir: string, mainPath: string, loaders: Record<string, string>): string {
  const importPath = (path: string) => {
    const withoutExtension = relative(entryDir, path).replace(/\.ts$/, '');
    return withoutExtension.startsWith('.') ? withoutExtension : `./${withoutExtension}`;
  };
  const entries = Object.entries(loaders);
  return [
    `import { ApiPlugin, HttpPlugin, registerModuleLoader } from '@putnami/application';`,
    `import { app } from ${JSON.stringify(importPath(mainPath))};`,
    ...entries.map(([, path], index) => `import * as loaderModule${index} from ${JSON.stringify(importPath(path))};`),
    ...entries.map(
      ([key], index) => `registerModuleLoader(${JSON.stringify(key)}, () => Promise.resolve(loaderModule${index}));`,
    ),
    'const workload = app();',
    'await workload.start();',
    'try {',
    '  const port = workload.getPlugin(HttpPlugin).getServer()?.port;',
    '  const status: Record<string, number> = {};',
    "  for (const path of ['/jwks', '/revocations', '/lib/items', '/tokens']) {",
    "    const response = await fetch(`http://127.0.0.1:${port}${path}`, { headers: { accept: 'application/json' } });",
    '    status[path] = response.status;',
    '  }',
    '  const plugins = workload',
    '    .collectPlugins()',
    '    .flatMap(({ plugin }) => (plugin instanceof ApiPlugin ? [plugin] : []))',
    '    .map((plugin) => ({',
    '      scanPath: plugin.scanPath ?? null,',
    '      routes: plugin.routes.map((route) => `${route.method} ${route.path}`).sort(),',
    '    }));',
    `  console.log(${JSON.stringify(REPORT_MARKER)} + JSON.stringify({ status, plugins }));`,
    '} finally {',
    '  await workload.stop();',
    '}',
    '',
  ].join('\n');
}

let packaged: Promise<PackagedReport> | undefined;

/** Bundle the entrypoint into a root that carries neither src/ nor .gen/, run it once. */
function packagedReport(): Promise<PackagedReport> {
  packaged ??= (async () => {
    const { projectRoot, mainPath, loaders } = await builtWorkload();
    const entryDir = join(projectRoot, '.gen', 'src');
    const entry = join(entryDir, 'serve.bundled.ts');
    writeFileSync(entry, packagedEntrypoint(entryDir, mainPath, loaders));

    const packagedRoot = temporaryRoot('putnami-api-loader-slots-packaged-');
    const build = await Bun.build({ entrypoints: [entry], outdir: packagedRoot, target: 'bun', naming: 'server.js' });
    if (!build.success) throw new Error(build.logs.map((log) => log.message).join('\n'));
    const output = build.outputs.find((artifact) => artifact.kind === 'entry-point');
    if (!output) throw new Error('packaged entrypoint output was not emitted');

    const child = Bun.spawn([process.execPath, output.path], {
      cwd: packagedRoot,
      env: { ...process.env, PWD: packagedRoot, PUTNAMI_PROJECT_ROOT: packagedRoot, NODE_ENV: 'test' },
      stdout: 'pipe',
      stderr: 'pipe',
    });
    const [stdout, stderr, exitCode] = await Promise.all([
      new Response(child.stdout).text(),
      new Response(child.stderr).text(),
      child.exited,
    ]);
    if (exitCode !== 0) throw new Error(`packaged workload exited ${exitCode}:\n${stderr}`);
    // The framework logs to stdout too; the report is the one marked line.
    const line = stdout.split('\n').find((candidate) => candidate.startsWith(REPORT_MARKER));
    if (!line) throw new Error(`packaged workload printed no report:\n${stdout}\n${stderr}`);
    const report = JSON.parse(line.slice(REPORT_MARKER.length)) as Omit<PackagedReport, 'packagedRoot'>;
    return { packagedRoot, ...report };
  })();
  return packaged;
}

describe('api() route loaders in a packaged workload', () => {
  specTest(
    'every scanning api() plugin exports its own route loader',
    {
      feature: 'typescript/application-lifecycle',
      requirement: 'route-loader-activation',
      check: 'every-scanning-api-plugin-exports-its-own-route-loader',
    },
    async () => {
      const { projectRoot, loaders } = await builtWorkload();
      // Slots follow registration order among the plugins that scan; the
      // registered-only plugin exports nothing and takes no slot.
      expect(loaders).toEqual({
        // Outside the project: two levels up, then the library's path.
        'api-1-loader': join(projectRoot, '.gen', '@external', '2', 'lib', 'src', 'api', '.api-application.gen.ts'),
        'api-2-loader': join(projectRoot, '.gen', 'src', 'api', '.api-application.gen.ts'),
        'api-loader': join(projectRoot, '.gen', 'src', 'internal-api', '.api-application.gen.ts'),
        // The generated routes module, which a built application serves by default.
        'routes-loader': join(projectRoot, '.gen', 'src', 'http', 'routes.gen.ts'),
      });
    },
    PACKAGED_TIMEOUT_MS,
  );

  specTest(
    'each scanning api() plugin serves its own routes from the packaged entrypoint',
    {
      feature: 'typescript/application-lifecycle',
      requirement: 'route-loader-activation',
      check: 'each-api-plugin-resolves-only-its-own-route-loader-in-a-package',
    },
    async () => {
      const report = await packagedReport();

      expect(report.status).toEqual({ '/jwks': 200, '/revocations': 200, '/lib/items': 200, '/tokens': 200 });
      // Inside the package the explicit scan root names the bundle's directory
      // and the default api() finds no folder at all: neither could key a
      // loader, which is why the slot does.
      expect(report.plugins.slice(1)).toEqual([
        { scanPath: join(report.packagedRoot, 'internal-api'), routes: ['GET /revocations'] },
        { scanPath: join(report.packagedRoot, 'api'), routes: ['GET /lib/items'] },
        { scanPath: null, routes: ['GET /tokens'] },
      ]);
    },
    PACKAGED_TIMEOUT_MS,
  );

  specTest(
    'an api() plugin that scans nothing adopts no loader in the packaged entrypoint',
    {
      feature: 'typescript/application-lifecycle',
      requirement: 'route-loader-activation',
      check: 'a-plugin-that-does-not-scan-resolves-no-route-loader',
    },
    async () => {
      const report = await packagedReport();

      // `api-loader` is registered, but it belongs to the first scanning
      // plugin: the registered-only plugin keeps exactly what it registered.
      expect(report.plugins[0]).toEqual({ scanPath: null, routes: ['GET /jwks'] });
    },
    PACKAGED_TIMEOUT_MS,
  );

  specTest(
    'an api() scan root outside the project keeps its loader under .gen and is served by the package',
    {
      feature: 'typescript/application-lifecycle',
      requirement: 'route-loader-activation',
      check: 'a-scan-root-outside-the-project-is-served-from-a-loader-under-gen',
    },
    async () => {
      const { workspaceRoot, projectRoot, mainPath, loaders } = await builtWorkload();
      const loader = loaders['api-1-loader']!;

      // The generate step `putnami test` and `putnami build` run writes the
      // same loader, and the route inventory it validates holds the route.
      const generated = await generate({ workspaceRoot, projectRoot, projectName: 'app', mode: 'build' });
      expect(generated.exports['api-1-loader']).toBe(loader);
      expect(readFileSync(generated.httpRoutes!, 'utf8')).toContain('/lib/items');

      // Nothing generated leaves the project's .gen: the library and the
      // workspace beside the project hold only what the test wrote.
      expect(relative(join(projectRoot, '.gen'), loader).startsWith('..')).toBe(false);
      expect(await Bun.file(join(workspaceRoot, 'apps', 'lib')).exists()).toBe(false);
      expect(await new Bun.Glob('**/*.gen.ts').scan({ cwd: join(workspaceRoot, 'lib'), dot: true }).next()).toEqual({
        done: true,
        value: undefined,
      });
      // The loader's imports of the route files stay relative to the loader.
      const routeFile = join(workspaceRoot, 'lib', 'src', 'api', 'items', 'get');
      expect(await Bun.file(loader).text()).toContain(`from '${relative(dirname(loader), routeFile)}'`);

      // Served in process from the generated loader, as `putnami test` serves it.
      const { app } = (await import(mainPath)) as {
        app: () => { start(): Promise<void>; stop(): Promise<void>; getPlugin(type: typeof HttpPlugin): HttpPlugin };
      };
      const workload = app();
      await workload.start();
      try {
        const port = workload.getPlugin(HttpPlugin).getServer()?.port;
        const response = await fetch(`http://127.0.0.1:${port}/lib/items`, { headers: { accept: 'application/json' } });
        expect(await response.json()).toEqual({ scope: 'library' });
      } finally {
        await workload.stop();
      }

      // And from the packaged entrypoint, as the built executable serves it.
      const report = await packagedReport();
      expect(report.status['/lib/items']).toBe(200);
    },
    PACKAGED_TIMEOUT_MS,
  );
});
