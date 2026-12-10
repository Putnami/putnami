/**
 * Live heap bench: does the size of the live heap cost a Bun server CPU per
 * request?
 *
 * Two configurations of the same plain Bun server (`subject/serve.ts`) answer
 * `GET /health`:
 *
 * - `plain`: the server alone;
 * - `ballast`: the same server after it imported `@putnami/application` and
 *   `@putnami/database`, started neither, and kept them alive.
 *
 * Each round serves six windows, each from a fresh server process:
 *
 * - the CPU A/B pair, `plain` and `ballast` in an order that alternates
 *   between rounds;
 * - the CPU A/A pair, `ballast` against `ballast`;
 * - the collection pair, `plain` and `ballast` again, with JavaScriptCore's
 *   collection log on (`BUN_JSC_logGC=1`).
 *
 * The collection log writes each collection in many small unbuffered writes,
 * which the server's CPU time would count: CPU windows run without it, and
 * collections are counted in windows of their own.
 *
 * A window warms up, then measures under keep-alive load from one load process
 * per load CPU. The server runs on CPU 0 and the load on the others when the
 * host has `taskset` and two CPUs or more. `uptime` is read before and after
 * each round.
 *
 * CPU per request is the server's user and system time from
 * `/proc/<pid>/stat` over the requests answered 200. The verdict compares the
 * median of the per-round A/B differences (`ballast` - `plain`) with the A/A
 * band: the 95th percentile of the absolute median of as many A/A differences,
 * resampled with random signs, that is how far noise alone moves that same
 * median. A median A/B difference above the band means the live heap costs
 * CPU per request.
 *
 * Usage:
 *   bun typescript/bench/live-heap/live-heap.ts [flags]
 *     --rounds N        rounds (6)
 *     --seconds S       measured seconds per CPU window (10)
 *     --warmup S        unmeasured seconds before each measure (4)
 *     --gc-seconds S    measured seconds per collection window (5)
 *     --connections C   keep-alive connections over all load processes (96)
 *     --out PATH        write the result as JSON to PATH
 *     --no-pin          leave the server and the load unpinned
 */
import { type Subprocess, spawn, spawnSync } from 'bun';
import { readFileSync, writeFileSync } from 'node:fs';
import { cpus } from 'node:os';
import { join } from 'node:path';

export type Config = 'plain' | 'ballast';

/** What one CPU window cost, without the collection log. */
export interface CpuWindow {
  config: Config;
  requests: number;
  cpuUsPerRequest: number;
  /** Server CPU time over the window's wall time, in percent of one CPU. */
  serverCpuPercent: number;
}

/** What one collection window logged. */
export interface GcWindow {
  config: Config;
  requests: number;
  fullCollections: number;
  edenCollections: number;
  /** Collection cycle time the log reports, per request, in microseconds. */
  collectionUsPerRequest: number;
  /** Live heap after the last full collection of the window, in kB; null when none ran in it. */
  liveHeapKb: number | null;
}

/** One round: the CPU A/B and A/A pairs, the collection pair and the host load around them. */
export interface Round {
  index: number;
  order: [Config, Config];
  ab: { plain: CpuWindow; ballast: CpuWindow };
  aa: [CpuWindow, CpuWindow];
  /** Whether the A/A pair ran before the A/B pair; absent in runs that always ran it after. */
  aaFirst?: boolean;
  gc: { plain: GcWindow; ballast: GcWindow };
  uptimeBefore: string;
  uptimeAfter: string;
}

/** CPU per request over the rounds, against the A/A band. */
export interface CpuComparison {
  /** Median of `plain` and of `ballast` over the rounds. */
  plain: number;
  ballast: number;
  /** Per-round A/B differences, `ballast` - `plain`. */
  abDiffs: number[];
  /** Per-round A/A differences, second `ballast` - first `ballast`. */
  aaDiffs: number[];
  abMedianDiff: number;
  /** 95 % bootstrap interval of the median A/B difference; at a few dozen rounds it covers less than 95 %: `medianOrderInterval` gives the exact one. */
  abInterval: [number, number];
  /** 95th percentile of the absolute median of sign-flipped resamples of the A/A differences. */
  aaBand: number;
  /** Whether the median A/B difference lies above the band. */
  outsideBand: boolean;
}

