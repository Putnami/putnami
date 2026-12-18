import { afterEach, describe, expect } from 'bun:test';
import { connect, type Socket } from 'node:net';
import { specTest } from '@putnami/runtime/spectest';
import type { Application } from '../../src/application';
import { application } from '../../src/application';
import type { HttpPlugin } from '../../src/http/http.plugin';
import { http } from '../../src/http/http.plugin';
import type { HttpRequestContext } from '../../src/http/http-context.type';
import { HttpResponse } from '../../src/http/http-response';

/** An upload large enough that the server answers before it has read it: 1 MiB, sent in 64 KiB chunks. */
const UPLOAD = new Uint8Array(1_048_576).fill(120);

/** {@link UPLOAD} as a request body streamed from a ReadableStream. */
function streamedUpload(): ReadableStream<Uint8Array> {
  return new ReadableStream({
    start(controller) {
      for (let at = 0; at < UPLOAD.length; at += 65_536) controller.enqueue(UPLOAD.subarray(at, at + 65_536));
      controller.close();
    },
  });
}

/** A raw connection to `port`: what it received so far, and when it closed. */
async function rawConnection(port: number) {
  const socket: Socket = connect(port, '127.0.0.1');
  await new Promise((resolve) => socket.once('connect', resolve));
  const state = { received: '' };
  socket.on('data', (chunk: Buffer) => {
    state.received += chunk.toString('latin1');
  });
  socket.on('error', () => {});
  const closed = new Promise<void>((resolve) => socket.on('close', () => resolve()));
  /** Waits until `count` answers have arrived. */
  const answers = async (count: number) => {
    while ((state.received.match(/HTTP\/1\.1 \d+/g) ?? []).length < count) await Bun.sleep(2);
  };
  return { socket, state, closed, answers };
}

/**
 * Sends, on `connection`, a request then an upload of {@link UPLOAD} with its `Content-Length`, which the
 * server answers before it has read it. Bun keeps that connection open with nothing in flight on it, and
 * its `server.stop(false)` waits for it.
 */
async function stallTheConnection(connection: Awaited<ReturnType<typeof rawConnection>>, path: string) {
  connection.socket.write(`GET ${path} HTTP/1.1\r\nHost: localhost\r\n\r\n`);
  await connection.answers(1);
  connection.socket.write(`PATCH /upload HTTP/1.1\r\nHost: localhost\r\nContent-Length: ${UPLOAD.length}\r\n\r\n`);
  connection.socket.write(UPLOAD);
  await connection.answers(2);
  expect(connection.state.received.match(/HTTP\/1\.1 \d+/g)).toEqual(['HTTP/1.1 200', 'HTTP/1.1 422']);
}

