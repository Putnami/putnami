/**
 * Which requests of a fixed-rate window ran during a garbage collection.
 *
 * Run:  bun run bench/fixed-rate/gc-overlap.ts <server log> <latencies file> [--json]
 *
 * Reads the stderr of a server run with `BUN_JSC_logGC=1` and the
 * `request-marks.ts` preload, from the offset `load.ts` wrote to
 * `<server log>.mark`, and the latencies `load.ts` wrote. A request is in a
 * collection when one was running when it arrived (`R`), or started before its
 * handler's response was ready (`E`): React has rendered the page by then, and
 * what is left is writing the stream. A collection that starts after `E` and
 * before the next request is counted in `afterResponse` and given to the
 * request whose response was ready last, as `FullAfter` or `EdenAfter`: it ran
 * while that request's stream was written or after its last byte, which the
 * server's log cannot tell apart. Collections that start after the window's
 * last request are left out; a collection already running at the window's start
 * is flagged. The marks match when there is one `R` per latency and one `E` per
 * `R`. `promotedKb` is the growth of the old generation over the eden
 * collections, the heap after each less the heap after the one before.
 *
 * Prints, per kind, the requests, their p50 and max
 * and how many are above the window's p98, then each kind's collections: count,
 * cycle time, longest pause and heap size before. With `--json`, prints one
 * JSON object instead, which also lists the requests at or above the window's
 * p90 with their kind, for `tail.ts`.
 */

import { readFileSync } from 'node:fs';

/**
 * What a request met: a collection running when it arrived or started before
 * its response was ready (`Full`, `Eden`); one that started after its response
 * was ready and before the next request arrived, while its stream was written
 * or the server was idle (`FullAfter`, `EdenAfter`); or none.
 */
export type Kind = 'Full' | 'Eden' | 'FullAfter' | 'EdenAfter' | 'none';
const KINDS: Kind[] = ['Full', 'Eden', 'FullAfter', 'EdenAfter', 'none'];

export interface CollectionSummary {
  count: number;
  cycleMs: number;
  maxCycleMs: number;
  maxPauseMs: number;
  heapKbMin: number;
  heapKbMax: number;
}

export interface Overlap {
  requests: number;
  marksMatch: boolean;
  runningAtMark: boolean;
  p98Ms: number;
  byKind: Record<Kind, { requests: number; p50Ms: number | null; maxMs: number | null; aboveP98: number }>;
  collections: Partial<Record<'Full' | 'Eden', CollectionSummary>>;
  afterResponse: Partial<Record<'Full' | 'Eden', number>>;
  /** Growth of the old generation over the window's eden collections, in KB: what they promoted. */
  promotedKb: number;
  /** The requests at or above the window's p90: `[latency ms, kind]`. */
  slow: [number, Kind][];
  slowFromMs: number;
}

const START = /START M (\d+)kb => (\w+)Collection/;
const PAUSE = / p=([\d.]+)ms/g;
const CYCLE = /cycle ([\d.]+)ms END/;
const round2 = (value: number) => Math.round(value * 100) / 100;

