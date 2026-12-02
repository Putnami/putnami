/**
 * provision() without the Putnami CLI generates the migration bundle it
 * applies when the bundle is missing or stale, and nothing when it is fresh.
 */
import { afterEach, beforeEach, describe, expect, setDefaultTimeout } from 'bun:test';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { BUNDLE_FILE_NAME, BUNDLE_OUTPUT_DIR, emitMigrationBundle } from '@putnami/migration';
import { specTest } from '@putnami/spectest';
import { SQLSource } from '../src/migrations/sql-source';
import type { DatabaseTestBinding } from '../src/postgres/binding';
import { provision } from '../src/test-provider';

// Each generate run spawns a hook process: leave room for a loaded CI host.
setDefaultTimeout(120_000);

const CHECK = {
  feature: 'typescript/sql-migrations',
  requirement: 'provision-generates-the-bundle',
} as const;

/**
 * A binding whose server refuses connections at once, so provision() fails
 * right after the step under test: the generation that precedes the connection.
 */
const unreachable: DatabaseTestBinding = {
  protocolVersion: 1,
  applyMigrations: true,
  databases: {
    default: {
      engine: 'postgres',
      connection: { host: '127.0.0.1', port: 1, database: 'app', user: 'postgres', password: 'postgres' },
    },
  },
};

/**
 * A project whose one dependency ships a preBuild hook that copies a migration
 * bundle into `.gen` and counts its runs in `runs.txt`, as the build-generate
 * hook of `@putnami/application` writes the real one.
 */
async function makeProject(root: string): Promise<string> {
  const template = join(root, 'template');
  await emitMigrationBundle(
    [
      new SQLSource({
        namespace: 'tasks',
        datasource: { name: 'default', schema: 'public' },
        definitions: [{ name: '20260101000000_create_tasks', sql: 'CREATE TABLE tasks (id UUID PRIMARY KEY);' }],
      }),
    ],
    'app',
    template,
  );
  const project = join(root, 'app');
  const pkg = join(project, 'node_modules', '@fake', 'gen');
  mkdirSync(join(pkg, 'bin'), { recursive: true });
  mkdirSync(join(project, 'src'), { recursive: true });
  writeFileSync(join(project, 'src', 'main.ts'), 'export {};\n');
  writeFileSync(join(project, 'package.json'), JSON.stringify({ name: 'app', dependencies: { '@fake/gen': '1' } }));
  writeFileSync(
    join(pkg, 'putnami.extension.json'),
    JSON.stringify({ hooks: { preBuild: { command: 'bun', args: ['run', '{extensionRoot}/bin/generate.ts'] } } }),
  );
  writeFileSync(
    join(pkg, 'bin', 'generate.ts'),
    [
      "import { appendFileSync, cpSync, readFileSync } from 'node:fs';",
      "import { join } from 'node:path';",
      "const context = JSON.parse(readFileSync(process.argv[process.argv.indexOf('--putnami-context') + 1], 'utf8'));",
      `cpSync(${JSON.stringify(join(template, BUNDLE_OUTPUT_DIR))}, join(context.projectRoot, ${JSON.stringify(BUNDLE_OUTPUT_DIR)}), { recursive: true });`,
      "appendFileSync(join(context.projectRoot, 'runs.txt'), 'x');",
      'console.log(JSON.stringify({ v: 1, type: "summary", level: "info", message: "done", data: { httpRoutes: { v: 1, state: "complete" } } }));',
    ].join('\n'),
  );
  return project;
}

/** The variables that decide where provision() takes its binding from. */
const VARIABLES = ['PUTNAMI_PROJECT_ROOT', 'DATABASE_TEST_BINDINGS', 'DATABASE_URL'] as const;

function runs(project: string): number {
  return existsSync(join(project, 'runs.txt')) ? readFileSync(join(project, 'runs.txt'), 'utf8').length : 0;
}

describe('provision() generation', () => {
  let root: string;
  let project: string;
  const saved: Record<string, string | undefined> = {};

  beforeEach(async () => {
    // This suite runs under putnami test: stand outside the CLI task.
    for (const name of VARIABLES) {
      saved[name] = process.env[name];
      delete process.env[name];
    }
    root = mkdtempSync(join(tmpdir(), 'provision-generate-'));
    project = await makeProject(root);
  });

  afterEach(() => {
    for (const name of VARIABLES) {
      if (saved[name] === undefined) delete process.env[name];
      else process.env[name] = saved[name];
    }
    rmSync(root, { recursive: true, force: true });
  });

  specTest(
    'generates a missing bundle, then nothing while the project is unchanged',
    { ...CHECK, check: 'provision-generates-a-missing-or-stale-bundle-once' },
    async () => {
      const options = { binding: unreachable, projectRoot: project };
      await expect(provision(options)).rejects.toThrow();
      expect(existsSync(join(project, BUNDLE_OUTPUT_DIR, BUNDLE_FILE_NAME))).toBe(true);
      expect(runs(project)).toBe(1);

      await expect(provision(options)).rejects.toThrow();
      expect(runs(project)).toBe(1);

      writeFileSync(join(project, 'src', 'tasks.ts'), 'export const tasks = 1;\n');
      await expect(provision(options)).rejects.toThrow();
      expect(runs(project)).toBe(2);
    },
  );

  specTest(
    'generates nothing when the caller passes sources, the binding applies none, or putnami test generated',
    { ...CHECK, check: 'provision-generates-only-the-bundle-it-applies' },
    async () => {
      await expect(provision({ binding: unreachable, projectRoot: project, sources: [] })).rejects.toThrow();
      await expect(
        provision({ binding: { ...unreachable, applyMigrations: false }, projectRoot: project }),
      ).rejects.toThrow();
      process.env['PUTNAMI_PROJECT_ROOT'] = project;
      try {
        await expect(provision({ binding: unreachable, projectRoot: project })).rejects.toThrow();
      } finally {
        delete process.env['PUTNAMI_PROJECT_ROOT'];
      }
      expect(runs(project)).toBe(0);
    },
  );

  specTest(
    'generates before it reads the datasources the project declares, from DATABASE_URL',
    { ...CHECK, check: 'provision-generates-a-missing-or-stale-bundle-once' },
    async () => {
      process.env['DATABASE_URL'] = 'postgres://postgres:postgres@127.0.0.1:1/postgres?sslmode=disable';
      await expect(provision({ projectRoot: project })).rejects.toThrow();
      expect(runs(project)).toBe(1);
      await expect(provision({ projectRoot: project })).rejects.toThrow();
      expect(runs(project)).toBe(1);
    },
  );
});
