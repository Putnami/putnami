/**
 * The record of the fixed-rate tail of a page: putnami-web against React
 * alone, from alternated rounds of load.ts.
 *
 * Run:  bun bench/fixed-rate/tail.ts <rounds.jsonl> <gc-rounds.jsonl> <record.baseline.json>
 *
 * Each line of a JSONL file is one round: a load.ts line plus `pair` (its pair
 * index) and `subject` (`main` or `floor`). The rounds of `<rounds.jsonl>` run
 * the servers as they ship and decide the budget. The rounds of
 * `<gc-rounds.jsonl>` run them with `BUN_JSC_logGC=1` and the `request-marks.ts`
 * preload and add `gc`, the `gc-overlap.ts --json` object of their window: they
 * tell what the slowest requests met. The command puts both sets into the
 * record and computes the rest of it; the context the record already holds
 * (page, host, Bun, commit, budget, reference, cuts) stays as it is. Without
 * JSONL files it recomputes the record from the rounds it holds:
 * `tail.ts <record.baseline.json>`.
 *
 * From the rounds, the record pools each subject's latencies (p50, p98, p99,
 * p99.9), takes the median CPU per request, and pairs the rounds. Each pair's
 * ratio is its p99 gap over its React alone p99; their median, `p99GapRatio`,
 * is the one ratio the record holds to its levels: `budgetRatio`, the level the
 * gap is aimed at, and `keptRatio`, the level a decision keeps. The reference
 * machine's ratio, `reference.mainP99GapRatio`, is null until a campaign
 * measures it, and then held to the same levels: `withinBudget` and
 * `withinKept` each need both. The record also holds other passes of the same
 * subjects (`passes`, their rounds without histograms): every pass's pairs
 * together give `allPassesRatio` and its bootstrap 95 % interval, and
 * `predictiveBound`: the 95th percentile of the median ratio of one new pass of
 * the record's size, drawn from those pairs, rounded up to 5 %. A decision's
 * `keptRatio` is a level set once and frozen, at or above that bound. The sign-flip p is exact up to 20 pairs
 * and drawn from 100,000 seeded assignments above. From the instrumented
 * rounds, `cause` gives, per subject, what the requests above the pooled p98
 * met, the p99 of those that met no collection, and the collections: count,
 * mean cycle, requests per full collection, eden collections that started
 * during a request, and what eden collections promoted per request. With
 * `boundVariant.rounds`, rounds of a variant of main with the parts a decision keeps
 * stubbed out, run in the record's triplets, `bound` gives what the variant
 * gains over main per pair, in p99 and in CPU per request, and whether either
 * gain's interval is above zero. `instrumentation` splits the instrumented
 * p99 gap: the part between the requests that met no collection, and what the
 * instrumentation adds to each subject's p99. `clients` names the load.ts of
 * the record and of each pass. With `previousRelease.rounds`, rounds of the
 * previous release run in one pass's triplets, `previousReleaseGap` pools
 * them and pairs main's rounds of that pass against them. No test,
 * build or CI run executes the command (see README.md); the record's test calls
 * `tail`.
 */

import { readFileSync, writeFileSync } from 'node:fs';
import type { Kind, Overlap } from './gc-overlap';

/** One round: a load.ts line, its pair, its subject and, when instrumented, its gc-overlap.ts object. */
export interface Round {
  pair: number;
  subject: 'main' | 'floor' | 'bound' | 'previous';
  url: string;
  rate: number;
  seconds: number;
  requests: number;
  reconnections: number;
  p50: number;
  p99: number;
  cpuPerRequestUs: number;
  p90?: number;
  p98?: number;
  p999?: number;
  max?: number;
  histogramStepMs?: number;
  histogram?: [number, number][];
  /** The gc-overlap.ts object of the window, in the rounds run with `BUN_JSC_logGC` and the preload. */
  gc?: Overlap;
}

/** Another pass of the same subjects: its rounds as shipped, each a load.ts line without its histogram. */
export interface Pass {
  name: string;
  /** The commit of main the pass measured. */
  commit?: string;
  /** The load.ts that ran the pass: latencies from two clients differ by how late their timers fire. */
  client?: string;
  rounds: Round[];
}

