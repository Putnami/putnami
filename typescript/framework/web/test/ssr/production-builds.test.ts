import { afterAll, describe, expect, it } from 'bun:test';
import { mkdirSync, mkdtempSync, realpathSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import {
  exportTarget,
  packageRootFrom,
  productionBuildOf,
  DEVELOPMENT_ONLY_EXPORTS as DEVELOPMENT_ONLY_PACKAGES,
  productionBuildsPlugin,
  splitSpecifier,
} from '../../src/ssr/generator/production-builds';

const packageRoot = join(import.meta.dir, '..', '..');
// Under the ignored node_modules: a folder beside the sources joins the package's source binding while it exists.
const testRoot = join(packageRoot, 'node_modules', '.putnami-test');
mkdirSync(testRoot, { recursive: true });
const workRoot = mkdtempSync(join(testRoot, 'production-builds-'));

afterAll(() => rmSync(workRoot, { recursive: true, force: true }));

function writeFiles(root: string, files: Record<string, string>): void {
  for (const [name, content] of Object.entries(files)) {
    mkdirSync(dirname(join(root, name)), { recursive: true });
    writeFileSync(join(root, name), content);
  }
}

/** Exports shaped like React Router's: every condition selects `dist/development`. */
const DEVELOPMENT_ONLY_EXPORTS = {
  '.': {
    node: { types: './dist/development/index.d.ts', default: './dist/development/index.js' },
    module: { types: './dist/development/index.d.mts', default: './dist/development/index.mjs' },
    default: { types: './dist/development/index.d.ts', default: './dist/development/index.js' },
  },
  './dom': {
    module: './dist/development/dom.mjs',
    default: './dist/development/dom.js',
  },
  './package.json': './package.json',
};

/** A project whose `node_modules` holds a package with development-only exports. */
function project(name: string, files: Record<string, string>): string {
  const root = mkdtempSync(join(workRoot, 'project-'));
  writeFiles(join(root, 'node_modules', name), {
    'package.json': JSON.stringify({ name, exports: DEVELOPMENT_ONLY_EXPORTS }),
    ...files,
  });
  return root;
}

describe('exportTarget', () => {
  it('walks the conditions in the order the package lists them', () => {
    expect(exportTarget(DEVELOPMENT_ONLY_EXPORTS['.'], ['browser', 'module', 'import', 'default'])).toBe(
      './dist/development/index.mjs',
    );
    expect(exportTarget(DEVELOPMENT_ONLY_EXPORTS['.'], ['node', 'import'])).toBe('./dist/development/index.js');
    expect(exportTarget({ development: './dev.js', default: './prod.js' }, ['browser'])).toBe('./prod.js');
    expect(exportTarget([{ worker: './w.js' }, './fallback.js'], ['browser'])).toBe('./fallback.js');
    expect(exportTarget(undefined, ['browser'])).toBeUndefined();
  });
});

describe('splitSpecifier', () => {
  it('separates the package name from its export subpath', () => {
    expect(splitSpecifier('react-router')).toEqual({ name: 'react-router', subpath: '.' });
    expect(splitSpecifier('react-router/dom')).toEqual({ name: 'react-router', subpath: './dom' });
    expect(splitSpecifier('@scope/pkg/a/b')).toEqual({ name: '@scope/pkg', subpath: './a/b' });
  });
});

describe('productionBuildOf', () => {
  it('takes the file of the same name under dist/production', () => {
    const root = project('dev-only', {
      'dist/development/index.mjs': '',
      'dist/production/index.mjs': '',
      'dist/development/dom.mjs': '',
    });
    const pkg = join(root, 'node_modules', 'dev-only');
    expect(productionBuildOf(pkg, '.')).toBe(realpathSync(join(pkg, 'dist', 'production', 'index.mjs')));
    // No production file of that name: the package's own resolution stands.
    expect(productionBuildOf(pkg, './dom')).toBeUndefined();
    expect(productionBuildOf(pkg, './missing')).toBeUndefined();
  });
});

describe('packageRootFrom', () => {
  it('finds the package in node_modules from the importer up, then in NODE_PATH', () => {
    const root = project('dev-only', {});
    const nested = join(root, 'src', 'pages');
    mkdirSync(nested, { recursive: true });
    expect(packageRootFrom('dev-only', nested, '')).toBe(join(root, 'node_modules', 'dev-only'));
    const elsewhere = mkdtempSync(join(workRoot, 'elsewhere-'));
    expect(packageRootFrom('dev-only', elsewhere, '')).toBeUndefined();
    expect(packageRootFrom('dev-only', elsewhere, join(root, 'node_modules'))).toBe(
      join(root, 'node_modules', 'dev-only'),
    );
  });
});

describe('productionBuildsPlugin', () => {
  it('bundles the production build of a package whose exports name only its development build', async () => {
    const root = project('dev-only', {
      'dist/development/index.mjs': 'import { flag } from "./chunk-dev.mjs"; export const mode = flag;',
      'dist/development/chunk-dev.mjs': 'export const flag = "development build";',
      'dist/production/index.mjs': 'import { flag } from "./chunk-prod.mjs"; export const mode = flag;',
      'dist/production/chunk-prod.mjs': 'export const flag = "production build";',
    });
    writeFiles(root, { 'main.ts': 'import { mode } from "dev-only"; console.log(mode);' });
    const result = await Bun.build({
      entrypoints: [join(root, 'main.ts')],
      target: 'browser',
      conditions: ['browser'],
      metafile: true,
      plugins: [productionBuildsPlugin(['dev-only'])],
    });
    expect(result.success).toBe(true);
    const output = await result.outputs[0]?.text();
    expect(output).toContain('production build');
    expect(output).not.toContain('development build');
  });

  it('keeps one module for a package two symlinks reach, as an isolated linker lays it out', async () => {
    const root = mkdtempSync(join(workRoot, 'linked-'));
    writeFiles(join(root, 'store', 'dev-only'), {
      'package.json': JSON.stringify({ name: 'dev-only', exports: DEVELOPMENT_ONLY_EXPORTS }),
      'dist/development/index.mjs': 'export const state = { build: "development build" };',
      'dist/production/index.mjs': 'export const state = { build: "production build" };',
    });
    writeFiles(root, {
      'main.ts': 'import { state } from "dev-only"; import { same } from "./lib/index.ts"; console.log(same(state));',
      'lib/index.ts': 'import { state } from "dev-only"; export const same = (other: unknown) => other === state;',
    });
    for (const dir of [root, join(root, 'lib')]) {
      mkdirSync(join(dir, 'node_modules'), { recursive: true });
      symlinkSync(join(root, 'store', 'dev-only'), join(dir, 'node_modules', 'dev-only'), 'junction');
    }
    const result = await Bun.build({
      entrypoints: [join(root, 'main.ts')],
      target: 'browser',
      plugins: [productionBuildsPlugin(['dev-only'])],
    });
    expect(result.success).toBe(true);
    const output = (await result.outputs[0]?.text()) ?? '';
    expect(output.match(/production build/g)?.length).toBe(1);
    expect(output).not.toContain('development build');
  });

  it('leaves a package without a production build to the bundler', async () => {
    const root = project('dev-only', {
      'dist/development/index.mjs': 'export const mode = "development build";',
    });
    writeFiles(root, { 'main.ts': 'import { mode } from "dev-only"; console.log(mode);' });
    const result = await Bun.build({
      entrypoints: [join(root, 'main.ts')],
      target: 'browser',
      plugins: [productionBuildsPlugin(['dev-only'])],
    });
    expect(result.success).toBe(true);
    expect(await result.outputs[0]?.text()).toContain('development build');
  });

  it('resolves nothing itself with no package to resolve, the client build default', async () => {
    const root = project('dev-only', {
      'dist/development/index.mjs': 'export const mode = "development build";',
      'dist/production/index.mjs': 'export const mode = "production build";',
    });
    writeFiles(root, {
      'main.ts': `import { mode } from "dev-only"; import { other } from "${join(root, 'other.ts')}"; console.log(mode, other);`,
      'other.ts': 'export const other = "absolute import";',
    });
    expect(DEVELOPMENT_ONLY_PACKAGES).toEqual([]);
    const result = await Bun.build({
      entrypoints: [join(root, 'main.ts')],
      target: 'browser',
      plugins: [productionBuildsPlugin()],
    });
    expect(result.success).toBe(true);
    const output = (await result.outputs[0]?.text()) ?? '';
    expect(output).toContain('development build');
    expect(output).toContain('absolute import');
  });
});
