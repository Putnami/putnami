import { describe, expect, it } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { Router } from '../../src/http/router';

describe('Router', () => {
  it('should match simple routes', () => {
    const router = new Router<string>();
    router.add('/hello', 'hello-handler');
    const matches = router.find('/hello');
    expect(matches.length).toBe(1);
    expect(matches[0].handler).toBe('hello-handler');
  });

  it('should match parameter routes', () => {
    const router = new Router<string>();
    router.add('/users/[id]', 'user-handler');
    const matches = router.find('/users/123');
    expect(matches.length).toBe(1);
    expect(matches[0].handler).toBe('user-handler');
    expect(matches[0].params).toEqual({ id: '123' });
  });

  it('should distinguish between parent route and nested parameter route (The Fix)', () => {
    const router = new Router<string>();

    // Mimic the putnami.dev scenario
    // /docs/[package] -> Package Page
    // /docs/[package]/[topic] -> Topic Page

    router.add('/docs/[package]', 'package-handler');
    router.add('/docs/[package]/[topic]', 'topic-handler');

    // Case 1: /docs/core -> Should match ONLY package-handler
    const packageMatches = router.find('/docs/core');
    expect(packageMatches.length).toBe(1);
    expect(packageMatches[0].handler).toBe('package-handler');
    expect(packageMatches[0].params).toEqual({ package: 'core' });

    // Case 2: /docs/core/config -> Should match topic-handler
    // package-handler matches too (less specific)? standard router usually matches longest.
    // In this implementation, let's see what it returns.
    // Actually, usually specific handler takes precedence.
    const topicMatches = router.find('/docs/core/config');
    // It might return multiple matches sorted by score.
    expect(topicMatches.length).toBeGreaterThan(0);
    expect(topicMatches[0].handler).toBe('topic-handler');
    expect(topicMatches[0].params).toEqual({ package: 'core', topic: 'config' });
  });

  specTest(
    'should not match parameter route if parameter is missing',
    {
      feature: 'typescript/http-services',
      requirement: 'routing',
      check: 'a-parameter-matches-exactly-one-segment',
    },
    () => {
      const router = new Router<string>();
      router.add('/[a]/[b]', 'handler');

      // correctly matching
      const matchFull = router.find('/1/2');
      expect(matchFull.length).toBe(1);

      // missing last param
      const matchPartial = router.find('/1');
      expect(matchPartial.length).toBe(0);
    },
  );

  specTest(
    'should match parameter routes with suffix patterns like .json',
    {
      feature: 'typescript/http-services',
      requirement: 'routing',
      check: 'a-parameter-may-precede-a-literal-suffix',
    },
    () => {
      const router = new Router<string>();
      router.add('/docs/[package].json', 'json-handler');
      router.add('/docs/[package]', 'package-handler');

      // Match the .json suffix route
      const jsonMatches = router.find('/docs/core.json');
      expect(jsonMatches.length).toBeGreaterThan(0);
      expect(jsonMatches[0].handler).toBe('json-handler');
      expect(jsonMatches[0].params).toEqual({ package: 'core' });

      // Match the plain parameter route
      const plainMatches = router.find('/docs/core');
      expect(plainMatches.length).toBeGreaterThan(0);
      expect(plainMatches[0].handler).toBe('package-handler');
      expect(plainMatches[0].params).toEqual({ package: 'core' });
    },
  );
});