export interface Pooled {
  rounds: number;
  requests: number;
  p50Ms: number;
  p98Ms: number;
  p99Ms: number;
  p999Ms: number;
  cpuPerRequestUs: number;
}

/** What the instrumented rounds of one subject tell about its collections. */
export interface Collected extends Pooled {
  /** Of the requests above the pooled p98, how many met each kind of collection. */
  aboveP98: Record<Kind, number>;
  /** The p99 of the requests that met no collection. */
  noneP99Ms: number;
  fullCollections: number;
  fullCycleMeanMs: number;
  requestsPerFullCollection: number;
  edenCollections: number;
  /** Eden collections that started while a request was in flight, before its response was ready. */
  edenDuringRequests: number;
  edenCycleMeanMs: number;
  promotedKbPerRequest: number;
  /** Rounds whose window started during a collection. */
  runningAtMark: number;
}

export interface Tail {
  putnami: Pooled;
  reactFloor: Pooled;
  /** The instrumented rounds: what the slowest requests met, and the collections behind it. */
  cause: { putnami: Collected; reactFloor: Collected };
  pairs: number;
  pairsPutnamiP99Above: number;
  pairedP99GapsMs: number[];
  p99GapMs: number;
  p99GapInterval95Ms: [number, number];
  p99GapPermutationP: number;
  /** Each pair's p99 gap over its React alone p99. */
  pairedP99GapRatios: number[];
  /** The median of the pairs' ratios: the ratio the budget, the kept level and the reference slot hold. */
  p99GapRatio: number;
  p99GapRatioInterval95: [number, number];
  pairedCpuGapUs: number;
  cpuRangeUs: number;
  /** The median ratio of each pass, the record's last. */
  passRatios: { name: string; pairs: number; p99GapRatio: number }[];
  /** Every pass's pairs together: their median ratio and its bootstrap 95 % interval. */
  allPassesRatio: number;
  allPassesRatioInterval95: [number, number];
  /** The upper end of that interval, rounded up to 5 %: the level a decision may keep. */
  /**
   * The 95 % upper bound of the median ratio of one new pass of the record's
   * size, drawn from every pass's pairs, rounded up to 5 %: a decision's
   * `keptRatio` must be at or above it.
   */
  predictiveBound: number;
  hostWithinBudget: boolean;
  referenceWithinBudget: boolean | null;
  withinBudget: boolean;
  hostWithinKept: boolean;
  referenceWithinKept: boolean | null;
  withinKept: boolean;
  /** What the variant with the kept parts stubbed out gains over main, when the record holds its rounds. */
  bound: Bound | null;
  /** How the instrumented p99 gap splits, and what the instrumentation costs each subject's p99. */
  instrumentation: Instrumentation;
  /** The clients that ran the record and its passes, and whether there are more than one. */
  clients: string[];
  clientsMixed: boolean;
  /** The previous release against main, from its stored rounds, when the record holds them. */
  previousReleaseGap: ReleaseGap | null;
}

export interface Instrumentation {
  /** main's pooled p99 less React alone's, in the instrumented rounds. */
  p99GapMs: number;
  /** The same gap between the requests that met no collection. */
  noneP99GapMs: number;
  /** Its share of the instrumented gap. */
  noneShare: number;
  /** The instrumented pooled p99 less the pooled p99 as shipped, per subject. */
  putnamiCostMs: number;
  reactFloorCostMs: number;
}

/** The previous release, run in the triplets of a pass: its pooled latencies, and main's paired gaps to it. */
export interface ReleaseGap extends Pooled {
  pass: string;
  pairs: number;
  /** Per pair, main's p99 less the previous release's. */
  pairedP99GapsMs: number[];
  p99GapMs: number;
  p99GapInterval95Ms: [number, number];
  /** Two-sided: the larger of the two one-sided sign-flip p, doubled, at most 1. */
  p99GapPermutationP: number;
  /** Per pair, main's CPU per request less the previous release's, median. */
  cpuGapUs: number;
  cpuGapInterval95Us: [number, number];
}

/**
 * What a variant of main gains over main, from its rounds run in the same
 * triplets as the record's: per pair, main's p99 less the variant's, and
 * main's CPU per request less the variant's. A gain moves when the lower end
 * of its bootstrap 95 % interval is above zero.
 */
