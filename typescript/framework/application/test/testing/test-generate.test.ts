/**
 * createTestApp generates what its plugins read, in process, when it is
 * missing or stale, so `bun test` alone serves a web app's pages.
 */
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { afterEach, beforeEach, describe, expect, it, setDefaultTimeout } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { createTestApp } from '../../src/testing';
import {
  ensureGeneratedForTest,
  fingerprint,
  putnamiVersions,
  readsGeneratedOutputs,
  TEST_GENERATE_LOCK,
  TEST_GENERATE_STAMP,
} from '../../src/testing/test-generate';
import { acquireLock, readOwner } from '../../src/testing/project-lock';

// Each generate run spawns a hook process: leave room for a loaded CI host.
setDefaultTimeout(120_000);

const SPEC = { feature: 'typescript/application-lifecycle', requirement: 'test-app-generation' } as const;

/**
 * A project whose one dependency ships a preBuild hook that writes
 * `.gen/out.txt` and counts its runs in `runs.txt`.
 */
function makeProject(root: string, body?: string): string {
  const project = join(root, 'app');
  const pkg = join(project, 'node_modules', '@fake', 'gen');
  mkdirSync(join(pkg, 'bin'), { recursive: true });
  mkdirSync(join(project, 'src', 'app'), { recursive: true });
  writeFileSync(join(project, 'src', 'app', 'page.tsx'), 'export default 1;\n');
  writeFileSync(
    join(project, 'package.json'),
    JSON.stringify({ name: '@fake/app', dependencies: { '@fake/gen': '1' } }),
  );
  writeFileSync(
    join(pkg, 'putnami.extension.json'),
    JSON.stringify({ hooks: { preBuild: { command: 'bun', args: ['run', '{extensionRoot}/bin/generate.ts'] } } }),
  );
  writeFileSync(
    join(pkg, 'bin', 'generate.ts'),
    body ??
      [
        "import { appendFileSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';",
        "import { join } from 'node:path';",
        "const context = JSON.parse(readFileSync(process.argv[process.argv.indexOf('--putnami-context') + 1], 'utf8'));",
        "mkdirSync(join(context.projectRoot, '.gen'), { recursive: true });",
        "writeFileSync(join(context.projectRoot, '.gen', 'out.txt'), context.mode);",
        "appendFileSync(join(context.projectRoot, 'runs.txt'), 'x');",
        'console.log(JSON.stringify({ v: 1, type: "summary", level: "info", message: "done", data: { httpRoutes: { v: 1, state: "complete" } } }));',
      ].join('\n'),
  );
  return project;
}

/** A plugin that reads `.gen/out.txt`, generated from `src/app`. */
function reader(project: string) {
  return {
    generatedOutputs: () => ({
      outputs: [join(project, '.gen', 'out.txt')],
      inputs: [join(project, 'src', 'app')],
    }),
  };
}

function runs(project: string): number {
  return existsSync(join(project, 'runs.txt')) ? readFileSync(join(project, 'runs.txt'), 'utf8').length : 0;
}

