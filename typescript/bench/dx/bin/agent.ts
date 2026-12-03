/**
 * Runs the agent corpus for one harness, one model and a run count, and writes
 * success, tokens, iterations and time per task as one JSON result.
 *
 *   bun run typescript/bench/dx/bin/agent.ts --harness '<command>' --model <model> --label <name>
 *        [--runs 3] [--tasks <id>,<id>] [--mode cli|bun] [--usage file|result-json] [--transcript none|jsonl] [--keep] [--runner cli] [--root <checkout>] [--out <file>]
 *
 *   bun run typescript/bench/dx/bin/agent.ts --self-check [--tasks <id>,<id>]
 *
 * The harness is a shell command run in each task's workspace. It gets the
 * prompt on its standard input and in $DX_BENCH_PROMPT_FILE, the model in
 * $DX_BENCH_MODEL, and reports its usage as --usage says (src/usage.ts).
 * --transcript names how the run reads what the agent did from its transcript
 * (src/transcript.ts), which the result keeps as an aggregated activity. The
 * harness and the model are run-time parameters: nothing here names one, and
 * the result records neither, only the opaque --label the run was given.
 *
 * --root runs the corpus of this benchmark against another checkout of this
 * repository, such as a worktree of main: its CLI, extensions, framework and
 * templates.
 *
 * --self-check needs neither: it proves each checker accepts the task's
 * reference solution and refuses the unsolved task, and exits 1 otherwise.
 *
 * Agent runs are on demand, never in CI.
 */
import { mkdirSync, mkdtempSync, realpathSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, resolve } from 'node:path';
import { parseArgs } from 'node:util';
import { type Agent, type AgentOptions, runCorpus } from '../src/agent';
import { AGENT_BENCHMARK_VERSION, findWorkspaceRoot, positiveInteger, timestamp } from '../src/args';
import { loadCorpus, type Mode, NO_TEMPLATE, snapshotCorpus, type Task } from '../src/corpus';
import { cleanUpOnInterrupt, killLiveGroups } from '../src/process';
import { openRunner } from '../src/runner';
import { activityLines, TRANSCRIPT_READERS, type TranscriptReader } from '../src/transcript';
import { USAGE_READERS, type UsageReader } from '../src/usage';

const { values } = parseArgs({
  options: {
    harness: { type: 'string' },
    model: { type: 'string' },
    label: { type: 'string' },
    runs: { type: 'string', default: '3' },
    tasks: { type: 'string' },
    mode: { type: 'string', default: 'cli' },
    usage: { type: 'string', default: 'file' },
    transcript: { type: 'string', default: 'none' },
    'self-check': { type: 'boolean', default: false },
    keep: { type: 'boolean', default: false },
    out: { type: 'string' },
    root: { type: 'string' },
    runner: { type: 'string', default: 'cli' },
  },
  strict: true,
});

const benchRoot = findWorkspaceRoot(import.meta.dir);
const root = values.root ? findWorkspaceRoot(resolve(values.root)) : benchRoot;
const liveCorpus = join(import.meta.dir, '..', 'fixtures', 'corpus');
const corpus = loadCorpus(liveCorpus);
const ids = values.tasks?.split(',').map((id) => id.trim());
const selected = ids
  ? ids.map((id) => {
      const task = corpus.find((t) => t.id === id);
      if (!task) {
        throw new Error(`unknown task ${id}: the corpus holds ${corpus.map((t) => t.id).join(', ')}`);
      }
      return task;
    })
  : corpus;
const mode = values.mode as Mode;
if (mode !== 'cli' && mode !== 'bun') {
  throw new Error(`--mode is cli or bun, not ${values.mode}`);
}
const empty = selected.filter((task) => task.template === NO_TEMPLATE).map((task) => task.id);
if (mode === 'bun' && empty.length > 0) {
  // Without the CLI and its guidance, nothing tells the agent how the checker's runner finds and provisions a project.
  throw new Error(`${empty.join(', ')} start with no project and run only in cli mode: pass --tasks without them`);
}
const selfCheck = values['self-check'];
let agent: Agent | undefined;
if (!selfCheck) {
  if (!values.harness || !values.model || !values.label) {
    throw new Error('--harness, --model and --label are required, or --self-check');
  }
  if (!USAGE_READERS.includes(values.usage as UsageReader)) {
    throw new Error(`--usage is one of ${USAGE_READERS.join(', ')}, not ${values.usage}`);
  }
  if (!TRANSCRIPT_READERS.includes(values.transcript as TranscriptReader)) {
    throw new Error(`--transcript is one of ${TRANSCRIPT_READERS.join(', ')}, not ${values.transcript}`);
  }
  agent = {
    kind: 'harness',
    command: values.harness,
    model: values.model,
    label: values.label,
    usage: values.usage as UsageReader,
    transcript: values.transcript as TranscriptReader,
  };
}
const runs = selfCheck ? 1 : positiveInteger('--runs', values.runs);
const stamp = timestamp();
const out = resolve(
  values.out ?? join(benchRoot, '.putnami', 'dx-bench', `${selfCheck ? 'self-check' : 'agent'}-${stamp}.json`),
);