describe('Router static fast path', () => {
  it('matches an exact static path and reports a miss', () => {
    const router = new Router<string>();
    router.add('/api/health', 'health');
    router.add('/api/version', 'version');

    expect(router.find('/api/health').map((m) => m.handler)).toEqual(['health']);
    expect(router.find('/api/version').map((m) => m.handler)).toEqual(['version']);
    expect(router.find('/api/missing')).toEqual([]);
    // Trailing slash on the request normalises away and still hits the index.
    expect(router.find('/api/health/').map((m) => m.handler)).toEqual(['health']);
  });

  it('matches the root path through the fast path', () => {
    const router = new Router<string>();
    router.add('/', 'root');
    expect(router.find('/').map((m) => m.handler)).toEqual(['root']);
  });

  specTest(
    'applies content negotiation identically to the trie',
    {
      feature: 'typescript/http-services',
      requirement: 'routing',
      check: 'a-route-with-accept-types-matches-only-a-request-that-accepts-them',
    },
    () => {
      const router = new Router<string>();
      router.add('/data', 'json', { accept: ['application/json'] });

      expect(router.find('/data', ['application/json']).length).toBe(1);
      // No match and the request does not accept anything → filtered out.
      expect(router.find('/data', ['application/xml']).length).toBe(0);
      // Wildcard / empty Accept falls back to a 0.5 score and is kept.
      expect(router.find('/data', ['*/*']).length).toBe(1);
      expect(router.find('/data', []).length).toBe(1);
      expect(router.find('/data', ['*/*'])[0].score).toBeLessThan(router.find('/data', ['application/json'])[0].score);
    },
  );

  specTest(
    'matches a route that declares */* whatever the request accepts',
    {
      feature: 'typescript/http-services',
      requirement: 'wildcard-accept',
      check: 'a-wildcard-route-matches-any-accept-behind-a-named-type',
    },
    () => {
      const router = new Router<string>();
      router.add('/page', 'page', { accept: ['text/html', '*/*'] });
      router.add('/page', 'markdown', { accept: ['text/markdown'] });

      // A type the page does not name still reaches it through its */*.
      expect(router.find('/page', ['image/png']).map((m) => m.handler)).toEqual(['page']);
      // A route that names the requested type runs first.
      expect(router.find('/page', ['text/markdown']).map((m) => m.handler)).toEqual(['markdown', 'page']);

      // The trie path (a parameter route) scores the same way.
      const dynamic = new Router<string>();
      dynamic.add('/docs/[slug]', 'page', { accept: ['text/html', '*/*'] });
      expect(dynamic.find('/docs/intro', ['text/markdown']).map((m) => m.handler)).toEqual(['page']);

      // A less specific route that names the type still runs before a static
      // route that matches only through its */*.
      const mixed = new Router<string>();
      mixed.add('/feed', 'api', { accept: ['application/json', '*/*'] });
      mixed.add('/[name]', 'rss', { accept: ['application/rss+xml'] });
      expect(mixed.find('/feed', ['application/rss+xml']).map((m) => m.handler)).toEqual(['rss', 'api']);
      expect(mixed.find('/feed', ['application/json'])[0].handler).toBe('api');
    },
  );

  it('treats a route without an accept option as unconstrained', () => {
    const router = new Router<string>();
    router.add('/page', 'page');

    expect(router.find('/page', ['text/html']).map((match) => match.handler)).toEqual(['page']);
  });

  it('orders multiple content-type variants on the same static path by score', () => {
    const router = new Router<string>();
    router.add('/feed', 'specific', { accept: ['application/json'] });
    router.add('/feed', 'wild', { accept: ['*/*'] });

    // A `*/*` request keeps both: the `*/*` handler scores 1, the specific one
    // gets the 0.5 wildcard fallback, so the wildcard handler must sort first.
    const matches = router.find('/feed', ['*/*']);
    expect(matches.length).toBe(2);
    expect(matches[0].handler).toBe('wild');
    expect(matches[0].score).toBeGreaterThan(matches[1].score);
  });

  it('leaves a trailing-slash route unreachable (trie parity)', () => {
    const router = new Router<string>();
    router.add('/legacy/', 'legacy');
    // A trailing-slash route is unreachable through the trie; the fast path must
    // not resurrect it.
    expect(router.find('/legacy')).toEqual([]);
    expect(router.find('/legacy/')).toEqual([]);
  });

  specTest(
    'keeps cross-route fallthrough when a static and a dynamic route overlap',
    {
      feature: 'typescript/http-services',
      requirement: 'routing',
      check: 'the-most-specific-match-runs-first-and-the-rest-stay-for-fallthrough',
    },
    () => {
      const router = new Router<string>();
      router.add('/users/me', 'me');
      router.add('/users/[id]', 'by-id');

      // Static + dynamic match the same concrete path; the static route scores
      // higher but the dynamic candidate must remain available for fallthrough.
      const both = router.find('/users/me');
      expect(both[0].handler).toBe('me');
      expect(both.map((m) => m.handler)).toContain('by-id');

      // A different path matches only the dynamic route.
      const dynamic = router.find('/users/42');
      expect(dynamic.map((m) => m.handler)).toEqual(['by-id']);
      expect(dynamic[0].params).toEqual({ id: '42' });
    },
  );

  it('preserves fast-path results across a merge of static routers', () => {
    const a = new Router<string>();
    a.add('/a', 'a-handler');
    const b = new Router<string>();
    b.add('/b', 'b-handler');

    const merged = a.merge(b);
    expect(merged.find('/a').map((m) => m.handler)).toEqual(['a-handler']);
    expect(merged.find('/b').map((m) => m.handler)).toEqual(['b-handler']);
    expect(merged.find('/c')).toEqual([]);
  });

  it('falls back to the trie when a merge introduces a dynamic route', () => {
    const staticRouter = new Router<string>();
    staticRouter.add('/users/me', 'me');
    const dynamicRouter = new Router<string>();
    dynamicRouter.add('/users/[id]', 'by-id');

    const merged = staticRouter.merge(dynamicRouter);
    // Static path still resolves, and the dynamic overlap is still present.
    const both = merged.find('/users/me');
    expect(both[0].handler).toBe('me');
    expect(both.map((m) => m.handler)).toContain('by-id');
    expect(merged.find('/users/42').map((m) => m.handler)).toEqual(['by-id']);
  });
});

