import { afterEach, describe, expect, it } from 'bun:test';
import { Uuid } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { connect } from 'node:net';
import { api } from '../../src/api/api.plugin';
import { endpoint } from '../../src/api/route/endpoint';
import { application } from '../../src/application';
import type { HttpRequestContext } from '../../src/http/http-context.type';
import { http, type HttpPlugin } from '../../src/http/http.plugin';
import { bunPicksFirst, nativeEndpoints, servedByFetch } from '../../src/http/native-endpoints';
import type { RouteController } from '../../src/http/route.controller';
import type { RouteHandler } from '../../src/http/route.type';

const feature = 'typescript/http-services';
const requirement = 'native-route-parity';

/** A seeded generator, so a failing route set names itself and runs again. */
function random(seed: number): () => number {
  let state = seed >>> 0;
  return () => {
    state = (state + 0x6d_2b_79_f5) >>> 0;
    let t = state;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4_294_967_296;
  };
}

/**
 * A set of GET patterns: segments `a`, `b`, a param and a final `*`; no two
 * patterns of the same shape (Bun orders them by registration, the JS router
 * by nothing it promises). A param is named by its position, or, `varied`,
 * by a name of a small pool, which two patterns may give one node apart and
 * one pattern may repeat; `varied` sets also hold the root `/`.
 */
function routeSet(seed: number, varied = false): string[] {
  const next = random(seed);
  const shapes = new Set<string>();
  const routes: string[] = [];
  const count = 3 + Math.floor(next() * 5);
  while (routes.length < count) {
    const length = (varied ? 0 : 1) + Math.floor(next() * (varied ? 4 : 3));
    const segments: string[] = [];
    for (let i = 0; i < length; i++) {
      const pick = next();
      if (i === length - 1 && pick < 0.2) segments.push('*');
      else if (pick < 0.55) segments.push(pick < 0.4 ? 'a' : 'b');
      else segments.push(varied ? `[${['x', 'y'][Math.floor(next() * 2)]}]` : `[p${i}]`);
    }
    const route = `/${segments.join('/')}`;
    const shape = route.replace(/\[\w+\]/g, ':');
    if (shapes.has(shape)) continue;
    shapes.add(shape);
    routes.push(route);
  }
  return routes;
}

/** Every path of one to four segments over `a`, `b` and `c`. */
const PATHS: string[] = (() => {
  const paths: string[] = [];
  let level = [''];
  for (let depth = 0; depth < 4; depth++) {
    level = level.flatMap((prefix) => ['a', 'b', 'c'].map((segment) => `${prefix}/${segment}`));
    paths.push(...level);
  }
  return paths;
})();

/** Whether `route` matches `path`, both of plain segments: a param any segment, `*` one or more. */
function matches(route: string, path: string): boolean {
  const pattern = route.slice(1).split('/');
  const segments = path.slice(1).split('/');
  for (let i = 0; i < pattern.length; i++) {
    if (pattern[i] === '*') return segments.length > i;
    if (i >= segments.length) return false;
    if (!(pattern[i] as string).startsWith('[') && pattern[i] !== segments[i]) return false;
  }
  return pattern.length === segments.length;
}

/** Sends `target` as written on the request line, and answers the status line and body. */
function raw(port: number, target: string): Promise<string> {
  return new Promise((resolve, reject) => {
    const socket = connect(port, '127.0.0.1', () => {
      socket.write(`GET ${target} HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n`);
    });
    let text = '';
    socket.on('data', (chunk) => {
      text += chunk.toString();
    });
    socket.on('end', () =>
      resolve(`${text.slice(0, text.indexOf('\r\n'))} ${text.slice(text.indexOf('\r\n\r\n') + 4)}`),
    );
    socket.on('error', reject);
  });
}

/**
 * Sends targets as written on the request line, one after another, over one
 * kept-alive connection, and answers each status line and body as
 * {@link raw} does: a set of thousands of requests opens no connection each.
 * A response that closes the connection opens a new one for the next target.
 */
