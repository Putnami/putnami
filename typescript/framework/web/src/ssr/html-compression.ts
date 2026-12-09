import zlib from 'node:zlib';
import { gzipSync, type ZlibCompressionOptions } from 'bun';
import { appendVary, HttpResponse, negotiateContentEncoding, type RouteHandler } from '@putnami/application';
import { contextSlots } from '../shared/context-slots';

/** The codings a page's HTML is sent with, in the server's order of preference. */
const CODINGS = ['br', 'gzip'] as const;

/** A coding a page's HTML is sent with. */
export type HtmlCoding = (typeof CODINGS)[number];

/**
 * How hard each coding works: on a page rendered per request, the level that
 * costs the least CPU for its bytes, Brotli 2 and gzip 3; on a document the
 * server keeps, compressed once and served many times, the level past which
 * the bytes barely shrink, Brotli 9 and gzip 6. `bench/html-compression`
 * measures them.
 */
export const HTML_COMPRESSION_LEVELS = {
  perRequest: { br: 2, gzip: 3 },
  once: { br: 9, gzip: 6 },
} as const satisfies Record<string, Record<HtmlCoding, number>>;

/** A string or byte body of fewer bytes is sent as it is; a streamed body is always compressed. */
const MIN_BYTES = 1024;

/** The compressed bytes of one kept document, by coding, filled as requests ask for them. */
export type DocumentEncodings = Partial<Record<HtmlCoding, Uint8Array>>;

/**
 * Request slot: a document the server keeps, such as a pre-rendered page, and
 * the record that keeps its compressed bytes beside it. A page answer whose
 * body is that document is compressed once per coding, at the `once` levels,
 * and the bytes live as long as the document does; any other answer is
 * compressed for its request.
 */
export const HTML_DOCUMENT_ENCODINGS_CONTEXT_KEY = 'htmlDocumentEncodings';

interface KeptDocument {
  html: string;
  encodings: DocumentEncodings;
}

const encoder = new TextEncoder();

/** Compress `bytes` in one call. */
export function compressHtml(bytes: Uint8Array, coding: HtmlCoding, level: number): Uint8Array {
  if (coding === 'gzip') {
    return gzipSync(bytes as Uint8Array<ArrayBuffer>, { level: level as ZlibCompressionOptions['level'] });
  }
  return zlib.brotliCompressSync(bytes, {
    params: {
      [zlib.constants.BROTLI_PARAM_QUALITY]: level,
      [zlib.constants.BROTLI_PARAM_MODE]: zlib.constants.BROTLI_MODE_TEXT,
      [zlib.constants.BROTLI_PARAM_SIZE_HINT]: bytes.byteLength,
    },
  });
}

/** The value of header `name`, whatever the letter case it was set with. */
function header(res: HttpResponse, name: string): string | undefined {
  const lower = name.toLowerCase();
  return res.rawHeaderEntries().find(([key]) => key.toLowerCase() === lower)?.[1];
}

function isHtml(res: HttpResponse): boolean {
  const type = header(res, 'Content-Type');
  return type !== undefined && type.trimStart().toLowerCase().startsWith('text/html');
}

/**
 * The ETag of the coded representation (RFC 9110, section 8.8.3): the plain
 * one's opaque tag with the coding appended, weak. `"x"` gives `W/"x-br"`, an
 * unquoted `x` the same.
 */