describe('createTestApp generation', () => {
  let root: string;
  let project: string;

  beforeEach(() => {
    root = mkdtempSync(join(tmpdir(), 'putnami-test-generate-'));
    project = makeProject(root);
  });

  afterEach(() => {
    rmSync(root, { recursive: true, force: true });
  });

  specTest(
    'generates a missing output in test mode before the app builds',
    { ...SPEC, check: 'a-missing-generated-output-is-generated-before-the-app-builds' },
    async () => {
      expect(await ensureGeneratedForTest([reader(project)], { projectRoot: project, env: {} })).toBe('generated');
      expect(readFileSync(join(project, '.gen', 'out.txt'), 'utf8')).toBe('test');
      expect(existsSync(join(project, '.gen', TEST_GENERATE_STAMP))).toBe(true);
      expect(runs(project)).toBe(1);
    },
  );

  specTest(
    'leaves fresh outputs as they are',
    { ...SPEC, check: 'fresh-generated-outputs-are-not-generated-again' },
    async () => {
      const options = { projectRoot: project, env: {} };
      // Two suites of one file share one run.
      const [first, second] = await Promise.all([
        ensureGeneratedForTest([reader(project)], options),
        ensureGeneratedForTest([reader(project)], options),
      ]);
      expect([first, second]).toEqual(['generated', 'generated']);
      expect(await ensureGeneratedForTest([reader(project)], options)).toBe('fresh');
      expect(runs(project)).toBe(1);
      // Under putnami test, the CLI generated before the tests.
      rmSync(join(project, '.gen', TEST_GENERATE_STAMP));
      const cli = { projectRoot: project, env: { PUTNAMI_PROJECT_ROOT: project } };
      expect(await ensureGeneratedForTest([reader(project)], cli)).toBe('cli');
      expect(runs(project)).toBe(1);
      // Another CLI task (putnami run, serve, a hook) generated nothing: it generates.
      rmSync(join(project, '.gen'), { recursive: true });
      expect(await ensureGeneratedForTest([reader(project)], cli)).toBe('generated');
      expect(runs(project)).toBe(2);
    },
  );

  specTest(
    'an optional output may stay absent and fresh',
    {
      feature: SPEC.feature,
      requirement: 'test-generation-optional-outputs',
      check: 'an-absent-optional-output-is-fresh',
    },
    async () => {
      const options = { projectRoot: project, env: {} };
      const bundle = {
        generatedOutputs: () => ({
          outputs: [join(project, '.gen', 'migration-bundle', 'bundle.json')],
          inputs: [],
          optional: true,
        }),
      };
      expect(await ensureGeneratedForTest([bundle], options)).toBe('generated');
      expect(await ensureGeneratedForTest([bundle], options)).toBe('fresh');
      expect(runs(project)).toBe(1);
      // Under putnami test, an absent optional output is no reason to generate.
      expect(
        await ensureGeneratedForTest([bundle], { projectRoot: project, env: { PUTNAMI_PROJECT_ROOT: project } }),
      ).toBe('cli');
      writeFileSync(join(project, 'src', 'app', 'about.tsx'), 'export default 2;\n');
      expect(await ensureGeneratedForTest([bundle], options)).toBe('generated');
      expect(runs(project)).toBe(2);
    },
  );

  specTest(
    'two callers with different inputs do not make each other stale',
    {
      feature: SPEC.feature,
      requirement: 'test-generation-optional-outputs',
      check: 'a-stamp-keeps-one-fingerprint-per-set-of-inputs',
    },
    async () => {
      const options = { projectRoot: project, env: {} };
      const outside = join(root, 'pages');
      mkdirSync(outside);
      writeFileSync(join(outside, 'page.tsx'), 'export default 3;\n');
      const other = {
        generatedOutputs: () => ({ outputs: [join(project, '.gen', 'out.txt')], inputs: [outside] }),
      };
      expect(await ensureGeneratedForTest([reader(project)], options)).toBe('generated');
      expect(await ensureGeneratedForTest([other], options)).toBe('generated');
      expect(await ensureGeneratedForTest([reader(project)], options)).toBe('fresh');
      expect(await ensureGeneratedForTest([other], options)).toBe('fresh');
      expect(runs(project)).toBe(2);
      // Once both are recorded, a change generates once for both.
      writeFileSync(join(project, 'src', 'app', 'about.tsx'), 'export default 2;\n');
      expect(await ensureGeneratedForTest([reader(project)], options)).toBe('generated');
      expect(await ensureGeneratedForTest([other], options)).toBe('fresh');
      expect(runs(project)).toBe(3);
    },
  );

  specTest(
    'a caller whose inputs a recorded run covered generates nothing',
    {
      feature: SPEC.feature,
      requirement: 'test-generation-optional-outputs',
      check: 'a-stamp-keeps-one-fingerprint-per-set-of-inputs',
    },
    async () => {
      const options = { projectRoot: project, env: {} };
      const bundle = {
        generatedOutputs: () => ({ outputs: [join(project, '.gen', 'bundle.json')], inputs: [], optional: true }),
      };
      // createTestApp then provision() in one suite of a fresh clone: one run.
      expect(await ensureGeneratedForTest([reader(project)], options)).toBe('generated');
      expect(await ensureGeneratedForTest([bundle], options)).toBe('fresh');
      expect(runs(project)).toBe(1);
    },
  );

  specTest(
    'generates again once a source changes or an output goes missing',
    { ...SPEC, check: 'a-stale-generated-output-is-generated-again' },
    async () => {
      const options = { projectRoot: project, env: {} };
      expect(await ensureGeneratedForTest([reader(project)], options)).toBe('generated');
      writeFileSync(join(project, 'src', 'app', 'about.tsx'), 'export default 2;\n');
      expect(await ensureGeneratedForTest([reader(project)], options)).toBe('generated');
      rmSync(join(project, '.gen', 'out.txt'));
      expect(await ensureGeneratedForTest([reader(project)], options)).toBe('generated');
      expect(runs(project)).toBe(3);
      // A test file is no input of the generate step.
      mkdirSync(join(project, 'test'));
      writeFileSync(join(project, 'src', 'app', 'page.test.tsx'), 'test;\n');
      expect(await ensureGeneratedForTest([reader(project)], options)).toBe('fresh');
    },
  );

  specTest(
    'generates nothing when no plugin reads a generated output',
    { ...SPEC, check: 'an-app-whose-plugins-need-no-generated-output-generates-nothing' },
    async () => {
      const options = { projectRoot: project, env: {} };
      expect(await ensureGeneratedForTest([{}, { generatedOutputs: () => undefined }], options)).toBe('none-needed');
      expect(await ensureGeneratedForTest([], options)).toBe('none-needed');
      expect(existsSync(join(project, '.gen'))).toBe(false);
    },
  );

  it('fails with the runner message when a hook fails, and writes no stamp', async () => {
    const failing = makeProject(join(root, 'failing'), 'console.error("boom"); process.exit(3);');
    const options = { projectRoot: failing, env: {}, onLog: () => {} };
    await expect(ensureGeneratedForTest([reader(failing)], options)).rejects.toThrow(/@fake\/gen/);
    expect(existsSync(join(failing, '.gen', TEST_GENERATE_STAMP))).toBe(false);
  });

  it('runs from createTestApp with the project root of the process, and only when asked', async () => {
    const saved = { root: process.env['PUTNAMI_PROJECT_ROOT'], pwd: process.env['PWD'] };
    delete process.env['PUTNAMI_PROJECT_ROOT'];
    process.env['PWD'] = project;
    try {
      const off = await createTestApp({ plugins: [reader(project) as never], generate: false });
      await off.stop();
      expect(runs(project)).toBe(0);
      const on = await createTestApp({ plugins: [reader(project) as never] });
      await on.stop();
      expect(runs(project)).toBe(1);
    } finally {
      if (saved.root === undefined) delete process.env['PUTNAMI_PROJECT_ROOT'];
      else process.env['PUTNAMI_PROJECT_ROOT'] = saved.root;
      if (saved.pwd === undefined) delete process.env['PWD'];
      else process.env['PWD'] = saved.pwd;
    }
  });

  it('recognizes a plugin by its generatedOutputs method', () => {
    expect(readsGeneratedOutputs(reader(project))).toBe(true);
    expect(readsGeneratedOutputs({ generatedOutputs: 1 })).toBe(false);
    expect(readsGeneratedOutputs(null)).toBe(false);
  });

  it('fingerprints file sizes and times, not hidden or dependency trees', () => {
    const inputs = [join(project, 'src')];
    const before = fingerprint(inputs);
    mkdirSync(join(project, 'src', 'node_modules'));
    writeFileSync(join(project, 'src', 'node_modules', 'x.ts'), 'x');
    writeFileSync(join(project, 'src', '.hidden.ts'), 'x');
    expect(fingerprint(inputs)).toBe(before);
    writeFileSync(join(project, 'src', 'app', 'page.tsx'), 'export default 10;\n');
    expect(fingerprint(inputs)).not.toBe(before);
    expect(fingerprint([join(project, 'missing')])).toBe(fingerprint([]));
  });

  it('counts a symbolic link by its target and never follows it, so a loop ends', () => {
    const inputs = [join(project, 'src')];
    symlinkSync(join(project, 'src'), join(project, 'src', 'app', 'loop'));
    const looped = fingerprint(inputs);
    expect(fingerprint(inputs)).toBe(looped);
    rmSync(join(project, 'src', 'app', 'loop'));
    symlinkSync(join(project, 'src', 'app'), join(project, 'src', 'app', 'loop'));
    expect(fingerprint(inputs)).not.toBe(looped);
  });

  it('counts a link to a file by that file content, so editing the linked file marks outputs stale', () => {
    const shared = join(root, 'shared.tsx');
    writeFileSync(shared, 'export default 1;\n');
    symlinkSync(shared, join(project, 'src', 'app', 'shared.tsx'));
    const inputs = [join(project, 'src')];
    const before = fingerprint(inputs);
    writeFileSync(shared, 'export default 2;\n');
    expect(fingerprint(inputs)).not.toBe(before);
  });

  it('fingerprints the mode and the installed framework versions', () => {
    expect(fingerprint([], ['mode=test'])).not.toBe(fingerprint([], ['mode=build']));
    expect(putnamiVersions(project)).toEqual([]);
    writeFileSync(
      join(project, 'package.json'),
      JSON.stringify({ name: '@fake/app', dependencies: { '@putnami/web': '1', '@putnami/missing': '1', react: '1' } }),
    );
    mkdirSync(join(root, 'node_modules', '@putnami', 'web'), { recursive: true });
    writeFileSync(join(root, 'node_modules', '@putnami', 'web', 'package.json'), JSON.stringify({ version: '1.2.3' }));
    expect(putnamiVersions(project)).toEqual(['@putnami/missing@?', '@putnami/web@1.2.3']);
  });
});