describe('Router static paths beside dynamic routes', () => {
  function walked(routes: [string, string][]): Router<string> {
    const router = new Router<string>();
    for (const [path, handler] of routes) router.add(path, handler);
    return router;
  }

  it('answers a static path no dynamic route matches exactly as the trie walk does', () => {
    const routes: [string, string][] = [
      ['/health', 'health'],
      ['/tasks/[id]', 'task'],
      ['/tasks/new', 'new-task'],
      ['/files/*', 'files'],
    ];
    const router = walked(routes);
    for (const path of ['/health', '/health/', '/tasks/new', '/tasks/42', '/files/a/b', '/missing']) {
      for (const accept of [[], ['*/*'], ['application/json']]) {
        const first = router.find(path, accept);
        // The second lookup of a path takes the cached fast-path decision.
        const second = router.find(path, accept);
        expect(second).toEqual(first);
      }
    }
    expect(router.find('/health').map((m) => m.handler)).toEqual(['health']);
    // A static route a dynamic route also matches keeps the fallthrough to it.
    expect(router.find('/tasks/new').map((m) => m.handler)).toEqual(['new-task', 'task']);
  });

  it('forgets a path answered alone once a route that also matches it is added', () => {
    const router = new Router<string>();
    router.add('/health', 'health');
    router.add('/tasks/[id]', 'task');
    expect(router.find('/health').map((m) => m.handler)).toEqual(['health']);

    router.add('/[page]', 'page');
    expect(router.find('/health').map((m) => m.handler)).toEqual(['health', 'page']);
  });
});

describe('Router static paths that share a trie node with another route', () => {
  const handlers = (router: Router<string>, path: string, accept?: string[]) =>
    router.find(path, accept).map((m) => m.handler);

  it('keeps a catch-all that also matches the root, whichever is added first', () => {
    for (const order of [
      ['/*', '/'],
      ['/', '/*'],
    ]) {
      const router = new Router<string>();
      for (const path of order) router.add(path, path === '/' ? 'root' : 'catch-all');
      const first = handlers(router, '/');
      expect(first).toContain('root');
      expect(first).toContain('catch-all');
      // The second lookup takes the cached decision and answers the same.
      expect(handlers(router, '/')).toEqual(first);
    }
  });

  it('keeps the catch-all of a merged router', () => {
    const merged = new Router<string>().add('/', 'root').merge(new Router<string>().add('/*', 'catch-all'));
    expect(handlers(merged, '/')).toContain('catch-all');
  });

  it('falls through to the catch-all when the static route does not accept the request', () => {
    const router = new Router<string>();
    router.add('/*', 'catch-all');
    router.add('/', 'page', { accept: ['text/html'] });
    expect(handlers(router, '/', ['text/html'])[0]).toBe('page');
    expect(handlers(router, '/', ['text/html'])).toContain('catch-all');
    expect(handlers(router, '/', ['application/json'])).toContain('catch-all');
  });

  it('names each match by the route it was registered under, whichever is added last', () => {
    for (const order of [
      ['/', '/*', '/docs/*', '/docs/*.json'],
      ['/docs/*.json', '/docs/*', '/*', '/'],
    ]) {
      const router = new Router<string>();
      for (const route of order) router.add(route, route);
      const routes = (path: string) => router.find(path).map((m) => [m.handler, m.route]);
      // The root page and the catch-all end on one trie node: each keeps its own pattern.
      expect(routes('/')).toContainEqual(['/', '/']);
      expect(routes('/')).toContainEqual(['/*', '/*']);
      // A catch-all and a catch-all with a suffix hang from the same node.
      expect(routes('/docs/frameworks/go/http')).toContainEqual(['/docs/*', '/docs/*']);
      for (const [handler, route] of routes('/docs/frameworks/go/http')) expect(route).toBe(handler);
    }
  });

  it('keeps a group route that ends on the same path', () => {
    const router = new Router<string>();
    router.add('/(marketing)/about', 'group');
    router.add('/about', 'about');
    expect(handlers(router, '/about').sort()).toEqual(['about', 'group']);
  });
});

