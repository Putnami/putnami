import { afterEach, describe, expect, it } from 'bun:test';
import { connect } from 'node:net';
import { specTest } from '@putnami/runtime/spectest';
import type { Application } from '../../src/application';
import { application } from '../../src/application';
import { CLOSE_LINGER_MS, namesClose } from '../../src/http/answer-before-close';
import { http } from '../../src/http/http.plugin';
import { HttpResponse } from '../../src/http/http-response';

/** An upload large enough that the server answers before it has read it: 1 MiB. */
const UPLOAD = 'x'.repeat(1_048_576);

/**
 * Sends `PATCH path` with `Connection: close` on a raw connection, and `sent` of its body announced at
 * `length` bytes, or chunked when `length` is `'chunked'`; resolves with what the client read once the
 * server closed, and whether a reset came.
 */
function closingRequest(port: number, path: string, sent: string, length: number | 'chunked' = sent.length) {
  return new Promise<{ received: string; reset: boolean; ms: number }>((resolve) => {
    const startedAt = performance.now();
    const chunks: Buffer[] = [];
    let reset = false;
    const framing = length === 'chunked' ? 'Transfer-Encoding: chunked' : `Content-Length: ${length}`;
    const head = `PATCH ${path} HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n${framing}\r\n\r\n`;
    const body = length === 'chunked' ? `${sent.length.toString(16)}\r\n${sent}\r\n0\r\n\r\n` : sent;
    const socket = connect(port, '127.0.0.1', () => socket.write(head + body));
    socket.on('data', (chunk: Buffer) => chunks.push(chunk));
    socket.on('error', () => {
      reset = true;
    });
    socket.on('close', () =>
      resolve({ received: Buffer.concat(chunks).toString('latin1'), reset, ms: performance.now() - startedAt }),
    );
  });
}

/** The status line of each of 20 closing requests to each of `paths`, with ` reset` when one came. */
async function answers(port: number, paths: string[], length?: 'chunked'): Promise<string[]> {
  const lines: string[] = [];
  for (let round = 0; round < 20; round++) {
    for (const path of paths) {
      // biome-ignore lint/performance/noAwaitInLoops: one connection at a time, as a client that waits for each answer
      const { received, reset } = await closingRequest(port, path, UPLOAD, length);
      lines.push(`${received.slice(0, 12)}${reset ? ' reset' : ''}`);
    }
  }
  return lines;
}

/** `lines` repeated 20 times, in order. */
function rounds(...lines: string[]): string[] {
  return Array.from({ length: 20 }, () => lines).flat();
}

describe('the answer of a request that closes its connection', () => {
  let app: Application | undefined;

  afterEach(async () => {
    await app?.stop();
    app = undefined;
  });

  /**
   * Starts a server whose upload route answers without reading its body, whose echo route answers with
   * the request's own body, and whose small route reads its body under a 1 KiB limit; returns its port.
   */
  async function started(): Promise<number> {
    const server = http({ port: 0 });
    server.patch('/upload', () => new HttpResponse('refused', { status: 422 }));
    server.patch('/echo', (ctx) => new HttpResponse(ctx.req.body ?? undefined));
    server.patch('/small', async (ctx) => ({ read: (await ctx.req.text()).length }), { maxBodySizeBytes: 1024 });
    // A handler that stops at the limit and answers with no body: the body it left is still read.
    server.patch(
      '/quiet',
      async (ctx) => {
        await ctx.req.text().catch(() => '');
        return new HttpResponse(undefined, { status: 204 });
      },
      { maxBodySizeBytes: 1024 },
    );
    app = application().use(server);
    await app.start();
    return server.getServer()?.port as number;
  }

  specTest(
    'a request that closes its connection gets the answer the server gives before it reads the body',
    {
      feature: 'typescript/http-services',
      requirement: 'answer-before-close',
      check: 'a-closing-request-gets-the-answer-given-before-its-body-is-read',
    },
    async () => {
      const port = await started();
      // A route Bun's table serves, and a path only the pipeline answers.
      expect(await answers(port, ['/upload', '/nowhere'])).toEqual(rounds('HTTP/1.1 422', 'HTTP/1.1 404'));
      // A chunked body the server bounds: unread, refused past its limit, and stopped there under an answer with no body.
      expect(await answers(port, ['/upload', '/small', '/quiet'], 'chunked')).toEqual(
        rounds('HTTP/1.1 422', 'HTTP/1.1 413', 'HTTP/1.1 204'),
      );
    },
    60_000,
  );

  specTest(
    'the server reads the rest of an unread body for 500 ms at most',
    {
      feature: 'typescript/http-services',
      requirement: 'answer-before-close',
      check: 'the-server-reads-an-unread-body-for-500-ms-at-most',
    },
    async () => {
      const port = await started();
      // The client announces 1 MiB and sends 1 KiB: the server answers once the 500 ms passed.
      const { received, ms } = await closingRequest(port, '/upload', 'x'.repeat(1024), UPLOAD.length);
      expect(received.slice(0, 12)).toBe('HTTP/1.1 422');
      expect(ms).toBeGreaterThanOrEqual(CLOSE_LINGER_MS - 50);
      expect(ms).toBeLessThan(CLOSE_LINGER_MS + 1500);
    },
    10_000,
  );

  it('keeps the body of an answer that carries the request body', async () => {
    const port = await started();
    const { received } = await closingRequest(port, '/echo', 'hello');
    expect(received.startsWith('HTTP/1.1 200')).toBe(true);
    expect(received.slice(received.indexOf('\r\n\r\n') + 4)).toContain('hello');
  });

  it('reads the close option of a Connection field, in any case, among others', () => {
    expect(namesClose('close')).toBe(true);
    expect(namesClose('Keep-Alive, Close')).toBe(true);
    expect(namesClose(' CLOSE ')).toBe(true);
    expect(namesClose('keep-alive')).toBe(false);
    expect(namesClose('closed')).toBe(false);
    expect(namesClose('')).toBe(false);
    expect(namesClose(null)).toBe(false);
  });
});
