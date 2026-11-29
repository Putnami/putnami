#!/usr/bin/env bun
/**
 * CPU per request of the 06-database sample, compared with a committed baseline.
 *
 *   bun typescript/samples/06-database/bench/request-cpu.ts [flags]
 *
 * It serves the sample in production mode, drives four routes with keep-alive
 * load from a separate process, and reads the server's CPU time from
 * `/proc/<pid>/stat` around each measured window: CPU per request is that time
 * divided by the requests the window completed. Rounds rotate the route order,
 * and the result per route is the median of the rounds. The bench runs its
 * own throwaway PostgreSQL cluster and removes it at the end, unless
 * `--database-url` names a database; there it only deletes the rows it wrote.
 *
 * Timing is machine-dependent, so this command is not part of the gate: it
 * compares runs on one host, and a request-path change quotes its numbers
 * against `main` measured the same way (see README.md).
 *
 * Flags:
 *   --rounds N                 rounds, each over every route (default 3)
 *   --seconds S                measured seconds per route and round (default 10)
 *   --warmup S                 unmeasured seconds before each window (default 3)
 *   --connections C            concurrent keep-alive connections (default 64)
 *   --baseline PATH            baseline to compare with (default request-cpu.baseline.json)
 *   --write-baseline           write this run as the baseline instead of comparing
 *   --max-regression-percent P exit 1 when a route costs more than P % over the baseline
 *   --json                     print the result as one JSON object
 *   --no-pin                   do not pin the server and the load to separate CPUs
 *   --no-build                 serve the sample as last built, without `./putnamiw build` first
 *   --database-url URL         use this database instead of a throwaway cluster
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

const SAMPLE_ROOT = join(import.meta.dir, '..');
const DEFAULT_BASELINE = join(import.meta.dir, 'request-cpu.baseline.json');
const CLOCK_TICK_US = 10_000; // USER_HZ = 100 on Linux
const ROUTES = ['health', 'get', 'list', 'insert'] as const;
/** Every row the bench writes has an email under this domain, so it deletes nothing else. */
const BENCH_DOMAIN = '@request-cpu.bench.example';
const LOAD_PREFIX = 'load-';
type RouteName = (typeof ROUTES)[number];

/** One route as the load process sends it. */
interface RouteRequest {
  method: 'GET' | 'POST';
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
  rounds: number;
  seconds: number;
  warmup: number;
  connections: number;
  baseline: string;
  writeBaseline: boolean;
  maxRegressionPercent?: number;
  json: boolean;
  pin: boolean;
  build: boolean;
  databaseUrl?: string;
}

export interface Baseline {
  version: 1;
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
  settings: { rounds: number; seconds: number; warmup: number; connections: number };
  /** Median CPU time of the server per request, in microseconds. */
  cpuUsPerRequest: Record<RouteName, number>;
  /** Each round's CPU time per request, in microseconds, for the spread. */
  rounds: Record<RouteName, number[]>;
}

// ---------------------------------------------------------------------------
// Load process: `request-cpu.ts --load <json>` runs in its own process, so its
// CPU never lands on the server's.
// ---------------------------------------------------------------------------

