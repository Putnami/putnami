#!/usr/bin/env bun
/**
 * What one request of a Putnami service costs its server: CPU time, bytes
 * allocated and collections, and the live heap after a full collection,
 * compared with a committed baseline.
 *
 *   bun typescript/bench/request-cpu/request-cpu.ts [flags]
 *
 * It serves the bench's own subject (`subject/`, the users routes of the
 * 06-database sample, mirrored, a compiled health route and a validated body)
 * in production mode in each configuration (`bare`, `matched`, see
 * `subject/serve.ts`), and the same routes on `Bun.serve` alone (`plain`, the
 * floor, `subject/plain.ts`), drives six routes and a mix of the six
 * with keep-alive load from a separate process, and around each measured
 * window reads the server's CPU time from `/proc/<pid>/stat` and the
 * collections JavaScriptCore logs (`BUN_JSC_logGC=1`): each collection an
 * allocation starts prints the bytes allocated in its cycle, so their sum over
 * the window, divided by the requests the window completed, is the bytes
 * allocated per request. Each configuration runs two servers, two passes:
 * CPU time, collections and live heap come from the server as shipped; bytes
 * allocated from a second one whose collection timers are off (Bun's and
 * JavaScriptCore's, ALLOC_PASS_ENV), so that an allocation starts every
 * collection.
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
 *   --configs LIST                    configurations, comma-separated: default, default-aa, the ablated configurations of
 *                                     ablation.ts (nolog, no-headers, ...), bare, matched, off, plain (bare,matched,plain)
 *   --ablation                        default, default-aa, default with each option of http() and logger() switched off,
 *                                     no-op (default under another name), bare and plain, on health, get, list and insert, with the paired cost of each option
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
 *   --check-budgets                   measure the allocation pass of the budgeted shapes and exit 1 over a budget
 *   --write-budgets                   measure the allocation pass of the budgeted shapes and write their budgets
 *   --budgets PATH                    budgets to check or write (default request-cpu.budgets.baseline.json)
 *   --budget-runs N                   runs --write-budgets measures; each budget starts from the highest (default 5)
 *   --max-unlogged-share P            share of a budget window's collections that may log no bytes (default 0.05)
 *   --routes generated|compiled       serve the routes generated for each framework configuration, as a built application
 *                                     does by default, or its compiled routes (`http({ routes: false })`); a budget check
 *                                     serves the routes its budgets were measured on
 *   --cpu                             the CPU mode: CPU per request alone, at A/B precision (README.md, "CPU mode")
 *   --equal-cadence                   the allocation pass at one collection cadence for every configuration, to compare
 *                                     bytes with plain; 60 s allocation windows or more (README.md, "Equal cadence")
 *
 * The budgets (`request-cpu.budgets.baseline.json`) hold the bytes each request shape
 * may allocate in `bare` and `matched`: the highest of 5 measured runs plus an
 * 8 % band. `test/budgets.test.ts` runs the check in the gate.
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
import { createHash } from 'node:crypto';
import { HEAP_LINE_PREFIX } from './subject/heap-line';
import { PORT_LINE_PREFIX } from './subject/port-line';
import {
  AA_SERVER,
  aaBand,
  type CpuPlacement,
  cpuPlacement,
  cpuRoundOrder,
  cpuRows,
  cpuStealTicks,
  type CpuWindow,
  gapRead,
  type Spread,
  parseWrk,
  processTicks,
  scenarioDriver,
  wrkScript,
  wrkThreads,
} from './cpu-mode';
import {
  ABLATION_AA,
  ABLATION_CONFIGS,
  ABLATION_REFERENCE,
  ABLATION_SCENARIOS,
  ablationLines,
  ablationPairs,
  pairedCosts,
  type RoundValue,
} from './ablation';

const WORKSPACE_ROOT = join(import.meta.dir, '..', '..', '..');
const SUBJECT = join(import.meta.dir, 'subject', 'serve.ts');
/** The plain Bun server, the floor: the same routes without the framework. */
const PLAIN_SUBJECT = join(import.meta.dir, 'subject', 'plain.ts');
const HEAP_PROBE = join(import.meta.dir, 'subject', 'heap-probe.ts');
const DEFAULT_BASELINE = join(import.meta.dir, 'request-cpu.baseline.json');
const DEFAULT_BUDGETS = join(import.meta.dir, 'request-cpu.budgets.baseline.json');
const CLOCK_TICK_US = 10_000; // USER_HZ = 100 on Linux
/** A pause after each load, so the server ends the window idle and logs the collections it owes. */
const SETTLE_MS = 200;
/** The share of an allocation window's collections that may log no bytes before the window fails. */
const MAX_UNLOGGED_SHARE = 0.05;
/**
 * The share of a window's collections the budget run tolerates without bytes,
 * by default (`--max-unlogged-share`). The half-cycle estimate may leave the
 * corrected bytes about 0.19 u low (UNLOGGED_CYCLE_SHARE): at 5 %, under
 * 1 %, well inside the 3 % the band keeps for one host. Above it, the window
 * is measured again. With the collection timers off (ALLOC_PASS_ENV), a
 * window rarely has such a collection.
 */
export const DEFAULT_BUDGET_UNLOGGED_SHARE = 0.05;
/**
 * The band each budget adds to its measured value, in percent: 3 % for one
 * host's own repeats (the bytes' A/A band, 2 % in README.md, did not hold
 * under gate load: 2.1 % on `matched check`), and 5 % across hosts: the CI
 * runner measured the shapes it printed 1 to 4 % above the host the budgets
 * come from.
 */
export const BUDGET_BAND_PERCENT = 8;
/** The budget runs `--write-budgets` measures; each shape's budget starts from the highest. */
const DEFAULT_BUDGET_RUNS = 5;
const ROUTES = ['probe', 'health', 'get', 'list', 'insert', 'check'] as const;
/** Each route alone, then `mixed`: every route in turn over one connection pool. A run measures them by default, and the baseline holds them. */
export const SCENARIOS = [...ROUTES, 'mixed'] as const;
/**
 * The answers the server gives at a route's path without its handler's own
 * method, measured on demand (`--scenarios`) on the framework's configurations:
 * `head` (HEAD of the get route), `options` (OPTIONS of it) and `wrong` (a PUT
 * it does not serve, 405).
 */
export const METHOD_SCENARIOS = ['head', 'options', 'wrong'] as const;
/**
 * The routes measured on demand (`--scenarios`) on every configuration,
 * `plain` included: `inject` (a handler that injects a singleton, no
 * database), the cost of the DI request scope.
 */
export const ON_DEMAND_SCENARIOS = ['inject'] as const;
export const ALL_SCENARIOS = [...SCENARIOS, ...METHOD_SCENARIOS, ...ON_DEMAND_SCENARIOS] as const;
/** The framework's configurations, then `plain`: the same routes on `Bun.serve` alone, the floor. */
export const CONFIGS = ['default', 'default-aa', ...ABLATION_CONFIGS, 'bare', 'matched', 'off', 'plain'] as const;
/** The request shapes that carry an allocation budget: each route of the service, not the probe or the mix. */
export const BUDGET_SHAPES = ['health', 'get', 'list', 'insert', 'check'] as const;
/** The configurations whose bytes are budgeted. */
export const BUDGET_CONFIGS = ['bare', 'matched'] as const;
/** Every row the bench writes has an email under this domain, so it deletes nothing else. */
const BENCH_DOMAIN = '@request-cpu.bench.example';
const LOAD_PREFIX = 'load-';
type RouteName = (typeof ROUTES)[number];
/** A scenario every run measures and every baseline holds. */
export type CoreScenario = (typeof SCENARIOS)[number];
export type MethodScenario = (typeof METHOD_SCENARIOS)[number];
export type OnDemandScenario = (typeof ON_DEMAND_SCENARIOS)[number];
export type Scenario = CoreScenario | MethodScenario | OnDemandScenario;
export type Config = (typeof CONFIGS)[number];

/** One route as the load process sends it. */
interface RouteRequest {
  method: 'GET' | 'POST' | 'HEAD' | 'OPTIONS' | 'PUT';
  path: string;
  /** For an insert, a user body made unique per request from a counter; for a check, the same body each time. */
  body?: 'unique' | 'fixed';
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
  /** The allocation budgets file. */
  budgets: string;
  /** Measure the allocation pass of the budgeted shapes only, and check it against the budgets. */
  checkBudgets: boolean;
  /** Measure the allocation pass of the budgeted shapes only, and write the budgets from it. */
  writeBudgets: boolean;
  /** The budget runs `--write-budgets` measures. */
  budgetRuns: number;
  /** The share of a budget window's collections that may log no bytes before it is measured again. */
  maxUnloggedShare: number;
  /** `generated`: each configuration serves the routes generated for its shape (`http({ routes })`). */
  routes: RouteMode;
  /** Whether `--routes` chose the routes, rather than the default. */
  routesGiven: boolean;
  /** The CPU mode: CPU per request alone, servers, database and load on their own CPUs, wrk when present. */
  cpu: boolean;
  /** The allocation pass at an equal collection cadence for every configuration (EQUAL_CADENCE_ENV). */
  equalCadence: boolean;
  /** The ablation of the defaults (ablation.ts): its configurations, and the paired cost of each option. */
  ablation: boolean;
}

