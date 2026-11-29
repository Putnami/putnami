/**
 * The agent metrics: success, tokens, iterations and time of a coding agent
 * on each task of the corpus.
 *
 * Each run of a task gets a new workspace rendered from the task's template
 * and installed with the CLI of the tree, then:
 *
 * 1. the harness runs in the workspace, with the prompt on its standard input
 *    and in `DX_BENCH_PROMPT_FILE`, the model in `DX_BENCH_MODEL` and the
 *    usage file in `DX_BENCH_USAGE_FILE`;
 * 2. the checker decides success without a model: the protected files are
 *    unchanged, the task's hidden check and the project's own tests pass
 *    under `putnami test`, and `putnami build` passes.
 *
 * In `cli` mode the CLI of the tree is on the harness's PATH as `putnami`; in
 * `bun` mode no `putnami` is on PATH and the agent guidance the CLI wrote is
 * removed. The checker uses the CLI in both modes: it is the benchmark's, not
 * the agent's.
 */
import { createHash } from 'node:crypto';
import { chmodSync, cpSync, existsSync, mkdirSync, readFileSync, rmSync, statSync, writeFileSync } from 'node:fs';
import { delimiter, join } from 'node:path';
import { CHECK_DIR, CHECK_HARNESS, composePrompt, type Mode, type Task } from './corpus';
import { cliEnv } from './dev';
import { type Host, type Load, type Source, describeHost, describeSource, sampleLoad } from './host';
import { run } from './process';
import { type Summary, summarize } from './stats';
import { NO_USAGE, readUsage, type Tokens, type Usage, type UsageReader } from './usage';
import { type Cli, createWorkspace, PROJECT, pinGoToolchain, writeJson } from './workspace';

/** Where the hidden check and its helper land in the project. */
export const PROJECT_CHECK_DIR = 'test/dx-bench-check';

/** The files and directories of agent guidance `putnami install` writes at the workspace root. */
export const CLI_GUIDANCE = ['AGENTS.md', 'CLAUDE.md', '.agents', '.claude', '.codex'];

/** What runs in a task's workspace in place of the agent. */
export type Agent =
  | { kind: 'harness'; command: string; model: string; label: string; usage: UsageReader }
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
  /** The project files the agent added, changed or removed. */
  filesChanged: number;
  load: Load;
  /** The harness's transcript, when the run kept one. */
  transcript?: string;
}

export interface TaskSummary {
  runs: number;
  successes: number;
  successRate: number;
  wallMs: Summary;
  /** The total tokens of the runs, when every run reported them. */
  tokens: Summary | null;
  iterations: Summary | null;
}

export interface AgentResult {
  kind: 'dx-bench/agent';
  version: 1;
  startedAt: string;
  durationMs: number;
  source: Source;
  host: Host;
  /**
   * The run's settings. `label` is the opaque name the run was given for its
   * harness and model; the result records neither the harness nor the model.
   */
  options: { mode: Mode; runs: number; label: string | null; usage: UsageReader | null; agent: Agent['kind'] };
  loadStart: Load;
  loadEnd: Load;
  successRate: number;
  tasks: Record<string, { title: string; runs: AgentRun[]; summary: TaskSummary }>;
}

export interface AgentOptions {
  root: string;
  cli: Cli;
  archives: ReadonlyMap<string, string>;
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
}

const CLI_STEP_TIMEOUT_MS = 900_000;

export async function runCorpus(options: AgentOptions): Promise<AgentResult> {
  const started = performance.now();
  const startedAt = new Date().toISOString();
  const loadStart = sampleLoad();
  const tasks: AgentResult['tasks'] = {};
  let successes = 0;
  let total = 0;
  for (const task of options.tasks) {
    const runs: AgentRun[] = [];
    for (let index = 1; index <= options.runs; index++) {
      options.log(`${task.id}: run ${index}/${options.runs}`);
      const result = await runTask(options, task, index);
      options.log(`${task.id}: run ${index} ${result.success ? 'succeeded' : `failed (${failedChecks(result)})`}`);
      runs.push(result);
    }
    const summary = summarizeRuns(runs);
    successes += summary.successes;
    total += summary.runs;
    tasks[task.id] = { title: task.title, runs, summary };
  }
  const agent = options.agent;
  return {
    kind: 'dx-bench/agent',
    version: 1,
    startedAt,
    durationMs: Math.round(performance.now() - started),
    source: describeSource(options.root),
    host: describeHost(),
    options: {
      mode: options.mode,
      runs: options.runs,
      label: agent.kind === 'harness' ? agent.label : null,
      usage: agent.kind === 'harness' ? agent.usage : null,
      agent: agent.kind,
    },
    loadStart,
    loadEnd: sampleLoad(),
    successRate: total === 0 ? 0 : round3(successes / total),
    tasks,
  };
}

function failedChecks(run: AgentRun): string {
  return run.checks
    .filter((check) => !check.passed)
    .map((check) => check.name)
    .join(', ');
}