describe('Router params of routes that share a position under different names', () => {
  const paramsOf = (router: Router<string>, path: string) =>
    router.find(path).map((match) => [match.handler, match.params]);

  it('names each whole-segment param after its own route', () => {
    const router = new Router<string>()
      .add('/users/[id]/posts', 'posts')
      .add('/users/[userId]/likes', 'likes')
      .add('/users/[uid]', 'user');
    expect(paramsOf(router, '/users/1/posts')).toEqual([['posts', { id: '1' }]]);
    expect(paramsOf(router, '/users/2/likes')).toEqual([['likes', { userId: '2' }]]);
    expect(paramsOf(router, '/users/3')).toEqual([['user', { uid: '3' }]]);
  });

  it('names a suffixed param after its own route', () => {
    const router = new Router<string>()
      .add('/files/[id].json', 'json')
      .add('/files/[slug].xml', 'xml')
      .add('/files/[name]', 'file');
    expect(paramsOf(router, '/files/a.json')).toEqual([['json', { id: 'a' }]]);
    expect(paramsOf(router, '/files/b.xml')).toEqual([['xml', { slug: 'b' }]]);
    expect(paramsOf(router, '/files/c')).toEqual([['file', { name: 'c' }]]);
  });

  it('names the params of merged routers after their own routes', () => {
    const router = new Router<string>()
      .add('/users/[id]/posts', 'posts')
      .merge(new Router<string>().add('/users/[userId]/likes', 'likes'));
    expect(paramsOf(router, '/users/1/posts')).toEqual([['posts', { id: '1' }]]);
    expect(paramsOf(router, '/users/2/likes')).toEqual([['likes', { userId: '2' }]]);
  });

  it('names the param after an optional group after its own route', () => {
    const router = new Router<string>().add('/o/[k]/x', 'x').add('/o/([g])/[id]', 'group');
    expect(paramsOf(router, '/o/1')).toEqual([['group', { id: '1' }]]);
    expect(paramsOf(router, '/o/2/x')).toEqual([['x', { k: '2' }]]);
  });

  it('reads an empty segment as an empty param, never shifting the next value onto its name', () => {
    const router = new Router<string>().add('/users/[id]/x/[name]', 'both').add('/u/[id]/x', 'one');
    expect(paramsOf(router, '/users//x/5')).toEqual([['both', { id: '', name: '5' }]]);
    expect(paramsOf(router, '/u//x')).toEqual([['one', { id: '' }]]);
  });

  it('reads an empty segment as an empty param where a catch-all route and a param route continue from one node', () => {
    const router = new Router<string>().add('/users/[id]/*', 'rest').add('/users/[uid]/[name]', 'pair');
    // The same matches, in the same order, as on `/users/1/7`: each value under its own name.
    expect(paramsOf(router, '/users//7')).toEqual([
      ['pair', { uid: '', name: '7' }],
      ['rest', { id: '', '*': '7' }],
      ['rest', { id: '', '*': '7' }],
    ]);
    expect(paramsOf(router, '/users/1/7')).toEqual([
      ['pair', { uid: '1', name: '7' }],
      ['rest', { id: '1', '*': '7' }],
      ['rest', { id: '1', '*': '7' }],
    ]);
  });

  it('keeps the match of a catch-all route whose pattern goes on past its `*`', () => {
    const router = new Router<string>().add('/docs/*.json', 'json').add('/docs/[slug]', 'doc');
    // Decision: the plain handler of `/docs/*.json` still matches `/docs/x`, and ranks last,
    // after the param route and after its own match through `*`; both carry the value.
    expect(paramsOf(router, '/docs/x')).toEqual([
      ['doc', { slug: 'x' }],
      ['json', { '*': 'x' }],
      ['json', { '*': 'x' }],
    ]);
  });

  it('matches a static route beside a prefixed param only with its own values', () => {
    const router = new Router<string>().add('/a-/x/[m]', 'static').add('/a-[id]/x/[n]', 'param');
    expect(paramsOf(router, '/a-/x/5')).toEqual([
      ['static', { m: '5' }],
      ['param', { id: '', n: '5' }],
    ]);
  });

  it('names the params of a catch-all route after its own route', () => {
    const router = new Router<string>().add('/x/[slug]/*', 'rest').add('/x/[id]', 'one');
    expect(paramsOf(router, '/x/1/a/b')).toEqual([['rest', { slug: '1', '*': 'a/b' }]]);
    expect(paramsOf(router, '/x/2')).toContainEqual(['one', { id: '2' }]);
  });
});

