/**
 * The dev metrics: what a developer waits for on a new project.
 *
 * Each round creates a new workspace from the template with the runner
 * (src/runner.ts; by default the CLI of the tree) and times:
 *
 * - install: the runner's install, for the CLI `putnami install`, which
 *   installs the extensions and the dependencies;
 * - coldStart: the runner's dev server until the project's first page
 *   answers 200;
 * - rebuild: an edit of a source file while it serves, until the page
 *   answers with the edit;
 * - build: the runner's production build, for the CLI `putnami build --no-cache`;
 * - typecheck: the type-check of that build, for the CLI its `build~types` task.
 *
 * A first round warms the caches the runner keeps across workspaces (for the
 * CLI, the source extensions' runtime and the package cache) and is not
 * reported.
 *
 * An iteration (DEV_ITERATIONS) times a change across projects instead: each
 * round prepares the workspace of an agent corpus task, as an agent run does,
 * builds it once, lays the source files of the task's reference solution over
 * the project, and runs the developer's build until it passes:
 *
 * - edit: from the edit to the first build that passes, its type-check
 *   included;
 * - builds: how many builds that took. For the client task, a build after a
 *   change to the provider's contract first refreshes the committed contract
 *   and stops on its drift, and the next one regenerates the client and
 *   type-checks the consumer against it;
 * - refresh: the time of the builds that stopped on the drift of a generated
 *   output before the one that passed. A build that fails for another reason
 *   fails the round.
 */
import { cpSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { prepareTask } from './agent';
import { DEV_BENCHMARK_VERSION } from './args';
import { loadTask } from './corpus';
import { type Host, type Load, type Source, describeHost, describeSource, sampleLoad } from './host';
import { type RunResult, waitUntil } from './process';
import { roundPaths, type Runner, type Workspace } from './runner';
import { type Summary, summarize } from './stats';
import { DRIFT } from './transcript';

/** A template the dev metrics measure: where its first page is and which edit a rebuild makes. */
export interface DevTemplate {
  /** The directory name under typescript/templates. */
  name: string;
  /** The path of the page that cold start and rebuild request. */
  path: string;
  /** The project file the rebuild edits, the text it replaces and the text it writes in its place. */
  edit: { file: string; from: string; to: string };
}

export const DEV_TEMPLATES: readonly DevTemplate[] = [
  {
    name: 'typescript-server',
    path: '/',
    edit: { file: 'src/api/get.ts', from: 'Hello, ', to: 'Rebuilt, ' },
  },
  {
    name: 'typescript-web',
    path: '/',
    edit: { file: 'src/app/page.tsx', from: 'Welcome to Putnami', to: 'Rebuilt by the bench' },
  },
];

/** A change across projects the dev metrics time until the project builds: a task of the agent corpus. */
export interface DevIteration {
  /** The name `--iterations` selects it by, and the key of its result. */
  name: string;
  /** The agent corpus task whose starting state and reference solution the iteration uses. */
  task: string;
  /** The directories of the solution, relative to it, the edit lays over the project: the developer's sources, not what a build writes. */
  edit: readonly string[];
}

export const DEV_ITERATIONS: readonly DevIteration[] = [
  { name: 'client-add-field', task: 'client-add-field', edit: ['src'] },
];

export const ITERATION_METRICS = ['edit', 'builds', 'refresh'] as const;
export type IterationMetric = (typeof ITERATION_METRICS)[number];

/** One measured round of one iteration. */
export interface IterationRound {
  metrics: Record<IterationMetric, number>;
  load: Load;
  facts: Record<string, string | null>;
}

/** The most builds an iteration runs before it fails: one more than a contract refresh and a regeneration need. */
export const MAX_ITERATION_BUILDS = 3;

export const DEV_METRICS = ['install', 'coldStart', 'rebuild', 'build', 'typecheck'] as const;
export type DevMetric = (typeof DEV_METRICS)[number];

/** One measured round of one template. */
export interface DevRound {
  metrics: Record<DevMetric, number>;
  load: Load;
  /** What the runner reports about the installed workspace, such as the Bun its lock pins. */
  facts: Record<string, string | null>;
}

export interface DevResult {
  kind: 'dx-bench/dev';
  /** The version of the benchmark that measured, which changes when what a metric times changes. */
  version: number;
  startedAt: string;
  durationMs: number;
  source: Source;
  host: Host;
  /** The runner and what it reports about itself, such as the CLI's content key. */
  runner: Record<string, string | null>;
  options: { rounds: number; coldInstall: boolean };
  loadStart: Load;
  loadEnd: Load;
  templates: Record<string, { rounds: DevRound[]; summary: Record<DevMetric, Summary> }>;
  /** The iterations the run measured; a result taken before iterations existed has none. */
  iterations?: Record<string, { rounds: IterationRound[]; summary: Record<IterationMetric, Summary> }>;
}

export interface DevOptions {
  /** The repository the benchmark measures. */
  root: string;
  runner: Runner;
  /** A directory the run owns: workspaces and caches go under it. */
  workDir: string;
  templates: readonly DevTemplate[];
  /** The iterations to time, none by default. */
  iterations?: readonly DevIteration[];
  /** The agent corpus the iterations read their tasks from. */
  corpusDir?: string;
  rounds: number;
  /** Install every round with an empty package cache, which measures downloads too. */
  coldInstall: boolean;
  log: (line: string) => void;
}

const SERVE_TIMEOUT_MS = 120_000;

export async function measureDev(options: DevOptions): Promise<DevResult> {
  const started = performance.now();
  const startedAt = new Date().toISOString();
  const loadStart = sampleLoad();
  const templates: DevResult['templates'] = {};
  for (const template of options.templates) {
    const rounds: DevRound[] = [];
    for (let round = 0; round <= options.rounds; round++) {
      const label = round === 0 ? 'warm-up' : `round ${round}/${options.rounds}`;
      options.log(`${template.name}: ${label}`);
      const measured = await measureRound(options, template, round);
      if (round > 0) {
        rounds.push(measured);
      }
    }
    const summary = Object.fromEntries(
      DEV_METRICS.map((metric) => [metric, summarize(rounds.map((r) => r.metrics[metric]))]),
    ) as Record<DevMetric, Summary>;
    templates[template.name] = { rounds, summary };
  }
  const iterations: NonNullable<DevResult['iterations']> = {};
  for (const iteration of options.iterations ?? []) {
    const rounds: IterationRound[] = [];
    for (let round = 0; round <= options.rounds; round++) {
      const label = round === 0 ? 'warm-up' : `round ${round}/${options.rounds}`;
      options.log(`${iteration.name}: ${label}`);
      const measured = await measureIteration(options, iteration, round);
      if (round > 0) {
        rounds.push(measured);
      }
    }
    const summary = Object.fromEntries(
      ITERATION_METRICS.map((metric) => [metric, summarize(rounds.map((r) => r.metrics[metric]))]),
    ) as Record<IterationMetric, Summary>;
    iterations[iteration.name] = { rounds, summary };
  }
  return {
    kind: 'dx-bench/dev',
    version: DEV_BENCHMARK_VERSION,
    startedAt,
    durationMs: Math.round(performance.now() - started),
    source: describeSource(options.root),
    host: describeHost(),
    runner: options.runner.describe(),
    options: { rounds: options.rounds, coldInstall: options.coldInstall },
    loadStart,
    loadEnd: sampleLoad(),
    templates,
    ...(options.iterations && options.iterations.length > 0 ? { iterations } : {}),
  };
}

async function measureIteration(options: DevOptions, iteration: DevIteration, round: number): Promise<IterationRound> {
  if (!options.corpusDir) {
    throw new Error('an iteration needs the agent corpus');
  }
  const task = loadTask(join(options.corpusDir, iteration.task));
  const paths = roundPaths(options.workDir, `${iteration.name}-${round}`, options.coldInstall);
  rmSync(paths.dir, { recursive: true, force: true });
  if (options.coldInstall) {
    rmSync(paths.packageCache, { recursive: true, force: true });
  }
  try {
    const { workspace } = await prepareTask(options.runner, task, {
      dir: paths.dir,
      packageCache: paths.packageCache,
      template: join(options.root, 'typescript', 'templates', task.template),
      mode: 'cli',
    });
    const facts = options.runner.facts(workspace);
    expectSuccess(`${iteration.name}: the build before the edit`, await options.runner.rebuild(workspace));
    const load = sampleLoad();
    const edited = performance.now();
    for (const dir of iteration.edit) {
      cpSync(join(task.dir, 'solution', dir), join(workspace.project, dir), { recursive: true });
    }
    let builds = 0;
    let refresh = 0;
    let last: RunResult | undefined;
    while (builds < MAX_ITERATION_BUILDS) {
      builds++;
      last = await options.runner.rebuild(workspace);
      if (last.exitCode === 0) {
        return {
          metrics: { edit: Math.round(performance.now() - edited), builds, refresh: Math.round(refresh) },
          load,
          facts,
        };
      }
      if (!DRIFT.test(last.output)) {
        break;
      }
      refresh += last.ms;
    }
    throw new Error(
      `${iteration.name}: build ${builds} failed, on no drift of a generated output or as the last one allowed:\n${last?.output.slice(-4000) ?? ''}`,
    );
  } finally {
    rmSync(paths.dir, { recursive: true, force: true });
    if (options.coldInstall) {
      rmSync(paths.packageCache, { recursive: true, force: true });
    }
  }
}

async function measureRound(options: DevOptions, template: DevTemplate, round: number): Promise<DevRound> {
  const paths = roundPaths(options.workDir, `${template.name}-${round}`, options.coldInstall);
  rmSync(paths.dir, { recursive: true, force: true });
  if (options.coldInstall) {
    rmSync(paths.packageCache, { recursive: true, force: true });
  }
  const workspace = options.runner.create({
    dir: paths.dir,
    template: join(options.root, 'typescript', 'templates', template.name),
    packageCache: paths.packageCache,
  });
  try {
    const load = sampleLoad();
    const install = expectSuccess('install', await options.runner.install(workspace));
    const facts = options.runner.facts(workspace);
    const { coldStart, rebuild } = await measureServe(options.runner, workspace, template);
    const build = await options.runner.build(workspace);
    expectSuccess('build', build.result);
    return {
      metrics: {
        install: Math.round(install.ms),
        coldStart: Math.round(coldStart),
        rebuild: Math.round(rebuild),
        build: Math.round(build.result.ms),
        typecheck: build.typecheckMs,
      },
      load,
      facts,
    };
  } finally {
    rmSync(paths.dir, { recursive: true, force: true });
    if (options.coldInstall) {
      rmSync(paths.packageCache, { recursive: true, force: true });
    }
  }
}

async function measureServe(
  runner: Runner,
  workspace: Workspace,
  template: DevTemplate,
): Promise<{ coldStart: number; rebuild: number }> {
  const started = performance.now();
  const service = runner.serve(workspace);
  const abort = () => (service.exited() ? `the dev server exited:\n${service.output()}` : undefined);
  let url = '';
  try {
    // The page answers through the address the dev server named, once it named one.
    const coldStart = await waitUntil(
      async () => {
        const port = servedPort(service.output());
        if (port === undefined) return false;
        url = `http://127.0.0.1:${port}${template.path}`;
        return (await fetchText(url))?.status === 200;
      },
      { since: started, timeoutMs: SERVE_TIMEOUT_MS, abort },
    );
    const file = join(workspace.project, template.edit.file);
    const source = readFileSync(file, 'utf8');
    if (!source.includes(template.edit.from)) {
      throw new Error(`${template.name}/${template.edit.file} no longer holds ${JSON.stringify(template.edit.from)}`);
    }
    const edited = performance.now();
    writeFileSync(file, source.replace(template.edit.from, template.edit.to));
    const rebuild = await waitUntil(async () => (await fetchText(url))?.text.includes(template.edit.to) ?? false, {
      since: edited,
      timeoutMs: SERVE_TIMEOUT_MS,
      abort,
    });
    return { coldStart, rebuild };
  } finally {
    await service.stop();
  }
}

function expectSuccess(label: string, result: RunResult): RunResult {
  if (result.exitCode !== 0) {
    throw new Error(`${label} exited ${result.exitCode}:\n${result.output.slice(-4000)}`);
  }
  return result;
}

async function fetchText(url: string): Promise<{ status: number; text: string } | undefined> {
  try {
    const res = await fetch(url, { signal: AbortSignal.timeout(2000) });
    return { status: res.status, text: await res.text() };
  } catch {
    return undefined;
  }
}

/**
 * The port of the address `putnami serve <project> --port=0` opened for the
 * project, which it holds while it serves: its start document lists each
 * member as `<project>  http://127.0.0.1:<port>  <state> in <ms>ms  (...)`.
 * Undefined until that document is printed.
 */
export function servedPort(output: string): number | undefined {
  const member = /^ {4}\S+ {2}http:\/\/127\.0\.0\.1:(\d+) {2}\w+ in \d+ms\b/m.exec(output);
  return member ? Number(member[1]) : undefined;
}