/** A collection measure over the rounds: medians and per-round differences. */
export interface GcComparison {
  plain: number;
  ballast: number;
  abDiffs: number[];
  abMedianDiff: number;
  /** Smallest and largest per-round difference. */
  abRange: [number, number];
}

// ---------------------------------------------------------------------------
// Pure helpers.
// ---------------------------------------------------------------------------

/** User plus system time, in microseconds, from a `/proc/<pid>/stat` line, at `ticksPerSecond` clock ticks. */
export function processCpuUs(stat: string, ticksPerSecond = 100): number {
  const fields = stat.slice(stat.lastIndexOf(')') + 2).split(' ');
  // After the command: state is field 3, utime field 14 and stime field 15.
  const ticks = Number(fields[11]) + Number(fields[12]);
  return ticks * (1_000_000 / ticksPerSecond);
}

export function median(values: number[]): number {
  const sorted = [...values].sort((a, b) => a - b);
  const mid = sorted.length >> 1;
  return sorted.length % 2 ? sorted[mid] : (sorted[mid - 1] + sorted[mid]) / 2;
}

/** The value below which `p` of `values` fall, by nearest rank. */
export function percentile(values: number[], p: number): number {
  const sorted = [...values].sort((a, b) => a - b);
  return sorted[Math.min(sorted.length - 1, Math.max(0, Math.ceil(p * sorted.length) - 1))];
}

/** A seeded generator, so that a run's band and interval repeat from its differences. */
export function seededRandom(seed: number): () => number {
  let state = seed >>> 0;
  return () => {
    state = (state + 0x6d_2b_79_f5) >>> 0;
    let t = state;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4_294_967_296;
  };
}

const RESAMPLES = 10_000;

/**
 * How far noise alone moves the median of `n` A/A differences: the 95th
 * percentile of the absolute median of resamples of `aaDiffs`, each drawn with
 * a random sign (under no difference, a difference and its opposite are
 * equally likely).
 */
export function aaBand(aaDiffs: number[], random = seededRandom(2188)): number {
  const medians: number[] = [];
  for (let r = 0; r < RESAMPLES; r++) {
    const sample = aaDiffs.map(() => {
      const value = aaDiffs[Math.floor(random() * aaDiffs.length)];
      return random() < 0.5 ? -value : value;
    });
    medians.push(Math.abs(median(sample)));
  }
  return percentile(medians, 0.95);
}

/** 95 % bootstrap interval of the median of `diffs`. */
export function medianInterval(diffs: number[], random = seededRandom(2186)): [number, number] {
  const medians: number[] = [];
  for (let r = 0; r < RESAMPLES; r++) {
    medians.push(median(diffs.map(() => diffs[Math.floor(random() * diffs.length)])));
  }
  return [percentile(medians, 0.025), percentile(medians, 0.975)];
}

/** The A/B order of a round: `plain` first on even rounds, `ballast` first on odd ones. */
export function abOrder(index: number): [Config, Config] {
  return index % 2 === 0 ? ['plain', 'ballast'] : ['ballast', 'plain'];
}

/** Compares CPU per request of the rounds against the A/A band. */
export function compareCpu(rounds: Round[]): CpuComparison {
  const abDiffs = rounds.map((round) => round.ab.ballast.cpuUsPerRequest - round.ab.plain.cpuUsPerRequest);
  const aaDiffs = rounds.map((round) => round.aa[1].cpuUsPerRequest - round.aa[0].cpuUsPerRequest);
  const abMedianDiff = median(abDiffs);
  const band = aaBand(aaDiffs);
  return {
    plain: median(rounds.map((round) => round.ab.plain.cpuUsPerRequest)),
    ballast: median(rounds.map((round) => round.ab.ballast.cpuUsPerRequest)),
    abDiffs,
    aaDiffs,
    abMedianDiff,
    abInterval: medianInterval(abDiffs),
    aaBand: band,
    outsideBand: abMedianDiff > band,
  };
}

/** The verdict the rule gives: a cost when the median A/B difference lies above the A/A band. */
export function verdictOf(
  cpu: Pick<CpuComparison, 'outsideBand'>,
): 'live-heap-costs-cpu' | 'live-heap-cost-within-noise' {
  return cpu.outsideBand ? 'live-heap-costs-cpu' : 'live-heap-cost-within-noise';
}