describe('Router params read at the segments their route places them in', () => {
  const paramsOf = (router: Router<string>, path: string) =>
    router.find(path).map((match) => [match.handler, match.params]);

  specTest(
    'matches no route where a prefixed param and the static segment of its prefix would pair one value too many with one too few',
    {
      feature: 'typescript/http-services',
      requirement: 'routing',
      check: 'a-parameter-matches-only-the-segment-its-route-places-it-in',
    },
    () => {
      const router = new Router<string>().add('/a-[r]', 'prefixed').add('/a-/[q]/*', 'static');
      // `a-5` is not `a-`, and `/a-[r]` names one segment: no route matches.
      expect(paramsOf(router, '/a-5//7')).toEqual([]);
      // Each route still matches the paths it describes.
      expect(paramsOf(router, '/a-5')).toEqual([['prefixed', { r: '5' }]]);
      expect(paramsOf(router, '/a-/5/7')).toContainEqual(['static', { q: '5', '*': '7' }]);
      expect(paramsOf(router, '/a-//7')).toEqual([['static', { q: '', '*': '7' }]]);
    },
  );

  it('matches no route where a prefixed param and the static segment of its prefix both go on to a param', () => {
    const router = new Router<string>().add('/a-[r]/[s]', 'prefixed').add('/a-/[q]/[t]', 'static');
    expect(paramsOf(router, '/a-5//7')).toEqual([]);
    expect(paramsOf(router, '/a-5/6')).toEqual([['prefixed', { r: '5', s: '6' }]]);
    expect(paramsOf(router, '/a-/5/7')).toContainEqual(['static', { q: '5', t: '7' }]);
  });

  it('reads a suffixed param segment whole where the walk goes on past its slash', () => {
    const router = new Router<string>().add('/users/[id].json', 'json').add('/users/[id]/[tab]/*', 'tab');
    // The same matches as on a plain segment, `/users/1/b`, with the whole segment as `id`.
    expect(paramsOf(router, '/users/a.json/b')).toEqual([
      ['tab', { id: 'a.json', tab: 'b' }],
      ['tab', { id: 'a.json', tab: 'b' }],
    ]);
    expect(paramsOf(router, '/users/a.json')).toEqual([['json', { id: 'a' }]]);
  });

  it('matches a suffixed param route alone where a static segment after the param spells the suffix', () => {
    const router = new Router<string>().add('/users/[id].json', 'suffix').add('/users/[id]/json', 'static');
    const accepted = (path: string) =>
      router.find(path, ['application/json']).map((match) => [match.handler, match.params]);
    expect(accepted('/users/a.json')).toEqual([['suffix', { id: 'a' }]]);
    expect(accepted('/users/a/json')).toEqual([['static', { id: 'a' }]]);
  });

  it('keeps the routes past a param of each merged router', () => {
    const router = new Router<string>()
      .add('/users/[id]/posts', 'posts')
      .merge(new Router<string>().add('/users/[uid]/likes/*', 'likes'));
    expect(paramsOf(router, '/users/1/posts')).toEqual([['posts', { id: '1' }]]);
    expect(paramsOf(router, '/users/2/likes/a')).toContainEqual(['likes', { uid: '2', '*': 'a' }]);
  });
});

