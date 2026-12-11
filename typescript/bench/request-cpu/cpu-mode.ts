/**
 * The pure parts of the bench's CPU mode (`request-cpu.ts --cpu`, README.md,
 * "CPU mode"): where the server, the database and the load run, how wrk
 * drives a route and what it reports, the CPU split of `/proc` and the
 * statistics a run prints (medians, quartiles, the paired gap to plain and
 * the A/A band of two plain servers).
 */

/** Where each process of a CPU run runs, as taskset lists; undefined is unpinned. */
export interface CpuPlacement {
  server?: string;
  database?: string;
  load?: string;
  /** What the placement could not separate, each said once in the run's output. */
  notes: string[];
}

/**
 * The CPUs of the server, the database and the load: one CPU for the server,
 * one for the database when the bench owns it and the host has a third CPU,
 * the rest for the load. With two CPUs the database shares the load's; with
 * fewer, or without taskset, nothing is pinned.
 */
export function cpuPlacement(allowed: readonly number[], hasTaskset: boolean, ownsDatabase: boolean): CpuPlacement {
  if (!hasTaskset) return { notes: ['taskset is not installed: the server, the database and the load run unpinned'] };
  if (allowed.length < 2) {
    return {
      notes: [`this process may run on ${allowed.length} CPU: the server, the database and the load run unpinned`],
    };
  }
  const [server, ...rest] = allowed as [number, ...number[]];
  if (!ownsDatabase) {
    return {
      server: String(server),
      load: rest.join(','),
      notes: ["the database is not the bench's own (--database-url): it runs where its host puts it"],
    };
  }
  if (rest.length === 1) {
    return {
      server: String(server),
      database: String(rest[0]),
      load: String(rest[0]),
      notes: ["the host allows 2 CPUs: the database shares the load's CPU"],
    };
  }
  const [database, ...load] = rest as [number, ...number[]];
  return { server: String(server), database: String(database), load: load.join(','), notes: [] };
}

/** One request as the load sends it (`RouteRequest` of request-cpu.ts). */
export interface WrkRoute {
  method: string;
  path: string;
  body?: 'unique' | 'fixed';
  expectStatus: number;
}

/**
 * Why wrk cannot drive `routes` and the bench's own load process does, or
 * undefined when it can: wrk sends one request, the same each time, and tells
 * a 2xx or 3xx answer from any other, not one status from another.
 */
export function wrkRefusal(routes: readonly WrkRoute[]): string | undefined {
  if (routes.length !== 1) return 'a mix of routes';
  const route = routes[0] as WrkRoute;
  // wrk 4.1 counts no request of a HEAD, and OPTIONS answers differ by configuration.
  if (route.method !== 'GET' && route.method !== 'POST') return `the method ${route.method}`;
  if (route.body === 'unique') return 'a body made unique per request';
  if (route.expectStatus < 200 || route.expectStatus > 299) return `an expected status of ${route.expectStatus}`;
  return undefined;
}

/**
 * The scenario's driver, the same for every server: wrk when it is installed
 * and can drive the routes of every server, else the bench's own load
 * process, with the reason.
 */
export function scenarioDriver(
  routesOfServers: readonly (readonly WrkRoute[])[],
  wrkInstalled: boolean,
): { driver: 'wrk' } | { driver: 'bun'; why: string } {
  if (!wrkInstalled) return { driver: 'bun', why: 'wrk is not installed' };
  for (const routes of routesOfServers) {
    const why = wrkRefusal(routes);
    if (why) return { driver: 'bun', why };
  }
  return { driver: 'wrk' };
}

/** The wrk Lua script that sends `route`, with `body` when it has one. */
export function wrkScript(route: WrkRoute, body: string | undefined): string {
  const lines = [`wrk.method = ${JSON.stringify(route.method)}`];
  if (body !== undefined) {
    lines.push(`wrk.body = ${JSON.stringify(body)}`, 'wrk.headers["Content-Type"] = "application/json"');
  }
  return `${lines.join('\n')}\n`;
}

