import { afterEach, describe, expect, it } from 'bun:test';
import { api } from '../../src/api';
import { endpoint } from '../../src/api/route/endpoint';
import { application } from '../../src/application';
import type { HttpRequestContext } from '../../src/http/http-context.type';
import { HttpPlugin, http } from '../../src/http/http.plugin';
import { RouteController } from '../../src/http/route.controller';
import type { ServerOptions } from '../../src/http/server.config';

type BunHandler = (req: Request, server: unknown) => Response | Promise<Response>;

/** Starts a server with `options` and two endpoints, GET /tasks and GET /ping, and keeps the routes table it handed Bun. */
async function serve(options: ServerOptions) {
  const prototype = HttpPlugin.prototype as unknown as { buildNativeRoutes: (...args: unknown[]) => unknown };
  const build = prototype.buildNativeRoutes;
  let routes: Record<string, Record<string, BunHandler>> = {};
  prototype.buildNativeRoutes = function (this: unknown, ...args: unknown[]) {
    const built = build.apply(this, args) as typeof routes | undefined;
    routes = built ?? {};
    return built;
  };
  const plugin = http({ port: 0, ...options });
  const tasks = api({ autoScan: false })
    .register('/tasks', { GET: endpoint().handle(() => ({ id: 1 })) }, 'GET')
    .register('/ping', { GET: endpoint().handle(() => 'pong') }, 'GET');
  const app = application().use(plugin).use(tasks);
  try {
    await app.start();
  } finally {
    prototype.buildNativeRoutes = build;
  }
  const server = plugin.getServer();
  return {
    app,
    base: `http://localhost:${server?.port}`,
    /** Calls the handler Bun runs for GET `path`, as Bun would, and counts the reads of the request's headers. */
    async call(path: string, accept: string): Promise<{ res: Response; headerReads: number }> {
      const req = new Request(`http://localhost:${server?.port}${path}`, { headers: { Accept: accept } });
      const headers = req.headers;
      let headerReads = 0;
      Object.defineProperty(req, 'headers', {
        get() {
          headerReads++;
          return headers;
        },
      });
      const handler = routes[path]?.['GET'];
      if (!handler) throw new Error(`no native route GET ${path}`);
      const res = await handler(req, server);
      return { res, headerReads };
    },
  };
}

describe('the contentNegotiation option', () => {
  let stop: (() => Promise<void>) | undefined;
  afterEach(async () => {
    await stop?.();
    stop = undefined;
  });

  it('answers in the format the Accept header asks for by default', async () => {
    const served = await serve({});
    stop = () => served.app.stop();
    const res = await fetch(`${served.base}/tasks`, { headers: { Accept: 'application/yaml' } });
    expect(res.status).toBe(200);
    expect(res.headers.get('Content-Type')).toContain('yaml');
  });

  it('answers JSON whatever the Accept header asks, when off', async () => {
    const served = await serve({ contentNegotiation: false });
    stop = () => served.app.stop();
    for (const accept of ['application/yaml', 'text/html', 'image/png']) {
      const res = await fetch(`${served.base}/tasks`, { headers: { Accept: accept } });
      expect(res.status).toBe(200);
      expect(res.headers.get('Content-Type')).toContain('application/json');
      expect(await res.json()).toEqual({ id: 1 });
    }
  });

  it('reads no request header for a JSON answer, when off', async () => {
    const served = await serve({ contentNegotiation: false, secure: false });
    stop = () => served.app.stop();
    const { res, headerReads } = await served.call('/tasks', 'application/yaml');
    expect(res.status).toBe(200);
    expect(await res.json()).toEqual({ id: 1 });
    expect(headerReads).toBe(0);
  });

  it('reads no request header to match a route that answers any Accept, by default', async () => {
    const served = await serve({ secure: false });
    stop = () => served.app.stop();
    const { res, headerReads } = await served.call('/ping', 'image/png');
    expect(res.status).toBe(200);
    expect(await res.text()).toBe('pong');
    expect(headerReads).toBe(0);
  });

  it('matches a route whatever the Accept header asks, when off', () => {
    const context = (accept: string) =>
      ({ method: 'GET', path: () => '/page', headers: new Headers({ Accept: accept }) }) as HttpRequestContext;
    const controller = new RouteController();
    controller.route('GET', '/page', (() => undefined) as never, { accept: ['text/html'] });
    expect(controller.find(context('application/json'))).toHaveLength(0);
    controller.contentNegotiation = false;
    expect(controller.find(context('application/json'))).toHaveLength(1);
  });
});