describe("Router catch-all routes that end at another route's param", () => {
  const answers = (router: Router<string>, path: string) =>
    router.find(path).map((match) => [match.route, match.params]);

  specTest(
    'answers a catch-all route with its `*` value before its plain handler, whichever route is added first',
    {
      feature: 'typescript/http-services',
      requirement: 'routing',
      check: 'a-catch-all-route-answers-with-the-rest-of-the-path-before-its-plain-match',
    },
    () => {
      for (const order of [
        ['/docs/*', '/docs/[slug]'],
        ['/docs/[slug]', '/docs/*'],
      ]) {
        const router = new Router<string>();
        for (const route of order) router.add(route, route);
        expect(answers(router, '/docs/x')).toEqual([
          ['/docs/[slug]', { slug: 'x' }],
          ['/docs/*', { '*': 'x' }],
          ['/docs/*', { '*': 'x' }],
        ]);
      }

      const router = new Router<string>().add('/[p]/*', 'rest').add('/[p].json/*', 'json').add('/[p]/[q]', 'pair');
      expect(answers(router, '/x/y')).toEqual([
        ['/[p]/[q]', { p: 'x', q: 'y' }],
        ['/[p]/*', { p: 'x', '*': 'y' }],
        ['/[p]/*', { p: 'x', '*': 'y' }],
      ]);
      // No catch-all answers without `*`: the suffixed catch-all reads its own value and ranks
      // first, its first segment holding a literal part, above `/[p]/[q]`, which matches that
      // segment whole as a plain param, and above the plain catch-all.
      expect(answers(router, '/x.json/y')).toEqual([
        ['/[p].json/*', { p: 'x', '*': 'y' }],
        ['/[p]/[q]', { p: 'x.json', q: 'y' }],
        ['/[p]/*', { p: 'x.json', '*': 'y' }],
        ['/[p]/*', { p: 'x.json', '*': 'y' }],
      ]);
      // Every match of a catch-all route that reads a rest carries it as `*`.
      for (const path of ['/x/y', '/x.json/y', '/x/y/z']) {
        for (const match of router.find(path)) {
          if (match.route.endsWith('*')) expect(match.params?.['*']).toBeDefined();
        }
      }
    },
  );
});

