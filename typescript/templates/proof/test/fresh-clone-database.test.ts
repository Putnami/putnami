/**
 * A typescript-web project with @putnami/database and a table type-checks and
 * passes its tests as a fresh clone does: with the dependencies installed, no
 * `.putnami` directory, no `.gen` and no Putnami CLI. The root tsconfig.json
 * extends nothing under `.putnami`, and provision() generates the migration
 * bundle it applies.
 */
import { afterAll, beforeAll, describe, expect, setDefaultTimeout, test } from 'bun:test';
import { existsSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import {
  discoverTemplates,
  disposeProject,
  findWorkspaceRoot,
  linkDependency,
  prepareProject,
  type RenderedProject,
  TYPESCRIPT_EXTENSION,
} from './harness';

// The runs compile the framework from source and bundle the client on a loaded host.
setDefaultTimeout(300_000);

const proofDir = dirname(import.meta.dir);
const root = findWorkspaceRoot(proofDir);
const template = discoverTemplates(dirname(proofDir), TYPESCRIPT_EXTENSION).find(
  (candidate) => candidate.name === 'typescript-web',
);

const MAIN = `import { application, http, logger, type Plugin } from '@putnami/application';
import { sql, sqlSourceInline } from '@putnami/database';
import type { MigrationContributor } from '@putnami/migration';
import { react } from '@putnami/web';

const migrations: Plugin & MigrationContributor = {
  migrationSources: () => [
    sqlSourceInline({
      namespace: 'app',
      datasource: { name: 'default', schema: 'public' },
      definitions: [
        {
          name: '20260101000000_create_tasks',
          sql: 'CREATE TABLE tasks (id SERIAL PRIMARY KEY, title TEXT NOT NULL);',
          down: 'DROP TABLE tasks;',
        },
      ],
    }),
  ],
};

export const app = () => application().use(logger()).use(http()).use(sql()).use(migrations).use(react());
`;

const TASKS_TEST = `import { afterAll, beforeAll, expect, it } from 'bun:test';
import { database, provision } from '@putnami/database';

let db: Awaited<ReturnType<typeof provision>>;

beforeAll(async () => {
  db = await provision();
}, 120_000);

afterAll(async () => {
  await db?.cleanup();
});

it('reads the table the migration creates', async () => {
  const sql = await database();
  await sql\`INSERT INTO tasks (title) VALUES ('write the proof')\`;
  const rows = await sql<{ title: string }[]>\`SELECT title FROM tasks\`;
  expect(rows.map((row) => row.title)).toEqual(['write the proof']);
});
`;

/** The server a live run migrates: DATABASE_URL, else the first server of an injected test binding. */
function liveDatabaseUrl(): string | undefined {
  if (process.env['DATABASE_URL']?.trim()) return process.env['DATABASE_URL'];
  const raw = process.env['DATABASE_TEST_BINDINGS']?.trim();
  if (!raw) return undefined;
  const binding = JSON.parse(raw) as {
    databases?: Record<
      string,
      { connection?: { host?: string; port?: number; user?: string; password?: string; database?: string } }
    >;
  };
  const c = Object.values(binding.databases ?? {})[0]?.connection;
  if (!c) return undefined;
  const auth = `${encodeURIComponent(c.user ?? 'postgres')}:${encodeURIComponent(c.password ?? '')}`;
  return `postgres://${auth}@${c.host ?? 'localhost'}:${c.port ?? 5432}/${c.database ?? 'postgres'}?sslmode=disable`;
}

/** The environment of a shell with no Putnami CLI, the project as working directory. */
function bareEnv(project: string, databaseUrl: string): Record<string, string> {
  const env: Record<string, string> = {};
  for (const [key, value] of Object.entries(process.env)) {
    if (value !== undefined && !key.startsWith('PUTNAMI_') && !key.startsWith('DATABASE_')) env[key] = value;
  }
  env['PWD'] = project;
  env['DATABASE_URL'] = databaseUrl;
  return env;
}

async function run(project: string, args: string[], env: Record<string, string>) {
  const proc = Bun.spawn([process.execPath, ...args], {
    cwd: project,
    env,
    stdin: 'ignore',
    stdout: 'pipe',
    stderr: 'pipe',
  });
  const [stdout, stderr, exitCode] = await Promise.all([
    new Response(proc.stdout).text(),
    new Response(proc.stderr).text(),
    proc.exited,
  ]);
  return { exitCode, output: `${stdout}${stderr}` };
}

describe('a typescript-web project with a table, as a fresh clone', () => {
  let rendered: RenderedProject | undefined;
  const live = liveDatabaseUrl();

  beforeAll(() => {
    if (!template) throw new Error('the typescript-web template is not beside the proof');
    rendered = prepareProject(root, proofDir, template);
    const project = rendered.project;
    const manifestPath = join(project, 'package.json');
    const manifest = JSON.parse(readFileSync(manifestPath, 'utf8')) as { dependencies: Record<string, string> };
    for (const name of ['@putnami/database', '@putnami/migration']) {
      manifest.dependencies[name] = 'catalog:';
      linkDependency(proofDir, project, name);
    }
    writeFileSync(manifestPath, `${JSON.stringify(manifest, null, 2)}\n`);
    writeFileSync(join(project, 'src', 'main.ts'), MAIN);
    writeFileSync(join(project, 'test', 'tasks.test.ts'), TASKS_TEST);
  });

  afterAll(() => {
    disposeProject(rendered);
  });

  test('its root tsconfig.json reads nothing under .putnami', () => {
    const workspace = rendered?.workspace ?? '';
    expect(existsSync(join(workspace, '.putnami'))).toBe(false);
    expect(readFileSync(join(workspace, 'tsconfig.json'), 'utf8')).not.toContain('.putnami');
  });

  test('bun run typecheck passes', async () => {
    const project = rendered?.project ?? '';
    const result = await run(project, ['run', 'typecheck'], bareEnv(project, live ?? ''));
    if (result.exitCode !== 0)
      throw new Error(`bun run typecheck exited ${result.exitCode}:\n${result.output.slice(-8000)}`);
  });

  test('bun test generates the migration bundle provision() applies', async () => {
    const project = rendered?.project ?? '';
    expect(existsSync(join(project, '.gen'))).toBe(false);
    // Without a live server, a refused connection still shows the generation that precedes it.
    const result = await run(
      project,
      ['test'],
      bareEnv(project, live ?? 'postgres://postgres:postgres@127.0.0.1:1/postgres'),
    );
    expect(existsSync(join(project, '.gen', 'migration-bundle', 'bundle.json'))).toBe(true);
    if (live && result.exitCode !== 0)
      throw new Error(`bun test exited ${result.exitCode}:\n${result.output.slice(-8000)}`);
  });
});
