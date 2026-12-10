/**
 * Heap statistics of a running server, on a signal. Preload it into the server,
 * compiled executable included:
 *
 *   BUN_OPTIONS=--preload=<path>/heap-preload.ts HEAP_OUT=/tmp/web ./server
 *
 * - SIGUSR2: a full collection, then `<HEAP_OUT>.stats.json`: the heap after it,
 *   process.memoryUsage() and the 40 most numerous object types.
 * - SIGWINCH: `<HEAP_OUT>.live.json`, the same without a collection, to read
 *   the heap while a load runs; load.ts sends it with HEAP_OUT set.
 * - SIGHUP: `<HEAP_OUT>.snapshot.json`, a heap snapshot (Bun.generateHeapSnapshot).
 *
 * No test, build or CI run executes it (see README.md).
 */

import { heapStats } from 'bun:jsc';
import { writeFileSync } from 'node:fs';

const out = process.env['HEAP_OUT'] ?? '/tmp/heap';

function stats() {
  const s = heapStats();
  return {
    heapSize: s.heapSize,
    heapCapacity: s.heapCapacity,
    extraMemorySize: s.extraMemorySize,
    objectCount: s.objectCount,
    memoryUsage: process.memoryUsage(),
    top: Object.entries(s.objectTypeCounts)
      .sort((a, b) => b[1] - a[1])
      .slice(0, 40),
  };
}

process.on('SIGUSR2', () => {
  Bun.gc(true);
  writeFileSync(`${out}.stats.json`, JSON.stringify(stats(), null, 1));
});

process.on('SIGWINCH', () => {
  writeFileSync(`${out}.live.json`, JSON.stringify(stats(), null, 1));
});

process.on('SIGHUP', () => {
  writeFileSync(`${out}.snapshot.json`, JSON.stringify(Bun.generateHeapSnapshot()));
});
