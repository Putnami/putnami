/**
 * The dev server: a project served in development with Bun alone.
 *
 * It runs the generate runner and serves the project's serve entry in a child
 * Bun process under `--watch`. After each change under `src/` it runs the
 * runner again, so a new route file answers without a manual restart. Bun's
 * watch restarts the server in place when a module it loaded changes, the
 * edited source or a generated route loader the runner rewrote; the dev
 * server stops and starts the child itself only when the runner changed what
 * Bun's watch cannot see, or the child is not running. It runs at dev time
 * only: a production request never reaches this module.
 */
import { existsSync, type FSWatcher, readdirSync, readFileSync, realpathSync, watch } from 'node:fs';
import { basename, join, resolve } from 'node:path';
import { generate, type HookLogEvent, resolveProjectName, resolveWorkspaceRoot } from '../generate/runner';

/** How long a change waits for the changes saved with it before a cycle starts. */
export const DEV_SETTLE_MS = 30;
/** How long a stopped child has to exit on SIGTERM before it is killed: a dev restart does not drain. */
export const DEV_STOP_GRACE_MS = 300;
/** How long a started child has to listen on its port before the cycle reports it as not started. */
export const DEV_LISTEN_TIMEOUT_MS = 60_000;
/** The oldest Bun the child runs on: `--no-orphans` came with Bun 1.4. */
export const DEV_MIN_BUN = '1.4.0';

/**
 * The generated route loaders a running application imports: the API, page
 * and static loaders. Bun's watch reloads the server when one of them changes,
 * and a reload starts the whole application again, so it rereads every other
 * generated file it reads at start too.
 */
const RUNTIME_LOADER = /(^|\/)\.(api-application|react-application|static(-\d+)?)\.gen\.tsx?$/;

/**
 * The generated files no running application reads: the API route inventory,
 * a build and gateway artifact. A change to them alone restarts nothing.
 */
const NO_RUNTIME_READER = /(^|\/)\.gen\/(schema\/http-routes\.json|http-routes\.d\/application\.json)$/;

/** How long a server Bun's watch reloaded is watched for an exit once it listens. */
export const DEV_RELOAD_GRACE_MS = 500;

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
  /**
   * The generate step succeeded and the server runs on what it generated:
   * it listens, or Bun's watch reloads it. False when the step failed, the
   * server did not start, or a newer change ended the wait for it.
   */
  ok: boolean;
  /**
   * `structural`: the change added, removed or renamed a file under `src/`,
   * or the cycle is the first; `edit`: it changed the content of known files.
   */
  kind: 'structural' | 'edit';
  /**
   * Who restarts the server for this cycle: `none`, nobody, the generated
   * files did not change (an edit's own reload is Bun's); `watch`, Bun's
   * watch, on a route loader the step rewrote; `process`, the dev server,
   * which stopped and started the child.
   */
  restart: 'none' | 'watch' | 'process';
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

/**
 * Whether Bun's watch restarts a server for these changed generated files:
 * one is a route loader the server already imported, which existed before the
 * step. A loader the step created was never imported, so the dev server
 * restarts the child itself.
 */
export function reloadsItself(changed: readonly string[], before: ReadonlyMap<string, string>): boolean {
  return changed.some((file) => RUNTIME_LOADER.test(file.replaceAll('\\', '/')) && before.has(file));
}