/** P(X <= k) for X ~ Binomial(n, 1/2). */
export function binomialCdf(k: number, n: number): number {
  let term = 0.5 ** n;
  let sum = 0;
  for (let i = 0; i <= k; i++) {
    sum += term;
    term = (term * (n - i)) / (i + 1);
  }
  return sum;
}

/**
 * The distribution-free interval of the median of `diffs`: the order
 * statistics x(k) and x(n - k + 1), with k the largest rank whose tail
 * P(X <= k - 1) stays within (1 - confidence) / 2, and the coverage it gives.
 */
export function medianOrderInterval(
  diffs: number[],
  confidence = 0.95,
): { interval: [number, number]; coverage: number } | null {
  const sorted = [...diffs].sort((a, b) => a - b);
  const n = sorted.length;
  let k = 0;
  while (k + 1 <= n && binomialCdf(k, n) <= (1 - confidence) / 2) k++;
  if (k === 0) return null;
  return { interval: [sorted[k - 1], sorted[n - k]], coverage: 1 - 2 * binomialCdf(k - 1, n) };
}

/** Two-sided sign test of `diffs` against zero; zero differences are left out. */
export function signTest(diffs: number[]): { above: number; below: number; p: number } {
  const above = diffs.filter((d) => d > 0).length;
  const below = diffs.filter((d) => d < 0).length;
  const n = above + below;
  return { above, below, p: n === 0 ? 1 : Math.min(1, 2 * binomialCdf(Math.min(above, below), n)) };
}

/**
 * Summarizes one collection measure; rounds where it is null on either side
 * are left out, and a run with no complete pair has no summary.
 */
export function compareGc(rounds: Round[], read: (window: GcWindow) => number | null): GcComparison | null {
  const pairs = rounds
    .map((round) => [read(round.gc.plain), read(round.gc.ballast)] as const)
    .filter((pair): pair is readonly [number, number] => pair[0] !== null && pair[1] !== null);
  if (pairs.length === 0) return null;
  const abDiffs = pairs.map(([plain, ballast]) => ballast - plain);
  return {
    plain: median(pairs.map(([plain]) => plain)),
    ballast: median(pairs.map(([, ballast]) => ballast)),
    abDiffs,
    abMedianDiff: median(abDiffs),
    abRange: [Math.min(...abDiffs), Math.max(...abDiffs)],
  };
}

const START = /=> (Eden|Full)Collection/;
const END = /=> ([\d.]+)kb, p=[\d.]+ms \(max [\d.]+\), cycle ([\d.]+)ms END/;

/** Running totals of a server's collection log. */
export class CollectionLog {
  full = 0;
  eden = 0;
  cycleMs = 0;
  /** Live heap after the last full collection since the last `snapshot()`. */
  liveHeapKb: number | null = null;
  private current: 'Eden' | 'Full' | null = null;

  /** Reads one line of a `BUN_JSC_logGC=1` log. */
  read(line: string): void {
    const start = START.exec(line);
    if (start) {
      this.current = start[1] as 'Eden' | 'Full';
      if (this.current === 'Full') this.full++;
      else this.eden++;
    }
    const end = END.exec(line);
    if (end) {
      this.cycleMs += Number(end[2]);
      if (this.current === 'Full') this.liveHeapKb = Number(end[1]);
      this.current = null;
    }
  }

  /** The totals so far; the live heap starts over, so that it belongs to the window that follows. */
  snapshot() {
    const totals = { full: this.full, eden: this.eden, cycleMs: this.cycleMs, liveHeapKb: this.liveHeapKb };
    this.liveHeapKb = null;
    return totals;
  }
}

// ---------------------------------------------------------------------------
// Load process: `live-heap.ts --load <json>` runs in its own process, so its
// CPU never lands on the server's.
// ---------------------------------------------------------------------------

async function runLoad(spec: { url: string; seconds: number; connections: number }) {
  const deadline = performance.now() + spec.seconds * 1000;
  let requests = 0;
  let errors = 0;
  const worker = async () => {
    while (performance.now() < deadline) {
      try {
        const response = await fetch(spec.url, { signal: AbortSignal.timeout(10_000) });
        await response.arrayBuffer();
        if (response.status === 200) requests++;
        else errors++;
      } catch {
        errors++;
      }
    }
  };
  await Promise.all(Array.from({ length: spec.connections }, worker));
  process.stdout.write(`${JSON.stringify({ requests, errors })}\n`);
}

