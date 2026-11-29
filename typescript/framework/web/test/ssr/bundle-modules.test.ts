import { afterAll, describe, expect, it } from 'bun:test';
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { specTest } from '@putnami/runtime/spectest';
import {
  type BunMetafile,
  bundleModules,
  includedModules,
  isDevelopmentOnlyModule,
} from '../../src/ssr/generator/bundle-modules';

const packageRoot = join(import.meta.dir, '..', '..');
// Under the ignored node_modules: a folder beside the sources joins the package's source binding while it exists.
const testRoot = join(packageRoot, 'node_modules', '.putnami-test');
mkdirSync(testRoot, { recursive: true });
const workRoot = mkdtempSync(join(testRoot, 'bundle-modules-'));

afterAll(() => rmSync(workRoot, { recursive: true, force: true }));

/** Builds `main.ts` with the production flags of the client build and returns its metafile. */
function buildProduction(files: Record<string, string>): BunMetafile {
  const dir = mkdtempSync(join(workRoot, 'build-'));
  for (const [name, source] of Object.entries(files)) writeFileSync(join(dir, name), source);
  const result = Bun.spawnSync(
    [
      process.execPath,
      'build',
      '--production',
      '--target=browser',
      '--format=esm',
      '--splitting',
      `--outdir=${join(dir, 'out')}`,
      `--metafile=${join(dir, 'meta.json')}`,
      'main.ts',
    ],
    // As the client build does: `bun build --production` inlines the builder's NODE_ENV when one
    // is set, and the test runner's `test` would keep the guarded aid.
    { cwd: dir, env: { ...process.env, NODE_ENV: 'production' }, stdout: 'pipe', stderr: 'pipe' },
  );
  if (result.exitCode !== 0) throw new Error(result.stderr.toString());
  return JSON.parse(readFileSync(join(dir, 'meta.json'), 'utf8')) as BunMetafile;
}

describe('development-only modules in a client bundle', () => {
  specTest(
    'reports a development-only module the production bundle includes, and not one its guard drops',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'dev-aids-stay-out-of-production',
      check: 'a-development-only-module-in-a-client-bundle-is-reported',
    },
    () => {
      const metafile = buildProduction({
        'guarded.dev.ts': 'export const guarded = () => "guarded aid";\n',
        'leaked.dev.ts': 'export const leaked = () => "leaked aid";\n',
        'main.ts': [
          'import { guarded } from "./guarded.dev";',
          'import { leaked } from "./leaked.dev";',
          'if (process.env.NODE_ENV !== "production") console.log(guarded());',
          'console.log(leaked());',
          '',
        ].join('\n'),
      });

      const record = bundleModules('react', metafile);
      expect(record.modules).toEqual(['leaked.dev.ts', 'main.ts']);
      expect(record.developmentOnly).toEqual(['leaked.dev.ts']);
    },
  );

  it('names the development builds packages ship and the development JSX runtime', () => {
    expect(isDevelopmentOnlyModule('src/client/overlay.dev.tsx')).toBe(true);
    expect(isDevelopmentOnlyModule('node_modules/react-dom/cjs/react-dom-client.development.js')).toBe(true);
    expect(isDevelopmentOnlyModule('node_modules/react/jsx-dev-runtime.js')).toBe(true);
    expect(isDevelopmentOnlyModule('node_modules/react/cjs/react-jsx-dev-runtime.production.js')).toBe(true);
    expect(isDevelopmentOnlyModule('node_modules/@putnami/web/dist/overlay.dev.js')).toBe(true);
    expect(isDevelopmentOnlyModule('node_modules/@putnami/web/dist/overlay.dev.mjs')).toBe(true);
    expect(isDevelopmentOnlyModule('node_modules/react/cjs/react-jsx-runtime.production.js')).toBe(false);
    expect(isDevelopmentOnlyModule('node_modules/react-router/dist/development/chunk-KS7C4IRE.mjs')).toBe(true);
    expect(isDevelopmentOnlyModule('node_modules/react-router/dist/production/chunk-3MA7PLKB.mjs')).toBe(false);
    expect(isDevelopmentOnlyModule('node_modules/react-dom/cjs/react-dom-client.production.js')).toBe(false);
    expect(isDevelopmentOnlyModule('src/client/device.ts')).toBe(false);
  });

  it('counts a module once across the files of a split bundle, and skips one with no bytes', () => {
    const metafile: BunMetafile = {
      outputs: {
        'a.js': { inputs: { 'b.ts': { bytesInOutput: 3 }, 'a.ts': { bytesInOutput: 9 } } },
        'chunk.js': { inputs: { 'b.ts': { bytesInOutput: 1 }, 'types.ts': { bytesInOutput: 0 } } },
      },
    };
    expect(includedModules(metafile)).toEqual(['a.ts', 'b.ts']);
  });
});
