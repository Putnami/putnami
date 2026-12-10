/**
 * The attribution of the memory a putnami-web server holds under load over
 * React alone, from rounds of load.ts and sequence.ts.
 *
 * Run:  bun bench/memory-under-load/attribute.ts <record.baseline.json> [--alone <putnami.jsonl> <react-floor.jsonl>]
 *         [--kpi|--sequence <0.6.2.jsonl> <main.jsonl> <change.jsonl> <react-floor.jsonl>] [--table <putnami.jsonl> <react-floor.jsonl>]
 *
 * The record holds four sets of raw rounds, rounds alternated: `kpi`,
 * sequence.ts over part B's pages in the benchmark's order, without the heap
 * preload, for the published 0.6.2, `main`, `main` with the sweep and React alone: the
 * benchmark's `memory_under_load`. Then, each server run with HEAP_OUT set:
 * `alone`, load.ts on part B `/user/live` alone;
 * `sequence`, sequence.ts over part B's pages in the benchmark's order, for
 * the published 0.6.2, `main`, `main` with the sweep and React alone; `table`, load.ts on
 * part A `/table/1000` alone. Each option replaces one set from JSONL files;
 * the command then computes the rest of the record from the rounds it holds,
 * and keeps its context (host, Bun, cuts tried) as it is. Without an option it
 * recomputes the record.
 *
 * Per round, the gap is putnami's mean RSS over the window less React's, and
 * each part the difference of one kind of resident memory, read every 2 s of
 * the window and averaged. Every resident mapping falls in one part, so a
 * round's residual, its gap less its parts, compares the RSS sampled every
 * 100 ms with those readings. The gap, the parts and the residual are means
 * over the rounds, so they add up; the spread is the range of the gap. The peak
 * gap (the sampled peak alone, VmHWM in the sequence) is given beside it. A set
 * is `attributed` when its residual is within its spread. No test, build
 * or CI run executes the command (see README.md); the record's test calls
 * `computeRecord`.
 */

import { readFileSync, writeFileSync } from 'node:fs';

/** One load.ts line. */
export interface Round {
  rssPeakMiB: number;
  rssMeanMiB: number;
  cpuPerRequestUs: number;
  mappingsMiB: Record<string, number>;
  heapCapacityMiB?: number;
  heapExtraMiB?: number;
}

/** One sequence.ts line. */
export interface SequenceRound {
  idleMiB: number;
  pages: { page: string; hwmMiB: number; load: Round }[];
  idleSeconds: number;
  rssAfterIdleMiB: number;
}

/** A part of the gap: how it is read, and whether a cut was tried. */
interface PartDefinition {
  part: string;
  cutTried: boolean;
  value: (r: Round) => number;
}

const mapping = (kind: string) => (r: Round) => r.mappingsMiB[kind] ?? 0;
const heap = (r: Round) => {
  if (r.heapCapacityMiB === undefined) throw new Error('a round has no heapCapacityMiB: run the servers with HEAP_OUT');
  return r.heapCapacityMiB;
};
const extra = (r: Round) => {
  if (r.heapExtraMiB === undefined) throw new Error('a round has no heapExtraMiB: run the servers with HEAP_OUT');
  return r.heapExtraMiB;
};

const PARTS: PartDefinition[] = [
  { part: 'collected heap', cutTried: true, value: heap },
  { part: 'memory cells hold outside the heap, string buffers among it', cutTried: true, value: extra },
  {
    part: 'other anonymous memory, JIT compilers and malloc among it, not split',
    cutTried: false,
    value: (r) => mapping('anonymous')(r) + mapping('brkHeap')(r) - heap(r) - extra(r),
  },
  { part: 'bundle embedded in the executable', cutTried: true, value: mapping('executableData') },
  { part: "the executable's read-only data", cutTried: false, value: mapping('executableReadOnly') },
  { part: 'Bun native code the framework reaches', cutTried: false, value: mapping('executableText') },
  { part: 'JIT code', cutTried: false, value: mapping('jitCode') },
  { part: 'shared libraries and stack', cutTried: false, value: (r) => mapping('libraries')(r) + mapping('other')(r) },
];