// ---------------------------------------------------------------------------
// Orchestration.
// ---------------------------------------------------------------------------

interface Options {
  rounds: number;
  seconds: number;
  warmup: number;
  gcSeconds: number;
  connections: number;
  out: string | null;
  pin: boolean;
}

function parseOptions(argv: string[]): Options {
  const options: Options = {
    rounds: 6,
    seconds: 10,
    warmup: 4,
    gcSeconds: 5,
    connections: 96,
    out: null,
    pin: true,
  };
  for (let i = 0; i < argv.length; i++) {
    const flag = argv[i];
    const value = () => argv[++i];
    if (flag === '--rounds') options.rounds = Number(value());
    else if (flag === '--seconds') options.seconds = Number(value());
    else if (flag === '--warmup') options.warmup = Number(value());
    else if (flag === '--gc-seconds') options.gcSeconds = Number(value());
    else if (flag === '--connections') options.connections = Number(value());
    else if (flag === '--out') options.out = value();
    else if (flag === '--no-pin') options.pin = false;
    else throw new Error(`unknown flag ${flag}`);
  }
  return options;
}

interface Host {
  serverCpu: string | null;
  /** One CPU list per load process. */
  loadCpus: (string | null)[];
  ticksPerSecond: number;
}

const pinned = (cpuList: string | null, cmd: string[]) => (cpuList ? ['taskset', '-c', cpuList, ...cmd] : cmd);
const sleep = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));
const uptime = () => spawnSync(['uptime']).stdout.toString().trim();

interface Served {
  process: Subprocess<'ignore', 'pipe', 'pipe'>;
  url: string;
  log: CollectionLog;
}

async function readLines(stream: ReadableStream<Uint8Array>, onLine: (line: string) => void) {
  const decoder = new TextDecoder();
  let rest = '';
  for await (const chunk of stream) {
    rest += decoder.decode(chunk, { stream: true });
    let newline = rest.indexOf('\n');
    while (newline >= 0) {
      onLine(rest.slice(0, newline));
      rest = rest.slice(newline + 1);
      newline = rest.indexOf('\n');
    }
  }
}

async function serve(config: Config, logGc: boolean, host: Host): Promise<Served> {
  const env: Record<string, string | undefined> = {
    ...process.env,
    NODE_ENV: 'production',
    PORT: '0',
    LIVE_HEAP_BALLAST: config === 'ballast' ? '1' : '0',
  };
  delete env['BUN_JSC_logGC'];
  if (logGc) env['BUN_JSC_logGC'] = '1';
  const server = spawn(pinned(host.serverCpu, [process.execPath, join(import.meta.dir, 'subject', 'serve.ts')]), {
    cwd: import.meta.dir,
    env,
    stdin: 'ignore',
    stdout: 'pipe',
    stderr: 'pipe',
  });
  const log = new CollectionLog();
  let timer: ReturnType<typeof setTimeout> | undefined;
  const port = new Promise<number>((resolve, reject) => {
    const onLine = (line: string) => {
      const listening = /^listening (\d+)$/.exec(line);
      if (listening) resolve(Number(listening[1]));
      else log.read(line);
    };
    // The collection log goes to stdout or stderr depending on the Bun build: read both.
    readLines(server.stdout, onLine);
    readLines(server.stderr, onLine);
    server.exited.then((code) => reject(new Error(`the ${config} server exited with ${code}`)));
    timer = setTimeout(() => reject(new Error(`the ${config} server printed no port in 30 s`)), 30_000);
  });
  try {
    return { process: server, url: `http://127.0.0.1:${await port}/health`, log };
  } finally {
    clearTimeout(timer);
  }
}

/** Drives `url` for `seconds` from one load process per load CPU, and sums what they report. */
async function load(url: string, seconds: number, options: Options, host: Host) {
  const processes = host.loadCpus.length;
  const connections = Math.max(1, Math.ceil(options.connections / processes));
  const results = await Promise.all(
    host.loadCpus.map(async (cpu) => {
      const spec = JSON.stringify({ url, seconds, connections });
      const proc = spawn(pinned(cpu, [process.execPath, import.meta.path, '--load', spec]), {
        stdout: 'pipe',
        stderr: 'inherit',
      });
      const output = await new Response(proc.stdout).text();
      await proc.exited;
      if (proc.exitCode !== 0) throw new Error(`a load process failed (exit ${proc.exitCode})`);
      return JSON.parse(output.trim().split('\n').at(-1) ?? '{}') as { requests: number; errors: number };
    }),
  );
  return {
    requests: results.reduce((sum, result) => sum + result.requests, 0),
    errors: results.reduce((sum, result) => sum + result.errors, 0),
  };
}

