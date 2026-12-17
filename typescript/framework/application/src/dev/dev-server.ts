/**
 * The dev server: a project served in development with Bun alone.
 *
 * It runs the generate runner and serves the project's serve entry in a child
 * Bun process under `--watch`. After each change under `src/` it runs the
 * runner again, so a new route file answers without a manual restart. Bun's
 * watch restarts the server in place when a module it loaded changes, the
 * edited source or a generated route loader the runner rewrote; the dev
 * server stops and starts the child itself only when the runner changed what
 * Bun's watch cannot see, or the child is not running.
 *
 * When generation writes a development client, the browser opens a front
 * (`dev-front.ts`) on the port instead: it serves that client with hot updates,
 * proxies the rest to the child on a port of its own, and tells the open page
 * when the server answers again and when it fails. It runs at dev time only: a
 * production request never reaches this module.
 *
 * The dev server never picks a port for its child. Behind the front, and on
 * port 0, the child binds port 0, and the dev server learns its port from the
 * child's own ready claim, the server endpoint of the `putnami.ready` record
 * it prints on its stdout. A Bun watch reload binds a new port and claims it
 * again. Only that claim says the child serves: a listener on a port can be
 * any process.
 */
import {
  type Dirent,
  existsSync,
  type FSWatcher,
  readdirSync,
  readFileSync,
  realpathSync,
  type Stats,
  statSync,
  watch,
} from 'node:fs';
import { basename, join, resolve, sep } from 'node:path';
import { READY_LOG_KEY, type ReadyData, readyMarkerFromLogRecord } from '@putnami/runtime/jobs';
import { generate, type HookLogEvent, resolveProjectName, resolveWorkspaceRoot } from '../generate/runner';
import { parseDevError, startupFailure, syntaxError } from './dev-errors';
import { type DevError, type DevEvent, DevFront, readDevClient, readDevStylesheets } from './dev-front';

export type { DevError, DevEvent } from './dev-front';

/** How long a change waits for the changes saved with it before a cycle starts. */
export const DEV_SETTLE_MS = 30;
/** How long a stopped child has to exit on SIGTERM before it is killed: a dev restart does not drain. */
export const DEV_STOP_GRACE_MS = 300;
/** How long a started child has to claim that it listens before the cycle reports it as not started. */
export const DEV_LISTEN_TIMEOUT_MS = 60_000;
/** How long the output of a child that exited is still read for the line that says why. */
export const DEV_DRAIN_MS = 500;
/** The oldest Bun the child runs on: `--no-orphans` came with Bun 1.4. */
export const DEV_MIN_BUN = '1.4.0';

/**
 * The generated modules a running application imports: the API, page and
 * static route loaders, and the generated routes module a server serves. Bun's
 * watch reloads the server when one of them changes, and a reload starts the
 * whole application again, so it rereads every other generated file it reads
 * at start too.
 */
const RUNTIME_LOADER =
  /(^|\/)(\.(api-application|react-application|static(-\d+)?)\.gen\.tsx?|\.gen\/src\/http\/routes\.gen\.ts)$/;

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
  /**
   * The port the browser opens: the front's, or the child's without a
   * development client. 0 lets the system pick one, which
   * {@link DevServer.port} names once it is bound.
   */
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

/**
 * The port a line of the served application's output says another process
 * holds: its `startup failed` record names the port it could not bind, as
 * Bun (`Is port N in use?`) or Node (`address already in use :::N`) words
 * it. Undefined for any other line, and for a bind failure that names no port.
 */
export function takenPort(line: string): number | undefined {
  if (!line.includes('startup failed')) return undefined;
  const match = /\bIs port (\d+) in use\b|\baddress already in use \S*?:(\d+)\b/.exec(line);
  const port = Number(match?.[1] ?? match?.[2]);
  return Number.isInteger(port) && port > 0 ? port : undefined;
}

/**
 * The readiness claim a line of the served application's output carries: the
 * `putnami.ready` member of its log record, a JSON line, or one of the JSON
 * objects a text line appends. Undefined when it carries none, or an invalid
 * one.
 */