function session(port: number): { send(target: string): Promise<string>; close(): void } {
  let socket: ReturnType<typeof connect> | undefined;
  let buffer = Buffer.alloc(0);
  let pending: { resolve: (text: string) => void; reject: (error: unknown) => void } | undefined;
  const settle = (closed: boolean) => {
    if (pending === undefined) return;
    const end = buffer.indexOf('\r\n\r\n');
    if (end === -1) {
      if (closed) pending.reject(new Error('connection closed before a response'));
      return;
    }
    const head = buffer.subarray(0, end).toString();
    const length = /\r\ncontent-length:\s*(\d+)/i.exec(head);
    const size = length === null ? undefined : Number(length[1]);
    if (size === undefined ? !closed : buffer.length < end + 4 + size) return;
    const body = buffer.subarray(end + 4, size === undefined ? buffer.length : end + 4 + size).toString();
    buffer = size === undefined ? Buffer.alloc(0) : buffer.subarray(end + 4 + size);
    const done = pending;
    pending = undefined;
    done.resolve(`${head.slice(0, head.indexOf('\r\n'))} ${body}`);
  };
  const open = () =>
    new Promise<ReturnType<typeof connect>>((resolve, reject) => {
      const opened = connect(port, '127.0.0.1', () => resolve(opened));
      opened.on('data', (chunk: Buffer) => {
        buffer = Buffer.concat([buffer, chunk]);
        settle(false);
      });
      opened.on('close', () => {
        if (socket === opened) socket = undefined;
        settle(true);
      });
      opened.on('error', (error) => {
        reject(error);
        pending?.reject(error);
      });
    });
  return {
    async send(target) {
      socket ??= await open();
      buffer = Buffer.alloc(0);
      const answer = new Promise<string>((resolve, reject) => {
        pending = { resolve, reject };
      });
      socket.write(`GET ${target} HTTP/1.1\r\nHost: localhost\r\n\r\n`);
      return answer;
    },
    close() {
      socket?.destroy();
      socket = undefined;
    },
  };
}