async function runLoad(spec: { url: string; route: RouteRequest; seconds: number; connections: number }) {
  const { url, route, seconds, connections } = spec;
  const deadline = performance.now() + seconds * 1000;
  let requests = 0;
  let errors = 0;
  let counter = 0;
  const prefix = `${LOAD_PREFIX}${process.pid}-${Date.now()}`;
  const worker = async () => {
    while (performance.now() < deadline) {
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

function parseOptions(argv: string[]): Options {
  const options: Options = {
    rounds: 3,
    seconds: 10,
    warmup: 3,
    connections: 64,
    baseline: DEFAULT_BASELINE,
    writeBaseline: false,
    json: false,
    pin: true,
    build: true,
  };
  const number = (flag: string, raw: string | undefined) => {
    const value = Number(raw);
    if (raw === undefined || !Number.isFinite(value) || value <= 0) throw new Error(`${flag} needs a positive number`);
    return value;
  };
  for (let i = 0; i < argv.length; i++) {
    const flag = argv[i];
    switch (flag) {
      case '--rounds':
        options.rounds = number(flag, argv[++i]);
        break;
      case '--seconds':
        options.seconds = number(flag, argv[++i]);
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
      case '--json':
        options.json = true;
        break;
      case '--no-pin':
        options.pin = false;
        break;
      case '--no-build':
        options.build = false;
        break;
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

function median(values: number[]): number {
  const sorted = values.toSorted((a, b) => a - b);
  const mid = sorted.length >> 1;
  return sorted.length % 2 ? sorted[mid] : (sorted[mid - 1] + sorted[mid]) / 2;
}

/** The route order of a round: round r starts r places further. */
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
    if (versions.length > 0) return join(root, versions[0], 'bin');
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

async function startServer(databaseUrl: string, cpuList: string | undefined) {
  const port = await freePort();
  const server = spawn(
    pinned(cpuList, [process.execPath, 'run', '--no-orphans', '--no-install', '--smol', 'src/serve.ts']),
    {
      cwd: SAMPLE_ROOT,
      env: {
        ...process.env,
        NODE_ENV: 'production',
        PORT: String(port),
        DATABASE_URL: databaseUrl,
        PUTNAMI_PROJECT_ROOT: SAMPLE_ROOT,
        // A binding set in the caller's environment would point the server at another database.
        DATABASE_BINDINGS: undefined,
      },
      stdout: 'pipe',
      stderr: 'pipe',
    },
  );
  // Keep the last output for an error, and keep draining so the server never blocks on a full pipe.
  let output = '';
  const drain = async (stream: ReadableStream<Uint8Array>) => {
    const decoder = new TextDecoder();
    for await (const chunk of stream) output = (output + decoder.decode(chunk)).slice(-4000);
  };
  void drain(server.stdout);
  void drain(server.stderr);
  const url = `http://127.0.0.1:${port}`;
  const deadline = Date.now() + 60_000;
  while (Date.now() < deadline) {
    if (server.exitCode !== null) {
      await Bun.sleep(100);
      throw new Error(`the sample exited before it served:\n${output}`);
    }
    try {
      if ((await fetch(`${url}/healthz`, { signal: AbortSignal.timeout(2000) })).ok) return { server, url };
    } catch {}
    await Bun.sleep(100);
  }
  server.kill();
  throw new Error('the sample did not serve /healthz within 60 s');
}

/** Load processes in flight, killed when the bench is interrupted. */
const running = new Set<Subprocess>();

async function load(
  url: string,
  route: RouteRequest,
  seconds: number,
  connections: number,
  cpuList: string | undefined,
): Promise<LoadResult> {
  const spec = JSON.stringify({ url, route, seconds, connections });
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

/** The served sample reads its generated routes from `.gen`: build it from the tree under test. */
function buildSample() {
  const workspaceRoot = join(SAMPLE_ROOT, '..', '..', '..');
  log('building @example/06-database');
  const result = spawnSync(['./putnamiw', 'build', '--projects', '@example/06-database'], {
    cwd: workspaceRoot,
    stdout: 'ignore',
    stderr: 'pipe',
  });
  if (result.exitCode !== 0) throw new Error(`the sample did not build: ${result.stderr.toString().slice(-2000)}`);
}

function gitCommit(): string {
  const result = spawnSync(['git', 'rev-parse', '--short=10', 'HEAD'], { cwd: SAMPLE_ROOT });
  // A change to the bench alone leaves the measured code as committed.
  const dirty = spawnSync(['git', 'status', '--porcelain', '--', '../..', ':(exclude)bench'], { cwd: SAMPLE_ROOT })
    .stdout.toString()
    .trim();
  return result.exitCode === 0 ? `${result.stdout.toString().trim()}${dirty ? '-dirty' : ''}` : 'unknown';
}

export function compare(
  current: Record<RouteName, number>,
  baseline: Record<RouteName, number> | undefined,
): { route: RouteName; cpuUs: number; baselineUs?: number; deltaPercent?: number }[] {
  return ROUTES.map((route) => {
    const before = baseline?.[route];
    if (before === undefined) return { route, cpuUs: current[route] };
    return {
      route,
      cpuUs: current[route],
      baselineUs: before,
      deltaPercent: ((current[route] - before) / before) * 100,
    };
  });
}

/** The Bun the workspace pins in its package.json, which the sample's runtime requires. */
function assertPinnedBun() {
  const manifest = JSON.parse(readFileSync(join(SAMPLE_ROOT, '..', '..', '..', 'package.json'), 'utf8')) as {
    packageManager?: string;
  };
  const pinned = manifest.packageManager?.match(/^bun@(.+)$/)?.[1];
  if (pinned && Bun.version !== pinned) {
    throw new Error(
      `this is Bun ${Bun.version}; the workspace pins Bun ${pinned}. Run the bench with that Bun, ` +
        `which ./putnamiw installs under ~/.putnami/toolchains/bun/bun-${pinned}/<platform>/bun.`,
    );
  }
}

async function main() {
  const options = parseOptions(process.argv.slice(2));
  assertPinnedBun();
  const cpuCount = cpus().length;
  const pin = options.pin && cpuCount >= 2 && spawnSync(['sh', '-c', 'command -v taskset']).exitCode === 0;
  const serverCpus = pin ? '0' : undefined;
  const loadCpus = pin ? `1-${cpuCount - 1}` : undefined;

  if (options.build) buildSample();
  const owned = options.databaseUrl ? undefined : await startPostgres();
  const databaseUrl = options.databaseUrl ?? (owned?.url as string);
  let server: Subprocess | undefined;
  const interrupted = () => {
    for (const proc of running) proc.kill();
    server?.kill();
    owned?.stop();
    process.exit(130);
  };
  process.once('SIGINT', interrupted);
  process.once('SIGTERM', interrupted);
  const sql = new Bun.SQL(databaseUrl, { max: 1 });
  try {
    const started = await startServer(databaseUrl, serverCpus);
    server = started.server;
    const { url } = started;
    const id = await seed(url);
    const requests: Record<RouteName, RouteRequest> = {
      health: { method: 'GET', path: '/livez', expectStatus: 200 },
      get: { method: 'GET', path: `/users/${id}`, expectStatus: 200 },
      list: { method: 'GET', path: '/users?limit=20', expectStatus: 200 },
      insert: { method: 'POST', path: '/users', insert: true, expectStatus: 201 },
    };
    const samples: Record<RouteName, number[]> = { health: [], get: [], list: [], insert: [] };
    const load1: number[] = [];
    for (let round = 0; round < options.rounds; round++) {
      for (const route of roundOrder(ROUTES, round)) {
        await load(url, requests[route], options.warmup, options.connections, loadCpus);
        const before = cpuUs(server.pid);
        const result = await load(url, requests[route], options.seconds, options.connections, loadCpus);
        const spent = cpuUs(server.pid) - before;
        load1.push(loadavg()[0]);
        if (result.requests === 0 || result.errors > 0) {
          throw new Error(`${route}: ${result.requests} answered as expected, ${result.errors} did not`);
        }
        const perRequest = spent / result.requests;
        samples[route].push(perRequest);
        log(
          `round ${round + 1}/${options.rounds}  ${route.padEnd(6)}  ${perRequest.toFixed(1)} us/request  ` +
            `${Math.round(result.requests / options.seconds)} requests/s`,
        );
        // Inserted rows, dead or alive, would make the next list scan and count more pages.
        if (route === 'insert') {
          await sql`DELETE FROM users WHERE email LIKE ${`${LOAD_PREFIX}%${BENCH_DOMAIN}`}`;
          await sql`VACUUM ANALYZE users`;
        }
      }
    }
    const postgres = ((await sql`SHOW server_version`) as { server_version: string }[])[0]?.server_version ?? 'unknown';

    const result = Object.fromEntries(
      ROUTES.map((route) => [route, Number(median(samples[route]).toFixed(1))]),
    ) as Record<RouteName, number>;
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
        version: 1,
        method:
          'Server CPU time per request (user + system, /proc/<pid>/stat), median of the rounds; route order rotated each round; ' +
          'keep-alive load from a separate process; server pinned to CPU 0 and load to the others when the host allows; NODE_ENV=production.',
        recorded,
        settings: {
          rounds: options.rounds,
          seconds: options.seconds,
          warmup: options.warmup,
          connections: options.connections,
        },
        cpuUsPerRequest: result,
        rounds: Object.fromEntries(
          ROUTES.map((route) => [route, samples[route].map((value) => Number(value.toFixed(1)))]),
        ) as Record<RouteName, number[]>,
      };
      writeFileSync(options.baseline, `${JSON.stringify(baseline, null, 2)}\n`);
      log(`baseline written to ${options.baseline}`);
    }

    const baseline = existsSync(options.baseline)
      ? (JSON.parse(readFileSync(options.baseline, 'utf8')) as Baseline)
      : undefined;
    const rows = compare(result, baseline?.cpuUsPerRequest);
    if (options.json) {
      process.stdout.write(`${JSON.stringify({ recorded, routes: rows, baseline: baseline?.recorded })}\n`);
    } else {
      const lines = ['route   cpu us/request  baseline  delta'];
      for (const row of rows) {
        const delta =
          row.deltaPercent === undefined ? '' : `${row.deltaPercent >= 0 ? '+' : ''}${row.deltaPercent.toFixed(1)} %`;
        lines.push(
          `${row.route.padEnd(8)}${row.cpuUs.toFixed(1).padStart(14)}  ${(row.baselineUs?.toFixed(1) ?? '-').padStart(8)}  ${delta}`,
        );
      }
      lines.push(
        `host: ${recorded.cpus} CPUs (${recorded.cpuModel}), Bun ${recorded.bun}, commit ${recorded.commit}, ` +
          `max load1 ${recorded.load1}, ${pin ? 'pinned' : 'not pinned'}`,
      );
      if (baseline) {
        const same = baseline.recorded.cpuModel === recorded.cpuModel && baseline.recorded.cpus === recorded.cpus;
        lines.push(
          `baseline: commit ${baseline.recorded.commit} on ${baseline.recorded.date}, ${baseline.recorded.cpus} CPUs ` +
            `(${baseline.recorded.cpuModel}), Bun ${baseline.recorded.bun}` +
            (same ? '' : '. Another host: compare against main measured here instead.'),
        );
      }
      process.stdout.write(`${lines.join('\n')}\n`);
    }

    const limit = options.maxRegressionPercent;
    if (limit !== undefined && rows.some((row) => (row.deltaPercent ?? 0) > limit)) {
      log(`a route costs more than ${limit} % over the baseline`);
      process.exitCode = 1;
    }
  } finally {
    // Rows a seed or an interrupted insert left behind in a database the bench does not own.
    if (!owned) await sql`DELETE FROM users WHERE email LIKE ${`%${BENCH_DOMAIN}`}`.catch(() => {});
    await sql.close();
    server?.kill();
    await server?.exited;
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
