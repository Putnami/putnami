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
        { buildEnable: false, react: { splitting: true, scriptsFolder: 'js', scanPath: 'src/app' } },
      );

      expect(resolved.warnings).toEqual([
        'package.json#putnami.minify has no effect: the production client build is always minified. Remove the option.',
        'package.json#putnami.react.sourcemap has no effect: the production client build writes no source maps. Remove the option.',
        'putnami.json#options["@putnami/web:generate"].buildEnable has no effect: the generate step always builds the client. Remove the option.',
        'putnami.json#options["@putnami/web:generate"].react.splitting has no effect: the production client build always splits its chunks. Remove the option.',
        'putnami.json#options["@putnami/web:generate"].react.scriptsFolder has no effect: the client scripts are written under react/ in .gen/<publicFolder>/. Remove the option.',
      ]);
      expect(resolved.react).toEqual({ scanPath: 'src/app' });
      expect(resolveGenerationConfig(undefined, { react: { scanPath: 'src/app' } }).warnings).toEqual([]);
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
      expect(() => resolveGenerationConfig(undefined, { scanRoots: [{ path: 'src/app' }] })).toThrow(
        'options["@putnami/web:generate"].scanRoots is React-only; use options["@putnami/web:generate"].react.scanRoots',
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
          publicFolder: 'legacy-public',
          scanPath: 'legacy-flat',
          react: { scanPath: 'legacy-nested', autoScan: false },
        },
        {
          publicFolder: 'project-public',
          react: { scanPath: 'project-nested', ssrTimeout: 5000 },
        },
      );

      expect(resolved.shared).toEqual({ publicFolder: 'project-public' });
      expect(resolved.react).toEqual({
        scanPath: 'project-nested',
        autoScan: false,
        ssrTimeout: 5000,
      });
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
      const scanRoots = [{ path: 'src/projects/web', routePrefix: '/projects' }];
      const resolved = resolveGenerationConfig({ publicFolder: 'assets', scanRoots }, undefined);

      expect(resolved.shared).toEqual({ publicFolder: 'assets' });
      expect(resolved.react).toEqual({ scanRoots });
    },
  );
});
