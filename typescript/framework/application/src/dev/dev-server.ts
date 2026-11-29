/**
 * The dev server: a project served in development with Bun alone.
 *
 * It runs the generate runner and serves the project's serve entry in a child
 * Bun process. A change that adds, removes or renames a file under `src/` runs
 * the generate runner again, then restarts the child, so a new route file
 * answers without a manual restart; the previous child keeps serving while the
 * runner works, and when it fails. Any other change restarts the child at once
 * and runs the runner after, restarting once more only when it changed a
 * generated file. It runs at dev time only: a production request never
 * reaches this module.
 */
import { existsSync, type FSWatcher, readdirSync, readFileSync, realpathSync, watch } from 'node:fs';
import { join, resolve } from 'node:path';
import { generate, type HookLogEvent, resolveProjectName, resolveWorkspaceRoot } from '../generate/runner';

/** How long a change waits for the changes saved with it before the runner starts. */
export const DEV_SETTLE_MS = 10;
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

/** What one cycle did and reported, for the caller and the tests. */
export interface DevCycle {
  ok: boolean;
  /**
   * `generate`: generated, then restarted; `restart`: restarted at once and
   * the generate step changed nothing; `restart-regenerated`: restarted at
   * once, then again because the generate step changed a generated file.
   */
  kind: 'generate' | 'restart' | 'restart-regenerated';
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
  /** The files under `src/` at the last cycle. */
  private files: Set<string> | undefined;
  /** The digest of `.gen/` after the last successful generate step; none after a failed one. */
  private generated: string | undefined;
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
        cycle = await this.runOnce();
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

  /**
   * One cycle. A change that adds, removes or renames a file under `src/`
   * changes what the generate step scans: it generates, then restarts. A
   * change to the content of known files restarts at once, on the generated
   * files it has, as `putnami serve` does; the generate step then runs while
   * the new server starts, and the server restarts once more only when the
   * step changed a generated file, such as a route's inlined validator or a
   * client bundle.
   */
  private async runOnce(): Promise<DevCycle> {
    const files = listFiles(join(this.projectRoot, 'src'));
    const known = this.files;
    this.files = files;
    const structural = !known || !sameFiles(known, files) || !this.generated || !this.child;
    if (structural) {
      return this.generateAndRestart();
    }
    const started = Date.now();
    await this.stopChild();
    this.startChild();
    this.log(`putnami-dev: restarted in ${Date.now() - started}ms on port ${this.options.port}`);
    const generated = await this.runGenerate();
    if (!generated.ok) {
      this.log(`putnami-dev: generate failed: ${generated.error}; the server runs on the previous generated files`);
      return { ok: false, kind: 'restart', durationMs: Date.now() - started, error: generated.error };
    }
    if (!generated.changed || this.stopped) {
      return { ok: true, kind: 'restart', durationMs: Date.now() - started };
    }
    await this.stopChild();
    this.startChild();
    const durationMs = Date.now() - started;
    this.log(`putnami-dev: generated files changed, restarted again after ${durationMs}ms`);
    return { ok: true, kind: 'restart-regenerated', durationMs };
  }

  private async generateAndRestart(): Promise<DevCycle> {
    const started = Date.now();
    const generated = await this.runGenerate();
    if (!generated.ok) {
      this.log(
        `putnami-dev: generate failed: ${generated.error}${this.child ? '; the server keeps serving the previous build' : ''}`,
      );
      return { ok: false, kind: 'generate', durationMs: Date.now() - started, error: generated.error };
    }
    if (this.stopped) return { ok: true, kind: 'generate', durationMs: Date.now() - started };
    const restarting = this.child !== undefined;
    await this.stopChild();
    this.startChild();
    const durationMs = Date.now() - started;
    this.log(
      `putnami-dev: generated in ${durationMs}ms, ${restarting ? 'restarted' : 'serving'} on port ${this.options.port}`,
    );
    return { ok: true, kind: 'generate', durationMs };
  }

  /** Runs the generate step and reports whether it changed a file under `.gen/`. */
  private async runGenerate(): Promise<{ ok: boolean; changed: boolean; error?: string }> {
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
      this.generated = undefined;
      return { ok: false, changed: false, error: (error as Error).message };
    }
    // The step is deterministic: the same inputs write the same bytes, so an
    // unchanged digest means the server already runs on what it generated.
    const digest = digestTree(join(this.projectRoot, '.gen'));
    const changed = digest !== this.generated;
    this.generated = digest;
    return { ok: true, changed };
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

/** Every file under `dir`, by path relative to it; none when it does not exist. */
function listFiles(dir: string): Set<string> {
  if (!existsSync(dir)) return new Set();
  const entries = readdirSync(dir, { recursive: true, withFileTypes: true });
  return new Set(entries.filter((entry) => entry.isFile()).map((entry) => join(entry.parentPath, entry.name)));
}

function sameFiles(a: Set<string>, b: Set<string>): boolean {
  if (a.size !== b.size) return false;
  for (const file of a) if (!b.has(file)) return false;
  return true;
}

/** A digest of the paths and bytes of every file under `dir`. */
function digestTree(dir: string): string {
  const hasher = new Bun.CryptoHasher('sha1');
  for (const file of [...listFiles(dir)].sort()) {
    hasher.update(file);
    hasher.update(readFileSync(file));
  }
  return hasher.digest('hex');
}
