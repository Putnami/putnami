// The decision web-fixed-rate-tail-is-kept keeps the tail the record of
// bench/fixed-rate measures. The record must exist, hold the raw rounds it was
// computed from, give what tail.ts computes from them, declare the kept level
// its rule derives from every pass, and keep putnami-web's p99 gap ratio within
// it, over at least ten pairs.
import { describe, expect, test } from 'bun:test';
import { existsSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import type { Kind, Overlap } from '../bench/fixed-rate/gc-overlap';
import { formatJson, type Round, type Tail, type TailContext, tail } from '../bench/fixed-rate/tail';

const record = join(import.meta.dir, '..', 'bench', 'fixed-rate', 'fixed-rate.baseline.json');

type TailRecord = TailContext &
  Tail & {
    rounds: Round[];
    gcRounds: Round[];
    timingLoop: string;
    remainder: string;
    keptParts: { part: string; why: string }[];
  };

const read = () => JSON.parse(readFileSync(record, 'utf8')) as TailRecord;
const decision = JSON.parse(
  readFileSync(join(import.meta.dir, '..', 'decisions', 'web-fixed-rate-tail-is-kept.json'), 'utf8'),
) as { statement: string };

describe('fixed-rate tail record', () => {
  test('exists', () => {
    expect(existsSync(record)).toBe(true);
  });

  test('gives what tail.ts computes from its rounds', () => {
    const r = read();
    const { rounds, gcRounds, ...stored } = r;
    expect(stored).toMatchObject(tail(rounds, gcRounds, r));
  });

  test('keeps the p99 gap ratio within the frozen level, which stays at or above what the passes predict', () => {
    const r = read();
    expect(r.budgetRatio).toBe(0.2);
    expect(r.passes?.length).toBeGreaterThanOrEqual(3);
    expect(r.pairs).toBeGreaterThanOrEqual(10);
    // A pass that raises the predictive bound above the frozen level fails here and reopens the decision for review.
    expect(r.keptRatio).toBeGreaterThanOrEqual(tail(r.rounds, r.gcRounds, r).predictiveBound);
    expect(decision.statement).toContain(`up to ${Math.round(r.keptRatio * 100)} %`);
    expect(r.withinKept).toBe(true);
  });

  test('names the client of every pass, who fills the reference slot, and the previous release from its rounds', () => {
    const r = read();
    expect(r.client).toBeString();
    for (const pass of r.passes ?? []) expect(pass.client).toBeString();
    expect(r.clientsMixed).toBe(r.clients.length > 1);
    expect((r.reference as { filledBy?: string }).filledBy).toBeString();
    expect(r.previousReleaseGap?.pairs).toBe(10);
  });

  test('words the cause with the figures it computes from the instrumented rounds', () => {
    const r = read();
    const { putnami: m, reactFloor: f } = r.cause;
    const n = (value: number) => value.toLocaleString('en-US');
    for (const figure of [
      `${n(m.aboveP98.Full + m.aboveP98.Eden)} met a collection before their response (${n(m.aboveP98.Full)} full, ${n(m.aboveP98.Eden)} eden), against ${n(f.aboveP98.Full + f.aboveP98.Eden)}`,
      `${n(m.edenDuringRequests)} times in ${n(m.edenCollections)} against ${n(f.edenDuringRequests)} in ${n(f.edenCollections)}`,
      `last ${m.edenCycleMeanMs} against ${f.edenCycleMeanMs} ms`,
      `promote ${m.promotedKbPerRequest} against ${f.promotedKbPerRequest} KB per request`,
      `every ${n(m.requestsPerFullCollection)} requests against ${n(f.requestsPerFullCollection)}`,
    ]) {
      expect(r.timingLoop).toContain(figure);
    }
    const i = r.instrumentation;
    expect(r.timingLoop).toStartWith(i.noneShare >= 0.4 && i.noneShare <= 0.6 ? 'about half' : 'mostly');
    expect(r.remainder).toContain(
      `p99 is ${m.noneP99Ms} against ${f.noneP99Ms} ms, ${i.noneP99GapMs} of the ${i.p99GapMs} ms`,
    );
    expect(r.remainder).toContain(`${n(r.pairedCpuGapUs)} us more CPU per request`);
    expect(r.remainder).toContain(`adds ${i.putnamiCostMs} ms to main's p99 against ${i.reactFloorCostMs}`);
  });

  test('keeps the framework parts the bound variant measured, citing its gains, which do not move', () => {
    const r = read();
    const b = r.bound;
    expect(b).not.toBeNull();
    if (!b) return;
    expect(b.pairs).toBe(r.pairs);
    expect(b.movesP99).toBe(false);
    expect(b.movesCpu).toBe(false);
    const n = (value: number) => value.toLocaleString('en-US');
    const [low, high] = b.p99GainInterval95Ms;
    const [cpuLow, cpuHigh] = b.cpuGainInterval95Us;
    expect(r.keptParts.length).toBeGreaterThan(0);
    for (const part of r.keptParts) expect(part.why).toContain(`${b.p99GapRatio} against main's ${r.p99GapRatio}`);
    for (const part of r.keptParts) {
      expect(part.why).toContain(`${b.p99GainMs} ms of p99 (interval ${low} to ${high}, p ${b.p99GainPermutationP})`);
      expect(part.why).toContain(
        `${n(b.cpuGainUs)} us of CPU per request (interval ${n(cpuLow)} to ${n(cpuHigh)}, p ${b.cpuGainPermutationP})`,
      );
    }
  });
});

describe('tail', () => {
  const context: TailContext = { budgetRatio: 0.2, keptRatio: 0.5, reference: { mainP99GapRatio: null } };
  const overlap = (slow: [number, Kind][]): Overlap => {
    const none = slow.filter(([, kind]) => kind === 'none').length;
    return {
      requests: 100,
      marksMatch: true,
      runningAtMark: false,
      p98Ms: 0,
      byKind: {
        Full: { requests: 0, p50Ms: null, maxMs: null, aboveP98: 0 },
        Eden: { requests: 0, p50Ms: null, maxMs: null, aboveP98: 0 },
        FullAfter: { requests: 0, p50Ms: null, maxMs: null, aboveP98: 0 },
        EdenAfter: { requests: 0, p50Ms: null, maxMs: null, aboveP98: 0 },
        none: { requests: none, p50Ms: null, maxMs: null, aboveP98: 0 },
      },
      collections: {
        Full: { count: 1, cycleMs: 50, maxCycleMs: 50, maxPauseMs: 1, heapKbMin: 1, heapKbMax: 1 },
        Eden: { count: 4, cycleMs: 2, maxCycleMs: 1, maxPauseMs: 1, heapKbMin: 1, heapKbMax: 1 },
      },
      afterResponse: { Eden: 3 },
      promotedKb: 10,
      slow,
      slowFromMs: 1,
    };
  };
  /** A round of 100 requests: 98 at 1 ms, then two slow ones; instrumented when it carries a kind. */
  const round = (pair: number, subject: 'main' | 'floor', p99: number, kind?: Kind): Round => ({
    pair,
    subject,
    url: `http://127.0.0.1:${subject === 'main' ? 1 : 2}/table`,
    rate: 10,
    seconds: 10,
    requests: 100,
    reconnections: 0,
    p50: 1,
    p99,
    cpuPerRequestUs: subject === 'main' ? 110 : 100,
    histogramStepMs: 0.05,
    histogram: [
      [1, 98],
      [p99, 1],
      [p99 + 1, 1],
    ],
    ...(kind
      ? {
          gc: overlap([
            [p99, kind],
            [p99 + 1, kind],
          ]),
        }
      : {}),
  });
  const instrumented = [round(1, 'main', 6, 'Full'), round(1, 'floor', 5, 'none')];

  test('pools the latencies, pairs the rounds and holds the median ratio to the budget', () => {
    const t = tail(
      [round(1, 'main', 6), round(1, 'floor', 5), round(2, 'main', 6.5), round(2, 'floor', 5.5)],
      [
        round(1, 'main', 6, 'Full'),
        round(1, 'floor', 5, 'Full'),
        round(2, 'main', 6.5, 'EdenAfter'),
        round(2, 'floor', 5.5, 'none'),
      ],
      context,
    );
    expect(t.pairs).toBe(2);
    expect(t.pairedP99GapsMs).toEqual([1, 1]);
    expect(t.p99GapMs).toBe(1);
    expect(t.putnami.p99Ms).toBe(6.5);
    expect(t.reactFloor.p99Ms).toBe(5.5);
    expect(t.pairedP99GapRatios).toEqual([0.2, 0.182]);
    expect(t.p99GapRatio).toBe(0.191);
    expect(t.cause.putnami.aboveP98).toEqual({ Full: 2, Eden: 0, FullAfter: 0, EdenAfter: 2, none: 0 });
    expect(t.cause.reactFloor.aboveP98).toEqual({ Full: 2, Eden: 0, FullAfter: 0, EdenAfter: 0, none: 2 });
    expect(t.cause.reactFloor.noneP99Ms).toBe(6.5);
    expect(t.cause.putnami.fullCollections).toBe(2);
    expect(t.cause.putnami.requestsPerFullCollection).toBe(100);
    expect(t.cause.putnami.edenDuringRequests).toBe(2);
    expect(t.cause.putnami.promotedKbPerRequest).toBe(0.1);
    expect(t.pairedCpuGapUs).toBe(10);
    expect(t.cpuRangeUs).toBe(0);
    expect(t.p99GapPermutationP).toBe(0.25);
    expect(t.predictiveBound).toBe(0.2);
    expect(t.withinBudget).toBe(true);
    expect(t.instrumentation).toEqual({
      p99GapMs: 1,
      noneP99GapMs: -6.5,
      noneShare: -6.5,
      putnamiCostMs: 0,
      reactFloorCostMs: 0,
    });
    expect(t.clients).toEqual(['unnamed']);
    expect(t.previousReleaseGap).toBeNull();
  });

  test('bounds the median of one new pass from every pass, rounded up to 5 %', () => {
    const passes = [{ name: 'other', rounds: [round(1, 'main', 7), round(1, 'floor', 5)] }];
    const t = tail([round(1, 'main', 6), round(1, 'floor', 5)], instrumented, { ...context, passes });
    expect(t.passRatios).toEqual([
      { name: 'other', pairs: 1, p99GapRatio: 0.4 },
      { name: 'record', pairs: 1, p99GapRatio: 0.2 },
    ]);
    expect(t.allPassesRatioInterval95[1]).toBe(0.4);
    expect(t.predictiveBound).toBe(0.4);
  });

  test('holds the budget and the kept level on this host and on the reference machine', () => {
    const rounds = [round(1, 'main', 7), round(1, 'floor', 5)];
    const t = tail(rounds, instrumented, context);
    expect(t.withinBudget).toBe(false);
    expect(t.withinKept).toBe(true);
    expect(tail(rounds, instrumented, { ...context, reference: { mainP99GapRatio: 0.6 } }).withinKept).toBe(false);
    expect(tail([round(1, 'main', 8), round(1, 'floor', 5)], instrumented, context).withinKept).toBe(false);
    const close = [round(1, 'main', 5.5), round(1, 'floor', 5)];
    expect(tail(close, instrumented, context).withinBudget).toBe(true);
    expect(tail(close, instrumented, { ...context, reference: { mainP99GapRatio: 0.47 } }).withinBudget).toBe(false);
  });

  test('draws the sign-flip p above twenty pairs', () => {
    const rounds = Array.from({ length: 25 }, (_, i) => [round(i, 'main', 6), round(i, 'floor', 5)]).flat();
    const p = tail(rounds, instrumented, context).p99GapPermutationP;
    expect(p).toBeGreaterThan(0);
    expect(p).toBeLessThan(0.001);
  });

  test('writes JSON in the shape of the formatter', () => {
    const long = Array.from({ length: 40 }, (_, i) => i * 1000);
    expect(
      formatJson({
        a: [
          [1.5, 2],
          [3, 4],
        ],
        b: [{ c: 1 }],
        d: {},
        e: [],
      }),
    ).toBe('{\n  "a": [[1.5, 2], [3, 4]],\n  "b": [\n    {\n      "c": 1\n    }\n  ],\n  "d": {},\n  "e": []\n}');
    expect(formatJson({ long }).split('\n')).toHaveLength(long.length + 4);
  });

  test('pools the previous release and pairs main against it in its pass', () => {
    const previous = (pair: number, p99: number): Round => ({
      ...round(pair, 'main', p99),
      subject: 'previous',
      url: 'http://127.0.0.1:4/table',
      cpuPerRequestUs: 130,
    });
    const passRounds = [1, 2, 3].flatMap((pair) => [round(pair, 'main', 6), round(pair, 'floor', 5)]);
    const t = tail([round(1, 'main', 6), round(1, 'floor', 5)], instrumented, {
      ...context,
      passes: [{ name: 'with previous', client: 'old', rounds: passRounds }],
      client: 'new',
      previousRelease: { pass: 'with previous', rounds: [previous(1, 7), previous(2, 7), previous(3, 5)] },
    });
    expect(t.clients).toEqual(['old', 'new']);
    expect(t.clientsMixed).toBe(true);
    expect(t.previousReleaseGap).toMatchObject({
      pairs: 3,
      pairedP99GapsMs: [-1, -1, 1],
      p99GapMs: -1,
      cpuGapUs: -20,
      p99Ms: 7,
    });
    const missing = { ...context, previousRelease: { pass: 'none', rounds: [previous(1, 7)] } };
    expect(() => tail([round(1, 'main', 6), round(1, 'floor', 5)], instrumented, missing)).toThrow();
  });

  test('gives what a variant gains over main per pair, and whether it moves', () => {
    const bound = (pair: number, p99: number, cpu: number): Round => ({
      ...round(pair, 'main', p99),
      subject: 'bound',
      url: 'http://127.0.0.1:3/table',
      cpuPerRequestUs: cpu,
    });
    const rounds = [1, 2, 3, 4].flatMap((pair) => [round(pair, 'main', 6), round(pair, 'floor', 5)]);
    const t = tail(rounds, instrumented, {
      ...context,
      boundVariant: { rounds: [bound(1, 5.5, 100), bound(2, 5.5, 100), bound(3, 6.5, 100), bound(4, 5.5, 100)] },
    });
    expect(t.bound).toMatchObject({
      pairs: 4,
      pairedP99GainsMs: [0.5, 0.5, -0.5, 0.5],
      p99GainMs: 0.5,
      cpuGainUs: 10,
      p99GapRatio: 0.1,
      movesP99: false,
      movesCpu: true,
    });
    expect(tail(rounds, instrumented, context).bound).toBeNull();
    expect(() => tail(rounds, instrumented, { ...context, boundVariant: { rounds: [bound(1, 5.5, 100)] } })).toThrow();
    expect(() => tail([...rounds, bound(1, 5.5, 100)], instrumented, context)).toThrow();
  });

  test('refuses a round that missed requests, reconnected, or differs in url, rate, seconds or path', () => {
    const floor = round(1, 'floor', 5);
    expect(() => tail([{ ...round(1, 'main', 6), requests: 99 }, floor], instrumented, context)).toThrow();
    expect(() => tail([{ ...round(1, 'main', 6), reconnections: 1 }, floor], instrumented, context)).toThrow();
    const changed = [
      round(1, 'main', 6),
      floor,
      { ...round(2, 'main', 6), url: 'http://x/table' },
      round(2, 'floor', 5),
    ];
    expect(() => tail(changed, instrumented, context)).toThrow();
    const otherPath = [round(1, 'main', 6), { ...floor, url: 'http://127.0.0.1:2/other' }];
    expect(() => tail(otherPath, instrumented, context)).toThrow();
    expect(() =>
      tail([round(1, 'main', 6), { ...floor, seconds: 20, requests: 200 }], instrumented, context),
    ).toThrow();
  });

  test('refuses an incomplete pair, an instrumented round of the budget, and a round without matching marks', () => {
    expect(() =>
      tail([round(1, 'main', 6), round(1, 'floor', 5), round(2, 'main', 6)], instrumented, context),
    ).toThrow();
    expect(() => tail(instrumented, instrumented, context)).toThrow();
    const plain = [round(1, 'main', 6), round(1, 'floor', 5)];
    expect(() => tail(plain, plain, context)).toThrow();
    const unmatched = [round(1, 'main', 6, 'Full'), round(1, 'floor', 5, 'none')];
    (unmatched[1]?.gc as Overlap).marksMatch = false;
    expect(() => tail(plain, unmatched, context)).toThrow();
  });
});