type Listening = 'listening' | 'failed' | 'superseded';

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
  /** The paths changed since the last cycle started, absolute. */
  private readonly changed = new Set<string>();
  /** The digest of each file under `.gen/` after the last successful generate step; none after a failed one. */
  private generated: Map<string, string> | undefined;
  private pending = false;
  private stopped = false;
  /** Whether the child was last seen listening; false after a failed or superseded wait, or its exit. */
  private listening = false;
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
        if (name && isScratchFile(name)) return;
        this.schedule(name ? join(sources, name) : sources);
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

  private schedule(path: string): void {
    if (this.stopped) return;
    this.changed.add(path);
    if (this.timer) clearTimeout(this.timer);
    this.timer = setTimeout(() => {
      this.timer = undefined;
      // A file that came and went before the cycle (a tool's temporary file)
      // is no change.
      const known = this.files;
      for (const file of this.changed) {
        const removedKnown = known !== undefined && (known.has(file) || hasFileUnder(known, file));
        if (!existsSync(file) && !removedKnown && file !== join(this.projectRoot, 'src')) this.changed.delete(file);
      }
      if (this.changed.size === 0) return;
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
        this.changed.clear();
        const started = Date.now();
        try {
          cycle = await this.runOnce();
        } catch (error) {
          // Whatever failed, the dev server keeps watching: the next change
          // runs a full cycle again.
          const message = error instanceof Error ? error.message : String(error);
          this.generated = undefined;
          this.log(`putnami-dev: the cycle failed: ${message}`);
          cycle = { ok: false, kind: 'structural', restart: 'none', durationMs: Date.now() - started, error: message };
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
   * One cycle: run the generate step, then make the server run on what it
   * generated. A change to the content of known files was already reloaded by
   * Bun's watch; a change that adds, removes or renames a file is not loaded
   * until the step rewrites the route loader that imports it.
   */
  private async runOnce(): Promise<DevCycle> {
    const started = Date.now();
    const files = listFiles(join(this.projectRoot, 'src'));
    const known = this.files;
    this.files = files;
    const kind: DevCycle['kind'] = known && sameFiles(known, files) ? 'edit' : 'structural';
    const before = this.generated;
    const generated = await this.runGenerate();
    if (!generated.ok) {
      // The step may have rewritten part of .gen/ before it failed, and Bun's
      // watch reloads a module it rewrote: say what the dev server did, not
      // what the server serves.
      this.log(
        `putnami-dev: generate failed: ${generated.error}; the dev server did not restart the server (Bun's watch reloads a module the step rewrote before it failed)`,
      );
      return { ok: false, kind, restart: 'none', durationMs: Date.now() - started, error: generated.error };
    }
    if (this.stopped) return { ok: true, kind, restart: 'none', durationMs: Date.now() - started };
    const changed = generated.changed.filter((file) => !NO_RUNTIME_READER.test(file.replaceAll('\\', '/')));
    const serving = this.child !== undefined && this.listening && before !== undefined;
    if (serving && changed.length === 0) {
      return { ok: true, kind, restart: 'none', durationMs: Date.now() - started };
    }
    if (serving && before && reloadsItself(changed, before)) {
      // Bun's watch reloads the server, but a reload can fail (a deleted
      // route a stale module still imports) and exit: wait for it as for a
      // restart, and start the process again if it exited.
      const reloaded = await this.awaitReload();
      if (reloaded !== 'exited') {
        if (reloaded === 'listening') {
          this.log(`putnami-dev: generated in ${Date.now() - started}ms; Bun's watch reloaded the server`);
        }
        return { ok: reloaded === 'listening', kind, restart: 'watch', durationMs: Date.now() - started };
      }
      this.log("putnami-dev: Bun's watch reload exited; starting the server again");
    }
    // "serving" until a server was seen listening, "restarted" after.
    const restarting = this.child !== undefined && this.listening;
    const listening = await this.restart();
    const durationMs = Date.now() - started;
    if (listening === 'listening') {
      this.log(
        `putnami-dev: generated in ${durationMs}ms, ${restarting ? 'restarted' : 'serving'} on port ${this.options.port}`,
      );
    }
    // A child that failed reported why: it exited, the port is in use, or it
    // did not listen in time. A superseded wait is reported by the next cycle.
    return { ok: listening === 'listening', kind, restart: 'process', durationMs };
  }

  /**
   * Waits for the server Bun's watch reloads: it listens and stays up for
   * {@link DEV_RELOAD_GRACE_MS}, it exits, or a new change or a stop ends the
   * wait.
   */
  private async awaitReload(): Promise<'listening' | 'exited' | 'superseded'> {
    const child = this.child;
    const deadline = Date.now() + DEV_LISTEN_TIMEOUT_MS;
    let listeningSince: number | undefined;
    while (Date.now() < deadline) {
      if (!child || this.child !== child || child.exitCode !== null || child.signalCode !== null) return 'exited';
      if (this.stopped || this.pending || this.timer) {
        this.listening = false;
        return 'superseded';
      }
      if (await listensOn(this.options.port)) {
        listeningSince ??= Date.now();
        if (Date.now() - listeningSince >= DEV_RELOAD_GRACE_MS) {
          this.listening = true;
          return 'listening';
        }
      } else {
        listeningSince = undefined;
      }
      await Bun.sleep(10);
    }
    this.listening = false;
    return 'superseded';
  }

  /** Runs the generate step and reports which files under `.gen/` it changed. */
  private async runGenerate(): Promise<{ ok: boolean; changed: string[]; error?: string }> {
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
      return { ok: false, changed: [], error: (error as Error).message };
    }
    // The step is deterministic: the same inputs write the same bytes, so an
    // unchanged digest means the server already runs on what it generated.
    const before = this.generated ?? new Map<string, string>();
    const after = digestFiles(join(this.projectRoot, '.gen'));
    const changed = [...after].filter(([file, digest]) => before.get(file) !== digest).map(([file]) => file);
    for (const file of before.keys()) if (!after.has(file)) changed.push(file);
    this.generated = after;
    return { ok: true, changed };
  }

  /**
   * Stops the child, starts a new one and resolves once it listens on the
   * port, fails (it exits first, the port is in use, or it does not listen in
   * time), or a new change or a stop ends the wait.
   */
  private async restart(): Promise<Listening> {
    // Only a first start checks the port: a restart frees it by stopping its
    // own server, and checking again would delay every edit.
    const first = this.child === undefined;
    await this.stopChild();
    if (first && (await listensOn(this.options.port))) {
      this.log(`putnami-dev: port ${this.options.port} is in use by another process; pass --port or free it`);
      return 'failed';
    }
    this.listening = false;
    const child = this.startChild();
    const deadline = Date.now() + DEV_LISTEN_TIMEOUT_MS;
    while (Date.now() < deadline) {
      if (child.exitCode !== null || child.signalCode !== null) return 'failed';
      if (await listensOn(this.options.port)) {
        this.listening = this.child === child;
        return this.listening ? 'listening' : 'failed';
      }
      // Under Bun's watch, a server whose modules throw keeps watching
      // instead of exiting: a new change or a stop ends the wait, and the
      // next cycle starts the process again.
      if (this.stopped || this.pending || this.timer) return 'superseded';
      await Bun.sleep(10);
    }
    this.log(`putnami-dev: the server did not listen on port ${this.options.port} within ${DEV_LISTEN_TIMEOUT_MS}ms`);
    return 'failed';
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
    // restart never leaves a process holding the port. --watch: Bun restarts
    // the server in place when a module it loaded changes, as under
    // `putnami serve`, which is faster than a new process.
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
        this.listening = false;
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

/** The digest of each file under `dir`, by absolute path. */
function digestFiles(dir: string): Map<string, string> {
  const digests = new Map<string, string>();
  if (!existsSync(dir)) return digests;
  for (const entry of readdirSync(dir, { recursive: true, withFileTypes: true })) {
    if (!entry.isFile()) continue;
    const file = join(entry.parentPath, entry.name);
    digests.set(file, new Bun.CryptoHasher('sha1').update(readFileSync(file)).digest('hex'));
  }
  return digests;
}

/** Whether `files` holds a file under the directory `dir`. */
function hasFileUnder(files: Set<string>, dir: string): boolean {
  const prefix = dir.endsWith('/') ? dir : `${dir}/`;
  for (const file of files) if (file.startsWith(prefix)) return true;
  return false;
}
