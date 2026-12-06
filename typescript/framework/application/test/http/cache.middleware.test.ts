import { describe, expect, it } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import {
  CacheMiddleware,
  buildCacheControl,
  computeETag,
  isSharedCacheControl,
  PRIVATE_RESPONSE_CONTEXT_KEY,
  privateCacheControl,
  SHARED_CACHE_CONTEXT_KEY,
} from '../../src/http/cache.middleware';
import { http } from '../../src/http/http.plugin';
import { HttpResponse } from '../../src/http/http-response';
import { application } from '../../src/application';

describe('buildCacheControl', () => {
  it('returns raw cacheControl string when provided', () => {
    expect(buildCacheControl({ cacheControl: 'no-store' })).toBe('no-store');
  });

  it('builds public max-age directive', () => {
    expect(buildCacheControl({ maxAge: 3600 })).toBe('public, max-age=3600');
  });

  it('builds private max-age directive', () => {
    expect(buildCacheControl({ privateMaxAge: 600 })).toBe('private, max-age=600');
  });

  it('appends s-maxage', () => {
    expect(buildCacheControl({ maxAge: 60, sMaxAge: 3600 })).toBe('public, max-age=60, s-maxage=3600');
  });

  it('appends stale-while-revalidate', () => {
    expect(buildCacheControl({ maxAge: 60, staleWhileRevalidate: 86_400 })).toBe(
      'public, max-age=60, stale-while-revalidate=86400',
    );
  });

  specTest(
    'combines all shorthands',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'http-cache-control',
      check: 'shared-and-stale-directives-are-appended',
    },
    () => {
      expect(buildCacheControl({ maxAge: 60, sMaxAge: 300, staleWhileRevalidate: 3600 })).toBe(
        'public, max-age=60, s-maxage=300, stale-while-revalidate=3600',
      );
    },
  );

  specTest(
    'prefers cacheControl string over shorthands',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'http-cache-control',
      check: 'a-raw-cache-control-string-wins',
    },
    () => {
      expect(buildCacheControl({ cacheControl: 'private, no-cache', maxAge: 3600 })).toBe('private, no-cache');
    },
  );

  it('returns empty string when no options provided', () => {
    expect(buildCacheControl({})).toBe('');
  });

  specTest(
    'prefers privateMaxAge over maxAge when both provided',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'http-cache-control',
      check: 'private-max-age-wins-over-max-age',
    },
    () => {
      expect(buildCacheControl({ privateMaxAge: 300, maxAge: 600 })).toBe('private, max-age=300');
    },
  );
});

describe('computeETag', () => {
  specTest(
    'returns a quoted string',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'http-conditional-request',
      check: 'a-computed-etag-is-quoted-and-deterministic',
    },
    () => {
      const etag = computeETag('hello');
      expect(etag.startsWith('"')).toBe(true);
      expect(etag.endsWith('"')).toBe(true);
    },
  );

  specTest(
    'produces deterministic output',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'http-conditional-request',
      check: 'a-computed-etag-is-quoted-and-deterministic',
    },
    () => {
      expect(computeETag('test-data')).toBe(computeETag('test-data'));
    },
  );

  specTest(
    'produces different output for different inputs',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'http-conditional-request',
      check: 'a-computed-etag-is-quoted-and-deterministic',
    },
    () => {
      expect(computeETag('data-a')).not.toBe(computeETag('data-b'));
    },
  );
});

describe('CacheMiddleware', () => {
  specTest(
    'sets Cache-Control header on response',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'http-cache-control',
      check: 'the-middleware-sets-the-built-cache-control',
    },
    async () => {
      const httpPlugin = http({ port: 0 });
      httpPlugin.use(CacheMiddleware({ maxAge: 3600 }));
      httpPlugin.get('/test', () => 'ok');

      const app = application().use(httpPlugin);
      await app.start();

      const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;
      const res = await fetch(`${baseUrl}/test`);
      expect(res.headers.get('Cache-Control')).toBe('public, max-age=3600');

      await app.stop();
    },
  );

  it('sets private Cache-Control header', async () => {
    const httpPlugin = http({ port: 0 });
    httpPlugin.use(CacheMiddleware({ privateMaxAge: 600 }));
    httpPlugin.get('/test', () => 'ok');

    const app = application().use(httpPlugin);
    await app.start();

    const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;
    const res = await fetch(`${baseUrl}/test`);
    expect(res.headers.get('Cache-Control')).toBe('private, max-age=600');

    await app.stop();
  });

  specTest(
    'returns 304 when ETag matches If-None-Match',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'http-conditional-request',
      check: 'a-matching-if-none-match-receives-304',
    },
    async () => {
      const httpPlugin = http({ port: 0 });
      httpPlugin.use(CacheMiddleware({ etag: true }));
      httpPlugin.get('/test', () => {
        const body = JSON.stringify({ data: 'test' });
        const etag = computeETag(body);
        return new HttpResponse(body, { headers: { ETag: etag, 'Content-Type': 'application/json' } });
      });

      const app = application().use(httpPlugin);
      await app.start();

      const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;

      // First request to get the ETag
      const res1 = await fetch(`${baseUrl}/test`);
      const etag = res1.headers.get('ETag');
      expect(etag).toBeTruthy();

      // Second request with If-None-Match
      const res2 = await fetch(`${baseUrl}/test`, {
        headers: { 'If-None-Match': etag! },
      });
      expect(res2.status).toBe(304);
      expect(res2.headers.get('ETag')).toBe(etag);

      await app.stop();
    },
  );

  specTest(
    'cancels a streamed response replaced by 304',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'http-conditional-request',
      check: 'a-streamed-body-replaced-by-304-is-canceled',
    },
    async () => {
      let canceled = 0;
      const etag = '"stream"';
      const context = {
        headers: new Headers({ 'If-None-Match': etag }),
      } as Parameters<ReturnType<typeof CacheMiddleware>>[0];
      const response = await CacheMiddleware({ etag: true })(
        context,
        async () =>
          new HttpResponse(
            new ReadableStream<Uint8Array>({
              cancel() {
                canceled++;
              },
            }),
            { headers: { ETag: etag } },
          ),
      );
      expect(response?.status).toBe(304);
      expect(canceled).toBe(1);
    },
  );

  specTest(
    'does not set Cache-Control when no options match',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'http-cache-control',
      check: 'no-option-sets-no-cache-control',
    },
    async () => {
      const httpPlugin = http({ port: 0 });
      httpPlugin.use(CacheMiddleware({}));
      httpPlugin.get('/test', () => 'ok');

      const app = application().use(httpPlugin);
      await app.start();

      const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;
      const res = await fetch(`${baseUrl}/test`);
      expect(res.headers.get('Cache-Control')).toBeNull();

      await app.stop();
    },
  );
});

