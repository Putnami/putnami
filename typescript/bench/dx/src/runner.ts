/**
 * A runner is how a project is created, installed, served, built and tested:
 * the steps a developer takes, which the dev metrics time and the agent
 * corpus prepares and checks its projects with. The benchmark depends on this
 * contract only, so a runner that drives the same steps another way, such as
 * Bun alone, plugs in beside the CLI runner without reshaping the metrics or
 * the corpus.
 *
 * To add one: implement `Runner`, register its factory in `RUNNERS` under its
 * name, and select it with `--runner <name>` on bin/dev.ts or bin/agent.ts.
 * Its `create` renders the template into a workspace with `renderTemplate`,
 * or leaves the workspace with no project when it is given none, and installs the framework from the archives it is given; its `test` must
 * provision the databases the project's infra/requirements.json declares,
 * as `putnami test` does, or the database task's check cannot pass.
 */
import { mkdirSync, rmSync } from 'node:fs';
import { join } from 'node:path';
import { listFrameworkPackages, packFramework } from './framework';
import { type RunResult, run, type Service, startService, stepEnv } from './process';
import {
  addDependencies,
  type Cli,
  copySources,
  createWorkspace,
  extensionDigest,
  lockedBunVersion,
  PROJECT,
  packageDigest,
  pinGoToolchain,
  resolveCli,
  workspaceIntegrity,
} from './workspace';

/** A workspace a runner created: its directory, its one project and the environment of its steps. */
export interface Workspace {
  dir: string;
  project: string;
  env: Record<string, string>;
  /** Whether the workspace started with no project, which the agent creates at `project`. */
  empty?: boolean;
}

export interface CreateOptions {
  /** The new, empty directory of the workspace. */
  dir: string;
  /** The template directory to render the project from; none leaves the workspace with no project. */
  template?: string;
  /** The package cache the workspace's installs use. */
  packageCache: string;
  /** Framework packages the project declares on top of its template's. */
  dependencies?: readonly string[];
  /** More projects of the workspace, by their path in the project, which the task's setup writes. */
  projects?: readonly string[];
  /** More extensions the workspace loads, by source path, each one the benchmark links (PROJECT_EXTENSIONS). */
  extensions?: readonly string[];
}

/** A production build, and how long its type-check took within it. */
export interface Build {
  result: RunResult;
  typecheckMs: number;
}

export interface Runner {
  /** The name `--runner` selects it by. */
  readonly name: string;
  /** The Putnami CLI an agent finds on PATH as `putnami` in `cli` mode; none leaves the command out. */
  readonly agentCli?: string;
  /** What a result records about the runner, so two results can be compared. */
  describe(): Record<string, string | null>;
  /** Writes a workspace with one project rendered from the template. It is not timed. */
  create(options: CreateOptions): Workspace;
  /** Installs the workspace, timed as `install`. */
  install(workspace: Workspace): Promise<RunResult>;
  /**
   * Starts the project's dev server, which reloads on a source edit, on a port
   * the system picks: its output names it (`servedPort` in dev.ts).
   */
  serve(workspace: Workspace): Service;
  /** The production build, timed as `build`, with its type-check timed as `typecheck`. */
  build(workspace: Workspace): Promise<Build>;
  /** The build a developer runs after an edit, which reuses what earlier builds cached. */
  rebuild(workspace: Workspace): Promise<RunResult>;
  /** Runs the project's tests. */
  test(workspace: Workspace): Promise<RunResult>;
  /**
   * Brings back what the runner's own steps need after an agent's steps and
   * before the checks, such as a pin a project command rewrote. It must not
   * undo anything the task asked for.
   */
  settle(workspace: Workspace): void;
  /** Facts of the workspace once installed, recorded per round, such as the Bun its lock pins. */
  facts(workspace: Workspace): Record<string, string | null>;
  /**
   * A digest of what the workspace loads its tooling and framework from, which
   * no step of a run may change: the checker's own steps would run what an
   * agent put there.
   */
  integrity(workspace: Workspace): string;
}

export interface RunnerContext {
  /** The repository the benchmark measures. */
  root: string;
  /** The archive of each framework package of the tree, by name. */
  archives: ReadonlyMap<string, string>;
  /** A directory of the run the runner may keep its own files in. */
  runnerDir: string;
}

const STEP_TIMEOUT_MS = 900_000;

/**
 * The CLI runner: the CLI `./putnamiw` builds from the tree, in a workspace
 * that loads the TypeScript extension and @putnami/dev from the run's private
 * copy of their source (copySources in src/workspace.ts).
 */
export class CliRunner implements Runner {
  readonly name = 'cli';
  readonly agentCli: string;
  private readonly sources: string;
  private readonly sourcesDigest: string;
  private archiveDigests?: ReadonlyMap<string, string>;

  constructor(
    private readonly context: RunnerContext,
    readonly cli: Cli,
  ) {
    this.agentCli = cli.path;
    this.sources = join(context.runnerDir, 'sources');
    this.sourcesDigest = copySources(context.root, this.sources);
  }

  describe(): Record<string, string | null> {
    return { runner: this.name, cliKey: this.cli.key, go: this.cli.goVersion ?? null };
  }

