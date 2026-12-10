import { describe, expect, it } from 'bun:test';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import {
  CollectionLog,
  type CpuWindow,
  type GcWindow,
  type Round,
  aaBand,
  abOrder,
  binomialCdf,
  compareCpu,
  compareGc,
  median,
  medianInterval,
  medianOrderInterval,
  percentile,
  processCpuUs,
  signTest,
  verdictOf,
} from '../live-heap';

const cpuWindow = (config: CpuWindow['config'], cpuUsPerRequest: number): CpuWindow => ({
  config,
  requests: 1,
  cpuUsPerRequest,
  serverCpuPercent: 100,
});

const gcWindow = (config: GcWindow['config'], liveHeapKb: number | null): GcWindow => ({
  config,
  requests: 1,
  fullCollections: 0,
  edenCollections: 0,
  collectionUsPerRequest: 0,
  liveHeapKb,
});

const round = (
  index: number,
  plain: number,
  ballast: number,
  aa: [number, number],
  heap: [number | null, number | null] = [800, 3600],
): Round => ({
  index,
  order: abOrder(index),
  ab: { plain: cpuWindow('plain', plain), ballast: cpuWindow('ballast', ballast) },
  aa: [cpuWindow('ballast', aa[0]), cpuWindow('ballast', aa[1])],
  gc: { plain: gcWindow('plain', heap[0]), ballast: gcWindow('ballast', heap[1]) },
  uptimeBefore: '',
  uptimeAfter: '',
});

describe('live heap bench', () => {
  it('reads user and system time from a /proc stat line whose command holds spaces', () => {
    const stat = '4242 (bun run x) S 1 4242 4242 0 -1 4194560 100 0 0 0 250 30 0 0 20 0 8 0';
    expect(processCpuUs(stat)).toBe((250 + 30) * 10_000);
    expect(processCpuUs(stat, 250)).toBe((250 + 30) * 4000);
  });

  it('alternates the A/B order between rounds', () => {
    expect(abOrder(0)).toEqual(['plain', 'ballast']);
    expect(abOrder(1)).toEqual(['ballast', 'plain']);
    expect(abOrder(2)).toEqual(['plain', 'ballast']);
  });

  it('takes medians and nearest-rank percentiles', () => {
    expect(median([3, 1, 2])).toBe(2);
    expect(median([4, 1, 3, 2])).toBe(2.5);
    expect(percentile([1, 2, 3, 4, 5, 6, 7, 8, 9, 10], 0.95)).toBe(10);
    expect(percentile([1, 2, 3, 4, 5, 6, 7, 8, 9, 10], 0.5)).toBe(5);
  });

  it('bounds the median of A/A differences by the spread of those differences', () => {
    const diffs = [0.3, -0.2, 0.1, -0.4, 0.2, -0.1, 0.5, -0.3];
    const band = aaBand(diffs);
    expect(band).toBeGreaterThan(0);
    expect(band).toBeLessThanOrEqual(0.5);
    expect(aaBand(diffs)).toBe(band);
    expect(aaBand([0, 0, 0])).toBe(0);
  });

  it('brackets the median of A/B differences', () => {
    const [low, high] = medianInterval([0.4, 0.5, 0.3, 0.6, 0.4, 0.5]);
    expect(low).toBeGreaterThanOrEqual(0.3);
    expect(high).toBeLessThanOrEqual(0.6);
    expect(low).toBeLessThanOrEqual(high);
  });

  it('decides a CPU difference against the A/A band', () => {
    const noise: [number, number][] = [
      [10, 10.2],
      [10.1, 10],
      [10, 10.1],
      [10.2, 10],
    ];
    const inside = compareCpu(noise.map((aa, i) => round(i, 10, 10.05, aa)));
    expect(inside.abMedianDiff).toBeCloseTo(0.05);
    expect(inside.outsideBand).toBe(false);
    const outside = compareCpu(noise.map((aa, i) => round(i, 10, 11, aa)));
    expect(outside.abMedianDiff).toBeCloseTo(1);
    expect(outside.outsideBand).toBe(true);
    const faster = compareCpu(noise.map((aa, i) => round(i, 11, 10, aa)));
    expect(faster.outsideBand).toBe(false);
  });

  it('gives the verdict of the rule: a cost only above the A/A band', () => {
    expect(verdictOf({ outsideBand: true })).toBe('live-heap-costs-cpu');
    expect(verdictOf({ outsideBand: false })).toBe('live-heap-cost-within-noise');
  });

  it('gives the distribution-free interval of the median by order statistics', () => {
    expect(binomialCdf(6, 24)).toBeCloseTo(0.011_33, 5);
    const diffs = Array.from({ length: 24 }, (_, i) => i + 1);
    const order = medianOrderInterval(diffs);
    expect(order?.interval).toEqual([7, 18]);
    expect(order?.coverage).toBeCloseTo(0.9773, 4);
    expect(medianOrderInterval([1, 2, 3])).toBeNull();
  });

  it('tests the signs of the differences against zero, both sides', () => {
    const diffs = [...Array(17).fill(1), ...Array(7).fill(-1)];
    const test = signTest(diffs);
    expect([test.above, test.below]).toEqual([17, 7]);
    expect(test.p).toBeCloseTo(0.0639, 4);
    expect(signTest([0, 0]).p).toBe(1);
  });

  it('has no collection summary without a complete pair', () => {
    expect(compareGc([round(0, 10, 10, [10, 10], [null, 3500])], (w) => w.liveHeapKb)).toBeNull();
  });

  it('leaves out a collection measure a window did not log', () => {
    const heap = compareGc(
      [round(0, 10, 10, [10, 10], [800, 3600]), round(1, 10, 10, [10, 10], [null, 3500])],
      (w) => w.liveHeapKb,
    );
    expect(heap?.abDiffs).toEqual([2800]);
    expect(heap?.plain).toBe(800);
  });

  it('counts collections and reads the live heap of the window from the collection log', () => {
    const log = new CollectionLog();
    for (const line of [
      '[GC<0x1>: START M 592kb => EdenCollection, a=0kb hf=0.000 => 178kb, p=0.283383ms (max 0.283383), cycle 0.270572ms END]',
      '[GC<0x1>: START M 1356kb => FullCollection, a=0kb hf=0.000 o=0 b=69 i#1:N<CsMsrShDMsm(0)SrbBcs> 429+0 ...]',
      'Requesting GC because bytes allocated this cycle: 850375 exceed bytes allowed: 824394',
      '[GC<0x1>: i#3:P<MsrShSrbCsDMsm(0)BcsCbDomoWsOJw>Pbc => 794kb, p=0.579674ms (max 0.579674), cycle 0.571257ms END]',
    ]) {
      log.read(line);
    }
    expect(log.snapshot()).toEqual({ full: 1, eden: 1, cycleMs: 0.270_572 + 0.571_257, liveHeapKb: 794 });
    expect(log.snapshot().liveHeapKb).toBeNull();
  });

  it('commits runs whose summary and verdict are what their rounds give', () => {
    for (const file of ['live-heap.baseline.json', 'live-heap.run-12.baseline.json']) {
      const result = JSON.parse(readFileSync(join(import.meta.dir, '..', file), 'utf8'));
      expect(compareCpu(result.rounds)).toEqual(result.cpuUsPerRequest);
      expect(result.verdict).toBe(verdictOf(result.cpuUsPerRequest));
      expect(result.rounds.length).toBeGreaterThanOrEqual(6);
    }
  });
});