export function readyClaim(line: string): ReadyData | undefined {
  if (!line.includes(`"${READY_LOG_KEY}"`)) return undefined;
  for (const record of jsonObjectsIn(line)) {
    const claim = readyMarkerFromLogRecord(record);
    if (claim) return claim;
  }
  return undefined;
}

/** The JSON objects of `line`, outermost first: the whole line, or each one a text line appends. */
function* jsonObjectsIn(line: string): Generator<Record<string, unknown>> {
  for (let start = line.indexOf('{"'); start !== -1; start = line.indexOf('{"', start + 1)) {
    const end = objectEnd(line, start);
    if (end === -1) continue;
    let value: unknown;
    try {
      value = JSON.parse(line.slice(start, end + 1));
    } catch {
      continue;
    }
    if (value && typeof value === 'object' && !Array.isArray(value)) {
      yield value as Record<string, unknown>;
      start = end;
    }
  }
}

/** The index of the brace that closes the object opened at `start`, strings skipped; -1 when none does. */
function objectEnd(text: string, start: number): number {
  let depth = 0;
  let inString = false;
  let escaped = false;
  for (let i = start; i < text.length; i++) {
    const char = text[i];
    if (inString) {
      if (escaped) escaped = false;
      else if (char === '\\') escaped = true;
      else if (char === '"') inString = false;
    } else if (char === '"') {
      inString = true;
    } else if (char === '{') {
      depth++;
    } else if (char === '}' && --depth === 0) {
      return i;
    }
  }
  return -1;
}

/** A port a child claimed it listens on, in the order the claims came. */
interface Announcement {
  child: ReturnType<typeof Bun.spawn>;
  port: number;
  seq: number;
}

export class DevServer {
  private readonly projectRoot: string;
  private readonly entry: string;
  private readonly bun: string;
  private readonly log: (line: string) => void;
  private child: ReturnType<typeof Bun.spawn> | undefined;
  /**
   * The port the child last claimed it listens on, from its own ready record.
   * A port is the child's only while this names it: Bun's watch reloads the
   * child in place, and the reload binds and claims a port again.
   */
  private announced: Announcement | undefined;
  /** How many claims the children made: a claim's `seq` orders it among them. */
  private announcements = 0;
  /**
   * The reload of the running child the dev server expects: Bun's watch
   * freed the claimed port and has not claimed again, after the claim
   * numbered `since`. The port the child last claimed is then no one's.
   * Only a reload a cycle expects is known here: a content edit Bun's watch
   * reloads on its own, with no generated file changed, frees the claimed
   * port without notice, and a request in that window can reach whatever
   * binds that port before the new claim (doc/dev.md names the limit).
   */
  private reloading: { child: ReturnType<typeof Bun.spawn>; since: number } | undefined;
  /**
   * The child that said another process holds the person's port. It serves
   * nothing, whatever answers on the port: that is the other process.
   */
  private portTaken: ReturnType<typeof Bun.spawn> | undefined;
  private front: DevFront | undefined;
  /** The syntax error of each source file that does not parse, by path. */
  private readonly syntaxErrors = new Map<string, DevError>();
  /** Why the last cycle failed. */
  private cycleError: DevError | undefined;
  /** Why the server does not answer: it failed to start, or it exited. */
  private serverError: DevError | undefined;
  /** The error the open pages show now, as JSON. */
  private shown: string | undefined;
  /** When the server last answered again, by its ready log or the port. */
  private answeredAt = 0;
  /** The server answered while an error stood: the pages are told once it clears. */
  private serverHeld = false;
  /** The stylesheets the last generation listed, by key. */
  private stylesheets: Record<string, string> | undefined;
  private watcher: FSWatcher | undefined;
  private timer: ReturnType<typeof setTimeout> | undefined;
  private running: Promise<void> | undefined;
  /** Each file under `src/` at the last cycle, by absolute path. */
  private files: Map<string, Source> | undefined;
  /** The paths changed since the last cycle started, absolute. */
  private readonly changed = new Set<string>();
  /** The digest of each file under `.gen/` after the last successful generate step; none after a failed one. */
  private generated: Map<string, string> | undefined;
  private pending = false;
  private stopped = false;
  /** Whether the child last claimed it listens; false after a failed or superseded wait, or its exit. */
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

