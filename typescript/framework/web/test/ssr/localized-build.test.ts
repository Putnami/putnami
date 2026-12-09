import { afterAll, beforeAll, describe, expect, it } from 'bun:test';
import { mkdirSync, rmSync } from 'node:fs';
import { relative, resolve } from 'node:path';
import { runClientBuild } from '../../src/ssr/generator/client-build.worker';
import { LOCALIZED_BUILD_FLAG, localizedBuildDefine } from '../../src/ssr/generator/localized-build';
import { ReactClientGenerator } from '../../src/ssr/generator/react-client.generator';

// The client build of an application without locales drops the locale code of
// Link and of hydration: the build defines a flag the client code reads inline.

const packageRoot = resolve(import.meta.dir, '..', '..');
const appDir = resolve(packageRoot, 'test', 'fixtures', 'bundle-weight-app', 'app');
const genDir = resolve(appDir, '..', `.gen.${process.pid}`);
const entry = resolve(genDir, '.react-client.gen.tsx');

/** The modules only a localized application runs in the browser. */
const LOCALE_MODULES = [
  'src/shared/i18n/locale.ts',
  'src/shared/i18n/route-aliases.ts',
  'src/shared/i18n/payload.ts',
  'src/client/components/locale-link.ts',
];

interface Metafile {
  outputs: Record<string, { inputs?: Record<string, { bytesInOutput: number }> }>;
}

/** The locale modules with bytes in the production client build of the fixture application. */
async function bundledLocaleModules(localized: boolean | undefined): Promise<string[]> {
  const outdir = resolve(genDir, `out-${String(localized)}`);
  const report = await runClientBuild({
    entrypoint: entry,
    outdir,
    entryNaming: 'hydrate.main.[hash].[ext]',
    reportPath: resolve(genDir, 'report.json'),
    projectRoot: packageRoot,
    localized,
  });
  const bundled: string[] = [];
  for (const output of Object.values((report.metafile as Metafile).outputs)) {
    for (const [input, { bytesInOutput }] of Object.entries(output.inputs ?? {})) {
      if (bytesInOutput > 0) bundled.push(input);
    }
  }
  return LOCALE_MODULES.filter((module) => bundled.some((input) => input.endsWith(module)));
}

describe('localized client build', () => {
  const projectRoot = process.env['PUTNAMI_PROJECT_ROOT'];

  beforeAll(() => {
    mkdirSync(genDir, { recursive: true });
    // The generator names the project root in its header and clears the dev client under it.
    process.env['PUTNAMI_PROJECT_ROOT'] = genDir;
    const options = { scannedDir: appDir, relativeGenDir: relative(genDir, appDir) };
    const generator = new ReactClientGenerator(entry, options.relativeGenDir, appDir);
    generator.addLayout('layout.tsx', options);
    generator.addPage('page.tsx', options);
    generator.addPage('posts/page.tsx', options);
    generator.write();
  });

  afterAll(() => {
    if (projectRoot === undefined) delete process.env['PUTNAMI_PROJECT_ROOT'];
    else process.env['PUTNAMI_PROJECT_ROOT'] = projectRoot;
    rmSync(genDir, { recursive: true, force: true });
  });

  it('defines the flag only when the build knows whether the application serves locales', () => {
    expect(localizedBuildDefine(false)).toEqual({ [LOCALIZED_BUILD_FLAG]: 'false' });
    expect(localizedBuildDefine(true)).toEqual({ [LOCALIZED_BUILD_FLAG]: 'true' });
    expect(localizedBuildDefine(undefined)).toEqual({});
  });

  it('drops the locale code from the bundle of an application without locales', async () => {
    expect(await bundledLocaleModules(false)).toEqual([]);
  });

  it('keeps the locale code in the bundle of a localized application', async () => {
    expect(await bundledLocaleModules(true)).toEqual(LOCALE_MODULES);
  });

  it('keeps the locale code when the build does not say', async () => {
    expect(await bundledLocaleModules(undefined)).toEqual(LOCALE_MODULES);
  });
});