/**
 * The configurations of an ablation run: the reference, each ablated one, bare
 * and plain, with the A/A twin halfway round from the reference. A round runs
 * them in turn, rotated each round: the twin then sits as far from the
 * reference as an ablated configuration does on average, so the A/A band holds
 * the drift within a round that the other pairs see.
 */
export const ABLATION_RUN_CONFIGS: readonly Config[] = (() => {
  const others: Config[] = [...ABLATION_CONFIGS, 'bare', 'plain'];
  const half = Math.floor(others.length / 2);
  return [ABLATION_REFERENCE, ...others.slice(0, half), ABLATION_AA, ...others.slice(half)];
})();

/** The rounds and scenarios of the CPU mode when the command names none. */
export const CPU_MODE_ROUNDS = 9;
export const CPU_MODE_SCENARIOS: readonly Scenario[] = ['health', 'get'];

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
  /** Collections of the allocation pass per 100 000 requests: its cadence, which the bytes depend on. */
  allocCollectionsPer100k?: number;
}

/** The heap a configuration keeps alive, after a full collection at the end of each round. */
export interface LiveHeap {
  bytes: number;
  objects: number;
}

export interface ConfigResult {
  /** Every core scenario in a baseline; a method scenario when the run measured it. */
  scenarios: Record<CoreScenario, ScenarioCost> & Partial<Record<MethodScenario | OnDemandScenario, ScenarioCost>>;
  liveHeap: LiveHeap;
}