const round1 = (value: number) => Math.round(value * 10) / 10;
const mean = (values: number[]) => values.reduce((sum, v) => sum + v, 0) / values.length;
const median = (values: number[]) => {
  const sorted = [...values].sort((a, b) => a - b);
  const mid = Math.floor(sorted.length / 2);
  return sorted.length % 2 ? (sorted[mid] ?? 0) : ((sorted[mid - 1] ?? 0) + (sorted[mid] ?? 0)) / 2;
};

/** The attribution of putnami's rounds against React's, round by round. */
export function attribute(putnami: Round[], floor: Round[]) {
  if (putnami.length === 0 || putnami.length !== floor.length) {
    throw new Error('both servers need the same number of rounds, at least one');
  }
  const pairs = putnami.map((p, i) => [p, floor[i] as Round] as const);
  const diff = (value: (r: Round) => number) => pairs.map(([p, f]) => value(p) - value(f));
  const gaps = diff((r) => r.rssMeanMiB);
  const peakGaps = diff((r) => r.rssPeakMiB);
  const parts = PARTS.map((d) => ({ part: d.part, cutTried: d.cutTried, MiB: round1(mean(diff(d.value))) }));
  const gap = round1(mean(gaps));
  const residual = round1(gap - parts.reduce((sum, p) => sum + p.MiB, 0));
  const spread = round1(Math.max(...gaps) - Math.min(...gaps));
  return {
    putnamiPeakMiB: round1(median(putnami.map((r) => r.rssPeakMiB))),
    reactFloorPeakMiB: round1(median(floor.map((r) => r.rssPeakMiB))),
    putnamiCpuPerRequestUs: round1(median(putnami.map((r) => r.cpuPerRequestUs))),
    reactFloorCpuPerRequestUs: round1(median(floor.map((r) => r.cpuPerRequestUs))),
    peakGapMiB: round1(mean(peakGaps)),
    gapMiB: gap,
    spreadMiB: spread,
    parts,
    residualMiB: residual,
    attributed: Math.abs(residual) <= spread,
  };
}

/** The servers of the sequence, in the order its rounds alternate. */
export const SEQUENCE_SERVERS = ['0.6.2', 'main', 'change', 'reactFloor'] as const;

/** Medians per page and server, and the attribution of /user/live with the sweep. */
export function sequence(rounds: Record<(typeof SEQUENCE_SERVERS)[number], SequenceRound[]>) {
  const count = rounds.change.length;
  for (const server of SEQUENCE_SERVERS) {
    if (rounds[server].length !== count || count === 0)
      throw new Error('every server needs the same rounds, at least one');
  }
  const each = (f: (r: SequenceRound) => number) =>
    Object.fromEntries(SEQUENCE_SERVERS.map((s) => [s, round1(median(rounds[s].map(f)))]));
  const pageOf = (r: SequenceRound, page: string) => {
    const found = r.pages.find((p) => p.page === page);
    if (!found) throw new Error(`a sequence round has no ${page}`);
    return found;
  };
  const pages = (rounds.change[0]?.pages ?? []).map(({ page }) => ({
    page,
    peakMiB: each((r) => pageOf(r, page).hwmMiB),
    cpuPerRequestUs: each((r) => pageOf(r, page).load.cpuPerRequestUs),
  }));
  const userLive = (r: SequenceRound): Round => {
    const p = pageOf(r, '/user/live');
    return { ...p.load, rssPeakMiB: p.hwmMiB };
  };
  return {
    idleMiB: each((r) => r.idleMiB),
    pages,
    rssAfterIdleMiB: each((r) => r.rssAfterIdleMiB),
    userLive: attribute(rounds.change.map(userLive), rounds.reactFloor.map(userLive)),
  };
}

