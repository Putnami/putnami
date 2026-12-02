import { afterEach, describe, expect, it } from 'bun:test';
import { upgradeToWebSocket } from '../../src/api/api-ws.utils';
import type { WsMessageContext } from '../../src/api/ws-context.type';
import { type Application, application } from '../../src/application';
import { type HttpPlugin, http } from '../../src/http/http.plugin';
import type { HttpRequestContext } from '../../src/http/http-context.type';
import { servedByFetch } from '../../src/http/native-endpoints';
import type { RouteHandler } from '../../src/http/route.type';

/** Opens a WebSocket, sends `text`, and answers the first frame back, or `refused` when the upgrade fails. */
function echo(port: number, text: string): Promise<string> {
  return new Promise((resolve) => {
    const socket = new WebSocket(`ws://localhost:${port}/live`);
    socket.onopen = () => socket.send(text);
    socket.onmessage = (event) => {
      resolve(String(event.data));
      socket.close();
    };
    socket.onerror = () => resolve('refused');
  });
}

const echoHandler = ((ctx: WsMessageContext) => {
  ctx.ws.send(`echo ${String(ctx.message)}`);
}) as unknown as RouteHandler;

describe('WebSocket handler on demand', () => {
  let app: Application | undefined;
  let httpPlugin: HttpPlugin;

  afterEach(async () => {
    await app?.stop();
    app = undefined;
  });

  async function start(withRoute: boolean): Promise<number> {
    httpPlugin = http({ port: 0 });
    httpPlugin.get(
      '/live',
      servedByFetch((ctx: HttpRequestContext) => upgradeToWebSocket(ctx)),
    );
    if (withRoute) httpPlugin.route('MESSAGE', '/live', echoHandler);
    app = application().use(httpPlugin);
    await app.start();
    return httpPlugin.getServer()?.port as number;
  }

  it('upgrades on a server that has a WebSocket route at start', async () => {
    const port = await start(true);
    expect(await echo(port, 'hi')).toBe('echo hi');
  });

  it('refuses an upgrade with no WebSocket route, and takes one once a route is added after start', async () => {
    const port = await start(false);
    expect(await echo(port, 'hi')).toBe('refused');

    httpPlugin.route('MESSAGE', '/live', echoHandler);
    expect(await echo(port, 'hi')).toBe('echo hi');
  });

  it('takes upgrades with the webSocket option and no WebSocket route', async () => {
    httpPlugin = http({ port: 0, webSocket: {} });
    httpPlugin.get(
      '/live',
      servedByFetch((ctx: HttpRequestContext) => upgradeToWebSocket(ctx)),
    );
    app = application().use(httpPlugin);
    await app.start();
    const port = httpPlugin.getServer()?.port as number;
    // The upgrade succeeds: no MESSAGE route answers, so the socket opens and stays silent.
    const opened = await new Promise<boolean>((resolve) => {
      const socket = new WebSocket(`ws://localhost:${port}/live`);
      socket.onopen = () => {
        resolve(true);
        socket.close();
      };
      socket.onerror = () => resolve(false);
    });
    expect(opened).toBe(true);
  });
});
