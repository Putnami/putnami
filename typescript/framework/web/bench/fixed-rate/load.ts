/**
 * Fixed-rate load on one page, in the shape of the `web` benchmark's
 * `fixed-rate` scenario: a warm-up with 64 requests in flight, a pause, then an
 * open loop at a fixed rate over 64 keep-alive connections.
 *
 * Run:  bun run bench/fixed-rate/load.ts <url> [rate=18] [seconds=60] [warmup=5]
 *
 * The latency of a request runs from the time it was due to the last byte of
 * its body, so a request that waits for a connection counts that wait. Requests
 * go to the connections in turn; a connection the server closed while idle is
 * opened again, and a request the server dropped mid-answer is sent once more
 * on a new one, both counted in the latency of the request and in the report's
 * `reconnections`; a request without a complete answer in 30 seconds stops the
 * client. The client reads raw sockets and decodes only the head and the
 * chunk-size lines of each answer; its own collections
 * still happen, and `gc-overlap.ts` cannot tell them from a server's quiet time.
 *
 * Environment:
 * - `SERVER_PID`: the served process; the report adds its CPU time per request
 *   over the window (from /proc, Linux only).
 * - `SERVER_LOG`: the served process's stderr; the client writes its size at
 *   the start of the window to `<SERVER_LOG>.mark`, for `gc-overlap.ts`.
 * - `LATENCIES`: a file the client writes each request's latency to, in the
 *   order the requests were due, for `gc-overlap.ts`.
 *
 * Prints one JSON line: the url, rate and seconds, the requests, p50, p90, p98,
 * p99, p99.9 and max in milliseconds, the connections reopened during the
 * window (`reconnections`), with `SERVER_PID` `cpuPerRequestUs`, and the
 * latencies as a histogram of 0.05 ms buckets, each `[upper edge, count]`.
 */

import { readFileSync } from 'node:fs';

const out = (line: string) => process.stdout.write(`${line}\n`);
const fail = (line: string) => process.stderr.write(`${line}\n`);
/** Stops the client: a run with a failed request measures nothing. */
function stop(reason: string): never {
  fail(reason);
  process.exit(1);
}

const [target, rateArg = '18', secondsArg = '60', warmupArg = '5'] = process.argv.slice(2);
if (!target) {
  fail('usage: bun run bench/fixed-rate/load.ts <url> [rate] [seconds] [warmup]');
  process.exit(2);
}
const url = new URL(target);
const rate = Number(rateArg);
const seconds = Number(secondsArg);
const warmupSeconds = Number(warmupArg);
const CONNECTIONS = 64;
const USER_AGENT = 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0 Safari/537.36';
const request = new TextEncoder().encode(
  `GET ${url.pathname}${url.search} HTTP/1.1\r\nHost: ${url.host}\r\nUser-Agent: ${USER_AGENT}\r\nAccept-Encoding: identity\r\n\r\n`,
);
const latin1 = new TextDecoder('latin1');

/** Parse state of the response a connection is reading. */
type Phase = 'head' | 'length' | 'size' | 'data' | 'data-end' | 'trailer';

interface Connection {
  socket: Bun.Socket<undefined> | undefined;
  phase: Phase;
  /** The head, or the current chunk-size or trailer line, as read so far. */
  line: string;
  /** Body bytes left: of the whole body (`length`) or of the current chunk (`data`, `data-end`). */
  remaining: number;
  done: (() => void) | undefined;
  deadline: ReturnType<typeof setTimeout> | undefined;
  /** Whether the request in flight was sent again on a new connection. */
  resent: boolean;
}

/** Connections opened again during the run, each counted in the latency of its request. */
let reconnections = 0;

/** Width of a latency histogram bucket. */
const HISTOGRAM_STEP_MS = 0.05;
/** Every request must end within this time, or the client stops. */
const REQUEST_TIMEOUT_MS = 30_000;
/** How long the client waits for the server to accept its first connection. */
const CONNECT_TIMEOUT_MS = 10_000;

