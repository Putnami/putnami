/**
 * Runs the dev metrics on the TypeScript templates and writes one JSON result.
 *
 *   bun run typescript/dx-bench/bin/dev.ts [--rounds 3] [--templates typescript-server,typescript-web|none]
 *                                          [--iterations client-add-field|none] [--cold-install] [--runner cli]
 *                                          [--root <checkout>] [--out <file>]
 *
 * --iterations times a change across projects until the project builds
 * (DEV_ITERATIONS in src/dev.ts); none by default. `none` skips the
 * templates or the iterations.
 *
 * --root measures another checkout of this repository, such as a worktree of
 * main, with this benchmark: its CLI, its extensions, its framework and its
 * templates. The result lands in .putnami/dx-bench/ at the workspace root
 * unless --out names a file. Timings depend on the machine and its load: compare two runs
 * of one host only, and read the load the result records.
 */
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { parseArgs } from 'node:util';
import { DEV_ITERATIONS, DEV_METRICS, DEV_TEMPLATES, ITERATION_METRICS, measureDev } from '../src/dev';
import { cleanUpOnInterrupt, killLiveGroups } from '../src/process';
import { openRunner } from '../src/runner';
import { findWorkspaceRoot, positiveInteger, timestamp } from '../src/args';

const { values } = parseArgs({
  options: {
    rounds: { type: 'string', default: '3' },
    templates: { type: 'string' },
    iterations: { type: 'string', default: 'none' },
    'cold-install': { type: 'boolean', default: false },
    out: { type: 'string' },
    root: { type: 'string' },
    runner: { type: 'string', default: 'cli' },
  },
  strict: true,
});

const benchRoot = findWorkspaceRoot(import.meta.dir);
const root = values.root ? findWorkspaceRoot(resolve(values.root)) : benchRoot;
const rounds = positiveInteger('--rounds', values.rounds);
const list = (value: string) => (value === 'none' ? [] : value.split(',').map((name) => name.trim()));
const names = values.templates === undefined ? DEV_TEMPLATES.map((t) => t.name) : list(values.templates);
const templates = names.map((name) => {
  const template = DEV_TEMPLATES.find((t) => t.name === name);
  if (!template) {
    throw new Error(`unknown template ${name}: the dev metrics know ${DEV_TEMPLATES.map((t) => t.name).join(', ')}`);
  }
  return template;
});
const iterations = list(values.iterations).map((name) => {
  const iteration = DEV_ITERATIONS.find((i) => i.name === name);
  if (!iteration) {
    throw new Error(`unknown iteration ${name}: the dev metrics know ${DEV_ITERATIONS.map((i) => i.name).join(', ')}`);
  }
  return iteration;
});
const out = resolve(values.out ?? join(benchRoot, '.putnami', 'dx-bench', `dev-${timestamp()}.json`));

const workDir = mkdtempSync(join(tmpdir(), 'putnami-dx-bench-'));
cleanUpOnInterrupt(() => rmSync(workDir, { recursive: true, force: true }));
try {
  const log = (line: string) => process.stderr.write(`${line}\n`);
  const runner = openRunner(values.runner, root, workDir, log);
  const result = await measureDev({
    root,
    runner,
    workDir,
    templates,
    iterations,
    corpusDir: join(import.meta.dir, '..', 'fixtures', 'corpus'),
    rounds,
    coldInstall: values['cold-install'],
    log,
  });
  mkdirSync(dirname(out), { recursive: true });
  writeFileSync(out, `${JSON.stringify(result, null, 2)}\n`);
  for (const [name, { summary }] of Object.entries(result.templates)) {
    const cells = DEV_METRICS.map((metric) => `${metric} ${summary[metric].median} ms`);
    process.stdout.write(`${name}: ${cells.join(', ')}\n`);
  }
  for (const [name, { summary }] of Object.entries(result.iterations ?? {})) {
    const cells = ITERATION_METRICS.map(
      (metric) => `${metric} ${summary[metric].median}${metric === 'builds' ? '' : ' ms'}`,
    );
    process.stdout.write(`${name}: ${cells.join(', ')}\n`);
  }
  process.stdout.write(`load ratio ${result.loadStart.ratio} → ${result.loadEnd.ratio}; result: ${out}\n`);
} finally {
  killLiveGroups();
  rmSync(workDir, { recursive: true, force: true });
}