/** Run `body` in a child bun process that imports the lock and the generate step from source. */
function child(dir: string, body: string): ReturnType<typeof Bun.spawn> {
  const script = join(dir, `child-${Math.random().toString(16).slice(2)}.ts`);
  writeFileSync(
    script,
    [
      `import { acquireLock } from ${JSON.stringify(join(import.meta.dir, '../../src/testing/project-lock.ts'))};`,
      `import { ensureGeneratedForTest } from ${JSON.stringify(join(import.meta.dir, '../../src/testing/test-generate.ts'))};`,
      body,
    ].join('\n'),
  );
  return Bun.spawn([process.execPath, script], { stdout: 'pipe', stderr: 'pipe', env: { ...process.env } });
}

describe('the generate lock across processes', () => {
  let root: string;
  let project: string;
  let lock: string;

  beforeEach(() => {
    root = mkdtempSync(join(tmpdir(), 'putnami-test-generate-lock-'));
    project = makeProject(root);
    lock = join(project, '.gen', TEST_GENERATE_LOCK);
  });

  afterEach(() => {
    rmSync(root, { recursive: true, force: true });
  });

  it('takes over at once the lock of a process that died holding it', async () => {
    const holder = child(root, `await acquireLock(${JSON.stringify(lock)}, { waitMs: 1000 }); process.exit(0);`);
    expect(await holder.exited).toBe(0);
    expect(readOwner(lock)?.pid).toBe(holder.pid);
    const started = Date.now();
    expect(await ensureGeneratedForTest([reader(project)], { projectRoot: project, env: {} })).toBe('generated');
    expect(Date.now() - started).toBeLessThan(30_000);
    expect(existsSync(lock)).toBe(false);
  });

  it('fails naming the lock once a live holder outlasts the wait, and leaves its lock alone', async () => {
    const holder = child(
      root,
      `await acquireLock(${JSON.stringify(lock)}, { waitMs: 1000 }); console.log('held'); await Bun.sleep(60_000);`,
    );
    try {
      const reader1 = (holder.stdout as ReadableStream<Uint8Array>).getReader();
      const { value } = await reader1.read();
      expect(new TextDecoder().decode(value)).toContain('held');
      const options = { projectRoot: project, env: {}, lockWaitMs: 300 };
      await expect(ensureGeneratedForTest([reader(project)], options)).rejects.toThrow(
        new RegExp(`the lock ${lock.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')} is held by process ${holder.pid}`),
      );
      expect(readOwner(lock)?.pid).toBe(holder.pid);
      expect(runs(project)).toBe(0);
    } finally {
      holder.kill();
      await holder.exited;
    }
  });

  it('lets two processes generating at once take turns, so the hooks run once', async () => {
    const body = `console.log(await ensureGeneratedForTest([{ generatedOutputs: () => ({ outputs: [${JSON.stringify(
      join(project, '.gen', 'out.txt'),
    )}], inputs: [] }) }], { projectRoot: ${JSON.stringify(project)}, env: {} }));`;
    const [a, b] = [child(root, body), child(root, body)];
    const outcomes = await Promise.all(
      [a, b].map(async (proc) => {
        const out = await new Response(proc.stdout as ReadableStream<Uint8Array>).text();
        expect(await proc.exited).toBe(0);
        return out.trim();
      }),
    );
    expect(outcomes.sort()).toEqual(['fresh', 'generated']);
    expect(runs(project)).toBe(1);
  });

  it('names the holder once a live one keeps the lock past the notice delay', async () => {
    const release = await acquireLock(lock, { waitMs: 1000 });
    try {
      const seen: unknown[] = [];
      await expect(
        acquireLock(lock, { waitMs: 300, noticeMs: 50, pollMs: 10, onWait: (holder) => seen.push(holder?.pid) }),
      ).rejects.toThrow(/is held by process/);
      expect(seen).toEqual([process.pid]);
    } finally {
      release();
    }
  });

  it('keeps mutual exclusion across processes that take and release it in a loop', async () => {
    const marker = join(root, 'inside');
    const body = `import { closeSync, openSync, rmSync } from 'node:fs';
let violations = 0;
for (let i = 0; i < 200; i++) {
  const release = await acquireLock(${JSON.stringify(lock)}, { waitMs: 60_000, pollMs: 1 });
  try { closeSync(openSync(${JSON.stringify(marker)}, 'wx')); } catch { violations++; }
  await Bun.sleep(0);
  rmSync(${JSON.stringify(marker)}, { force: true });
  release();
}
console.log('violations=' + violations);`;
    const procs = Array.from({ length: 6 }, () => child(root, body));
    const counts = await Promise.all(
      procs.map(async (proc) => {
        const out = await new Response(proc.stdout as ReadableStream<Uint8Array>).text();
        expect(await proc.exited).toBe(0);
        return Number(/violations=(\d+)/.exec(out)?.[1] ?? Number.NaN);
      }),
    );
    expect(counts).toEqual([0, 0, 0, 0, 0, 0]);
  });

  it('releases only a lock it owns', async () => {
    const release = await acquireLock(lock, { waitMs: 1000 });
    rmSync(lock, { recursive: true });
    const other = await acquireLock(lock, { waitMs: 1000 });
    release();
    expect(existsSync(lock)).toBe(true);
    other();
    expect(existsSync(lock)).toBe(false);
  });

  it('takes over a lock older than the stale bound, whoever holds it', async () => {
    mkdirSync(lock, { recursive: true });
    writeFileSync(
      join(lock, 'owner.json'),
      JSON.stringify({ pid: process.pid, host: 'elsewhere', token: 't', acquiredAt: 0 }),
    );
    const release = await acquireLock(lock, { waitMs: 1000 });
    expect(readOwner(lock)?.pid).toBe(process.pid);
    expect(readOwner(lock)?.host).not.toBe('elsewhere');
    release();
  });
});