export function summarizeRuns(runs: readonly AgentRun[]): TaskSummary {
  const successes = runs.filter((r) => r.success).length;
  const totals = runs.map((r) => r.tokens?.total);
  const iterations = runs.map((r) => r.iterations);
  return {
    runs: runs.length,
    successes,
    successRate: runs.length === 0 ? 0 : round3(successes / runs.length),
    wallMs: summarize(runs.map((r) => r.wallMs)),
    tokens: totals.every((t): t is number => typeof t === 'number') ? summarize(totals) : null,
    iterations: iterations.every((i): i is number => typeof i === 'number') ? summarize(iterations) : null,
  };
}

async function runTask(options: AgentOptions, task: Task, index: number): Promise<AgentRun> {
  const dir = join(options.workDir, `${task.id}-${index}`);
  rmSync(dir, { recursive: true, force: true });
  const project = await prepareTask(options, task, dir);
  const protectedHashes = hashFiles(project, task.protected);
  const load = sampleLoad();
  try {
    const invoked = await invokeAgent(options, task, dir, project, index);
    const filesChanged = changedFiles(dir);
    const checks = await checkTask(options, task, dir, project, protectedHashes);
    const transcript = options.transcriptDir ? join(options.transcriptDir, `${task.id}-${index}.log`) : undefined;
    if (transcript) {
      mkdirSync(options.transcriptDir as string, { recursive: true });
      writeFileSync(transcript, invoked.output);
    }
    return {
      task: task.id,
      run: index,
      success: checks.every((check) => check.passed),
      checks,
      wallMs: Math.round(invoked.ms),
      exitCode: invoked.exitCode,
      timedOut: invoked.timedOut,
      tokens: invoked.usage.tokens,
      iterations: invoked.usage.iterations,
      filesChanged,
      load,
      ...(transcript ? { transcript } : {}),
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
 * Renders the task's project, declares its framework dependencies, lays its
 * setup files over it, installs the workspace and commits the starting state,
 * so the agent's changes are the diff against that commit.
 */
export async function prepareTask(options: AgentOptions, task: Task, dir: string): Promise<string> {
  const project = createWorkspace({
    root: options.root,
    dir,
    template: join(options.root, 'typescript', 'templates', task.template),
    archives: options.archives,
  });
  addDependencies(project, task.dependencies);
  const setup = join(task.dir, 'setup');
  if (existsSync(setup)) {
    cpSync(setup, project, { recursive: true });
  }
  const install = await run([options.cli.path, 'install'], {
    cwd: dir,
    env: cliEnv(options.cli),
    timeoutMs: CLI_STEP_TIMEOUT_MS,
  });
  if (install.exitCode !== 0) {
    throw new Error(`putnami install for ${task.id} exited ${install.exitCode}:\n${install.output.slice(-4000)}`);
  }
  pinGoToolchain(options.root, dir);
  if (options.mode === 'bun') {
    for (const entry of CLI_GUIDANCE) {
      rmSync(join(dir, entry), { recursive: true, force: true });
    }
  }
  git(dir, ['add', '-A']);
  git(dir, ['commit', '--quiet', '--no-verify', '-m', `start ${task.id}`]);
  return project;
}

/** Adds each framework package to the project's dependencies, resolved from the workspace catalog. */
export function addDependencies(project: string, dependencies: readonly string[]): void {
  if (dependencies.length === 0) {
    return;
  }
  const path = join(project, 'package.json');
  const pkg = JSON.parse(readFileSync(path, 'utf8')) as { dependencies?: Record<string, string> };
  const merged: Record<string, string> = { ...pkg.dependencies };
  for (const name of dependencies) {
    merged[name] = 'catalog:';
  }
  pkg.dependencies = Object.fromEntries(Object.entries(merged).sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0)));
  writeJson(path, pkg);
}

interface Invocation {
  exitCode: number;
  output: string;
  ms: number;
  timedOut: boolean;
  usage: Usage;
}

async function invokeAgent(
  options: AgentOptions,
  task: Task,
  dir: string,
  project: string,
  index: number,
): Promise<Invocation> {
  const agent = options.agent;
  if (agent.kind !== 'harness') {
    const started = performance.now();
    if (agent.kind === 'solution') {
      cpSync(join(task.dir, 'solution'), project, { recursive: true });
    }
    return { exitCode: 0, output: '', ms: performance.now() - started, timedOut: false, usage: NO_USAGE };
  }
  const prompt = composePrompt(task, options.mode);
  const runDir = join(options.workDir, `.run-${task.id}-${index}`);
  mkdirSync(runDir, { recursive: true });
  const promptFile = join(runDir, 'prompt.md');
  const usageFile = join(runDir, 'usage.json');
  writeFileSync(promptFile, prompt);
  const timeoutMs = task.timeoutMinutes * 60_000;
  const env = harnessEnv(options, {
    DX_BENCH_PROMPT_FILE: promptFile,
    DX_BENCH_USAGE_FILE: usageFile,
    DX_BENCH_MODEL: agent.model,
    DX_BENCH_TASK: task.id,
    DX_BENCH_RUN: String(index),
    DX_BENCH_MODE: options.mode,
  });
  const result = await run(['sh', '-c', agent.command], { cwd: dir, env, timeoutMs, stdin: prompt });
  return {
    exitCode: result.exitCode,
    output: result.output,
    ms: result.ms,
    timedOut: result.ms >= timeoutMs,
    usage: readUsage(agent.usage, result.output, usageFile),
  };
}

/** The harness's environment: the CLI of the tree as `putnami` in `cli` mode, no `putnami` at all in `bun` mode. */
function harnessEnv(options: AgentOptions, extra: Record<string, string>): Record<string, string> {
  const env = cliEnv(options.cli, extra);
  if (options.mode === 'cli') {
    const bin = join(options.workDir, '.bin');
    mkdirSync(bin, { recursive: true });
    const shim = join(bin, 'putnami');
    writeFileSync(shim, `#!/bin/sh\nexec '${options.cli.path.replaceAll("'", "'\\''")}' "$@"\n`);
    chmodSync(shim, 0o755);
    env['PATH'] = `${bin}${delimiter}${env['PATH'] ?? ''}`;
  } else {
    env['PATH'] = withoutPutnami(env['PATH'] ?? '');
  }
  return env;
}

/** Drops from a PATH every directory that holds a `putnami` or `putnamiw` executable. */
export function withoutPutnami(path: string): string {
  return path
    .split(delimiter)
    .filter((dir) => dir !== '' && !['putnami', 'putnamiw'].some((name) => isFile(join(dir, name))))
    .join(delimiter);
}

function isFile(path: string): boolean {
  try {
    return statSync(path).isFile();
  } catch {
    return false;
  }
}

/**
 * Decides whether the task succeeded, without a model: every protected file
 * is unchanged, `putnami test` passes with the hidden check copied in and
 * the check has written its marker, and `putnami build` passes.
 */
export async function checkTask(
  options: Pick<AgentOptions, 'cli' | 'corpusDir' | 'root'>,
  task: Task,
  dir: string,
  project: string,
  protectedHashes: ReadonlyMap<string, string | undefined>,
): Promise<Check[]> {
  const checks: Check[] = [];
  const changed = [...protectedHashes].filter(([file, hash]) => hashFile(join(project, file)) !== hash).map(([f]) => f);
  checks.push(
    changed.length === 0
      ? { name: 'protected files unchanged', passed: true }
      : { name: 'protected files unchanged', passed: false, detail: `changed: ${changed.join(', ')}` },
  );

  const checkDir = join(project, PROJECT_CHECK_DIR);
  rmSync(checkDir, { recursive: true, force: true });
  mkdirSync(checkDir, { recursive: true });
  cpSync(join(options.corpusDir, CHECK_DIR, CHECK_HARNESS), join(checkDir, CHECK_HARNESS));
  cpSync(task.check, join(checkDir, `${task.id}.check.test.ts`));

  pinGoToolchain(options.root, dir);
  const env = cliEnv(options.cli);
  const cli = (args: string[]) => run([options.cli.path, ...args], { cwd: dir, env, timeoutMs: CLI_STEP_TIMEOUT_MS });
  const test = await cli(['test', PROJECT, '--no-cache']);
  checks.push(stepCheck('putnami test passes', test.exitCode, test.output));
  const passed = existsSync(join(checkDir, `.passed-${task.id}`));
  checks.push(
    passed
      ? { name: 'hidden check passes', passed }
      : { name: 'hidden check passes', passed, detail: 'not every case of the hidden check passed' },
  );
  const build = await cli(['build', PROJECT, '--no-cache']);
  checks.push(stepCheck('putnami build passes', build.exitCode, build.output));
  return checks;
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

/** The project files the agent added, changed or removed since the starting commit, before any check runs. */
function changedFiles(dir: string): number {
  git(dir, ['add', '-A']);
  const diff = Bun.spawnSync(['git', 'diff', '--cached', '--name-only', 'HEAD', '--', PROJECT], { cwd: dir });
  return diff.stdout
    .toString()
    .split('\n')
    .filter((line) => line !== '').length;
}

function git(dir: string, args: string[]): void {
  const result = Bun.spawnSync(['git', ...args], {
    cwd: dir,
    env: {
      ...process.env,
      GIT_AUTHOR_NAME: 'dx-bench',
      GIT_AUTHOR_EMAIL: 'dx-bench@localhost',
      GIT_COMMITTER_NAME: 'dx-bench',
      GIT_COMMITTER_EMAIL: 'dx-bench@localhost',
    },
  });
  if (result.exitCode !== 0) {
    throw new Error(`git ${args.join(' ')} in ${dir} failed: ${result.stderr.toString()}`);
  }
}

function round3(value: number): number {
  return Math.round(value * 1000) / 1000;
}