export function codedEtag(etag: string, coding: HtmlCoding): string {
  const opaque = etag.trim().replace(/^W\//, '');
  const inner = opaque.startsWith('"') && opaque.endsWith('"') && opaque.length >= 2 ? opaque.slice(1, -1) : opaque;
  return `W/"${inner}-${coding}"`;
}

/** Whether `If-None-Match` names `etag`, by the weak comparison the header uses (RFC 9110, section 13.1.2). */
function noneMatch(header: string | null, etag: string): boolean {
  if (!header) return false;
  const opaque = (tag: string) => tag.trim().replace(/^W\//, '');
  const wanted = opaque(etag);
  return header.split(',').some((tag) => tag.trim() === '*' || opaque(tag) === wanted);
}

/** A 304 for the coded representation: its ETag and the headers a cache revalidates with. */
function notModified(res: HttpResponse, etag: string): HttpResponse {
  const body = res.getBodyInit();
  if (body instanceof ReadableStream) body.cancel().catch(() => {});
  const headers: [string, string][] = [['ETag', etag]];
  for (const [name, value] of res.rawHeaderEntries()) {
    const lower = name.toLowerCase();
    if (lower === 'cache-control' || lower === 'vary' || lower === 'expires') headers.push([name, value]);
  }
  return new HttpResponse(undefined, { status: 304, headers });
}

/**
 * The page answer `res` sent with the coding the request's `Accept-Encoding`
 * takes, Brotli first, then gzip, or as it is. Only an HTML answer with no
 * coding of its own is compressed: a streamed body always, a string or byte
 * body of 1 KiB or more. Every HTML answer, and every 304, varies on
 * `Accept-Encoding`. A coded answer carries the weak ETag of its coding, and a
 * GET or HEAD whose `If-None-Match` names it gets a 304 in place of a 2xx.
 */
function encodePage(
  request: { method: string; headers: Headers },
  res: HttpResponse,
  kept: KeptDocument | undefined,
): HttpResponse {
  const { headers } = request;
  const status = res.status ?? 200;
  if (status === 304) return appendVary(res, 'Accept-Encoding');
  if (status < 200 || status === 204 || !isHtml(res)) return res;
  if (header(res, 'Content-Encoding')) return res;
  const page = appendVary(res, 'Accept-Encoding');
  const coding = negotiateContentEncoding(headers.get('Accept-Encoding'), CODINGS);
  if (!coding) return page;
  const body = page.getBodyInit();
  let encoded: () => Uint8Array | ReadableStream<Uint8Array>;
  if (typeof body === 'string') {
    if (Buffer.byteLength(body) < MIN_BYTES) return page;
    const once = kept?.html === body ? kept.encodings : undefined;
    encoded = () => {
      if (!once) return compressHtml(encoder.encode(body), coding, HTML_COMPRESSION_LEVELS.perRequest[coding]);
      once[coding] ??= compressHtml(encoder.encode(body), coding, HTML_COMPRESSION_LEVELS.once[coding]);
      return once[coding];
    };
  } else if (body instanceof Uint8Array || body instanceof ArrayBuffer) {
    const plain = body instanceof Uint8Array ? body : new Uint8Array(body);
    if (plain.byteLength < MIN_BYTES) return page;
    encoded = () => compressHtml(plain, coding, HTML_COMPRESSION_LEVELS.perRequest[coding]);
  } else if (body instanceof ReadableStream) {
    encoded = () => compressedStream(body, coding, HTML_COMPRESSION_LEVELS.perRequest[coding]);
  } else {
    return page;
  }
  const etag = header(page, 'ETag');
  const coded = etag === undefined ? undefined : codedEtag(etag, coding);
  // If-None-Match decides only a GET or HEAD whose answer would be 2xx (RFC 9110, section 13.2.1).
  const conditional = status < 300 && (request.method === 'GET' || request.method === 'HEAD');
  if (conditional && coded !== undefined && noneMatch(headers.get('If-None-Match'), coded)) {
    return notModified(page, coded);
  }
  // The coded body replaces the plain one: its length and tag are its own.
  const replaced = new Set(['content-length', 'content-encoding', 'etag']);
  const entries = page.rawHeaderEntries().filter(([name]) => !replaced.has(name.toLowerCase()));
  entries.push(['Content-Encoding', coding]);
  if (coded !== undefined) entries.push(['ETag', coded]);
  return new HttpResponse(encoded() as BodyInit, {
    status: page.status,
    statusText: page.statusText,
    headers: entries,
  });
}

/**
 * A page route handler whose HTML answers are compressed for a request that
 * accepts it. A document the server keeps, which the handler publishes under
 * {@link HTML_DOCUMENT_ENCODINGS_CONTEXT_KEY}, is compressed once per coding;
 * any other answer is compressed for its request at the levels that cost the
 * least CPU, a streamed one as it streams (see {@link compressedStream}).
 */
export function compressingPage(handler: RouteHandler): RouteHandler {
  return async (ctx) => {
    const result = await handler(ctx);
    if (!(result instanceof HttpResponse)) return result;
    const kept = contextSlots(ctx)[HTML_DOCUMENT_ENCODINGS_CONTEXT_KEY] as KeptDocument | undefined;
    return encodePage({ method: ctx.method ?? ctx.req.method, headers: ctx.headers }, result, kept);
  };
}

type StreamEncoder = zlib.BrotliCompress | zlib.Gzip;

function streamEncoder(coding: HtmlCoding, level: number): StreamEncoder {
  if (coding === 'gzip') return zlib.createGzip({ level });
  return zlib.createBrotliCompress({
    params: {
      [zlib.constants.BROTLI_PARAM_QUALITY]: level,
      [zlib.constants.BROTLI_PARAM_MODE]: zlib.constants.BROTLI_MODE_TEXT,
    },
  });
}

function concat(parts: readonly Uint8Array[]): Uint8Array {
  if (parts.length === 1) return parts[0] as Uint8Array;
  let length = 0;
  for (const part of parts) length += part.byteLength;
  const out = new Uint8Array(length);
  let offset = 0;
  for (const part of parts) {
    out.set(part, offset);
    offset += part.byteLength;
  }
  return out;
}

function toBytes(chunk: unknown): Uint8Array {
  if (typeof chunk === 'string') return encoder.encode(chunk);
  if (chunk instanceof Uint8Array) return chunk;
  if (chunk instanceof ArrayBuffer) return new Uint8Array(chunk);
  if (ArrayBuffer.isView(chunk)) return new Uint8Array(chunk.buffer, chunk.byteOffset, chunk.byteLength);
  throw new TypeError('a page stream chunk is neither a string nor bytes');
}

/**
 * A streaming encoder that collects what it writes: each batch is written and
 * flushed, so the client decodes everything sent so far, or written and ended
 * for the last one. The flush callback can run before the last `data` events
 * of its flush: a batch is taken on the next turn of the event loop, after them.
 */
class BatchEncoder {
  private readonly stream: StreamEncoder;
  private readonly output: Uint8Array[] = [];
  private failure: unknown;

  constructor(
    private readonly coding: HtmlCoding,
    level: number,
  ) {
    this.stream = streamEncoder(coding, level);
    this.stream.on('data', (data: Uint8Array) => this.output.push(data));
    this.stream.on('error', (error: unknown) => {
      this.failure ??= error;
    });
  }

  encode(input: Uint8Array, last: boolean): Promise<Uint8Array> {
    return new Promise((resolve, reject) => {
      const take = () => {
        if (this.failure !== undefined) reject(this.failure);
        else resolve(concat(this.output.splice(0)));
      };
      if (last) {
        this.stream.once('end', take);
        this.stream.once('error', reject);
        this.stream.end(input);
        return;
      }
      this.stream.write(input);
      const flush = this.coding === 'br' ? zlib.constants.BROTLI_OPERATION_FLUSH : zlib.constants.Z_SYNC_FLUSH;
      this.stream.flush(flush, () => setImmediate(take));
    });
  }

  destroy(): void {
    this.stream.destroy();
  }
}

const TURN = Symbol('turn');

/**
 * `source` compressed as it streams. Each pull reads what the source produces
 * in one turn of the event loop, a batch: a document whose every chunk comes
 * in its first batch, as a page without a pending boundary's does, is
 * compressed in one call, the cheapest; a longer one goes through a streaming
 * encoder flushed after each batch, so a boundary that resolves later reaches
 * the client as soon as it is rendered. Cancelling the compressed stream
 * cancels the source; a source that fails fails it; either way the encoder is
 * released.
 */
export function compressedStream(
  source: ReadableStream,
  coding: HtmlCoding,
  level: number,
): ReadableStream<Uint8Array> {
  const reader = source.getReader();
  let pending: ReturnType<typeof reader.read> | undefined;
  let batches: BatchEncoder | undefined;
  let cancelled = false;

  const readBatch = async (): Promise<{ chunks: Uint8Array[]; done: boolean }> => {
    const chunks: Uint8Array[] = [];
    const first = await (pending ?? reader.read());
    pending = undefined;
    if (first.done) return { chunks, done: true };
    chunks.push(toBytes(first.value));
    const turn = new Promise<typeof TURN>((resolve) => setImmediate(() => resolve(TURN)));
    for (;;) {
      const next = reader.read();
      const read = await Promise.race([next, turn]);
      if (read === TURN) {
        pending = next;
        return { chunks, done: false };
      }
      if (read.done) return { chunks, done: true };
      chunks.push(toBytes(read.value));
    }
  };

  return new ReadableStream<Uint8Array>(
    {
      async pull(controller) {
        if (cancelled) return;
        try {
          const { chunks, done } = await readBatch();
          if (cancelled) return;
          const input = concat(chunks);
          if (!batches && done) {
            controller.enqueue(compressHtml(input, coding, level));
            controller.close();
            return;
          }
          batches ??= new BatchEncoder(coding, level);
          const output = await batches.encode(input, done);
          if (cancelled) return;
          if (output.byteLength > 0) controller.enqueue(output);
          if (done) controller.close();
        } catch (error) {
          batches?.destroy();
          // A chunk the source sent that is not text ends its stream too.
          reader.cancel(error).catch(() => {});
          throw error;
        }
      },
      async cancel(reason) {
        cancelled = true;
        batches?.destroy();
        pending?.catch(() => {});
        await reader.cancel(reason);
      },
    },
    { highWaterMark: 0 },
  );
}
