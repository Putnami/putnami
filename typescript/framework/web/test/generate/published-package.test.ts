/**
 * The web build hook as the published package runs it. The test transpiles
 * this package with the arguments the npm package job passes to bun build
 * (typescript/extension/internal/build/transpile.go: a server graph of the
 * default export and the bins, a browser graph of the browser-only exports,
 * each minified with code splitting and the dependencies external), emits its
 * declarations as the build~types step does (internal/build/types.go: tsc on
 * the src and bin sources without the tests, with the extension's compiler
 * options), stages a package.json whose .ts paths are rewritten to .js and
 * whose exports name their declarations (internal/pkg/npm.go), installs it in
 * a project outside any workspace, and runs there the hook its
 * putnami.extension.json declares, as the generate runner does, and the type
 * check of the project.
 */
import { afterAll, beforeAll, describe, expect, setDefaultTimeout } from 'bun:test';
import {
  cpSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  realpathSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import { basename, dirname, join } from 'node:path';
import { specTest } from '@putnami/runtime/spectest';
import { CLIENT_BUILD_BIN } from '../../src/ssr/generator/web-package';

setDefaultTimeout(120_000);

const packageRoot = join(import.meta.dir, '..', '..');
const frameworkRoot = join(packageRoot, '..');
const fixtureRoot = join(packageRoot, 'test', 'fixtures', 'stylesheet-app');

/** The export conditions whose entries the package job builds in the browser graph. */
const BROWSER_CONDITIONS = new Set(['browser', 'react-native']);

interface Manifest {
  main?: string;
  bin?: Record<string, string>;
  exports?: Record<string, string | Record<string, string>>;
  browser?: Record<string, string>;
  dependencies?: Record<string, string>;
  peerDependencies?: Record<string, string>;
  devDependencies?: Record<string, string>;
  private?: boolean;
}

const sorted = (record: Record<string, unknown>) => Object.keys(record).sort();

/** The package job's partition of the entries: exports, then bins, server unless only a browser condition reaches them. */
function entrypointPlan(manifest: Manifest): { server: string[]; browser: string[] } {
  const order: string[] = [];
  const serverReached = new Set<string>();
  const record = (path: string, browser: boolean) => {
    if (!order.includes(path)) order.push(path);
    if (!browser) serverReached.add(path);
  };
  const exports = manifest.exports ?? {};
  for (const key of sorted(exports)) {
    const value = exports[key];
    if (typeof value === 'string') {
      record(value, false);
      continue;
    }
    for (const condition of sorted(value ?? {})) {
      const target = value?.[condition];
      if (target) record(target, BROWSER_CONDITIONS.has(condition));
    }
  }
  const bins = manifest.bin ?? {};
  return {
    server: [...order.filter((path) => serverReached.has(path)), ...sorted(bins).map((name) => bins[name] ?? '')],
    browser: order.filter((path) => !serverReached.has(path)),
  };
}

function transpile(manifest: Manifest, outdir: string, target: 'bun' | 'browser', entries: string[]): void {
  const externals = sorted({ ...manifest.dependencies, ...manifest.peerDependencies }).flatMap((name) => [
    '--external',
    name,
  ]);
  const build = Bun.spawnSync(
    [
      process.execPath,
      'build',
      ...externals,
      '--outdir',
      outdir,
      '--target',
      target,
      '--root',
      packageRoot,
      '--env=disable',
      '--minify-syntax',
      '--minify-whitespace',
      '--minify-identifiers',
      '--splitting',
      '--format=esm',
      ...entries.map((entry) => join(packageRoot, entry)),
    ],
    { cwd: packageRoot, stdout: 'pipe', stderr: 'pipe', timeout: 110_000 },
  );
  if (build.exitCode !== 0) throw new Error(`bun build --target ${target} failed: ${build.stderr.toString()}`);
}

/** The package job's package.json path rewrite: a .ts or .tsx target becomes .js. */
function toJs<T>(value: T): T {
  if (typeof value === 'string') return value.replace(/\.tsx?$/, '.js') as T;
  if (value && typeof value === 'object') {
    return Object.fromEntries(Object.entries(value).map(([key, entry]) => [toJs(key), toJs(entry)])) as T;
  }
  return value;
}

/** The `typescript` the workspace installs: the nearest `node_modules/typescript` at or above the package. */
function typeScript(): { tsc: string; major: number } {
  for (let dir = packageRoot; ; dir = dirname(dir)) {
    const root = join(dir, 'node_modules', 'typescript');
    if (existsSync(join(root, 'bin', 'tsc'))) {
      const { version } = JSON.parse(readFileSync(join(root, 'package.json'), 'utf8')) as { version: string };
      return { tsc: join(root, 'bin', 'tsc'), major: Number.parseInt(version, 10) };
    }
    if (dirname(dir) === dir) throw new Error(`no typescript above ${packageRoot}`);
  }
}

/** The compiler options every tsc run of the extension sets (`tscCompilerFlags`). */
function compilerFlags(major: number): string[] {
  const ignoreDeprecations: Record<number, string> = { 5: '5.0', 6: '6.0' };
  return [
    '--experimentalDecorators',
    '--strict',
    'true',
    '--target',
    'esnext',
    '--module',
    'esnext',
    '--types',
    'bun',
    '--moduleResolution',
    'bundler',
    '--jsx',
    'react-jsx',
    '--lib',
    'ESNext,DOM',
    '--skipLibCheck',
    'true',
    '--skipDefaultLibCheck',
    'true',
    '--forceConsistentCasingInFileNames',
    'true',
    ...(ignoreDeprecations[major] ? ['--ignoreDeprecations', ignoreDeprecations[major]] : []),
    '--pretty',
    'false',
  ];
}

/**
 * The scratch tsconfig of the build~types step (`createTypesTsConfig`): it extends the
 * project's tsconfig, reads its sources without the tests, and takes tsc's default type
 * roots of the project.
 */
function typesTsconfig(dir: string, project: string): string {
  const inProject = (patterns: string[]) => patterns.map((pattern) => join(project, pattern));
  const typeRoots: string[] = [];
  for (let current = project; ; current = dirname(current)) {
    typeRoots.push(join(current, 'node_modules', '@types'));
    if (dirname(current) === current) break;
  }
  const path = join(dir, `tsconfig.types.${basename(project)}.json`);
  writeFileSync(
    path,
    JSON.stringify({
      extends: join(project, 'tsconfig.json'),
      compilerOptions: { typeRoots },
      include: inProject(['src/**/*.ts', 'src/**/*.tsx', 'bin/**/*.ts', '.gen/**/*.ts', '.gen/**/*.tsx']),
      exclude: inProject(['**/*.test.ts', '**/*.spec.ts', '**/*.test.tsx', '**/*.spec.tsx']),
    }),
  );
  return path;
}

/** Runs tsc from `cwd` and returns its diagnostics, empty when it passes. */
function tsc(cwd: string, args: string[]): string {
  const { tsc: compiler, major } = typeScript();
  const run = Bun.spawnSync([process.execPath, compiler, ...args, ...compilerFlags(major)], {
    cwd,
    stdout: 'pipe',
    stderr: 'pipe',
    timeout: 110_000,
  });
  return run.exitCode === 0 ? '' : `${run.stdout}${run.stderr}`.trim() || `tsc exited ${run.exitCode}`;
}

/** The package job's `injectExportTypes`: each export whose declaration exists names it first, as `types`. */
function withTypes(exports: Manifest['exports'], root: string): Manifest['exports'] {
  const declaration = (path: string | undefined) => {
    const dts = path?.replace(/\.js$/, '.d.ts');
    return dts && dts !== path && existsSync(join(root, dts)) ? dts : undefined;
  };
  return Object.fromEntries(
    Object.entries(exports ?? {}).map(([key, value]) => {
      if (typeof value === 'string') {
        const types = declaration(value);
        return [key, types ? { types, default: value } : value];
      }
      const types = declaration(value['default'] ?? value['browser']);
      return [key, types && !value['types'] ? { types, ...value } : value];
    }),
  );
}

let scratch: string;
let projectRoot: string;
let installed: string;

beforeAll(() => {
  scratch = mkdtempSync(join(tmpdir(), 'putnami-web-published-'));
  projectRoot = join(scratch, 'app');
  const modules = join(projectRoot, 'node_modules');
  installed = join(modules, '@putnami', 'web');

  const manifest = JSON.parse(readFileSync(join(packageRoot, 'package.json'), 'utf8')) as Manifest;
  const plan = entrypointPlan(manifest);
  const lib = join(scratch, 'lib');
  transpile(manifest, lib, 'bun', plan.server);
  if (plan.browser.length > 0) transpile(manifest, lib, 'browser', plan.browser);
  const types = join(scratch, 'types');
  const emitted = tsc(packageRoot, [
    '--rootDir',
    '.',
    '--outDir',
    types,
    '--declaration',
    '--emitDeclarationOnly',
    '--declarationMap',
    '--project',
    typesTsconfig(scratch, packageRoot),
  ]);
  if (emitted !== '') throw new Error(`the declarations of the package do not build:\n${emitted}`);
  mkdirSync(join(modules, '@putnami'), { recursive: true });
  cpSync(lib, installed, { recursive: true });
  cpSync(types, installed, { recursive: true });
  cpSync(join(packageRoot, 'putnami.extension.json'), join(installed, 'putnami.extension.json'));
  const main = toJs(manifest.main);
  writeFileSync(
    join(installed, 'package.json'),
    JSON.stringify(
      {
        ...manifest,
        main,
        types: main?.replace(/\.js$/, '.d.ts'),
        bin: toJs(manifest.bin),
        exports: withTypes(toJs(manifest.exports), installed),
        browser: toJs(manifest.browser),
        devDependencies: undefined,
        private: undefined,
      },
      null,
      2,
    ),
  );

  // The consumer: the stylesheet fixture, its framework dependencies from this workspace's sources.
  cpSync(fixtureRoot, projectRoot, { recursive: true });
  writeFileSync(join(projectRoot, 'putnami.json'), '{"name":"@example/published-web-app"}\n');
  writeFileSync(
    join(projectRoot, 'package.json'),
    '{"name":"@example/published-web-app","version":"0.0.0","private":true,"main":"src/main.ts"}\n',
  );
  // The compiler options a Putnami workspace sets that bear on an import's type.
  writeFileSync(
    join(projectRoot, 'tsconfig.json'),
    '{"compilerOptions":{"jsx":"react-jsx","module":"esnext","target":"esnext","moduleResolution":"bundler","noPropertyAccessFromIndexSignature":true}}\n',
  );
  for (const name of ['application', 'runtime', 'utils']) {
    symlinkSync(join(frameworkRoot, name), join(modules, '@putnami', name), 'junction');
  }
  for (const name of ['react', 'react-dom', 'react-router']) {
    symlinkSync(realpathSync(join(packageRoot, 'node_modules', name)), join(modules, name), 'junction');
  }
  // The type packages an install of the project leaves.
  mkdirSync(join(modules, '@types'), { recursive: true });
  for (const name of ['bun', 'react', 'react-dom']) {
    const source = [packageRoot, frameworkRoot, join(frameworkRoot, '..', '..')]
      .map((dir) => join(dir, 'node_modules', '@types', name))
      .find((path) => existsSync(path));
    if (source === undefined) throw new Error(`@types/${name} is not installed`);
    symlinkSync(realpathSync(source), join(modules, '@types', name), 'junction');
  }
});

afterAll(() => {
  rmSync(scratch, { recursive: true, force: true });
});

describe('the published package', () => {
  specTest(
    'builds the client bundle and its stylesheets in a project outside any workspace',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'stylesheets-compile-at-build-time',
      check: 'the-published-package-compiles-stylesheets-outside-a-workspace',
    },
    () => {
      const extension = JSON.parse(readFileSync(join(installed, 'putnami.extension.json'), 'utf8')) as {
        hooks: { preBuild: { command: string; args: string[] } };
      };
      expect(extension.hooks.preBuild.command).toBe('bun');
      const contextPath = join(scratch, 'context.json');
      writeFileSync(
        contextPath,
        JSON.stringify({
          workspaceRoot: projectRoot,
          projectRoot,
          extensionRoot: installed,
          outputRoot: join(projectRoot, '.gen'),
          cacheRoot: join(projectRoot, '.putnami', 'hooks-cache', '@putnami/web'),
          debug: false,
          hook: 'preBuild',
          extension: '@putnami/web',
          projectName: '@example/published-web-app',
          mode: 'build',
        }),
      );
      const args = extension.hooks.preBuild.args.map((arg) =>
        arg
          .replaceAll('{extensionRoot}', installed)
          .replaceAll('{projectRoot}', projectRoot)
          .replaceAll('{workspaceRoot}', projectRoot),
      );
      const env: Record<string, string> = {};
      for (const [key, value] of Object.entries(process.env)) {
        if (value !== undefined && !key.startsWith('PUTNAMI_')) env[key] = value;
      }
      const run = Bun.spawnSync([process.execPath, ...args, '--putnami-context', contextPath], {
        cwd: projectRoot,
        stdout: 'pipe',
        stderr: 'pipe',
        timeout: 110_000,
        env: {
          ...env,
          PUTNAMI_PROJECT_ROOT: projectRoot,
          PUTNAMI_WORKSPACE_ROOT: projectRoot,
          PUTNAMI_PREBUILD_CONTEXT: 'true',
        },
      });
      expect({ code: run.exitCode, stderr: run.exitCode === 0 ? '' : `${run.stderr}${run.stdout}` }).toEqual({
        code: 0,
        stderr: '',
      });

      const bundle = readdirSync(join(projectRoot, '.gen', 'public', 'react'));
      expect(bundle.some((name) => /^hydrate\.main\.[a-z0-9]+\.js\.gz$/.test(name))).toBe(true);
      expect(bundle.filter((name) => name.endsWith('.css.gz')).length).toBeGreaterThanOrEqual(4);
      const application = readFileSync(join(projectRoot, '.gen', 'src', 'app', '.react-application.gen.tsx'), 'utf8');
      expect(application).toMatch(/\.reactStylesheets\(/);

      // The package ships the client build as a bin of its own.
      const published = JSON.parse(readFileSync(join(installed, 'package.json'), 'utf8')) as Manifest;
      const worker = published.bin?.[CLIENT_BUILD_BIN] ?? '';
      expect(worker).toBe('./bin/client-build.js');
      expect(existsSync(join(installed, worker))).toBe(true);
      // Bun reads the tsconfig as configuration: no published module is built from it.
      expect([...new Bun.Glob('**/tsconfig*.js').scanSync(installed)]).toEqual([]);
    },
  );

  specTest(
    'types the .css and CSS Module imports of a project outside any workspace',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'stylesheets-compile-at-build-time',
      check: 'the-published-package-types-css-imports',
    },
    () => {
      // The fixture imports plain stylesheets and reads class names from a CSS Module.
      const sources = [...new Bun.Glob('src/**/*.tsx').scanSync(projectRoot)].map((path) =>
        readFileSync(join(projectRoot, path), 'utf8'),
      );
      expect(sources.some((source) => /^import '\.\/[\w-]+\.css';$/m.test(source))).toBe(true);
      expect(sources.some((source) => /^import \w+ from '\.\/[\w-]+\.module\.css';$/m.test(source))).toBe(true);

      const types = mkdtempSync(join(scratch, 'typecheck-'));
      expect(tsc(projectRoot, ['--noEmit', '--project', typesTsconfig(types, projectRoot)])).toBe('');
    },
  );
});
