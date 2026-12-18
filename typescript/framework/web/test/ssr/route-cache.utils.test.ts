import { afterEach, beforeEach, describe, expect, it, mock, spyOn } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { unmaskCsrfToken } from '../fixtures/csrf-mask';
import {
  cache,
  clearCache,
  CSP_NONCE_CONTEXT_KEY,
  CSRF_TOKEN_CONTEXT_KEY,
  getCacheStorage,
  HttpResponse,
  InMemoryCacheStorage,
  LayeredCacheStorage,
  setCacheStorage,
} from '@putnami/application';
import {
  buildJsonResponseWithCache,
  evictPatterns,
  executeLoaderWithCache,
  normalizeRoute,
  serializeParams,
  wrapPageWithCache,
} from '../../src/ssr/route-cache.utils';
import { renderedCsrfToken } from '../../src/ssr/csrf-token';

function createMockContext(overrides: Record<string, unknown> = {}) {
  return {
    headers: new Headers(),
    params: {},
    queryParams: () => ({}),
    body: async () => undefined,
    statusCode: 0,
    ...overrides,
  } as never;
}

describe('route-cache.utils', () => {
  beforeEach(async () => {
    await clearCache();
  });

  describe('normalizeRoute', () => {
    it('adds leading slash if missing', () => {
      expect(normalizeRoute('users')).toBe('/users');
    });

    it('keeps existing leading slash', () => {
      expect(normalizeRoute('/users')).toBe('/users');
    });

    it('handles empty string', () => {
      expect(normalizeRoute('')).toBe('/');
    });
  });

  describe('serializeParams', () => {
    it('returns empty string for undefined', () => {
      expect(serializeParams(undefined)).toBe('');
    });

    it('returns empty string for empty object', () => {
      expect(serializeParams({})).toBe('');
    });

    it('serializes single param', () => {
      expect(serializeParams({ id: '123' })).toBe('id=123');
    });

    it('sorts params alphabetically', () => {
      expect(serializeParams({ z: '1', a: '2', m: '3' })).toBe('a=2&m=3&z=1');
    });

    specTest(
      'produces stable output regardless of insertion order',
      {
        feature: 'typescript/web-application-delivery',
        requirement: 'cache-isolation',
        check: 'a-loader-cache-key-serializes-its-params-in-a-stable-order',
      },
      () => {
        const a = serializeParams({ b: '2', a: '1' });
        const b = serializeParams({ a: '1', b: '2' });
        expect(a).toBe(b);
      },
    );
  });

  describe('buildJsonResponseWithCache', () => {
    it('adds ETag and Cache-Control headers to JSON responses', async () => {
      const response = buildJsonResponseWithCache({ ok: true }, createMockContext(), {
        etag: true,
        maxAge: 60,
        staleWhileRevalidate: 30,
      });

      const native = response.get();
      expect(native.status).toBe(200);
      expect(native.headers.get('etag')).toBeTruthy();
      expect(native.headers.get('cache-control')).toContain('max-age=60');
      expect(native.headers.get('cache-control')).toContain('stale-while-revalidate=30');
      expect(await native.json()).toEqual({ ok: true });
    });

    it('returns 304 when the ETag matches the request header', () => {
      const ctx = createMockContext({
        headers: new Headers({ 'If-None-Match': 'custom-etag' }),
      });

      const response = buildJsonResponseWithCache({ ok: true }, ctx, {
        etag: () => 'custom-etag',
      });

      expect(response.status).toBe(304);
      expect(response.get().headers.get('etag')).toBe('custom-etag');
    });
  });

  describe('executeLoaderWithCache', () => {
    specTest(
      'does not cache loaders when ttl is not set',
      {
        feature: 'typescript/web-application-delivery',
        requirement: 'cache-isolation',
        check: 'a-loader-is-not-cached-without-a-ttl',
      },
      async () => {
        const loader = mock(() => ({ value: Math.random() }));
        const ctx = createMockContext();

        await executeLoaderWithCache(loader, ctx, { route: '/users', id: 'page' });
        await executeLoaderWithCache(loader, ctx, { route: '/users', id: 'page' });

        expect(loader).toHaveBeenCalledTimes(2);
      },
    );

    it('caches loaders when ttl is configured', async () => {
      const loader = mock(() => ({ value: Date.now() }));
      const ctx = createMockContext({ params: { id: '42' } });

      const first = await executeLoaderWithCache(loader, ctx, { route: '/users/[id]', id: 'page' }, { ttl: 60_000 });
      const second = await executeLoaderWithCache(loader, ctx, { route: '/users/[id]', id: 'page' }, { ttl: 60_000 });

      expect(loader).toHaveBeenCalledTimes(1);
      expect(second).toEqual(first);
    });

    specTest(
      'caches each query string of a route apart',
      {
        feature: 'typescript/web-application-delivery',
        requirement: 'cache-isolation',
        check: 'the-default-loader-cache-key-includes-the-query-string',
      },
      async () => {
        const loader = mock((ctx: { queryParams: () => Record<string, string> }) => ({
          page: ctx.queryParams()['page'],
        }));
        const page2 = createMockContext({ queryParams: () => ({ page: '2' }) });
        const page3 = createMockContext({ queryParams: () => ({ page: '3' }) });

        expect(await executeLoaderWithCache(loader, page2, { route: '/tasks', id: 'page' }, { ttl: 60_000 })).toEqual({
          page: '2',
        });
        expect(await executeLoaderWithCache(loader, page3, { route: '/tasks', id: 'page' }, { ttl: 60_000 })).toEqual({
          page: '3',
        });
        expect(await executeLoaderWithCache(loader, page2, { route: '/tasks', id: 'page' }, { ttl: 60_000 })).toEqual({
          page: '2',
        });
        expect(loader).toHaveBeenCalledTimes(2);
      },
    );

    it('uses a custom cache key when provided', async () => {
      const loader = mock(() => ({ cached: true }));
      const ctx = createMockContext({ params: { id: 'abc' } });

      await executeLoaderWithCache(
        loader,
        ctx,
        { route: '/users/[id]', id: 'page' },
        {
          ttl: 60_000,
          key: (requestContext) => `user:${requestContext.params?.['id']}`,
        },
      );
      await executeLoaderWithCache(
        loader,
        ctx,
        { route: '/users/[id]', id: 'page' },
        {
          ttl: 60_000,
          key: (requestContext) => `user:${requestContext.params?.['id']}`,
        },
      );

      expect(loader).toHaveBeenCalledTimes(1);
    });
  });

  describe('evictPatterns', () => {
    specTest(
      'evicts both static and computed cache keys',
      {
        feature: 'typescript/web-application-delivery',
        requirement: 'cache-isolation',
        check: 'a-successful-action-evicts-both-static-and-computed-keys',
      },
      async () => {
        await cache('page')
          .ttl(60_000)
          .for('foo')
          .fetch(() => 'cached-foo');
        await cache('page')
          .ttl(60_000)
          .for('bar')
          .fetch(() => 'cached-bar');

        await evictPatterns(['page:foo', () => 'page:bar']);

        const foo = await cache('page')
          .ttl(60_000)
          .for('foo')
          .fetch(() => 'fresh-foo');
        const bar = await cache('page')
          .ttl(60_000)
          .for('bar')
          .fetch(() => 'fresh-bar');

        expect(foo).toBe('fresh-foo');
        expect(bar).toBe('fresh-bar');
      },
    );

    it('does nothing when there are no patterns', async () => {
      await expect(evictPatterns(undefined)).resolves.toBeUndefined();
      await expect(evictPatterns([])).resolves.toBeUndefined();
    });
  });

  describe('wrapPageWithCache', () => {
    it('returns the original renderer when ttl is not configured', () => {
      const renderer = mock(async () => new HttpResponse('ok'));
      expect(wrapPageWithCache(renderer, '/users', undefined)).toBe(renderer);
    });

    it('caches rendered HTML and preserves status codes', async () => {
      const renderer = mock(async () => new HttpResponse('<h1>Users</h1>', { status: 201 }));
      const wrapped = wrapPageWithCache(renderer, '/users', { ttl: 60_000 });
      const ctx = createMockContext({ params: { page: '1' } });

      const first = (await wrapped(ctx)) as HttpResponse;
      const second = (await wrapped(ctx)) as HttpResponse;

      expect(renderer).toHaveBeenCalledTimes(1);
      expect(first?.status).toBe(201);
      expect(second?.status).toBe(201);
      const firstNative = first?.get();
      const secondNative = second?.get();
      expect(await firstNative.text()).toBe('<h1>Users</h1>');
      expect(await secondNative.text()).toBe('<h1>Users</h1>');
      expect(firstNative.headers.get('content-type')).toBe('text/html;charset=utf-8');
    });

    it('uses a custom page cache key when provided', async () => {
      const renderer = mock(async () => new HttpResponse('<h1>User</h1>'));
      const wrapped = wrapPageWithCache(renderer, '/users/[id]', {
        ttl: 60_000,
        key: (ctx) => `profile:${ctx.params?.['id']}`,
      });
      const ctx = createMockContext({ params: { id: '42' } });

      await wrapped(ctx);
      await wrapped(ctx);

      expect(renderer).toHaveBeenCalledTimes(1);
    });

    specTest(
      'keys the default cache by user identity to prevent cross-user leakage',
      {
        feature: 'typescript/web-application-delivery',
        requirement: 'cache-isolation',
        check: 'the-default-page-cache-key-includes-a-user-fingerprint',
      },
      async () => {
        let n = 0;
        const renderer = mock(async () => new HttpResponse(`<h1>render-${++n}</h1>`));
        const wrapped = wrapPageWithCache(renderer, '/dashboard', { ttl: 60_000 });

        const alice = createMockContext({ user: { sub: 'alice', roles: ['admin'] } });
        const bob = createMockContext({ user: { sub: 'bob', roles: ['user'] } });

        const aliceRes = (await wrapped(alice)) as HttpResponse;
        const bobRes = (await wrapped(bob)) as HttpResponse;

        // Different users must not share a cache entry: the renderer runs again
        // for Bob and he never receives Alice's cached HTML.
        expect(renderer).toHaveBeenCalledTimes(2);
        expect(await aliceRes?.get().text()).toBe('<h1>render-1</h1>');
        expect(await bobRes?.get().text()).toBe('<h1>render-2</h1>');

        // The same user reuses their own cache entry.
        const aliceAgain = (await wrapped(alice)) as HttpResponse;
        expect(renderer).toHaveBeenCalledTimes(2);
        expect(await aliceAgain?.get().text()).toBe('<h1>render-1</h1>');
      },
    );

    describe('with a memory layer over a persistent one', () => {
      const memory = new InMemoryCacheStorage();
      const disk = new InMemoryCacheStorage();
      let previous: ReturnType<typeof getCacheStorage>;

      beforeEach(async () => {
        previous = getCacheStorage();
        await memory.clear();
        await disk.clear();
        setCacheStorage(new LayeredCacheStorage([memory, disk]));
      });

      afterEach(() => {
        setCacheStorage(previous);
      });

      specTest(
        'keeps a page cached for one user in memory, never on disk',
        {
          feature: 'typescript/web-application-delivery',
          requirement: 'cache-isolation',
          check: 'a-per-user-page-stays-in-the-memory-layer',
        },
        async () => {
          const renderer = mock(async () => new HttpResponse('<h1>alice</h1>'));
          const wrapped = wrapPageWithCache(renderer, '/dashboard', { ttl: 60_000 });
          const alice = createMockContext({ user: { sub: 'alice' } });

          await wrapped(alice);
          const again = (await wrapped(alice)) as HttpResponse;

          expect(renderer).toHaveBeenCalledTimes(1);
          expect(await again.get().text()).toBe('<h1>alice</h1>');
          expect(await memory.deletePattern('page:*')).toBe(1);
          expect(await disk.deletePattern('page:*')).toBe(0);
        },
      );

      specTest(
        'keeps a page rendered for a user in memory under the page own key too',
        {
          feature: 'typescript/web-application-delivery',
          requirement: 'cache-isolation',
          check: 'a-page-rendered-for-a-user-stays-in-memory-whatever-its-key',
        },
        async () => {
          const renderer = mock(async () => new HttpResponse('<h1>news</h1>'));
          // The page embeds the security context of its user, whatever key it is cached under.
          await wrapPageWithCache(renderer, '/news', { ttl: 60_000, key: () => 'news' })(
            createMockContext({ user: { sub: 'alice', roles: ['admin'] } }),
          );

          expect(await memory.deletePattern('page:news')).toBe(1);
          expect(await disk.deletePattern('page:news')).toBe(0);
        },
      );

      specTest(
        'writes a page every visitor shares to disk',
        {
          feature: 'typescript/web-application-delivery',
          requirement: 'cache-isolation',
          check: 'a-page-every-visitor-shares-is-written-to-disk',
        },
        async () => {
          const renderer = mock(async () => new HttpResponse('<h1>shared</h1>'));
          await wrapPageWithCache(renderer, '/home', { ttl: 60_000 })(createMockContext());
          await wrapPageWithCache(renderer, '/news', { ttl: 60_000, key: () => 'news' })(createMockContext());

          expect(await disk.deletePattern('page:/home:*')).toBe(1);
          expect(await disk.deletePattern('page:news')).toBe(1);

          // After a restart the memory is empty: the page is served from disk, not rendered again.
          await memory.clear();
          const served = (await wrapPageWithCache(renderer, '/about', { ttl: 60_000 })(
            createMockContext(),
          )) as HttpResponse;
          await memory.clear();
          const restarted = (await wrapPageWithCache(renderer, '/about', { ttl: 60_000 })(
            createMockContext(),
          )) as HttpResponse;
          expect(await served.get().text()).toBe('<h1>shared</h1>');
          expect(await restarted.get().text()).toBe('<h1>shared</h1>');
          expect(renderer).toHaveBeenCalledTimes(3);
        },
      );

      specTest(
        'serves a cache hit from the stored frozen page, without a copy',
        {
          feature: 'typescript/web-application-delivery',
          requirement: 'cache-isolation',
          check: 'a-cache-hit-serves-the-frozen-page-without-a-copy',
        },
        async () => {
          const stored = new Map<string, unknown>();
          const recording = new InMemoryCacheStorage();
          const set = recording.set.bind(recording);
          recording.set = (key, value, ttl) => {
            stored.set(key, value);
            return set(key, value, ttl);
          };
          setCacheStorage(recording);

          const renderer = mock(async () => new HttpResponse('<h1>page</h1>'));
          const alice = createMockContext({ user: { sub: 'alice' } });
          await wrapPageWithCache(renderer, '/dashboard', { ttl: 60_000 })(alice);
          await wrapPageWithCache(renderer, '/home', { ttl: 60_000 })(createMockContext());
          expect(stored.size).toBe(2);

          const clone = spyOn(globalThis, 'structuredClone');
          try {
            for (const [key, entry] of stored) {
              // Strings and a number in a frozen object: nothing a reader can change.
              expect(Object.isFrozen(entry)).toBe(true);
              expect(Object.values(entry as object).every((field) => typeof field !== 'object')).toBe(true);
              // Each hit returns the stored entry itself.
              expect((await recording.get(key))?.value).toBe(entry);
              expect((await recording.get(key))?.value).toBe(entry);
            }
            const hit = (await wrapPageWithCache(renderer, '/dashboard', { ttl: 60_000 })(alice)) as HttpResponse;
            expect(await hit.get().text()).toBe('<h1>page</h1>');
            expect(renderer).toHaveBeenCalledTimes(2);
            expect(clone).not.toHaveBeenCalled();
          } finally {
            clone.mockRestore();
          }
        },
      );
    });

    specTest(
      'uses a stable user fingerprint for equivalent claims objects',
      {
        feature: 'typescript/web-application-delivery',
        requirement: 'cache-isolation',
        check: 'the-user-fingerprint-is-stable-for-equivalent-claims',
      },
      async () => {
        let n = 0;
        const renderer = mock(async () => new HttpResponse(`<h1>render-${++n}</h1>`));
        const wrapped = wrapPageWithCache(renderer, '/dashboard', { ttl: 60_000 });

        const first = createMockContext({
          user: { sub: 'alice', roles: ['admin'], profile: { b: 2, a: 1 } },
        });
        const sameClaimsDifferentOrder = createMockContext({
          user: { profile: { a: 1, b: 2 }, roles: ['admin'], sub: 'alice' },
        });

        const firstRes = (await wrapped(first)) as HttpResponse;
        const secondRes = (await wrapped(sameClaimsDifferentOrder)) as HttpResponse;

        expect(renderer).toHaveBeenCalledTimes(1);
        expect(await firstRes?.get().text()).toBe('<h1>render-1</h1>');
        expect(await secondRes?.get().text()).toBe('<h1>render-1</h1>');
      },
    );

    specTest(
      'keys the default cache by query parameters to avoid stale loader hydration data',
      {
        feature: 'typescript/web-application-delivery',
        requirement: 'cache-isolation',
        check: 'the-default-page-cache-key-includes-the-query-string',
      },
      async () => {
        let n = 0;
        const renderer = mock(async () => new HttpResponse(`<h1>render-${++n}</h1>`));
        const wrapped = wrapPageWithCache(renderer, '/search', { ttl: 60_000 });

        const alpha = createMockContext({ queryParams: () => ({ q: 'alpha' }) });
        const beta = createMockContext({ queryParams: () => ({ q: 'beta' }) });

        const alphaRes = (await wrapped(alpha)) as HttpResponse;
        const betaRes = (await wrapped(beta)) as HttpResponse;

        expect(renderer).toHaveBeenCalledTimes(2);
        expect(await alphaRes?.get().text()).toBe('<h1>render-1</h1>');
        expect(await betaRes?.get().text()).toBe('<h1>render-2</h1>');
      },
    );

    specTest(
      'does not cache redirect responses',
      {
        feature: 'typescript/web-application-delivery',
        requirement: 'cache-isolation',
        check: 'a-redirect-is-never-cached',
      },
      async () => {
        const renderer = mock(async () => HttpResponse.redirect('/login', 302));
        const wrapped = wrapPageWithCache(renderer, '/private', { ttl: 60_000 });
        const ctx = createMockContext();

        const first = (await wrapped(ctx)) as HttpResponse;
        const second = (await wrapped(ctx)) as HttpResponse;

        expect(renderer).toHaveBeenCalledTimes(2);
        expect(first?.redirected).toBe(true);
        expect(second?.redirected).toBe(true);
      },
    );

    describe('CSP nonce', () => {
      const NONCE_RENDERED = 'cmVuZGVyZWQtbm9uY2UtMDE=';
      const nonceOf = (ctx: unknown) => (ctx as Record<string, unknown>)[CSP_NONCE_CONTEXT_KEY];

      // A renderer that publishes its nonce and stamps it on two scripts, as the page renderer does.
      function noncedRenderer() {
        return mock(async (ctx: unknown) => {
          (ctx as Record<string, unknown>)[CSP_NONCE_CONTEXT_KEY] = NONCE_RENDERED;
          return new HttpResponse(
            `<script nonce="${NONCE_RENDERED}">boot()</script><script type="module" nonce="${NONCE_RENDERED}" src="/h.js"></script>`,
          );
        });
      }

      it('keeps the rendered nonce for the request that rendered the page', async () => {
        const wrapped = wrapPageWithCache(noncedRenderer(), '/nonced', { ttl: 60_000 });
        const ctx = createMockContext();

        const html = await ((await wrapped(ctx)) as HttpResponse).get().text();

        expect(nonceOf(ctx)).toBe(NONCE_RENDERED);
        expect(html).toContain(`nonce="${NONCE_RENDERED}"`);
      });

      it('gives every cache hit a fresh nonce, published and stamped on every script', async () => {
        const renderer = noncedRenderer();
        const wrapped = wrapPageWithCache(renderer, '/nonced', { ttl: 60_000 });
        await wrapped(createMockContext());

        const seen = new Set<unknown>([NONCE_RENDERED]);
        for (let i = 0; i < 3; i++) {
          const ctx = createMockContext();
          const html = await ((await wrapped(ctx)) as HttpResponse).get().text();
          const nonce = nonceOf(ctx) as string;
          expect(typeof nonce).toBe('string');
          expect(seen.has(nonce)).toBe(false);
          seen.add(nonce);
          expect([...html.matchAll(/nonce="([^"]*)"/g)].map((m) => m[1])).toEqual([nonce, nonce]);
        }
        expect(renderer).toHaveBeenCalledTimes(1);
      });

      it('gives a request that waited on another render its own nonce', async () => {
        const wrapped = wrapPageWithCache(noncedRenderer(), '/nonced', { ttl: 60_000 });
        const first = createMockContext();
        const second = createMockContext();

        const [a, b] = await Promise.all([wrapped(first), wrapped(second)]);
        const htmlA = await (a as HttpResponse).get().text();
        const htmlB = await (b as HttpResponse).get().text();

        expect(nonceOf(first)).not.toBe(nonceOf(second));
        expect(htmlA).toContain(`nonce="${nonceOf(first)}"`);
        expect(htmlB).toContain(`nonce="${nonceOf(second)}"`);
      });

      it('serves a page rendered without a nonce unchanged', async () => {
        const wrapped = wrapPageWithCache(
          mock(async () => new HttpResponse('<h1>plain</h1>')),
          '/plain',
          { ttl: 60_000 },
        );
        await wrapped(createMockContext());
        const ctx = createMockContext();

        const html = await ((await wrapped(ctx)) as HttpResponse).get().text();

        expect(html).toBe('<h1>plain</h1>');
        expect(nonceOf(ctx)).toBeUndefined();
      });
    });

    describe('CSRF token', () => {
      const tokenOf = (ctx: unknown) => (ctx as Record<string, unknown>)[CSRF_TOKEN_CONTEXT_KEY];
      const withToken = (token: string) => createMockContext({ [CSRF_TOKEN_CONTEXT_KEY]: token });
      const fieldsOf = (html: string) => [...html.matchAll(/name="_csrf" value="([^"]*)"/g)].map((m) => m[1]);
      const tokensOf = (html: string) => fieldsOf(html).map(unmaskCsrfToken);

      // A renderer that writes the request's CSRF token twice, as `<CsrfInput />` does, and records each HTML.
      function tokenRenderer(rendered: string[] = []) {
        return mock(async (ctx: unknown) => {
          const token = renderedCsrfToken(ctx as never);
          const field = typeof token === 'string' ? `<input type="hidden" name="_csrf" value="${token}"/>` : '';
          const html = `<form>${field}${field}</form>`;
          rendered.push(html);
          return new HttpResponse(html);
        });
      }

      it('gives each request its own token, the request that rendered the page included', async () => {
        const renderer = tokenRenderer();
        const wrapped = wrapPageWithCache(renderer, '/form', { ttl: 60_000 });

        for (const token of ['token-a', 'token-b', 'token-c']) {
          const html = await ((await wrapped(withToken(token))) as HttpResponse).get().text();
          expect(tokensOf(html)).toEqual([token, token]);
        }
        expect(renderer).toHaveBeenCalledTimes(1);
      });

      specTest(
        'masks the token anew on each hit of the same visitor',
        {
          feature: 'typescript/web-application-delivery',
          requirement: 'csrf-and-csp',
          check: 'each-response-renders-a-fresh-csrf-mask',
        },
        async () => {
          const wrapped = wrapPageWithCache(tokenRenderer(), '/form', { ttl: 60_000 });

          const first = await ((await wrapped(withToken('token-a'))) as HttpResponse).get().text();
          const second = await ((await wrapped(withToken('token-a'))) as HttpResponse).get().text();

          expect(fieldsOf(first)[0]).not.toBe(fieldsOf(second)[0]);
          expect(first).not.toContain('token-a');
          expect(tokensOf(first)).toEqual(['token-a', 'token-a']);
          expect(tokensOf(second)).toEqual(['token-a', 'token-a']);
        },
      );

      it('never stores the token of the request that rendered the page', async () => {
        const rendered: string[] = [];
        const wrapped = wrapPageWithCache(tokenRenderer(rendered), '/form', { ttl: 60_000 });
        const ctx = withToken('token-a');

        await wrapped(ctx);
        const stored = await cache('page')
          .for('/form:::anon')
          .fetch(async () => ({ html: '' }));

        expect(rendered.join('')).not.toContain('token-a');
        expect(JSON.stringify(stored)).not.toContain('token-a');
        expect(tokenOf(ctx)).toBe('token-a');
      });

      it("never stores the token a loader reads from the middleware's slot", async () => {
        // A renderer that writes the raw slot, as a loader or a handler can.
        const rawRenderer = mock(async (ctx: unknown) => {
          const token = tokenOf(ctx);
          return new HttpResponse(`<p data-token="${typeof token === 'string' ? token : ''}"></p>`);
        });
        const wrapped = wrapPageWithCache(rawRenderer, '/raw', { ttl: 60_000 });

        const first = await ((await wrapped(withToken('token-a'))) as HttpResponse).get().text();
        const second = await ((await wrapped(withToken('token-b'))) as HttpResponse).get().text();
        const stored = await cache('page')
          .for('/raw:::anon')
          .fetch(async () => ({ html: '' }));

        expect(rawRenderer).toHaveBeenCalledTimes(1);
        expect(JSON.stringify(stored)).not.toContain('token-a');
        expect(second).not.toContain('token-a');
        expect(unmaskCsrfToken(/data-token="([^"]*)"/.exec(first)?.[1])).toBe('token-a');
        expect(unmaskCsrfToken(/data-token="([^"]*)"/.exec(second)?.[1])).toBe('token-b');
      });

      it('gives a request that waited on another render its own token', async () => {
        const wrapped = wrapPageWithCache(tokenRenderer(), '/form', { ttl: 60_000 });

        const [a, b] = await Promise.all([wrapped(withToken('token-a')), wrapped(withToken('token-b'))]);

        expect(tokensOf(await (a as HttpResponse).get().text())).toEqual(['token-a', 'token-a']);
        expect(tokensOf(await (b as HttpResponse).get().text())).toEqual(['token-b', 'token-b']);
      });

      it("escapes the token of the request's cookie", async () => {
        const wrapped = wrapPageWithCache(tokenRenderer(), '/form', { ttl: 60_000 });
        await wrapped(withToken('token-a'));
        const ctx = createMockContext({ headers: new Headers({ Cookie: '_csrf="><script>x()</script>' }) });

        const html = await ((await wrapped(ctx)) as HttpResponse).get().text();

        expect(html).not.toContain('<script>');
        expect(fieldsOf(html)).toEqual([
          '&quot;&gt;&lt;script&gt;x()&lt;/script&gt;',
          '&quot;&gt;&lt;script&gt;x()&lt;/script&gt;',
        ]);
      });

      it('serves a page rendered without a token unchanged', async () => {
        const rendered: string[] = [];
        const wrapped = wrapPageWithCache(tokenRenderer(rendered), '/form', { ttl: 60_000 });

        await wrapped(createMockContext());
        const html = await ((await wrapped(withToken('token-b'))) as HttpResponse).get().text();

        expect(html).toBe('<form></form>');
        expect(rendered).toEqual(['<form></form>']);
      });
    });
  });
});
