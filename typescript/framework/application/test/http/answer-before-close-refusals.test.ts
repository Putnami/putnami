import { afterEach, describe, expect, it } from 'bun:test';
import { connect } from 'node:net';
import { Stream } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { api, endpoint } from '../../src/api';
import { Binary, BinaryStream } from '../../src/api/route/binary';
import { type Application, application } from '../../src/application';
import { MAX_GRPC_MESSAGE_BYTES } from '../../src/grpc/grpc-protocol';
import { grpc } from '../../src/grpc/grpc.plugin';
import { CLOSE_LINGER_MS } from '../../src/http/answer-before-close';
import { http } from '../../src/http/http.plugin';
import { HttpResponse } from '../../src/http/http-response';
import { proto } from '../../src/proto';

// The refusals a validator or gRPC answers before it read the whole body. Each
// one stops reading without cancelling the native body, so the server reads its
// rest before it answers a request that closes its connection, and its close
// sends no reset (answer-before-close.ts). Linux delivers an answer a reset
// follows; macOS drops it. So each site is checked twice: 20 closing requests in
// a row read their full answer, and a body the client does not finish keeps the
// answer for the 500 ms the server reads it, which a cancelled body would not.

/** The body every closing request carries: 1 MiB. */
const MIB = 1_048_576;

interface ClosingRequest {
  /** Bytes of body the request announces. */
  readonly size: number;
  /** Frames the body chunked, with no `Content-Length`. */
  readonly chunked?: boolean;
  /** Sends `size` bytes and leaves the body unfinished: no more of its length, no last chunk. */
  readonly unfinished?: boolean;
  readonly headers?: Readonly<Record<string, string>>;
}

/**
 * Sends `POST path` with `Connection: close`; resolves with the status line the
 * client read once the server closed, followed by ` reset` when a reset came,
 * and the milliseconds until then.
 */
function closingRequest(port: number, path: string, request: ClosingRequest): Promise<{ line: string; ms: number }> {
  return new Promise((resolve) => {
    const startedAt = performance.now();
    const chunks: Buffer[] = [];
    let reset = false;
    const fields = Object.entries(request.headers ?? {})
      .map(([name, value]) => `${name}: ${value}\r\n`)
      .join('');
    const framing = request.chunked
      ? 'Transfer-Encoding: chunked'
      : `Content-Length: ${request.unfinished ? request.size + MIB : request.size}`;
    const head = `POST ${path} HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n${fields}${framing}\r\n\r\n`;
    const bytes = 'x'.repeat(request.size);
    const ending = request.unfinished ? '' : '0\r\n\r\n';
    const body = request.chunked ? `${request.size.toString(16)}\r\n${bytes}\r\n${ending}` : bytes;
    const socket = connect(port, '127.0.0.1', () => socket.write(head + body));
    socket.on('data', (chunk: Buffer) => chunks.push(chunk));
    socket.on('error', () => {
      reset = true;
    });
    socket.on('close', () => {
      const line = Buffer.concat(chunks).toString('latin1').slice(0, 12);
      resolve({ line: `${line}${reset ? ' reset' : ''}`, ms: performance.now() - startedAt });
    });
  });
}

/** The status lines 20 closing requests in a row to `path` read. */
async function twentyAnswers(port: number, path: string, request: ClosingRequest): Promise<string[]> {
  const lines: string[] = [];
  for (let round = 0; round < 20; round++) {
    // biome-ignore lint/performance/noAwaitInLoops: one connection at a time, as a client that waits for each answer
    lines.push((await closingRequest(port, path, request)).line);
  }
  return lines;
}

/** `line` 20 times. */
function twenty(line: string): string[] {
  return Array.from({ length: 20 }, () => line);
}

/** Expects the answer `status` to a closing request whose body the client leaves unfinished, after the server read it 500 ms. */
async function expectReadBeforeAnswer(port: number, path: string, request: ClosingRequest, status: string) {
  const { line, ms } = await closingRequest(port, path, { ...request, unfinished: true });
  expect(line).toBe(status);
  expect(ms).toBeGreaterThanOrEqual(CLOSE_LINGER_MS - 50);
  expect(ms).toBeLessThan(CLOSE_LINGER_MS + 1500);
}

