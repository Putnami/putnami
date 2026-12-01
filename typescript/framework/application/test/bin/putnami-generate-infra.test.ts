/**
 * putnami-generate writes the committed infra/requirements.json that
 * `putnami build` writes from the hooks' infra fragments, so a project
 * generated with Bun alone declares its database.
 */
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { afterEach, beforeEach, describe, expect, it } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { syncGeneratedRequirements } from '../../src/generate/infra-requirements';

const COMMAND = resolve(import.meta.dir, '../../bin/putnami-generate.ts');
const FIXTURES = resolve(import.meta.dir, '../generate/fixtures');
const SPEC = { feature: 'typescript/application-lifecycle', requirement: 'bun-only-generate-declares-infra' } as const;

/** A project whose one dependency's preBuild hook writes `fragments` under .gen/infra. */
function makeProject(root: string, fragments: Record<string, unknown>): string {
  const project = join(root, 'app');
  const pkg = join(project, 'node_modules', '@fake', 'db');
  mkdirSync(join(pkg, 'bin'), { recursive: true });
  writeFileSync(join(pkg, 'package.json'), JSON.stringify({ name: '@fake/db', version: '1.0.0' }));
  writeFileSync(
    join(pkg, 'putnami.extension.json'),
    JSON.stringify({
      hooks: {
        preBuild: {
          kind: 'command',
          command: 'bun',
          args: ['run', '{extensionRoot}/bin/generate.ts'],
          cwd: '{projectRoot}',
        },
      },
    }),
  );
  writeFileSync(
    join(pkg, 'bin', 'generate.ts'),
    [
      "import { mkdirSync, writeFileSync } from 'node:fs';",
      "import { join } from 'node:path';",
      "const dir = join(process.cwd(), '.gen', 'infra');",
      'mkdirSync(dir, { recursive: true });',
      `for (const [name, doc] of Object.entries(${JSON.stringify(fragments)})) writeFileSync(join(dir, name), JSON.stringify(doc));`,
      'console.log(JSON.stringify({ v: 1, type: "summary", level: "info", message: "done", data: { exports: {}, assets: {}, httpRoutes: { v: 1, state: "complete" } } }));',
    ].join('\n'),
  );
  writeFileSync(
    join(project, 'package.json'),
    JSON.stringify({ name: '@example/app', dependencies: { '@fake/db': '1.0.0' } }),
  );
  return project;
}

function generate(project: string): { exitCode: number; stderr: string } {
  const env: Record<string, string> = {};
  for (const [key, value] of Object.entries(process.env)) {
    if (value !== undefined && !key.startsWith('PUTNAMI_')) env[key] = value;
  }
  const proc = Bun.spawnSync([process.execPath, COMMAND], { cwd: project, env });
  return { exitCode: proc.exitCode ?? -1, stderr: proc.stderr.toString() };
}

describe('putnami-generate infra requirements', () => {
  let root: string;

  beforeEach(() => {
    root = mkdtempSync(join(tmpdir(), 'putnami-generate-infra-'));
  });

  afterEach(() => {
    rmSync(root, { recursive: true, force: true });
  });

  specTest(
    'merges the hooks infra fragments into the committed declaration putnami build writes',
    { ...SPEC, check: 'putnami-generate-writes-the-infra-requirements-putnami-build-writes' },
    () => {
      const project = makeProject(root, {
        'database.json': {
          protocolVersion: 2,
          databases: [{ name: 'default', engine: 'postgres', schemas: ['public'] }],
        },
        'migration.json': {
          protocolVersion: 1,
          databases: [{ name: 'default', engine: 'postgres', schemas: ['app', 'public'] }],
        },
        'secrets.json': { protocolVersion: 2, secrets: ['session.cookieSecret', 'analytics.secret'] },
        'events.json': {
          protocolVersion: 2,
          events: { subscribes: ['task.status.changed', { topic: 'a.b', delivery: 'pull' }] },
        },
        'runtime.json': { protocolVersion: 2, runtime: { http2: false } },
      });
      const result = generate(project);
      expect(result.stderr).toContain('1 hook(s)');
      expect(result.exitCode).toBe(0);
      expect(readFileSync(join(project, 'infra', 'requirements.json'), 'utf8')).toBe(
        [
          '{',
          '  "$schema": "https://putnami.dev/schemas/putnami-infra.json",',
          '  "protocolVersion": 2,',
          '  "databases": [',
          '    {',
          '      "name": "default",',
          '      "engine": "postgres",',
          '      "schemas": ["app", "public"]',
          '    }',
          '  ],',
          '  "events": {',
          '    "subscribes": ["a.b", "task.status.changed"]',
          '  },',
          '  "secrets": ["analytics.secret", "session.cookieSecret"]',
          '}',
          '',
        ].join('\n'),
      );
    },
  );

  it('writes the bytes putnami build committed for the same declaration', () => {
    // Each fixture is a requirements file the Go generator committed in this
    // repository. Handed back as the only fragment, it is a fixed point.
    for (const name of ['fullstack', 'events', 'capabilities']) {
      const committed = readFileSync(join(FIXTURES, `${name}.requirements.json`), 'utf8');
      const project = join(root, name);
      mkdirSync(join(project, '.gen', 'infra'), { recursive: true });
      writeFileSync(join(project, '.gen', 'infra', 'fragment.json'), committed);
      const synced = syncGeneratedRequirements(project);
      expect(synced.warnings).toEqual([]);
      expect(readFileSync(join(project, 'infra', 'requirements.json'), 'utf8')).toBe(committed);
    }
  });

  it('collapses a scalar array only when its line fits the Biome width, and reports a conflict', () => {
    const project = join(root, 'wide');
    mkdirSync(join(project, '.gen', 'infra'), { recursive: true });
    const secrets = Array.from({ length: 8 }, (_, i) => `service.secret-number-${i}`);
    writeFileSync(join(project, '.gen', 'infra', 'a.json'), JSON.stringify({ protocolVersion: 2, secrets }));
    writeFileSync(
      join(project, '.gen', 'infra', 'b.json'),
      JSON.stringify({ protocolVersion: 2, scheduledJobs: [{ name: 'sweep', schedule: '0 * * * *' }] }),
    );
    writeFileSync(
      join(project, '.gen', 'infra', 'c.json'),
      JSON.stringify({ protocolVersion: 2, scheduledJobs: [{ name: 'sweep', schedule: '5 * * * *' }] }),
    );
    writeFileSync(join(project, '.gen', 'infra', 'd.json'), '{ not json');
    const synced = syncGeneratedRequirements(project);
    expect(
      synced.warnings.some((w) => w.includes('job "sweep" schedule "5 * * * *" conflicts with prior "0 * * * *"')),
    ).toBe(true);
    expect(synced.warnings.some((w) => w.includes('d.json'))).toBe(true);
    const text = readFileSync(join(project, 'infra', 'requirements.json'), 'utf8');
    expect(text).toContain('  "secrets": [\n    "service.secret-number-0",\n');
    expect(text).toContain('"schedule": "0 * * * *"');
  });

  specTest(
    'removes a committed declaration that no hook asks for any more',
    { ...SPEC, check: 'putnami-generate-removes-a-declaration-no-hook-asks-for' },
    () => {
      const project = makeProject(root, {});
      mkdirSync(join(project, 'infra'), { recursive: true });
      writeFileSync(join(project, 'infra', 'requirements.json'), '{"protocolVersion":2,"secrets":["stale"]}\n');
      const result = generate(project);
      expect(result.exitCode).toBe(0);
      expect(existsSync(join(project, 'infra', 'requirements.json'))).toBe(false);
    },
  );
});
