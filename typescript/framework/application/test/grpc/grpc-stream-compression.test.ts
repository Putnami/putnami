import { afterEach, describe, expect } from 'bun:test';
import { gunzipSync } from 'node:zlib';
import { Stream } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { api, endpoint } from '../../src/api';
import { type Application, application } from '../../src/application';
import { grpc } from '../../src/grpc/grpc.plugin';
import { http } from '../../src/http/http.plugin';
import { proto } from '../../src/proto';

const NOTE = 'n'.repeat(200);

describe('Connect server stream compression', () => {
  let app: Application | undefined;

  afterEach(async () => {
    await app?.stop();
    app = undefined;
  });

  async function start(): Promise<string> {
    const httpPlugin = http({ port: 0 });
    const apiPlugin = api({ autoScan: false });
    apiPlugin.register(
      '/notes/feed',
      {
        GET: endpoint()
          .returns(Stream({ value: String }))
          .handle((ctx) => {
            ctx.send({ value: NOTE });
          }),
      },
      'GET',
    );
    app = application()
      .use(httpPlugin)
      .use(apiPlugin)
      .use(proto({ packageName: 'test.v1', output: false }))
      .use(grpc());
    await app.start();
    return `http://localhost:${httpPlugin.getServer()?.port}/test.v1.NotesService/ListNotesFeed`;
  }

  /** The flags and the decoded text of each frame of a Connect stream body. */
  function frames(bytes: Uint8Array): { flags: number; text: string }[] {
    const view = new DataView(bytes.buffer, bytes.byteOffset);
    const out: { flags: number; text: string }[] = [];
    for (let offset = 0; offset + 5 <= bytes.length; ) {
      const flags = bytes[offset] ?? 0;
      const size = view.getUint32(offset + 1);
      const payload = bytes.slice(offset + 5, offset + 5 + size);
      out.push({ flags, text: new TextDecoder().decode(flags & 0x01 ? gunzipSync(payload) : payload) });
      offset += 5 + size;
    }
    return out;
  }

  specTest(
    'compresses each message only for a caller that accepts gzip in Connect-Accept-Encoding',
    {
      feature: 'typescript/grpc-services',
      requirement: 'transport-negotiation',
      check: 'a-connect-stream-compresses-only-for-connect-accept-encoding',
    },
    async () => {
      const url = await start();
      const request = new Uint8Array(5 + 2);
      new DataView(request.buffer).setUint32(1, 2);
      request.set(new TextEncoder().encode('{}'), 5);

      const cases: [Record<string, string>, boolean][] = [
        [{}, false],
        // Accept-Encoding speaks for the whole body, which a stream never compresses.
        [{ 'accept-encoding': 'gzip' }, false],
        [{ 'connect-accept-encoding': 'gzip' }, true],
        [{ 'connect-accept-encoding': 'gzip;q=0' }, false],
        [{ 'connect-accept-encoding': 'br, gzip' }, true],
      ];
      for (const [headers, compressed] of cases) {
        // biome-ignore lint/performance/noAwaitInLoops: each case is one call, checked before the next
        const response = await fetch(url, {
          method: 'POST',
          headers: { 'content-type': 'application/connect+json', 'connect-protocol-version': '1', ...headers },
          body: request,
          decompress: false,
        });
        const [message] = frames(new Uint8Array(await response.arrayBuffer()));
        expect([headers, response.headers.get('connect-content-encoding')]).toEqual([
          headers,
          compressed ? 'gzip' : null,
        ]);
        expect([headers, message?.flags]).toEqual([headers, compressed ? 0x01 : 0x00]);
        expect(JSON.parse(message?.text ?? '{}')).toEqual({ value: NOTE });
      }
    },
  );
});
