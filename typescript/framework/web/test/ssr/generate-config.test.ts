import { describe, expect } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { resolveGenerationConfig } from '../../bin/generate-config';

describe('web generation configuration', () => {
  specTest(
    'warns about each retired React option it is given, wherever it is given',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'react-options-have-an-effect-or-warn',
      check: 'a-retired-generation-key-warns',
    },
    () => {
      const resolved = resolveGenerationConfig(
        { minify: true, react: { sourcemap: 'none' } },
        {
          buildEnable: false,
          react: { splitting: true, scriptsFolder: 'js', scanFolder: 'routes', autoScan: false, ssrTimeout: 5000 },
        },
      );

      const pagesFolder =
        'the generate step and the server read the pages folder from scanPath or scanRoots under putnami.react: ' +
        'in a configuration file. Remove the option.';

      expect(resolved.warnings).toEqual([
        'package.json#putnami.minify has no effect: the production client build is always minified. Remove the option.',
        'package.json#putnami.react.sourcemap has no effect: the production client build writes no source maps. Remove the option.',
        'putnami.json#options["@putnami/web:generate"].buildEnable has no effect: the generate step always builds the client. Remove the option.',
        'putnami.json#options["@putnami/web:generate"].react.splitting has no effect: the production client build always splits its chunks. Remove the option.',
        'putnami.json#options["@putnami/web:generate"].react.scriptsFolder has no effect: the client scripts are written under react/ in .gen/<publicFolder>/. Remove the option.',
        `putnami.json#options["@putnami/web:generate"].react.scanFolder has no effect: ${pagesFolder}`,
        `putnami.json#options["@putnami/web:generate"].react.autoScan has no effect: ${pagesFolder}`,
      ]);
      expect(resolved.react).toEqual({ ssrTimeout: 5000 });
      expect(resolveGenerationConfig(undefined, { react: { ssrTimeout: 5000 } }).warnings).toEqual([]);
    },
  );

  specTest(
    'rejects a React-only project option before generation starts',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'generation-configuration',
      check: 'misplaced-project-react-config-fails-before-generation',
    },
    () => {
      expect(() => resolveGenerationConfig(undefined, { ssrTimeout: 5000 })).toThrow(
        'options["@putnami/web:generate"].ssrTimeout is React-only; use options["@putnami/web:generate"].react.ssrTimeout',
      );
    },
  );

  specTest(
    'gives nested project React settings precedence over package settings',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'generation-configuration',
      check: 'nested-project-react-config-takes-precedence',
    },
    () => {
      const resolved = resolveGenerationConfig(
        {
          ssrTimeout: 1000,
          react: { ssrTimeout: 2000, csrf: false },
        },
        {
          react: { ssrTimeout: 5000 },
        },
      );

      expect(resolved.react).toEqual({
        ssrTimeout: 5000,
        csrf: false,
      });
      expect(resolved.warnings).toEqual([]);
    },
  );

  specTest(
    'keeps flat package React settings compatible',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'generation-configuration',
      check: 'flat-package-react-config-remains-compatible',
    },
    () => {
      const resolved = resolveGenerationConfig({ ssrTimeout: 4000, csrf: false }, undefined);

      expect(resolved.react).toEqual({ ssrTimeout: 4000, csrf: false });
    },
  );

  specTest(
    'warns about each putnami: setting a block gives, which only the configuration files set',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'served-folder-from-configuration-files',
      check: 'a-shared-generation-key-warns',
    },
    () => {
      const resolved = resolveGenerationConfig(
        { publicFolder: 'legacy-public', react: { port: 4000 } },
        { publicFolder: 'project-public', assetsDir: '/srv', react: { skipLoading: true, ssrTimeout: 5000 } },
      );

      const fix = (key: string) =>
        `set ${key} under putnami: in a configuration file (conf/.env.yaml), which the generate step, the client build and the server read.`;
      expect(resolved.warnings).toEqual([
        `package.json#putnami.publicFolder has no effect: ${fix('publicFolder')}`,
        `package.json#putnami.react.port has no effect: ${fix('port')}`,
        `putnami.json#options["@putnami/web:generate"].assetsDir has no effect: ${fix('assetsDir')}`,
        `putnami.json#options["@putnami/web:generate"].publicFolder has no effect: ${fix('publicFolder')}`,
        `putnami.json#options["@putnami/web:generate"].react.skipLoading has no effect: ${fix('skipLoading')}`,
      ]);
      expect(resolved.react).toEqual({ ssrTimeout: 5000 });
      expect(resolved).not.toHaveProperty('shared');
    },
  );

  specTest(
    'warns about each pages folder setting a block gives, which only the configuration files set',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'pages-folder-from-configuration-files',
      check: 'a-pages-folder-in-the-generation-configuration-warns',
    },
    () => {
      const scanRoots = [{ path: 'src/projects/web', routePrefix: '/projects' }];
      const resolved = resolveGenerationConfig(
        { scanPath: 'legacy-flat', react: { scanRoots } },
        { scanRoots, react: { scanPath: 'src/pages', ssrTimeout: 5000 } },
      );

      const fix = (key: string) =>
        `set ${key} under putnami.react: in a configuration file (conf/.env.yaml), which the generate step and the server read.`;
      expect(resolved.warnings).toEqual([
        `package.json#putnami.scanPath has no effect: ${fix('scanPath')}`,
        `package.json#putnami.react.scanRoots has no effect: ${fix('scanRoots')}`,
        `putnami.json#options["@putnami/web:generate"].scanRoots has no effect: ${fix('scanRoots')}`,
        `putnami.json#options["@putnami/web:generate"].react.scanPath has no effect: ${fix('scanPath')}`,
      ]);
      expect(resolved.react).toEqual({ ssrTimeout: 5000 });
    },
  );
});