describe("Bun's router and the JS router", () => {
  const stops: (() => Promise<void> | void)[] = [];
  afterEach(async () => {
    while (stops.length > 0) await stops.pop()?.();
  });

  specTest(
    "picks among overlapping patterns as bunPicksFirst ranks them: the first segment where they differ decides, static before param before '*'",
    { feature, requirement, check: 'bun-and-the-js-router-pick-the-same-route-where-a-route-stays-native' },
    async () => {
      for (let seed = 1; seed <= 40; seed++) {
        const routes = routeSet(seed);
        const table: Record<string, Record<string, (req: Request) => Response>> = {};
        for (const route of routes) {
          table[route.replace(/\[([^\]]+)\]/g, ':$1')] = { GET: () => new Response(route) };
        }
        const server = Bun.serve({ port: 0, routes: table, fetch: () => new Response('fetch') });
        try {
          for (const path of PATHS) {
            const candidates = routes.filter((route) => matches(route, path));
            const first = candidates.find((route) => !candidates.some((other) => bunPicksFirst(other, route)));
            const picked = await (await fetch(`http://127.0.0.1:${server.port}${path}`)).text();
            expect(`seed ${seed} ${path} ${picked}`).toBe(`seed ${seed} ${path} ${first ?? 'fetch'}`);
          }
        } finally {
          server.stop(true);
        }
      }
    },
  );

  /** A handler that answers its route and params, and nothing for a param `skip`: the next match then answers. */
  const echo: RouteHandler = (ctx: HttpRequestContext) =>
    Object.values(ctx.params ?? {}).includes('skip') ? undefined : { route: ctx.route, params: ctx.params };

  /** Starts a server with `routes`, served by Bun's table where it maps them, or all by the JS router. */
  async function serve(routes: readonly string[], jsOnly: boolean, configure?: (plugin: HttpPlugin) => void) {
    const plugin = http({ port: 0 });
    for (const route of routes) {
      plugin.get(route, jsOnly ? servedByFetch((ctx: HttpRequestContext) => echo(ctx)) : echo);
    }
    configure?.(plugin);
    const app = application().use(plugin);
    await app.start();
    stops.push(() => app.stop());
    const router = (plugin as unknown as { router: RouteController }).router;
    const find = router.find.bind(router);
    let routed = 0;
    router.find = ((ctx: HttpRequestContext) => {
      routed++;
      return find(ctx);
    }) as RouteController['find'];
    return { port: plugin.getServer()?.port as number, routed: () => routed };
  }

  specTest(
    'answers every path of overlapping and wildcard route sets as a server the JS router alone serves, fallthrough included',
    { feature, requirement, check: 'an-overlapping-route-answers-as-the-js-router-fallthrough-included' },
    async () => {
      const targets = [
        ...PATHS,
        '/a/skip',
        '/skip/a',
        '/a/b/skip',
        '/a/%62',
        '/a/b/..',
        '/a/../b',
        '/a//b',
        '/a/b/',
        '/a\\b',
        '/a/%2e%2e/b',
        '/a/b%2Fc',
        '/a/%ZZ',
        '/',
      ];
      let answered = 0;
      let native = 0;
      for (let seed = 1; seed <= 60; seed++) {
        // Half the sets name their params apart, repeat a name or hold `/`.
        const routes = routeSet(seed, seed > 30);
        const subject = await serve(routes, false);
        const reference = await serve(routes, true);
        const toSubject = session(subject.port);
        const toReference = session(reference.port);
        stops.push(
          () => toSubject.close(),
          () => toReference.close(),
        );
        for (const target of targets) {
          const before = subject.routed();
          const [answer, expected] = await Promise.all([toSubject.send(target), toReference.send(target)]);
          expect(`${routes.join(' ')} ${target} ${answer}`).toBe(`${routes.join(' ')} ${target} ${expected}`);
          if (expected.startsWith('HTTP/1.1 200')) {
            answered++;
            if (subject.routed() === before) native++;
          }
        }
        while (stops.length > 0) await stops.pop()?.();
      }
      // These sets overlap on nearly every path, a param often spelling a static
      // segment of another route: still, Bun's table serves a share of them.
      expect(native).toBeGreaterThan(answered / 4);
    },
  );

  it('serves the request Bun matched to a route no other route matches without the JS router', async () => {
    const { port, routed } = await serve(['/tasks/[id]', '/tasks/stats', '/tasks/[id]/notes', '/files/*'], false);
    expect(await raw(port, '/tasks/1')).toBe('HTTP/1.1 200 OK {"route":"/tasks/[id]","params":{"id":"1"}}');
    expect(await raw(port, '/tasks/1/notes')).toContain('"route":"/tasks/[id]/notes"');
    expect(await raw(port, '/files/a/b')).toContain('"params":{"*":"a/b"}');
    expect(routed()).toBe(0);
    // The static route the param route also matches answers first, and falls through to it.
    expect(await raw(port, '/tasks/stats')).toBe('HTTP/1.1 200 OK {"route":"/tasks/stats","params":{}}');
    expect(routed()).toBe(0);
  });

  it('names the params as the JS router names them, and starts with a pattern that repeats a name', async () => {
    const routes = ['/x/[slug]/*', '/x/[id]', '/r/[id]/y/[id]', '/r/*', '/', '/[p]'];
    const subject = await serve(routes, false, (plugin) => plugin.rewrite(() => undefined));
    const reference = await serve(routes, true);
    for (const target of ['/x/1/a/b', '/x/1', '/r/1/y/2', '/r/1/z', '/', '/a']) {
      expect(`${target} ${await raw(subject.port, target)}`).toBe(`${target} ${await raw(reference.port, target)}`);
    }
  });

  it('falls through from a static route that answers nothing to the param route it overlaps', async () => {
    const plugin = http({ port: 0 })
      .get('/tasks/stats', () => undefined)
      .get('/tasks/[id]', (ctx: HttpRequestContext) => ({ id: ctx.params['id'] }));
    const app = application().use(plugin);
    await app.start();
    stops.push(() => app.stop());
    const port = plugin.getServer()?.port as number;
    expect(await raw(port, '/tasks/stats')).toBe('HTTP/1.1 200 OK {"id":"stats"}');
  });

  specTest(
    'hands a wildcard route the rest of the URL path the JS router reads, and any other path to the JS router',
    { feature, requirement, check: 'a-wildcard-route-answers-with-the-rest-of-the-path-the-js-router-reads' },
    async () => {
      const routes = ['/files/*', '/files/[name]/meta', '/[p0]/x', '/*'];
      const subject = await serve(routes, false);
      const reference = await serve(routes, true);
      for (const target of [
        '/files/a',
        '/files/a/b/c',
        '/files/a/meta',
        '/files/x',
        '/files/../files/a/meta',
        '/files/%2e%2e/b',
        '/files/a%2Fb',
        '/files/a/',
        '/files//a',
        '/files',
        '/',
        '//files/a',
        '/other/thing',
        '/files/%41?q=1',
      ]) {
        expect(`${target} ${await raw(subject.port, target)}`).toBe(`${target} ${await raw(reference.port, target)}`);
      }
      expect(await raw(subject.port, '/files/a/b/c')).toContain('"params":{"*":"a/b/c"}');
    },
  );

  /** The params `route` reads on `path`, both of plain segments: each `[name]` its segment, `*` the rest. */
  function ownParams(route: string, path: string): Record<string, string> {
    const pattern = route === '/' ? [] : route.slice(1).split('/');
    const segments = path.slice(1).split('/');
    const params: Record<string, string> = {};
    for (let i = 0; i < pattern.length; i++) {
      const segment = pattern[i] as string;
      if (segment === '*') params['*'] = segments.slice(i).join('/');
      else if (segment.startsWith('[')) params[segment.slice(1, -1)] = segments[i] as string;
    }
    return params;
  }

  specTest(
    'reads the params of each route under its own names where routes share a position under different names, on both routers',
    { feature, requirement, check: 'each-route-reads-its-params-under-its-own-names-where-routes-share-a-position' },
    async () => {
      const users = [
        '/users/[id]/posts',
        '/users/[userId]/likes',
        '/users/[uid]',
        '/users/[id]/files/*',
        '/orgs/[orgId]/members/[memberId]',
      ];
      for (const jsOnly of [false, true]) {
        const { port, routed } = await serve(users, jsOnly);
        expect(await raw(port, '/users/1/posts')).toBe(
          'HTTP/1.1 200 OK {"route":"/users/[id]/posts","params":{"id":"1"}}',
        );
        expect(await raw(port, '/users/2/likes')).toBe(
          'HTTP/1.1 200 OK {"route":"/users/[userId]/likes","params":{"userId":"2"}}',
        );
        expect(await raw(port, '/users/3')).toBe('HTTP/1.1 200 OK {"route":"/users/[uid]","params":{"uid":"3"}}');
        expect(await raw(port, '/users/4/files/a/b')).toBe(
          'HTTP/1.1 200 OK {"route":"/users/[id]/files/*","params":{"id":"4","*":"a/b"}}',
        );
        // These routes overlap on no path: Bun's table serves each of them.
        if (!jsOnly) expect(routed()).toBe(0);
        // An empty segment reads as an empty param, and the next value keeps its own name.
        expect(await raw(port, '/orgs//members/42')).toBe(
          'HTTP/1.1 200 OK {"route":"/orgs/[orgId]/members/[memberId]","params":{"orgId":"","memberId":"42"}}',
        );
        while (stops.length > 0) await stops.pop()?.();
      }

      // Seeded sets whose params take names of a small pool, one position named apart by two routes.
      for (let seed = 31; seed <= 45; seed++) {
        const routes = routeSet(seed, true);
        const subject = await serve(routes, false);
        const reference = await serve(routes, true);
        for (const target of [...PATHS, '/a//a', '/a//b/a', '/b//a/b', '/a/b//a']) {
          const [answer, expected] = await Promise.all([raw(subject.port, target), raw(reference.port, target)]);
          expect(`${routes.join(' ')} ${target} ${answer}`).toBe(`${routes.join(' ')} ${target} ${expected}`);
          if (!answer.startsWith('HTTP/1.1 200')) continue;
          // A route reads no name another route gives its position. A `*` route
          // whose prefix ends at a param of another route also answers the path
          // that ends there, with no `*`: its params are then a part of its own.
          const body = JSON.parse(answer.slice(answer.indexOf('{'))) as {
            route: string;
            params: Record<string, string>;
          };
          const own = ownParams(body.route, target);
          // The `*` rest is the wildcard checks' business: here, each name and its value.
          const read = Object.fromEntries(
            Object.keys(body.params).map((name) => [name, name === '*' ? body.params[name] : own[name]]),
          );
          expect(`${routes.join(' ')} ${target} ${JSON.stringify(body.params)}`).toBe(
            `${routes.join(' ')} ${target} ${JSON.stringify(read)}`,
          );
          if (!body.route.endsWith('*')) expect(Object.keys(body.params)).toEqual(Object.keys(own));
        }
        while (stops.length > 0) await stops.pop()?.();
      }
    },
  );

  specTest(
    "checks a server's rewrites on each request Bun matches: a rewritten request goes to the JS router, any other stays native",
    { feature, requirement, check: 'a-rewritten-request-goes-to-the-js-router-and-the-others-stay-native' },
    async () => {
      const french = (req: Request, path: string) =>
        req.headers.get('host')?.startsWith('fr.') ? `/fr${path}` : undefined;
      const { port, routed } = await serve(['/pricing', '/fr/pricing', '/tasks/[id]'], false, (plugin) =>
        plugin.rewrite(french),
      );
      const get = (path: string, host = 'localhost') =>
        fetch(`http://127.0.0.1:${port}${path}`, { headers: { host } }).then((res) => res.json());
      expect(await get('/pricing')).toEqual({ route: '/pricing', params: {} });
      expect(await get('/tasks/1', 'fr.localhost')).toEqual({ route: '/tasks/[id]', params: { id: '1' } });
      expect(routed()).toBe(0);
      expect(await get('/pricing', 'fr.localhost')).toEqual({ route: '/fr/pricing', params: {} });
      expect(routed()).toBe(1);
    },
  );
});

