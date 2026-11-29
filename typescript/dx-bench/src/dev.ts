/**
 * The dev metrics: what a developer waits for on a new project.
 *
 * Each round renders the template into a new workspace and times, with the
 * CLI of the tree:
 *
 * - install: `putnami install`, which installs the extensions and the
 *   dependencies;
 * - coldStart: `putnami serve` until the project's first page answers 200;
 * - rebuild: an edit of a source file while it serves, until the page
 *   answers with the edit;
 * - build: `putnami build --no-cache`, the production build;
 * - typecheck: the `build~types` task of that build.
 *
 * A first round warms the caches the CLI and Bun keep across workspaces (the
 * source extensions' runtime, the package cache) and is not reported.
 */
import { mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { type Host, type Load, type Source, describeHost, describeSource, sampleLoad } from './host';
import { type RunResult, run, startService, stepEnv, waitUntil } from './process';
import { type Summary, summarize } from './stats';
import { type Cli, createWorkspace, lockedBunVersion, PROJECT, pinGoToolchain } from './workspace';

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

export const DEV_METRICS = ['install', 'coldStart', 'rebuild', 'build', 'typecheck'] as const;
export type DevMetric = (typeof DEV_METRICS)[number];

/** One measured round of one template. */
export interface DevRound {
  metrics: Record<DevMetric, number>;
  load: Load;
  /** The Bun the workspace's lock pins after the install, which runs serve, build and typecheck. */
  workspaceBun: string | null;
}

export interface DevResult {
  kind: 'dx-bench/dev';
  version: 1;
  startedAt: string;
  durationMs: number;
  source: Source;
  host: Host;
  options: { rounds: number; coldInstall: boolean };
  loadStart: Load;
  loadEnd: Load;
  templates: Record<string, { rounds: DevRound[]; summary: Record<DevMetric, Summary> }>;
}

export interface DevOptions {
  root: string;
  cli: Cli;
  /** The framework archives a workspace installs, by package name. */
  archives: ReadonlyMap<string, string>;
  /** A directory the run owns: workspaces and caches go under it. */
  workDir: string;
  templates: readonly DevTemplate[];
  rounds: number;
  /** Install every round with an empty package cache, which measures downloads too. */
  coldInstall: boolean;
  log: (line: string) => void;
}

const STEP_TIMEOUT_MS = 600_000;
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
  return {
    kind: 'dx-bench/dev',
    version: 1,
    startedAt,
    durationMs: Math.round(performance.now() - started),
    source: describeSource(options.root),
    host: describeHost(),
    options: { rounds: options.rounds, coldInstall: options.coldInstall },
    loadStart,
    loadEnd: sampleLoad(),
    templates,
  };
}

async function measureRound(options: DevOptions, template: DevTemplate, round: number): Promise<DevRound> {
  const dir = join(options.workDir, `${template.name}-${round}`);
  rmSync(dir, { recursive: true, force: true });
  const cache = options.coldInstall ? join(dir, '.bun-cache') : join(options.workDir, 'bun-cache');
  mkdirSync(cache, { recursive: true });
  const project = createWorkspace({
    root: options.root,
    dir,
    template: join(options.root, 'typescript', 'templates', template.name),
    archives: options.archives,
  });
  const env = cliEnv(options.cli, { BUN_INSTALL_CACHE_DIR: cache });
  const cli = (args: string[]) => run([options.cli.path, ...args], { cwd: dir, env, timeoutMs: STEP_TIMEOUT_MS });
  try {
    const load = sampleLoad();
    const install = expectSuccess('putnami install', await cli(['install']));
    pinGoToolchain(options.root, dir);
    const workspaceBun = lockedBunVersion(dir) ?? null;
    const { coldStart, rebuild } = await measureServe(options.cli, dir, env, project, template);
    const build = expectSuccess('putnami build', await cli(['build', PROJECT, '--no-cache', '--output=jsonl']));
    return {
      metrics: {
        install: Math.round(install.ms),
        coldStart: Math.round(coldStart),
        rebuild: Math.round(rebuild),
        build: Math.round(build.ms),
        typecheck: taskDuration(build.output, 'build-types'),
      },
      load,
      workspaceBun,
    };
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

async function measureServe(
  cli: Cli,
  dir: string,
  env: Record<string, string>,
  project: string,
  template: DevTemplate,
): Promise<{ coldStart: number; rebuild: number }> {
  const port = await freePort();
  const url = `http://127.0.0.1:${port}${template.path}`;
  const started = performance.now();
  const service = startService([cli.path, 'serve', PROJECT, `--port=${port}`], { cwd: dir, env });
  const abort = () => (service.exited() ? `putnami serve exited:\n${service.output()}` : undefined);
  try {
    const coldStart = await waitUntil(async () => (await fetchText(url))?.status === 200, {
      since: started,
      timeoutMs: SERVE_TIMEOUT_MS,
      abort,
    });
    const file = join(project, template.edit.file);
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

/** The environment of a CLI step: the managed Go toolchain first on PATH, and no relaunch onto a published CLI. */
export function cliEnv(cli: Cli, extra: Record<string, string> = {}): Record<string, string> {
  const path = cli.goBin ? `${cli.goBin}:${process.env['PATH'] ?? ''}` : (process.env['PATH'] ?? '');
  return stepEnv(process.env, {
    ...extra,
    PATH: path,
    PUTNAMI_NO_RELAUNCH: '1',
    PUTNAMI_TELEMETRY: 'off',
    NO_COLOR: '1',
  });
}

/** The `durationMs` of the `task:end` record of the task of `kind` in a `--output=jsonl` transcript. */
export function taskDuration(jsonl: string, kind: string): number {
  for (const line of jsonl.split('\n')) {
    if (!line.startsWith('{')) {
      continue;
    }
    try {
      const record = JSON.parse(line) as {
        record?: string;
        task?: { durationMs?: number; identity?: { task?: { kind?: string } } };
      };
      if (
        record.record === 'task:end' &&
        record.task?.identity?.task?.kind === kind &&
        typeof record.task.durationMs === 'number'
      ) {
        return record.task.durationMs;
      }
    } catch {
      // Not a record.
    }
  }
  throw new Error(`the transcript holds no task:end record of ${kind}`);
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

/** A TCP port no process listens on now. */
export async function freePort(): Promise<number> {
  const server = Bun.serve({ port: 0, hostname: '127.0.0.1', fetch: () => new Response() });
  const port = server.port;
  await server.stop(true);
  if (port === undefined) {
    throw new Error('the system gave no free port');
  }
  return port;
}