  create(options: CreateOptions): Workspace {
    if (extensionDigest(this.sources) !== this.sourcesDigest) {
      // An earlier run changed the copy, and failed for it: start this one
      // clean, from a measured tree that must still be the one the run began on.
      if (copySources(this.context.root, this.sources) !== this.sourcesDigest) {
        throw new Error(`the source trees of ${this.context.root} changed while the benchmark ran`);
      }
    }
    const project = createWorkspace({
      root: this.context.root,
      dir: options.dir,
      ...(options.template ? { template: options.template } : {}),
      archives: this.context.archives,
      sources: this.sources,
      ...(options.projects ? { projects: options.projects } : {}),
      ...(options.extensions ? { extensions: options.extensions } : {}),
    });
    if (options.template) {
      addDependencies(project, options.dependencies ?? []);
    }
    mkdirSync(options.packageCache, { recursive: true });
    return {
      dir: options.dir,
      project,
      env: cliEnv(this.cli, { BUN_INSTALL_CACHE_DIR: options.packageCache }),
      ...(options.template ? {} : { empty: true }),
    };
  }

  async install(workspace: Workspace): Promise<RunResult> {
    const result = await this.step(workspace, ['install']);
    this.settle(workspace);
    return result;
  }

  /** `putnami install`, which an agent may run too, rewrites the lock with the projects' toolchains only. */
  settle(workspace: Workspace): void {
    pinGoToolchain(this.context.root, workspace.dir);
  }

  serve(workspace: Workspace): Service {
    // --port=0: the CLI opens the project's address on a port the system
    // picks, and holds it, so no other process can take it first.
    return startService([this.cli.path, 'serve', PROJECT, '--port=0'], {
      cwd: workspace.dir,
      env: workspace.env,
    });
  }

  async build(workspace: Workspace): Promise<Build> {
    const result = await this.step(workspace, ['build', PROJECT, '--no-cache', '--output=jsonl']);
    return { result, typecheckMs: result.exitCode === 0 ? taskDuration(result.stdout, 'build-types') : 0 };
  }

  rebuild(workspace: Workspace): Promise<RunResult> {
    return this.step(workspace, ['build', PROJECT]);
  }

  test(workspace: Workspace): Promise<RunResult> {
    return this.step(workspace, ['test', PROJECT, '--no-cache']);
  }

  facts(workspace: Workspace): Record<string, string | null> {
    return { workspaceBun: lockedBunVersion(workspace.dir) ?? null };
  }

  integrity(workspace: Workspace): string {
    return workspace.empty
      ? workspaceIntegrity(workspace.dir, this.sources, workspace.project, this.archived())
      : workspaceIntegrity(workspace.dir, this.sources);
  }

  /** The content of each framework archive of the tree, by package name, read once per run. */
  private archived(): ReadonlyMap<string, string> {
    if (!this.archiveDigests) {
      this.archiveDigests = archiveDigests(this.context.archives, join(this.context.runnerDir, 'archives'));
    }
    return this.archiveDigests;
  }

  private step(workspace: Workspace, args: string[]): Promise<RunResult> {
    return run([this.cli.path, ...args], { cwd: workspace.dir, env: workspace.env, timeoutMs: STEP_TIMEOUT_MS });
  }
}

/** The runners `--runner` selects, by name, with what each needs to start. */
export const RUNNERS: Record<string, (context: RunnerContext, cli: Cli) => Runner> = {
  cli: (context, cli) => new CliRunner(context, cli),
};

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

/**
 * Builds the CLI of `root`, packs its framework packages into `workDir` and
 * returns the runner `name` names, or an error that lists the runners there
 * are. Every runner gets the CLI: the agent checker's `cli` mode and the CLI
 * runner need it.
 */
export function openRunner(name: string, root: string, workDir: string, log: (line: string) => void): Runner {
  const factory = RUNNERS[name];
  if (!factory) {
    throw new Error(`unknown runner ${name}: the benchmark knows ${Object.keys(RUNNERS).join(', ')}`);
  }
  log('building the CLI of the tree');
  const cli = resolveCli(root);
  log('packing the framework packages');
  const archives = packFramework(listFrameworkPackages(root), join(workDir, 'framework'));
  return factory({ root, archives, runnerDir: join(workDir, 'runner') }, cli);
}

/** Where a round's workspace and cache go under the run's directory. */
export function roundPaths(workDir: string, name: string, coldCache: boolean): { dir: string; packageCache: string } {
  return {
    dir: join(workDir, name),
    packageCache: coldCache ? join(workDir, 'caches', name) : join(workDir, 'caches', 'shared'),
  };
}

/**
 * The content each framework archive installs, by package name: each archive
 * unpacked under `dir`, its `package/` digested as an installed package is.
 */
export function archiveDigests(archives: ReadonlyMap<string, string>, dir: string): Map<string, string> {
  const digests = new Map<string, string>();
  for (const [name, archive] of archives) {
    const dest = join(dir, name.replace(/^@/, '').replace('/', '-'));
    rmSync(dest, { recursive: true, force: true });
    mkdirSync(dest, { recursive: true });
    const tar = Bun.spawnSync(['tar', '-xzf', archive, '-C', dest]);
    if (tar.exitCode !== 0) {
      throw new Error(`tar -xzf ${archive} failed: ${tar.stderr.toString()}`);
    }
    digests.set(name, packageDigest(join(dest, 'package')));
  }
  return digests;
}