function lineEnd(data: Uint8Array, from: number): number {
  for (let i = from; i < data.length; i++) if (data[i] === 10) return i;
  return -1;
}

/**
 * Feeds one read to its connection; true once the response is complete. Only
 * the head and the chunk-size lines are decoded: the body is counted.
 */
function feed(connection: Connection, data: Uint8Array): boolean {
  let at = 0;
  while (at < data.length || connection.phase === 'length') {
    switch (connection.phase) {
      case 'head': {
        const end = lineEnd(data, at);
        connection.line += latin1.decode(data.subarray(at, end < 0 ? data.length : end + 1));
        at = end < 0 ? data.length : end + 1;
        if (!connection.line.endsWith('\r\n\r\n')) break;
        if (!connection.line.startsWith('HTTP/1.1 200')) stop(`unexpected answer: ${connection.line.slice(0, 40)}`);
        const length = /\r\ncontent-length: *(\d+)/i.exec(connection.line);
        connection.phase = length ? 'length' : 'size';
        connection.remaining = length ? Number(length[1]) : 0;
        connection.line = '';
        break;
      }
      case 'length': {
        const taken = Math.min(connection.remaining, data.length - at);
        connection.remaining -= taken;
        at += taken;
        return connection.remaining === 0;
      }
      case 'size':
      case 'trailer': {
        const end = lineEnd(data, at);
        connection.line += latin1.decode(data.subarray(at, end < 0 ? data.length : end + 1));
        at = end < 0 ? data.length : end + 1;
        if (end < 0) break;
        const line = connection.line.trim();
        connection.line = '';
        if (connection.phase === 'trailer') {
          if (line === '') return true;
          break;
        }
        connection.remaining = Number.parseInt(line, 16);
        connection.phase = connection.remaining === 0 ? 'trailer' : 'data';
        break;
      }
      case 'data': {
        const taken = Math.min(connection.remaining, data.length - at);
        connection.remaining -= taken;
        at += taken;
        if (connection.remaining === 0) {
          connection.phase = 'data-end';
          connection.remaining = 2;
        }
        break;
      }
      case 'data-end': {
        const taken = Math.min(connection.remaining, data.length - at);
        connection.remaining -= taken;
        at += taken;
        if (connection.remaining === 0) connection.phase = 'size';
        break;
      }
    }
  }
  return false;
}

function settle(connection: Connection): void {
  connection.phase = 'head';
  connection.line = '';
  clearTimeout(connection.deadline);
  const done = connection.done;
  connection.done = undefined;
  done?.();
}

/** Opens the connection's socket, retrying while the server is not listening yet. */
async function connect(connection: Connection): Promise<void> {
  const giveUp = performance.now() + CONNECT_TIMEOUT_MS;
  for (;;) {
    try {
      connection.socket = await Bun.connect({
        hostname: url.hostname,
        port: Number(url.port),
        socket: {
          data(_socket, data) {
            if (feed(connection, data)) settle(connection);
          },
          close() {
            connection.socket = undefined;
            if (!connection.done) return;
            // Once per request: the GET again on a new connection, its answer read from the start.
            if (!connection.resent) {
              connection.resent = true;
              connection.phase = 'head';
              connection.line = '';
              connection.remaining = 0;
              reconnections++;
              connect(connection).then(
                () => {
                  connection.socket?.write(request);
                  connection.socket?.flush();
                },
                (error) => stop(`could not reconnect: ${error}`),
              );
              return;
            }
            stop('the server closed a connection with a request in flight');
          },
        },
      });
      return;
    } catch (error) {
      if (performance.now() > giveUp) throw error;
      await Bun.sleep(100);
    }
  }
}

const connections: Connection[] = Array.from({ length: CONNECTIONS }, () => ({
  socket: undefined,
  phase: 'head' as Phase,
  line: '',
  remaining: 0,
  done: undefined,
  deadline: undefined,
  resent: false,
}));
await Promise.all(connections.map(connect));