  /**
   * The port the browser opens: the front's, else the one the child claimed,
   * which on port 0 changes with each Bun watch reload; the option's port
   * while no child claimed one.
   */
  get port(): number {
    return this.front?.port ?? this.announced?.port ?? this.options.port;
  }

  /** The port the person chose for the child, without a front; undefined when the child binds port 0. */
  private chosenPort(): number | undefined {
    return this.front || this.options.port === 0 ? undefined : this.options.port;
  }

  /** The port the current child claimed, while it runs and its port is its own; undefined otherwise. */
  private servedPort(): number | undefined {
    const child = this.child;
    const announced = this.announced;
    if (!child || announced?.child !== child || this.portTaken === child) return undefined;
    return child.exitCode === null && child.signalCode === null ? announced.port : undefined;
  }

  /**
   * Sends `event` to every page open on the dev server, when the project has a
   * development client. Whatever bundles stylesheets announces an updated one
   * here: `broadcast({ type: 'stylesheet', href })` reloads that stylesheet alone.
   */
  broadcast(event: DevEvent): void {
    this.front?.broadcast(event);
  }

  /** Watch `src/`, generate and serve. Resolves once the first cycle has run. */
  async start(): Promise<DevCycle> {
    // Watch first, so a change saved during the first cycle runs one more.
    const sources = join(this.projectRoot, 'src');
    if (existsSync(sources)) {
      this.watcher = watch(sources, { recursive: true }, (_event, name) => {
        if (name && isScratchFile(name)) return;
        const path = name ? join(sources, name) : sources;
        // While a cycle runs, an event whose sources it listed as they are
        // adds nothing to it, and must not supersede it. FSEvents (macOS) can
        // report writes made shortly before the watch opened this way.
        if (this.running && this.files && sameSources(this.files, path)) return;
        this.schedule(path);
      });
      this.watcher.on('error', (error) => this.log(`putnami-dev: watching src/ failed: ${error.message}`));
    }
    return this.cycle();
  }

  /** Calls `listener` after each cycle, with what it reported. */
  onCycle(listener: (cycle: DevCycle) => void): void {
    this.cycleListeners.push(listener);
  }

  /**
   * Resolves, once no cycle runs, to the port the child claimed it listens
   * on; undefined when no child serves. The front forwards to no other port.
   */
  private async target(): Promise<number | undefined> {
    const deadline = Date.now() + DEV_LISTEN_TIMEOUT_MS;
    for (;;) {
      while (this.running) await this.running.catch(() => undefined);
      if (!this.reloadPending() || this.stopped || Date.now() >= deadline) return this.servedPort();
      // The reload freed the port the child claimed: wait for its new claim,
      // as a request that was refused does, rather than forward to the old port.
      await Bun.sleep(10);
    }
  }

  /** Whether the child's expected reload has not claimed a port yet, and the child still runs. */
  private reloadPending(): boolean {
    const reloading = this.reloading;
    const child = this.child;
    if (!reloading || reloading.child !== child || !child) return false;
    if (child.exitCode !== null || child.signalCode !== null || this.portTaken === child) return false;
    const announced = this.announced;
    return announced?.child === child && announced.seq <= reloading.since;
  }

  /**
   * Resolves once the child claims a port, as it does after Bun's watch
   * restarted it in place. Given the port that refused a request, it waits
   * for a claim newer than the one that named it. False when no child serves
   * or the wait times out.
   */
  private async childListens(refused?: number): Promise<boolean> {
    const stale = refused !== undefined && this.announced?.port === refused ? this.announced.seq : undefined;
    const deadline = Date.now() + DEV_LISTEN_TIMEOUT_MS;
    while (Date.now() < deadline && !this.stopped) {
      const child = this.child;
      if (!child || child.exitCode !== null || this.portTaken === child) return false;
      const announced = this.announced;
      if (announced?.child === child && announced.seq !== stale) return true;
      await Bun.sleep(10);
    }
    return false;
  }

  /** What a request gets when no child can answer it. */
  private unavailable(): Response {
    const error = this.currentError();
    const reason = error
      ? `${error.message}${error.file ? ` (${error.file}${error.line ? `:${error.line}` : ''})` : ''}`
      : 'the server is not running; it starts again after the next change';
    return new Response(`putnami-dev: ${reason}\n`, {
      status: 503,
      headers: { 'content-type': 'text/plain; charset=utf-8', 'retry-after': '1' },
    });
  }