async function window<T>(
  config: Config,
  logGc: boolean,
  seconds: number,
  options: Options,
  host: Host,
  read: (served: Served, requests: number, cpuUs: number, before: ReturnType<CollectionLog['snapshot']>) => T,
): Promise<T> {
  const served = await serve(config, logGc, host);
  try {
    await load(served.url, options.warmup, options, host);
    const stat = `/proc/${served.process.pid}/stat`;
    const before = served.log.snapshot();
    const cpuBefore = processCpuUs(readFileSync(stat, 'utf8'), host.ticksPerSecond);
    const result = await load(served.url, seconds, options, host);
    const cpuAfter = processCpuUs(readFileSync(stat, 'utf8'), host.ticksPerSecond);
    if (result.errors > 0) throw new Error(`${config}: ${result.errors} request(s) failed`);
    // Let the log of the last collections of the window reach us.
    if (logGc) await sleep(200);
    return read(served, result.requests, cpuAfter - cpuBefore, before);
  } finally {
    served.process.kill();
    await served.process.exited;
  }
}

function cpuWindow(config: Config, options: Options, host: Host): Promise<CpuWindow> {
  return window(config, false, options.seconds, options, host, (_served, requests, cpuUs) => ({
    config,
    requests,
    cpuUsPerRequest: cpuUs / requests,
    serverCpuPercent: cpuUs / (options.seconds * 10_000),
  }));
}

function gcWindow(config: Config, options: Options, host: Host): Promise<GcWindow> {
  return window(config, true, options.gcSeconds, options, host, (served, requests, _cpuUs, before) => {
    const after = served.log.snapshot();
    return {
      config,
      requests,
      fullCollections: after.full - before.full,
      edenCollections: after.eden - before.eden,
      collectionUsPerRequest: ((after.cycleMs - before.cycleMs) * 1000) / requests,
      liveHeapKb: after.liveHeapKb,
    };
  });
}

const fmtCpu = (w: CpuWindow) =>
  `${w.config.padEnd(7)} ${w.cpuUsPerRequest.toFixed(2).padStart(6)} us/req  ` +
  `server ${w.serverCpuPercent.toFixed(0).padStart(3)} %  ${w.requests} req`;

const fmtGc = (w: GcWindow) =>
  `${w.config.padEnd(7)} full ${String(w.fullCollections).padStart(4)}  eden ${String(w.edenCollections).padStart(5)}  ` +
  `gc ${w.collectionUsPerRequest.toFixed(2).padStart(5)} us/req  heap ${w.liveHeapKb ?? '-'} kB  ${w.requests} req`;

