import { afterEach, beforeEach, describe, expect, it } from 'bun:test';
import { getEnv } from '../../src/config/config';
import type { ConfigSource } from '../../src/config/config-source';
import {
  getDefaultSources,
  getLocalSources,
  unresolvedEnvReference,
  loadGlobalConfig,
  registerEmbeddedConfig,
} from '../../src/config/config-source';
import { specTest } from '../../src/spectest';

describe('ConfigSource', () => {
  const envNames = [
    'CONFIG_DATA',
    'CONFIG_SERVER_URL',
    'CONFIG_SERVER_TOKEN',
    'PUTNAMI_CLOUD_TOKEN',
    'PUTNAMI_TOKEN',
    'K_SERVICE',
    'APP_ENV',
  ] as const;
  let envSnapshot: Record<(typeof envNames)[number], string | undefined>;

  beforeEach(() => {
    envSnapshot = Object.fromEntries(envNames.map((name) => [name, process.env[name]])) as typeof envSnapshot;
    for (const name of envNames) {
      delete process.env[name];
    }
  });

  afterEach(() => {
    for (const name of envNames) {
      const value = envSnapshot[name];
      if (value === undefined) delete process.env[name];
      else process.env[name] = value;
    }
  });

  describe('getEnv', () => {
    let nodeEnv: string | undefined;

    beforeEach(() => {
      nodeEnv = process.env.NODE_ENV;
      delete process.env.NODE_ENV;
    });

    afterEach(() => {
      if (nodeEnv === undefined) delete process.env.NODE_ENV;
      else process.env.NODE_ENV = nodeEnv;
    });

    specTest(
      'APP_ENV names the config environment of a production build',
      {
        feature: 'typescript/typed-configuration',
        requirement: 'config-environment',
        check: 'app-env-names-the-config-environment-of-a-production-build',
      },
      () => {
        process.env.NODE_ENV = 'production';
        expect(getEnv()).toBe('production');
        process.env.APP_ENV = 'local';
        expect(getEnv()).toBe('local');
        process.env.K_SERVICE = 'service';
        expect(getEnv()).toBe('local');
        // A deployment that names its environment prod keeps the production files.
        process.env.APP_ENV = 'prod';
        expect(getEnv()).toBe('production');
      },
    );

    specTest(
      'NODE_ENV=test keeps the test environment',
      {
        feature: 'typescript/typed-configuration',
        requirement: 'config-environment',
        check: 'node-env-test-keeps-the-test-environment',
      },
      () => {
        process.env.NODE_ENV = 'test';
        process.env.APP_ENV = 'local';
        expect(getEnv()).toBe('test');
      },
    );

    it('falls back to local without NODE_ENV, APP_ENV or K_SERVICE', () => {
      expect(getEnv()).toBe('local');
    });
  });

  describe('getDefaultSources', () => {
    it('returns the 7 file-and-env built-in sources by default', () => {
      const sources = getDefaultSources();
      expect(sources).toHaveLength(7);
    });

    specTest(
      'includes base, env, gen, secrets, CONFIG_DATA and the embedded conf sources',
      {
        feature: 'typescript/typed-configuration',
        requirement: 'source-precedence',
        check: 'the-built-in-sources-are-registered',
      },
      () => {
        const sources = getDefaultSources();
        const names = sources.map((s) => s.name).sort();
        expect(names).toEqual([
          '.gen/conf',
          'CONFIG_DATA',
          'conf',
          'conf/.secrets',
          'conf/base',
          'embedded conf/.env.yaml',
          'embedded conf/.env.{env}.yaml',
        ]);
      },
    );

    it('fails loudly when CONFIG_SERVER_URL is set and no registered source serves it', () => {
      process.env.CONFIG_SERVER_URL = 'http://127.0.0.1:1/unreachable';
      process.env['CONFIG_SERVER_TOKEN'] = 'must-not-be-read-by-core';
      process.env.CONFIG_DATA = JSON.stringify({ server: { port: 8080 } });

      expect(() => getDefaultSources()).toThrow(/CONFIG_SERVER_URL is set but no registered config source serves it/);

      // The one line names the gap an operator has to close: depend on the
      // extension package and activate it with a static import, because a
      // bun-compiled binary cannot resolve the optional dynamic require.
      let message = '';
      try {
        getDefaultSources();
      } catch (error) {
        message = (error as Error).message;
      }
      expect(message.split('\n')).toHaveLength(1);
      expect(message).toContain('@putnami/cloud/runtime');
      expect(message).toContain('static import');
      expect(message).toContain('bun-compiled binary');
    });

    it('stays silent in dev/test when CONFIG_SERVER_URL is unset', () => {
      process.env.CONFIG_DATA = JSON.stringify({ server: { port: 8080 } });

      const sources = getDefaultSources();

      expect(sources.map((source) => source.name).sort()).toEqual([
        '.gen/conf',
        'CONFIG_DATA',
        'conf',
        'conf/.secrets',
        'conf/base',
        'embedded conf/.env.yaml',
        'embedded conf/.env.{env}.yaml',
      ]);
      expect(loadGlobalConfig(sources)).toEqual({ server: { port: 8080 } });
    });

    specTest(
      'CONFIG_DATA sits below field-level Env (60) and above file sources',
      {
        feature: 'typescript/typed-configuration',
        requirement: 'source-precedence',
        check: 'config-data-outranks-file-sources',
      },
      () => {
        const sources = getDefaultSources();
        const env = sources.find((s) => s.name === 'CONFIG_DATA');
        const secrets = sources.find((s) => s.name === 'conf/.secrets');
        const gen = sources.find((s) => s.name === '.gen/conf');
        const conf = sources.find((s) => s.name === 'conf');
        const base = sources.find((s) => s.name === 'conf/base');

        expect(env?.priority).toBe(60);
        expect(secrets?.priority).toBe(35);
        expect(gen?.priority).toBe(30);
        expect(conf?.priority).toBe(20);
        expect(base?.priority).toBe(10);
      },
    );
  });

  describe('embedded conf files', () => {
    let nodeEnv: string | undefined;

    beforeEach(() => {
      nodeEnv = process.env.NODE_ENV;
      delete process.env.NODE_ENV;
    });

    afterEach(() => {
      registerEmbeddedConfig({});
      if (nodeEnv === undefined) delete process.env.NODE_ENV;
      else process.env.NODE_ENV = nodeEnv;
    });

    const embeddedSources = () => getLocalSources().filter((source) => source.name.startsWith('embedded '));

    specTest(
      'an embedded conf file ranks just below its on-disk copy',
      {
        feature: 'typescript/typed-configuration',
        requirement: 'source-precedence',
        check: 'an-embedded-conf-file-ranks-below-its-disk-copy',
      },
      () => {
        const priority = (name: string) => getLocalSources().find((source) => source.name === name)?.priority ?? -1;
        expect(priority('embedded conf/.env.yaml')).toBeLessThan(priority('conf/base'));
        expect(priority('conf/base')).toBeLessThan(priority('embedded conf/.env.{env}.yaml'));
        expect(priority('embedded conf/.env.{env}.yaml')).toBeLessThan(priority('conf'));

        registerEmbeddedConfig({
          base: 'putnami:\n  port: 8080\nname: base\n',
          envs: { local: 'name: local\n', production: 'putnami:\n  port: 9090\n' },
        });
        expect(loadGlobalConfig(embeddedSources())).toEqual({ putnami: { port: 8080 }, name: 'local' });
        process.env.APP_ENV = 'production';
        expect(loadGlobalConfig(embeddedSources())).toEqual({ putnami: { port: 9090 }, name: 'base' });
        process.env.APP_ENV = 'staging';
        expect(loadGlobalConfig(embeddedSources())).toEqual({ putnami: { port: 8080 }, name: 'base' });
      },
    );

    it('contributes nothing without embedded files, or for a file that does not parse', () => {
      expect(loadGlobalConfig(embeddedSources())).toBeUndefined();
      registerEmbeddedConfig({ base: 'a: [unclosed\n', envs: { local: 'b: 1\n' } });
      expect(loadGlobalConfig(embeddedSources())).toEqual({ b: 1 });
    });
  });

  describe('loadGlobalConfig', () => {
    it('returns undefined when no sources have data', () => {
      const sources: ConfigSource[] = [{ name: 'empty', priority: 10, load: () => undefined }];
      expect(loadGlobalConfig(sources)).toBeUndefined();
    });

    it('returns data from a single source', () => {
      const sources: ConfigSource[] = [
        { name: 'test', priority: 10, load: () => ({ database: { host: 'localhost' } }) },
      ];
      const result = loadGlobalConfig(sources);
      expect(result).toEqual({ database: { host: 'localhost' } });
    });

    specTest(
      'merges multiple sources by priority (higher wins)',
      {
        feature: 'typescript/typed-configuration',
        requirement: 'source-precedence',
        check: 'a-higher-priority-source-wins-the-merge',
      },
      () => {
        const sources: ConfigSource[] = [
          { name: 'low', priority: 10, load: () => ({ database: { host: 'low', port: 5432 } }) },
          { name: 'high', priority: 50, load: () => ({ database: { host: 'high' } }) },
        ];
        const result = loadGlobalConfig(sources);
        expect(result).toEqual({ database: { host: 'high', port: 5432 } });
      },
    );

    it('skips sources that return undefined', () => {
      const sources: ConfigSource[] = [
        { name: 'empty', priority: 100, load: () => undefined },
        { name: 'data', priority: 10, load: () => ({ app: { name: 'test' } }) },
      ];
      const result = loadGlobalConfig(sources);
      expect(result).toEqual({ app: { name: 'test' } });
    });

    it('deep-merges nested config', () => {
      const sources: ConfigSource[] = [
        { name: 'base', priority: 10, load: () => ({ a: { b: { c: 1, d: 2 } } }) },
        { name: 'override', priority: 20, load: () => ({ a: { b: { c: 99 } } }) },
      ];
      const result = loadGlobalConfig(sources);
      expect(result).toEqual({ a: { b: { c: 99, d: 2 } } });
    });

    specTest(
      'handles three sources with correct priority ordering',
      {
        feature: 'typescript/typed-configuration',
        requirement: 'source-precedence',
        check: 'three-sources-merge-in-priority-order',
      },
      () => {
        const sources: ConfigSource[] = [
          { name: 'mid', priority: 50, load: () => ({ server: { port: 50, host: 'mid' } }) },
          { name: 'low', priority: 10, load: () => ({ server: { port: 10, host: 'low', debug: true } }) },
          { name: 'high', priority: 90, load: () => ({ server: { port: 90 } }) },
        ];
        const result = loadGlobalConfig(sources);
        expect(result).toEqual({ server: { port: 90, host: 'mid', debug: true } });
      },
    );
  });

  describe('EnvDataSource (via CONFIG_DATA)', () => {
    it('loads from CONFIG_DATA env var', () => {
      process.env.CONFIG_DATA = JSON.stringify({ test: { value: 'from-env' } });
      const sources = getDefaultSources();
      const envSource = sources.find((s) => s.name === 'CONFIG_DATA')!;
      const data = envSource.load();
      expect(data).toEqual({ test: { value: 'from-env' } });
    });

    it('returns undefined when CONFIG_DATA is not set', () => {
      delete process.env.CONFIG_DATA;
      const sources = getDefaultSources();
      const envSource = sources.find((s) => s.name === 'CONFIG_DATA')!;
      expect(envSource.load()).toBeUndefined();
    });

    it('parses YAML from CONFIG_DATA', () => {
      process.env.CONFIG_DATA = 'database:\n  host: prod.db\n  port: 5432';
      const sources = getDefaultSources();
      const envSource = sources.find((s) => s.name === 'CONFIG_DATA')!;
      const data = envSource.load();
      expect(data).toEqual({ database: { host: 'prod.db', port: 5432 } });
    });
  });

  describe('env var interpolation', () => {
    const source = (data: Record<string, unknown>): ConfigSource[] => [
      { name: 'test', priority: 10, load: () => data },
    ];

    const interpolation = (check: string) => ({
      feature: 'typescript/typed-configuration',
      requirement: 'env-interpolation',
      check,
    });

    specTest(
      'replaces ${VAR} with process.env value',
      interpolation('a-reference-reads-its-environment-variable'),
      () => {
        process.env['TEST_HOST'] = 'db.example.com';
        const result = loadGlobalConfig(source({ database: { host: '${TEST_HOST}' } }));
        expect(result).toEqual({ database: { host: 'db.example.com' } });
        Reflect.deleteProperty(process.env, 'TEST_HOST');
      },
    );

    specTest('supports ${VAR:-default} fallback', interpolation('a-reference-reads-its-environment-variable'), () => {
      Reflect.deleteProperty(process.env, 'TEST_MISSING');
      const result = loadGlobalConfig(source({ db: { host: '${TEST_MISSING:-localhost}' } }));
      expect(result).toEqual({ db: { host: 'localhost' } });
    });

    specTest(
      'leaves unresolved ${VAR} as-is when no default',
      interpolation('an-unset-reference-stays-as-written'),
      () => {
        Reflect.deleteProperty(process.env, 'TEST_NOPE');
        const result = loadGlobalConfig(source({ db: { host: '${TEST_NOPE}' } }));
        expect(result).toEqual({ db: { host: '${TEST_NOPE}' } });
      },
    );

    it('interpolates embedded references in a string', () => {
      process.env['TEST_SCHEME'] = 'https';
      process.env['TEST_DOMAIN'] = 'api.example.com';
      const result = loadGlobalConfig(source({ url: '${TEST_SCHEME}://${TEST_DOMAIN}/v1' }));
      expect(result).toEqual({ url: 'https://api.example.com/v1' });
      Reflect.deleteProperty(process.env, 'TEST_SCHEME');
      Reflect.deleteProperty(process.env, 'TEST_DOMAIN');
    });

    specTest(
      'interpolates the embedded conf/.env.yaml of a compiled entrypoint',
      interpolation('a-reference-reads-its-environment-variable'),
      () => {
        process.env['TEST_AUTH_SECRET'] = 'from-the-environment';
        registerEmbeddedConfig({ base: 'session:\n  cookieSecret: ${TEST_AUTH_SECRET}\n' });
        try {
          const embedded = getLocalSources().filter((each) => each.name.startsWith('embedded '));
          expect(loadGlobalConfig(embedded)).toEqual({ session: { cookieSecret: 'from-the-environment' } });
        } finally {
          registerEmbeddedConfig({});
          Reflect.deleteProperty(process.env, 'TEST_AUTH_SECRET');
        }
      },
    );

    specTest(
      'names the unset variable a value still references',
      interpolation('an-unset-reference-stays-as-written'),
      () => {
        Reflect.deleteProperty(process.env, 'TEST_UNSET_SECRET');
        expect(unresolvedEnvReference('${TEST_UNSET_SECRET}')).toBe('TEST_UNSET_SECRET');
        expect(unresolvedEnvReference('prefix-${TEST_UNSET_SECRET}-suffix')).toBe('TEST_UNSET_SECRET');
        expect(unresolvedEnvReference('a-plain-secret')).toBeUndefined();

        // The config read is cached: a variable set after it does not resolve
        // the value it left as written, which is still refused.
        const loaded = loadGlobalConfig(source({ session: { cookieSecret: '${TEST_UNSET_SECRET}' } }));
        process.env['TEST_UNSET_SECRET'] = 'set-too-late';
        try {
          const secret = (loaded as { session: { cookieSecret: string } }).session.cookieSecret;
          expect(unresolvedEnvReference(secret)).toBe('TEST_UNSET_SECRET');
        } finally {
          Reflect.deleteProperty(process.env, 'TEST_UNSET_SECRET');
        }
      },
    );

    it('does not touch non-string values', () => {
      const result = loadGlobalConfig(source({ port: 5432, debug: true }));
      expect(result).toEqual({ port: 5432, debug: true });
    });

    it('interpolates inside arrays', () => {
      process.env['TEST_TAG'] = 'prod';
      const result = loadGlobalConfig(source({ tags: ['${TEST_TAG}', 'static'] }));
      expect(result).toEqual({ tags: ['prod', 'static'] });
      Reflect.deleteProperty(process.env, 'TEST_TAG');
    });
  });

  describe('Custom ConfigSource', () => {
    it('can be used in loadGlobalConfig', () => {
      const customSource: ConfigSource = {
        name: 'custom',
        priority: 100,
        load: () => ({ custom: { key: 'value' } }),
      };

      const result = loadGlobalConfig([customSource]);
      expect(result).toEqual({ custom: { key: 'value' } });
    });

    specTest(
      'custom source overrides default sources when higher priority',
      {
        feature: 'typescript/typed-configuration',
        requirement: 'source-precedence',
        check: 'a-registered-extension-source-can-outrank-the-defaults',
      },
      () => {
        process.env.CONFIG_DATA = JSON.stringify({ shared: { value: 'from-env' } });

        const customSource: ConfigSource = {
          name: 'custom',
          priority: 100, // Higher than CONFIG_DATA (60)
          load: () => ({ shared: { value: 'from-custom' } }),
        };

        const sources = [...getDefaultSources(), customSource];
        const result = loadGlobalConfig(sources);
        expect(result?.['shared']).toEqual({ value: 'from-custom' });
      },
    );
  });
});