// The real path: a harness started in a workspace sees it, so its transcript names files under it.
const workDir = realpathSync(mkdtempSync(join(tmpdir(), 'putnami-dx-agent-')));
const corpusRoot = mkdtempSync(join(tmpdir(), 'putnami-dx-corpus-'));
cleanUpOnInterrupt(() => {
  rmSync(corpusRoot, { recursive: true, force: true });
  if (!values.keep) {
    rmSync(workDir, { recursive: true, force: true });
  }
});
try {
  const log = (line: string) => process.stderr.write(`${line}\n`);
  // The run judges every task with a snapshot of the corpus whose digest each
  // run checks. It lies outside the run's directory and holds the reference
  // solutions only for a self-check, which has no harness. The harness is not
  // sandboxed: it can still read the snapshot's hidden checks by their path.
  const corpusDir = join(corpusRoot, 'corpus');
  snapshotCorpus(liveCorpus, corpusDir, selfCheck);
  const snapshot = loadCorpus(corpusDir, { solutions: selfCheck });
  const tasks = selected.map((task) => snapshot.find((t) => t.id === task.id) as Task);
  const runner = openRunner(values.runner, root, workDir, log);
  const base: Omit<AgentOptions, 'agent'> = {
    root,
    benchRoot,
    runner,
    corpusDir,
    workDir,
    tasks,
    runs,
    mode,
    keep: values.keep,
    log,
    ...(selfCheck ? {} : { transcriptDir: transcriptDir(out) }),
  };
  mkdirSync(dirname(out), { recursive: true });
  if (agent) {
    const write = (partial: unknown) => writeFileSync(out, `${JSON.stringify(partial, null, 2)}\n`);
    const result = await runCorpus({ ...base, agent, onProgress: write });
    write(result);
    for (const [id, { summary }] of Object.entries(result.tasks)) {
      const tokens = summary.tokens ? `${summary.tokens.median} tokens` : 'tokens unknown';
      const turns = summary.iterations ? `${summary.iterations.median} iterations` : 'iterations unknown';
      const wall = summary.wallMs ? `${summary.wallMs.median} ms` : 'time unknown';
      const unmeasured = summary.unmeasured > 0 ? ` (${summary.unmeasured} undecided)` : '';
      process.stdout.write(
        `${id}: ${summary.successes}/${summary.runs - summary.unmeasured} succeeded${unmeasured}, ${tokens}, ${turns}, ${wall}\n`,
      );
      for (const line of activityLines(summary.activity)) {
        process.stdout.write(`  ${line}\n`);
      }
    }
    process.stdout.write(`success rate ${result.successRate}; result: ${out}\n`);
  } else {
    const solved = await runCorpus({ ...base, agent: { kind: 'solution' } });
    const unsolved = await runCorpus({ ...base, agent: { kind: 'nothing' } });
    const verdicts = tasks.map((task) => {
      // A run the benchmark could not measure proves nothing either way.
      const measured = (result: typeof solved) =>
        result.tasks[task.id]?.runs.every((r) => r.error === undefined) ?? false;
      const accepts = measured(solved) && solved.tasks[task.id]?.summary.successes === 1;
      const refuses = measured(unsolved) && unsolved.tasks[task.id]?.summary.successes === 0;
      return { task: task.id, acceptsSolution: accepts, refusesUnsolved: refuses };
    });
    writeFileSync(
      out,
      `${JSON.stringify({ kind: 'dx-bench/self-check', version: AGENT_BENCHMARK_VERSION, verdicts, solved, unsolved }, null, 2)}\n`,
    );
    for (const v of verdicts) {
      process.stdout.write(
        `${v.task}: accepts its solution ${v.acceptsSolution}, refuses the unsolved task ${v.refusesUnsolved}\n`,
      );
    }
    process.stdout.write(`result: ${out}\n`);
    if (verdicts.some((v) => !v.acceptsSolution || !v.refusesUnsolved)) {
      process.exitCode = 1;
    }
  }
} finally {
  killLiveGroups();
  rmSync(corpusRoot, { recursive: true, force: true });
  if (values.keep) {
    process.stderr.write(`workspaces kept under ${workDir}\n`);
  } else {
    rmSync(workDir, { recursive: true, force: true });
  }
}

/** Where a result's transcripts go: beside it, in a directory named after it. */
function transcriptDir(result: string): string {
  return `${result.replace(/\.json$/, '')}.transcripts`;
}
