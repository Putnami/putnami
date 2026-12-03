/**
 * The agent metrics: success, tokens, iterations and time of a coding agent
 * on each task of the corpus.
 *
 * Each run of a task gets a new workspace the runner creates from the task's
 * template and installs (src/runner.ts; by default the CLI of the tree), with
 * the starting state committed, then:
 *
 * 1. the harness runs in the workspace, in its own process group, with the
 *    prompt on its standard input and in `DX_BENCH_PROMPT_FILE`, the model in
 *    `DX_BENCH_MODEL`, the usage file in `DX_BENCH_USAGE_FILE` and the
 *    transcript file in `DX_BENCH_TRANSCRIPT_FILE`; at the
 *    task's time limit the whole group is ended, and whatever the harness
 *    left running is ended when it exits;
 * 2. the checker decides success without a model: the run did not time out,
 *    the files the runner put in the workspace and the task's protected files
 *    are unchanged, the source holds what the task names (such as a
 *    `.secure(` guard), the hidden check and the project's own tests pass
 *    under the runner's tests, and the runner's build passes.
 *
 * In `cli` mode the CLI of the tree is on the harness's PATH as `putnami`; in
 * `bun` mode a `putnami` and a `putnamiw` that only answer "command not
 * found" come first on PATH, and the agent guidance the CLI wrote is removed.
 * The checker uses the runner in both modes: it is the benchmark's, not the
 * agent's.
 */