/** The requests wrk completed and those it counts as failed: non-2xx or 3xx answers and socket errors. */
export function parseWrk(output: string): { requests: number; errors: number } {
  const requests = output.match(/(\d+) requests in /);
  if (!requests) throw new Error(`wrk printed no request count:\n${output.slice(-2000)}`);
  const non2xx = Number(output.match(/Non-2xx or 3xx responses: (\d+)/)?.[1] ?? 0);
  const socket = output.match(/Socket errors: connect (\d+), read (\d+), write (\d+), timeout (\d+)/);
  const socketErrors = socket ? socket.slice(1).reduce((sum, value) => sum + Number(value), 0) : 0;
  return { requests: Number(requests[1]), errors: non2xx + socketErrors };
}

/** The wrk threads for the load CPUs: one per CPU, at least 1 and at most 4. */
export function wrkThreads(loadCpus: string | undefined, cpuCount: number): number {
  const count = loadCpus ? loadCpus.split(',').length : cpuCount;
  return Math.min(4, Math.max(1, count));
}

/** User and system CPU time of a process from its `/proc/<pid>/stat`, in clock ticks. */
export function processTicks(stat: string): { user: number; system: number } {
  const fields = stat.slice(stat.lastIndexOf(')') + 2).split(' ');
  return { user: Number(fields[11]), system: Number(fields[12]) };
}

/** Steal and total ticks of one CPU (`cpu3`) or of all (`cpu`) from `/proc/stat`. */
export function cpuStealTicks(procStat: string, cpu: string | undefined): { steal: number; total: number } {
  const name = cpu === undefined ? 'cpu' : `cpu${cpu}`;
  const line = procStat.split('\n').find((row) => row.startsWith(`${name} `));
  if (!line) throw new Error(`/proc/stat has no ${name} line`);
  const values = line.trim().split(/\s+/).slice(1).map(Number);
  // user nice system idle iowait irq softirq steal; guest time is counted in user already.
  const counted = values.slice(0, 8);
  return { steal: values[7] ?? 0, total: counted.reduce((sum, value) => sum + value, 0) };
}

/** The order of round `round`: the windows rotated by the round, and reversed every other round. */
export function cpuRoundOrder<T>(items: readonly T[], round: number): T[] {
  const shift = round % items.length;
  const rotated = [...items.slice(shift), ...items.slice(0, shift)];
  return round % 2 === 1 ? rotated.reverse() : rotated;
}

/** The `p` quantile of `values`, interpolated between the two nearest ranks. */
export function quantile(values: readonly number[], p: number): number {
  if (values.length === 0) return Number.NaN;
  const sorted = values.toSorted((a, b) => a - b);
  const at = (sorted.length - 1) * p;
  const low = Math.floor(at);
  const high = Math.ceil(at);
  return (sorted[low] as number) + ((sorted[high] as number) - (sorted[low] as number)) * (at - low);
}

/** The median and the quartiles of `values`, and the half-width of the median's interval. */
export interface Spread {
  median: number;
  q1: number;
  q3: number;
  min: number;
  max: number;
  /**
   * The half-width of the median's notch, 1.58 × IQR / √n: an interval of the
   * median that covered it about 80 % of the time at 9 rounds and 89 % at 36
   * in a simulation. Unlike the quartiles, it narrows as rounds are added.
   * Two notches that do not overlap differ at about 95 %.
   */
  medianInterval: number;
}

export function spread(values: readonly number[]): Spread {
  const q1 = quantile(values, 0.25);
  const q3 = quantile(values, 0.75);
  return {
    median: quantile(values, 0.5),
    q1,
    q3,
    min: Math.min(...values),
    max: Math.max(...values),
    medianInterval: (1.58 * (q3 - q1)) / Math.sqrt(values.length),
  };
}

