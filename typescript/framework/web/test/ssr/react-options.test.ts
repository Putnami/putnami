/**
 * Each option `react()` takes either reaches the plugin or is reported: an
 * option the docs used to show and that nothing applies logs one warning that
 * says so, and names where the setting lives when it lives elsewhere.
 */
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { afterEach, beforeEach, expect } from 'bun:test';
import { resetDefaultLogger, setRootLogger } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { MemoryLogger } from '@putnami/runtime/testing';
import { react, type ReactPlugin } from '../../src/ssr/react-plugin';

const SPEC = {
  feature: 'typescript/web-application-delivery',
  requirement: 'react-options-have-an-effect-or-warn',
} as const;

let memory: MemoryLogger;

beforeEach(() => {
  memory = new MemoryLogger();
  setRootLogger(memory);
});

afterEach(() => {
  resetDefaultLogger();
});

const warnings = () => memory.entries.filter((entry) => entry.level === 'warn').map((entry) => String(entry.message));

/** The config the plugin builds its application from. */
const applicationConfig = (plugin: ReactPlugin) =>
  (plugin as unknown as { applicationConfig: Record<string, unknown> }).applicationConfig;

const RETIRED = [
  ['minify', false, 'the production client build is always minified'],
  ['sourcemap', 'inline', 'the production client build writes no source maps'],
  ['splitting', false, 'the production client build always splits its chunks'],
  ['buildEnable', false, 'the generate step always builds the client'],
  ['scriptsFolder', 'bundles', 'the client scripts are written under react/ in .gen/<publicFolder>/'],
] as const;

for (const [key, value, effect] of RETIRED) {
  specTest(`react({ ${key} }) warns that it has no effect`, { ...SPEC, check: 'a-retired-react-option-warns' }, () => {
    const plugin = react({ [key]: value });

    expect(warnings()).toEqual([`react({ ${key} }) has no effect: ${effect}. Remove the option.`]);
    expect(applicationConfig(plugin)).not.toHaveProperty(key);
  });
}

specTest(
  'react({ publicFolder }) serves the configured folder and names where to set another',
  { ...SPEC, check: 'a-public-folder-other-than-the-served-one-warns' },
  () => {
    const plugin = react({ publicFolder: 'static' });

    expect(applicationConfig(plugin)['publicFolder']).toBe('public');
    expect(warnings()).toEqual([
      'react({ publicFolder: "static" }) has no effect: the pages are served from "public". Set publicFolder ' +
        'under putnami: in a configuration file (conf/.env.yaml), which the generate step, the client build and ' +
        'the server all read.',
    ]);
  },
);

specTest(
  'react({ assetsDir }) serves the configured directory and names where to set another',
  { ...SPEC, check: 'a-public-folder-other-than-the-served-one-warns' },
  () => {
    const plugin = react({ assetsDir: '/srv/assets' });

    expect(applicationConfig(plugin)['assetsDir']).toBeUndefined();
    expect(warnings()).toEqual([
      'react({ assetsDir: "/srv/assets" }) has no effect: the server reads assetsDir under putnami: in a ' +
        'configuration file, or PUTNAMI_ASSETS_DIR.',
    ]);
  },
);

specTest(
  'react({ publicFolder }) set to the served folder logs nothing',
  { ...SPEC, check: 'a-public-folder-other-than-the-served-one-warns' },
  () => {
    react({ publicFolder: 'public' });

    expect(warnings()).toEqual([]);
  },
);

for (const [key, value] of [
  ['port', 8080],
  ['skipLoading', true],
] as const) {
  specTest(
    `react({ ${key} }) warns that the server reads it from a configuration file`,
    { ...SPEC, check: 'a-server-option-in-react-warns' },
    () => {
      const plugin = react({ [key]: value });

      expect(applicationConfig(plugin)[key]).not.toBe(value);
      expect(warnings()).toEqual([
        `react({ ${key} }) has no effect: set ${key} under putnami: in a configuration file (conf/.env.yaml), ` +
          'which the generate step, the client build and the server read.',
      ]);
    },
  );
}

specTest(
  'react({ page }) and the runtime options reach the application that renders the pages',
  { ...SPEC, check: 'a-runtime-option-reaches-the-application' },
  () => {
    const page = () => null as never;
    const plugin = react({ page, ssrTimeout: 5000, csrf: false });

    expect(applicationConfig(plugin)['page']).toBe(page);
    expect(applicationConfig(plugin)['ssrTimeout']).toBe(5000);
    expect(applicationConfig(plugin)['csrf']).toBe(false);
    expect(warnings()).toEqual([]);
  },
);

specTest(
  'react({ scanFolder }) is where the server looks for the pages, next to the calling module',
  { ...SPEC, check: 'a-runtime-option-reaches-the-application' },
  async () => {
    const dir = mkdtempSync(join(tmpdir(), 'putnami-scan-folder-'));
    try {
      mkdirSync(join(dir, 'routes'));
      const entry = join(dir, 'main.ts');
      writeFileSync(
        entry,
        `import { react } from ${JSON.stringify(resolve(import.meta.dir, '../../src/ssr/react-plugin'))};\n` +
          `export const plugin = react({ scanFolder: 'routes' });\n`,
      );
      const { plugin } = (await import(entry)) as { plugin: ReactPlugin };

      expect((plugin as unknown as { scanDir: string }).scanDir).toEndWith(
        join(dir.split('/').pop() as string, 'routes'),
      );
      expect(warnings()).toEqual([]);
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  },
);
