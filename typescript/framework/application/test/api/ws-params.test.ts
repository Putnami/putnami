import { afterEach, describe, expect, it } from 'bun:test';
import { Stream, resetDefaultLogger, resetLoggerConfig } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { api } from '../../src/api/api.plugin';
import { endpoint } from '../../src/api/route/endpoint';
import { type Application, application } from '../../src/application';
import { http } from '../../src/http/http.plugin';

describe('route params over a raw WebSocket', () => {
  let app: Application | undefined;

  afterEach(async () => {
    await app?.stop();
    app = undefined;
    resetDefaultLogger();
    resetLoggerConfig();
  });

  async function serve(register: (plugin: ReturnType<typeof api>) => void) {
    const httpPlugin = http({ port: 0 });
    const plugin = api({ autoScan: false });
    register(plugin);
    app = application().use(httpPlugin).use(plugin);
    await app.start();
    return `ws://localhost:${httpPlugin.getServer()?.port}`;
  }

  /** Opens a socket and settles with the first message, or with how it ended. */
  const firstMessage = (url: string) =>
    new Promise<string>((done) => {
      const socket = new WebSocket(url);
      socket.onmessage = (event) => {
        done(String(event.data));
        socket.close();
      };
      socket.onerror = () => done('refused');
      socket.onclose = () => done('closed');
    });

  specTest(
    'a stream endpoint on a raw WebSocket reads its route params, an empty object without any',
    {
      feature: 'typescript/http-services',
      requirement: 'routing',
      check: 'a-websocket-stream-endpoint-reads-its-route-params',
    },
    async () => {
      const baseUrl = await serve((plugin) => {
        plugin.register(
          '/rooms/[room]',
          endpoint()
            .returns(Stream({ room: String }))
            .handle(async (ctx) => {
              ctx.send({ room: ctx.params['room'] ?? '' });
            }),
          'GET',
        );
        plugin.register(
          '/lobby',
          endpoint()
            .returns(Stream({ keys: Number }))
            .handle(async (ctx) => {
              ctx.send({ keys: Object.keys(ctx.params).length });
            }),
          'GET',
        );
      });

      expect(JSON.parse(await firstMessage(`${baseUrl}/rooms/42`))).toEqual({ room: '42' });
      expect(JSON.parse(await firstMessage(`${baseUrl}/lobby`))).toEqual({ keys: 0 });
    },
  );

  it('admits a connection to a stream endpoint that declares .params()', async () => {
    const baseUrl = await serve((plugin) => {
      plugin.register(
        '/rooms/[room]',
        endpoint()
          .params({ room: String })
          .returns(Stream({ room: String }))
          .handle(async (ctx) => {
            ctx.send({ room: ctx.params.room });
          }),
        'GET',
      );
    });

    expect(JSON.parse(await firstMessage(`${baseUrl}/rooms/42`))).toEqual({ room: '42' });
  });
});
