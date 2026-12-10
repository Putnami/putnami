#!/usr/bin/env bun
/**
 * What one request of a Putnami service costs its server: CPU time, bytes
 * allocated and collections, and the live heap after a full collection,
 * compared with a committed baseline.
 *
 *   bun typescript/bench/request-cpu/request-cpu.ts [flags]
 *
 * It serves the bench's own subject (`subject/`, the users routes of the
 * 06-database sample, mirrored) in production mode in each configuration
 * (`bare`, `matched`, see `subject/serve.ts`), drives four routes and a mix of the four
 * with keep-alive load from a separate process, and around each measured
 * window reads the server's CPU time from `/proc/<pid>/stat` and the
 * collections JavaScriptCore logs (`BUN_JSC_logGC=1`): each collection an
 * allocation starts prints the bytes allocated in its cycle, so their sum over
 * the window, divided by the requests the window completed, is the bytes
 * allocated per request. Each configuration runs two servers, two passes:
 * CPU time, collections and live heap come from the server as shipped; bytes
 * allocated from a second one whose Bun collection timer is off
 * (`BUN_GC_TIMER_DISABLE=1`), so that an allocation starts every collection.
 * Rounds rotate the configuration and route order, and the result is the
 * median of the rounds. The bench runs its own throwaway PostgreSQL cluster
 * and removes it at the end, unless `--database-url` names a database; there
 * it only deletes the rows it wrote.
 *
 * CPU time is machine-dependent: it compares runs on one host, and a
 * request-path change quotes its numbers against `main` measured the same way
 * (see README.md). Bytes allocated per request repeat within 2 % between
 * runs of the same allocation mode and Bun (README.md, A/A band), and the
 * bench compares them only then.
 *
 * Flags:
 *   --configs LIST                    configurations, comma-separated: default, bare, matched, off (bare,matched)
 *   --rounds N                        rounds, each over every configuration and route (default 3)
 *   --seconds S                       measured seconds of the CPU pass per route and round (default 10)
 *   --alloc-seconds S                 measured seconds of the allocation pass per route and round (default 5)
 *   --warmup S                        unmeasured seconds before each window (default 3)
 *   --connections C                   concurrent keep-alive connections (default 64)
 *   --baseline PATH                   baseline to compare with (default request-cpu.baseline.json)
 *   --write-baseline                  write this run as the baseline instead of comparing
 *   --max-regression-percent P        exit 1 when a route costs more than P % CPU over the baseline
 *   --max-bytes-regression-percent P  exit 1 when a route allocates more than P % over the baseline
 *   --json                            print the result as one JSON object
 *   --no-pin                          do not pin the CPU pass's server and the load (the allocation pass stays pinned)
 *   --database-url URL                use this database instead of a throwaway cluster
 *   --routes compiled|generated       serve the compiled routes (default) or the routes generated for each configuration
 */

