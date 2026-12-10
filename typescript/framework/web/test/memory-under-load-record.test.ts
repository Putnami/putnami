// The decision web-memory-under-load-is-kept keeps the memory the record
// of bench/memory-under-load attributes. The record must exist, hold the raw
// rounds it was computed from, give what attribute.ts computes from them,
// leave each residual within the spread of its rounds, and the decision must
// state the figures the record gives: a new measure changes the decision in
// the same change.
import { describe, expect, test } from 'bun:test';
import { existsSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { computeRecord } from '../bench/memory-under-load/attribute';

const root = join(import.meta.dir, '..');
const recordFile = join(root, 'bench', 'memory-under-load', 'memory-under-load.baseline.json');
const decisionFile = join(root, 'decisions', 'web-memory-under-load-is-kept.json');

type Attribution = ReturnType<typeof computeRecord>['alone'];
type MemoryRecord = Parameters<typeof computeRecord>[0] & {
  attributed: boolean;
  alone: Attribution;
  sequence: ReturnType<typeof computeRecord>['sequence'];
  table: Attribution;
  kpi: ReturnType<typeof computeRecord>['kpi'];
};

const read = () => JSON.parse(readFileSync(recordFile, 'utf8')) as MemoryRecord;
const figure = (value: number) => value.toFixed(1);

describe('memory under load record', () => {
  test('exists', () => {
    expect(existsSync(recordFile)).toBe(true);
  });

  test('gives what attribute.ts computes from its rounds', () => {
    const r = read();
    const computed = computeRecord(r);
    expect(r.attributed).toBe(computed.attributed);
    for (const key of ['kpi', 'alone', 'sequence', 'table'] as const) {
      const { rounds: _rounds, ...stored } = r[key] as (typeof r)[typeof key] & { rounds: unknown };
      expect(stored).toMatchObject(computed[key]);
    }
  });

  test('leaves each residual within the spread of at least 3 rounds', () => {
    const r = read();
    for (const set of [r.alone, r.sequence.userLive, r.table]) {
      expect(Math.abs(set.residualMiB)).toBeLessThanOrEqual(set.spreadMiB);
    }
    expect(r.alone.rounds.putnami.length).toBeGreaterThanOrEqual(3);
    expect(r.sequence.rounds.change.length).toBeGreaterThanOrEqual(3);
    expect(r.kpi.rounds.change.length).toBeGreaterThanOrEqual(3);
    expect(r.table.rounds.putnami.length).toBeGreaterThanOrEqual(3);
    expect(r.attributed).toBe(true);
  });

  test('the decision states the figures of the record, each beside its label', () => {
    const r = read() as MemoryRecord & {
      pageCache: { entries: number; bytesPerEntry: number; liveMiB: number };
      cutsTried: { outcome: string }[];
    };
    const statement = JSON.parse(readFileSync(decisionFile, 'utf8')).statement as string;
    const live = r.sequence.userLive;
    // The label each part carries in the statement, in the record's order; libraries and stack stay under 0.5 MiB.
    const labels = ['heap', 'outside it', 'other anonymous', 'bundle', 'read-only', 'Bun native', 'JIT', undefined];
    const cites = (label: string, value: number) =>
      new RegExp(`${label} ${figure(value).replace('.', '\\.')}(?![0-9])`);
    expect(statement).toMatch(cites('keeps', live.gapMiB));
    live.parts.forEach((part, i) => {
      const label = labels[i];
      if (label) expect(statement).toMatch(cites(label, part.MiB));
      else expect(Math.abs(part.MiB)).toBeLessThan(0.5);
    });
    expect(r.pageCache.liveMiB).toBe(
      Math.round(((r.pageCache.entries * r.pageCache.bytesPerEntry) / 1024 / 1024) * 10) / 10,
    );
    expect(statement).toMatch(cites('page cache in TTL', r.pageCache.liveMiB));
    // The sweep's pass cost: the median and the max of the samples the record holds.
    const pass = (r.pageCache as unknown as { passUs: { samples: number[]; medianUs: number; maxUs: number } }).passUs;
    const sorted = [...pass.samples].sort((a, b) => a - b);
    const mid = sorted.length / 2;
    expect(pass.samples.length).toBe(50);
    expect(pass.medianUs).toBe(Math.round(((sorted[mid - 1]! + sorted[mid]!) / 2) * 10) / 10);
    expect(pass.maxUs).toBe(sorted.at(-1)!);
    // Every cut tried is kept by this decision or landed.
    for (const cut of r.cutsTried) expect(cut.outcome).toMatch(/^(kept by web-memory-under-load-is-kept|landed)/);
  });
});
