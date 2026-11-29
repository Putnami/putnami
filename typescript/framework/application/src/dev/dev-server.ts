/**
 * The dev server: a project served in development with Bun alone.
 *
 * It runs the generate runner and serves the project's serve entry in a child
 * Bun process. A change that adds, removes or renames a file under `src/` runs
 * the generate runner again, then restarts the child, so a new route file
 * answers without a manual restart; the previous child keeps serving while the
 * runner works, and when it fails. Any other change is Bun's: the child runs
 * under `--watch` and restarts itself, as under `putnami serve`, while the
 * runner runs beside it; the child restarts once more only when the runner
 * changed a generated file. It runs at dev time only: a production request
 * never reaches this module.
 */
import { existsSync, type FSWatcher, readdirSync, readFileSync, realpathSync, watch } from 'node:fs';
import { basename, join, resolve } from 'node:path';
import { generate, type HookLogEvent, resolveProjectName, resolveWorkspaceRoot } from '../generate/runner';

/** How long a change waits for the changes saved with it before a cycle starts. */
export const DEV_SETTLE_MS = 2;
/** How long a stopped child has to exit on SIGTERM before it is killed: a dev restart does not drain. */
export const DEV_STOP_GRACE_MS = 300;
/** How long a started child has to listen on its port before the cycle reports it as not started. */
export const DEV_LISTEN_TIMEOUT_MS = 60_000;
/** The oldest Bun the child runs on: `--no-orphans` came with Bun 1.4. */
export const DEV_MIN_BUN = '1.4.0';

export interface DevServerOptions {
  /** The project directory. */
  projectRoot: string;
  /** The port the served project listens on. */
  port: number;
  /** The serve entry, relative to the project; default: the `./serve` export of package.json. */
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
  /** The generate step succeeded, when it ran, and the server listens. */
  ok: boolean;
  /**
   * `generate`: generated, then restarted; `restart`: Bun's watch restarted
   * the server and the generate step changed nothing; `restart-regenerated`:
   * the generate step changed a generated file, and the server restarted.
   */
  kind: 'generate' | 'restart' | 'restart-regenerated';
  durationMs: number;
  error?: string;
}

/**
 * The serve entry of a project, as `putnami serve` resolves it: the `./serve`
 * export of its package.json, a path or a condition map read as `default`,
 * then `bun`, then `node`.
 */
export function resolveServeEntry(projectRoot: string): string {
  const manifest = join(projectRoot, 'package.json');
  if (!existsSync(manifest)) {
    throw new Error(`no package.json in ${projectRoot}`);
  }
  const pkg = JSON.parse(readFileSync(manifest, 'utf8')) as { exports?: unknown };
  const serve =
    pkg.exports && typeof pkg.exports === 'object' ? (pkg.exports as Record<string, unknown>)['./serve'] : undefined;
  const target =
    typeof serve === 'string'
      ? serve
      : serve && typeof serve === 'object'
        ? ['default', 'bun', 'node']
            .map((condition) => (serve as Record<string, unknown>)[condition])
            .find((value): value is string => typeof value === 'string')
        : undefined;
  if (!target) {
    throw new Error(`no "./serve" export in ${manifest}: export the serve entry as "./serve", or pass --entry`);
  }
  return resolve(projectRoot, target);
}

/** Why `version` cannot run the dev server, or undefined when it can. */
export function unsupportedBun(version: string): string | undefined {
  return Bun.semver.satisfies(version, `>=${DEV_MIN_BUN}`)
    ? undefined
    : `putnami-dev needs Bun ${DEV_MIN_BUN} or later, which serves with --no-orphans; this is Bun ${version}`;
}

/**
 * Whether a file name is an editor's scratch file rather than a source:
 * Vim's swap, backup and write-test files, Emacs lock files, JetBrains safe
 * writes and `.tmp` files. They never trigger a cycle or count as sources.
 */