import { type Subprocess, spawn, spawnSync } from 'bun';
import {
  chmodSync,
  chownSync,
  existsSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from 'node:fs';
import { cpus, loadavg, tmpdir } from 'node:os';
import { join } from 'node:path';
import { HEAP_LINE_PREFIX } from './subject/heap-line';

const WORKSPACE_ROOT = join(import.meta.dir, '..', '..', '..');
const SUBJECT = join(import.meta.dir, 'subject', 'serve.ts');
const HEAP_PROBE = join(import.meta.dir, 'subject', 'heap-probe.ts');
const DEFAULT_BASELINE = join(import.meta.dir, 'request-cpu.baseline.json');
const CLOCK_TICK_US = 10_000; // USER_HZ = 100 on Linux
/** A pause after each load, so the server ends the window idle and logs the collections it owes. */
const SETTLE_MS = 200;
/** The share of an allocation window's collections that may log no bytes before the window fails. */
const MAX_UNLOGGED_SHARE = 0.05;
const ROUTES = ['health', 'get', 'list', 'insert'] as const;
/** Each route alone, then `mixed`: the four in turn over one connection pool. A run measures them by default, and the baseline holds them. */
export const SCENARIOS = [...ROUTES, 'mixed'] as const;
/**
 * The answers the server gives at a route's path without its handler's own
 * method, measured on demand (`--scenarios`): `head` (HEAD of the get route),
 * `options` (OPTIONS of it) and `wrong` (a PUT it does not serve, 405).
 */
export const METHOD_SCENARIOS = ['head', 'options', 'wrong'] as const;
export const ALL_SCENARIOS = [...SCENARIOS, ...METHOD_SCENARIOS] as const;
export const CONFIGS = ['default', 'bare', 'matched', 'off'] as const;
/** Every row the bench writes has an email under this domain, so it deletes nothing else. */
const BENCH_DOMAIN = '@request-cpu.bench.example';
const LOAD_PREFIX = 'load-';
type RouteName = (typeof ROUTES)[number];
/** A scenario every run measures and every baseline holds. */
export type CoreScenario = (typeof SCENARIOS)[number];
export type MethodScenario = (typeof METHOD_SCENARIOS)[number];
export type Scenario = CoreScenario | MethodScenario;
export type Config = (typeof CONFIGS)[number];

/** One route as the load process sends it. */
interface RouteRequest {
  method: 'GET' | 'POST' | 'HEAD' | 'OPTIONS' | 'PUT';
  path: string;
  /** For an insert: a body made unique per request from a counter. */
  insert?: boolean;
  expectStatus: number;
}

interface LoadResult {
  requests: number;
  errors: number;
}

interface Options {
  configs: Config[];
  scenarios: Scenario[];
  rounds: number;
  seconds: number;
  allocSeconds: number;
  warmup: number;
  connections: number;
  baseline: string;
  writeBaseline: boolean;
  maxRegressionPercent?: number;
  maxBytesRegressionPercent?: number;
  json: boolean;
  pin: boolean;
  databaseUrl?: string;
  /** `generated`: each configuration serves the routes generated for its shape (`http({ routes })`). */
  routes: RouteMode;
}

/** What one scenario costs per request, median of the rounds. */
export interface ScenarioCost {
  /** Server CPU time (user + system), in microseconds. */
  cpuUs: number;
  /** Bytes the collections of the window report as allocated in their cycles. */
  bytes: number;
  /** Eden and full collections per 100 000 requests. */
  edenPer100k: number;
  fullPer100k: number;
  /** Collections of the window that logged no allocated bytes: `bytes` misses their cycles. */
  unlogged: number;
}

/** The heap a configuration keeps alive, after a full collection at the end of each round. */
export interface LiveHeap {
  bytes: number;
  objects: number;
}

export interface ConfigResult {
  /** Every core scenario in a baseline; a method scenario when the run measured it. */
  scenarios: Record<CoreScenario, ScenarioCost> & Partial<Record<MethodScenario, ScenarioCost>>;
  liveHeap: LiveHeap;
}

export interface Baseline {
  version: 2;
  /** What this file measures and how, for a reader of the file alone. */
  method: string;
  recorded: {
    commit: string;
    date: string;
    bun: string;
    postgres: string;
    cpus: number;
    cpuModel: string;
    pinned: boolean;
    load1: number;
  };
  settings: { rounds: number; seconds: number; allocSeconds: number; warmup: number; connections: number };
  /**
   * How the allocation pass's server ran, which the bytes depend on: the CPUs
   * it saw decide JavaScriptCore's collector and compiler threads. Bytes
   * compare only between runs of the same mode and the same Bun.
   */
  allocMode: AllocMode;
  /** The routes the run served (`--routes`); a baseline that names none served the compiled routes. */
  routes?: RouteMode;
  configs: Partial<Record<Config, ConfigResult>>;
}

/** The routes a run serves: the compiled routes, or the routes generated for each configuration. */
export type RouteMode = 'compiled' | 'generated';

/** The routes `baseline` was measured on. */
export function baselineRoutes(baseline: Pick<Baseline, 'routes'>): RouteMode {
  return baseline.routes ?? 'compiled';
}

/** `pinned-1-cpu` when the host can pin the server to one CPU, `unpinned-<n>-cpus` otherwise. */
export type AllocMode = `pinned-1-cpu` | `unpinned-${number}-cpus`;

export function allocModeOf(canPin: boolean, cpuCount: number): AllocMode {
  return canPin ? 'pinned-1-cpu' : `unpinned-${cpuCount}-cpus`;
}

const SCENARIO_KEYS = ['cpuUs', 'bytes', 'edenPer100k', 'fullPer100k', 'unlogged'] as const;

/**
 * The committed baseline, checked: its version, its shape, and the
 * configurations this run measures. A string says why it cannot be compared.
 */
export function readBaseline(text: string | undefined, configs: readonly Config[]): Baseline | string {
  if (text === undefined) return 'no baseline file';
  let data: unknown;
  try {
    data = JSON.parse(text);
  } catch {
    return 'the baseline is not JSON';
  }
  const baseline = data as Partial<Baseline> | null;
  if (baseline?.version !== 2) return `the baseline has version ${String(baseline?.version)}, not 2`;
  const recorded = baseline.recorded as Record<string, unknown> | undefined;
  if (
    typeof recorded?.['bun'] !== 'string' ||
    typeof recorded['cpus'] !== 'number' ||
    typeof recorded['cpuModel'] !== 'string'
  ) {
    return 'the baseline records no host';
  }
  if (typeof baseline.allocMode !== 'string') return 'the baseline records no allocation mode';
  for (const config of configs) {
    const result = baseline.configs?.[config];
    if (!result) return `the baseline has no ${config} configuration`;
    for (const scenario of SCENARIOS) {
      const cost = result.scenarios?.[scenario] as unknown as Record<string, unknown> | undefined;
      if (
        !cost ||
        SCENARIO_KEYS.some((key) => typeof cost[key] !== 'number' || !Number.isFinite(cost[key] as number))
      ) {
        return `the baseline's ${config} ${scenario} is not a measure`;
      }
    }
    if (typeof result.liveHeap?.bytes !== 'number' || typeof result.liveHeap.objects !== 'number') {
      return `the baseline's ${config} has no live heap`;
    }
  }
  return baseline as Baseline;
}

/** Why the bytes of this run do not compare with the baseline's, or nothing when they do. */
export function bytesMismatch(baseline: Baseline, allocMode: AllocMode, bun: string): string | undefined {
  if (baseline.allocMode !== allocMode) {
    return `the baseline's allocation pass ran ${baseline.allocMode}, this one ${allocMode}`;
  }
  if (baseline.recorded.bun !== bun) return `the baseline ran Bun ${baseline.recorded.bun}, this run Bun ${bun}`;
  return undefined;
}

// ---------------------------------------------------------------------------
// The collection log.
// ---------------------------------------------------------------------------

const COLLECTION = /=> (Eden|Full)Collection, /;
const CYCLE_BYTES = /ca=([\d.]+)kb/;
const REQUESTED = /^Requesting GC because bytes allocated this cycle: (\d+) /;

/** Running totals of the collections a server has logged. */
export interface GcTotals {
  /** Bytes the collections report as allocated in their cycles. */
  bytes: number;
  eden: number;
  full: number;
  /** Collections whose line carries no allocated bytes: a timer or an explicit call started them. */
  unmeasured: number;
}

/**
 * Reads a `BUN_JSC_logGC=1` log line by line. Each collection's `START` line
 * names its kind; the bytes allocated in the cycle it ends come from its `ca=`
 * field (in KiB), which JavaScriptCore prints only when it collects
 * concurrently, or else from the `Requesting GC because bytes allocated this
 * cycle` line just before it, which it prints when an allocation starts the
 * collection, as it does under load.
 */
export class GcLog {
  readonly totals: GcTotals = { bytes: 0, eden: 0, full: 0, unmeasured: 0 };
  private requested: number | undefined;

  /** Whether the line belongs to the collection log. */
  read(line: string): boolean {
    const requested = REQUESTED.exec(line);
    if (requested) {
      this.requested = Number(requested[1]);
      return true;
    }
    const collection = COLLECTION.exec(line);
    if (collection) {
      const cycle = CYCLE_BYTES.exec(line);
      const bytes = cycle ? Number(cycle[1]) * 1024 : this.requested;
      this.requested = undefined;
      this.totals[collection[1] === 'Eden' ? 'eden' : 'full']++;
      if (bytes === undefined) this.totals.unmeasured++;
      else this.totals.bytes += bytes;
      return true;
    }
    return line.startsWith('[GC<') || line.startsWith('GC END');
  }
}

/** What one window cost per request, from the CPU time and the collection totals around it. */
export function windowCost(requests: number, cpuUs: number, before: GcTotals, after: GcTotals): ScenarioCost {
  return {
    cpuUs: cpuUs / requests,
    bytes: (after.bytes - before.bytes) / requests,
    edenPer100k: ((after.eden - before.eden) * 100_000) / requests,
    fullPer100k: ((after.full - before.full) * 100_000) / requests,
    unlogged: after.unmeasured - before.unmeasured,
  };
}

// ---------------------------------------------------------------------------
// Load process: `request-cpu.ts --load <json>` runs in its own process, so its
// CPU never lands on the server's.
// ---------------------------------------------------------------------------

async function runLoad(spec: { url: string; routes: RouteRequest[]; seconds: number; connections: number }) {
  const { url, routes, seconds, connections } = spec;
  const deadline = performance.now() + seconds * 1000;
  let requests = 0;
  let errors = 0;
  let counter = 0;
  let turn = 0;
  const prefix = `${LOAD_PREFIX}${process.pid}-${Date.now()}`;
  const worker = async () => {
    while (performance.now() < deadline) {
      // One route alone, or the routes of the mix in turn across every connection.
      const route = routes[turn++ % routes.length] as RouteRequest;
      const init: RequestInit = { method: route.method };
      if (route.insert) {
        const n = counter++;
        init.headers = { 'content-type': 'application/json' };
        init.body = JSON.stringify({ email: `${prefix}-${n}${BENCH_DOMAIN}`, name: `Bench ${n}`, age: 30 });
      }
      try {
        init.signal = AbortSignal.timeout(10_000);
        const response = await fetch(url + route.path, init);
        await response.arrayBuffer();
        if (response.status === route.expectStatus) requests++;
        else errors++;
      } catch {
        errors++;
      }
    }
  };
  await Promise.all(Array.from({ length: connections }, worker));
  process.stdout.write(`${JSON.stringify({ requests, errors } satisfies LoadResult)}\n`);
}

// ---------------------------------------------------------------------------
// Orchestration.
// ---------------------------------------------------------------------------

export function parseOptions(argv: string[]): Options {
  const options: Options = {
    configs: ['bare', 'matched'],
    scenarios: [...SCENARIOS],
    rounds: 3,
    seconds: 10,
    allocSeconds: 5,
    warmup: 3,
    connections: 64,
    baseline: DEFAULT_BASELINE,
    writeBaseline: false,
    json: false,
    pin: true,
    routes: 'compiled',
  };
  const number = (flag: string, raw: string | undefined) => {
    const value = Number(raw);
    if (raw === undefined || !Number.isFinite(value) || value <= 0) throw new Error(`${flag} needs a positive number`);
    return value;
  };
  for (let i = 0; i < argv.length; i++) {
    const flag = argv[i];
    switch (flag) {
      case '--configs': {
        const list = (argv[++i] ?? '').split(',').filter(Boolean);
        const unknown = list.filter((name) => !(CONFIGS as readonly string[]).includes(name));
        if (list.length === 0 || unknown.length > 0) {
          throw new Error(`--configs takes a comma-separated list of ${CONFIGS.join(', ')}`);
        }
        options.configs = [...new Set(list)] as Config[];
        break;
      }
      case '--scenarios': {
        const list = (argv[++i] ?? '').split(',').filter(Boolean);
        const unknown = list.filter((name) => !(ALL_SCENARIOS as readonly string[]).includes(name));
        if (list.length === 0 || unknown.length > 0) {
          throw new Error(`--scenarios takes a comma-separated list of ${ALL_SCENARIOS.join(', ')}`);
        }
        options.scenarios = ALL_SCENARIOS.filter((name) => list.includes(name));
        break;
      }
      case '--rounds':
        options.rounds = number(flag, argv[++i]);
        break;
      case '--seconds':
        options.seconds = number(flag, argv[++i]);
        break;
      case '--alloc-seconds':
        options.allocSeconds = number(flag, argv[++i]);
        break;
      case '--warmup':
        options.warmup = number(flag, argv[++i]);
        break;
      case '--connections':
        options.connections = number(flag, argv[++i]);
        break;
      case '--baseline':
        options.baseline = argv[++i] ?? '';
        break;
      case '--write-baseline':
        options.writeBaseline = true;
        break;
      case '--max-regression-percent':
        options.maxRegressionPercent = number(flag, argv[++i]);
        break;
      case '--max-bytes-regression-percent':
        options.maxBytesRegressionPercent = number(flag, argv[++i]);
        break;
      case '--json':
        options.json = true;
        break;
      case '--no-pin':
        options.pin = false;
        break;
      case '--routes': {
        const routes = argv[++i];
        if (routes !== 'compiled' && routes !== 'generated') throw new Error('--routes takes compiled or generated');
        options.routes = routes;
        break;
      }
      case '--database-url':
        options.databaseUrl = argv[++i];
        if (!options.databaseUrl) throw new Error('--database-url needs a URL');
        break;
      default:
        throw new Error(`unknown flag ${flag}`);
    }
  }
  return options;
}

function log(message: string) {
  process.stderr.write(`${message}\n`);
}

/** User plus system CPU time of a process, in microseconds. */
export function processCpuUs(stat: string): number {
  const fields = stat.slice(stat.lastIndexOf(')') + 2).split(' ');
  return (Number(fields[11]) + Number(fields[12])) * CLOCK_TICK_US;
}

function cpuUs(pid: number): number {
  return processCpuUs(readFileSync(`/proc/${pid}/stat`, 'utf8'));
}

export function median(values: number[]): number {
  const sorted = values.toSorted((a, b) => a - b);
  const mid = sorted.length >> 1;
  return sorted.length % 2 ? (sorted[mid] as number) : ((sorted[mid - 1] as number) + (sorted[mid] as number)) / 2;
}

/** The order of a round: round r starts r places further. */
export function roundOrder<T>(items: readonly T[], round: number): T[] {
  const shift = round % items.length;
  return [...items.slice(shift), ...items.slice(0, shift)];
}

async function freePort(): Promise<number> {
  const server = Bun.listen({ hostname: '127.0.0.1', port: 0, socket: { data() {} } });
  const { port } = server;
  server.stop(true);
  return port;
}

function postgresBinDir(): string {
  if (process.env['PG_BIN']) return process.env['PG_BIN'];
  const root = '/usr/lib/postgresql';
  if (existsSync(root)) {
    const versions = readdirSync(root)
      .filter((v) => existsSync(join(root, v, 'bin', 'initdb')))
      .sort((a, b) => Number(b) - Number(a));
    if (versions.length > 0) return join(root, versions[0] as string, 'bin');
  }
  const found = spawnSync(['sh', '-c', 'command -v initdb']).stdout.toString().trim();
  if (found) return join(found, '..');
  throw new Error('no PostgreSQL found: set DATABASE_URL, or PG_BIN to the directory holding initdb and pg_ctl');
}

/** A throwaway PostgreSQL cluster; PostgreSQL refuses root, so under root it runs as `postgres`. */
async function startPostgres(): Promise<{ url: string; stop: () => void }> {
  const bin = postgresBinDir();
  const asRoot = process.getuid?.() === 0;
  const run = (cmd: string[]) => {
    const full = asRoot ? ['runuser', '-u', 'postgres', '--', ...cmd] : cmd;
    const result = spawnSync(full, { stdout: 'pipe', stderr: 'pipe' });
    if (result.exitCode !== 0) throw new Error(`${cmd[0]} failed: ${result.stderr.toString()}`);
  };
  const dir = mkdtempSync(join(tmpdir(), 'putnami-request-cpu-'));
  const dataDir = join(dir, 'data');
  if (asRoot) {
    const pg = spawnSync(['id', '-u', 'postgres']).stdout.toString().trim();
    const pgGroup = spawnSync(['id', '-g', 'postgres']).stdout.toString().trim();
    chownSync(dir, Number(pg), Number(pgGroup));
    chmodSync(dir, 0o700);
  }
  const port = await freePort();
  try {
    run([join(bin, 'initdb'), '-D', dataDir, '-U', 'postgres', '-A', 'trust', '--no-sync']);
  } catch (error) {
    rmSync(dir, { recursive: true, force: true });
    throw error;
  }
  const remove = () => {
    try {
      run([join(bin, 'pg_ctl'), '-D', dataDir, '-m', 'fast', '-w', 'stop']);
    } catch {
      // Not started, or already stopped: the directory goes either way.
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  };
  try {
    run([
      join(bin, 'pg_ctl'),
      '-D',
      dataDir,
      '-l',
      join(dir, 'server.log'),
      '-w',
      '-o',
      `-p ${port} -k ${dir} -c listen_addresses=127.0.0.1 -c fsync=off -c synchronous_commit=off`,
      'start',
    ]);
    run([join(bin, 'createdb'), '-h', '127.0.0.1', '-p', String(port), '-U', 'postgres', 'bench']);
  } catch (error) {
    remove();
    throw error;
  }
  return { url: `postgres://postgres@127.0.0.1:${port}/bench`, stop: remove };
}

function pinned(cpuList: string | undefined, cmd: string[]): string[] {
  return cpuList ? ['taskset', '-c', cpuList, ...cmd] : cmd;
}

/**
 * A server runs one of two passes. The `cpu` pass serves as shipped: its CPU
 * time, collections and live heap are measured. The `alloc` pass turns Bun's
 * collection timer off (`BUN_GC_TIMER_DISABLE=1`): on one or two CPUs, as
 * pinned, the collections it starts, about one a second, log no allocated
 * bytes, so their share would follow the host's throughput. Without it, an allocation starts every collection under
 * load, and each logs the bytes of its cycle: its bytes allocated are measured.
 */
export type Pass = 'cpu' | 'alloc';

/** A served configuration: its process, its URL, its collection totals and its live heap on demand. */
interface Served {
  config: Config;
  pass: Pass;
  server: Subprocess;
  url: string;
  gc: GcTotals;
  liveHeap(): Promise<LiveHeap>;
}

/** The environment of the subject in `config`, on `port`. */
function subjectEnv(config: Config, databaseUrl: string, port: number): Record<string, string | undefined> {
  return {
    ...process.env,
    NODE_ENV: 'production',
    PORT: String(port),
    DATABASE_URL: databaseUrl,
    PUTNAMI_PROJECT_ROOT: import.meta.dir,
    REQUEST_CPU_CONFIG: config,
    // A binding set in the caller's environment would point the server at another database.
    DATABASE_BINDINGS: undefined,
  };
}

/**
 * Writes the routes generated for the shape of the subject in `config` to
 * `path`, as a build would: the subject starts, emits them and exits.
 */
async function emitSubjectRoutes(config: Config, databaseUrl: string, path: string): Promise<void> {
  const emit = spawnSync([process.execPath, 'run', '--no-install', SUBJECT], {
    cwd: import.meta.dir,
    env: { ...subjectEnv(config, databaseUrl, await freePort()), REQUEST_CPU_EMIT_ROUTES: path },
  });
  if (emit.exitCode !== 0 || !existsSync(path)) {
    throw new Error(`${config}: the subject wrote no generated routes:\n${emit.stderr.toString().slice(-4000)}`);
  }
}

async function startServer(
  config: Config,
  pass: Pass,
  databaseUrl: string,
  cpuList: string | undefined,
  routes?: string,
): Promise<Served> {
  const port = await freePort();
  const server = spawn(
    pinned(cpuList, [
      process.execPath,
      'run',
      '--no-orphans',
      '--no-install',
      '--smol',
      '--preload',
      HEAP_PROBE,
      SUBJECT,
    ]),
    {
      cwd: import.meta.dir,
      env: {
        ...subjectEnv(config, databaseUrl, port),
        BUN_JSC_logGC: '1',
        BUN_GC_TIMER_DISABLE: pass === 'alloc' ? '1' : undefined,
        REQUEST_CPU_ROUTES: routes,
      },
      stdout: 'pipe',
      stderr: 'pipe',
    },
  );
  // Count the collections as they are logged, keep the last other output for an
  // error, and keep draining so the server never blocks on a full pipe.
  const gcLog = new GcLog();
  const heapWaiters: ((heap: LiveHeap) => void)[] = [];
  let output = '';
  const onLine = (line: string) => {
    if (gcLog.read(line)) return;
    if (line.startsWith(HEAP_LINE_PREFIX)) {
      const stats = JSON.parse(line.slice(HEAP_LINE_PREFIX.length)) as { heapSize: number; objectCount: number };
      heapWaiters.shift()?.({ bytes: stats.heapSize, objects: stats.objectCount });
    } else {
      output = `${output}${line}\n`.slice(-4000);
    }
  };
  const drain = async (stream: ReadableStream<Uint8Array>) => {
    const decoder = new TextDecoder();
    let pending = '';
    for await (const chunk of stream) {
      const lines = (pending + decoder.decode(chunk, { stream: true })).split('\n');
      pending = lines.pop() ?? '';
      for (const line of lines) onLine(line);
    }
  };
  void drain(server.stdout);
  void drain(server.stderr);
  const liveHeap = async () => {
    const heap = new Promise<LiveHeap>((resolve) => heapWaiters.push(resolve));
    server.kill('SIGUSR2');
    let timer: ReturnType<typeof setTimeout> | undefined;
    const timeout = new Promise<never>((_, reject) => {
      timer = setTimeout(() => reject(new Error(`${config}: the server printed no live heap within 30 s`)), 30_000);
    });
    try {
      return await Promise.race([heap, timeout]);
    } finally {
      clearTimeout(timer);
    }
  };
  const url = `http://127.0.0.1:${port}`;
  const deadline = Date.now() + 60_000;
  while (Date.now() < deadline) {
    if (server.exitCode !== null) {
      await Bun.sleep(100);
      throw new Error(`the ${config} server exited before it served:\n${output}`);
    }
    let served = false;
    try {
      served = (await fetch(`${url}/healthz`, { signal: AbortSignal.timeout(2000) })).ok;
    } catch {}
    if (served) {
      // A server that falls back to its compiled routes would measure them under the generated label.
      if (routes !== undefined && output.includes('generated routes not served')) {
        server.kill();
        throw new Error(`the ${config} server did not serve its generated routes:\n${output}`);
      }
      return { config, pass, server, url, gc: gcLog.totals, liveHeap };
    }
    await Bun.sleep(100);
  }
  server.kill();
  throw new Error(`the ${config} server did not serve /healthz within 60 s:\n${output}`);
}

/** Load processes in flight, killed when the bench is interrupted. */
const running = new Set<Subprocess>();

async function load(
  url: string,
  routes: RouteRequest[],
  seconds: number,
  connections: number,
  cpuList: string | undefined,
): Promise<LoadResult> {
  const spec = JSON.stringify({ url, routes, seconds, connections });
  const proc = spawn(pinned(cpuList, [process.execPath, import.meta.path, '--load', spec]), {
    stdout: 'pipe',
    stderr: 'inherit',
  });
  running.add(proc);
  const out = await new Response(proc.stdout).text();
  await proc.exited;
  running.delete(proc);
  if (proc.exitCode !== 0) throw new Error(`the load process failed (exit ${proc.exitCode})`);
  return JSON.parse(out.trim()) as LoadResult;
}

async function seed(url: string): Promise<string> {
  let id = '';
  const run = `seed-${process.pid}-${Date.now()}-`;
  for (let i = 0; i < 20; i++) {
    const response = await fetch(`${url}/users`, {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ email: `${run}${i}${BENCH_DOMAIN}`, name: `Seed ${i}`, age: 20 + i }),
    });
    if (response.status !== 201) throw new Error(`seeding failed: ${response.status} ${await response.text()}`);
    id = ((await response.json()) as { user: { id: string } }).user.id;
  }
  return id;
}