describe('Router merge', () => {
  /** mulberry32: a seeded generator, so a failing route set names itself and runs again. */
  const generator = (seed: number) => {
    let state = seed >>> 0;
    return () => {
      state = (state + 0x6d_2b_79_f5) >>> 0;
      let t = state;
      t = Math.imul(t ^ (t >>> 15), t | 1);
      t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
      return ((t ^ (t >>> 14)) >>> 0) / 4_294_967_296;
    };
  };
  const SEGMENTS = ['a', 'b', '[p]', '[q]', '[p].json', '[q].xml'];
  const routeSet = (next: () => number): string[] => {
    const routes = new Set<string>();
    const count = 2 + Math.floor(next() * 8);
    while (routes.size < count) {
      const length = 1 + Math.floor(next() * 3);
      const segments: string[] = [];
      for (let i = 0; i < length; i++) {
        if (i === length - 1 && next() < 0.3) segments.push('*');
        else segments.push(SEGMENTS[Math.floor(next() * SEGMENTS.length)] as string);
      }
      routes.add(`/${segments.join('/')}`);
    }
    return [...routes];
  };
  const PATHS: string[] = (() => {
    const paths: string[] = ['/'];
    let level = [''];
    for (let depth = 0; depth < 3; depth++) {
      level = level.flatMap((prefix) => ['a', 'b', 'c', 'c.json', 'c.xml'].map((s) => `${prefix}/${s}`));
      paths.push(...level);
    }
    return paths;
  })();
  const answers = (router: Router<string>, path: string) =>
    router.find(path).map((match) => [match.handler, match.route, match.params, match.score]);

  specTest(
    'answers as the single router built from the same routes',
    {
      feature: 'typescript/http-services',
      requirement: 'routing',
      check: 'a-merged-router-answers-as-one-router-of-the-same-routes',
    },
    () => {
      for (let seed = 1; seed <= 200; seed++) {
        const next = generator(seed);
        const routes = routeSet(next);
        const split = Math.floor(next() * (routes.length + 1));
        const single = new Router<string>();
        const left = new Router<string>();
        const right = new Router<string>();
        routes.forEach((route, k) => {
          single.add(route, route);
          (k < split ? left : right).add(route, route);
        });
        const merged = left.merge(right);
        for (const path of PATHS) {
          expect(`seed ${seed} ${path} ${JSON.stringify(answers(merged, path))}`).toBe(
            `seed ${seed} ${path} ${JSON.stringify(answers(single, path))}`,
          );
        }
      }
    },
  );

  it('keeps a suffixed param and a catch-all of each router at a shared node', () => {
    const merged = new Router<string>()
      .add('/f/[id].json', 'json')
      .add('/f/*', 'rest')
      .merge(new Router<string>().add('/f/[id].xml', 'xml').add('/f/*', 'other'));
    expect(merged.find('/f/a.json').map((m) => m.handler)).toContain('json');
    expect(merged.find('/f/a.xml').map((m) => m.handler)).toContain('xml');
    expect(merged.find('/f/a/b').map((m) => m.handler)).toEqual(['rest', 'other']);
  });

  it('leaves the merged routers unchanged when routes are added to the merged one', () => {
    const left = new Router<string>().add('/f/[id].json', 'json').add('/f/*', 'rest');
    const right = new Router<string>().add('/f/[id].xml', 'xml').add('/f/*', 'other');
    const merged = left.merge(right);
    merged.add('/f/[id].yaml', 'yaml').add('/f/*', 'late').add('/f/[id]/[tab]', 'tab');
    expect(merged.find('/f/a.yaml').map((m) => m.handler)).toContain('yaml');
    for (const source of [left, right]) {
      expect(source.find('/f/a.yaml').map((m) => m.handler)).not.toContain('yaml');
      expect(source.find('/f/a/b').map((m) => m.handler)).not.toContain('late');
      expect(source.find('/f/a/b').map((m) => m.handler)).not.toContain('tab');
    }
    expect(left.find('/f/a.xml').map((m) => m.handler)).not.toContain('xml');
    expect(left.find('/f/a/b').map((m) => m.handler)).toEqual(['rest']);
    expect(right.find('/f/a/b').map((m) => m.handler)).toEqual(['other']);
  });
});

describe('Router specificity before content negotiation', () => {
  specTest(
    'ranks a deeper route ahead of a root not-found catch-all whatever their Accept',
    {
      feature: 'typescript/http-services',
      requirement: 'routing',
      check: 'path-specificity-ranks-before-content-negotiation',
    },
    () => {
      for (const order of [
        ['/*', '/files/*'],
        ['/files/*', '/*'],
      ]) {
        const router = new Router<string>();
        for (const route of order) {
          if (route === '/*') router.add(route, 'not-found', { statusCode: 404, accept: ['text/html', '*/*'] });
          else router.add(route, 'files');
        }
        for (const accept of [['*/*'], ['text/html', '*/*'], ['text/html'], []]) {
          expect(router.find('/files/a.txt', accept).map((m) => m.handler)).toEqual(['files', 'not-found']);
        }
      }

      // A literal-prefix catch-all outranks a deeper route of params only.
      const router = new Router<string>();
      router.add('/[a]/[b]/[c]', 'page', { accept: ['text/html'] });
      router.add('/_storage/*', 'storage', { accept: ['*/*'] });
      for (const accept of [['*/*'], ['image/*', '*/*'], ['text/html', '*/*']]) {
        expect(router.find('/_storage/b/k', accept)[0]?.handler).toBe('storage');
      }
      // Between routes of one specificity, the Accept still decides.
      const negotiated = new Router<string>();
      negotiated.add('/[a]', 'html', { accept: ['text/html'] });
      negotiated.add('/[b]', 'json', { accept: ['application/json'] });
      expect(negotiated.find('/x', ['application/json', '*/*']).map((m) => m.handler)).toEqual(['json', 'html']);
    },
  );
});