export interface Bound {
  pairs: number;
  pairedP99GainsMs: number[];
  p99GainMs: number;
  p99GainInterval95Ms: [number, number];
  p99GainPermutationP: number;
  pairedCpuGainsUs: number[];
  cpuGainUs: number;
  cpuGainInterval95Us: [number, number];
  cpuGainPermutationP: number;
  /** The variant's median p99 gap ratio to React alone, as `p99GapRatio` is main's. */
  p99GapRatio: number;
  movesP99: boolean;
  movesCpu: boolean;
}

/** The context `tail` reads from the record besides the rounds. */
export interface TailContext {
  budgetRatio: number;
  keptRatio: number;
  /**
   * The reference machine's ratio, null until a campaign measures it: its
   * published main p99 less its React alone p99, over its React alone p99.
   */
  reference: { mainP99GapRatio: number | null };
  passes?: Pass[];
  /** The rounds of a variant of main, subject `bound`, run in the triplets of the record's rounds. */
  boundVariant?: { description?: string; rounds: Round[] };
  /** The load.ts that ran the record's rounds. */
  client?: string;
  /** The previous release's rounds, subject `previous`, run in the triplets of the pass named `pass`. */
  previousRelease?: { pass: string; rounds: Round[] };
}

const round2 = (value: number) => Math.round(value * 100) / 100;
const round3 = (value: number) => Math.round(value * 1000) / 1000;
const median = (values: number[]) => {
  const sorted = [...values].sort((a, b) => a - b);
  const middle = Math.floor(sorted.length / 2);
  return sorted.length % 2
    ? (sorted[middle] as number)
    : ((sorted[middle - 1] as number) + (sorted[middle] as number)) / 2;
};

/** The quantile q of a pooled histogram: the upper edge of the bucket that holds it. */
function quantile(histogram: Map<number, number>, total: number, q: number): number {
  const rank = Math.ceil(q * total);
  let seen = 0;
  for (const edge of [...histogram.keys()].sort((a, b) => a - b)) {
    seen += histogram.get(edge) as number;
    if (seen >= rank) return edge;
  }
  throw new Error('empty histogram');
}

/** Deterministic pseudo-random numbers, so the record's intervals are recomputed exactly. */
function mulberry32(seed: number): () => number {
  let state = seed >>> 0;
  return () => {
    state = (state + 0x6d_2b_79_f5) >>> 0;
    let t = state;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4_294_967_296;
  };
}

/** Pairs enumerated exactly by the sign-flip test; above, 100,000 seeded random assignments. */
const EXACT_PAIRS = 20;

/** One-sided p of a mean difference above zero, over the sign assignments of the pairs. */
function signFlipP(differences: number[]): number {
  const observed = differences.reduce((a, b) => a + b, 0);
  const n = differences.length;
  const atLeastObserved = (flip: (i: number) => boolean) => {
    let sum = 0;
    for (let i = 0; i < n; i++) sum += flip(i) ? -(differences[i] as number) : (differences[i] as number);
    return sum >= observed - 1e-9;
  };
  if (n <= EXACT_PAIRS) {
    let atLeast = 0;
    for (let mask = 0; mask < 2 ** n; mask++)
      if (atLeastObserved((i) => Math.floor(mask / 2 ** i) % 2 === 1)) atLeast++;
    return atLeast / 2 ** n;
  }
  const random = mulberry32(2);
  const draws = 100_000;
  let atLeast = 0;
  for (let d = 0; d < draws; d++) if (atLeastObserved(() => random() < 0.5)) atLeast++;
  return (atLeast + 1) / (draws + 1);
}

/** The 95th percentile of the median of `size` values drawn from `values`, 10,000 seeded draws. */
function passMedianUpper95(values: number[], size: number): number {
  const random = mulberry32(3);
  const medians: number[] = [];
  for (let b = 0; b < 10_000; b++) {
    medians.push(median(Array.from({ length: size }, () => values[Math.floor(random() * values.length)] as number)));
  }
  medians.sort((a, b) => a - b);
  return round3(medians[9499] as number);
}

