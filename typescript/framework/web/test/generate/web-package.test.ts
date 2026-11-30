import { afterEach, beforeEach, describe, expect, it } from 'bun:test';
import { existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { CLIENT_BUILD_BIN, findWebPackage } from '../../src/ssr/generator/web-package';

const packageRoot = join(import.meta.dir, '..', '..');

describe('findWebPackage', () => {
  let scratch: string;
  let installed: string;

  beforeEach(() => {
    scratch = mkdtempSync(join(tmpdir(), 'putnami-web-package-'));
    installed = join(scratch, 'node_modules', '@putnami', 'web');
    mkdirSync(join(installed, 'bin'), { recursive: true });
    writeFileSync(join(scratch, 'package.json'), '{"name":"app","bin":{"putnami-web-client-build":"./nope.js"}}\n');
  });

  afterEach(() => {
    rmSync(scratch, { recursive: true, force: true });
  });

  const publish = (manifest: Record<string, unknown>) =>
    writeFileSync(join(installed, 'package.json'), JSON.stringify({ name: '@putnami/web', ...manifest }));

  it('finds this package and its TypeScript client build bin from the source', () => {
    const found = findWebPackage(join(packageRoot, 'src', 'ssr', 'generator'));
    expect(found).toEqual({ root: packageRoot, clientBuildWorker: join(packageRoot, 'bin', 'client-build.ts') });
    expect(existsSync(found.clientBuildWorker)).toBe(true);
  });

  it('finds the installed package from a bin and from a chunk at its root', () => {
    publish({ bin: { 'putnami-react-generate': './bin/generate.js', [CLIENT_BUILD_BIN]: './bin/client-build.js' } });
    const expected = { root: installed, clientBuildWorker: join(installed, 'bin', 'client-build.js') };
    expect(findWebPackage(join(installed, 'bin'))).toEqual(expected);
    expect(findWebPackage(installed)).toEqual(expected);
  });

  it('skips a package.json that names another package', () => {
    publish({ bin: { [CLIENT_BUILD_BIN]: './bin/client-build.js' } });
    writeFileSync(join(installed, 'bin', 'package.json'), '{"type":"module"}\n');
    expect(findWebPackage(join(installed, 'bin')).root).toBe(installed);
  });

  it('fails on a package that declares no client build bin', () => {
    publish({ bin: { 'putnami-react-generate': './bin/generate.js' } });
    expect(() => findWebPackage(join(installed, 'bin'))).toThrow(`declares no ${CLIENT_BUILD_BIN} bin`);
  });

  it('fails outside the package', () => {
    expect(() => findWebPackage(scratch)).toThrow(`no package.json of @putnami/web holds ${scratch}`);
  });
});
