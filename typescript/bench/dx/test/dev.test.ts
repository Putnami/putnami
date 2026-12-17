import { describe, expect, it, setDefaultTimeout } from 'bun:test';
import { existsSync, mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { findWorkspaceRoot, positiveInteger, timestamp } from '../src/args';
import { loadTask } from '../src/corpus';
import { DEV_ITERATIONS, DEV_TEMPLATES, servedPort } from '../src/dev';
import { archiveName, listFrameworkPackages, packFramework } from '../src/framework';
import { stepEnv } from '../src/process';
import { cliEnv, roundPaths, taskDuration } from '../src/runner';
import { summarize } from '../src/stats';

// These tests pack a framework package and read the templates: give
// them room on a loaded CI host, where a gate runs many projects at once.
setDefaultTimeout(120_000);

const root = findWorkspaceRoot(import.meta.dir);

describe('summarize', () => {
  it('reports the median, the bounds and the spread', () => {
    expect(summarize([30, 10, 20])).toEqual({ samples: [30, 10, 20], median: 20, min: 10, max: 30, spread: 1 });
  });

  it('takes the mean of the two middle samples of an even count', () => {
    expect(summarize([4, 1, 3, 2]).median).toBe(2.5);
  });

  it('refuses an empty list', () => {
    expect(() => summarize([])).toThrow('at least one sample');
  });
});

describe('arguments', () => {
  it('accepts a whole number above zero only', () => {
    expect(positiveInteger('--rounds', '3')).toBe(3);
    for (const bad of ['0', '-1', '1.5', 'x', undefined]) {
      expect(() => positiveInteger('--rounds', bad)).toThrow('--rounds takes a whole number above zero');
    }
  });

  it('stamps a file name in UTC', () => {
    expect(timestamp(new Date('2026-11-29T09:15:00.123Z'))).toBe('20261129T091500Z');
  });
});

describe('taskDuration', () => {
  const transcript = [
    'not json',
    JSON.stringify({ record: 'task:start', task: { identity: { task: { kind: 'build-types' } } } }),
    JSON.stringify({ record: 'task:end', task: { durationMs: 12, identity: { task: { kind: 'build-generate' } } } }),
    JSON.stringify({ record: 'task:end', task: { durationMs: 2525, identity: { task: { kind: 'build-types' } } } }),
  ].join('\n');

  it('reads the duration of the task:end record of the kind', () => {
    expect(taskDuration(transcript, 'build-types')).toBe(2525);
  });

  it('fails when the build ran no such task', () => {
    expect(() => taskDuration(transcript, 'build-compile')).toThrow('no task:end record of build-compile');
  });
});

describe('step environment', () => {
  it('drops the PUTNAMI_ and GIT_ variables of the session that runs the benchmark, and the git configuration', () => {
    const env = stepEnv(
      {
        PATH: '/bin',
        PUTNAMI_SESSION_REPORTER: '@putnami/cloud',
        PUTNAMI_HOME: '/h/.putnami',
        GIT_DIR: '/repo/.git',
        HOME: undefined,
      },
      { NO_COLOR: '1' },
    );
    expect(env).toEqual({
      PATH: '/bin',
      PUTNAMI_HOME: '/h/.putnami',
      GIT_CONFIG_GLOBAL: '/dev/null',
      GIT_CONFIG_NOSYSTEM: '1',
      NO_COLOR: '1',
    });
  });

  it('shares the package cache of warm rounds and gives a cold round its own, outside the workspace', () => {
    expect(roundPaths('/w', 'a-1', false)).toEqual({ dir: '/w/a-1', packageCache: '/w/caches/shared' });
    expect(roundPaths('/w', 'a-1', true)).toEqual({ dir: '/w/a-1', packageCache: '/w/caches/a-1' });
  });

  it('puts the managed Go toolchain first and never relaunches onto a published CLI', () => {
    const env = cliEnv({ path: '/x/putnami', key: 'k', goBin: '/go/bin' });
    expect(env['PATH']?.startsWith('/go/bin:')).toBe(true);
    expect(env['PUTNAMI_NO_RELAUNCH']).toBe('1');
    expect(env['PUTNAMI_TELEMETRY']).toBe('off');
  });
});

describe('servedPort', () => {
  it('reads the address putnami serve opened for the project from its start document', () => {
    const output = [
      '  system b65e28b10a61dbda: 1 member(s) (isolation none, primary run)',
      '    index http://localhost:3000/',
      '    /app  http://127.0.0.1:43977  ready in 122ms  (no injected configuration, watch)',
      '      http://app.localhost:3000/',
    ].join('\n');
    expect(servedPort(output)).toBe(43_977);
  });

  it('reads none before the start document, nor from the serve log', () => {
    expect(servedPort('')).toBeUndefined();
    const log = '  serve(app) ● [putnami] ⚡️ listening http://localhost:45983\n    index http://localhost:3000/';
    expect(servedPort(log)).toBeUndefined();
  });
});

describe('dev templates', () => {
  for (const template of DEV_TEMPLATES) {
    it(`${template.name} still holds the text its rebuild edits`, () => {
      const file = join(root, 'typescript', 'templates', template.name, template.edit.file);
      expect(readFileSync(file, 'utf8')).toContain(template.edit.from);
    });
  }
});

describe('dev iterations', () => {
  const corpusDir = join(import.meta.dir, '..', 'fixtures', 'corpus');
  for (const iteration of DEV_ITERATIONS) {
    it(`${iteration.name} edits source directories its task's solution holds`, () => {
      const task = loadTask(join(corpusDir, iteration.task));
      for (const dir of iteration.edit) {
        expect(existsSync(join(task.dir, 'solution', dir))).toBe(true);
      }
      // The edit is the developer's sources: what a build writes, such as the contract, is left to the builds.
      expect(iteration.edit).not.toContain('schema');
    });
  }
});

describe('framework packages', () => {
  const packages = listFrameworkPackages(root);

  it('lists the published packages under typescript/framework, in name order', () => {
    const names = packages.map((p) => p.name);
    expect(names).toContain('@putnami/application');
    expect(names).toContain('@putnami/web');
    expect([...names].sort()).toEqual(names);
  });

  it('names an archive as bun pm pack does', () => {
    expect(archiveName({ name: '@putnami/web', version: '0.0.0' })).toBe('putnami-web-0.0.0.tgz');
  });

  it('packs a package with its workspace ranges replaced by versions', async () => {
    const dest = mkdtempSync(join(tmpdir(), 'dx-bench-pack-'));
    try {
      const runtime = packages.find((p) => p.name === '@putnami/runtime');
      expect(runtime).toBeDefined();
      const archives = packFramework(runtime ? [runtime] : [], dest);
      const archive = archives.get('@putnami/runtime') as string;
      const listing = Bun.spawnSync(['tar', '-xzOf', archive, 'package/package.json']);
      const manifest = JSON.parse(listing.stdout.toString()) as { dependencies?: Record<string, string> };
      expect(Object.values(manifest.dependencies ?? {}).some((range) => range.startsWith('workspace:'))).toBe(false);
    } finally {
      rmSync(dest, { recursive: true, force: true });
    }
  });
});