/**
 * Whether the measured code differs from the commit: the framework and samples
 * under `typescript/`, and the bench's own subject. The bench's tooling is not
 * measured code. Two reads, because a pathspec exclusion wins over any
 * inclusion beneath it.
 */
export function measuredTreeDirty(root: string): boolean {
  const changed = (pathspec: string[]) =>
    spawnSync(['git', 'status', '--porcelain', '--', ...pathspec], { cwd: root })
      .stdout.toString()
      .trim() !== '';
  return changed(['typescript', ':(exclude)typescript/bench']) || changed(['typescript/bench/request-cpu/subject']);
}

function gitCommit(): string {
  const result = spawnSync(['git', 'rev-parse', '--short=10', 'HEAD'], { cwd: WORKSPACE_ROOT });
  if (result.exitCode !== 0) return 'unknown';
  return `${result.stdout.toString().trim()}${measuredTreeDirty(WORKSPACE_ROOT) ? '-dirty' : ''}`;
}

/**
 * The request of a method scenario at `path`, and the status the
 * configuration answers it with: HEAD and OPTIONS are answered where the
 * server handles them (`default` and `matched`), 404 where it does not
 * (`httpMethods: false`); a method the path does not serve is 405 in every
 * configuration.
 */
export function methodRequest(scenario: MethodScenario, config: Config, path: string): RouteRequest {
  const handled = config === 'default' || config === 'matched';
  if (scenario === 'head') return { method: 'HEAD', path, expectStatus: handled ? 200 : 404 };
  if (scenario === 'options') return { method: 'OPTIONS', path, expectStatus: handled ? 204 : 404 };
  return { method: 'PUT', path, expectStatus: 405 };
}

