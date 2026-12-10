/**
 * Closed-loop load against one page, with the server's memory sampled while it runs.
 *
 * Run:  bun bench/memory-under-load/load.ts <url> <server pid>
 *
 * C connections (default 64) send GET <url> in a loop. With USERS > 0 (default
 * 1000), each request carries the cookie `uid=<n>`, n going through the users in
 * turn, as the web benchmark's part B user pages do; USERS=0 sends none. After
 * WARMUP_S seconds (default 5), it samples the server's VmRSS every 100 ms for
 * MEASURE_S seconds (default 20) and prints one JSON line: answers per second,
 * the server's CPU per answer, and its RSS at the start, peak, mean and end of
 * the window. It fails when the server gives no VmRSS, or the window no
 * sample or no answer. Every 2 s of the window it reads the server's resident
 * memory by mapping (/proc/<pid>/smaps) and, when HEAP_OUT names the output of
 * heap-preload.ts in the server, its heap: it prints their means over the
 * window, which attribute.ts compares with the mean RSS.
 * Run the client on other CPUs than the server. No test, build or CI run
 * executes it (see README.md).
 */

import { existsSync, readFileSync, rmSync } from 'node:fs';

const [url, pidArg] = process.argv.slice(2);
if (!url || !pidArg) throw new Error('usage: load.ts <url> <server pid>');
const pid = Number(pidArg);
const connections = Number(process.env['C'] ?? 64);
const warmupS = Number(process.env['WARMUP_S'] ?? 5);
const measureS = Number(process.env['MEASURE_S'] ?? 20);
const users = Number(process.env['USERS'] ?? 1000);
const userAgent = 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36';

/** The server's resident memory, in MiB. */
function rssMiB(): number {
  const match = /VmRSS:\s+(\d+)/.exec(readFileSync(`/proc/${pid}/status`, 'utf8'));
  if (!match) throw new Error(`/proc/${pid}/status has no VmRSS: is ${pid} a running process?`);
  return Number(match[1]) / 1024;
}

/** The clock ticks per second that /proc/<pid>/stat counts CPU in. */
const clockTicks = Number(Bun.spawnSync(['getconf', 'CLK_TCK']).stdout.toString().trim());
if (!Number.isInteger(clockTicks) || clockTicks <= 0) throw new Error('getconf CLK_TCK gave no clock tick rate');

/** The server's user and system CPU, in milliseconds. */
function cpuMs(): number {
  const stat = readFileSync(`/proc/${pid}/stat`, 'utf8');
  // The command name, in parentheses, can hold spaces and parentheses: the fields follow the last one.
  const fields = stat.slice(stat.lastIndexOf(')') + 2).split(' ');
  // utime and stime, fields 14 and 15 of proc(5), the 12th and 13th after the command name.
  return ((Number(fields[11]) + Number(fields[12])) * 1000) / clockTicks;
}

/** The server's resident memory by kind of mapping, in MiB. */
function mappingsMiB(): Record<string, number> {
  const kinds: Record<string, number> = {
    executableText: 0,
    executableData: 0,
    executableReadOnly: 0,
    anonymous: 0,
    brkHeap: 0,
    jitCode: 0,
    libraries: 0,
    other: 0,
  };
  const exe = readFileSync(`/proc/${pid}/cmdline`, 'utf8').split('\0')[0]?.split('/').pop() ?? '';
  let kind = 'other';
  for (const line of readFileSync(`/proc/${pid}/smaps`, 'utf8').split('\n')) {
    const mapping = /^[0-9a-f]+-[0-9a-f]+ (\S+) \S+ \S+ \S+\s*(.*)$/.exec(line);
    if (mapping) {
      const [, perms = '', mapped = ''] = mapping;
      // A file replaced while the server runs maps as "<path> (deleted)".
      const path = mapped.replace(/ \(deleted\)$/, '');
      const ownFile = path !== '' && path.split('/').pop() === exe;
      if (ownFile && perms.startsWith('r-x')) kind = 'executableText';
      else if (ownFile && perms.startsWith('rw')) kind = 'executableData';
      else if (ownFile) kind = 'executableReadOnly';
      else if (path === '[heap]') kind = 'brkHeap';
      else if (path === '' && perms.startsWith('rwx')) kind = 'jitCode';
      else if (path === '' && perms.startsWith('rw')) kind = 'anonymous';
      else if (path.startsWith('/')) kind = 'libraries';
      else kind = 'other';
    } else if (line.startsWith('Rss:')) {
      kinds[kind] = (kinds[kind] ?? 0) + Number(line.split(/\s+/)[1]) / 1024;
    }
  }
  return kinds;
}