export function isScratchFile(path: string): boolean {
  const name = basename(path);
  return (
    name === '4913' ||
    name.endsWith('~') ||
    name.startsWith('.#') ||
    /\.sw[a-px]$/.test(name) ||
    name.endsWith('.tmp') ||
    name.includes('___jb_')
  );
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
    const unsupported = unsupportedBun(Bun.version);
    if (unsupported) throw new Error(unsupported);
    // Real path, as `putnami serve` hands it: Bun reports module paths
    // resolved, and a project root spelled through a link relativizes them out.
    this.projectRoot = realpathSync(resolve(options.projectRoot));
    this.entry = options.entry ? resolve(this.projectRoot, options.entry) : resolveServeEntry(this.projectRoot);
    this.bun = options.bun ?? process.execPath;
    this.log = options.log ?? ((line) => process.stderr.write(`${line}\n`));
  }

  /** Watch `src/`, generate and serve. Resolves once the first cycle has run. */
  async start(): Promise<DevCycle> {
    // Watch first, so a change saved during the first cycle runs one more.
    const sources = join(this.projectRoot, 'src');
    if (existsSync(sources)) {
      this.watcher = watch(sources, { recursive: true }, (_event, name) => {
        if (!name || !isScratchFile(name)) this.schedule();
      });
      this.watcher.on('error', (error) => this.log(`putnami-dev: watching src/ failed: ${error.message}`));
    }
    return this.cycle();
  }

  /** Calls `listener` after each cycle, with what it reported. */
  onCycle(listener: (cycle: DevCycle) => void): void {
    this.cycleListeners.push(listener);
  }

  /** Stop watching and stop the served child. */
  async stop(): Promise<void> {
    this.stopped = true;
    this.watcher?.close();
    this.watcher = undefined;
    if (this.timer) clearTimeout(this.timer);
    await this.running;
    await this.stopChild();
  }

  private schedule(): void {
    if (this.stopped) return;
    if (this.timer) clearTimeout(this.timer);
    this.timer = setTimeout(() => {
      this.timer = undefined;
      if (this.running) {
        // A change saved while a cycle runs runs one more afterwards.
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
        const started = Date.now();
        try {
          cycle = await this.runOnce();
        } catch (error) {
          // Whatever failed, the dev server keeps watching: the next change
          // runs a full cycle again.
          const message = error instanceof Error ? error.message : String(error);
          this.generated = undefined;
          this.log(`putnami-dev: the cycle failed: ${message}`);
          cycle = { ok: false, kind: 'generate', durationMs: Date.now() - started, error: message };
        }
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
   * change to the content of known files is Bun's: its watch restarts the
   * server in place, as under `putnami serve`. The generate step runs beside
   * it, and the server restarts once more only when the step changed a
   * generated file, such as the route inventory or a client bundle.
   */
  private async runOnce(): Promise<DevCycle> {
    const files = listFiles(join(this.projectRoot, 'src'));
    const known = this.files;
    this.files = files;
    const structural = !known || !sameFiles(known, files) || !this.generated || !this.child;
    if (structural) {
      return this.generateAndRestart();
    }
    // Bun's own watch restarts the server on the edit, as under `putnami
    // serve`; the generate step runs beside it.
    const started = Date.now();
    const generated = await this.runGenerate();
    if (!generated.ok) {
      this.log(`putnami-dev: generate failed: ${generated.error}`);
      return { ok: false, kind: 'restart', durationMs: Date.now() - started, error: generated.error };
    }
    if (!generated.changed || this.stopped) {
      return { ok: true, kind: 'restart', durationMs: Date.now() - started };
    }
    const again = await this.restart();
    const durationMs = Date.now() - started;
    if (again) this.log(`putnami-dev: generated files changed, restarted again after ${durationMs}ms`);
    return { ok: again, kind: 'restart-regenerated', durationMs };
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
    const listening = await this.restart();
    const durationMs = Date.now() - started;
    if (listening) {
      this.log(
        `putnami-dev: generated in ${durationMs}ms, ${restarting ? 'restarted' : 'serving'} on port ${this.options.port}`,
      );
    }
    return { ok: listening, kind: 'generate', durationMs };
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

  /**
   * Stops the child, starts a new one and resolves whether it listens on the
   * port. A wait a new change or a stop ends resolves true: the next cycle
   * reports, and a stop reports nothing.
   */
  private async restart(): Promise<boolean> {
    // Only a first start checks the port: a restart frees it by stopping its
    // own server, and checking again would delay every edit.
    const first = this.child === undefined;
    await this.stopChild();
    if (first && (await listensOn(this.options.port))) {
      this.log(`putnami-dev: port ${this.options.port} is in use by another process; pass --port or free it`);
      return false;
    }
    const child = this.startChild();
    const deadline = Date.now() + DEV_LISTEN_TIMEOUT_MS;
    while (Date.now() < deadline) {
      if (child.exitCode !== null || child.signalCode !== null) return false;
      if (await listensOn(this.options.port)) return this.child === child;
      // Under Bun's watch, a server whose modules throw keeps watching
      // instead of exiting: a new change or a stop ends the wait, and the
      // next cycle reports again.
      if (this.stopped || this.pending || this.timer) return true;
      await Bun.sleep(10);
    }
    this.log(`putnami-dev: the server did not listen on port ${this.options.port} within ${DEV_LISTEN_TIMEOUT_MS}ms`);
    return false;
  }

  private startChild(): ReturnType<typeof Bun.spawn> {
    const env: Record<string, string> = {};
    for (const [key, value] of Object.entries(process.env)) {
      if (value !== undefined) env[key] = value;
    }
    env['NODE_ENV'] ||= 'development';
    env['PORT'] = String(this.options.port);
    env['PUTNAMI_PROJECT_ROOT'] = this.projectRoot;
    // --no-orphans: whatever the served project spawns dies with it, so a
    // restart never leaves a process holding the port.
    // --watch: Bun restarts the server itself on an edit of a module it
    // loaded, in place, which is faster than a new process.
    const child = Bun.spawn([this.bun, 'run', '--no-orphans', '--watch', `--port=${this.options.port}`, this.entry], {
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
    return child;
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

/** Whether a process accepts TCP connections on the loopback `port`. */
async function listensOn(port: number): Promise<boolean> {
  try {
    const socket = await Bun.connect({ hostname: '127.0.0.1', port, socket: { data() {} } });
    socket.end();
    return true;
  } catch {
    return false;
  }
}

/** Every source file under `dir`, by absolute path, without editor scratch files; none when it does not exist. */
function listFiles(dir: string): Set<string> {
  if (!existsSync(dir)) return new Set();
  const entries = readdirSync(dir, { recursive: true, withFileTypes: true });
  return new Set(
    entries
      .filter((entry) => entry.isFile() && !isScratchFile(entry.name))
      .map((entry) => join(entry.parentPath, entry.name)),
  );
}

function sameFiles(a: Set<string>, b: Set<string>): boolean {
  if (a.size !== b.size) return false;
  for (const file of a) if (!b.has(file)) return false;
  return true;
}

/** A digest of the paths and bytes of every file under `dir`. */
function digestTree(dir: string): string {
  const hasher = new Bun.CryptoHasher('sha1');
  if (!existsSync(dir)) return hasher.digest('hex');
  const entries = readdirSync(dir, { recursive: true, withFileTypes: true });
  const files = entries.filter((entry) => entry.isFile()).map((entry) => join(entry.parentPath, entry.name));
  for (const file of files.sort()) {
    hasher.update(file);
    hasher.update(readFileSync(file));
  }
  return hasher.digest('hex');
}