/**
 * The benchmark's KPI: the sequence run without the heap preload, which
 * changes the memory it reads. Medians and ranges per page and server.
 */
export function kpi(rounds: Record<(typeof SEQUENCE_SERVERS)[number], SequenceRound[]>) {
  const count = rounds.change.length;
  for (const server of SEQUENCE_SERVERS) {
    if (rounds[server].length !== count || count === 0)
      throw new Error('every server needs the same rounds, at least one');
  }
  const stat = (values: number[]) => ({
    median: round1(median(values)),
    min: round1(Math.min(...values)),
    max: round1(Math.max(...values)),
  });
  const each = (f: (r: SequenceRound) => number) =>
    Object.fromEntries(SEQUENCE_SERVERS.map((s) => [s, stat(rounds[s].map(f))]));
  const pageOf = (r: SequenceRound, page: string) => {
    const found = r.pages.find((p) => p.page === page);
    if (!found) throw new Error(`a sequence round has no ${page}`);
    return found;
  };
  return {
    idleMiB: each((r) => r.idleMiB),
    pages: (rounds.change[0]?.pages ?? []).map(({ page }) => ({
      page,
      peakMiB: each((r) => pageOf(r, page).hwmMiB),
      cpuPerRequestUs: each((r) => pageOf(r, page).load.cpuPerRequestUs),
    })),
    rssAfterIdleMiB: each((r) => r.rssAfterIdleMiB),
  };
}

/** The computed fields of a record, from the rounds it holds. */
export function computeRecord(record: {
  alone: { rounds: { putnami: Round[]; reactFloor: Round[] } };
  sequence: { rounds: Record<(typeof SEQUENCE_SERVERS)[number], SequenceRound[]> };
  table: { rounds: { putnami: Round[]; reactFloor: Round[] } };
  kpi: { rounds: Record<(typeof SEQUENCE_SERVERS)[number], SequenceRound[]> };
}) {
  const alone = attribute(record.alone.rounds.putnami, record.alone.rounds.reactFloor);
  const seq = sequence(record.sequence.rounds);
  const table = attribute(record.table.rounds.putnami, record.table.rounds.reactFloor);
  return {
    kpi: kpi(record.kpi.rounds),
    alone,
    sequence: seq,
    table,
    attributed: alone.attributed && seq.userLive.attributed && table.attributed,
  };
}

function lines<T>(file: string): T[] {
  return readFileSync(file, 'utf8')
    .split('\n')
    .filter((line) => line.trim() !== '')
    .map((line) => JSON.parse(line) as T);
}

if (import.meta.main) {
  const [out, ...args] = process.argv.slice(2);
  if (!out)
    throw new Error(
      'usage: attribute.ts <record.baseline.json> [--kpi ...] [--alone ...] [--sequence ...] [--table ...]',
    );
  const record = JSON.parse(readFileSync(out, 'utf8'));
  for (let i = 0; i < args.length; i++) {
    const option = args[i];
    if (option === '--alone' || option === '--table') {
      const key = option.slice(2);
      record[key] = { ...record[key], rounds: { putnami: lines(args[++i]!), reactFloor: lines(args[++i]!) } };
    } else if (option === '--sequence' || option === '--kpi') {
      const key = option.slice(2);
      const files = SEQUENCE_SERVERS.map(() => args[++i]!);
      record[key] = {
        ...record[key],
        rounds: Object.fromEntries(SEQUENCE_SERVERS.map((s, k) => [s, lines(files[k]!)])),
      };
    } else {
      throw new Error(`unknown option ${option}`);
    }
  }
  const computed = computeRecord(record);
  const next = { ...record, attributed: computed.attributed };
  for (const key of ['kpi', 'alone', 'sequence', 'table'] as const) {
    const { rounds, ...context } = record[key];
    next[key] = { ...context, ...computed[key], rounds };
  }
  writeFileSync(out, `${JSON.stringify(next, null, 2)}\n`);
  process.stdout.write(`${JSON.stringify({ attributed: computed.attributed })}\n`);
}