/** The 95 % bootstrap interval of the median of the values, 10,000 seeded resamples. */
function bootstrapMedian(values: number[], digits: (value: number) => number): [number, number] {
  const random = mulberry32(1);
  const medians: number[] = [];
  for (let b = 0; b < 10_000; b++) {
    const sample = values.map(() => values[Math.floor(random() * values.length)] as number);
    medians.push(median(sample));
  }
  medians.sort((a, b) => a - b);
  return [digits(medians[249] as number), digits(medians[9749] as number)];
}

const pathOf = (url: string) => new URL(url).pathname;

/** Refuses a round that missed requests, reopened a connection, or differs from the others in rate, seconds or path. */
function check(rounds: Round[], what: string, instrumented: boolean): void {
  const first = rounds[0];
  if (!first) throw new Error(`no round in ${what}`);
  for (const round of rounds) {
    if (round.requests !== Math.round(round.rate * round.seconds)) {
      throw new Error(`a round of ${what} has ${round.requests} requests for ${round.rate}/s over ${round.seconds} s`);
    }
    if (round.reconnections !== 0) throw new Error(`a round of ${what} reopened ${round.reconnections} connections`);
    if (round.rate !== first.rate || round.seconds !== first.seconds || pathOf(round.url) !== pathOf(first.url)) {
      throw new Error(`the rounds of ${what} differ in rate, seconds or path`);
    }
    const sameSubject = rounds.filter((other) => other.subject === round.subject);
    if (sameSubject.some((other) => other.url !== round.url))
      throw new Error(`the ${round.subject} rounds of ${what} differ in url`);
    if (instrumented && !round.gc?.marksMatch) {
      throw new Error(`an instrumented round of ${what} has no gc-overlap object, or its marks do not match`);
    }
    if (!instrumented && round.gc) throw new Error(`a round of ${what} is instrumented`);
  }
}

function pool(rounds: Round[]): Pooled & { histogram: Map<number, number> } {
  const histogram = new Map<number, number>();
  for (const round of rounds) {
    if (!round.histogram) throw new Error('a pooled round has no histogram');
    for (const [edge, count] of round.histogram) histogram.set(edge, (histogram.get(edge) ?? 0) + count);
  }
  const requests = rounds.reduce((sum, round) => sum + round.requests, 0);
  return {
    histogram,
    rounds: rounds.length,
    requests,
    p50Ms: quantile(histogram, requests, 0.5),
    p98Ms: quantile(histogram, requests, 0.98),
    p99Ms: quantile(histogram, requests, 0.99),
    p999Ms: quantile(histogram, requests, 0.999),
    cpuPerRequestUs: Math.round(median(rounds.map((round) => round.cpuPerRequestUs))),
  };
}

function pooled(rounds: Round[]): Pooled {
  const { histogram: _histogram, ...summary } = pool(rounds);
  return summary;
}

function collected(rounds: Round[]): Collected {
  const { histogram: _histogram, ...summary } = pool(rounds);
  const aboveP98 = { Full: 0, Eden: 0, FullAfter: 0, EdenAfter: 0, none: 0 } as Record<Kind, number>;
  let fullCollections = 0;
  let fullCycleMs = 0;
  let edenCollections = 0;
  let edenCycleMs = 0;
  let edenAfter = 0;
  let promotedKb = 0;
  let runningAtMark = 0;
  let noneRequests = 0;
  const noneSlow: number[] = [];
  for (const round of rounds) {
    const gc = round.gc as Overlap;
    if (gc.slowFromMs > summary.p98Ms) throw new Error('a round lists its slow requests from above the pooled p98');
    for (const [latency, kind] of gc.slow) {
      if (latency > summary.p98Ms) aboveP98[kind]++;
      if (kind === 'none') noneSlow.push(latency);
    }
    noneRequests += gc.byKind.none?.requests ?? 0;
    fullCollections += gc.collections.Full?.count ?? 0;
    fullCycleMs += gc.collections.Full?.cycleMs ?? 0;
    edenCollections += gc.collections.Eden?.count ?? 0;
    edenCycleMs += gc.collections.Eden?.cycleMs ?? 0;
    edenAfter += gc.afterResponse.Eden ?? 0;
    promotedKb += gc.promotedKb;
    if (gc.runningAtMark) runningAtMark++;
  }
  // The slow lists hold every request at or above its round's p90: the top 1 % of those that met none is among them.
  const rank = Math.ceil(0.01 * noneRequests);
  noneSlow.sort((a, b) => b - a);
  if (rank > noneSlow.length) throw new Error('the slow lists do not reach the p99 of the requests that met none');
  return {
    ...summary,
    aboveP98,
    noneP99Ms: round2(noneSlow[rank - 1] ?? 0),
    fullCollections,
    fullCycleMeanMs: fullCollections ? round2(fullCycleMs / fullCollections) : 0,
    requestsPerFullCollection: fullCollections ? Math.round(summary.requests / fullCollections) : 0,
    edenCollections,
    edenDuringRequests: edenCollections - edenAfter,
    edenCycleMeanMs: edenCollections ? round2(edenCycleMs / edenCollections) : 0,
    promotedKbPerRequest: round2(promotedKb / summary.requests),
    runningAtMark,
  };
}

