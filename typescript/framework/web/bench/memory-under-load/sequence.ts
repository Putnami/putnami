/**
 * The web benchmark's part B sequence against one running server: every page in
 * the benchmark's order, each loaded by load.ts, the server's peak reset before
 * each window and read after it.
 *
 * Run:  bun bench/memory-under-load/sequence.ts <base url> <server pid> [<idle seconds>]
 *
 * Each page: load.ts warms up (WARMUP_S, default 5 s); when the warm-up ends,
 * `5` written to /proc/<pid>/clear_refs resets the peak, and after the window
 * (MEASURE_S, default 20 s) VmHWM is the page's peak, as the benchmark resets
 * and reads the container's memory.peak per window. With HEAP_OUT set (see
 * heap-preload.ts), load.ts also reads the server's heap and mappings halfway
 * through each window. The user pages go through 1,000 users. After the last
 * page, it waits `idle seconds` (default 0) and reads VmRSS once more. Prints
 * one JSON line: the server's idle RSS before the first page, one entry per
 * page and the RSS after the wait. Run the client on other CPUs than the
 * server. No test, build or CI run executes it (see README.md).
 */

import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const PAGES: [path: string, users: number][] = [
  ['/', 0],
  ['/static', 0],
  ['/isr', 0],
  ['/tagged', 0],
  ['/user/cached', 1000],
  ['/user/live', 1000],
];

const [base, pidArg, idleArg] = process.argv.slice(2);
if (!base || !pidArg) throw new Error('usage: sequence.ts <base url> <server pid> [<idle seconds>]');
const pid = Number(pidArg);
const idleS = Number(idleArg ?? 0);
const warmupS = Number(process.env['WARMUP_S'] ?? 5);

/** A field of /proc/<pid>/status, in MiB. */
function statusMiB(field: 'VmRSS' | 'VmHWM'): number {
  const match = new RegExp(`${field}:\\s+(\\d+)`).exec(readFileSync(`/proc/${pid}/status`, 'utf8'));
  if (!match) throw new Error(`/proc/${pid}/status has no ${field}: is ${pid} a running process?`);
  return Math.round((Number(match[1]) / 1024) * 10) / 10;
}

const load = join(import.meta.dir, 'load.ts');
const idleMiB = statusMiB('VmRSS');
const pages = [];
for (const [path, users] of PAGES) {
  const child = Bun.spawn([process.execPath, load, `${base}${path}`, String(pid)], {
    env: { ...process.env, USERS: String(users) },
    stdout: 'pipe',
    stderr: 'inherit',
  });
  // load.ts sends one request alone, then warms up: reset the peak as its window opens.
  await Bun.sleep(warmupS * 1000 + 300);
  writeFileSync(`/proc/${pid}/clear_refs`, '5');
  const out = await new Response(child.stdout).text();
  if ((await child.exited) !== 0) throw new Error(`load.ts failed on ${path}`);
  pages.push({ page: path, hwmMiB: statusMiB('VmHWM'), load: JSON.parse(out) });
}
await Bun.sleep(idleS * 1000);
process.stdout.write(
  `${JSON.stringify({ idleMiB, pages, idleSeconds: idleS, rssAfterIdleMiB: statusMiB('VmRSS') })}\n`,
);
