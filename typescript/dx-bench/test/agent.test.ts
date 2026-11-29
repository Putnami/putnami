import { afterEach, describe, expect, it, setDefaultTimeout } from 'bun:test';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { type AgentRun, findPattern, hashFiles, scrubEnv, summarizeRuns } from '../src/agent';
import { findWorkspaceRoot } from '../src/args';
import {
  CHECK_DIR,
  CHECK_HARNESS,
  CHECK_SUFFIX,
  composePrompt,
  corpusDigest,
  loadCorpus,
  loadTask,
  snapshotCorpus,
} from '../src/corpus';
import { lastJsonObject, readUsage } from '../src/usage';

// These tests read and copy the corpus and write scratch projects: give
// them room on a loaded CI host, where a gate runs many projects at once.
setDefaultTimeout(120_000);

const root = findWorkspaceRoot(import.meta.dir);
const corpusDir = join(import.meta.dir, '..', 'fixtures', 'corpus');

const dirs: string[] = [];
function scratch(): string {
  const dir = mkdtempSync(join(tmpdir(), 'dx-bench-agent-'));
  dirs.push(dir);
  return dir;
}
afterEach(() => {
  for (const dir of dirs.splice(0)) {
    rmSync(dir, { recursive: true, force: true });
  }
});

describe('the corpus', () => {
  const corpus = loadCorpus(corpusDir);

  it('covers the tasks of the corpus, in id order', () => {
    expect(corpus.map((task) => task.id)).toEqual([
      'server-endpoint-table',
      'server-repair-test',
      'server-secure-endpoint',
      'web-page-loader-action',
      'web-style-a-page',
    ]);
  });

  for (const task of corpus) {
    it(`${task.id} names framework packages, a hidden check and protected files that exist`, () => {
      const frameworkNames = new Set(
        ['analytics', 'application', 'database', 'migration', 'runtime', 'ui', 'web'].map((n) => `@putnami/${n}`),
      );
      for (const dep of task.dependencies) {
        expect(frameworkNames.has(dep)).toBe(true);
      }
      const check = readFileSync(task.check, 'utf8');
      expect(check).toContain(`checks('${task.id}'`);
      expect(check).toContain(`from './${CHECK_HARNESS.replace(/\.ts$/, '')}'`);
      for (const file of task.protected) {
        const inSetup = existsSync(join(task.dir, 'setup', file));
        const inTemplate = existsSync(join(root, 'typescript', 'templates', task.template, `${file}.template`));
        expect(inSetup || inTemplate || existsSync(join(root, 'typescript', 'templates', task.template, file))).toBe(
          true,
        );
      }
    });
  }

  it('requires the .secure() guard of the secure endpoint task in its source', () => {
    const task = corpus.find((t) => t.id === 'server-secure-endpoint');
    expect(task?.requires.map((r) => r.pattern)).toEqual(['\\.secure\\(']);
  });

  it('digests the corpus, so a changed check changes the digest', () => {
    const dir = scratch();
    writeFileSync(join(dir, 'a.ts'), 'a');
    const before = corpusDigest(dir);
    writeFileSync(join(dir, 'a.ts'), 'b');
    expect(corpusDigest(dir)).not.toBe(before);
    expect(corpusDigest(corpusDir)).toHaveLength(64);
  });

  it('snapshots the corpus for a harness run without a single reference solution', () => {
    const dest = join(scratch(), 'corpus');
    snapshotCorpus(corpusDir, dest, false);
    const tasks = loadCorpus(dest, { solutions: false });
    expect(tasks).toHaveLength(5);
    for (const task of tasks) {
      expect(existsSync(join(task.dir, 'solution'))).toBe(false);
      expect(existsSync(task.check)).toBe(true);
    }
    expect(() => loadCorpus(dest)).toThrow('it has no solution/');
    const withSolutions = join(scratch(), 'corpus');
    snapshotCorpus(corpusDir, withSolutions, true);
    expect(loadCorpus(withSolutions).every((task) => existsSync(join(task.dir, 'solution')))).toBe(true);
  });

  it('refuses a task whose id is not its directory name', () => {
    const dir = join(scratch(), 'renamed');
    mkdirSync(join(dir, 'check'), { recursive: true });
    writeFileSync(
      join(dir, 'task.json'),
      JSON.stringify({
        id: 'other',
        title: 't',
        template: 'typescript-server',
        dependencies: [],
        protected: [],
        timeoutMinutes: 1,
      }),
    );
    expect(() => loadTask(dir)).toThrow('corpus task renamed: its id "other" is not its directory name');
  });

  it('refuses a task without a hidden check or a reference solution', () => {
    const corpus = scratch();
    const dir = join(corpus, 'bare');
    mkdirSync(join(corpus, CHECK_DIR), { recursive: true });
    mkdirSync(dir);
    writeFileSync(
      join(dir, 'task.json'),
      JSON.stringify({
        id: 'bare',
        title: 't',
        template: 'typescript-web',
        dependencies: [],
        protected: [],
        timeoutMinutes: 1,
      }),
    );
    writeFileSync(join(dir, 'prompt.md'), 'Do it.');
    expect(() => loadTask(dir)).toThrow(`the corpus has no ${CHECK_DIR}/bare${CHECK_SUFFIX}`);
    writeFileSync(join(corpus, CHECK_DIR, `bare${CHECK_SUFFIX}`), '');
    expect(() => loadTask(dir)).toThrow('it has no solution/');
  });
});