/** Pairs the rounds of two subjects, by pair index. */
function pairUp(rounds: Round[], a: Round['subject'] = 'main', b: Round['subject'] = 'floor'): [Round, Round][] {
  const pairs = [
    ...new Set(rounds.filter((round) => round.subject === a || round.subject === b).map((round) => round.pair)),
  ].sort((x, y) => x - y);
  return pairs.map((pair) => {
    const m = rounds.filter((round) => round.pair === pair && round.subject === a);
    const f = rounds.filter((round) => round.pair === pair && round.subject === b);
    if (m.length !== 1 || f.length !== 1) throw new Error(`pair ${pair} needs one round of ${a} and one of ${b}`);
    return [m[0] as Round, f[0] as Round];
  });
}

const ratioOf = ([m, f]: [Round, Round]) => (m.p99 - f.p99) / f.p99;

function releaseGap(previous: { pass: string; rounds: Round[] }, passes: Pass[]): ReleaseGap {
  const pass = passes.find((candidate) => candidate.name === previous.pass);
  if (!pass) throw new Error(`no pass named ${previous.pass} for the previous release`);
  if (previous.rounds.some((round) => round.subject !== 'previous')) {
    throw new Error('a round of the previous release is not of subject previous');
  }
  const all = [...pass.rounds, ...previous.rounds];
  check(all, 'the previous release', false);
  const pairs = pairUp(all, 'main', 'previous');
  if (pairs.length !== pairUp(pass.rounds).length)
    throw new Error('the previous release needs one round in each pair of its pass');
  const gaps = pairs.map(([m, p]) => round2(m.p99 - p.p99));
  const cpu = pairs.map(([m, p]) => m.cpuPerRequestUs - p.cpuPerRequestUs);
  const negated = gaps.map((gap) => -gap);
  return {
    pass: previous.pass,
    ...pooled(previous.rounds),
    pairs: pairs.length,
    pairedP99GapsMs: gaps,
    p99GapMs: round2(median(gaps)),
    p99GapInterval95Ms: bootstrapMedian(gaps, round2),
    p99GapPermutationP: Number(Math.min(1, 2 * Math.min(signFlipP(gaps), signFlipP(negated))).toPrecision(2)),
    cpuGapUs: Math.round(median(cpu)),
    cpuGapInterval95Us: bootstrapMedian(cpu, Math.round),
  };
}

function bounded(rounds: Round[], boundRounds: Round[]): Bound {
  if (boundRounds.some((round) => round.subject !== 'bound'))
    throw new Error('a round of the bound is not of subject bound');
  check([...rounds, ...boundRounds], 'the bound', false);
  const all = [...rounds, ...boundRounds];
  const gains = pairUp(all, 'main', 'bound');
  if (gains.length !== pairUp(rounds).length) throw new Error('the bound needs one round in each pair of the record');
  const p99 = gains.map(([m, b]) => round2(m.p99 - b.p99));
  const cpu = gains.map(([m, b]) => m.cpuPerRequestUs - b.cpuPerRequestUs);
  const p99GainInterval95Ms = bootstrapMedian(p99, round2);
  const cpuGainInterval95Us = bootstrapMedian(cpu, Math.round);
  return {
    pairs: gains.length,
    pairedP99GainsMs: p99,
    p99GainMs: round2(median(p99)),
    p99GainInterval95Ms,
    p99GainPermutationP: Number(signFlipP(p99).toPrecision(2)),
    pairedCpuGainsUs: cpu,
    cpuGainUs: Math.round(median(cpu)),
    cpuGainInterval95Us,
    cpuGainPermutationP: Number(signFlipP(cpu).toPrecision(2)),
    p99GapRatio: round3(median(pairUp(all, 'bound', 'floor').map(ratioOf))),
    movesP99: p99GainInterval95Ms[0] > 0,
    movesCpu: cpuGainInterval95Us[0] > 0,
  };
}