export interface ComparedRow extends ScenarioCost {
  config: Config;
  scenario: Scenario;
  baseline?: ScenarioCost;
  cpuDeltaPercent?: number;
  bytesDeltaPercent?: number;
}

export function compare(
  current: Partial<Record<Config, ConfigResult>>,
  baseline: Partial<Record<Config, ConfigResult>> | undefined,
  bytesComparable = true,
): ComparedRow[] {
  const rows: ComparedRow[] = [];
  for (const config of CONFIGS) {
    const result = current[config];
    if (!result) continue;
    for (const scenario of ALL_SCENARIOS) {
      const cost = result.scenarios[scenario];
      if (!cost) continue;
      const before = baseline?.[config]?.scenarios[scenario];
      rows.push(
        before
          ? {
              config,
              scenario,
              ...cost,
              baseline: before,
              cpuDeltaPercent: ((cost.cpuUs - before.cpuUs) / before.cpuUs) * 100,
              bytesDeltaPercent: bytesComparable ? ((cost.bytes - before.bytes) / before.bytes) * 100 : undefined,
            }
          : { config, scenario, ...cost },
      );
    }
  }
  return rows;
}

/** The medians of a configuration's rounds, rounded for print and storage. */
export function summarize(samples: Partial<Record<Scenario, ScenarioCost[]>>, heaps: LiveHeap[]): ConfigResult {
  const measured = ALL_SCENARIOS.filter((scenario) => (samples[scenario]?.length ?? 0) > 0);
  const scenarios = Object.fromEntries(
    measured.map((scenario) => {
      const rounds = samples[scenario] as ScenarioCost[];
      const of = (key: keyof ScenarioCost) => median(rounds.map((round) => round[key]));
      return [
        scenario,
        {
          cpuUs: Number(of('cpuUs').toFixed(1)),
          bytes: Math.round(of('bytes')),
          edenPer100k: Number(of('edenPer100k').toFixed(1)),
          fullPer100k: Number(of('fullPer100k').toFixed(1)),
          unlogged: of('unlogged'),
        },
      ];
    }),
  ) as ConfigResult['scenarios'];
  return {
    scenarios,
    liveHeap: {
      bytes: Math.round(median(heaps.map((heap) => heap.bytes))),
      objects: Math.round(median(heaps.map((heap) => heap.objects))),
    },
  };
}

