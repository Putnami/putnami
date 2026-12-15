/**
 * A library that owns tables and migrations exports the module an application
 * uses. It has no Application, so before this hook read the modules a library
 * exports, its build committed no infra/requirements.json and `putnami test`
 * provisioned no database for its own tests (dbtestenv's no-databases
 * outcome). The generate hook now emits, from the migration sources of those
 * modules, the migration fragment and bundle an Application emits.
 */
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { afterEach, beforeEach, describe, expect, it } from 'bun:test';
import { specTest } from '@putnami/spectest';

const HOOK_SCRIPT = resolve(import.meta.dir, '../../application/bin/generate.ts');
// The fixtures import the framework sources by path, as the application's hook
// tests do: the hook duck-types what it loads, so no package resolution is needed.
const APPLICATION_INDEX = resolve(import.meta.dir, '../../application/src/index.ts');
const DATABASE_INDEX = resolve(import.meta.dir, '../src/index.ts');
const SPEC = { feature: 'typescript/sql-migrations', requirement: 'library-test-database' } as const;

/** A module whose one plugin contributes the `iam` migrations. */
const IAM_MODULE = [
  `import { module } from ${JSON.stringify(APPLICATION_INDEX)};`,
  `import { sqlSourceInline } from ${JSON.stringify(DATABASE_INDEX)};`,
  'const iam = {',
  "  name: 'iam',",
  '  migrationSources() {',
  '    return [',
  '      sqlSourceInline({',
  "        namespace: 'iam',",
  "        datasource: { name: 'iam', schema: 'identity' },",
  "        definitions: [{ name: '20260520120000_create_users', sql: 'CREATE TABLE users (id UUID PRIMARY KEY);' }],",
  '      }),',
  '    ];',
  '  },',
  '};',
  "export const iamModule = module('iam').use(iam);",
].join('\n');

/** A second exported module, on its own datasource, that the hook does read. */
const OTHER_MODULE =
  "export const auditModule = module('audit').use({ name: 'audit', migrationSources() { return [sqlSourceInline({ " +
  "namespace: 'audit', datasource: { name: 'audit', schema: 'audit' }, " +
  "definitions: [{ name: '20260520120000_create_events', sql: 'CREATE TABLE events (id UUID PRIMARY KEY);' }] })]; } });";

/** The migration fragment of {@link OTHER_MODULE} alone. */
const OTHER_ONLY = {
  $schema: 'https://putnami.dev/schemas/putnami-infra.json',
  protocolVersion: 2,
  databases: [{ name: 'audit', engine: 'postgres', schemas: ['audit'] }],
};

