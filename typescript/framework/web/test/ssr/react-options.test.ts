/**
 * Each option `react()` takes reaches the application that serves the pages;
 * the served folder, the server settings and the pages folder come from the
 * configuration files alone.
 */
import { mkdirSync, mkdtempSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it } from 'bun:test';
import { resetConfigLoader, resetDefaultLogger, setRootLogger } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { MemoryLogger } from '@putnami/runtime/testing';
import { application } from '@putnami/application';
import { getProjectRoot } from '@putnami/utils';
import { PREBUILT_APPLICATION_WARNING, react, type ReactPlugin } from '../../src/ssr/react-plugin';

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

/** An application built ahead, as a generated module's default export holds it. */
const prebuiltApplication = () => {
  const noop = () => undefined;
  return {
    getHttpPlugin: () => ({ routes: [] }),
    reactLayout: noop,
    reactPage: noop,
    reactScript: noop,
    setBasename: noop,
  };
};

const PAGES_FOLDER =
  'the generate step and the server read the pages folder from scanPath or scanRoots under putnami.react: in a ' +
  'configuration file';

/** The folders the plugin looks for the pages in. */
const pageFolders = (plugin: ReactPlugin) => (plugin as unknown as { pageFolders: string[] }).pageFolders;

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
  'react() takes no setting that only the configuration files hold',
  {
    feature: SPEC.feature,
    requirement: 'pages-folder-from-configuration-files',
    check: 'react-takes-no-configuration-file-setting',
  },
  () => {
    // @ts-expect-error The pages folder lives under putnami.react: in a configuration file.
    react({ scanPath: 'src/elsewhere' });
    // @ts-expect-error The served folder lives under putnami: in a configuration file.
    react({ publicFolder: 'static' });
    // @ts-expect-error The generate step reads vendorChunk.
    react({ vendorChunk: false });
    // A setting a caller passes anyway, past the types, never moves the pages folder.
    const plugin = react({ scanPath: 'src/elsewhere', scanRoots: [{ path: 'src/projects/web' }] } as never);

    expect(pageFolders(plugin)).toEqual([join(getProjectRoot(), 'src', 'app')]);
    expect(applicationConfig(plugin)).not.toHaveProperty('scanPath');
    expect(applicationConfig(plugin)).not.toHaveProperty('scanRoots');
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

specTest(
  'a preloaded module that holds only a built application warns that the react() options do not reach it',
  { ...SPEC, check: 'a-preloaded-module-without-the-factory-warns' },
  async () => {
    const plugin = react({ compression: false, preloadedModule: { default: prebuiltApplication() } });
    const app = application();
    const httpPlugin = { merge: () => undefined, mergeWithPrefix: () => undefined };
    (app as unknown as { ensurePlugin: () => Promise<unknown> }).ensurePlugin = async () => httpPlugin;

    await plugin.warmup(app);

    expect(warnings()).toEqual([PREBUILT_APPLICATION_WARNING]);
    expect(PREBUILT_APPLICATION_WARNING).toContain('createReactApplication');
  },
);

specTest(
  'a preloaded module with createReactApplication builds the application from the react() options, silently',
  { ...SPEC, check: 'a-preloaded-module-without-the-factory-warns' },
  async () => {
    const received: unknown[] = [];
    const createReactApplication = (config: unknown) => {
      received.push(config);
      return prebuiltApplication();
    };
    const plugin = react({
      compression: false,
      preloadedModule: { createReactApplication, default: prebuiltApplication() },
    });
    const app = application();
    const httpPlugin = { merge: () => undefined, mergeWithPrefix: () => undefined };
    (app as unknown as { ensurePlugin: () => Promise<unknown> }).ensurePlugin = async () => httpPlugin;

    await plugin.warmup(app);

    expect((received[0] as Record<string, unknown>)['compression']).toBe(false);
    expect(warnings()).toEqual([]);
  },
);

describe('react({ securityHeaders }) with header options', () => {
  const originalConfigData = process.env['CONFIG_DATA'];
  const headers = { contentSecurityPolicy: "default-src 'self'; script-src 'self'" };

  afterEach(() => {
    if (originalConfigData === undefined) delete process.env['CONFIG_DATA'];
    else process.env['CONFIG_DATA'] = originalConfigData;
    resetConfigLoader();
  });

  it('keeps the header options for the application', () => {
    configure('');
    expect(applicationConfig(react({ securityHeaders: headers }))['securityHeaders']).toBe(headers);
  });

  it('turns the headers off when a configuration file sets securityHeaders to false', () => {
    configure('putnami:\n  react:\n    securityHeaders: false\n');
    expect(applicationConfig(react({ securityHeaders: headers }))['securityHeaders']).toBe(false);
  });

  it('keeps the header options when a configuration file sets securityHeaders to true', () => {
    configure('putnami:\n  react:\n    securityHeaders: true\n');
    expect(applicationConfig(react({ securityHeaders: headers }))['securityHeaders']).toBe(headers);
  });
});