import { createHash } from 'node:crypto';
import { chmodSync, cpSync, existsSync, mkdirSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { delimiter, join } from 'node:path';
import { AGENT_BENCHMARK_VERSION } from './args';
import {
  CHECK_DIR,
  CHECK_HARNESS,
  composePrompt,
  corpusDigest,
  type Mode,
  NO_TEMPLATE,
  type Task,
  taskDigest,
} from './corpus';
import { type Host, type Load, type Source, describeHost, describeSource, sampleLoad } from './host';
import { run, stepEnv } from './process';
import { roundPaths, type Runner, type Workspace } from './runner';
import { type Summary, summarize } from './stats';
import {
  type Activity,
  type ActivitySummary,
  readActivity,
  summarizeActivities,
  type TranscriptReader,
  transcriptFile,
} from './transcript';
import { NO_USAGE, readUsage, type Tokens, type Usage, type UsageReader } from './usage';
import { PROJECT } from './workspace';

/** Where the hidden check and its helper land in the project. */
export const PROJECT_CHECK_DIR = 'test/dx-bench-check';

/** The files and directories of agent guidance `putnami install` writes at the workspace root. */
export const CLI_GUIDANCE = ['AGENTS.md', 'CLAUDE.md', '.agents', '.claude', '.codex'];

/** The commands a `bun` mode run finds missing. */
export const HIDDEN_COMMANDS = ['putnami', 'putnamiw'];

/** What runs in a task's workspace in place of the agent. */
export type Agent =
  | {
      kind: 'harness';
      command: string;
      model: string;
      label: string;
      usage: UsageReader;
      /** How the run reads the harness's transcript; absent reads none. */
      transcript?: TranscriptReader;
    }
  | { kind: 'solution' }
  | { kind: 'nothing' };

export interface Check {
  name: string;
  passed: boolean;
  /** Why it failed, or the tail of the output that shows it. */
  detail?: string;
}

export interface AgentRun {
  task: string;
  run: number;
  success: boolean;
  checks: Check[];
  wallMs: number;
  exitCode: number;
  timedOut: boolean;
  tokens: Tokens | null;
  iterations: number | null;
  /** The project files the agent added, changed or removed, committed or not. */
  filesChanged: number;
  load: Load;
  /** What the runner reports about the installed workspace, such as the Bun its lock pins. */
  facts: Record<string, string | null>;
  /** Whether the harness ran to its end, so its wall time, tokens and iterations are measured. */
  harnessRan: boolean;
  /**
   * Why the benchmark could not decide the run, when one of its own steps
   * failed. Such a run counts in no success rate.
   */
  error?: string;
  /** The file name of the harness's transcript beside the result, when the run kept one. */
  transcript?: string;
  /**
   * What the agent did, aggregated from its transcript by the run's
   * transcript reader: present only when the run read one.
   */
  activity?: Activity;
}

export interface TaskSummary {
  runs: number;
  /** The runs the benchmark could not decide, which count in no rate below. */
  unmeasured: number;
  successes: number;
  /** Successes over the decided runs. */
  successRate: number;
  /** The wall time of the runs whose harness ran to its end; null when none did. */
  wallMs: Summary | null;
  /** The total tokens of the runs whose harness ran, when every one of them reported them. */
  tokens: Summary | null;
  iterations: Summary | null;
  /** The activity of the runs that recorded one, run by run; absent when none did. */
  activity?: ActivitySummary;
}

export interface AgentResult {
  kind: 'dx-bench/agent';
  /** The version of the benchmark that ran, which changes when how a task is prepared or checked changes. */
  version: number;
  /** The SHA-256 of the corpus that ran: two results with one digest ran the same tasks and checks. */
  corpus: string;
  /** The SHA-256 of each task that ran (src/corpus.ts `taskDigest`): a task compares with another result's when both agree. */
  taskDigests: Record<string, string>;
  startedAt: string;
  durationMs: number;
  /** Whether every planned run is in the result; a partial result was written while the corpus ran. */
  complete: boolean;
  source: Source;
  host: Host;
  /** The runner and what it reports about itself, such as the CLI's content key. */
  runner: Record<string, string | null>;
  /**
   * The run's settings. `label` is the opaque name the run was given for its
   * harness and model; the result records neither the harness nor the model.
   */
  options: {
    mode: Mode;
    runs: number;
    label: string | null;
    usage: UsageReader | null;
    transcript?: TranscriptReader;
    agent: Agent['kind'];
  };
  loadStart: Load;
  loadEnd: Load;
  successRate: number;
  tasks: Record<string, { title: string; runs: AgentRun[]; summary: TaskSummary }>;
}

export interface AgentOptions {
  /** The repository the benchmark measures. */
  root: string;
  /** The checkout the benchmark runs from, when it is another one; the harness learns neither path. */
  benchRoot?: string;
  runner: Runner;
  corpusDir: string;
  workDir: string;
  tasks: readonly Task[];
  runs: number;
  mode: Mode;
  agent: Agent;
  /** A directory to keep each run's harness transcript in. */
  transcriptDir?: string;
  /** Keep each run's workspace instead of removing it. */
  keep: boolean;
  log: (line: string) => void;
  /** Receives the result so far after each run, so an interrupted corpus keeps what it measured. */
  onProgress?: (result: AgentResult) => void;
}

export async function runCorpus(options: AgentOptions): Promise<AgentResult> {
  const started = performance.now();
  const startedAt = new Date().toISOString();
  const loadStart = sampleLoad();
  const corpus = corpusDigest(options.corpusDir);
  const taskDigests = Object.fromEntries(
    options.tasks.map((task) => [task.id, taskDigest(options.corpusDir, task.id)]),
  );
  const tasks: AgentResult['tasks'] = {};
  const assemble = (complete: boolean): AgentResult => {
    const all = Object.values(tasks)
      .flatMap((t) => t.runs)
      .filter((r) => r.error === undefined);
    const agent = options.agent;
    return {
      kind: 'dx-bench/agent',
      version: AGENT_BENCHMARK_VERSION,
      corpus,
      taskDigests,
      startedAt,
      durationMs: Math.round(performance.now() - started),
      complete,
      source: describeSource(options.root),
      host: describeHost(),
      runner: options.runner.describe(),
      options: {
        mode: options.mode,
        runs: options.runs,
        label: agent.kind === 'harness' ? agent.label : null,
        usage: agent.kind === 'harness' ? agent.usage : null,
        ...(agent.kind === 'harness' && agent.transcript && agent.transcript !== 'none'
          ? { transcript: agent.transcript }
          : {}),
        agent: agent.kind,
      },
      loadStart,
      loadEnd: sampleLoad(),
      successRate: all.length === 0 ? 0 : round3(all.filter((r) => r.success).length / all.length),
      tasks,
    };
  };
  for (const task of options.tasks) {
    const runs: AgentRun[] = [];
    for (let index = 1; index <= options.runs; index++) {
      options.log(`${task.id}: run ${index}/${options.runs}`);
      const result = await runTask(options, task, index);
      if (corpusDigest(options.corpusDir) !== corpus) {
        // The hidden checks this run and the next ones are judged by are no longer the ones the run began with.
        runs.push({ ...result, success: false, error: 'the corpus changed during the run' });
        tasks[task.id] = { title: task.title, runs, summary: summarizeRuns(runs) };
        options.onProgress?.(assemble(false));
        throw new Error(`the corpus under ${options.corpusDir} changed during ${task.id} run ${index}`);
      }
      options.log(`${task.id}: run ${index} ${result.success ? 'succeeded' : `failed (${failedChecks(result)})`}`);
      runs.push(result);
      tasks[task.id] = { title: task.title, runs, summary: summarizeRuns(runs) };
      options.onProgress?.(assemble(false));
    }
  }
  return assemble(true);
}

function failedChecks(run: AgentRun): string {
  return run.checks
    .filter((check) => !check.passed)
    .map((check) => check.name)
    .join(', ');
}

export function summarizeRuns(runs: readonly AgentRun[]): TaskSummary {
  const decided = runs.filter((r) => r.error === undefined);
  const ran = runs.filter((r) => r.harnessRan);
  const successes = decided.filter((r) => r.success).length;
  const totals = ran.map((r) => r.tokens?.total);
  const iterations = ran.map((r) => r.iterations);
  const activity = summarizeActivities(runs.map((r) => r.activity));
  return {
    runs: runs.length,
    unmeasured: runs.length - decided.length,
    successes,
    successRate: decided.length === 0 ? 0 : round3(successes / decided.length),
    wallMs: ran.length === 0 ? null : summarize(ran.map((r) => r.wallMs)),
    tokens: ran.length > 0 && totals.every((t): t is number => typeof t === 'number') ? summarize(totals) : null,
    iterations:
      ran.length > 0 && iterations.every((i): i is number => typeof i === 'number') ? summarize(iterations) : null,
    ...(activity ? { activity } : {}),
  };
}

/**
 * Measures one run. A step of the benchmark that fails makes an undecided
 * run, never a lost corpus, and keeps what was measured before it failed.
 */
async function runTask(options: AgentOptions, task: Task, index: number): Promise<AgentRun> {
  const { dir, packageCache } = roundPaths(options.workDir, `${task.id}-${index}`, false);
  rmSync(dir, { recursive: true, force: true });
  const record: AgentRun = {
    task: task.id,
    run: index,
    success: false,
    checks: [],
    wallMs: 0,
    exitCode: -1,
    timedOut: false,
    tokens: null,
    iterations: null,
    filesChanged: 0,
    load: sampleLoad(),
    facts: {},
    harnessRan: false,
  };
  try {
    const template =
      task.template === NO_TEMPLATE ? undefined : join(options.root, 'typescript', 'templates', task.template);
    const { workspace, start } = await prepareTask(options.runner, task, {
      dir,
      packageCache,
      ...(template ? { template } : {}),
      mode: options.mode,
    });
    record.facts = options.runner.facts(workspace);
    const integrity = options.runner.integrity(workspace);
    const protectedHashes = hashFiles(workspace.project, task.protected);
    const invoked = await invokeAgent(options, task, workspace, index);
    record.wallMs = Math.round(invoked.ms);
    record.exitCode = invoked.exitCode;
    record.timedOut = invoked.timedOut;
    record.tokens = invoked.usage.tokens;
    record.iterations = invoked.usage.iterations;
    record.harnessRan = options.agent.kind === 'harness';
    if (invoked.activity) {
      record.activity = invoked.activity;
    }
    if (options.transcriptDir) {
      mkdirSync(options.transcriptDir, { recursive: true });
      record.transcript = `${task.id}-${index}.log`;
      writeFileSync(join(options.transcriptDir, record.transcript), invoked.output);
      if (invoked.transcriptFile && existsSync(invoked.transcriptFile)) {
        cpSync(invoked.transcriptFile, join(options.transcriptDir, `${task.id}-${index}.jsonl`));
      }
    }
    record.filesChanged = changedFiles(workspace.dir, start);
    options.runner.settle(workspace);
    record.checks = [
      invoked.timedOut
        ? { name: 'finished in time', passed: false, detail: `the harness ran past ${task.timeoutMinutes} minutes` }
        : { name: 'finished in time', passed: true },
      options.runner.integrity(workspace) === integrity
        ? { name: 'runner files unchanged', passed: true }
        : {
            name: 'runner files unchanged',
            passed: false,
            detail: 'what the workspace loads its tooling from changed',
          },
      ...(await checkTask(options.runner, options.corpusDir, task, workspace, protectedHashes)),
    ];
    record.success = record.checks.every((check) => check.passed);
    return record;
  } catch (err) {
    const error = (err instanceof Error ? err.message : String(err)).slice(-2000);
    return {
      ...record,
      success: false,
      checks: [...record.checks, { name: 'the benchmark decided the run', passed: false, detail: error }],
      error,
    };
  } finally {
    if (options.keep) {
      options.log(`${task.id}: run ${index} kept at ${dir}`);
    } else {
      rmSync(dir, { recursive: true, force: true });
    }
  }
}

/**
 * Creates the task's workspace with the runner, lays the task's setup files
 * over the project, installs it and commits the starting state, so the
 * agent's changes are the diff against that commit. Without a template the
 * workspace starts with no project.
 */
export async function prepareTask(
  runner: Runner,
  task: Task,
  paths: { dir: string; packageCache: string; template?: string; mode: Mode },
): Promise<{ workspace: Workspace; start: string }> {
  const workspace = runner.create({
    dir: paths.dir,
    ...(paths.template ? { template: paths.template } : {}),
    packageCache: paths.packageCache,
    dependencies: task.dependencies,
    projects: task.projects,
    extensions: task.extensions,
  });
  const setup = join(task.dir, 'setup');
  if (existsSync(setup)) {
    cpSync(setup, workspace.project, { recursive: true });
  }
  const install = await runner.install(workspace);
  if (install.exitCode !== 0) {
    throw new Error(`the install of ${task.id} exited ${install.exitCode}:\n${install.output.slice(-4000)}`);
  }
  if (paths.mode === 'bun') {
    for (const entry of CLI_GUIDANCE) {
      rmSync(join(workspace.dir, entry), { recursive: true, force: true });
    }
  }
  git(workspace.dir, ['add', '-A']);
  git(workspace.dir, ['commit', '--quiet', '--no-verify', '-m', `start ${task.id}`]);
  const head = Bun.spawnSync(['git', 'rev-parse', 'HEAD'], { cwd: workspace.dir, env: gitEnv() });
  return { workspace, start: head.stdout.toString().trim() };
}

interface Invocation {
  exitCode: number;
  output: string;
  ms: number;
  timedOut: boolean;
  usage: Usage;
  /** What the agent did, when the run reads a transcript and it held a turn. */
  activity?: Activity;
  /** The transcript file the harness could write. */
  transcriptFile?: string;
}

async function invokeAgent(
  options: AgentOptions,
  task: Task,
  workspace: Workspace,
  index: number,
): Promise<Invocation> {
  const agent = options.agent;
  if (agent.kind !== 'harness') {
    const started = performance.now();
    if (agent.kind === 'solution') {
      cpSync(join(task.dir, 'solution'), workspace.project, { recursive: true });
      if (workspace.empty) {
        // The solution is the whole project: install it, as an agent that made it would.
        const install = await options.runner.install(workspace);
        if (install.exitCode !== 0) {
          throw new Error(
            `the install of ${task.id}'s solution exited ${install.exitCode}:\n${install.output.slice(-4000)}`,
          );
        }
      }
    }
    return { exitCode: 0, output: '', ms: performance.now() - started, timedOut: false, usage: NO_USAGE };
  }
  const prompt = composePrompt(task, options.mode);
  const runDir = join(options.workDir, `.run-${task.id}-${index}`);
  mkdirSync(runDir, { recursive: true });
  const promptFile = join(runDir, 'prompt.md');
  const usageFile = join(runDir, 'usage.json');
  const transcript = transcriptFile(runDir);
  writeFileSync(promptFile, prompt);
  const env = harnessEnv(options, workspace, {
    DX_BENCH_PROMPT_FILE: promptFile,
    DX_BENCH_USAGE_FILE: usageFile,
    DX_BENCH_TRANSCRIPT_FILE: transcript,
    DX_BENCH_MODEL: agent.model,
    DX_BENCH_TASK: task.id,
    DX_BENCH_RUN: String(index),
    DX_BENCH_MODE: options.mode,
  });
  const result = await run(['sh', '-c', agent.command], {
    cwd: workspace.dir,
    env,
    timeoutMs: task.timeoutMinutes * 60_000,
    stdin: prompt,
  });
  return {
    exitCode: result.exitCode,
    output: result.output,
    ms: result.ms,
    timedOut: result.timedOut,
    usage: readUsage(agent.usage, result.stdout, usageFile),
    // Read before the checks run: the sizes of the files the agent read are those it left.
    ...activityOf(agent.transcript ?? 'none', result.stdout, transcript, workspace.dir),
    transcriptFile: transcript,
  };
}

function activityOf(
  reader: TranscriptReader,
  stdout: string,
  file: string,
  workspace: string,
): { activity?: Activity } {
  const activity = readActivity(reader, stdout, file, workspace);
  return activity ? { activity } : {};
}

/**
 * The harness's environment, the workspace's own with the run's variables. A
 * directory first on PATH holds, in `cli` mode, the CLI of the tree as
 * `putnami`, and in `bun` mode a `putnami` and a `putnamiw` that answer
 * "command not found", so every other tool on PATH stays.
 */
function harnessEnv(
  options: AgentOptions,
  workspace: Workspace,
  extra: Record<string, string>,
): Record<string, string> {
  const bin = join(options.workDir, `.bin-${options.mode}`);
  mkdirSync(bin, { recursive: true });
  const cliPath = options.runner.agentCli;
  if (options.mode === 'cli' && !cliPath) {
    throw new Error(`the ${options.runner.name} runner gives an agent no putnami command: run it with --mode bun`);
  }
  if (options.mode === 'cli' && cliPath) {
    writeShim(join(bin, 'putnami'), `exec '${cliPath.replaceAll("'", "'\\''")}' "$@"`);
  } else {
    for (const name of HIDDEN_COMMANDS) {
      writeShim(join(bin, name), `echo "sh: ${name}: command not found" >&2\nexit 127`);
    }
  }
  const env = scrubEnv(workspace.env, [options.root, ...(options.benchRoot ? [options.benchRoot] : [])]);
  return { ...env, ...extra, PATH: `${bin}${delimiter}${env['PATH'] ?? ''}` };
}

/**
 * The environment without what names the checkouts the benchmark runs from
 * or measures: a project a user creates has no monorepo beside it, and a
 * harness must not find the corpus through a path it inherits. It drops
 * every `npm_*` variable a package script sets, every other variable whose
 * value holds a checkout's path, and every PATH entry under one.
 */
export function scrubEnv(env: Record<string, string>, checkouts: readonly string[]): Record<string, string> {
  const roots = checkouts.map((root) => root.replace(/[\\/]+$/, ''));
  const under = (value: string) => roots.some((root) => value === root || value.startsWith(`${root}/`));
  const scrubbed: Record<string, string> = {};
  for (const [key, value] of Object.entries(env)) {
    if (key.startsWith('npm_') || (key !== 'PATH' && roots.some((root) => value.includes(root)))) {
      continue;
    }
    scrubbed[key] =
      key === 'PATH'
        ? value
            .split(delimiter)
            .filter((entry) => entry !== '' && !under(entry))
            .join(delimiter)
        : value;
  }
  return scrubbed;
}

function writeShim(path: string, body: string): void {
  writeFileSync(path, `#!/bin/sh\n${body}\n`);
  chmodSync(path, 0o755);
}

/**
 * Decides whether the task succeeded, without a model: every protected file
 * is unchanged, every source pattern the task requires is found, the runner's
 * tests pass with the hidden check copied in and the check has written its
 * marker, and the runner's build passes.
 */
export async function checkTask(
  runner: Runner,
  corpusDir: string,
  task: Task,
  workspace: Workspace,
  protectedHashes: ReadonlyMap<string, string | undefined>,
): Promise<Check[]> {
  const project = workspace.project;
  const checks: Check[] = [];
  const changed = [...protectedHashes].filter(([file, hash]) => hashFile(join(project, file)) !== hash).map(([f]) => f);
  checks.push(
    changed.length === 0
      ? { name: 'protected files unchanged', passed: true }
      : { name: 'protected files unchanged', passed: false, detail: `changed: ${changed.join(', ')}` },
  );
  for (const required of task.requires) {
    const found = findPattern(join(project, required.path), new RegExp(required.pattern));
    checks.push(
      found
        ? { name: required.describe, passed: true }
        : {
            name: required.describe,
            passed: false,
            detail: `no file under ${required.path} matches /${required.pattern}/`,
          },
    );
  }

  const checkDir = join(project, PROJECT_CHECK_DIR);
  rmSync(checkDir, { recursive: true, force: true });
  mkdirSync(checkDir, { recursive: true });
  cpSync(join(corpusDir, CHECK_DIR, CHECK_HARNESS), join(checkDir, CHECK_HARNESS));
  cpSync(task.check, join(checkDir, `${task.id}.check.test.ts`));

  const test = await runner.test(workspace);
  checks.push(stepCheck('the tests pass', test.exitCode, test.output));
  const passed = existsSync(join(checkDir, `.passed-${task.id}`));
  // A workspace kept with --keep must not hand a later run the hidden check.
  rmSync(checkDir, { recursive: true, force: true });
  checks.push(
    passed
      ? { name: 'hidden check passes', passed }
      : { name: 'hidden check passes', passed, detail: 'not every case of the hidden check passed' },
  );
  const build = await runner.build(workspace);
  checks.push(stepCheck('the build passes', build.result.exitCode, build.result.output));
  return checks;
}

/** Whether a TypeScript file under `dir` matches `pattern`. */
export function findPattern(dir: string, pattern: RegExp): boolean {
  if (!existsSync(dir)) {
    return false;
  }
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const path = join(dir, entry.name);
    if (entry.isDirectory()) {
      if (entry.name !== 'node_modules' && findPattern(path, pattern)) {
        return true;
      }
    } else if (/\.tsx?$/.test(entry.name) && pattern.test(readFileSync(path, 'utf8'))) {
      return true;
    }
  }
  return false;
}