export interface Baseline {
  version: 3;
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

/**
 * Why a run that serves `routes` compares nothing with `baseline` against a regression limit:
 * the baseline was measured on the other routes. `undefined` when both serve the same routes.
 */
export function routesMismatch(baseline: Pick<Baseline, 'routes'>, routes: RouteMode): string | undefined {
  const measured = baselineRoutes(baseline);
  if (measured === routes) return undefined;
  return `the baseline was measured on the ${measured} routes and this run serves the ${routes} routes: pass --routes ${measured}`;
}

/** `pinned-1-cpu` when the host can pin the server to one CPU, `unpinned-<n>-cpus` otherwise. */
export type AllocMode =
  | `pinned-1-cpu`
  | `unpinned-${number}-cpus`
  | `pinned-1-cpu-equal-cadence`
  | `unpinned-${number}-cpus-equal-cadence`;

/** The CPUs a Linux CPU list names: `0-2,5` is 0, 1, 2 and 5. */
export function parseCpuList(list: string): number[] {
  const out: number[] = [];
  for (const part of list.trim().split(',').filter(Boolean)) {
    const [from, to] = part.split('-').map(Number);
    if (from === undefined || !Number.isInteger(from)) continue;
    const last = to === undefined ? from : to;
    for (let cpu = from; cpu <= last; cpu++) out.push(cpu);
  }
  return out;
}

/** How the bench pins its servers and its load on this host, or why it cannot. */
export interface Pinning {
  /** The CPUs this process may run on. */
  allowed: number[];
  canPin: boolean;
  /** The CPU each server runs on, and the CPUs of the load, as taskset lists. */
  serverCpu?: string;
  loadCpus?: string;
  /** Why the host cannot pin, when it cannot. */
  why?: string;
}

/**
 * The pinning of this host: the servers on the first CPU this process may run
 * on (`Cpus_allowed_list` of `/proc/self/status`, else every CPU), the load on
 * the others. It needs two allowed CPUs and `taskset`.
 */
export function hostPinning(
  status: string | undefined = readStatus(),
  cpuCount = cpus().length,
  hasTaskset = spawnSync(['sh', '-c', 'command -v taskset']).exitCode === 0,
): Pinning {
  const listed = status?.match(/^Cpus_allowed_list:\s*(.+)$/m)?.[1];
  const allowed = listed ? parseCpuList(listed) : Array.from({ length: cpuCount }, (_, cpu) => cpu);
  const why =
    allowed.length < 2
      ? `this process may run on ${allowed.length} CPU, and pinning the server apart from its load needs 2`
      : !hasTaskset
        ? 'taskset is not installed'
        : undefined;
  if (why) return { allowed, canPin: false, why };
  return { allowed, canPin: true, serverCpu: String(allowed[0]), loadCpus: allowed.slice(1).join(',') };
}

function readStatus(): string | undefined {
  try {
    return readFileSync('/proc/self/status', 'utf8');
  } catch {
    return undefined;
  }
}

export function allocModeOf(canPin: boolean, cpuCount: number, equalCadence = false): AllocMode {
  const mode = canPin ? 'pinned-1-cpu' : (`unpinned-${cpuCount}-cpus` as const);
  return equalCadence ? `${mode}-equal-cadence` : mode;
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
  if (baseline?.version !== 3) return `the baseline has version ${String(baseline?.version)}, not 3`;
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
// Allocation budgets.
// ---------------------------------------------------------------------------

export type BudgetShape = (typeof BUDGET_SHAPES)[number];
export type BudgetConfig = (typeof BUDGET_CONFIGS)[number];
export type ShapeBytes = Record<BudgetShape, number>;

/**
 * The bytes each request shape may allocate, per budgeted configuration, and
 * the runs they were set from: `measured` is the highest of the runs, and each
 * budget is its value plus the band, rounded up.
 */
export interface Budgets {
  version: 1;
  method: string;
  /** The band added to each measured value: the bytes' A/A band, in percent. */
  bandPercent: number;
  allocMode: AllocMode;
  bun: string;
  /** The kind of host the runs measured: platform, CPUs and model. */
  hostClass: string;
  recorded: { commit: string; date: string; cpus: number; cpuModel: string; load1: number };
  settings: {
    rounds: number;
    allocSeconds: number;
    warmup: number;
    connections: number;
    maxUnloggedShare: number;
  };
  /** Each run, in the order they ran. */
  runs: BudgetRun[];
  /** The highest of the runs' medians, per shape. */
  measured: Record<BudgetConfig, ShapeBytes>;
  budgets: Record<BudgetConfig, ShapeBytes>;
  /** budgetsDigest(budgets): the decision's check holds it, so a change of a budget changes the decision. */
  budgetsDigest: string;
  /** The routes the runs served; budgets that name none were measured on the compiled routes. */
  routes?: RouteMode;
}

/** The routes `budgets` were measured on. */
export function budgetRoutes(budgets: Pick<Budgets, 'routes'>): RouteMode {
  return budgets.routes ?? 'compiled';
}

/**
 * Why a budget check cannot compare its run with `budgets`, or `undefined`
 * when it can: the bytes compare only within one allocation mode, one Bun and
 * one kind of routes.
 */
export function budgetsRefusal(
  budgets: Pick<Budgets, 'allocMode' | 'bun' | 'routes'>,
  run: { allocMode: AllocMode; bun: string; routes: RouteMode },
): string | undefined {
  if (budgets.allocMode !== run.allocMode) {
    return `the budgets were measured ${budgets.allocMode}, this host runs ${run.allocMode}`;
  }
  if (budgets.bun !== run.bun) return `the budgets were measured on Bun ${budgets.bun}, this is Bun ${run.bun}`;
  const routes = budgetRoutes(budgets);
  if (routes !== run.routes)
    return `the budgets were measured on the ${routes} routes, this run serves the ${run.routes} routes`;
  return undefined;
}

/** One measured window of a budget run. */
export interface BudgetWindow {
  /** Bytes per request as the log reports them. */
  raw: number;
  /** Bytes per request with the collections that logged none counted at the others' average. */
  corrected: number;
  /** The window's collections, and those that logged no bytes. */
  collections: number;
  unlogged: number;
}

/** One budget run: its medians, and every window they come from. */
export interface BudgetRun {
  bytes: Record<BudgetConfig, ShapeBytes>;
  windows: Record<BudgetConfig, Record<BudgetShape, BudgetWindow[]>>;
}

/** The digest of the budgets, in a fixed order: `sha256:` and 64 hex digits. */
export function budgetsDigest(budgets: Record<BudgetConfig, ShapeBytes>): string {
  const ordered = BUDGET_CONFIGS.map((config) =>
    BUDGET_SHAPES.map((shape) => `${config}.${shape}=${budgets[config][shape]}`),
  );
  return `sha256:${createHash('sha256').update(ordered.flat().join('\n')).digest('hex')}`;
}

/** A measured value plus the band, rounded up to the byte. */
export function budgetOf(measured: number, bandPercent: number): number {
  return Math.ceil(measured * (1 + bandPercent / 100));
}

/** The committed budgets, checked: their version, the band, and a budget for every shape. A string says why not. */
export function readBudgets(text: string | undefined): Budgets | string {
  if (text === undefined) return 'no budgets file';
  let data: unknown;
  try {
    data = JSON.parse(text);
  } catch {
    return 'the budgets file is not JSON';
  }
  const budgets = data as Partial<Budgets> | null;
  if (budgets?.version !== 1) return `the budgets file has version ${String(budgets?.version)}, not 1`;
  if (typeof budgets.bandPercent !== 'number' || !(budgets.bandPercent >= 0)) return 'the budgets file has no band';
  if (typeof budgets.allocMode !== 'string' || typeof budgets.bun !== 'string') {
    return 'the budgets file records no allocation mode or Bun';
  }
  if (typeof budgets.hostClass !== 'string' || !Array.isArray(budgets.runs) || budgets.runs.length === 0) {
    return 'the budgets file records no host class or runs';
  }
  for (const config of BUDGET_CONFIGS) {
    for (const shape of BUDGET_SHAPES) {
      const budget = budgets.budgets?.[config]?.[shape];
      if (typeof budget !== 'number' || !Number.isFinite(budget) || budget <= 0) {
        return `the budgets file has no ${config} ${shape} budget`;
      }
    }
  }
  if (budgets.routes !== undefined && budgets.routes !== 'compiled' && budgets.routes !== 'generated') {
    return `the budgets file records routes ${String(budgets.routes)}, not compiled or generated`;
  }
  if (budgets.budgetsDigest !== budgetsDigest(budgets.budgets as Record<BudgetConfig, ShapeBytes>)) {
    return 'the budgets file records another digest than its budgets';
  }
  return budgets as Budgets;
}

/**
 * The share of an average cycle that a collection which logged no bytes
 * misses. Such a collection starts on a timer, part-way through a cycle. Two
 * fits of the bytes against u, the window's share of such collections, do not
 * agree:
 * - 60 windows of one tree, a quiet run and one at load 5.8 against each
 *   shape's quiet median (u from 0 to 9.8 %, one window above 5 %; not
 *   committed): raw -0.50 u, whole cycle +0.54 u, half cycle -0.03 u;
 * - 150 windows of budget runs with only Bun's timer off, within each run: raw
 *   -0.70 ± 0.05 u, whole cycle +0.32 ± 0.05 u, half cycle -0.19 ± 0.05 u.
 * Half a cycle stays the estimate; DEFAULT_BUDGET_UNLOGGED_SHARE bounds what
 * the disagreement can cost.
 */
export const UNLOGGED_CYCLE_SHARE = 0.5;

/**
 * The bytes of a window, with each of its collections that logged none
 * counted at half the average cycle of those that did (UNLOGGED_CYCLE_SHARE):
 * without it, such a collection lowers the window's bytes by its cycle.
 */
export function correctedBytes(bytes: number, collections: number, unlogged: number): number {
  if (unlogged <= 0 || collections <= unlogged) return bytes;
  return (bytes * (collections - unlogged + UNLOGGED_CYCLE_SHARE * unlogged)) / (collections - unlogged);
}

/** One budgeted shape: what it allocated, and what it may. */
export interface BudgetRow {
  config: BudgetConfig;
  shape: BudgetShape;
  bytes: number;
  budget: number;
  over: boolean;
}

export function checkBudgets(budgets: Budgets, measured: Record<BudgetConfig, ShapeBytes>): BudgetRow[] {
  return BUDGET_CONFIGS.flatMap((config) =>
    BUDGET_SHAPES.map((shape) => {
      const bytes = measured[config][shape];
      const budget = budgets.budgets[config][shape];
      return { config, shape, bytes, budget, over: bytes > budget };
    }),
  );
}

/** The line a shape over its budget fails with: the measured value and the budget. */
export function budgetFailure(row: BudgetRow): string {
  const percent = ((row.bytes - row.budget) / row.budget) * 100;
  return (
    `${row.config} ${row.shape}: ${row.bytes} B allocated per request, over its budget of ${row.budget} B ` +
    `(+${percent.toFixed(1)} %)`
  );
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
      if (route.body) {
        const n = route.body === 'unique' ? counter++ : 0;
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
    configs: ['bare', 'matched', 'plain'],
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
    budgets: DEFAULT_BUDGETS,
    checkBudgets: false,
    writeBudgets: false,
    budgetRuns: DEFAULT_BUDGET_RUNS,
    maxUnloggedShare: DEFAULT_BUDGET_UNLOGGED_SHARE,
    routes: 'generated',
    routesGiven: false,
    cpu: false,
    equalCadence: false,
    ablation: false,
  };
  let configsGiven = false;
  let routesGiven = false;
  let roundsGiven = false;
  let scenariosGiven = false;
  let allocSecondsGiven = false;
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
        configsGiven = true;
        break;
      }
      case '--scenarios': {
        const list = (argv[++i] ?? '').split(',').filter(Boolean);
        const unknown = list.filter((name) => !(ALL_SCENARIOS as readonly string[]).includes(name));
        if (list.length === 0 || unknown.length > 0) {
          throw new Error(`--scenarios takes a comma-separated list of ${ALL_SCENARIOS.join(', ')}`);
        }
        options.scenarios = ALL_SCENARIOS.filter((name) => list.includes(name));
        scenariosGiven = true;
        break;
      }
      case '--rounds':
        options.rounds = number(flag, argv[++i]);
        roundsGiven = true;
        break;
      case '--seconds':
        options.seconds = number(flag, argv[++i]);
        break;
      case '--alloc-seconds':
        options.allocSeconds = number(flag, argv[++i]);
        allocSecondsGiven = true;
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
      case '--cpu':
        options.cpu = true;
        break;
      case '--equal-cadence':
        options.equalCadence = true;
        break;
      case '--ablation':
        options.ablation = true;
        break;
      case '--no-pin':
        options.pin = false;
        break;
      case '--routes': {
        const routes = argv[++i];
        if (routes !== 'compiled' && routes !== 'generated') throw new Error('--routes takes compiled or generated');
        options.routes = routes;
        routesGiven = true;
        break;
      }
      case '--database-url':
        options.databaseUrl = argv[++i];
        if (!options.databaseUrl) throw new Error('--database-url needs a URL');
        break;
      case '--budgets':
        options.budgets = argv[++i] ?? '';
        if (!options.budgets) throw new Error('--budgets needs a path');
        break;
      case '--check-budgets':
        options.checkBudgets = true;
        break;
      case '--write-budgets':
        options.writeBudgets = true;
        break;
      case '--budget-runs':
        options.budgetRuns = number(flag, argv[++i]);
        break;
      case '--max-unlogged-share':
        options.maxUnloggedShare = number(flag, argv[++i]);
        if (options.maxUnloggedShare >= 1) throw new Error('--max-unlogged-share takes a share under 1');
        break;
      default:
        throw new Error(`unknown flag ${flag}`);
    }
  }
  if (options.equalCadence) {
    const other = [
      options.cpu && '--cpu',
      options.writeBaseline && '--write-baseline',
      options.checkBudgets && '--check-budgets',
      options.writeBudgets && '--write-budgets',
      options.maxBytesRegressionPercent !== undefined && '--max-bytes-regression-percent',
    ].filter(Boolean);
    if (other.length > 0) {
      throw new Error(
        `--equal-cadence compares bytes with plain at one cadence; the baseline and the budgets are measured at the default cadence: drop ${other.join(', ')}`,
      );
    }
    if (!allocSecondsGiven) options.allocSeconds = EQUAL_CADENCE_MIN_ALLOC_SECONDS;
    if (options.allocSeconds < EQUAL_CADENCE_MIN_ALLOC_SECONDS) {
      throw new Error(`--equal-cadence takes --alloc-seconds ${EQUAL_CADENCE_MIN_ALLOC_SECONDS} or more`);
    }
  }
  if (options.cpu) {
    const other = [
      options.writeBaseline && '--write-baseline',
      options.checkBudgets && '--check-budgets',
      options.writeBudgets && '--write-budgets',
      options.maxRegressionPercent !== undefined && '--max-regression-percent',
      options.maxBytesRegressionPercent !== undefined && '--max-bytes-regression-percent',
    ].filter(Boolean);
    for (const flag of ['--baseline', '--budgets', '--budget-runs', '--max-unlogged-share', '--alloc-seconds']) {
      if (argv.includes(flag)) other.push(flag);
    }
    if (other.length > 0) throw new Error(`--cpu measures CPU alone, against no baseline: drop ${other.join(', ')}`);
    // The median's interval needs quartiles: with fewer rounds it reads 0.
    if (options.rounds < 3) throw new Error('--cpu takes 3 rounds or more');
    // wrk takes whole seconds.
    if (!Number.isInteger(options.seconds) || !Number.isInteger(options.warmup)) {
      throw new Error('--cpu takes whole seconds for --seconds and --warmup');
    }
    if (!roundsGiven) options.rounds = CPU_MODE_ROUNDS;
    if (!scenariosGiven) options.scenarios = [...CPU_MODE_SCENARIOS];
  }
  if (options.ablation) {
    const other = [
      configsGiven && '--configs',
      options.writeBaseline && '--write-baseline',
      options.checkBudgets && '--check-budgets',
      options.writeBudgets && '--write-budgets',
      options.maxRegressionPercent !== undefined && '--max-regression-percent',
      options.maxBytesRegressionPercent !== undefined && '--max-bytes-regression-percent',
      options.equalCadence && '--equal-cadence',
      argv.includes('--baseline') && '--baseline',
    ].filter(Boolean);
    if (other.length > 0) {
      throw new Error(
        `--ablation measures its own configurations against default, not a baseline: drop ${other.join(', ')}`,
      );
    }
    options.configs = [...ABLATION_RUN_CONFIGS];
    if (!scenariosGiven) options.scenarios = [...ABLATION_SCENARIOS];
    const methods = options.scenarios.filter((name) => (METHOD_SCENARIOS as readonly string[]).includes(name));
    if (methods.length > 0) {
      throw new Error(`--ablation measures plain, which has no answer of its own for ${methods.join(', ')}: drop them`);
    }
  }
  if (options.checkBudgets && options.writeBudgets) {
    throw new Error('--check-budgets and --write-budgets are two runs: pass one');
  }
  // A budget check serves the routes its budgets were measured on, unless --routes says otherwise.
  options.routesGiven = routesGiven;
  const methodScenarios = options.scenarios.filter((name) => (METHOD_SCENARIOS as readonly string[]).includes(name));
  if (methodScenarios.length > 0 && options.configs.includes('plain')) {
    throw new Error(
      `${methodScenarios.join(', ')} measure the framework's own answers: choose --configs without plain`,
    );
  }
  return options;
}