  /** Opens the front once generation wrote a development client. */
  private async openFront(): Promise<void> {
    if (this.front || this.stopped) return;
    const client = readDevClient(this.projectRoot);
    if (!client) return;
    const front = new DevFront({
      port: this.options.port,
      html: client.html,
      replaces: client.replaces,
      target: () => this.target(),
      listening: (refused) => this.childListens(refused),
      unavailable: () => this.unavailable(),
      current: () => {
        const error = this.currentError();
        return error ? { type: 'error', error } : undefined;
      },
    });
    try {
      await front.start();
    } catch (error) {
      if ((error as { code?: string }).code === 'EADDRINUSE') {
        throw new Error(`port ${this.options.port} is in use by another process; pass --port or free it`);
      }
      throw error;
    }
    this.front = front;
  }

  /** The error the open pages show: a syntax error first, then a failed cycle, then a server that does not answer. */
  private currentError(): DevError | undefined {
    return this.syntaxErrors.values().next().value ?? this.cycleError ?? this.serverError;
  }

  /** Tells the open pages the error they show now, or that there is none any more. */
  private showError(): void {
    if (!this.front) return;
    const error = this.currentError();
    const key = error ? JSON.stringify(error) : undefined;
    if (key === this.shown) return;
    this.shown = key;
    this.front.broadcast(error ? { type: 'error', error } : { type: 'recovered' });
    if (!error && this.serverHeld) {
      // The server answered while the error stood: the page revalidates now.
      this.serverHeld = false;
      this.front.broadcast({ type: 'server' });
    }
  }

  /**
   * Tells the open pages which stylesheet replaced which since the last
   * generation. A cycle ends once the server runs on what it generated, so
   * the new stylesheet is served when a page asks for it.
   */
  private announceStylesheets(): void {
    if (!this.front) return;
    const next = readDevStylesheets(this.projectRoot);
    const previous = this.stylesheets;
    this.stylesheets = next;
    if (!previous) return;
    for (const [key, href] of Object.entries(next)) {
      const before = previous[key];
      if (before && before !== href) this.front.broadcast({ type: 'stylesheet', href, previous: before });
    }
  }

  /** Checks each source file `changed`, so a broken one names its file and line. */
  private checkSyntax(changed: Iterable<string>): void {
    for (const file of changed) {
      const error = syntaxError(this.projectRoot, file);
      if (error) this.syntaxErrors.set(file, error);
      else this.syntaxErrors.delete(file);
    }
    this.showError();
  }

  /** The server answers again, after a start, a restart or Bun's watch restart: the open pages revalidate. */
  private answered(): void {
    if (!this.front) return;
    this.answeredAt = Date.now();
    this.serverError = undefined;
    this.showError();
    // While a source does not parse or the generate step failed, the server
    // may answer with the error: the page keeps what it shows until it is
    // fixed, and the next answer revalidates it.
    if (this.currentError()) {
      this.serverHeld = true;
      return;
    }
    this.serverHeld = false;
    this.front.broadcast({ type: 'server' });
  }

  /**
   * After a cycle, tells the open pages the server answers again when its
   * own ready log did not since the cycle started: a cycle that restarted
   * nothing, whose edit Bun's watch did not reload either.
   */
  private probeAnswered(started: number): void {
    if (!this.front || this.answeredAt >= started) return;
    void this.childListens().then((listening) => {
      if (listening && this.answeredAt < started) this.answered();
    });
  }

  /** Tells the open pages whether the cycle failed. */
  private announce(cycle: DevCycle): void {
    this.cycleError =
      cycle.ok || !cycle.error ? undefined : parseDevError(this.projectRoot, cycle.error, 'dev.generate-failed');
    this.showError();
  }

  /** Stop watching and stop the served child. */
  async stop(): Promise<void> {
    this.stopped = true;
    this.watcher?.close();
    this.watcher = undefined;
    if (this.timer) clearTimeout(this.timer);
    await this.running;
    await this.stopChild();
    await this.front?.stop();
    this.front = undefined;
  }

