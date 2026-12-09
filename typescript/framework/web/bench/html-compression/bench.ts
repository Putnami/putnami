/**
 * What compressing page HTML costs per page size, coding and level.
 *
 * Run:  bun run bench/html-compression/bench.ts        (from typescript/framework/web)
 *
 * Times `compressHtml`, the one call a rendered page whose document comes in
 * one batch takes, and what `compressedStream` adds to draining a one-chunk document, on table
 * pages from a few hundred bytes to 140 KB. It prints, per row, the
 * compressed bytes and the process CPU time of one compression. No server, no
 * network: the numbers compare between rows and between two runs on one host.
 * No test, build or CI run executes it (see README.md).
 */

import {
  compressedStream,
  compressHtml,
  HTML_COMPRESSION_LEVELS,
  type HtmlCoding,
} from '../../src/ssr/html-compression';

const row = (i: number) =>
  `<tr><td>${i}</td><td>Item number ${i}</td><td>${(i * 37) % 1000}.${i % 100}</td><td class="status-${i % 3}">active</td></tr>`;

/** A table page with `rows` rows and their hydration data, as a page that hydrates sends it. */
function tablePage(rows: number): Uint8Array {
  const items = Array.from({ length: rows }, (_, i) => ({ id: i, name: `Item number ${i}`, price: (i * 37) % 1000 }));
  const html =
    '<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><title>Table</title>' +
    '<script type="module" src="/react/hydrate.main.js"></script></head><body><div id="root"><main><h1>Table</h1>' +
    `<table>${Array.from({ length: rows }, (_, i) => row(i)).join('')}</table></main></div>` +
    `<script>window.__DATA__=${JSON.stringify(items)}</script></body></html>`;
  return new TextEncoder().encode(html);
}

/** The process CPU time one call of `fn` takes on average, in µs: a stream's wait for the next turn costs none. */
async function cpuMicros(ms: number, fn: () => unknown): Promise<number> {
  for (let i = 0; i < 20; i++) await fn();
  let runs = 0;
  const start = Bun.nanoseconds();
  const cpu = process.cpuUsage();
  while (Bun.nanoseconds() - start < ms * 1e6) {
    await fn();
    runs++;
  }
  const used = process.cpuUsage(cpu);
  return (used.user + used.system) / runs;
}

/** A document stream whose one chunk is `bytes`, as a page without a pending boundary streams. */
function oneChunk(bytes: Uint8Array): ReadableStream<Uint8Array> {
  return new ReadableStream({
    start(controller) {
      controller.enqueue(bytes);
      controller.close();
    },
  });
}

async function drain(stream: ReadableStream<Uint8Array>): Promise<void> {
  const reader = stream.getReader();
  while (!(await reader.read()).done) {}
}

const log = (line: string) => process.stdout.write(`${line}\n`);

const pages: [string, number][] = [
  ['minimal page', 0],
  ['100-row table', 100],
  ['300-row table', 300],
  ['1000-row table', 1000],
];
const rows: [string, HtmlCoding, number][] = [
  ['per request', 'br', HTML_COMPRESSION_LEVELS.perRequest.br],
  ['per request', 'gzip', HTML_COMPRESSION_LEVELS.perRequest.gzip],
  ['once', 'br', HTML_COMPRESSION_LEVELS.once.br],
  ['once', 'gzip', HTML_COMPRESSION_LEVELS.once.gzip],
];

log(`Bun ${Bun.version}`);
log('page            bytes    when         coding level  compressed   one call  as a stream');
for (const [name, size] of pages) {
  const bytes = tablePage(size);
  for (const [when, coding, level] of rows) {
    const compressed = compressHtml(bytes, coding, level).byteLength;
    const call = await cpuMicros(400, () => compressHtml(bytes, coding, level));
    // The stream column is what compressing adds to draining the same one-chunk document stream.
    const stream =
      when === 'per request'
        ? (await cpuMicros(400, () => drain(compressedStream(oneChunk(bytes), coding, level)))) -
          (await cpuMicros(400, () => drain(oneChunk(bytes))))
        : undefined;
    log(
      `${name.padEnd(15)} ${String(bytes.byteLength).padStart(6)}   ${when.padEnd(12)} ${coding.padEnd(6)} ${String(level).padStart(5)}` +
        `  ${String(compressed).padStart(10)}  ${call.toFixed(1).padStart(7)} µs  ${stream === undefined ? '' : `${stream.toFixed(1).padStart(7)} µs`}`,
    );
  }
}