/** The record's computed part, from its rounds and the context it holds. */
export function tail(rounds: Round[], gcRounds: Round[], context: TailContext): Tail {
  if ([...rounds, ...gcRounds].some((round) => round.subject === 'bound' || round.subject === 'previous')) {
    throw new Error(
      'the record and its instrumented rounds hold main and React alone; a bound goes in `boundVariant`, the previous release in `previousRelease`',
    );
  }
  check(rounds, 'the record', false);
  check(gcRounds, 'the instrumented rounds', true);
  const passes = context.passes ?? [];
  for (const pass of passes) check(pass.rounds, `pass ${pass.name}`, false);
  const pairs = pairUp(rounds);
  pairUp(gcRounds);
  const main = rounds.filter((round) => round.subject === 'main');
  const floor = rounds.filter((round) => round.subject === 'floor');
  const putnami = pooled(main);
  const reactFloor = pooled(floor);
  const gaps = pairs.map(([m, f]) => round2(m.p99 - f.p99));
  const ratios = pairs.map(ratioOf);
  const p99GapRatio = round3(median(ratios));
  const allRatios = [...passes.flatMap((pass) => pairUp(pass.rounds).map(ratioOf)), ...ratios];
  const allPassesRatioInterval95 = bootstrapMedian(allRatios, round3);
  const predictiveBound = Math.ceil(passMedianUpper95(allRatios, pairs.length) * 20 - 1e-9) / 20;
  const referenceRatio = context.reference.mainP99GapRatio;
  const hostWithinBudget = p99GapRatio <= context.budgetRatio;
  const referenceWithinBudget = referenceRatio === null ? null : referenceRatio <= context.budgetRatio;
  const hostWithinKept = p99GapRatio <= context.keptRatio;
  const referenceWithinKept = referenceRatio === null ? null : referenceRatio <= context.keptRatio;
  const cpus = main.map((round) => round.cpuPerRequestUs);
  const cause = {
    putnami: collected(gcRounds.filter((round) => round.subject === 'main')),
    reactFloor: collected(gcRounds.filter((round) => round.subject === 'floor')),
  };
  const clients = [...new Set([...passes.map((pass) => pass.client ?? 'unnamed'), context.client ?? 'unnamed'])];
  return {
    putnami,
    reactFloor,
    cause,
    pairs: pairs.length,
    pairsPutnamiP99Above: gaps.filter((gap) => gap > 0).length,
    pairedP99GapsMs: gaps,
    p99GapMs: round2(median(gaps)),
    p99GapInterval95Ms: bootstrapMedian(gaps, round2),
    p99GapPermutationP: Number(signFlipP(gaps).toPrecision(2)),
    pairedP99GapRatios: ratios.map(round3),
    p99GapRatio,
    p99GapRatioInterval95: bootstrapMedian(ratios, round3),
    pairedCpuGapUs: Math.round(median(pairs.map(([m, f]) => m.cpuPerRequestUs - f.cpuPerRequestUs))),
    cpuRangeUs: Math.max(...cpus) - Math.min(...cpus),
    passRatios: [...passes.map((pass) => ({ name: pass.name, rounds: pass.rounds })), { name: 'record', rounds }].map(
      (pass) => {
        const passPairs = pairUp(pass.rounds);
        return { name: pass.name, pairs: passPairs.length, p99GapRatio: round3(median(passPairs.map(ratioOf))) };
      },
    ),
    allPassesRatio: round3(median(allRatios)),
    allPassesRatioInterval95,
    predictiveBound,
    hostWithinBudget,
    referenceWithinBudget,
    withinBudget: hostWithinBudget && referenceWithinBudget !== false,
    hostWithinKept,
    referenceWithinKept,
    withinKept: hostWithinKept && referenceWithinKept !== false,
    bound: context.boundVariant ? bounded(rounds, context.boundVariant.rounds) : null,
    instrumentation: {
      p99GapMs: round2(cause.putnami.p99Ms - cause.reactFloor.p99Ms),
      noneP99GapMs: round2(cause.putnami.noneP99Ms - cause.reactFloor.noneP99Ms),
      noneShare: round2(
        (cause.putnami.noneP99Ms - cause.reactFloor.noneP99Ms) / (cause.putnami.p99Ms - cause.reactFloor.p99Ms),
      ),
      putnamiCostMs: round2(cause.putnami.p99Ms - putnami.p99Ms),
      reactFloorCostMs: round2(cause.reactFloor.p99Ms - reactFloor.p99Ms),
    },
    clients,
    clientsMixed: clients.length > 1,
    previousReleaseGap: context.previousRelease ? releaseGap(context.previousRelease, passes) : null,
  };
}