describe('composePrompt', () => {
  it('tells a CLI run that putnami is on PATH, and a Bun run that it is not', () => {
    const task = { prompt: 'Add an endpoint.' };
    expect(composePrompt(task, 'cli')).toContain('The `putnami` command is on PATH.');
    expect(composePrompt(task, 'bun')).toContain('There is no `putnami` command');
    for (const mode of ['cli', 'bun'] as const) {
      expect(composePrompt(task, mode).endsWith('Add an endpoint.\n')).toBe(true);
    }
  });
});

describe('readUsage', () => {
  it('reads the usage file a harness wrote', () => {
    const file = join(scratch(), 'usage.json');
    writeFileSync(file, JSON.stringify({ inputTokens: 10, outputTokens: 5, cacheReadTokens: 100, iterations: 3 }));
    expect(readUsage('file', '', file)).toEqual({
      tokens: { input: 10, output: 5, cacheRead: 100, cacheWrite: 0, total: 115 },
      iterations: 3,
    });
  });

  it('leaves tokens and iterations unknown when the harness wrote no usage', () => {
    expect(readUsage('file', '', join(scratch(), 'missing.json'))).toEqual({ tokens: null, iterations: null });
  });

  it('reads the last result object of the standard output', () => {
    const stdout = [
      'working...',
      JSON.stringify({ type: 'progress' }),
      JSON.stringify({
        type: 'result',
        num_turns: 7,
        usage: { input_tokens: 20, output_tokens: 8, cache_read_input_tokens: 300, cache_creation_input_tokens: 40 },
      }),
    ].join('\n');
    expect(readUsage('result-json', stdout, '')).toEqual({
      tokens: { input: 20, output: 8, cacheRead: 300, cacheWrite: 40, total: 368 },
      iterations: 7,
    });
  });

  it('reads the last result line of a stream, even when another line follows it', () => {
    const stdout = [
      JSON.stringify({ type: 'result', num_turns: 2, usage: { input_tokens: 1, output_tokens: 1 } }),
      JSON.stringify({ type: 'result', num_turns: 4, usage: { input_tokens: 3, output_tokens: 2 } }),
      JSON.stringify({ type: 'system', subtype: 'session_end' }),
    ].join('\n');
    expect(readUsage('result-json', stdout, '')).toEqual({
      tokens: { input: 3, output: 2, cacheRead: 0, cacheWrite: 0, total: 5 },
      iterations: 4,
    });
  });

  it('reads a result printed as one pretty JSON document', () => {
    const stdout = JSON.stringify({ num_turns: 2, usage: { input_tokens: 1, output_tokens: 1 } }, null, 2);
    expect(readUsage('result-json', stdout, '').iterations).toBe(2);
  });

  it('keeps tokens unknown when the result has no usage', () => {
    expect(readUsage('result-json', '{"num_turns": 4}', '')).toEqual({ tokens: null, iterations: 4 });
    expect(lastJsonObject('no json here')).toBeUndefined();
  });
});