describe('generate hook on a library', () => {
  let projectDir: string;

  beforeEach(() => {
    projectDir = mkdtempSync(join(tmpdir(), 'putnami-generate-library-'));
    writeFileSync(join(projectDir, 'package.json'), JSON.stringify({ name: '@fixture/iam', main: 'src/index.ts' }));
    mkdirSync(join(projectDir, 'src'), { recursive: true });
  });

  afterEach(() => {
    rmSync(projectDir, { recursive: true, force: true });
  });

  function writeIndex(source: string): void {
    writeFileSync(join(projectDir, 'src', 'index.ts'), source);
  }

  function runHook(): { exitCode: number; stdout: string; stderr: string } {
    const contextPath = join(projectDir, 'hook-context.json');
    writeFileSync(
      contextPath,
      JSON.stringify({
        workspaceRoot: projectDir,
        projectRoot: projectDir,
        extensionRoot: resolve(import.meta.dir, '../../application'),
        outputRoot: join(projectDir, '.gen'),
        cacheRoot: join(projectDir, '.putnami-cache'),
        debug: false,
        hook: 'preBuild',
        extension: '@putnami/application',
        projectName: 'typescript/iam',
        mode: 'test',
      }),
    );
    const env = { ...process.env };
    env['PUTNAMI_PROJECT_ROOT'] = undefined;
    env['PUTNAMI_WORKSPACE_ROOT'] = undefined;
    const result = Bun.spawnSync({
      cmd: [process.execPath, HOOK_SCRIPT, '--putnami-context', contextPath],
      cwd: projectDir,
      env,
      stdout: 'pipe',
      stderr: 'pipe',
    });
    return { exitCode: result.exitCode, stdout: result.stdout.toString(), stderr: result.stderr.toString() };
  }

  /**
   * The migration fragment, which `putnami build` and `putnami test` merge into
   * the committed infra/requirements.json the test environment reads, or undefined.
   */
  function migrationFragment(): unknown {
    const path = join(projectDir, '.gen', 'infra', 'migration.json');
    return existsSync(path) ? JSON.parse(readFileSync(path, 'utf8')) : undefined;
  }

  specTest(
    'declares the database the migrations of an exported module target',
    { ...SPEC, check: 'a-library-module-declares-the-datasources-of-its-migrations' },
    () => {
      writeIndex(IAM_MODULE);
      const run = runHook();
      expect(run.stderr).toBe('');
      expect(run.exitCode).toBe(0);
      expect(migrationFragment()).toEqual({
        $schema: 'https://putnami.dev/schemas/putnami-infra.json',
        protocolVersion: 2,
        databases: [{ name: 'iam', engine: 'postgres', schemas: ['identity'] }],
      });
    },
  );

  specTest(
    'writes the migration bundle the test provider applies',
    { ...SPEC, check: 'a-library-module-writes-its-migration-bundle' },
    () => {
      writeIndex(IAM_MODULE);
      expect(runHook().exitCode).toBe(0);
      const bundleDir = join(projectDir, '.gen', 'migration-bundle');
      const manifest = JSON.parse(readFileSync(join(bundleDir, 'bundle.json'), 'utf8')) as {
        appName: string;
        operations: Array<{ target: string; schema?: string; name: string }>;
      };
      expect(manifest.appName).toBe('typescript/iam');
      expect(manifest.operations.map(({ target, schema, name }) => ({ target, schema, name }))).toEqual([
        { target: 'iam', schema: 'identity', name: 'iam/20260520120000_create_users' },
      ]);
    },
  );

  specTest(
    'contributes a plugin once when two exported modules reach it',
    { ...SPEC, check: 'a-plugin-two-exported-modules-reach-contributes-once' },
    () => {
      writeIndex(`${IAM_MODULE}\nexport const platformModule = module('platform').use(iamModule);`);
      expect(runHook().exitCode).toBe(0);
      const manifest = JSON.parse(readFileSync(join(projectDir, '.gen', 'migration-bundle', 'bundle.json'), 'utf8'));
      expect(manifest.operations).toHaveLength(1);
    },
  );

  specTest(
    'declares nothing for a library that exports no module, and removes what an earlier run declared',
    { ...SPEC, check: 'a-library-without-a-module-declares-no-database' },
    () => {
      writeIndex(IAM_MODULE);
      expect(runHook().exitCode).toBe(0);
      expect(migrationFragment()).toBeDefined();

      writeIndex(`${IAM_MODULE.replace('export const iamModule =', 'const iamModule =')}\nexport const answer = 42;\n`);
      expect(runHook().exitCode).toBe(0);
      expect(migrationFragment()).toBeUndefined();
      expect(existsSync(join(projectDir, '.gen', 'migration-bundle'))).toBe(false);
    },
  );

  it('calls no exported factory, even one that would return a module with migrations', () => {
    writeIndex(
      `${IAM_MODULE.replace('export const iamModule =', 'const iamModule =')}\n` +
        "export const iamThrows = () => { throw new Error('a factory was called'); };\n" +
        'export const iamFactory = () => iamModule;\n' +
        `${OTHER_MODULE}\n`,
    );
    const run = runHook();
    expect(run.exitCode).toBe(0);
    expect(run.stdout).not.toContain('a factory was called');
    expect(migrationFragment()).toEqual(OTHER_ONLY);
  });

  it('takes an Application exported under another name for no library module', () => {
    writeIndex(
      `${IAM_MODULE.replace('export const iamModule =', 'const iamModule =')}\n` +
        `import { application } from ${JSON.stringify(APPLICATION_INDEX)};\n` +
        'export const server = application().use(iamModule);\n',
    );
    expect(runHook().exitCode).toBe(0);
    expect(migrationFragment()).toBeUndefined();
  });

  it('skips a plugin whose migration sources exist only once it generated, as no generate() runs', () => {
    writeIndex(
      `${IAM_MODULE.replace("export const iamModule = module('iam').use(iam);", '')}\n` +
        'let generated = false;\n' +
        "const late = { name: 'late', generate() { generated = true; return {}; }, " +
        'migrationSources() { return generated ? iam.migrationSources() : []; } };\n' +
        "export const lateModule = module('late').use(late);\n" +
        `${OTHER_MODULE}\n`,
    );
    expect(runHook().exitCode).toBe(0);
    expect(migrationFragment()).toEqual(OTHER_ONLY);
  });

  it('builds the library with a warning, and emits neither artifact, when its exported variants conflict', () => {
    const variant = (name: string, schema: string): string =>
      `export const ${name} = module('${name}').use({ name: '${name}', migrationSources() { return [sqlSourceInline({ ` +
      `namespace: '${name}', datasource: { name: 'iam', schema: '${schema}' }, ` +
      "definitions: [{ name: '20260520120000_create_users', sql: 'CREATE TABLE users (id UUID PRIMARY KEY);' }] })]; } });";
    writeIndex(IAM_MODULE);
    expect(runHook().exitCode).toBe(0);
    expect(migrationFragment()).toBeDefined();

    writeIndex(
      `${IAM_MODULE.replace('export const iamModule =', 'const iamModule =')}\n` +
        `${variant('iamCurrent', 'identity')}\n${variant('iamLegacy', 'public')}\n`,
    );
    const run = runHook();
    expect(run.exitCode).toBe(0);
    expect(run.stdout).toContain('were not emitted');
    expect(run.stdout).toContain('iamCurrent');
    expect(migrationFragment()).toBeUndefined();
    expect(existsSync(join(projectDir, '.gen', 'migration-bundle'))).toBe(false);
  });

  it('builds the library with a warning, and emits neither artifact, when a module cannot list its sources', () => {
    writeIndex(
      `${IAM_MODULE}\n` +
        "export const brokenModule = module('broken').use({ name: 'broken', " +
        "migrationSources() { throw new Error('no sources today'); } });\n",
    );
    const run = runHook();
    expect(run.exitCode).toBe(0);
    expect(run.stdout).toContain('were not emitted');
    expect(run.stdout).toContain('no sources today');
    expect(migrationFragment()).toBeUndefined();
    expect(existsSync(join(projectDir, '.gen', 'migration-bundle'))).toBe(false);
  });
});