function signed(value: number | undefined): string {
  return value === undefined ? '' : `${value >= 0 ? '+' : ''}${value.toFixed(1)} %`;
}

/** The workspace's Bun, which the framework's runtime requires. */
function assertPinnedBun() {
  const manifest = JSON.parse(readFileSync(join(WORKSPACE_ROOT, 'package.json'), 'utf8')) as {
    packageManager?: string;
  };
  const pinnedVersion = manifest.packageManager?.match(/^bun@(.+)$/)?.[1];
  if (pinnedVersion && Bun.version !== pinnedVersion) {
    throw new Error(
      `this is Bun ${Bun.version}; the workspace pins Bun ${pinnedVersion}. Run the bench with that Bun, ` +
        `which ./putnamiw installs under ~/.putnami/toolchains/bun/bun-${pinnedVersion}/<platform>/bun.`,
    );
  }
}

async function main() {
  const options = parseOptions(process.argv.slice(2));
  assertPinnedBun();
  const cpuCount = cpus().length;
  const canPin = cpuCount >= 2 && spawnSync(['sh', '-c', 'command -v taskset']).exitCode === 0;
  const pin = options.pin && canPin;
  const serverCpus = pin ? '0' : undefined;
  const loadCpus = pin ? `1-${cpuCount - 1}` : undefined;
  // The allocation pass runs pinned to one CPU whenever the host can, --no-pin
  // or not: its bytes depend on the CPUs the server sees.
  const allocMode = allocModeOf(canPin, cpuCount);
  const allocCpus = canPin ? '0' : undefined;
  const gated = options.maxRegressionPercent !== undefined || options.maxBytesRegressionPercent !== undefined;

  const owned = options.databaseUrl ? undefined : await startPostgres();
  const databaseUrl = options.databaseUrl ?? (owned?.url as string);
  /** Per configuration, its server as shipped and its allocation server. */
  const servers: { config: Config; cpu: Served; alloc: Served }[] = [];
  // The routes generated for each configuration, removed with the run.
  let routesDir: string | undefined;
  const interrupted = () => {
    for (const proc of running) proc.kill();
    for (const pair of servers) {
      pair.cpu.server.kill();
      pair.alloc.server.kill();
    }
    owned?.stop();
    if (routesDir) rmSync(routesDir, { recursive: true, force: true });
    process.exit(130);
  };
  process.once('SIGINT', interrupted);
  process.once('SIGTERM', interrupted);
  const sql = new Bun.SQL(databaseUrl, { max: 1 });
  try {
    // Two servers per configuration, started one after the other so their
    // migrations do not race, and all kept up so the rounds interleave them.
    routesDir = options.routes === 'generated' ? mkdtempSync(join(tmpdir(), 'request-cpu-routes-')) : undefined;
    for (const config of options.configs) {
      let routes: string | undefined;
      if (routesDir) {
        routes = join(routesDir, `${config}.routes.gen.ts`);
        await emitSubjectRoutes(config, databaseUrl, routes);
      }
      const cpu = await startServer(config, 'cpu', databaseUrl, serverCpus, routes);
      const alloc = await startServer(config, 'alloc', databaseUrl, allocCpus, routes).catch((error) => {
        cpu.server.kill();
        throw error;
      });
      servers.push({ config, cpu, alloc });
    }
    const id = await seed((servers[0] as { cpu: Served }).cpu.url);
    const requests: Record<RouteName, RouteRequest> = {
      health: { method: 'GET', path: '/livez', expectStatus: 200 },
      get: { method: 'GET', path: `/users/${id}`, expectStatus: 200 },
      list: { method: 'GET', path: '/users?limit=20', expectStatus: 200 },
      insert: { method: 'POST', path: '/users', insert: true, expectStatus: 201 },
    };
    const routesOf = (scenario: Scenario, config: Config): RouteRequest[] => {
      if (scenario === 'mixed') return ROUTES.map((route) => requests[route]);
      if (scenario === 'head' || scenario === 'options' || scenario === 'wrong') {
        return [methodRequest(scenario, config, `/users/${id}`)];
      }
      return [requests[scenario]];
    };
    if (options.writeBaseline && SCENARIOS.some((scenario) => !options.scenarios.includes(scenario))) {
      throw new Error(`--write-baseline needs every scenario a baseline holds: ${SCENARIOS.join(', ')}`);
    }
    const samples = new Map<Config, Partial<Record<Scenario, ScenarioCost[]>>>(
      options.configs.map((config) => [
        config,
        Object.fromEntries(options.scenarios.map((scenario) => [scenario, []])),
      ]),
    );
    const heaps = new Map<Config, LiveHeap[]>(options.configs.map((config) => [config, []]));
    const load1: number[] = [];
    /** One measured window on one server, after its warm-up. */
    const measure = async (served: Served, scenario: Scenario, seconds: number): Promise<ScenarioCost> => {
      const routes = routesOf(scenario, served.config);
      await load(served.url, routes, options.warmup, options.connections, loadCpus);
      await Bun.sleep(SETTLE_MS);
      const cpuBefore = cpuUs(served.server.pid);
      const gcBefore = { ...served.gc };
      const result = await load(served.url, routes, seconds, options.connections, loadCpus);
      await Bun.sleep(SETTLE_MS);
      const cpuSpent = cpuUs(served.server.pid) - cpuBefore;
      const gcAfter = { ...served.gc };
      load1.push(loadavg()[0] as number);
      if (result.requests === 0 || result.errors > 0) {
        throw new Error(
          `${served.config} ${scenario} (${served.pass} pass): ${result.requests} answered as expected, ${result.errors} did not`,
        );
      }
      const unlogged = gcAfter.unmeasured - gcBefore.unmeasured;
      if (served.pass === 'alloc' && gcAfter.bytes === gcBefore.bytes) {
        throw new Error(
          `${served.config} ${scenario}: no collection of the window logged its allocated bytes; ` +
            'the collection log of this Bun is not one the bench reads',
        );
      }
      const collections = gcAfter.eden + gcAfter.full - gcBefore.eden - gcBefore.full;
      if (served.pass === 'alloc' && unlogged > MAX_UNLOGGED_SHARE * collections) {
        throw new Error(
          `${served.config} ${scenario}: ${unlogged} of the window's ${collections} collections logged no allocated bytes, ` +
            `more than ${MAX_UNLOGGED_SHARE * 100} %: the bytes would miss their cycles`,
        );
      }
      if (served.pass === 'alloc' && unlogged > 0) {
        log(
          `  ${unlogged} of ${collections} collections of this window logged no allocated bytes: the bytes miss their cycles`,
        );
      }
      // Inserted rows, dead or alive, would make the next list scan and count more pages.
      if (scenario === 'insert' || scenario === 'mixed') {
        await sql`DELETE FROM users WHERE email LIKE ${`${LOAD_PREFIX}%${BENCH_DOMAIN}`}`;
        await sql`VACUUM ANALYZE users`;
      }
      return windowCost(result.requests, cpuSpent, gcBefore, gcAfter);
    };
    for (let round = 0; round < options.rounds; round++) {
      for (const { config, cpu, alloc } of roundOrder(servers, round)) {
        for (const scenario of roundOrder(options.scenarios, round)) {
          // CPU and collections as shipped; bytes allocated from the allocation pass.
          const shipped = await measure(cpu, scenario, options.seconds);
          const allocated = await measure(alloc, scenario, options.allocSeconds);
          const cost = { ...shipped, bytes: allocated.bytes, unlogged: allocated.unlogged };
          samples.get(config)?.[scenario]?.push(cost);
          log(
            `round ${round + 1}/${options.rounds}  ${config.padEnd(7)}  ${scenario.padEnd(6)}  ` +
              `${cost.cpuUs.toFixed(1)} us  ${Math.round(cost.bytes)} B  ` +
              `${cost.edenPer100k.toFixed(0)} eden ${cost.fullPer100k.toFixed(1)} full /100k`,
          );
        }
        const heap = await cpu.liveHeap();
        heaps.get(config)?.push(heap);
        log(
          `round ${round + 1}/${options.rounds}  ${config.padEnd(7)}  live heap ${heap.bytes} B, ${heap.objects} objects`,
        );
      }
    }
    const postgres = ((await sql`SHOW server_version`) as { server_version: string }[])[0]?.server_version ?? 'unknown';

    const results: Partial<Record<Config, ConfigResult>> = {};
    for (const config of options.configs) {
      results[config] = summarize(
        samples.get(config) as Partial<Record<Scenario, ScenarioCost[]>>,
        heaps.get(config) as LiveHeap[],
      );
    }
    const recorded = {
      commit: gitCommit(),
      date: new Date().toISOString().slice(0, 10),
      bun: Bun.version,
      postgres,
      cpus: cpuCount,
      cpuModel: cpus()[0]?.model ?? 'unknown',
      pinned: pin,
      load1: Number(Math.max(...load1).toFixed(2)),
    };

    if (options.writeBaseline) {
      const baseline: Baseline = {
        version: 2,
        method:
          'Per request, median of the rounds: server CPU time (user + system, /proc/<pid>/stat), eden and full collections per ' +
          '100 000 requests, and per configuration the live heap after a full collection at the end of each round, all on the ' +
          'server as shipped; bytes allocated, the sum of the bytes each collection of the window reports as allocated in its ' +
          'cycle (BUN_JSC_logGC=1), on a second server with BUN_GC_TIMER_DISABLE=1. Configuration and route order rotated ' +
          'each round; keep-alive load from a separate process; CPU pass server pinned to CPU 0 and load to the others when the host allows; the allocation pass pinned to one CPU whenever the host ' +
          'can; NODE_ENV=production, --smol.',
        recorded,
        allocMode,
        routes: options.routes,
        settings: {
          rounds: options.rounds,
          seconds: options.seconds,
          allocSeconds: options.allocSeconds,
          warmup: options.warmup,
          connections: options.connections,
        },
        configs: results,
      };
      writeFileSync(options.baseline, `${JSON.stringify(baseline, null, 2)}\n`);
      log(`baseline written to ${options.baseline}`);
    }

    const read = readBaseline(
      existsSync(options.baseline) ? readFileSync(options.baseline, 'utf8') : undefined,
      options.configs,
    );
    const baseline = typeof read === 'string' ? undefined : read;
    const baselineError = typeof read === 'string' ? `${options.baseline}: ${read}` : undefined;
    const bytesRefused = baseline ? bytesMismatch(baseline, allocMode, Bun.version) : undefined;
    const rows = compare(results, baseline?.configs, bytesRefused === undefined);
    if (options.json) {
      process.stdout.write(
        `${JSON.stringify({
          recorded,
          allocMode,
          routes: options.routes,
          results,
          rows,
          baseline: baseline?.recorded,
          baselineRoutes: baseline ? baselineRoutes(baseline) : undefined,
          baselineError,
          bytesRefused,
        })}\n`,
      );
    } else {
      const lines = ['config   route   cpu us/req   bytes/req  eden/100k  full/100k   cpu delta  bytes delta'];
      for (const row of rows) {
        lines.push(
          `${row.config.padEnd(9)}${row.scenario.padEnd(8)}${row.cpuUs.toFixed(1).padStart(10)}` +
            `${String(row.bytes).padStart(12)}${row.edenPer100k.toFixed(1).padStart(11)}${row.fullPer100k.toFixed(1).padStart(11)}` +
            `${signed(row.cpuDeltaPercent).padStart(12)}${signed(row.bytesDeltaPercent).padStart(13)}`,
        );
      }
      for (const config of options.configs) {
        const heap = results[config]?.liveHeap as LiveHeap;
        const before = baseline?.configs[config]?.liveHeap;
        lines.push(
          `live heap after a full collection, ${config}: ${(heap.bytes / 1_048_576).toFixed(2)} MiB, ${heap.objects} objects` +
            (before ? ` (baseline ${(before.bytes / 1_048_576).toFixed(2)} MiB, ${before.objects} objects)` : ''),
        );
      }
      lines.push(
        `host: ${recorded.cpus} CPUs (${recorded.cpuModel}), Bun ${recorded.bun}, commit ${recorded.commit}, ` +
          `${options.routes} routes, ` +
          `max load1 ${recorded.load1}, ${pin ? 'pinned' : 'not pinned'}, allocation pass ${allocMode}`,
      );
      if (baseline) {
        const same = baseline.recorded.cpuModel === recorded.cpuModel && baseline.recorded.cpus === recorded.cpus;
        lines.push(
          `baseline: commit ${baseline.recorded.commit} on ${baseline.recorded.date}, ${baseline.recorded.cpus} CPUs ` +
            `(${baseline.recorded.cpuModel}), Bun ${baseline.recorded.bun}, allocation pass ${baseline.allocMode}, ` +
            `${baselineRoutes(baseline)} routes` +
            (same ? '' : '. Another host: compare CPU against main measured here instead.'),
        );
        if (bytesRefused) lines.push(`bytes not compared: ${bytesRefused}.`);
      } else {
        lines.push(`nothing compared: ${baselineError}.`);
      }
      process.stdout.write(`${lines.join('\n')}\n`);
    }

    // A regression gate that cannot compare fails rather than pass empty.
    if (gated && baselineError) {
      log(`cannot check the regression limits: ${baselineError}`);
      process.exitCode = 2;
    } else if (options.maxBytesRegressionPercent !== undefined && bytesRefused) {
      log(`cannot check the bytes limit: ${bytesRefused}`);
      process.exitCode = 2;
    }
    const cpuLimit = options.maxRegressionPercent;
    if (cpuLimit !== undefined && rows.some((row) => (row.cpuDeltaPercent ?? 0) > cpuLimit)) {
      log(`a route costs more than ${cpuLimit} % CPU over the baseline`);
      process.exitCode ||= 1;
    }
    const bytesLimit = options.maxBytesRegressionPercent;
    if (bytesLimit !== undefined && rows.some((row) => (row.bytesDeltaPercent ?? 0) > bytesLimit)) {
      log(`a route allocates more than ${bytesLimit} % over the baseline`);
      process.exitCode ||= 1;
    }
  } finally {
    // First, so a failure below cannot leave the generated routes behind.
    if (routesDir) rmSync(routesDir, { recursive: true, force: true });
    // Rows a seed or an interrupted insert left behind in a database the bench does not own.
    if (!owned) await sql`DELETE FROM users WHERE email LIKE ${`%${BENCH_DOMAIN}`}`.catch(() => {});
    await sql.close();
    for (const served of servers.flatMap((pair) => [pair.cpu, pair.alloc])) {
      served.server.kill();
      await served.server.exited;
    }
    owned?.stop();
  }
}

if (import.meta.main) {
  const loadIndex = process.argv.indexOf('--load');
  if (loadIndex !== -1) {
    await runLoad(JSON.parse(process.argv[loadIndex + 1] as string));
  } else {
    try {
      await main();
    } catch (error) {
      log(error instanceof Error ? error.message : String(error));
      process.exit(2);
    }
  }
}