/** The overlap of one window: its server log from the mark, and its latencies in the order they were due. */
export function overlap(log: string, latencies: number[]): Overlap {
  const kinds: Set<string>[] = [];
  /** Requests that arrived and whose response is not ready yet, oldest first. */
  const pending: Set<string>[] = [];
  const cycles: Record<
    string,
    { count: number; cycleMs: number; maxCycleMs: number; maxPauseMs: number; heapKb: number[] }
  > = {};
  const afterResponse: Record<string, number> = {};
  let running: string | undefined;
  let open: { kind: string; heapKb: number; pauses: number[] } | undefined;
  let runningAtMark = false;
  let seenStart = false;
  let responses = 0;
  /** The request whose response was ready last, until the next request arrives. */
  let lastResponded: Set<string> | undefined;
  let heapAfterLast: number | undefined;
  let promotedKb = 0;

  for (const line of log.split('\n')) {
    if (line === 'R') {
      const request = new Set(running ? [running] : []);
      kinds.push(request);
      pending.push(request);
      lastResponded = undefined;
      continue;
    }
    if (line === 'E') {
      responses++;
      lastResponded = pending.shift();
      continue;
    }
    const start = START.exec(line);
    // The window ends with its last request: a collection that starts later is not part of it.
    if (start && kinds.length >= latencies.length && pending.length === 0 && !open) break;
    if (start) {
      seenStart = true;
      running = start[2] as string;
      if (pending.length > 0) for (const request of pending) request.add(running);
      else {
        afterResponse[running] = (afterResponse[running] ?? 0) + 1;
        lastResponded?.add(`${running}After`);
      }
      open = { kind: running, heapKb: Number(start[1]), pauses: [] };
    }
    if (open) for (const pause of line.matchAll(PAUSE)) open.pauses.push(Number(pause[1]));
    const end = CYCLE.exec(line);
    if (end && !open && !seenStart) runningAtMark = true;
    if (end && open) {
      const heapAfter = Number(/=> (\d+)kb, p=/.exec(line)?.[1] ?? Number.NaN);
      if (open.kind === 'Eden' && heapAfterLast !== undefined && heapAfter > heapAfterLast) {
        promotedKb += heapAfter - heapAfterLast;
      }
      if (!Number.isNaN(heapAfter)) heapAfterLast = heapAfter;
      cycles[open.kind] ??= { count: 0, cycleMs: 0, maxCycleMs: 0, maxPauseMs: 0, heapKb: [] };
      const summary = cycles[open.kind] as (typeof cycles)[string];
      summary.count++;
      summary.cycleMs += Number(end[1]);
      summary.maxCycleMs = Math.max(summary.maxCycleMs, Number(end[1]));
      summary.maxPauseMs = Math.max(summary.maxPauseMs, ...open.pauses);
      summary.heapKb.push(open.heapKb);
      open = undefined;
      running = undefined;
    }
  }

  const count = Math.min(kinds.length, latencies.length);
  const sorted = [...latencies.slice(0, count)].sort((a, b) => a - b);
  const p98Ms = sorted[Math.ceil(0.98 * count) - 1] ?? 0;
  const slowFromMs = sorted[Math.ceil(0.9 * count) - 1] ?? 0;
  const kindOf = (i: number): Kind => {
    const k = kinds[i] as Set<string>;
    return KINDS.find((kind) => kind !== 'none' && k.has(kind)) ?? 'none';
  };
  const groups = Object.fromEntries(KINDS.map((kind) => [kind, [] as number[]])) as Record<Kind, number[]>;
  const slow: [number, Kind][] = [];
  for (let i = 0; i < count; i++) {
    const latency = latencies[i] as number;
    groups[kindOf(i)].push(latency);
    if (latency >= slowFromMs) slow.push([round2(latency), kindOf(i)]);
  }
  const byKind = {} as Overlap['byKind'];
  for (const [kind, values] of Object.entries(groups) as [Kind, number[]][]) {
    values.sort((a, b) => a - b);
    byKind[kind] = {
      requests: values.length,
      p50Ms: values.length ? round2(values[Math.floor(values.length / 2)] as number) : null,
      maxMs: values.length ? round2(values.at(-1) as number) : null,
      aboveP98: values.filter((value) => value > p98Ms).length,
    };
  }
  const collections: Overlap['collections'] = {};
  for (const [kind, summary] of Object.entries(cycles)) {
    collections[kind as 'Full' | 'Eden'] = {
      count: summary.count,
      cycleMs: round2(summary.cycleMs),
      maxCycleMs: round2(summary.maxCycleMs),
      maxPauseMs: round2(summary.maxPauseMs),
      heapKbMin: Math.min(...summary.heapKb),
      heapKbMax: Math.max(...summary.heapKb),
    };
  }
  return {
    requests: count,
    marksMatch: kinds.length === latencies.length && responses === kinds.length,
    promotedKb,
    runningAtMark,
    p98Ms: round2(p98Ms),
    byKind,
    collections,
    afterResponse,
    slow,
    slowFromMs: round2(slowFromMs),
  };
}

if (import.meta.main) {
  const out = (line: string) => process.stdout.write(`${line}\n`);
  const args = process.argv.slice(2);
  const json = args.includes('--json');
  const [logPath, latenciesPath] = args.filter((arg) => arg !== '--json');
  if (!logPath || !latenciesPath) {
    process.stderr.write('usage: bun run bench/fixed-rate/gc-overlap.ts <server log> <latencies file> [--json]\n');
    process.exit(2);
  }
  let offset = 0;
  try {
    offset = Number(readFileSync(`${logPath}.mark`, 'utf8'));
  } catch {
    // No mark: the whole log.
  }
  const result = overlap(
    readFileSync(logPath).subarray(offset).toString('utf8'),
    JSON.parse(readFileSync(latenciesPath, 'utf8')) as number[],
  );
  if (json) {
    out(JSON.stringify(result));
  } else {
    if (!result.marksMatch) out('warning: the request marks and the latencies differ in number');
    if (result.runningAtMark) out('warning: a collection was running when the window started');
    out(`requests ${result.requests}, p98 ${result.p98Ms.toFixed(2)} ms`);
    for (const [kind, group] of Object.entries(result.byKind)) {
      if (group.requests === 0) continue;
      out(
        `${kind.padEnd(4)} requests ${group.requests}, p50 ${group.p50Ms?.toFixed(2)} ms, ` +
          `max ${group.maxMs?.toFixed(2)} ms, above p98 ${group.aboveP98}`,
      );
    }
    for (const [kind, summary] of Object.entries(result.collections)) {
      out(
        `${kind} collections ${summary.count} (${result.afterResponse[kind as 'Full' | 'Eden'] ?? 0} started after a ` +
          `response was ready), cycle ${summary.cycleMs.toFixed(1)} ms in all (longest ${summary.maxCycleMs.toFixed(1)}), ` +
          `longest pause ${summary.maxPauseMs.toFixed(2)} ms, heap before ${summary.heapKbMin} to ${summary.heapKbMax} KB`,
      );
    }
  }
}
