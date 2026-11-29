/**
 * The dev server: a project served in development with Bun alone.
 *
 * It runs the generate runner, serves the project's serve entry in a child Bun
 * process, and on each change under `src/` runs the generate runner again and
 * restarts the child, so a new route file answers without a manual restart.
 * The previous child keeps serving while the runner works, and keeps serving
 * when the runner fails. It runs at dev time only: a production request never
 * reaches this module.
 */
import { existsSync, readFileSync, realpathSync, type FSWatcher, watch } from 'node:fs';
import { join, resolve } from 'node:path';
import { generate, type HookLogEvent, resolveProjectName, resolveWorkspaceRoot } from '../generate/runner';

/** How long a change waits for the changes saved with it before the runner starts. */
export const DEV_SETTLE_MS = 50;
/** How long a stopped child has to exit on SIGTERM before it is killed. */
export const DEV_STOP_GRACE_MS = 5000;

export interface DevServerOptions {
  /** The project directory. */
  projectRoot: string;
  /** The port the served project listens on. */
  port: number;
  /** The serve entry, relative to the project; default: `exports["./serve"]` of package.json, else `src/serve.ts`. */
  entry?: string;
  /** The Bun executable the child runs on; default: this one. */
  bun?: string;
  /** Pass `debug` to each hook and print its debug logs. */
  debug?: boolean;
  /** Where the dev server writes its own lines and the hooks' logs. */
  log?: (line: string) => void;
}

/** What one generation reported, for the caller and the tests. */
export interface DevCycle {
  ok: boolean;
  durationMs: number;
  error?: string;
}

/**
 * The serve entry of a project: the `./serve` export of its package.json (a
 * path, or a condition map with `bun`, `import` or `default`), else
 * `src/serve.ts`.
 */
export function resolveServeEntry(projectRoot: string): string {
  const manifest = join(projectRoot, 'package.json');
  if (existsSync(manifest)) {
    const pkg = JSON.parse(readFileSync(manifest, 'utf8')) as { exports?: unknown };
    const serve =
      pkg.exports && typeof pkg.exports === 'object' ? (pkg.exports as Record<string, unknown>)['./serve'] : undefined;
    const target =
      typeof serve === 'string'
        ? serve
        : serve && typeof serve === 'object'
          ? ['bun', 'import', 'default']
              .map((condition) => (serve as Record<string, unknown>)[condition])
              .find((value): value is string => typeof value === 'string')
          : undefined;
    if (target) {
      return resolve(projectRoot, target);
    }
  }
  const fallback = join(projectRoot, 'src', 'serve.ts');
  if (existsSync(fallback)) {
    return fallback;
  }
  throw new Error(`no serve entry in ${projectRoot}: export one as "./serve" in package.json, or write src/serve.ts`);
}

export class DevServer {
  private readonly projectRoot: string;
  private readonly entry: string;
  private readonly bun: string;
  private readonly log: (line: string) => void;
  private child: ReturnType<typeof Bun.spawn> | undefined;
  private watcher: FSWatcher | undefined;
  private timer: ReturnType<typeof setTimeout> | undefined;
  private running: Promise<void> | undefined;
  private pending = false;
  private stopped = false;
  private readonly cycleListeners: Array<(cycle: DevCycle) => void> = [];

  constructor(private readonly options: DevServerOptions) {
    // Real path, as `putnami serve` hands it: Bun reports module paths
    // resolved, and a project root spelled through a link relativizes them out.
    this.projectRoot = realpathSync(resolve(options.projectRoot));
    this.entry = options.entry ? resolve(this.projectRoot, options.entry) : resolveServeEntry(this.projectRoot);
    this.bun = options.bun ?? process.execPath;
    this.log = options.log ?? ((line) => process.stderr.write(`${line}\n`));
  }

  /** Generate, serve, then watch `src/`. Resolves once the first cycle has run. */
  async start(): Promise<DevCycle> {
    const cycle = await this.cycle();
    const sources = join(this.projectRoot, 'src');
    if (!this.stopped && existsSync(sources)) {
      this.watcher = watch(sources, { recursive: true }, () => this.schedule());
    }
    return cycle;
  }