describe('scrubEnv', () => {
  it('leaves the harness no variable and no PATH entry that names a checkout', () => {
    const env = scrubEnv(
      {
        PATH: ['/repo/node_modules/.bin', '/usr/bin', '/bench/node_modules/.bin', '/repository-other/bin'].join(':'),
        npm_config_local_prefix: '/repo',
        npm_package_json: '/repo/package.json',
        npm_lifecycle_event: 'bench',
        INIT_CWD: '/bench/typescript/dx-bench',
        BUN_INSTALL_CACHE_DIR: '/tmp/run/caches/shared',
        HOME: '/root',
      },
      ['/repo', '/bench/'],
    );
    expect(env).toEqual({
      PATH: ['/usr/bin', '/repository-other/bin'].join(':'),
      BUN_INSTALL_CACHE_DIR: '/tmp/run/caches/shared',
      HOME: '/root',
    });
    expect(JSON.stringify(env)).not.toContain('/repo/');
  });
});

describe('runner helpers', () => {
  it('finds a pattern a task requires in a TypeScript file under a directory', () => {
    const project = scratch();
    mkdirSync(join(project, 'src', 'api', 'reports'), { recursive: true });
    writeFileSync(join(project, 'src', 'api', 'reports', 'get.ts'), 'export default endpoint().secure({ verify });');
    expect(findPattern(join(project, 'src', 'api'), /\.secure\(/)).toBe(true);
    expect(findPattern(join(project, 'src', 'api'), /\.public\(/)).toBe(false);
    expect(findPattern(join(project, 'missing'), /x/)).toBe(false);
  });

  it('hashes protected files, a missing one as undefined', () => {
    const base = scratch();
    writeFileSync(join(base, 'a.ts'), 'a');
    const hashes = hashFiles(base, ['a.ts', 'gone.ts']);
    expect(hashes.get('a.ts')).toHaveLength(64);
    expect(hashes.get('gone.ts')).toBeUndefined();
  });

  it('summarizes runs, with tokens only when every run reported them', () => {
    const base: Omit<AgentRun, 'run' | 'success' | 'tokens' | 'iterations' | 'wallMs'> = {
      task: 't',
      checks: [],
      exitCode: 0,
      timedOut: false,
      filesChanged: 1,
      load: { avg1: 0, avg5: 0, avg15: 0, ratio: 0 },
      facts: {},
      harnessRan: true,
    };
    const tokens = (total: number) => ({ input: total, output: 0, cacheRead: 0, cacheWrite: 0, total });
    const runs: AgentRun[] = [
      { ...base, run: 1, success: true, tokens: tokens(100), iterations: 4, wallMs: 1000 },
      { ...base, run: 2, success: false, tokens: tokens(300), iterations: 8, wallMs: 3000 },
      { ...base, run: 3, success: true, tokens: tokens(200), iterations: 6, wallMs: 2000 },
    ];
    const summary = summarizeRuns(runs);
    expect(summary.successes).toBe(2);
    expect(summary.unmeasured).toBe(0);
    expect(summary.successRate).toBe(0.667);
    expect(summary.tokens?.median).toBe(200);
    expect(summary.iterations?.median).toBe(6);
    expect(summary.wallMs?.median).toBe(2000);
    expect(summarizeRuns([{ ...runs[0], tokens: null } as AgentRun, runs[1] as AgentRun]).tokens).toBeNull();
  });

  it('counts an undecided run in no rate and keeps what its harness measured', () => {
    const base = {
      task: 't',
      checks: [],
      exitCode: 0,
      timedOut: false,
      filesChanged: 0,
      load: { avg1: 0, avg5: 0, avg15: 0, ratio: 0 },
      facts: {},
      tokens: null,
      iterations: null,
    };
    const summary = summarizeRuns([
      { ...base, run: 1, success: true, harnessRan: true, wallMs: 1000 },
      { ...base, run: 2, success: false, harnessRan: true, wallMs: 3000, error: 'the check crashed' },
      { ...base, run: 3, success: false, harnessRan: false, wallMs: 0, error: 'the install failed' },
    ]);
    expect(summary.unmeasured).toBe(2);
    expect(summary.successRate).toBe(1);
    expect(summary.wallMs?.samples).toEqual([1000, 3000]);
  });
});
