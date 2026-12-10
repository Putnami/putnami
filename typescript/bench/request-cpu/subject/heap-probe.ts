/**
 * Preloaded into the served sample (`bun --preload`): on SIGUSR2, it runs a
 * full collection and prints the live heap on stderr, as one line the bench
 * reads. Nothing else runs in the server; the bench sends the signal between
 * measured windows only.
 */

import { heapStats } from 'bun:jsc';
import { HEAP_LINE_PREFIX } from './heap-line';

process.on('SIGUSR2', () => {
  Bun.gc(true);
  const stats = heapStats();
  process.stderr.write(
    `${HEAP_LINE_PREFIX}${JSON.stringify({ heapSize: stats.heapSize, objectCount: stats.objectCount })}\n`,
  );
});