/**
 * The server's heap capacity and the memory its cells hold outside the heap
 * (string buffers among it), in MiB, from heap-preload.ts, when HEAP_OUT is set.
 */
async function heapMiB(): Promise<{ capacity: number; extra: number } | undefined> {
  const out = process.env['HEAP_OUT'];
  if (!out) return undefined;
  const file = `${out}.live.json`;
  rmSync(file, { force: true });
  process.kill(pid, 'SIGWINCH');
  for (let i = 0; i < 50 && !existsSync(file); i++) await Bun.sleep(20);
  await Bun.sleep(20);
  const stats = JSON.parse(readFileSync(file, 'utf8'));
  return { capacity: stats.heapCapacity / 1024 / 1024, extra: stats.extraMemorySize / 1024 / 1024 };
}

let sent = 0;
let ok = 0;
let failed = 0;
let counting = false;
let stopped = false;

async function connection(): Promise<void> {
  while (!stopped) {
    sent++;
    // No Accept header, as the benchmark's wrk scripts send none. wrk sends no
    // Accept-Encoding either, so the server sends HTML uncompressed: fetch would
    // add one, so `identity` asks for no compression.
    const headers: Record<string, string> = { 'User-Agent': userAgent, 'Accept-Encoding': 'identity' };
    if (users > 0) headers['Cookie'] = `uid=${(sent % users) + 1}`;
    try {
      const response = await fetch(url, { headers });
      await response.arrayBuffer();
      if (counting) response.status === 200 ? ok++ : failed++;
    } catch {
      if (counting) failed++;
    }
  }
}

const round = (value: number) => Math.round(value * 10) / 10;
const meanOf = (values: number[]) => values.reduce((sum, value) => sum + value, 0) / values.length;

// One request alone first, as the benchmark sends before its warm-up.
await (
  await fetch(url, { headers: { 'User-Agent': userAgent, 'Accept-Encoding': 'identity', Cookie: 'uid=1' } })
).arrayBuffer();
const running = Array.from({ length: connections }, connection);
await Bun.sleep(warmupS * 1000);

const samples: number[] = [];
const rssStart = rssMiB();
counting = true;
const cpuStart = cpuMs();
const start = performance.now();
const sampler = setInterval(() => samples.push(rssMiB()), 100);
// One reading of the mappings and the heap every 2 s of the window, from 1 s on.
const readings: { mappings: Record<string, number>; heap: { capacity: number; extra: number } | undefined }[] = [];
const end = start + measureS * 1000;
await Bun.sleep(1000);
while (performance.now() < end - 500) {
  const next = performance.now() + 2000;
  readings.push({ mappings: mappingsMiB(), heap: await heapMiB() });
  await Bun.sleep(Math.max(0, Math.min(next, end) - performance.now()));
}
await Bun.sleep(Math.max(0, end - performance.now()));
clearInterval(sampler);
counting = false;
if (samples.length === 0) throw new Error('no RSS sample in the window: MEASURE_S must be at least 0.2');
if (ok === 0) throw new Error(`no answer with status 200 in the window (${failed} failed)`);
const seconds = (performance.now() - start) / 1000;
const cpu = cpuMs() - cpuStart;
stopped = true;
await Promise.all(running);

process.stdout.write(
  JSON.stringify({
    url,
    rps: Math.round(ok / seconds),
    ok,
    failed,
    cpuPerRequestUs: round((cpu * 1000) / ok),
    rssStartMiB: round(rssStart),
    rssPeakMiB: round(Math.max(...samples)),
    rssMeanMiB: round(samples.reduce((sum, value) => sum + value, 0) / samples.length),
    rssEndMiB: round(samples.at(-1) ?? 0),
    readings: readings.length,
    mappingsMiB: Object.fromEntries(
      Object.keys(readings[0]?.mappings ?? {}).map((kind) => [
        kind,
        round(meanOf(readings.map((r) => r.mappings[kind] ?? 0))),
      ]),
    ),
    heapCapacityMiB:
      readings[0]?.heap === undefined ? undefined : round(meanOf(readings.map((r) => r.heap?.capacity ?? 0))),
    heapExtraMiB: readings[0]?.heap === undefined ? undefined : round(meanOf(readings.map((r) => r.heap?.extra ?? 0))),
  }) + '\n',
);