/** Sends the request on the connection, reopened if the server closed it while idle. */
async function send(connection: Connection): Promise<void> {
  if (!connection.socket) {
    reconnections++;
    await connect(connection).catch((error) => stop(`could not reconnect: ${error}`));
  }
  connection.resent = false;
  await new Promise<void>((resolve) => {
    connection.done = resolve;
    connection.deadline = setTimeout(() => {
      stop(`no complete answer within ${REQUEST_TIMEOUT_MS} ms`);
    }, REQUEST_TIMEOUT_MS);
    connection.socket?.write(request);
    connection.socket?.flush();
  });
}

// Warm-up: every connection in a closed loop.
const warmupEnd = performance.now() + warmupSeconds * 1000;
await Promise.all(
  connections.map(async (connection) => {
    while (performance.now() < warmupEnd) await send(connection);
  }),
);
await Bun.sleep(3000);

/** CPU time of the served process, in milliseconds (utime + stime, 100 ticks per second). */
function serverCpuMs(): number {
  const pid = process.env['SERVER_PID'];
  if (!pid) return 0;
  const fields = readFileSync(`/proc/${pid}/stat`, 'utf8').split(') ')[1]?.split(' ') ?? [];
  return (Number(fields[11]) + Number(fields[12])) * 10;
}

const serverLog = process.env['SERVER_LOG'];
if (serverLog) await Bun.write(`${serverLog}.mark`, String(Bun.file(serverLog).size));
const cpuStart = serverCpuMs();
reconnections = 0;

const total = Math.round(rate * seconds);
const interval = 1000 / rate;
const start = performance.now() + 10;
const latencies: number[] = new Array(total);
const inFlight: Promise<void>[] = [];
const free: Connection[] = [...connections];
const waiting: ((connection: Connection) => void)[] = [];

function acquire(): Promise<Connection> {
  const connection = free.shift();
  return connection ? Promise.resolve(connection) : new Promise((resolve) => waiting.push(resolve));
}

function release(connection: Connection): void {
  const next = waiting.shift();
  if (next) next(connection);
  else free.push(connection);
}

for (let i = 0; i < total; i++) {
  const due = start + i * interval;
  const wait = due - performance.now();
  // A timer fires late by up to a millisecond; the latency counts from the time due, so it includes that.
  if (wait > 0) await Bun.sleep(wait);
  const index = i;
  inFlight.push(
    acquire().then(async (connection) => {
      await send(connection);
      latencies[index] = performance.now() - due;
      release(connection);
    }),
  );
}
await Promise.all(inFlight);
const cpuMs = serverCpuMs() - cpuStart;

const latenciesPath = process.env['LATENCIES'];
if (latenciesPath) await Bun.write(latenciesPath, JSON.stringify(latencies));

const sorted = [...latencies].sort((a, b) => a - b);
const quantile = (q: number) =>
  Number(sorted[Math.min(sorted.length - 1, Math.ceil(q * sorted.length) - 1)]?.toFixed(2));
/** Latencies counted by bucket of HISTOGRAM_STEP_MS, each bucket named by its upper edge. */
const histogram = new Map<number, number>();
for (const latency of sorted) {
  const edge = Number((Math.ceil(latency / HISTOGRAM_STEP_MS) * HISTOGRAM_STEP_MS).toFixed(2));
  histogram.set(edge, (histogram.get(edge) ?? 0) + 1);
}
out(
  JSON.stringify({
    url: url.href,
    rate,
    seconds,
    requests: sorted.length,
    p50: quantile(0.5),
    p90: quantile(0.9),
    p98: quantile(0.98),
    p99: quantile(0.99),
    p999: quantile(0.999),
    max: quantile(1),
    reconnections,
    ...(process.env['SERVER_PID'] ? { cpuPerRequestUs: Math.round((cpuMs * 1000) / total) } : {}),
    histogramStepMs: HISTOGRAM_STEP_MS,
    histogram: [...histogram],
  }),
);
process.exit(0);