  private schedule(path: string): void {
    if (this.stopped) return;
    this.changed.add(path);
    if (this.timer) clearTimeout(this.timer);
    this.timer = setTimeout(() => {
      this.timer = undefined;
      // A file that came and went before the cycle (a tool's temporary file)
      // is no change, nor, while a cycle runs, a path whose sources it listed
      // as they are.
      const known = this.files;
      if (known) {
        for (const path of this.changed) {
          if ((this.running || !existsSync(path)) && sameSources(known, path)) this.changed.delete(path);
        }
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
        const changed = [...this.changed];
        this.changed.clear();
        const started = Date.now();
        try {
          cycle = await this.runOnce(changed);
        } catch (error) {
          // Whatever failed, the dev server keeps watching: the next change
          // runs a full cycle again.
          const message = error instanceof Error ? error.message : String(error);
          this.generated = undefined;
          this.log(`putnami-dev: the cycle failed: ${message}`);
          cycle = { ok: false, kind: 'structural', restart: 'none', durationMs: Date.now() - started, error: message };
        }
        this.announce(cycle);
        if (cycle.ok) {
          this.announceStylesheets();
          this.probeAnswered(started);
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
  private async runOnce(saved: readonly string[]): Promise<DevCycle> {
    const started = Date.now();
    // A reload the step causes claims its port after this one.
    const claimedBefore = this.announcements;
    const known = this.files;
    const files = listFiles(join(this.projectRoot, 'src'), known);
    this.files = files;
    // The changed paths, and the files the listing found changed: an edit
    // whose event came after a listing that already held it was dropped.
    if (this.front) this.checkSyntax(new Set([...saved, ...changedFiles(known, files)]));
    const kind: DevCycle['kind'] = known && samePaths(known, files) ? 'edit' : 'structural';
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
    try {
      await this.openFront();
    } catch (error) {
      const message = `the development client cannot be served: ${(error as Error).message}`;
      this.log(`putnami-dev: ${message}`);
      return { ok: false, kind, restart: 'none', durationMs: Date.now() - started, error: message };
    }
    const changed = generated.changed.filter((file) => !NO_RUNTIME_READER.test(file.replaceAll('\\', '/')));
    const serving = this.child !== undefined && this.listening && before !== undefined;
    if (serving && changed.length === 0) {
      return { ok: true, kind, restart: 'none', durationMs: Date.now() - started };
    }
    if (serving && before && reloadsItself(changed, before)) {
      // Bun's watch reloads the server, but a reload can fail (a deleted
      // route a stale module still imports) and exit: wait for it as for a
      // restart, and start the process again if it exited.
      this.reloading = this.child ? { child: this.child, since: claimedBefore } : undefined;
      // Whatever ends the wait, the front stops holding requests for this
      // reload: a reload that never claims holds them no longer than the wait.
      const reloaded = await this.awaitReload(claimedBefore).finally(() => {
        this.reloading = undefined;
      });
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
        `putnami-dev: generated in ${durationMs}ms, ${restarting ? 'restarted' : 'serving'} on port ${this.port}`,
      );
    }
    // A child that failed reported why: it exited, the port is in use, or it
    // claimed no port in time. A superseded wait is reported by the next cycle.
    return { ok: listening === 'listening', kind, restart: 'process', durationMs };
  }

  /**
   * Waits for the server Bun's watch reloads: it claims a port after the
   * claim numbered `since`, and stays up for {@link DEV_RELOAD_GRACE_MS}
   * without a newer claim; it exits; or a new change or a stop ends the wait.
   *
   * Only the claim ends the wait. A probe of the claimed port can only hold it
   * back: a port that refuses connections says Bun's watch restarts the child
   * again, for an edit it reloaded before the step's own rewrite.
   */
  private async awaitReload(since: number): Promise<'listening' | 'exited' | 'superseded'> {
    const child = this.child;
    const deadline = Date.now() + DEV_LISTEN_TIMEOUT_MS;
    let stable: { seq: number; since: number } | undefined;
    while (Date.now() < deadline) {
      if (!child || this.child !== child || child.exitCode !== null || child.signalCode !== null) return 'exited';
      // The person's port was taken while it reloaded: a new process reports it.
      if (this.portTaken === child) return 'exited';
      if (this.stopped || this.pending || this.timer) {
        this.listening = false;
        return 'superseded';
      }
      const announced = this.announced;
      if (announced?.child === child && announced.seq > since && (await listensOn(announced.port))) {
        if (stable?.seq !== announced.seq) stable = { seq: announced.seq, since: Date.now() };
        if (Date.now() - stable.since >= DEV_RELOAD_GRACE_MS && this.announced === announced) {
          this.listening = true;
          return 'listening';
        }
      } else {
        stable = undefined;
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
        devClient: true,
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
   * Stops the child, starts a new one and resolves once it claims that it
   * listens, fails (it exits first, it reports the person's port in use, or
   * it claims no port in time), or a new change or a stop ends the wait.
   *
   * The child binds the person's port, without a front, and port 0
   * otherwise: the dev server never picks a port for it, and learns the
   * child's port from its own claim.
   */
  private async restart(): Promise<Listening> {
    // Only a first start probes: a restart frees the port by stopping its own
    // child, and probing again would delay every edit.
    const first = this.child === undefined;
    await this.stopChild();
    this.listening = false;
    // Where sockets may share a port (BSD, with SO_REUSEADDR), the child can
    // bind the wildcard beside another process's loopback listener, and claim
    // the port while localhost answers from the other process. No child of
    // this dev server runs yet: whatever accepts here is that process. The
    // probe can only fail a start; the child's claim stays the only proof
    // that it serves.
    const probed = this.chosenPort();
    if (first && probed !== undefined && probed !== 0 && (await listensOnLoopback(probed))) {
      this.log(`putnami-dev: port ${probed} is in use by another process; pass --port or free it`);
      return 'failed';
    }
    const { child, drained } = this.startChild();
    const chosen = this.chosenPort();
    const deadline = Date.now() + DEV_LISTEN_TIMEOUT_MS;
    while (Date.now() < deadline) {
      // Said by the child, and printed as it came: whatever answers on the port is the other process.
      if (this.portTaken === child) return 'failed';
      if (this.announced?.child === child) {
        this.listening = this.child === child;
        return this.listening ? 'listening' : 'failed';
      }
      if (child.exitCode !== null || child.signalCode !== null) {
        // The line that says why can come after the exit: read what is
        // left, for a while, as a descendant can hold the pipe open.
        await Promise.race([drained, Bun.sleep(DEV_DRAIN_MS)]);
        return 'failed';
      }
      // Under Bun's watch, a server whose modules throw keeps watching
      // instead of exiting: a new change or a stop ends the wait, and the
      // next cycle starts the process again.
      if (this.stopped || this.pending || this.timer) return 'superseded';
      await Bun.sleep(10);
    }
    this.log(
      `putnami-dev: the server did not claim it listens${chosen === undefined ? '' : ` on port ${chosen}`} within ${DEV_LISTEN_TIMEOUT_MS}ms; the serve entry must start a Putnami application, which announces that it serves with a putnami.ready record on stdout`,
    );
    return 'failed';
  }

  private startChild(): { child: ReturnType<typeof Bun.spawn>; drained: Promise<void> } {
    const port = this.chosenPort() ?? 0;
    const env: Record<string, string> = {};
    for (const [key, value] of Object.entries(process.env)) {
      if (value !== undefined) env[key] = value;
    }
    env['NODE_ENV'] ||= 'development';
    env['PORT'] = String(port);
    env['PUTNAMI_PROJECT_ROOT'] = this.projectRoot;
    // --no-orphans: whatever the served project spawns dies with it, so a
    // restart never leaves a process holding the port. --watch: Bun restarts
    // the server in place when a module it loaded changes, as under
    // `putnami serve`, which is faster than a new process.
    const child = Bun.spawn([this.bun, 'run', '--no-orphans', '--watch', `--port=${port}`, this.entry], {
      cwd: this.projectRoot,
      env,
      stdin: 'ignore',
      // The dev server reads the child's output, and passes it all on: the
      // child claims there the port it listens on, says when it is ready,
      // and when another process holds its port.
      stdout: 'pipe',
      stderr: 'inherit',
    });
    this.child = child;
    this.announced = undefined;
    const drained = this.follow(child.stdout as ReadableStream<Uint8Array>, process.stdout, (line) => {
      const claim = readyClaim(line);
      if (claim?.target === 'server') {
        this.claimed(child, claim);
        return;
      }
      if (claim?.target === 'workload') {
        this.answered();
        return;
      }
      const taken = takenPort(line);
      if (taken !== undefined && taken === this.chosenPort()) this.portWasTaken(child, taken);
      const failed = startupFailure(this.projectRoot, line);
      if (failed) {
        this.serverError = failed;
        this.showError();
      }
    });
    void child.exited.then((code) => {
      // Its port is no longer its own: another process can take it.
      if (this.announced?.child === child) this.announced = undefined;
      if (this.child === child) {
        this.child = undefined;
        this.listening = false;
        if (!this.stopped) {
          this.log(`putnami-dev: the server exited (${code}); it starts again after the next change`);
          this.serverError ??= {
            code: 'dev.server-exited',
            message: `the server exited (${code}); it starts again after the next change`,
          };
          this.showError();
        }
      }
    });
    return { child, drained };
  }

  /**
   * The child claimed a server endpoint: its port is the HTTP endpoint's, the
   * person's port when they chose one, which any other port does not replace.
   * On port 0 without a front, a Bun watch reload moves the port the person
   * opens, and the dev server says so.
   */
  private claimed(child: ReturnType<typeof Bun.spawn>, claim: ReadyData): void {
    if (this.child !== child) return;
    const chosen = this.chosenPort();
    const port = claim.endpoints?.find(
      (endpoint) => endpoint.scheme === 'http' && (chosen === undefined || endpoint.port === chosen),
    )?.port;
    if (port === undefined) return;
    const previous = this.announced;
    this.announced = { child, port, seq: ++this.announcements };
    if (!this.front && previous?.child === child && previous.port !== port) {
      this.log(`putnami-dev: Bun's watch reloaded the server, serving on port ${port}`);
    }
  }

  /** Passes each line of `stream` on to `out`, and hands it to `onLine`. */
  private async follow(
    stream: ReadableStream<Uint8Array>,
    out: NodeJS.WriteStream,
    onLine: (line: string) => void,
  ): Promise<void> {
    const decoder = new TextDecoder();
    let buffer = '';
    try {
      for await (const chunk of stream) {
        out.write(chunk);
        buffer += decoder.decode(chunk, { stream: true });
        let end = buffer.indexOf('\n');
        while (end !== -1) {
          onLine(buffer.slice(0, end));
          buffer = buffer.slice(end + 1);
          end = buffer.indexOf('\n');
        }
      }
    } catch {
      // The child is gone: nothing more to read.
    }
  }

  /**
   * The child said another process holds the person's port: what answers on
   * it is the other process, never this child. Said once per child; a start
   * that waits for the child fails.
   */
  private portWasTaken(child: ReturnType<typeof Bun.spawn>, port: number): void {
    if (this.portTaken === child) return;
    this.portTaken = child;
    if (this.announced?.child === child) this.announced = undefined;
    if (this.child === child) this.listening = false;
    this.log(`putnami-dev: port ${port} is in use by another process; pass --port or free it`);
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

/**
 * Whether a process accepts TCP connections on the loopback `port`. It never
 * says which process: only a refusal tells the dev server something about its
 * child.
 */
async function listensOn(port: number, hostname = '127.0.0.1'): Promise<boolean> {
  try {
    const socket = await Bun.connect({ hostname, port, socket: { data() {} } });
    socket.end();
    return true;
  } catch {
    return false;
  }
}

/** Whether a process accepts TCP connections on `port` at 127.0.0.1 or ::1, the two forms `localhost` resolves to. */
async function listensOnLoopback(port: number): Promise<boolean> {
  const answers = await Promise.all([listensOn(port, '127.0.0.1'), listensOn(port, '::1')]);
  return answers.some(Boolean);
}

/** A source file as a listing saw it: its stat, and the digest of its content. */
interface Source {
  stat: string;
  digest: string;
  /**
   * Modified within a timestamp tick of when it was hashed: a write of the
   * same size in that tick keeps its stat, so its digest is never reused.
   */
  racy: boolean;
}

/** The coarsest file timestamp a digest is kept across: 2 s, as FAT stores it. */
const TIMESTAMP_TICK_NS = 2_000_000_000n;

/**
 * Every source file under `dir`, by absolute path, without editor scratch
 * files; none when it does not exist. A file whose stat is the one `previous`
 * lists keeps its digest, so a cycle hashes only the files that changed.
 */
function listFiles(dir: string, previous?: ReadonlyMap<string, Source>): Map<string, Source> {
  const files = new Map<string, Source>();
  let entries: Dirent[];
  try {
    entries = readdirSync(dir, { recursive: true, withFileTypes: true });
  } catch {
    return files;
  }
  for (const entry of entries) {
    if (!entry.isFile() || isScratchFile(entry.name)) continue;
    const file = join(entry.parentPath, entry.name);
    // A file gone since the directory was read is not listed; the others still are.
    const source = readSource(file, previous?.get(file));
    if (source) files.set(file, source);
  }
  return files;
}

/** The source at `file`, reusing `previous` when its stat did not change; undefined when it is no regular file. */
function readSource(file: string, previous?: Source): Source | undefined {
  try {
    const stat = statSync(file, { bigint: true });
    if (!stat.isFile()) return undefined;
    const key = `${stat.ino}:${stat.size}:${stat.mtimeNs}:${stat.ctimeNs}`;
    if (previous?.stat === key && !previous.racy) return previous;
    const hashedAt = BigInt(Date.now()) * 1_000_000n;
    return { stat: key, digest: digestFile(file), racy: hashedAt - stat.mtimeNs < TIMESTAMP_TICK_NS };
  } catch {
    return undefined;
  }
}

function digestFile(file: string): string {
  return new Bun.CryptoHasher('sha1').update(readFileSync(file)).digest('hex');
}

function samePaths(a: ReadonlyMap<string, Source>, b: ReadonlyMap<string, Source>): boolean {
  if (a.size !== b.size) return false;
  for (const file of a.keys()) if (!b.has(file)) return false;
  return true;
}

/** The files added, removed or changed from `before` to `after`; none before a first listing. */
function changedFiles(before: ReadonlyMap<string, Source> | undefined, after: ReadonlyMap<string, Source>): string[] {
  if (!before) return [];
  const changed = [...after].filter(([file, source]) => before.get(file)?.digest !== source.digest).map(([f]) => f);
  for (const file of before.keys()) if (!after.has(file)) changed.push(file);
  return changed;
}

/**
 * Whether the sources at `path`, a file or a directory, are the ones `known`
 * lists there, with the same contents: an event that names it changed nothing.
 */
function sameSources(known: ReadonlyMap<string, Source>, path: string): boolean {
  let stat: Stats | undefined;
  try {
    stat = statSync(path);
  } catch {
    stat = undefined;
  }
  if (stat?.isFile()) {
    const listed = known.get(path);
    return listed !== undefined && readSource(path, listed)?.digest === listed.digest;
  }
  // Neither a file nor a directory (a FIFO, a socket): no source.
  if (stat && !stat.isDirectory()) return !known.has(path);
  // A listed file that is gone, or became a directory, changed.
  if (known.has(path)) return false;
  // A directory, or a path that is gone: the files listed under it.
  const now = stat ? listFiles(path, known) : new Map<string, Source>();
  const prefix = path.endsWith(sep) ? path : `${path}${sep}`;
  let listed = 0;
  for (const [file, source] of known) {
    if (file === path) return false;
    if (!file.startsWith(prefix)) continue;
    if (now.get(file)?.digest !== source.digest) return false;
    listed += 1;
  }
  return listed === now.size;
}

/** The digest of each file under `dir`, by absolute path. */
function digestFiles(dir: string): Map<string, string> {
  const digests = new Map<string, string>();
  if (!existsSync(dir)) return digests;
  for (const entry of readdirSync(dir, { recursive: true, withFileTypes: true })) {
    if (!entry.isFile()) continue;
    const file = join(entry.parentPath, entry.name);
    digests.set(file, digestFile(file));
  }
  return digests;
}