  /** Calls `listener` after each generation, with what it reported. */
  onCycle(listener: (cycle: DevCycle) => void): void {
    this.cycleListeners.push(listener);
  }

  /** Stop watching and stop the served child. */
  async stop(): Promise<void> {
    this.stopped = true;
    this.watcher?.close();
    this.watcher = undefined;
    if (this.timer) clearTimeout(this.timer);
    await this.running?.catch(() => undefined);
    await this.stopChild();
  }

  private schedule(): void {
    if (this.stopped) return;
    if (this.timer) clearTimeout(this.timer);
    this.timer = setTimeout(() => {
      this.timer = undefined;
      if (this.running) {
        // A change saved while the runner works runs it once more afterwards.
        this.pending = true;
        return;
      }
      void this.cycle();
    }, DEV_SETTLE_MS);
  }

  private async cycle(): Promise<DevCycle> {
    let cycle: DevCycle | undefined;
    const run = (async () => {
      do {
        this.pending = false;
        cycle = await this.generateAndRestart();
        for (const listener of this.cycleListeners) listener(cycle);
      } while (this.pending && !this.stopped);
    })();
    this.running = run;
    try {
      await run;
    } finally {
      this.running = undefined;
    }
    return cycle as DevCycle;
  }

  private async generateAndRestart(): Promise<DevCycle> {
    const started = Date.now();
    const onLog = (event: HookLogEvent): void => {
      if (event.level === 'warn' || event.level === 'error' || (event.level === 'debug' && this.options.debug)) {
        this.log(`${event.extension}: ${event.message}`);
      }
    };
    try {
      await generate({
        workspaceRoot: resolveWorkspaceRoot(this.projectRoot),
        projectRoot: this.projectRoot,
        projectName: resolveProjectName(this.projectRoot),
        mode: 'serve',
        debug: this.options.debug ?? false,
        onLog,
      });
    } catch (error) {
      const message = (error as Error).message;
      this.log(
        `putnami-dev: generate failed: ${message}${this.child ? '; the server keeps serving the previous build' : ''}`,
      );
      return { ok: false, durationMs: Date.now() - started, error: message };
    }
    if (this.stopped) return { ok: true, durationMs: Date.now() - started };
    const restarting = this.child !== undefined;
    await this.stopChild();
    this.startChild();
    const durationMs = Date.now() - started;
    this.log(
      `putnami-dev: generated in ${durationMs}ms, ${restarting ? 'restarted' : 'serving'} on port ${this.options.port}`,
    );
    return { ok: true, durationMs };
  }

  private startChild(): void {
    const env: Record<string, string> = {};
    for (const [key, value] of Object.entries(process.env)) {
      if (value !== undefined) env[key] = value;
    }
    env['NODE_ENV'] ||= 'development';
    env['PORT'] = String(this.options.port);
    env['PUTNAMI_PROJECT_ROOT'] = this.projectRoot;
    // --no-orphans: whatever the served project spawns dies with it, so a
    // restart never leaves a process holding the port.
    const child = Bun.spawn([this.bun, 'run', '--no-orphans', `--port=${this.options.port}`, this.entry], {
      cwd: this.projectRoot,
      env,
      stdin: 'ignore',
      stdout: 'inherit',
      stderr: 'inherit',
    });
    this.child = child;
    void child.exited.then((code) => {
      if (this.child === child) {
        this.child = undefined;
        if (!this.stopped) {
          this.log(`putnami-dev: the server exited (${code}); it starts again after the next change`);
        }
      }
    });
  }

  private async stopChild(): Promise<void> {
    const child = this.child;
    if (!child) return;
    this.child = undefined;
    child.kill('SIGTERM');
    const killed = setTimeout(() => child.kill('SIGKILL'), DEV_STOP_GRACE_MS);
    try {
      await child.exited;
    } finally {
      clearTimeout(killed);
    }
  }
}
