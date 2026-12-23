import { afterEach, describe, expect, it } from 'bun:test';
import { Stream } from '@putnami/runtime';
import { connect } from 'node:net';
import { api } from '../../src/api/api.plugin';
import { endpoint } from '../../src/api/route/endpoint';
import { application } from '../../src/application';
import { grpc } from '../../src/grpc/grpc.plugin';
import { proto } from '../../src/proto';
import type { HttpRequestContext } from '../../src/http/http-context.type';
import { http, type HttpPlugin } from '../../src/http/http.plugin';
import { HttpResponse } from '../../src/http/http-response';
import {
  nativeEndpoints,
  patternsMayOverlap,
  type RegisteredRoute,
  servedByFetch,
} from '../../src/http/native-endpoints';
import type { RouteController } from '../../src/http/route.controller';

const endpointRoute = (method: RegisteredRoute['method'], path: string): RegisteredRoute => ({
  method,
  path,
  handler: () => ({ ok: true }),
  options: { accept: ['application/json'] },
});
const plainRoute = (method: RegisteredRoute['method'], path: string): RegisteredRoute => ({
  method,
  path,
  handler: () => ({ ok: true }),
});
const fetchRoute = (method: RegisteredRoute['method'], path: string): RegisteredRoute => ({
  method,
  path,
  handler: servedByFetch(() => ({ ok: true })),
});
const mapped = (routes: RegisteredRoute[]) => nativeEndpoints(routes).map((e) => `${e.method} ${e.bunPath}`);
/** Each mapped route, with whether another route may match a path Bun hands it. */
const shadowing = (routes: RegisteredRoute[]) =>
  nativeEndpoints(routes).map(
    (e) => `${e.method} ${e.bunPath}${e.shadowed === true ? ' always' : e.shadowed === undefined ? '' : ' maybe'}`,
  );

describe('nativeEndpoints', () => {
  it('maps a route alone at its pattern, in Bun syntax', () => {
    expect(mapped([endpointRoute('GET', '/users/[id]'), endpointRoute('POST', 'users')])).toEqual([
      'GET /users/:id',
      'POST /users',
    ]);
  });

  it('maps a plain route like an endpoint', () => {
    expect(mapped([plainRoute('GET', '/health'), endpointRoute('GET', '/items')])).toEqual([
      'GET /health',
      'GET /items',
    ]);
  });

  it('leaves out a route kept on the fetch path, and still reads its pattern', () => {
    expect(mapped([fetchRoute('GET', '/health'), endpointRoute('GET', '/items')])).toEqual(['GET /items']);
    // The route kept on fetch also matches /users/me: the JS router answers it.
    expect(shadowing([fetchRoute('GET', '/users/[id]'), endpointRoute('GET', '/users/me')])).toEqual([
      'GET /users/me always',
    ]);
  });

  it('leaves out a method Bun does not serve by name', () => {
    expect(mapped([plainRoute('OPEN', '/ws'), plainRoute('OPTIONS', '/items'), plainRoute('HEAD', '/items')])).toEqual(
      [],
    );
  });

  it('maps overlapping patterns of one method, each knowing the routes Bun ranks after it', () => {
    const routes = [
      endpointRoute('GET', '/users/[id]'),
      endpointRoute('GET', '/users/me'),
      endpointRoute('POST', '/users/me'),
      endpointRoute('GET', '/users/[id]/tasks'),
      endpointRoute('GET', '/users/[id]/[view]'),
    ];
    // Bun picks /users/me over /users/:id; /users/:id/:view may still match a path Bun hands /users/:id/tasks.
    expect(shadowing(routes)).toEqual([
      'GET /users/:id',
      'GET /users/me always',
      'GET /users/:id/tasks always',
      'GET /users/:id/:view',
      'POST /users/me',
    ]);
    const mixed = nativeEndpoints([endpointRoute('GET', '/a/[x]/c'), endpointRoute('GET', '/a/b/[y]')]);
    const [first, second] = mixed;
    // Bun hands /a/b/c to /a/b/:y; the JS router answers it with /a/[x]/c.
    expect(first?.shadowed).toBeUndefined();
    expect(typeof second?.shadowed === 'function' && second.shadowed({ y: 'c' })).toBe(true);
    expect(typeof second?.shadowed === 'function' && second.shadowed({ y: 'd' })).toBe(false);
  });

  it('keeps a pattern with two handlers on the fetch path, and the routes it overlaps defer to it', () => {
    expect(shadowing([endpointRoute('GET', '/items'), endpointRoute('GET', '/items')])).toEqual([]);
    expect(
      shadowing([endpointRoute('GET', '/items/[id]'), endpointRoute('GET', '/items/[id]'), plainRoute('GET', '/x')]),
    ).toEqual(['GET /x']);
  });

  it('maps a wildcard route, and keeps one whose prefix ends where another route has a param on fetch', () => {
    const wildcard = nativeEndpoints([plainRoute('GET', '/files/*'), plainRoute('GET', '/files/readme')]);
    expect(wildcard.map((e) => `${e.bunPath} ${e.rest === undefined ? '' : 'rest'}`)).toEqual([
      '/files/* rest',
      '/files/readme ',
    ]);
    const rest = wildcard[0]?.rest;
    expect(rest?.('/files/a/b')).toEqual({ '*': 'a/b' });
    expect(rest?.('/files/readme')).toBeUndefined();
    expect(rest?.('/files//a')).toBeUndefined();
    expect(rest?.('/other/a')).toBeUndefined();
    expect(mapped([plainRoute('GET', '/files/*'), plainRoute('GET', '/files/[name]')])).toEqual(['GET /files/:name']);
  });

  it('maps no route of a method with an optional, a suffixed or a catch-all pattern', () => {
    for (const other of ['/[...rest]', '/files/*/x', '/report.[format]', '/docs/(lang)', '/trailing/']) {
      expect(
        mapped([endpointRoute('GET', '/items'), plainRoute('GET', other), endpointRoute('PUT', '/items')]),
      ).toEqual(['PUT /items']);
    }
  });
});