describe('a parameter its schema already bounds', () => {
  const stops: (() => Promise<void>)[] = [];
  afterEach(async () => {
    while (stops.length > 0) await stops.pop()?.();
  });

  specTest(
    'skips the check of a UUID, number or boolean parameter and keeps it for a string, its validation refusing the values the routers read apart',
    { feature, requirement, check: 'a-parameter-whose-schema-refuses-unsafe-segments-is-not-checked-again' },
    async () => {
      const plugin = http({ port: 0 });
      const routes = api({ autoScan: false })
        .register(
          '/users/[id]',
          endpoint()
            .params({ id: Uuid })
            .handle((ctx) => ({ id: ctx.params.id })),
          'GET',
        )
        .register(
          '/pages/[n]/[slug]',
          endpoint()
            .params({ n: Number, slug: String })
            .handle((ctx) => ({ n: ctx.params.n, slug: ctx.params.slug })),
          'GET',
        );
      const app = application().use(plugin).use(routes);
      await app.start();
      stops.push(() => app.stop());
      const entries = (plugin as unknown as { _routeEntries: Parameters<typeof nativeEndpoints>[0] })._routeEntries;
      const checked = Object.fromEntries(nativeEndpoints(entries).map((e) => [e.route, e.checkedParams]));
      expect(checked).toEqual({ '/users/[id]': [], '/pages/[n]/[slug]': ['slug'] });

      const port = plugin.getServer()?.port as number;
      const id = '0b7c4a4e-8f63-4d4b-9a57-3f1f3c1d2e10';
      expect(await raw(port, `/users/${id}`)).toBe(`HTTP/1.1 200 OK {"id":"${id}"}`);
      // A value Bun reads apart from the URL is one the schema refuses.
      for (const target of ['/users/..', '/users/a\\b', '/users/%ZZ', '/users/a#b']) {
        expect(await raw(port, target)).toStartWith('HTTP/1.1 400');
      }
      expect(await raw(port, '/pages/2/intro')).toBe('HTTP/1.1 200 OK {"n":2,"slug":"intro"}');
    },
  );
});