async function main(options: Options) {
  const cpuCount = cpus().length;
  const pin = options.pin && cpuCount >= 2 && spawnSync(['sh', '-c', 'command -v taskset']).exitCode === 0;
  const ticks = Number(spawnSync(['getconf', 'CLK_TCK']).stdout.toString().trim()) || 100;
  const host: Host = {
    serverCpu: pin ? '0' : null,
    loadCpus: pin ? Array.from({ length: cpuCount - 1 }, (_, i) => String(i + 1)) : [null, null],
    ticksPerSecond: ticks,
  };
  const rounds: Round[] = [];
  const log = (line: string) => process.stderr.write(`${line}\n`);
  log(
    `Bun ${Bun.version}, ${cpuCount} CPU, ` +
      `${pin ? `server on CPU 0, ${host.loadCpus.length} load processes on the others` : 'unpinned'}`,
  );
  for (let index = 0; index < options.rounds; index++) {
    const uptimeBefore = uptime();
    const order = abOrder(index);
    log(`round ${index + 1}/${options.rounds}  ${uptimeBefore}`);
    // The A/A pair runs after the A/B pair on even rounds and before it on odd ones.
    const aaFirst = index % 2 === 1;
    const cpu: Partial<Record<Config, CpuWindow>> = {};
    const aa: CpuWindow[] = [];
    const abPair = async () => {
      for (const config of order) {
        cpu[config] = await cpuWindow(config, options, host);
        log(`  A/B ${fmtCpu(cpu[config])}`);
      }
    };
    const aaPair = async () => {
      for (let i = 0; i < 2; i++) {
        aa.push(await cpuWindow('ballast', options, host));
        log(`  A/A ${fmtCpu(aa[i])}`);
      }
    };
    if (aaFirst) {
      await aaPair();
      await abPair();
    } else {
      await abPair();
      await aaPair();
    }
    const gc: Partial<Record<Config, GcWindow>> = {};
    for (const config of order) {
      gc[config] = await gcWindow(config, options, host);
      log(`  GC  ${fmtGc(gc[config])}`);
    }
    const uptimeAfter = uptime();
    log(`  ${uptimeAfter}`);
    rounds.push({
      index,
      order,
      ab: { plain: cpu.plain as CpuWindow, ballast: cpu.ballast as CpuWindow },
      aa: [aa[0], aa[1]],
      aaFirst,
      gc: { plain: gc.plain as GcWindow, ballast: gc.ballast as GcWindow },
      uptimeBefore,
      uptimeAfter,
    });
  }
  const cpu = compareCpu(rounds);
  const fullCollectionsPerSecond = compareGc(rounds, (w) => w.fullCollections / options.gcSeconds);
  const collectionUsPerRequest = compareGc(rounds, (w) => w.collectionUsPerRequest);
  const liveHeapKb = compareGc(rounds, (w) => w.liveHeapKb);
  const result = {
    version: 2,
    bun: Bun.version,
    cpus: cpuCount,
    cpuModel: cpus()[0]?.model ?? 'unknown',
    pinned: pin,
    settings: {
      rounds: options.rounds,
      seconds: options.seconds,
      warmup: options.warmup,
      gcSeconds: options.gcSeconds,
      connections: options.connections,
      loadProcesses: host.loadCpus.length,
    },
    rounds,
    cpuUsPerRequest: cpu,
    cpuMedianInterval: medianOrderInterval(cpu.abDiffs),
    cpuSignTest: signTest(cpu.abDiffs),
    fullCollectionsPerSecond,
    collectionUsPerRequest,
    liveHeapKb,
    verdict: verdictOf(cpu),
  };
  const gcRow = (name: string, c: GcComparison | null, digits: number) =>
    !c
      ? `${name.padEnd(24)} no window logged it`
      : `${name.padEnd(24)} plain ${c.plain.toFixed(digits)}  ballast ${c.ballast.toFixed(digits)}  ` +
        `A/B median diff ${c.abMedianDiff.toFixed(digits)}  range [${c.abRange.map((v) => v.toFixed(digits)).join(', ')}]`;
  log(
    `${'CPU us per request'.padEnd(24)} plain ${cpu.plain.toFixed(2)}  ballast ${cpu.ballast.toFixed(2)}  ` +
      `A/B median diff ${cpu.abMedianDiff.toFixed(2)} [${cpu.abInterval.map((v) => v.toFixed(2)).join(', ')}]  ` +
      `A/A band ${cpu.aaBand.toFixed(2)}  ${cpu.outsideBand ? 'OUTSIDE' : 'inside'}`,
  );
  const order = result.cpuMedianInterval;
  const sign = result.cpuSignTest;
  log(
    `${''.padEnd(24)} median interval ${order ? order.interval.map((v) => v.toFixed(2)).join(' to ') : '-'}` +
      `${order ? ` (${(order.coverage * 100).toFixed(1)} %)` : ''}  ` +
      `sign test ${sign.above} above, ${sign.below} below, p ${sign.p.toFixed(3)}`,
  );
  log(gcRow('full collections per s', fullCollectionsPerSecond, 1));
  log(gcRow('collection us per req', collectionUsPerRequest, 2));
  log(gcRow('live heap kB', liveHeapKb, 0));
  log(`verdict: ${result.verdict}`);
  if (options.out) writeFileSync(options.out, `${JSON.stringify(result, null, 2)}\n`);
  else process.stdout.write(`${JSON.stringify(result)}\n`);
}

if (import.meta.main) {
  const loadIndex = process.argv.indexOf('--load');
  if (loadIndex >= 0) await runLoad(JSON.parse(process.argv[loadIndex + 1]));
  else await main(parseOptions(process.argv.slice(2)));
}
