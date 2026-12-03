/**
 * The dynamic React SSR measurement the home leads with: one source for the
 * page and its tests. Every ratio, the range and the median are computed from
 * the CPU times here, so a new run changes this file and nothing else.
 */

export type BenchmarkPage = 'pageMinimal' | 'pageTable100' | 'pageTable1000' | 'pageNested' | 'pageStream';

export interface BenchmarkRow {
  page: BenchmarkPage;
  /** Server CPU time per request, in microseconds. */
  putnami: number;
  /** Server CPU time per request, in microseconds. */
  baseline: number;
}

export const SSR_BENCHMARK = {
  subject: { name: 'Putnami Web', version: 'canary 0.6', runtime: 'Bun 1.4.5' },
  baseline: { name: 'Next.js', version: '16.4.6', router: 'App Router', runtime: 'Node.js 24' },
  /** The study measured this many configurations; the home compares one pair of them. */
  configurations: 9,
  rows: [
    { page: 'pageMinimal', putnami: 223, baseline: 2636 },
    { page: 'pageTable100', putnami: 739, baseline: 6288 },
    { page: 'pageTable1000', putnami: 3197, baseline: 36_183 },
    { page: 'pageNested', putnami: 321, baseline: 3231 },
    { page: 'pageStream', putnami: 477, baseline: 3182 },
  ] satisfies BenchmarkRow[],
} as const;

/**
 * The indicative API comparison the home quotes: CPU time per request of a
 * tasks API against Elysia's default setup, on one laptop. Both sides ran with
 * no correlation ID, telemetry or request log. Of the run's routes, the home
 * quotes those where both sides did the same work.
 */
export const API_COMPARISON = {
  baseline: 'Elysia',
  routes: 4,
  totalRoutes: 5,
  minRatio: 0.97,
  maxRatio: 1.23,
} as const;

/** How many times the CPU of Putnami the baseline used on a page. */
export function ratioOf(row: BenchmarkRow): number {
  return row.baseline / row.putnami;
}

export interface BenchmarkSummary {
  min: number;
  max: number;
  median: number;
}

export function summarize(rows: readonly BenchmarkRow[]): BenchmarkSummary {
  const ratios = rows.map(ratioOf).sort((a, b) => a - b);
  const middle = Math.floor(ratios.length / 2);
  const median = ratios.length % 2 === 1 ? ratios[middle] : (ratios[middle - 1] + ratios[middle]) / 2;
  return { min: ratios[0], max: ratios[ratios.length - 1], median };
}