/** The formatter's line width (biome.json). */
const LINE_WIDTH = 120;

/**
 * JSON in the shape the workspace's formatter gives it, so that writing a
 * record changes only the lines whose values change: an object one key per
 * line, an array of plain values on one line when it fits in the line width,
 * one element per line otherwise.
 */
export function formatJson(value: unknown, indent = '', prefix = ''): string {
  if (Array.isArray(value)) {
    if (value.length === 0) return '[]';
    const inline = flat(value);
    if (inline !== undefined && indent.length + prefix.length + inline.length + 1 <= LINE_WIDTH) return inline;
    const inner = `${indent}  `;
    return `[\n${value.map((item) => `${inner}${formatJson(item, inner)}`).join(',\n')}\n${indent}]`;
  }
  if (value !== null && typeof value === 'object') {
    const entries = Object.entries(value).filter(([, item]) => item !== undefined);
    if (entries.length === 0) return '{}';
    const inner = `${indent}  `;
    const lines = entries.map(([key, item]) => {
      const head = `${JSON.stringify(key)}: `;
      return `${inner}${head}${formatJson(item, inner, head)}`;
    });
    return `{\n${lines.join(',\n')}\n${indent}}`;
  }
  return JSON.stringify(value);
}

/** An array of plain values, or of such arrays, on one line; undefined when it holds an object. */
function flat(value: unknown[]): string | undefined {
  const items: string[] = [];
  for (const item of value) {
    if (Array.isArray(item)) {
      const inner = flat(item);
      if (inner === undefined) return undefined;
      items.push(inner);
    } else if (item !== null && typeof item === 'object') {
      return undefined;
    } else {
      items.push(JSON.stringify(item));
    }
  }
  return `[${items.join(', ')}]`;
}

if (import.meta.main) {
  const args = process.argv.slice(2);
  const recordPath = args.at(-1);
  if (!recordPath || (args.length !== 1 && args.length !== 3)) {
    process.stderr.write(
      'usage: bun bench/fixed-rate/tail.ts [<rounds.jsonl> <gc-rounds.jsonl>] <record.baseline.json>\n',
    );
    process.exit(2);
  }
  const record = JSON.parse(readFileSync(recordPath, 'utf8')) as Record<string, unknown> &
    TailContext & { rounds?: Round[]; gcRounds?: Round[] };
  const readRounds = (path: string) =>
    readFileSync(path, 'utf8')
      .split('\n')
      .filter((line) => line.trim().startsWith('{'))
      .map((line) => JSON.parse(line) as Round);
  const rounds = args.length === 3 ? readRounds(args[0] as string) : (record.rounds ?? []);
  const gcRounds = args.length === 3 ? readRounds(args[1] as string) : (record.gcRounds ?? []);
  const computed = tail(rounds, gcRounds, record);
  const { rounds: _rounds, gcRounds: _gcRounds, ...context } = record;
  for (const key of Object.keys(computed)) delete context[key];
  writeFileSync(recordPath, `${formatJson({ ...context, ...computed, rounds, gcRounds })}\n`);
}