/** Whether `config` serves the routes generated for it: only a framework configuration; plain serves its own. */
export function servesGeneratedRoutes(mode: RouteMode, config: Config): boolean {
  return mode === 'generated' && config !== 'plain';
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

/**
 * A port nothing listens on right now. PostgreSQL cannot announce a port it
 * binds itself, so the caller starts it there and tries another when it fails
 * to bind, as another process can take the port in between.
 */
async function freePort(): Promise<number> {
  const server = Bun.listen({ hostname: '127.0.0.1', port: 0, socket: { data() {} } });
  const { port } = server;
  server.stop(true);
  return port;
}

/** How many ports `startPostgres` tries before it gives up. */
const POSTGRES_START_ATTEMPTS = 5;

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

/** The connections the throwaway cluster accepts: the pools of every server of an ablation run, with room. */
const MAX_CONNECTIONS = 500;

/** A throwaway PostgreSQL cluster; PostgreSQL refuses root, so under root it runs as `postgres`. */
async function startPostgres(cpuList?: string): Promise<{ url: string; stop: () => void }> {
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
  // pg_ctl -w answers only once the postmaster of this data directory is ready, so a port another process
  // took makes the start fail: the next attempt picks a new port.
  let port = 0;
  try {
    for (let attempt = 1; ; attempt++) {
      port = await freePort();
      try {
        // pg_ctl's children, the server and its backends, inherit its CPUs.
        run(
          pinned(cpuList, [
            join(bin, 'pg_ctl'),
            '-D',
            dataDir,
            '-l',
            join(dir, 'server.log'),
            '-w',
            '-o',
            // An ablation run keeps two servers for each of its 15 configurations, each with its own pool.
            `-p ${port} -k ${dir} -c listen_addresses=127.0.0.1 -c fsync=off -c synchronous_commit=off -c max_connections=${MAX_CONNECTIONS}`,
            'start',
          ]),
        );
        break;
      } catch (error) {
        if (attempt === POSTGRES_START_ATTEMPTS) throw error;
      }
    }
    // The port the postmaster of our data directory records is the one the bench connects to.
    const recorded = readFileSync(join(dataDir, 'postmaster.pid'), 'utf8').split('\n')[3];
    if (Number(recorded) !== port)
      throw new Error(`the PostgreSQL of ${dataDir} listens on ${recorded}, not on ${port}`);
    run([join(bin, 'createdb'), '-h', '127.0.0.1', '-p', String(port), '-U', 'postgres', 'bench']);
  } catch (error) {
    remove();
    throw error;
  }
  return { url: `postgres://postgres@127.0.0.1:${port}/bench`, stop: remove };
}

/**
 * The environment the bench's servers and load run in: the caller's, without
 * what would change what a server allocates. A runner such as `putnami test`
 * sets `PUTNAMI_*` variables and `BUN_JSC_*` collector options
 * (`BUN_JSC_numberOfGCMarkers`): under that environment, `health` allocated
 * about 60 bytes more per request than from a shell, and without both
 * prefixes as much as from a shell. Which variable moves the bytes is not
 * isolated.
 */
export function benchEnv(env: Record<string, string | undefined>): Record<string, string | undefined> {
  return Object.fromEntries(
    Object.entries(env).filter(
      ([name]) => !name.startsWith('PUTNAMI_') && !name.startsWith('BUN_JSC_') && name !== 'DATABASE_BINDINGS',
    ),
  );
}

function pinned(cpuList: string | undefined, cmd: string[]): string[] {
  return cpuList ? ['taskset', '-c', cpuList, ...cmd] : cmd;
}

/**
 * A server runs one of two passes. The `cpu` pass serves as shipped: its CPU
 * time, collections and live heap are measured. The `alloc` pass turns the
 * collection timers off (ALLOC_PASS_ENV): on one or two CPUs, as pinned, the
 * collections they start log no allocated bytes, so their share would follow
 * the host's throughput. Without them, an allocation starts every collection
 * under load, and each logs the bytes of its cycle: its bytes allocated are
 * measured.
 */
export type Pass = 'cpu' | 'alloc';

/**
 * The collection threshold of `--equal-cadence`, in bytes. JavaScriptCore
 * collects when the heap reaches the larger of a minimum heap size and its
 * live heap times a growth factor (2, 1.5 or 1.24 by heap size in Bun 1.4.5),
 * so a subject with a larger live heap, more code loaded, collects less
 * often; on `get`, Bun's SQL and HTTP path allocates more bytes per request
 * at a slower cadence. With the growth factors at 1 and every minimum
 * heap size at 64 MiB, every configuration collects after about 60 MB
 * allocated, whatever its live heap: an equal cadence. A growth factor alone
 * does not equalize it: at 8, plain Bun, with a 1 MB live heap, still
 * collected 5 to 7 times as often as bare, with 4.5 MB (README.md, "Equal cadence").
 */
export const EQUAL_CADENCE_HEAP_BYTES = 64 * 1_048_576;

/** What `--equal-cadence` adds to the allocation pass. */
export const EQUAL_CADENCE_ENV: Readonly<Record<string, string>> = {
  BUN_JSC_smallHeapGrowthFactor: '1',
  BUN_JSC_mediumHeapGrowthFactor: '1',
  BUN_JSC_largeHeapGrowthFactor: '1',
  BUN_JSC_smallHeapSize: String(EQUAL_CADENCE_HEAP_BYTES),
  BUN_JSC_mediumHeapSize: String(EQUAL_CADENCE_HEAP_BYTES),
  BUN_JSC_largeHeapSize: String(EQUAL_CADENCE_HEAP_BYTES),
};

/**
 * The shortest allocation window of `--equal-cadence`, in seconds: a window
 * carries about one collection cycle of error, and at 60 MB a cycle a 5 s
 * window held 6 to 10 collections, its bytes spreading 17 to 22 % over rounds.
 */
export const EQUAL_CADENCE_MIN_ALLOC_SECONDS = 60;

/**
 * The collection timers the `alloc` pass turns off: Bun's, and the eden and
 * full timers of JavaScriptCore, whose delay grows as their share of CPU per
 * MiB shrinks. A collection either timer starts logs no allocated bytes; on a
 * busy host the server serves fewer requests a second, the timers start a
 * larger share of the collections, and the window cannot be measured. With
 * the timers off, an allocation starts each collection in a window.
 */
export const ALLOC_PASS_ENV: Readonly<Record<string, string>> = {
  BUN_GC_TIMER_DISABLE: '1',
  BUN_JSC_percentCPUPerMBForEdenTimer: '0.000000001',
  BUN_JSC_percentCPUPerMBForFullTimer: '0.000000001',
  BUN_JSC_collectionTimerMaxPercentCPU: '0.000000001',
};

/** A served configuration: its process, its URL, its collection totals and its live heap on demand. */
interface Served {
  config: Config;
  pass: Pass;
  server: Subprocess;
  url: string;
  gc: GcTotals;
  liveHeap(): Promise<LiveHeap>;
}

/** The environment of the subject in `config`; it binds a free port itself (PORT=0) and prints it. */
function subjectEnv(config: Config, databaseUrl: string): Record<string, string | undefined> {
  return {
    ...benchEnv(process.env),
    NODE_ENV: 'production',
    PORT: '0',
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
    env: { ...subjectEnv(config, databaseUrl), REQUEST_CPU_EMIT_ROUTES: path },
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
  logGc = true,
  equalCadence = false,
): Promise<Served> {
  const server = spawn(
    pinned(cpuList, [
      process.execPath,
      'run',
      '--no-orphans',
      '--no-install',
      '--smol',
      '--preload',
      HEAP_PROBE,
      config === 'plain' ? PLAIN_SUBJECT : SUBJECT,
    ]),
    {
      cwd: import.meta.dir,
      env: {
        ...subjectEnv(config, databaseUrl),
        // The CPU mode reads no collection: its servers log none, as in production.
        BUN_JSC_logGC: logGc ? '1' : undefined,
        // The CPU pass serves as shipped, whatever the caller's environment turns off.
        ...(pass === 'alloc'
          ? { ...ALLOC_PASS_ENV, ...(equalCadence ? EQUAL_CADENCE_ENV : {}) }
          : { BUN_GC_TIMER_DISABLE: undefined }),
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
  let announced: (port: number) => void = () => {};
  const bound = new Promise<number>((resolve) => {
    announced = resolve;
  });
  const onLine = (line: string) => {
    if (gcLog.read(line)) return;
    if (line.startsWith(PORT_LINE_PREFIX)) {
      announced(Number(line.slice(PORT_LINE_PREFIX.length)));
      return;
    }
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
  const deadline = Date.now() + 60_000;
  // The subject's own line names the port: a request to a port chosen beforehand could reach another process's server.
  let timer: ReturnType<typeof setTimeout> | undefined;
  const port = await Promise.race([
    bound,
    server.exited.then(() => undefined),
    new Promise<undefined>((resolve) => {
      timer = setTimeout(() => resolve(undefined), 60_000);
    }),
  ]);
  clearTimeout(timer);
  if (port === undefined) {
    server.kill();
    await Bun.sleep(100);
    throw new Error(`the ${config} server announced no port:\n${output}`);
  }
  const url = `http://127.0.0.1:${port}`;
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
    env: benchEnv(process.env),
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

/**
 * A window too many of whose collections logged no bytes: a collection that
 * no allocation started, which ALLOC_PASS_ENV leaves rare, misses its cycle's
 * bytes. The budget run measures such a window again.
 */
export class UnloggedWindow extends Error {}

/** How many times the budget run measures a window again after an UnloggedWindow. */
export const BUDGET_WINDOW_RETRIES = 3;

/** Runs `measure`, again after each UnloggedWindow, up to `retries` more times. */
export async function retryUnlogged<T>(
  measure: () => Promise<T>,
  retries: number,
  onRetry: (error: Error) => void,
): Promise<T> {
  for (let attempt = 0; ; attempt++) {
    try {
      return await measure();
    } catch (error) {
      if (!(error instanceof UnloggedWindow) || attempt >= retries) throw error;
      onRetry(error);
    }
  }
}

/** What a measured window needs besides its server. */
interface WindowContext {
  routesOf: (scenario: Scenario, config: Config) => RouteRequest[];
  warmup: number;
  connections: number;
  loadCpus: string | undefined;
  sql: InstanceType<typeof Bun.SQL>;
  /** The one-minute load average after each window. */
  load1: number[];
  /** The share of a window's collections that may log no bytes (MAX_UNLOGGED_SHARE by default). */
  maxUnloggedShare?: number;
}

/** One measured window on one server, after its warm-up. */
async function measureWindow(
  ctx: WindowContext,
  served: Served,
  scenario: Scenario,
  seconds: number,
): Promise<ScenarioCost & { collections: number }> {
  const routes = ctx.routesOf(scenario, served.config);
  await load(served.url, routes, ctx.warmup, ctx.connections, ctx.loadCpus);
  await Bun.sleep(SETTLE_MS);
  const cpuBefore = cpuUs(served.server.pid);
  const gcBefore = { ...served.gc };
  const result = await load(served.url, routes, seconds, ctx.connections, ctx.loadCpus);
  await Bun.sleep(SETTLE_MS);
  const cpuSpent = cpuUs(served.server.pid) - cpuBefore;
  const gcAfter = { ...served.gc };
  ctx.load1.push(loadavg()[0] as number);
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
  const maxUnlogged = ctx.maxUnloggedShare ?? MAX_UNLOGGED_SHARE;
  if (served.pass === 'alloc' && unlogged > maxUnlogged * collections) {
    throw new UnloggedWindow(
      `${served.config} ${scenario}: ${unlogged} of the window's ${collections} collections logged no allocated bytes, ` +
        `more than ${maxUnlogged * 100} %: the bytes would miss their cycles`,
    );
  }
  if (served.pass === 'alloc' && unlogged > 0) {
    log(
      `  ${unlogged} of ${collections} collections of this window logged no allocated bytes: the bytes miss their cycles`,
    );
  }
  // Inserted rows, dead or alive, would make the next list scan and count more pages.
  if (scenario === 'insert' || scenario === 'mixed') {
    await ctx.sql`DELETE FROM users WHERE email LIKE ${`${LOAD_PREFIX}%${BENCH_DOMAIN}`}`;
    await ctx.sql`VACUUM ANALYZE users`;
  }
  return { ...windowCost(result.requests, cpuSpent, gcBefore, gcAfter), collections };
}

/** The requests of each scenario, for the seeded user `id`. */
function routesFor(id: string): (scenario: Scenario, config: Config) => RouteRequest[] {
  const requests: Record<RouteName, RouteRequest> = {
    probe: { method: 'GET', path: '/livez', expectStatus: 200 },
    health: { method: 'GET', path: '/health', expectStatus: 200 },
    get: { method: 'GET', path: `/users/${id}`, expectStatus: 200 },
    list: { method: 'GET', path: '/users?limit=20', expectStatus: 200 },
    insert: { method: 'POST', path: '/users', body: 'unique', expectStatus: 201 },
    check: { method: 'POST', path: '/check', body: 'fixed', expectStatus: 200 },
  };
  return (scenario, config) => {
    if (scenario === 'mixed') return ROUTES.map((route) => requests[route]);
    if (scenario === 'inject') return [{ method: 'GET', path: '/inject', expectStatus: 200 }];
    if (scenario === 'head' || scenario === 'options' || scenario === 'wrong') {
      return [methodRequest(scenario, config, `/users/${id}`)];
    }
    return [requests[scenario]];
  };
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
 * server handles them (`default`, its ablations but `no-methods`, and
 * `matched`), 404 where it does not (`httpMethods: false`); a method the path does not serve is 405 in every
 * configuration.
 */
export function methodRequest(scenario: MethodScenario, config: Config, path: string): RouteRequest {
  const handled = config !== 'bare' && config !== 'off' && config !== 'no-methods' && config !== 'plain';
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

/**
 * The paired costs of an ablation run of the full bench, in bytes and in CPU:
 * the samples of a configuration and scenario are in round order, one per round.
 */
export function ablationOfRounds(samples: ReadonlyMap<Config, Partial<Record<Scenario, ScenarioCost[]>>>): {
  bytes: ReturnType<typeof pairedCosts>;
  cpu: ReturnType<typeof pairedCosts>;
} {
  const values = (measure: 'bytes' | 'cpuUs'): RoundValue[] =>
    [...samples].flatMap(([server, scenarios]) =>
      Object.entries(scenarios).flatMap(([scenario, rounds]) =>
        (rounds ?? []).map((cost, round) => ({ round, server, scenario, value: cost[measure] })),
      ),
    );
  const pairs = ablationPairs([...samples.keys()]);
  return { bytes: pairedCosts(values('bytes'), pairs), cpu: pairedCosts(values('cpuUs'), pairs) };
}

/** The medians of a configuration's rounds, rounded for print and storage. */
export function summarize(samples: Partial<Record<Scenario, ScenarioCost[]>>, heaps: LiveHeap[]): ConfigResult {
  const measured = ALL_SCENARIOS.filter((scenario) => (samples[scenario]?.length ?? 0) > 0);
  const scenarios = Object.fromEntries(
    measured.map((scenario) => {
      const rounds = samples[scenario] as ScenarioCost[];
      const of = (key: keyof ScenarioCost) => median(rounds.map((round) => round[key] as number));
      return [
        scenario,
        {
          cpuUs: Number(of('cpuUs').toFixed(1)),
          bytes: Math.round(of('bytes')),
          edenPer100k: Number(of('edenPer100k').toFixed(1)),
          fullPer100k: Number(of('fullPer100k').toFixed(1)),
          unlogged: of('unlogged'),
          ...(rounds.every((round) => round.allocCollectionsPer100k !== undefined)
            ? { allocCollectionsPer100k: Number(of('allocCollectionsPer100k').toFixed(1)) }
            : {}),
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

interface Host {
  /** Stops the throwaway cluster the bench owns, when interrupted. */
  stopDatabase?: () => void;
  allocMode: AllocMode;
  allocCpus: string | undefined;
  loadCpus: string | undefined;
  cpuCount: number;
}

/**
 * The budget run: the allocation pass alone, on the budgeted configurations
 * and shapes. Each server first serves every route through one warm-up, as a
 * long-running service has, then each shape is measured; rounds rotate the
 * configuration and shape order, and each shape keeps the median of its
 * rounds. It writes the budgets with `--write-budgets`, and otherwise checks
 * them: exit 1 when a shape allocates over its budget, 2 when the budgets
 * cannot be compared.
 */
async function runBudgets(options: Options, databaseUrl: string, sharedDatabase: boolean, host: Host) {
  const read = readBudgets(existsSync(options.budgets) ? readFileSync(options.budgets, 'utf8') : undefined);
  if (options.checkBudgets && typeof read === 'string') {
    log(`cannot check the budgets: ${options.budgets}: ${read}`);
    process.exitCode = 2;
    return;
  }
  const committed = typeof read === 'string' ? undefined : read;
  if (options.checkBudgets && committed) {
    const routes = options.routesGiven ? options.routes : budgetRoutes(committed);
    options.routes = routes;
    const refused = budgetsRefusal(committed, { allocMode: host.allocMode, bun: Bun.version, routes });
    if (refused) {
      log(`cannot check the budgets: ${refused}`);
      process.exitCode = 2;
      return;
    }
  }
  const servers: Served[] = [];
  // The routes generated for each configuration, removed with the run.
  const routesDir = options.routes === 'generated' ? mkdtempSync(join(tmpdir(), 'request-cpu-routes-')) : undefined;
  const interrupted = () => {
    for (const proc of running) proc.kill();
    for (const served of servers) served.server.kill();
    host.stopDatabase?.();
    if (routesDir) rmSync(routesDir, { recursive: true, force: true });
    process.exit(130);
  };
  process.once('SIGINT', interrupted);
  process.once('SIGTERM', interrupted);
  const sql = new Bun.SQL(databaseUrl, { max: 1 });
  try {
    for (const config of BUDGET_CONFIGS) {
      let routes: string | undefined;
      if (routesDir) {
        routes = join(routesDir, `${config}.routes.gen.ts`);
        await emitSubjectRoutes(config, databaseUrl, routes);
      }
      servers.push(await startServer(config, 'alloc', databaseUrl, host.allocCpus, routes));
    }
    const routesOf = routesFor(await seed((servers[0] as Served).url));
    const load1: number[] = [];
    const ctx: WindowContext = {
      routesOf,
      warmup: options.warmup,
      connections: options.connections,
      loadCpus: host.loadCpus,
      sql,
      load1,
      maxUnloggedShare: options.maxUnloggedShare,
    };
    for (const served of servers) {
      await load(served.url, routesOf('mixed', served.config), options.warmup, options.connections, host.loadCpus);
    }
    const runCount = options.writeBudgets ? options.budgetRuns : 1;
    const runs: BudgetRun[] = [];
    let remeasured = 0;
    for (let run = 0; run < runCount; run++) {
      const windows = Object.fromEntries(
        BUDGET_CONFIGS.map((config) => [config, Object.fromEntries(BUDGET_SHAPES.map((shape) => [shape, []]))]),
      ) as unknown as Record<BudgetConfig, Record<BudgetShape, BudgetWindow[]>>;
      for (let round = 0; round < options.rounds; round++) {
        for (const served of roundOrder(servers, round)) {
          for (const shape of roundOrder(BUDGET_SHAPES, round)) {
            const cost = await retryUnlogged(
              () => measureWindow(ctx, served, shape, options.allocSeconds),
              BUDGET_WINDOW_RETRIES,
              (error) => {
                remeasured++;
                log(`  ${error.message}; measuring the window again`);
              },
            );
            const bytes = correctedBytes(cost.bytes, cost.collections, cost.unlogged);
            windows[served.config as BudgetConfig][shape].push({
              raw: Math.round(cost.bytes),
              corrected: Math.round(bytes),
              collections: cost.collections,
              unlogged: cost.unlogged,
            });
            log(
              `run ${run + 1}/${runCount} round ${round + 1}/${options.rounds}  ${served.config.padEnd(7)}  ` +
                `${shape.padEnd(6)}  ${Math.round(bytes)} B  (${cost.unlogged}/${cost.collections} unlogged)`,
            );
          }
        }
      }
      const medians = Object.fromEntries(
        BUDGET_CONFIGS.map((config) => [
          config,
          Object.fromEntries(
            BUDGET_SHAPES.map((shape) => [
              shape,
              Math.round(median(windows[config][shape].map((window) => window.corrected))),
            ]),
          ),
        ]),
      ) as Record<BudgetConfig, ShapeBytes>;
      runs.push({ bytes: medians, windows });
      log(`run ${run + 1}/${runCount}: ${JSON.stringify(medians)}, ${remeasured} window(s) measured again so far`);
    }
    const measured = Object.fromEntries(
      BUDGET_CONFIGS.map((config) => [
        config,
        Object.fromEntries(
          BUDGET_SHAPES.map((shape) => [shape, Math.max(...runs.map((run) => run.bytes[config][shape]))]),
        ),
      ]),
    ) as Record<BudgetConfig, ShapeBytes>;

    if (options.writeBudgets) {
      const bandPercent = BUDGET_BAND_PERCENT;
      const limits = Object.fromEntries(
        BUDGET_CONFIGS.map((config) => [
          config,
          Object.fromEntries(BUDGET_SHAPES.map((shape) => [shape, budgetOf(measured[config][shape], bandPercent)])),
        ]),
      ) as Record<BudgetConfig, ShapeBytes>;
      const budgets: Budgets = {
        version: 1,
        method:
          'Bytes allocated per request, median of the rounds, on the allocation pass alone: the sum of the bytes each ' +
          'collection of the window reports as allocated in its cycle (BUN_JSC_logGC=1), with the collection timers of Bun and JavaScriptCore off, ' +
          'after one warm-up of every route; configuration and shape order rotated each round; keep-alive load from a ' +
          'separate process; NODE_ENV=production, --smol. A collection that logged no bytes counts at half the ' +
          "average cycle of the window's others, and a window where more than settings.maxUnloggedShare logged none is measured again, " +
          'up to 3 times; each run records every window. ' +
          'measured is the highest of the runs; each budget is its value plus bandPercent, rounded up.',
        bandPercent,
        allocMode: host.allocMode,
        bun: Bun.version,
        hostClass: `${process.platform} ${process.arch}, ${host.cpuCount} CPUs (${cpus()[0]?.model ?? 'unknown'})`,
        recorded: {
          commit: gitCommit(),
          date: new Date().toISOString().slice(0, 10),
          cpus: host.cpuCount,
          cpuModel: cpus()[0]?.model ?? 'unknown',
          load1: Number(Math.max(...load1).toFixed(2)),
        },
        settings: {
          rounds: options.rounds,
          allocSeconds: options.allocSeconds,
          warmup: options.warmup,
          connections: options.connections,
          maxUnloggedShare: options.maxUnloggedShare,
        },
        runs,
        measured,
        budgets: limits,
        budgetsDigest: budgetsDigest(limits),
        routes: options.routes,
      };
      writeFileSync(options.budgets, `${JSON.stringify(budgets, null, 2)}\n`);
      log(`budgets written to ${options.budgets}`);
      if (options.json) process.stdout.write(`${JSON.stringify({ allocMode: host.allocMode, measured, budgets })}\n`);
      return;
    }

    const rows = checkBudgets(committed as Budgets, measured);
    if (options.json) {
      process.stdout.write(`${JSON.stringify({ allocMode: host.allocMode, rows, remeasured })}\n`);
    } else {
      const lines = ['config   shape   bytes/req   budget'];
      for (const row of rows) {
        lines.push(
          `${row.config.padEnd(9)}${row.shape.padEnd(8)}${String(row.bytes).padStart(9)}${String(row.budget).padStart(9)}` +
            (row.over ? '  over' : ''),
        );
      }
      process.stdout.write(`${lines.join('\n')}\n`);
    }
    const over = rows.filter((row) => row.over);
    for (const row of over) log(budgetFailure(row));
    if (over.length > 0) process.exitCode = 1;
  } finally {
    if (sharedDatabase) await sql`DELETE FROM users WHERE email LIKE ${`%${BENCH_DOMAIN}`}`.catch(() => {});
    await sql.close();
    for (const served of servers) {
      served.server.kill();
      await served.server.exited;
    }
    if (routesDir) rmSync(routesDir, { recursive: true, force: true });
  }
}

/** One CPU-mode window's load: wrk when it can drive the routes and is installed, else the bench's load process. */
async function cpuLoad(
  url: string,
  routes: RouteRequest[],
  seconds: number,
  connections: number,
  placement: CpuPlacement,
  wrk: { path: string; scripts: string } | undefined,
): Promise<LoadResult & { driver: 'wrk' | 'bun' }> {
  if (!wrk) return { ...(await load(url, routes, seconds, connections, placement.load)), driver: 'bun' };
  const route = routes[0] as RouteRequest;
  const body =
    route.body === 'fixed'
      ? JSON.stringify({ email: `${LOAD_PREFIX}wrk-0${BENCH_DOMAIN}`, name: 'Bench 0', age: 30 })
      : undefined;
  const script = join(wrk.scripts, `${route.method}.lua`);
  writeFileSync(script, wrkScript(route, body));
  const threads = wrkThreads(placement.load, cpus().length);
  const proc = spawn(
    pinned(placement.load, [
      wrk.path,
      `-t${threads}`,
      `-c${Math.max(connections, threads)}`,
      `-d${seconds}s`,
      '-s',
      script,
      url + route.path,
    ]),
    { stdout: 'pipe', stderr: 'pipe' },
  );
  running.add(proc);
  const [out, err] = await Promise.all([new Response(proc.stdout).text(), new Response(proc.stderr).text()]);
  await proc.exited;
  running.delete(proc);
  if (proc.exitCode !== 0) throw new Error(`wrk failed (exit ${proc.exitCode}): ${err.slice(-2000)}`);
  return { ...parseWrk(out), driver: 'wrk' };
}

/**
 * The CPU mode: CPU time per request alone, at A/B precision. Every server
 * runs on one CPU, the database on another and the load on the rest when the
 * host allows; wrk drives the routes it can; plain runs twice, `plain` and
 * `plain-aa`, so the run measures its own A/A band; each round starts a
 * fresh server of each name, whose CPU offset is drawn at its start; the
 * windows of a round rotate and every other round reverses; each round
 * records the load and the steal around it. It prints per server and scenario the median CPU per
 * request, its quartiles, the user and system split, and the paired gap to
 * plain.
 */
async function runCpu(options: Options) {
  const pinning = hostPinning();
  const hasTaskset = spawnSync(['sh', '-c', 'command -v taskset']).exitCode === 0;
  const placement: CpuPlacement = options.pin
    ? cpuPlacement(pinning.allowed, hasTaskset, !options.databaseUrl)
    : { notes: ['--no-pin: the server, the database and the load run unpinned'] };
  const warned = new Set<string>();
  const warn = (message: string) => {
    if (warned.has(message)) return;
    warned.add(message);
    log(`warning: ${message}`);
  };
  for (const note of placement.notes) warn(note);
  const wrkPath = spawnSync(['sh', '-c', 'command -v wrk']).stdout.toString().trim();
  if (!wrkPath)
    warn("wrk is not installed: the bench's own load process drives every window, and may not keep the server busy");
  const owned = options.databaseUrl ? undefined : await startPostgres(placement.database);
  const databaseUrl = options.databaseUrl ?? (owned?.url as string);
  // After the cluster, which removes its own directory when it fails to start.
  const scratch = mkdtempSync(join(tmpdir(), 'request-cpu-cpu-'));
  const servers: { name: string; served: Served }[] = [];
  const interrupted = () => {
    for (const proc of running) proc.kill();
    for (const { served } of servers) served.server.kill();
    owned?.stop();
    rmSync(scratch, { recursive: true, force: true });
    process.exit(130);
  };
  process.once('SIGINT', interrupted);
  process.once('SIGTERM', interrupted);
  const sql = new Bun.SQL(databaseUrl, { max: 1 });
  try {
    const names = options.configs.flatMap((config) => (config === 'plain' ? ['plain', AA_SERVER] : [config]));
    if (!options.configs.includes('plain')) warn('plain is not measured: no gap to plain and no A/A band');
    const configOf = (name: string): Config => (name === AA_SERVER ? 'plain' : (name as Config));
    const routeFiles = new Map<Config, string | undefined>();
    for (const config of options.configs) {
      let routes: string | undefined;
      if (servesGeneratedRoutes(options.routes, config)) {
        routes = join(scratch, `${config}.routes.gen.ts`);
        await emitSubjectRoutes(config, databaseUrl, routes);
      }
      routeFiles.set(config, routes);
    }
    // Inserted rows, dead or alive, would make the next list scan and count more pages.
    const removeInserted = async () => {
      await sql`DELETE FROM users WHERE email LIKE ${`${LOAD_PREFIX}%${BENCH_DOMAIN}`}`;
      await sql`VACUUM ANALYZE users`;
    };
    let routesOf: ((scenario: Scenario, config: Config) => RouteRequest[]) | undefined;
    // Each round runs a fresh server of each name, started in the round's order: a server process keeps a CPU
    // offset of its own for its whole life (README.md, "CPU mode"), drawn again at each start.
    const startRound = async (round: number) => {
      for (const { served } of servers.splice(0)) {
        served.server.kill();
        await served.server.exited;
      }
      for (const name of cpuRoundOrder(names, round)) {
        const config = configOf(name);
        servers.push({
          name,
          served: await startServer(config, 'cpu', databaseUrl, placement.server, routeFiles.get(config), false),
        });
      }
      routesOf ??= routesFor(await seed((servers[0] as { served: Served }).served.url));
      // Each server first serves every route, as the full bench's earlier windows have.
      for (const { served } of servers) {
        await load(served.url, routesOf('mixed', served.config), options.warmup, options.connections, placement.load);
      }
      await removeInserted();
      return { routesOf, servedOf: new Map(servers.map(({ name, served }) => [name, served])) };
    };
    let current = await startRound(0);
    // One driver per scenario, the same for every server, so its servers are kept equally busy.
    const wrkOf = new Map(
      options.scenarios.map((scenario) => {
        const choice = scenarioDriver(
          names.map((name) => current.routesOf(scenario, configOf(name))),
          wrkPath !== '',
        );
        if (choice.driver === 'bun') warn(`the bench's own load process drives ${scenario}: ${choice.why}`);
        return [scenario, choice.driver === 'wrk' ? { path: wrkPath, scripts: scratch } : undefined] as const;
      }),
    );
    const pairs = names.flatMap((name) => options.scenarios.map((scenario) => ({ name, scenario })));
    const windows: CpuWindow[] = [];
    const rounds: { round: number; loadBefore: number[]; loadAfter: number[]; stealPercent: number }[] = [];
    const stealNow = () => cpuStealTicks(readFileSync('/proc/stat', 'utf8'), placement.server);
    const ticksNow = (pid: number) => processTicks(readFileSync(`/proc/${pid}/stat`, 'utf8'));
    for (let round = 0; round < options.rounds; round++) {
      if (round > 0) current = await startRound(round);
      const loadBefore = loadavg().map((value) => Number(value.toFixed(2)));
      const roundSteal = stealNow();
      for (const { name, scenario } of cpuRoundOrder(pairs, round)) {
        const served = current.servedOf.get(name) as Served;
        const routes = current.routesOf(scenario, served.config);
        const wrk = wrkOf.get(scenario);
        await cpuLoad(served.url, routes, options.warmup, options.connections, placement, wrk);
        await Bun.sleep(SETTLE_MS);
        const before = ticksNow(served.server.pid);
        const stealBefore = stealNow();
        const started = performance.now();
        const result = await cpuLoad(served.url, routes, options.seconds, options.connections, placement, wrk);
        // The load's own time: the settle pause below finishes the window's requests, not more load.
        const wall = performance.now() - started;
        await Bun.sleep(SETTLE_MS);
        const after = ticksNow(served.server.pid);
        const stealAfter = stealNow();
        if (result.requests === 0 || result.errors > 0) {
          throw new Error(`${name} ${scenario}: ${result.requests} answered as expected, ${result.errors} did not`);
        }
        if (scenario === 'insert' || scenario === 'mixed') await removeInserted();
        const user = (after.user - before.user) * CLOCK_TICK_US;
        const system = (after.system - before.system) * CLOCK_TICK_US;
        const window: CpuWindow = {
          round,
          server: name,
          scenario,
          requests: result.requests,
          cpuUs: (user + system) / result.requests,
          userUs: user / result.requests,
          systemUs: system / result.requests,
          busy: (user + system) / 1000 / wall,
          stealPercent:
            ((stealAfter.steal - stealBefore.steal) / Math.max(1, stealAfter.total - stealBefore.total)) * 100,
          driver: result.driver,
        };
        windows.push(window);
        log(
          `round ${round + 1}/${options.rounds}  ${name.padEnd(14)}  ${scenario.padEnd(6)}  ${window.cpuUs.toFixed(2)} us ` +
            `(user ${window.userUs.toFixed(2)}, sys ${window.systemUs.toFixed(2)})  busy ${(window.busy * 100).toFixed(0)} %  ` +
            `steal ${window.stealPercent.toFixed(1)} %  ${window.driver}`,
        );
      }
      const roundStealAfter = stealNow();
      const loadAfter = loadavg().map((value) => Number(value.toFixed(2)));
      const stealPercent =
        ((roundStealAfter.steal - roundSteal.steal) / Math.max(1, roundStealAfter.total - roundSteal.total)) * 100;
      rounds.push({ round, loadBefore, loadAfter, stealPercent: Number(stealPercent.toFixed(2)) });
      log(
        `round ${round + 1}/${options.rounds}  load ${loadBefore.join(' ')} -> ${loadAfter.join(' ')}  steal ${stealPercent.toFixed(1)} %`,
      );
    }
    const rows = cpuRows(windows);
    const ablation = options.ablation
      ? pairedCosts(
          windows.map(({ round, server, scenario, cpuUs }) => ({ round, server, scenario, value: cpuUs })),
          ablationPairs(names),
        )
      : undefined;
    const recorded = {
      commit: gitCommit(),
      date: new Date().toISOString().slice(0, 10),
      bun: Bun.version,
      cpus: pinning.allowed.length,
      cpuModel: cpus()[0]?.model ?? 'unknown',
      routes: options.routes,
      placement: { server: placement.server, database: placement.database, load: placement.load },
      settings: {
        rounds: options.rounds,
        seconds: options.seconds,
        warmup: options.warmup,
        connections: options.connections,
      },
    };
    if (options.json) {
      process.stdout.write(
        `${JSON.stringify({ mode: 'cpu', recorded, notes: [...warned], rounds, rows, ablation, windows })}\n`,
      );
      return;
    }
    const pct = (value: number) => `${value >= 0 ? '+' : ''}${value.toFixed(1)} %`;
    const lines = [
      'server          route   cpu us/req  q1-q3            user    sys   busy   gap to plain, median ±interval (q1..q3)',
    ];
    for (const row of rows) {
      const gap = row.gapPercent;
      lines.push(
        `${row.server.padEnd(16)}${row.scenario.padEnd(8)}${row.cpuUs.median.toFixed(2).padStart(10)}  ` +
          `${`${row.cpuUs.q1.toFixed(2)}-${row.cpuUs.q3.toFixed(2)}`.padEnd(15)}` +
          `${row.userUs.toFixed(2).padStart(6)}${row.systemUs.toFixed(2).padStart(7)}${`${(row.busy * 100).toFixed(0)} %`.padStart(7)}   ` +
          (gap
            ? `${pct(gap.median)} ±${gap.medianInterval.toFixed(1)} (${pct(gap.q1)}..${pct(gap.q3)})` +
              (row.server === AA_SERVER ? '  A/A' : '')
            : ''),
      );
    }
    for (const scenario of options.scenarios) {
      const band = aaBand(rows, scenario);
      if (band === undefined) continue;
      const read = rows
        .filter(
          (row) => row.scenario === scenario && row.server !== 'plain' && row.server !== AA_SERVER && row.gapPercent,
        )
        .map((row) => {
          const gap = row.gapPercent?.median as number;
          const read = gapRead(row.gapPercent as Spread, band);
          return `${row.server} ${pct(gap)} ${read ? 'is read' : 'cannot be told from noise'}`;
        });
      lines.push(`${scenario}: A/A band ±${band.toFixed(1)} %${read.length > 0 ? `; ${read.join('; ')}` : ''}`);
    }
    if (ablation) {
      lines.push('ablation, CPU per request: what each server costs over the other, paired round by round');
      lines.push(...ablationLines(ablation, 'us', 2));
    }
    const loads = rounds.flatMap((round) => [...round.loadBefore.slice(0, 1), ...round.loadAfter.slice(0, 1)]);
    lines.push(
      `host: ${recorded.cpus} CPUs (${recorded.cpuModel}), Bun ${recorded.bun}, commit ${recorded.commit}, ${options.routes} routes, ` +
        `load1 ${Math.min(...loads)} to ${Math.max(...loads)}, steal up to ${Math.max(...rounds.map((round) => round.stealPercent)).toFixed(1)} %, ` +
        (placement.server
          ? `server on CPU ${placement.server}, database on ${placement.database ?? 'any CPU'}, load on ${placement.load}`
          : 'not pinned'),
    );
    for (const note of warned) lines.push(`note: ${note}`);
    process.stdout.write(`${lines.join('\n')}\n`);
  } finally {
    rmSync(scratch, { recursive: true, force: true });
    if (!owned) await sql`DELETE FROM users WHERE email LIKE ${`%${BENCH_DOMAIN}`}`.catch(() => {});
    await sql.close();
    for (const { served } of servers) {
      served.server.kill();
      await served.server.exited;
    }
    owned?.stop();
  }
}

async function main() {
  const options = parseOptions(process.argv.slice(2));
  assertPinnedBun();
  if (options.cpu) {
    await runCpu(options);
    return;
  }
  const pinning = hostPinning();
  const cpuCount = pinning.allowed.length;
  const canPin = pinning.canPin;
  if (!canPin) log(`the servers run unpinned: ${pinning.why}`);
  const pin = options.pin && canPin;
  const serverCpus = pin ? pinning.serverCpu : undefined;
  const loadCpus = pin ? pinning.loadCpus : undefined;
  // The allocation pass runs pinned to one CPU whenever the host can, --no-pin
  // or not: its bytes depend on the CPUs the server sees.
  const allocMode = allocModeOf(canPin, cpuCount, options.equalCadence);
  const allocCpus = canPin ? pinning.serverCpu : undefined;
  const gated = options.maxRegressionPercent !== undefined || options.maxBytesRegressionPercent !== undefined;

  const owned = options.databaseUrl ? undefined : await startPostgres();
  const databaseUrl = options.databaseUrl ?? (owned?.url as string);
  if (options.checkBudgets || options.writeBudgets) {
    try {
      await runBudgets(options, databaseUrl, !owned, {
        stopDatabase: owned?.stop,
        allocMode,
        allocCpus,
        loadCpus,
        cpuCount,
      });
    } finally {
      owned?.stop();
    }
    return;
  }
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
      if (routesDir && servesGeneratedRoutes(options.routes, config)) {
        routes = join(routesDir, `${config}.routes.gen.ts`);
        await emitSubjectRoutes(config, databaseUrl, routes);
      }
      const cpu = await startServer(config, 'cpu', databaseUrl, serverCpus, routes);
      const alloc = await startServer(
        config,
        'alloc',
        databaseUrl,
        allocCpus,
        routes,
        true,
        options.equalCadence,
      ).catch((error) => {
        cpu.server.kill();
        throw error;
      });
      servers.push({ config, cpu, alloc });
    }
    const routesOf = routesFor(await seed((servers[0] as { cpu: Served }).cpu.url));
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
    const window = { routesOf, warmup: options.warmup, connections: options.connections, loadCpus, sql, load1 };
    const measure = (served: Served, scenario: Scenario, seconds: number) =>
      measureWindow(window, served, scenario, seconds);
    for (let round = 0; round < options.rounds; round++) {
      for (const { config, cpu, alloc } of roundOrder(servers, round)) {
        for (const scenario of roundOrder(options.scenarios, round)) {
          // CPU and collections as shipped; bytes allocated from the allocation pass.
          const shipped = await measure(cpu, scenario, options.seconds);
          const allocated = await measure(alloc, scenario, options.allocSeconds);
          const cost = {
            ...shipped,
            bytes: allocated.bytes,
            unlogged: allocated.unlogged,
            allocCollectionsPer100k: allocated.edenPer100k + allocated.fullPer100k,
          };
          samples.get(config)?.[scenario]?.push(cost);
          log(
            `round ${round + 1}/${options.rounds}  ${config.padEnd(14)}  ${scenario.padEnd(6)}  ` +
              `${cost.cpuUs.toFixed(1)} us  ${Math.round(cost.bytes)} B  ` +
              `${cost.edenPer100k.toFixed(0)} eden ${cost.fullPer100k.toFixed(1)} full /100k, ` +
              `${cost.allocCollectionsPer100k.toFixed(1)} collections /100k in the allocation pass`,
          );
        }
        const heap = await cpu.liveHeap();
        heaps.get(config)?.push(heap);
        log(
          `round ${round + 1}/${options.rounds}  ${config.padEnd(14)}  live heap ${heap.bytes} B, ${heap.objects} objects`,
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
        version: 3,
        method:
          'Per request, median of the rounds: server CPU time (user + system, /proc/<pid>/stat), eden and full collections per ' +
          '100 000 requests, and per configuration the live heap after a full collection at the end of each round, all on the ' +
          'server as shipped; bytes allocated, the sum of the bytes each collection of the window reports as allocated in its ' +
          'cycle (BUN_JSC_logGC=1), on a second server with the collection timers of Bun and JavaScriptCore off. Configuration and route order rotated ' +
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

    // An ablation reads its configurations against default, round by round, not against a baseline.
    const read = options.ablation
      ? undefined
      : readBaseline(
          existsSync(options.baseline) ? readFileSync(options.baseline, 'utf8') : undefined,
          options.configs,
        );
    const baseline = typeof read === 'string' ? undefined : read;
    const baselineError = typeof read === 'string' ? `${options.baseline}: ${read}` : undefined;
    const ablation = options.ablation ? ablationOfRounds(samples) : undefined;
    const bytesRefused = baseline ? bytesMismatch(baseline, allocMode, Bun.version) : undefined;
    const routesRefused = baseline ? routesMismatch(baseline, options.routes) : undefined;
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
          routesRefused,
          bytesRefused,
          ablation,
        })}\n`,
      );
    } else {
      const lines = [
        'config         route   cpu us/req   bytes/req  alloc gc/100k  eden/100k  full/100k   cpu delta  bytes delta',
      ];
      for (const row of rows) {
        lines.push(
          `${row.config.padEnd(15)}${row.scenario.padEnd(8)}${row.cpuUs.toFixed(1).padStart(10)}` +
            `${String(row.bytes).padStart(12)}${(row.allocCollectionsPer100k?.toFixed(1) ?? '').padStart(15)}` +
            `${row.edenPer100k.toFixed(1).padStart(11)}${row.fullPer100k.toFixed(1).padStart(11)}` +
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
        if (routesRefused) lines.push(`not compared against a limit: ${routesRefused}.`);
        if (bytesRefused) lines.push(`bytes not compared: ${bytesRefused}.`);
      } else if (baselineError) {
        lines.push(`nothing compared: ${baselineError}.`);
      }
      if (ablation) {
        lines.push(
          'ablation, bytes allocated per request: what each server costs over the other, paired round by round',
        );
        lines.push(...ablationLines(ablation.bytes, 'B', 0));
        lines.push('ablation, CPU per request (the full bench; --cpu measures it at A/B precision)');
        lines.push(...ablationLines(ablation.cpu, 'us', 1));
      }
      process.stdout.write(`${lines.join('\n')}\n`);
    }

    // A regression gate that cannot compare fails rather than pass empty.
    if (gated && baselineError) {
      log(`cannot check the regression limits: ${baselineError}`);
      process.exitCode = 2;
    } else if (gated && routesRefused) {
      // Two route paths compared against a limit would pass or fail on the path, not on the change.
      log(`cannot check the regression limits: ${routesRefused}`);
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
