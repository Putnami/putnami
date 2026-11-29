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
 *    `DX_BENCH_MODEL` and the usage file in `DX_BENCH_USAGE_FILE`; at the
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
import { BENCHMARK_VERSION } from './args';
import { CHECK_DIR, CHECK_HARNESS, composePrompt, corpusDigest, type Mode, type Task } from './corpus';
import { type Host, type Load, type Source, describeHost, describeSource, sampleLoad } from './host';
import { run, stepEnv } from './process';
import { roundPaths, type Runner, type Workspace } from './runner';
import { type Summary, summarize } from './stats';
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
  /** Why the run could not be measured, when a step of the benchmark itself failed. */
  error?: string;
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
  /** The version of the benchmark that ran, which changes when how a task is prepared or checked changes. */
  version: number;
  /** The SHA-256 of the corpus that ran: two results with one digest ran the same tasks and checks. */
  corpus: string;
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
  options: { mode: Mode; runs: number; label: string | null; usage: UsageReader | null; agent: Agent['kind'] };
  loadStart: Load;
  loadEnd: Load;
  successRate: number;
  tasks: Record<string, { title: string; runs: AgentRun[]; summary: TaskSummary }>;
}

export interface AgentOptions {
  /** The repository the benchmark measures. */
  root: string;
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
  const tasks: AgentResult['tasks'] = {};
  const assemble = (complete: boolean): AgentResult => {
    const all = Object.values(tasks).flatMap((t) => t.runs);
    const agent = options.agent;
    return {
      kind: 'dx-bench/agent',
      version: BENCHMARK_VERSION,
      corpus,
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

/** Measures one run; a step of the benchmark that fails makes a failed run, never a lost corpus. */
async function runTask(options: AgentOptions, task: Task, index: number): Promise<AgentRun> {
  const { dir, packageCache } = roundPaths(options.workDir, `${task.id}-${index}`, false);
  rmSync(dir, { recursive: true, force: true });
  const load = sampleLoad();
  try {
    const template = join(options.root, 'typescript', 'templates', task.template);
    const workspace = await prepareTask(options.runner, task, { dir, packageCache, template, mode: options.mode });
    const integrity = options.runner.integrity(workspace);
    const protectedHashes = hashFiles(workspace.project, task.protected);
    const invoked = await invokeAgent(options, task, workspace, index);
    const filesChanged = changedFiles(workspace.dir);
    const checks = [
      invoked.timedOut
        ? { name: 'finished in time', passed: false, detail: `the harness ran past ${task.timeoutMinutes} minutes` }
        : { name: 'finished in time', passed: true },
      options.runner.integrity(workspace) === integrity
        ? { name: 'runner files unchanged', passed: true }
        : {
            name: 'runner files unchanged',
            passed: false,
            detail: 'the files the runner put in the workspace changed',
          },
      ...(await checkTask(options.runner, options.corpusDir, task, workspace, protectedHashes)),
    ];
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
  } catch (err) {
    const error = err instanceof Error ? err.message : String(err);
    return {
      task: task.id,
      run: index,
      success: false,
      checks: [{ name: 'the benchmark measured the run', passed: false, detail: error.slice(-2000) }],
      wallMs: 0,
      exitCode: -1,
      timedOut: false,
      tokens: null,
      iterations: null,
      filesChanged: 0,
      load,
      error: error.slice(-2000),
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
 * agent's changes are the diff against that commit.
 */
export async function prepareTask(
  runner: Runner,
  task: Task,
  paths: { dir: string; packageCache: string; template: string; mode: Mode },
): Promise<Workspace> {
  const workspace = runner.create({
    dir: paths.dir,
    template: paths.template,
    packageCache: paths.packageCache,
    dependencies: task.dependencies,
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
  return workspace;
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
  workspace: Workspace,
  index: number,
): Promise<Invocation> {
  const agent = options.agent;
  if (agent.kind !== 'harness') {
    const started = performance.now();
    if (agent.kind === 'solution') {
      cpSync(join(task.dir, 'solution'), workspace.project, { recursive: true });
    }
    return { exitCode: 0, output: '', ms: performance.now() - started, timedOut: false, usage: NO_USAGE };
  }
  const prompt = composePrompt(task, options.mode);
  const runDir = join(options.workDir, `.run-${task.id}-${index}`);
  mkdirSync(runDir, { recursive: true });
  const promptFile = join(runDir, 'prompt.md');
  const usageFile = join(runDir, 'usage.json');
  writeFileSync(promptFile, prompt);
  const env = harnessEnv(options, workspace, {
    DX_BENCH_PROMPT_FILE: promptFile,
    DX_BENCH_USAGE_FILE: usageFile,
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
  };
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
  if (options.mode === 'cli' && cliPath) {
    writeShim(join(bin, 'putnami'), `exec '${cliPath.replaceAll("'", "'\\''")}' "$@"`);
  } else {
    for (const name of HIDDEN_COMMANDS) {
      writeShim(join(bin, name), `echo "sh: ${name}: command not found" >&2\nexit 127`);
    }
  }
  return { ...workspace.env, ...extra, PATH: `${bin}${delimiter}${workspace.env['PATH'] ?? ''}` };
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

/** The project files the agent added, changed or removed since the starting commit, before any check runs. */
function changedFiles(dir: string): number {
  git(dir, ['add', '-A']);
  const diff = Bun.spawnSync(['git', 'diff', '--cached', '--name-only', 'HEAD', '--', PROJECT], {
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