/** One measured window of a CPU run. */
export interface CpuWindow {
  round: number;
  /** The server: a configuration, or `plain-aa`, the second plain server of the A/A pair. */
  server: string;
  scenario: string;
  requests: number;
  /** CPU time per request, user plus system, user and system alone, in microseconds. */
  cpuUs: number;
  userUs: number;
  systemUs: number;
  /** The server's CPU time over the window's wall time: under 1, the load did not keep it busy. */
  busy: number;
  /** The share of the server's CPU (or of all CPUs, unpinned) the hypervisor stole, in percent. */
  stealPercent: number;
  /** Who drove the window: wrk, or the bench's own load process. */
  driver: 'wrk' | 'bun';
}

/** The second plain server of a CPU run: plain against it is the A/A band. */
export const AA_SERVER = 'plain-aa';

/** One server's cost on one scenario over the rounds. */
export interface CpuRow {
  server: string;
  scenario: string;
  cpuUs: Spread;
  userUs: number;
  systemUs: number;
  busy: number;
  /**
   * Per round, the server's CPU over the mean of the two plain servers of the
   * same round, minus 1, in percent; for `plain-aa`, over `plain` alone: the A/A band.
   */
  gapPercent?: Spread;
}

/**
 * The rows of a CPU run: per server and scenario, the median and quartiles of
 * its CPU per request, its median user and system time, and its paired gap to
 * plain. A gap pairs the windows of one round, so a load that moves between
 * rounds moves both sides of it.
 */
export function cpuRows(windows: readonly CpuWindow[]): CpuRow[] {
  const servers = [...new Set(windows.map((window) => window.server))];
  const scenarios = [...new Set(windows.map((window) => window.scenario))];
  const at = (server: string, scenario: string) =>
    new Map(
      windows
        .filter((window) => window.server === server && window.scenario === scenario)
        .map((window) => [window.round, window]),
    );
  const rows: CpuRow[] = [];
  for (const scenario of scenarios) {
    const plain = at('plain', scenario);
    const aa = at(AA_SERVER, scenario);
    for (const server of servers) {
      const own = at(server, scenario);
      if (own.size === 0) continue;
      const values = [...own.values()];
      const gaps: number[] = [];
      // plain is the reference of every gap: it has none of its own.
      for (const [round, window] of server === 'plain' ? [] : own) {
        const a = plain.get(round);
        const b = aa.get(round);
        if (server === AA_SERVER) {
          if (a) gaps.push((window.cpuUs / a.cpuUs - 1) * 100);
        } else if (a && b) {
          gaps.push((window.cpuUs / ((a.cpuUs + b.cpuUs) / 2) - 1) * 100);
        } else if (a) {
          gaps.push((window.cpuUs / a.cpuUs - 1) * 100);
        }
      }
      rows.push({
        server,
        scenario,
        cpuUs: spread(values.map((window) => window.cpuUs)),
        userUs: quantile(
          values.map((window) => window.userUs),
          0.5,
        ),
        systemUs: quantile(
          values.map((window) => window.systemUs),
          0.5,
        ),
        busy: quantile(
          values.map((window) => window.busy),
          0.5,
        ),
        gapPercent: gaps.length > 0 ? spread(gaps) : undefined,
      });
    }
  }
  return rows;
}

/**
 * The A/A band of a scenario, in percent: the median gap of plain-aa against
 * plain, plus its interval. Two plain servers differ by nothing but noise, so
 * the run cannot tell a median gap inside it from none. It narrows as the
 * rounds grow, as 1/√n.
 */
export function aaBand(rows: readonly CpuRow[], scenario: string): number | undefined {
  const gap = rows.find((row) => row.server === AA_SERVER && row.scenario === scenario)?.gapPercent;
  return gap ? Math.abs(gap.median) + gap.medianInterval : undefined;
}

/**
 * Whether the run reads a server's gap to plain: its median lies outside the
 * A/A band, and its own interval does not contain 0.
 */
export function gapRead(gap: Spread, band: number): boolean {
  return Math.abs(gap.median) > band && Math.abs(gap.median) > gap.medianInterval;
}