describe('shared cache slot', () => {
  it('names the Cache-Control values a shared cache may store', () => {
    expect(isSharedCacheControl(buildCacheControl({ maxAge: 300 }))).toBe(true);
    expect(isSharedCacheControl(buildCacheControl({ sMaxAge: 300 }))).toBe(true);
    expect(isSharedCacheControl('max-age=60')).toBe(true);
    expect(isSharedCacheControl('Public')).toBe(true);
    expect(isSharedCacheControl(buildCacheControl({ privateMaxAge: 300 }))).toBe(false);
    expect(isSharedCacheControl('no-store')).toBe(false);
    expect(isSharedCacheControl('public, no-store')).toBe(false);
    expect(isSharedCacheControl('')).toBe(false);
  });

  it('sets the slot before the handler runs, only for a shared response', async () => {
    const seen: unknown[] = [];
    const next = (ctx: Record<string, unknown>) => async () => {
      seen.push(ctx[SHARED_CACHE_CONTEXT_KEY]);
      return new HttpResponse('ok');
    };
    for (const options of [{ maxAge: 300 }, { privateMaxAge: 300 }]) {
      const ctx: Record<string, unknown> = {};
      await CacheMiddleware(options)(ctx as never, next(ctx) as never);
    }
    expect(seen).toEqual([true, undefined]);
  });
});

describe('private response slot', () => {
  /** The Cache-Control CacheMiddleware sends when the handler does or does not mark its response private. */
  async function sent(options: Parameters<typeof CacheMiddleware>[0], markPrivate: boolean): Promise<string | null> {
    const ctx: Record<string, unknown> = { headers: new Headers() };
    const res = await CacheMiddleware(options)(
      ctx as never,
      (async () => {
        if (markPrivate) ctx[PRIVATE_RESPONSE_CONTEXT_KEY] = true;
        return new HttpResponse('ok');
      }) as never,
    );
    return (res as HttpResponse).getHeader('Cache-Control') ?? null;
  }

  specTest(
    'sends a response its handler marks private with a Cache-Control no shared cache stores',
    {
      feature: 'typescript/cache-lifecycle',
      requirement: 'http-cache-control',
      check: 'a-private-response-is-never-stored-by-a-shared-cache',
    },
    async () => {
      const shared = { maxAge: 60, sMaxAge: 600, staleWhileRevalidate: 30 };
      expect(await sent(shared, true)).toBe('private, max-age=60, stale-while-revalidate=30');
      expect(await sent({ sMaxAge: 600 }, true)).toBe('private, no-cache');
      expect(await sent({ cacheControl: 'public, max-age=60, proxy-revalidate' }, true)).toBe('private, max-age=60');
      expect(await sent(shared, false)).toBe('public, max-age=60, s-maxage=600, stale-while-revalidate=30');
      expect(await sent({ privateMaxAge: 60 }, true)).toBe('private, max-age=60');
      expect(await sent({ cacheControl: 'no-store' }, true)).toBe('no-store');
    },
  );

  it('keeps every directive a browser cache reads, and adds no-cache when no max-age remains', () => {
    expect(privateCacheControl('max-age=60')).toBe('private, max-age=60');
    expect(privateCacheControl('public, max-age=60, must-revalidate, immutable')).toBe(
      'private, max-age=60, must-revalidate, immutable',
    );
    expect(privateCacheControl('Public, S-MaxAge=60, stale-if-error=300')).toBe(
      'private, stale-if-error=300, no-cache',
    );
    expect(privateCacheControl('public, s-maxage=60, no-cache')).toBe('private, no-cache');
    expect(isSharedCacheControl(privateCacheControl('public, max-age=60, s-maxage=600'))).toBe(false);
  });
});