describe('routes kept on the fetch path', () => {
  it('keeps an api() stream route and its WebSocket handlers out of Bun routes', async () => {
    const plugin = api({ autoScan: false });
    plugin.register(
      '/feed',
      endpoint()
        .returns(Stream({ id: String }))
        .handle(async (ctx) => {
          ctx.send({ id: 'a' });
        }),
      'GET',
    );
    plugin.register(
      '/items',
      endpoint().handle(() => ({ items: [] })),
      'GET',
    );
    const httpPlugin = http({ port: 0 });
    const app = application().use(httpPlugin).use(plugin);
    await app.start();
    try {
      const entries = (httpPlugin as unknown as { _routeEntries: RegisteredRoute[] })._routeEntries;
      expect(entries.some((e) => e.path.endsWith('/feed') && e.method === 'GET')).toBe(true);
      expect(mapped(entries)).toEqual(['GET /items']);
    } finally {
      await app.stop();
    }
  });
});

describe('gRPC and bidirectional stream routes', () => {
  it('stay on the fetch path, beside an endpoint Bun matches', async () => {
    const httpPlugin = http({ port: 0 });
    const apiPlugin = api({ autoScan: false });
    apiPlugin.register(
      '/items',
      endpoint().handle(() => ({ items: [] })),
      'GET',
    );
    apiPlugin.register(
      '/chat',
      endpoint()
        .body(Stream({ text: String }))
        .returns(Stream({ text: String }))
        .handle(async (ctx) => {
          for await (const message of ctx.messages()) ctx.send(message);
          return { text: 'bye' };
        }),
      'GET',
    );
    const app = application()
      .use(httpPlugin)
      .use(apiPlugin)
      .use(proto({ packageName: 'test.v1', output: false }))
      .use(grpc());
    await app.start();
    try {
      const entries = (httpPlugin as unknown as { _routeEntries: RegisteredRoute[] })._routeEntries;
      const posts = entries.filter((e) => e.method === 'POST').map((e) => e.path);
      expect(posts).toContain('/grpc.health.v1.Health/Check');
      expect(posts.some((path) => path.includes('ServerReflection'))).toBe(true);
      expect(posts.some((path) => path.startsWith('/test.v1.'))).toBe(true);
      expect(entries.some((e) => e.method === 'GET' && e.path.endsWith('/chat'))).toBe(true);
      expect(mapped(entries)).toEqual(['GET /items']);
    } finally {
      await app.stop();
    }
  });
});

describe('patternsMayOverlap', () => {
  it('tells whether two patterns may share a path, in either syntax', () => {
    expect(patternsMayOverlap('/files/latest', '/files/*')).toBe(true);
    expect(patternsMayOverlap('/users/[id]', '/users/:userId')).toBe(true);
    expect(patternsMayOverlap('/users/[id]', '/assets/*')).toBe(false);
    expect(patternsMayOverlap('/users/[id]', '/users')).toBe(false);
    expect(patternsMayOverlap('/users/[id]', '/[...rest]')).toBe(true);
    expect(patternsMayOverlap('/users/[id]', '/report.[format]')).toBe(true);
  });
});