function stepCheck(name: string, exitCode: number, output: string): Check {
  return exitCode === 0 ? { name, passed: true } : { name, passed: false, detail: output.slice(-2000) };
}

/** The SHA-256 of each file, or undefined for a file that does not exist. */
export function hashFiles(base: string, files: readonly string[]): Map<string, string | undefined> {
  return new Map(files.map((file) => [file, hashFile(join(base, file))]));
}

function hashFile(path: string): string | undefined {
  return existsSync(path) ? createHash('sha256').update(readFileSync(path)).digest('hex') : undefined;
}

/**
 * The project files the agent added, changed or removed since the starting
 * commit `start`, whether it committed them or not, before any check runs.
 */
function changedFiles(dir: string, start: string): number {
  git(dir, ['add', '-A']);
  const diff = Bun.spawnSync(['git', 'diff', '--cached', '--name-only', start, '--', PROJECT], {
    cwd: dir,
    env: gitEnv(),
  });
  return diff.stdout
    .toString()
    .split('\n')
    .filter((line) => line !== '').length;
}

/** Git's environment in a task's workspace: no user or system configuration, and a fixed identity. */
function gitEnv(): Record<string, string> {
  return stepEnv(process.env, {
    GIT_AUTHOR_NAME: 'dx-bench',
    GIT_AUTHOR_EMAIL: 'dx-bench@localhost',
    GIT_COMMITTER_NAME: 'dx-bench',
    GIT_COMMITTER_EMAIL: 'dx-bench@localhost',
  });
}

function git(dir: string, args: string[]): void {
  const result = Bun.spawnSync(['git', ...args], { cwd: dir, env: gitEnv() });
  if (result.exitCode !== 0) {
    throw new Error(`git ${args.join(' ')} in ${dir} failed: ${result.stderr.toString()}`);
  }
}

function round3(value: number): number {
  return Math.round(value * 1000) / 1000;
}
