/**
 * Each option `react()` takes either reaches the plugin or is reported: an
 * option the docs used to show and that nothing applies logs one warning that
 * says so, and names where the setting lives when it lives elsewhere.
 */
import { mkdirSync, mkdtempSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect } from 'bun:test';
import { resetConfigLoader, resetDefaultLogger, setRootLogger } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { MemoryLogger } from '@putnami/runtime/testing';
import { application } from '@putnami/application';
import { getProjectRoot } from '@putnami/utils';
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

const PAGES_FOLDER =
  'the generate step and the server read the pages folder from scanPath or scanRoots under putnami.react: in a ' +
  'configuration file';

/** The folders the plugin looks for the pages in. */
const pageFolders = (plugin: ReactPlugin) => (plugin as unknown as { pageFolders: string[] }).pageFolders;

const RETIRED = [
  ['minify', false, 'the production client build is always minified'],
  ['sourcemap', 'inline', 'the production client build writes no source maps'],
  ['splitting', false, 'the production client build always splits its chunks'],
  ['buildEnable', false, 'the generate step always builds the client'],
  ['scriptsFolder', 'bundles', 'the client scripts are written under react/ in .gen/<publicFolder>/'],
  ['scanFolder', 'routes', PAGES_FOLDER],
  ['autoScan', false, PAGES_FOLDER],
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
  'react({ vendorChunk }) warns and names where the client build reads it',
  { ...SPEC, check: 'a-build-option-in-react-warns' },
  () => {
    react({ vendorChunk: false });

    expect(warnings()).toEqual([
      'react({ vendorChunk: false }) has no effect: the client build reads it from ' +
        'options["@putnami/web:generate"].react.vendorChunk in putnami.json, or under putnami.react: in a ' +
        'configuration file (conf/.env.yaml).',
    ]);
  },
);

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
  'react({ scanPath, scanRoots }) warns, and the server looks for the pages in the folder the configuration files name',
  {
    feature: SPEC.feature,
    requirement: 'pages-folder-from-configuration-files',
    check: 'a-pages-folder-in-react-warns',
  },
  () => {
    const plugin = react({ scanPath: 'src/elsewhere', scanRoots: [{ path: 'src/projects/web' }] });

    expect(pageFolders(plugin)).toEqual([join(getProjectRoot(), 'src', 'app')]);
    expect(applicationConfig(plugin)).not.toHaveProperty('scanPath');
    expect(applicationConfig(plugin)).not.toHaveProperty('scanRoots');
    const fix = (key: string) =>
      `set ${key} under putnami.react: in a configuration file (conf/.env.yaml), which the generate step and the server read.`;
    expect(warnings()).toEqual([
      `react({ scanPath }) has no effect: ${fix('scanPath')}`,
      `react({ scanRoots }) has no effect: ${fix('scanRoots')}`,
    ]);
  },
);

/** The configuration files hold `yaml`: CONFIG_DATA, the source above them all, stands for them. */
function configure(yaml: string): void {
  process.env['CONFIG_DATA'] = yaml;
  resetConfigLoader();
}

describe('the pages folder of the configuration files', () => {
  let project: string;
  const originalProjectRoot = process.env['PUTNAMI_PROJECT_ROOT'];
  const originalConfigData = process.env['CONFIG_DATA'];

  beforeEach(() => {
    project = realpathSync(mkdtempSync(join(tmpdir(), 'putnami-pages-folder-')));
    process.env['PUTNAMI_PROJECT_ROOT'] = project;
  });

  afterEach(() => {
    for (const [key, value] of [
      ['PUTNAMI_PROJECT_ROOT', originalProjectRoot],
      ['CONFIG_DATA', originalConfigData],
    ] as const) {
      if (value === undefined) delete process.env[key];
      else process.env[key] = value;
    }
    resetConfigLoader();
    rmSync(project, { recursive: true, force: true });
  });

  specTest(
    'the server looks for the pages in putnami.react.scanPath, resolved against the project root',
    {
      feature: SPEC.feature,
      requirement: 'pages-folder-from-configuration-files',
      check: 'the-generate-step-and-the-server-read-one-pages-folder',
    },
    () => {
      configure('putnami:\n  react:\n    scanPath: src/pages\n');

      const plugin = react();

      expect(pageFolders(plugin)).toEqual([join(project, 'src', 'pages')]);
      expect(plugin.reactApplicationPath).toBe(join(project, '.gen', 'src', 'pages', '.react-application.gen.tsx'));
      expect(warnings()).toEqual([]);
    },
  );

  specTest(
    'the server serves, and guards, each folder putnami.react.scanRoots names',
    {
      feature: SPEC.feature,
      requirement: 'pages-folder-from-configuration-files',
      check: 'the-generate-step-and-the-server-read-one-pages-folder',
    },
    async () => {
      configure('putnami:\n  react:\n    scanRoots:\n      - path: src/app\n      - path: src/tasks/web\n');
      mkdirSync(join(project, 'src', 'tasks', 'web'), { recursive: true });
      writeFileSync(
        join(project, 'src', 'tasks', 'web', 'page.tsx'),
        'export default function Page() { return null; }\n',
      );

      const plugin = react();

      expect(pageFolders(plugin)).toEqual([join(project, 'src', 'app'), join(project, 'src', 'tasks', 'web')]);
      expect(plugin.generatedOutputs()).toEqual({
        outputs: [join(project, '.gen', 'src', 'app', '.react-application.gen.tsx')],
        inputs: [join(project, 'src', 'tasks', 'web')],
      });
      await plugin.warmup(application());
      expect(plugin.missingGeneratedRoutes?.message).toContain('page routes of src/tasks/web');
    },
  );

  specTest(
    'putnami.react.scanFolder and autoScan in a configuration file warn that they have no effect',
    { ...SPEC, check: 'a-retired-react-option-warns' },
    () => {
      configure('putnami:\n  react:\n    scanFolder: routes\n    autoScan: false\n');

      const plugin = react();

      expect(pageFolders(plugin)).toEqual([join(project, 'src', 'app')]);
      expect(warnings()).toEqual([
        `putnami.react.scanFolder in a configuration file has no effect: ${PAGES_FOLDER}. Remove the option.`,
        `putnami.react.autoScan in a configuration file has no effect: ${PAGES_FOLDER}. Remove the option.`,
      ]);
    },
  );
});