describe('endpoints served through Bun routes', () => {
  let stop: (() => Promise<void>) | undefined;
  afterEach(async () => {
    await stop?.();
    stop = undefined;
  });

  /** Starts an api app and counts the requests the JS router matches. */
  async function start(configure?: (plugin: HttpPlugin) => void) {
    const httpPlugin = http({ port: 0 });
    configure?.(httpPlugin);
    const plugin = api({ autoScan: false });
    plugin.register(
      '/users/[id]',
      endpoint().handle((ctx: HttpRequestContext) => ({ id: ctx.params?.['id'], route: ctx.route })),
      'GET',
    );
    plugin.register(
      '/users',
      endpoint().handle(() => HttpResponse.json({ created: true }, { status: 201 })),
      'POST',
    );
    const app = application().use(httpPlugin).use(plugin);
    await app.start();
    stop = () => app.stop();
    const router = (httpPlugin as unknown as { router: RouteController }).router;
    const find = router.find.bind(router);
    let routed = 0;
    router.find = ((ctx: HttpRequestContext) => {
      routed++;
      return find(ctx);
    }) as RouteController['find'];
    return { base: `http://localhost:${httpPlugin.getServer()?.port}`, routed: () => routed };
  }

  it('matches an endpoint in Bun and runs the whole pipeline on it', async () => {
    const { base, routed } = await start();
    const res = await fetch(`${base}/users/42`);
    expect(res.status).toBe(200);
    expect(await res.json()).toEqual({ id: '42', route: '/users/[id]' });
    expect(res.headers.get('X-Content-Type-Options')).toBe('nosniff');
    const created = await fetch(`${base}/users`, { method: 'POST', body: '{}' });
    expect(created.status).toBe(201);
    await created.arrayBuffer();
    expect(routed()).toBe(0);
  });

  it('hands an endpoint its params decoded, whether Bun or the JS router matched it', async () => {
    const { base, routed } = await start();
    const answer = async (path: string) => ((await (await fetch(`${base}${path}`)).json()) as { id: string }).id;
    expect(await answer('/users/a%20b')).toBe('a b');
    expect(await answer('/users/a%2Fb')).toBe('a/b');
    expect(await answer('/users/%C3%A9')).toBe('é');
    expect(routed()).toBe(0);
    // An escape that does not decode stays as written, in Bun as in the JS router.
    expect(await answer('/users/%ZZ')).toBe('%ZZ');
    expect(routed()).toBe(0);
    // An escape that decodes to no UTF-8 character Bun replaces with U+FFFD and
    // the JS router keeps as written: the JS router answers that request.
    expect(await answer('/users/%FF')).toBe('%FF');
    expect(routed()).toBe(1);
    // A backslash is a slash of the URL the JS router reads: it answers that request.
    expect(await answer('/users/a%5Cb')).toBe('a\\b');
    expect(routed()).toBe(2);
  });

  it('hands a request the JS router could answer differently back to it, with the same answer', async () => {
    const { base, routed } = await start();
    const slash = await fetch(`${base}/users/42/`);
    expect(await slash.json()).toEqual({ id: '42', route: '/users/[id]' });
    expect(routed()).toBe(1);
  });

  it("answers HEAD, OPTIONS and a wrong method the origin guard lets through from Bun's table, and keeps a cross-site one and 404 on the fetch path", async () => {
    const { base, routed } = await start();
    const head = await fetch(`${base}/users/42`, { method: 'HEAD' });
    expect(head.status).toBe(200);
    expect(await head.text()).toBe('');
    const options = await fetch(`${base}/users`, { method: 'OPTIONS' });
    expect(options.status).toBe(204);
    expect(options.headers.get('Allow')).toContain('POST');
    expect(routed()).toBe(0);
    // The origin guard acts on an unsafe method: it lets a request with no Origin through, from the table.
    const notAllowed = await fetch(`${base}/users/42`, { method: 'DELETE' });
    expect(notAllowed.status).toBe(405);
    expect(notAllowed.headers.get('Allow')).toContain('GET');
    await notAllowed.arrayBuffer();
    expect(routed()).toBe(0);
    // A cross-site one keeps the fetch path, where the guard refuses it.
    const crossSite = await fetch(`${base}/users/42`, {
      method: 'DELETE',
      headers: { Origin: 'https://evil.example' },
    });
    expect(crossSite.status).toBe(403);
    await crossSite.arrayBuffer();
    const missing = await fetch(`${base}/nowhere`);
    expect(missing.status).toBe(404);
    await missing.arrayBuffer();
    expect(routed()).toBe(2);
  });

  it('maps the endpoints of a server with rewrites, and hands a rewritten request to the JS router', async () => {
    const { base, routed } = await start((plugin) =>
      plugin.rewrite((_req, path) => (path === '/users/me' ? '/users/7' : undefined)),
    );
    const res = await fetch(`${base}/users/7`);
    expect(await res.json()).toEqual({ id: '7', route: '/users/[id]' });
    const encoded = await fetch(`${base}/users/a%20b`);
    expect(await encoded.json()).toEqual({ id: 'a b', route: '/users/[id]' });
    expect(routed()).toBe(0);
    expect(await (await fetch(`${base}/users/me`)).json()).toEqual({ id: '7', route: '/users/[id]' });
    expect(routed()).toBe(1);
  });

  it('matches a plain http() route in Bun, and leaves a route kept on fetch to the JS router', async () => {
    const { base, routed } = await start((plugin) => {
      plugin.get('/hello/[name]', (ctx: HttpRequestContext) => ({ hello: ctx.params?.['name'], path: ctx.path() }));
      plugin.get(
        '/stream',
        servedByFetch(() => ({ fetched: true })),
      );
    });
    const res = await fetch(`${base}/hello/ada`);
    expect(await res.json()).toEqual({ hello: 'ada', path: 'hello/ada' });
    expect(res.headers.get('X-Content-Type-Options')).toBe('nosniff');
    expect(routed()).toBe(0);
    expect(await (await fetch(`${base}/stream`)).json()).toEqual({ fetched: true });
    expect(routed()).toBe(1);
  });

  /** Sends a raw request line, which fetch would normalize, and returns the response text. */
  function raw(base: string, target: string): Promise<string> {
    const { port } = new URL(base);
    return new Promise((resolve, reject) => {
      const socket = connect(Number(port), '127.0.0.1', () => {
        socket.write(`GET ${target} HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n`);
      });
      let text = '';
      socket.on('data', (chunk) => {
        text += chunk.toString();
      });
      socket.on('end', () => resolve(text));
      socket.on('error', reject);
    });
  }

  it('hands a target Bun reads another way than the URL back to the JS router', async () => {
    const { base, routed } = await start((plugin) => {
      plugin.get('/files/[name]', (ctx: HttpRequestContext) => ({ name: ctx.params?.['name'] }));
      plugin.get('/plain', () => ({ plain: true }));
    });
    for (const target of ['/files/..', '/files/%2e%2e', '/files/a/../..', '/files/a\\b']) {
      const before = routed();
      const answer = await raw(base, target);
      expect(answer).not.toContain('"name":".."');
      expect(answer).not.toContain('\\');
      expect(routed()).toBe(before + 1);
    }
    const before = routed();
    expect(await raw(base, '/files/readme')).toContain('"name":"readme"');
    expect(await raw(base, '/x/../plain')).toContain('"plain":true');
    expect(routed()).toBe(before + 1);
  });

  it('leaves a path a native route holds to that route', async () => {
    const { base, routed } = await start((plugin) => plugin.native('/users/[id]', () => new Response('native')));
    const res = await fetch(`${base}/users/7`);
    expect(await res.text()).toBe('native');
    expect(routed()).toBe(0);
  });

  it('leaves an endpoint a native route may shadow to that route', async () => {
    const { base, routed } = await start((plugin) => plugin.native('/users/:userId', () => new Response('native')));
    expect(await (await fetch(`${base}/users/7`)).text()).toBe('native');
    expect(routed()).toBe(0);
  });

  it('hands the context the URL and the method of the request Bun matched', async () => {
    const { base, routed } = await start((plugin) => {
      plugin.get('/echo/[name]', (ctx: HttpRequestContext) => ({
        url: ctx.url,
        requestUrl: ctx.req.url,
        method: ctx.method,
        path: ctx.path(),
        query: ctx.queryParams(),
        domain: ctx.domain(),
      }));
    });
    const res = await fetch(`${base}/echo/ada?x=1`);
    const body = (await res.json()) as Record<string, unknown>;
    expect(body).toEqual({
      url: `${base}/echo/ada?x=1`,
      requestUrl: `${base}/echo/ada?x=1`,
      method: 'GET',
      path: 'echo/ada',
      query: { x: '1' },
      domain: base,
    });
    expect(routed()).toBe(0);
  });
});
