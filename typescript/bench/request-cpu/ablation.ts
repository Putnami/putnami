/**
 * The ablation of the defaults (`request-cpu.ts --ablation`, README.md,
 * "Ablation of the defaults"): `default` beside `default` with one option of
 * `http()` or `logger()` switched off at a time, and the paired cost of each
 * option, round by round.
 */

import type { ServerOptions } from '@putnami/application';
import { type Spread, spread } from './cpu-mode';

/** The configuration every ablation is measured against: `http()` and `logger()` as shipped. */
export const ABLATION_REFERENCE = 'default';
/** A second `default` server: `default` against it is the ablation's A/A band. */
export const ABLATION_AA = 'default-aa';

/**
 * Each ablated configuration: `default` with one option switched off, through
 * the option's documented value, and `no-op`, which switches nothing off.
 */
export const ABLATIONS = {
  'no-headers': {
    http: { securityHeaders: false },
    logger: true,
  },
  'no-hsts': {
    http: { securityHeaders: { strictTransportSecurity: false } },
    logger: true,
  },
  'no-origin': {
    http: { originGuard: false },
    logger: true,
  },
  'no-methods': {
    http: { httpMethods: false },
    logger: true,
  },
  'no-deadline': {
    http: { requestTimeoutMs: 0 },
    logger: true,
  },
  'no-bound': {
    http: { maxBodySizeBytes: 0 },
    logger: true,
  },
  'no-negotiation': {
    http: { contentNegotiation: false },
    logger: true,
  },
  'no-async': {
    http: { asyncContext: false },
    logger: true,
  },
  'no-http2': {
    http: { http2: false },
    logger: true,
  },
  nolog: {
    http: {},
    logger: false,
  },
  // The negative control: `default` under another name, switching nothing off. It reads like an ablation, so
  // a run whose no-op reads a cost cannot be trusted on that scenario.
  'no-op': {
    http: {},
    logger: true,
  },
} as const satisfies Record<string, { http: ServerOptions; logger: boolean }>;

export type AblationConfig = keyof typeof ABLATIONS;
export const ABLATION_CONFIGS = Object.keys(ABLATIONS) as AblationConfig[];

/** The scenarios an ablation run measures by default: the routes of the request shapes the table gives. */
export const ABLATION_SCENARIOS = ['health', 'get', 'list', 'insert'] as const;

/** One measured value of a round: a window's CPU per request, or its bytes. */
export interface RoundValue {
  round: number;
  server: string;
  scenario: string;
  value: number;
}

/** What `of` costs over `over` on one scenario, paired round by round. */
export interface PairedCost {
  scenario: string;
  of: string;
  over: string;
  /** Per round, `of` minus `over`, in the unit of the values. */
  difference: Spread;
  /** Per round, `of` over `over`, minus 1, in percent. */
  percent: Spread;
}

/**
 * The pairs an ablation reads, among the servers measured: each ablated
 * configuration under `default` (the cost of the option it switches off, or nothing for `no-op`),
 * `default` over `default-aa` (the A/A band), `default` over `bare` (what the
 * defaults cost together, but `asyncContext` and `http2`, which `bare`
 * keeps) and `bare` over `plain` (the framework without its protections over
 * plain Bun).
 */
export function ablationPairs(servers: readonly string[]): [string, string][] {
  const has = (server: string) => servers.includes(server);
  if (!has(ABLATION_REFERENCE)) return [];
  const pairs: [string, string][] = [];
  if (has(ABLATION_AA)) pairs.push([ABLATION_REFERENCE, ABLATION_AA]);
  for (const config of ABLATION_CONFIGS) if (has(config)) pairs.push([ABLATION_REFERENCE, config]);
  if (has('bare')) pairs.push([ABLATION_REFERENCE, 'bare']);
  if (has('bare') && has('plain')) pairs.push(['bare', 'plain']);
  return pairs;
}

/**
 * The paired cost of each pair on each scenario: only the rounds that
 * measured both sides count, so a load that moves between rounds moves both.
 */
export function pairedCosts(values: readonly RoundValue[], pairs: readonly [string, string][]): PairedCost[] {
  const at = (server: string, scenario: string) =>
    new Map(
      values
        .filter((value) => value.server === server && value.scenario === scenario)
        .map((value) => [value.round, value.value]),
    );
  const scenarios = [...new Set(values.map((value) => value.scenario))];
  const costs: PairedCost[] = [];
  for (const scenario of scenarios) {
    for (const [of, over] of pairs) {
      const a = at(of, scenario);
      const b = at(over, scenario);
      const differences: number[] = [];
      const percents: number[] = [];
      for (const [round, value] of a) {
        const other = b.get(round);
        if (other === undefined) continue;
        differences.push(value - other);
        percents.push((value / other - 1) * 100);
      }
      if (differences.length === 0) continue;
      costs.push({ scenario, of, over, difference: spread(differences), percent: spread(percents) });
    }
  }
  return costs;
}

/**
 * The ablation's A/A band on a scenario, in the unit of the values: the
 * median difference of `default` over `default-aa` plus its interval.
 */
export function ablationBand(costs: readonly PairedCost[], scenario: string): number | undefined {
  const aa = costs.find(
    (cost) => cost.scenario === scenario && cost.of === ABLATION_REFERENCE && cost.over === ABLATION_AA,
  );
  return aa ? Math.abs(aa.difference.median) + aa.difference.medianInterval : undefined;
}

/** Whether a cost is read: its median lies outside the A/A band, and its interval does not contain 0. */
export function costRead(cost: Spread, band: number): boolean {
  return Math.abs(cost.median) > band && Math.abs(cost.median) > cost.medianInterval;
}

/**
 * The lines an ablation prints for one measure (CPU in µs, or bytes): per
 * scenario, each pair's median difference, its interval and quartiles, its
 * share of the server it is measured under, and whether it is read.
 */
export function ablationLines(costs: readonly PairedCost[], unit: string, digits: number): string[] {
  const fixed = (value: number) => `${value >= 0 ? '+' : ''}${value.toFixed(digits)}`;
  const lines: string[] = [];
  for (const scenario of [...new Set(costs.map((cost) => cost.scenario))]) {
    const band = ablationBand(costs, scenario);
    lines.push(
      `${scenario}: A/A band ±${band === undefined ? '?' : band.toFixed(digits)} ${unit} (${ABLATION_REFERENCE} over ${ABLATION_AA})`,
    );
    for (const cost of costs.filter((each) => each.scenario === scenario)) {
      const aa = cost.of === ABLATION_REFERENCE && cost.over === ABLATION_AA;
      // An option's cost is read against the ablation's band; the totals are read against their own interval.
      const ablated = cost.of === ABLATION_REFERENCE && cost.over in ABLATIONS;
      const verdict = aa
        ? 'A/A'
        : ablated && band !== undefined
          ? costRead(cost.difference, band)
            ? 'read'
            : 'within noise'
          : Math.abs(cost.difference.median) > cost.difference.medianInterval
            ? 'read'
            : 'within noise';
      lines.push(
        `  ${`${cost.of} over ${cost.over}`.padEnd(28)}${fixed(cost.difference.median).padStart(10)} ${unit} ` +
          `±${cost.difference.medianInterval.toFixed(digits)} (${fixed(cost.difference.q1)}..${fixed(cost.difference.q3)})  ` +
          `${cost.percent.median >= 0 ? '+' : ''}${cost.percent.median.toFixed(1)} %  ${verdict}`,
      );
    }
  }
  return lines;
}