const OCTETS = { 'Content-Type': 'application/octet-stream' } as const;
const UNARY = '/test.v1.NotesService/CreateNotes';
const CLIENT_STREAM = '/test.v1.TalliesService/ListTalliesByIdSum';
/** A unary message past the gRPC message bound by 1 MiB. */
const PAST_GRPC_BOUND = MAX_GRPC_MESSAGE_BYTES + MIB;

const FULL_ANSWER = {
  feature: 'typescript/http-services',
  requirement: 'answer-before-close',
  check: 'a-closing-request-gets-the-answer-given-before-its-body-is-read',
} as const;
const READ_BEFORE_ANSWER = {
  feature: 'typescript/http-services',
  requirement: 'answer-before-close',
  check: 'the-server-reads-an-unread-body-for-500-ms-at-most',
} as const;

describe('the answer of a closing request whose body a validator or gRPC refuses', () => {
  let app: Application | undefined;

  afterEach(async () => {
    await app?.stop();
    app = undefined;
  });

  /**
   * Starts a server with declared binary bodies under 1 KiB, a unary RPC and
   * a client stream RPC; returns its port. `/stream`, `/octets`, `/twice` and
   * `/unread` lift the server's body bound, so the validator is what refuses
   * their bodies; `/bounded` keeps the bound its declaration sets, which
   * refuses the body before the validator does.
   */
  async function started(): Promise<number> {
    const server = http({ port: 0 });
    const routes = api({ autoScan: false });
    routes.register(
      '/stream',
      endpoint()
        .maxBodySize(0)
        .body(BinaryStream({ maxBytes: 1024 }))
        .handle(async (ctx) => {
          let read = 0;
          for await (const chunk of await ctx.body()) read += chunk.byteLength;
          return { read };
        }),
      'POST',
    );
    routes.register(
      '/octets',
      endpoint()
        .maxBodySize(0)
        .body(Binary({ mediaType: 'application/octet-stream', maxBytes: 1024 }))
        .handle(async (ctx) => ({ read: (await ctx.body()).byteLength })),
      'POST',
    );
    routes.register(
      '/bounded',
      endpoint()
        .body(Binary({ mediaType: 'application/octet-stream', maxBytes: 1024 }))
        .handle(async (ctx) => ({ read: (await ctx.body()).byteLength })),
      'POST',
    );
    routes.register(
      '/twice',
      endpoint()
        .maxBodySize(0)
        .body(Binary({ mediaType: 'application/octet-stream', maxBytes: 1024 }))
        .handle(async (ctx) => {
          const first = await ctx.body().then(
            (body) => body.byteLength,
            (error: { getStatus?: () => number }) => error.getStatus?.() ?? 0,
          );
          const second = await ctx.body().then(
            (body) => body.byteLength,
            (error: { getStatus?: () => number }) => error.getStatus?.() ?? 0,
          );
          return { first, second };
        }),
      'POST',
    );
    routes.register(
      '/echo',
      endpoint()
        .maxBodySize(0)
        .body(BinaryStream({ maxBytes: 8192 }))
        .handle(async (ctx) => new HttpResponse(await ctx.body(), { headers: OCTETS })),
      'POST',
    );
    // The default bound of a BinaryStream route stands in front of the validator.
    routes.register(
      '/echo-bounded',
      endpoint()
        .body(BinaryStream({ maxBytes: 8192 }))
        .handle(async (ctx) => new HttpResponse(await ctx.body(), { headers: OCTETS })),
      'POST',
    );
    routes.register(
      '/echo-request',
      endpoint()
        .body(BinaryStream({ maxBytes: 8192 }))
        .handle((ctx) => new HttpResponse(ctx.req.body ?? undefined, { headers: OCTETS })),
      'POST',
    );
    routes.register(
      '/unread',
      endpoint()
        .maxBodySize(0)
        .body(BinaryStream({ maxBytes: 1024 }))
        .handle(() => new HttpResponse('refused', { status: 422 })),
      'POST',
    );
    routes.register(
      '/notes',
      endpoint()
        .body({ text: String })
        .returns({ size: Number })
        .handle(async (ctx) => ({ size: (await ctx.body()).text.length })),
      'POST',
    );
    routes.register(
      '/tallies/[id]/sum',
      endpoint()
        .params({ id: String })
        .body(Stream({ delta: Number }))
        .returns({ count: Number })
        .handle(async (ctx) => {
          let count = 0;
          for await (const _ of ctx.messages()) count++;
          return { count };
        }),
      'GET',
    );
    app = application()
      .use(server)
      .use(routes)
      .use(proto({ packageName: 'test.v1', output: false }))
      .use(grpc());
    await app.start();
    return server.getServer()?.port as number;
  }

  specTest(
    'a declared streamed binary body refused from its headers or as it streams keeps its answer',
    FULL_ANSWER,
    async () => {
      const port = await started();
      // 415: no content type. 413: a declared length past the bound, then a chunked body past it.
      expect(await twentyAnswers(port, '/stream', { size: MIB })).toEqual(twenty('HTTP/1.1 415'));
      expect(await twentyAnswers(port, '/stream', { size: MIB, headers: OCTETS })).toEqual(twenty('HTTP/1.1 413'));
      expect(await twentyAnswers(port, '/stream', { size: MIB, headers: OCTETS, chunked: true })).toEqual(
        twenty('HTTP/1.1 413'),
      );
    },
    60_000,
  );

  specTest(
    'the server reads the rest of a declared streamed binary body it refused',
    READ_BEFORE_ANSWER,
    async () => {
      const port = await started();
      await expectReadBeforeAnswer(port, '/stream', { size: 4096 }, 'HTTP/1.1 415');
      await expectReadBeforeAnswer(port, '/stream', { size: 4096, headers: OCTETS }, 'HTTP/1.1 413');
      await expectReadBeforeAnswer(port, '/stream', { size: 4096, headers: OCTETS, chunked: true }, 'HTTP/1.1 413');
    },
    10_000,
  );

  specTest(
    'a declared binary body refused as it streams keeps its answer',
    FULL_ANSWER,
    async () => {
      const port = await started();
      expect(await twentyAnswers(port, '/octets', { size: MIB, headers: OCTETS, chunked: true })).toEqual(
        twenty('HTTP/1.1 413'),
      );
    },
    60_000,
  );

  specTest(
    'the server reads the rest of a declared binary body it refused as it streams',
    READ_BEFORE_ANSWER,
    async () => {
      const port = await started();
      await expectReadBeforeAnswer(port, '/octets', { size: 4096, headers: OCTETS, chunked: true }, 'HTTP/1.1 413');
    },
    10_000,
  );

  specTest(
    'a unary gRPC message refused past its bound as it streams keeps its answer',
    FULL_ANSWER,
    async () => {
      const port = await started();
      // The unary bound is the gRPC message bound, 4 MiB: the body passes it by 1 MiB.
      const json = { 'Content-Type': 'application/json' };
      const lines = await twentyAnswers(port, UNARY, { size: PAST_GRPC_BOUND, headers: json, chunked: true });
      // resource_exhausted, the status of a message past its bound.
      expect(lines).toEqual(twenty('HTTP/1.1 429'));
    },
    120_000,
  );

  specTest(
    'the server reads the rest of a unary gRPC message it refused',
    READ_BEFORE_ANSWER,
    async () => {
      const port = await started();
      const { line, ms } = await closingRequest(port, UNARY, {
        size: PAST_GRPC_BOUND,
        headers: { 'Content-Type': 'application/json' },
        chunked: true,
        unfinished: true,
      });
      expect(line).toBe('HTTP/1.1 429');
      expect(ms).toBeGreaterThanOrEqual(CLOSE_LINGER_MS - 50);
      expect(ms).toBeLessThan(CLOSE_LINGER_MS + 1500);
    },
    10_000,
  );

  specTest(
    'a declared binary body the route bound refuses keeps its answer',
    FULL_ANSWER,
    async () => {
      const port = await started();
      expect(await twentyAnswers(port, '/bounded', { size: MIB, headers: OCTETS, chunked: true })).toEqual(
        twenty('HTTP/1.1 413'),
      );
      await expectReadBeforeAnswer(port, '/bounded', { size: 4096, headers: OCTETS, chunked: true }, 'HTTP/1.1 413');
    },
    60_000,
  );

  specTest(
    'the server reads the rest of a declared streamed binary body its handler did not read',
    READ_BEFORE_ANSWER,
    async () => {
      const port = await started();
      // Chunked: a declared length past the bound would be refused before the handler runs.
      const unread = { headers: OCTETS, chunked: true } as const;
      expect(await twentyAnswers(port, '/unread', { size: MIB, ...unread })).toEqual(twenty('HTTP/1.1 422'));
      await expectReadBeforeAnswer(port, '/unread', { size: 4096, ...unread }, 'HTTP/1.1 422');
    },
    60_000,
  );

  it('answers every read of a declared binary body as its first read, on a closing request too', async () => {
    const port = await started();
    for (const connection of ['close', 'keep-alive']) {
      const sent = (size: number) =>
        fetch(`http://127.0.0.1:${port}/twice`, {
          method: 'POST',
          headers: { ...OCTETS, Connection: connection },
          body: 'x'.repeat(size),
        }).then((response) => response.json());
      const sentChunked = (size: number) =>
        fetch(`http://127.0.0.1:${port}/twice`, {
          method: 'POST',
          headers: { ...OCTETS, Connection: connection },
          body: new Blob(['x'.repeat(size)]).stream(),
        }).then((response) => response.json());
      const sentInTwo = (first: number, rest: number) =>
        fetch(`http://127.0.0.1:${port}/twice`, {
          method: 'POST',
          headers: { ...OCTETS, Connection: connection },
          body: new ReadableStream<Uint8Array>({
            async start(controller) {
              controller.enqueue(new TextEncoder().encode('x'.repeat(first)));
              await Bun.sleep(100);
              controller.enqueue(new TextEncoder().encode('y'.repeat(rest)));
              controller.close();
            },
          }),
        }).then((response) => response.json());
      // A body past its bound, by its length or as it streams: both reads refuse it, neither reads its rest.
      expect(await sent(4096)).toEqual({ first: 413, second: 413 });
      expect(await sentChunked(4096)).toEqual({ first: 413, second: 413 });
      // A first chunk past the bound and a rest within it: the second read does not read that rest.
      expect(await sentInTwo(1100, 500)).toEqual({ first: 413, second: 413 });
      // A body within it: both reads give the whole body.
      expect(await sent(512)).toEqual({ first: 512, second: 512 });
    }
  });

  it('keeps a declared streamed binary body its answer echoes, on a closing request', async () => {
    const port = await started();
    for (const [path, chunked] of ['/echo', '/echo-bounded', '/echo-request'].flatMap((p) => [
      [p, false] as const,
      [p, true] as const,
    ])) {
      const { line } = await closingRequest(port, path, { size: 4000, headers: OCTETS, chunked });
      expect(`${path} ${line}`).toBe(`${path} HTTP/1.1 200`);
      const response = await fetch(`http://127.0.0.1:${port}${path}`, {
        method: 'POST',
        headers: { ...OCTETS, Connection: 'close' },
        body: chunked ? new Blob(['y'.repeat(4000)]).stream() : 'y'.repeat(4000),
      });
      expect(await response.text()).toBe('y'.repeat(4000));
    }
  });

  specTest(
    'a Connect client stream on a closing request keeps its answer',
    FULL_ANSWER,
    async () => {
      const port = await started();
      // A request that closes its connection is HTTP/1.1, which carries no client stream: the RPC answers
      // without reading the body, and the server reads that body before it closes.
      const connectStream = { 'Content-Type': 'application/connect+json', 'Connect-Protocol-Version': '1' };
      expect(await twentyAnswers(port, CLIENT_STREAM, { size: MIB, headers: connectStream })).toEqual(
        twenty('HTTP/1.1 501'),
      );
      await expectReadBeforeAnswer(port, CLIENT_STREAM, { size: 4096, headers: connectStream }, 'HTTP/1.1 501');
    },
    60_000,
  );
});