describe('graceful stop', () => {
  let app: Application | undefined;

  afterEach(async () => {
    await app?.stop();
    app = undefined;
  });

  /** Starts a server with an upload route that answers without reading its body, a plain route and `extra`'s. */
  async function started(extra?: (server: HttpPlugin) => void) {
    const server = http({ port: 0 });
    // The client port of each request: requests on one connection share it.
    const ports: number[] = [];
    const record = (ctx: HttpRequestContext) => {
      ports.push((server.getServer()?.requestIP(ctx.req) as { port: number } | null)?.port ?? 0);
    };
    server.patch('/upload', (ctx) => {
      record(ctx);
      return new HttpResponse('refused', { status: 422 });
    });
    server.get('/plain', (ctx) => {
      record(ctx);
      return new HttpResponse('plain');
    });
    extra?.(server);
    app = application().use(server);
    await app.start();
    const port = server.getServer()?.port as number;
    return { server, port, base: `http://localhost:${port}`, ports };
  }

  specTest(
    'a graceful stop returns once no request is in flight',
    {
      feature: 'typescript/http-services',
      requirement: 'graceful-stop',
      check: 'a-graceful-stop-returns-once-no-request-is-in-flight',
    },
    async () => {
      const { server, port, base, ports } = await started();
      // A streamed upload answered before the server read it, after a request on the same kept-alive
      // connection: Bun closes that connection.
      const plain = await fetch(`${base}/plain`);
      expect({ status: plain.status, body: await plain.text() }).toEqual({ status: 200, body: 'plain' });
      const refused = await fetch(`${base}/upload`, { method: 'PATCH', body: streamedUpload() });
      expect({ status: refused.status, body: await refused.text() }).toEqual({ status: 422, body: 'refused' });
      expect(ports).toHaveLength(2);
      expect(ports[1]).toBe(ports[0] as number);
      // An upload sent whole, answered before the server read it, after a request on the same connection.
      const connection = await rawConnection(port);
      await stallTheConnection(connection, '/plain');
      expect(server.getServer()?.pendingRequests).toBe(0);

      const begun = performance.now();
      await app?.stop();
      app = undefined;
      // Far under the 8 s drain deadline a waited-out connection would take.
      expect(performance.now() - begun).toBeLessThan(500);
      await connection.closed;
    },
    15_000,
  );

  specTest(
    'a request whose head completes as the stop begins is served',
    {
      feature: 'typescript/http-services',
      requirement: 'graceful-stop',
      check: 'a-request-whose-head-completes-as-the-stop-begins-is-served',
    },
    async () => {
      const { server, port } = await started();
      const connection = await rawConnection(port);
      // One request answered, then the head of a second one on the same connection, in two parts.
      connection.socket.write('GET /plain HTTP/1.1\r\nHost: localhost\r\n\r\n');
      await connection.answers(1);
      connection.socket.write('GET /plain HTTP/1.1\r\nHost: localhost\r\n');
      // One event-loop turn lets the server read the first part before the stop begins; 20 ms is margin,
      // and waiting longer only helps.
      await Bun.sleep(20);
      // The rest of the head is sent the moment the stop begins, when the server stops accepting
      // connections and before it starts measuring the quiet window: synchronized with the stop
      // itself, not with a timer a loaded machine can delay past the window.
      const bun = server.getServer();
      if (!bun) throw new Error('the server is not running');
      const stop = bun.stop.bind(bun);
      bun.stop = (closeActiveConnections?: boolean) => {
        const stopped = stop(closeActiveConnections);
        if (!closeActiveConnections) connection.socket.write('\r\n');
        return stopped;
      };
      await app?.stop();
      app = undefined;
      await Promise.race([connection.closed, Bun.sleep(500)]);
      connection.socket.destroy();
      expect(connection.state.received.match(/HTTP\/1\.1 200/g)).toHaveLength(2);
    },
  );

  specTest(
    'a request past the quiet window is closed before its handler runs',
    {
      feature: 'typescript/http-services',
      requirement: 'graceful-stop',
      check: 'a-request-past-the-quiet-window-is-closed-before-its-handler-runs',
    },
    async () => {
      let entered = false;
      const { port } = await started((server) => {
        // Deferred work keeps the stop waiting once the connections are closed.
        server.get('/defer', (ctx) => {
          ctx.defer(() => Bun.sleep(300));
          return new HttpResponse('deferred');
        });
        server.post('/orders', () => {
          entered = true;
          return new HttpResponse('created', { status: 201 });
        });
      });
      const connection = await rawConnection(port);
      await stallTheConnection(connection, '/defer');
      const stopped = app?.stop();
      app = undefined;
      // Past the quiet window, while the deferred work still runs, a request on the stalled connection.
      await Bun.sleep(100);
      connection.socket.write('POST /orders HTTP/1.1\r\nHost: localhost\r\nContent-Length: 2\r\n\r\n{}');
      await stopped;
      await Promise.race([connection.closed, Bun.sleep(500)]);
      connection.socket.destroy();
      // Closed before its handler ran: no side effect, and no answer.
      expect({ entered, answers: connection.state.received.match(/HTTP\/1\.1 \d+/g) }).toEqual({
        entered: false,
        answers: ['HTTP/1.1 200', 'HTTP/1.1 422'],
      });
    },
    15_000,
  );
});
