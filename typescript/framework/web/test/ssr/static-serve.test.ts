import { afterEach, describe, expect, it } from 'bun:test';
import { mkdtempSync, writeFileSync, mkdirSync, rmSync, symlinkSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import type { CacheStorage, HttpRequestContext } from '@putnami/application';
import {
  clearCache,
  getCacheStorage,
  InMemoryCacheStorage,
  LayeredCacheStorage,
  setCacheStorage,
} from '@putnami/application';
import { specTest } from '@putnami/runtime/spectest';
import { clearTagRegistry, revalidateTag, staticServeHandler, tagsFor } from '../../src/ssr/static-serve.utils';
import type { StaticRenderResult } from '../../src/ssr/static-render';
import { STATIC_BUILD_VERSION_FILE } from '../../src/ssr/static-build-version';
import { prerenderedPath } from '../../src/shared/context-slots';

function ctxFor(pathname: string, params: Record<string, string> = {}): HttpRequestContext {
  return {
    url: `http://localhost${pathname}`,
    req: { url: `http://localhost${pathname}` },
    params,
  } as unknown as HttpRequestContext;
}

function tempStaticDir(files: Record<string, string>): string {
  const dir = mkdtempSync(join(tmpdir(), 'putnami-static-'));
  for (const [rel, content] of Object.entries(files)) {
    const full = join(dir, rel);
    mkdirSync(join(full, '..'), { recursive: true });
    writeFileSync(full, content);
  }
  return dir;
}

afterEach(async () => {
  clearTagRegistry();
  await clearCache();
});

describe('staticServeHandler — SSG', () => {
  it('serves the pre-rendered HTML file', async () => {
    const dir = tempStaticDir({ 'index.html': '<html>PREBUILT</html>' });
    const handler = staticServeHandler({
      route: '/',
      staticConfig: { mode: 'ssg' },
      staticDir: dir,
      render: async () => ({ html: 'LIVE', status: 200 }) as StaticRenderResult,
    });

    const res = (await handler(ctxFor('/'))) as { get: () => Response };
    const text = await res.get().text();
    expect(text).toContain('PREBUILT');
    rmSync(dir, { recursive: true, force: true });
  });

  it('renders live when the path was not pre-built', async () => {
    const dir = tempStaticDir({ 'index.html': '<html>PREBUILT</html>' });
    const handler = staticServeHandler({
      route: '/tasks/:id',
      staticConfig: { mode: 'ssg' },
      staticDir: dir,
      render: async (pathname) => ({ html: `LIVE ${pathname}`, status: 200 }) as StaticRenderResult,
    });

    const res = (await handler(ctxFor('/tasks/99', { id: '99' }))) as { get: () => Response };
    const text = await res.get().text();
    expect(text).toContain('LIVE /tasks/99');
    rmSync(dir, { recursive: true, force: true });
  });

  it('reads and restamps a pre-rendered page once, then serves it from memory', async () => {
    const dir = tempStaticDir({
      'index.html': '<footer>v0.1.0-rendered</footer>',
      [STATIC_BUILD_VERSION_FILE]: JSON.stringify({ version: '0.1.0-rendered' }),
    });
    let restamps = 0;
    let renders = 0;
    const handler = staticServeHandler({
      route: '/',
      staticConfig: { mode: 'ssg' },
      staticDir: dir,
      render: async () => {
        renders++;
        return { html: 'LIVE', status: 200 } as StaticRenderResult;
      },
      currentVersion: () => {
        restamps++;
        return '0.1.0-running';
      },
    });

    // Concurrent first requests share one read.
    const first = (await Promise.all([handler(ctxFor('/')), handler(ctxFor('/'))])) as { get: () => Response }[];
    for (const res of first) expect(await res.get().text()).toBe('<footer>v0.1.0-running</footer>');

    // The file changes, then disappears: the page is no longer read from disk.
    writeFileSync(join(dir, 'index.html'), '<footer>CHANGED</footer>');
    const second = (await handler(ctxFor('/'))) as { get: () => Response };
    expect(await second.get().text()).toBe('<footer>v0.1.0-running</footer>');
    rmSync(join(dir, 'index.html'));
    const third = (await handler(ctxFor('/'))) as { get: () => Response };
    expect(await third.get().text()).toBe('<footer>v0.1.0-running</footer>');

    expect(restamps).toBe(1);
    expect(renders).toBe(0);
    rmSync(dir, { recursive: true, force: true });
  });

  it('keeps each pre-rendered pathname apart and keeps no path missing from the build', async () => {
    const dir = tempStaticDir({ 'tasks/1.html': '<html>ONE</html>' });
    let renders = 0;
    const handler = staticServeHandler({
      route: '/tasks/:id',
      staticConfig: { mode: 'ssg' },
      staticDir: dir,
      render: async (pathname) => {
        renders++;
        return { html: `LIVE ${pathname}`, status: 200 } as StaticRenderResult;
      },
    });

    for (let i = 0; i < 2; i++) {
      const missing = (await handler(ctxFor('/tasks/2', { id: '2' }))) as { get: () => Response };
      expect(await missing.get().text()).toBe('LIVE /tasks/2');
    }
    expect(renders).toBe(2);

    const one = (await handler(ctxFor('/tasks/1', { id: '1' }))) as { get: () => Response };
    expect(await one.get().text()).toBe('<html>ONE</html>');

    // Pathnames that name the same file share its one read.
    writeFileSync(join(dir, 'tasks/1.html'), '<html>CHANGED</html>');
    const slash = (await handler(ctxFor('/tasks/1/', { id: '1' }))) as { get: () => Response };
    expect(await slash.get().text()).toBe('<html>ONE</html>');

    // A missing path is looked up again: a file written later is served.
    writeFileSync(join(dir, 'tasks/2.html'), '<html>TWO</html>');
    const two = (await handler(ctxFor('/tasks/2', { id: '2' }))) as { get: () => Response };
    expect(await two.get().text()).toBe('<html>TWO</html>');
    expect(renders).toBe(2);
    rmSync(dir, { recursive: true, force: true });
  });

  it('serves a page reached under another name without keeping it', async () => {
    const dir = tempStaticDir({ 'post.html': '<html>POST</html>' });
    symlinkSync(join(dir, 'post.html'), join(dir, 'alias.html'));
    const handler = staticServeHandler({
      route: '/:slug',
      staticConfig: { mode: 'ssg' },
      staticDir: dir,
      render: async () => ({ html: 'LIVE', status: 200 }) as StaticRenderResult,
    });

    const alias = (await handler(ctxFor('/alias', { slug: 'alias' }))) as { get: () => Response };
    expect(await alias.get().text()).toBe('<html>POST</html>');
    const post = (await handler(ctxFor('/post', { slug: 'post' }))) as { get: () => Response };
    expect(await post.get().text()).toBe('<html>POST</html>');

    // The page is kept under the name the build wrote, and read again under the other one.
    writeFileSync(join(dir, 'post.html'), '<html>CHANGED</html>');
    const again = (await handler(ctxFor('/alias', { slug: 'alias' }))) as { get: () => Response };
    expect(await again.get().text()).toBe('<html>CHANGED</html>');
    const kept = (await handler(ctxFor('/post', { slug: 'post' }))) as { get: () => Response };
    expect(await kept.get().text()).toBe('<html>POST</html>');
    rmSync(dir, { recursive: true, force: true });
  });

  it('renders a request the build output does not apply to once, apart from the build output', async () => {
    const dir = tempStaticDir({ 'fr.html': '<html>PREBUILT</html>' });
    let renders = 0;
    const handler = staticServeHandler({
      route: '/fr',
      staticConfig: { mode: 'ssg' },
      staticDir: dir,
      render: async () => ({ html: 'BUILD', status: 200 }) as StaticRenderResult,
      renderLive: () => async (pathname) => {
        renders++;
        return { html: `PREFIX ${pathname}`, status: 200 } as StaticRenderResult;
      },
    });

    for (let i = 0; i < 2; i++) {
      const res = (await handler(ctxFor('/fr'))) as { get: () => Response };
      expect(await res.get().text()).toBe('PREFIX /fr');
    }
    expect(renders).toBe(1);
    rmSync(dir, { recursive: true, force: true });
  });

  it('keeps no live render that is not a page', async () => {
    const dir = tempStaticDir({});
    let renders = 0;
    const handler = staticServeHandler({
      route: '/docs/*',
      staticConfig: { mode: 'ssg' },
      staticDir: dir,
      render: async () => ({ html: 'BUILD', status: 200 }) as StaticRenderResult,
      renderLive: () => async () => {
        renders++;
        return { html: 'missing', status: 404 } as StaticRenderResult;
      },
    });

    for (let i = 0; i < 2; i++) {
      const res = (await handler(ctxFor('/docs/picked-by-the-client'))) as { get: () => Response };
      expect(res.get().status).toBe(404);
    }
    expect(renders).toBe(2);
    rmSync(dir, { recursive: true, force: true });
  });

  it('propagates a loader-driven redirect from the live fallback (e.g. legacy URLs)', async () => {
    const dir = tempStaticDir({});
    const handler = staticServeHandler({
      route: '/docs/*',
      staticConfig: { mode: 'ssg' },
      staticDir: dir,
      render: async () =>
        ({ html: '', status: 301, redirectLocation: '/docs/frameworks/typescript' }) as StaticRenderResult,
    });

    const res = (await handler(ctxFor('/docs/framework', { '*': 'framework' }))) as { get: () => Response };
    const response = res.get();
    expect(response.status).toBe(301);
    expect(response.headers.get('location')).toBe('/docs/frameworks/typescript');
    rmSync(dir, { recursive: true, force: true });
  });
});

describe('staticServeHandler — ISR', () => {
  it('serves the build output first, then renders fresh after tag revalidation', async () => {
    const dir = tempStaticDir({ 'index.html': '<html>BUILD</html>' });
    let renders = 0;
    const handler = staticServeHandler({
      route: '/',
      staticConfig: { mode: 'isr', revalidate: { tags: ['posts'] } },
      staticDir: dir,
      render: async () => {
        renders += 1;
        return { html: `FRESH ${renders}`, status: 200 } as StaticRenderResult;
      },
    });

    const first = await (handler(ctxFor('/')) as Promise<{ get: () => Response }>);
    expect(await first.get().text()).toContain('BUILD');

    // Same request again — still cached build output, no render.
    const second = await (handler(ctxFor('/')) as Promise<{ get: () => Response }>);
    expect(await second.get().text()).toContain('BUILD');
    expect(renders).toBe(0);

    // The route registered itself under the tag.
    expect(tagsFor('posts')).toContain('/:/');

    // Revalidate the tag → next request renders fresh.
    const evicted = await revalidateTag('posts');
    expect(evicted).toBeGreaterThan(0);

    const third = await (handler(ctxFor('/')) as Promise<{ get: () => Response }>);
    expect(await third.get().text()).toContain('FRESH 1');
    rmSync(dir, { recursive: true, force: true });
  });

  it('caches a rendered page frozen with its script hashes, so the cache keeps it without a copy', async () => {
    const dir = tempStaticDir({});
    const handler = staticServeHandler({
      route: '/',
      staticConfig: { mode: 'isr', revalidate: { tags: ['posts'] } },
      staticDir: dir,
      render: async () => ({ html: 'FRESH', status: 200, scriptHashes: ["'sha256-x'"] }) as StaticRenderResult,
    });

    await (handler(ctxFor('/')) as Promise<unknown>);

    const first = await getCacheStorage().get<{ scriptHashes: string[] }>('web-static:/:/');
    expect(Object.isFrozen(first?.value)).toBe(true);
    expect(Object.isFrozen(first?.value.scriptHashes)).toBe(true);
    // Two hits read the same object: no copy of the document.
    expect((await getCacheStorage().get('web-static:/:/'))?.value).toBe(first?.value);
    rmSync(dir, { recursive: true, force: true });
  });

  it('renders once for 64 concurrent requests after a tag revalidation, also when a cache read answers late', async () => {
    // A slower cache layer, as the disk is under load: while the test holds
    // its reads, each one answers a miss only when the test releases it.
    const heldReads: (() => void)[] = [];
    let holding = false;
    let slowReads = 0;
    const slowLayer: CacheStorage = {
      get: () => {
        if (!holding) return Promise.resolve(undefined);
        slowReads += 1;
        return new Promise((resolve) => heldReads.push(() => resolve(undefined)));
      },
      set: async () => {},
      delete: async () => {},
      deletePattern: async () => 0,
      clear: async () => {},
    };
    const previous = getCacheStorage();
    setCacheStorage(new LayeredCacheStorage([new InMemoryCacheStorage(), slowLayer]));
    const dir = tempStaticDir({});
    try {
      let renders = 0;
      const handler = staticServeHandler({
        route: '/',
        staticConfig: { mode: 'isr', revalidate: { tags: ['posts'] } },
        staticDir: dir,
        render: async () => {
          renders += 1;
          return { html: `FRESH ${renders}`, status: 200 } as StaticRenderResult;
        },
      });
      await handler(ctxFor('/'));
      await revalidateTag('posts');
      renders = 0;

      holding = true;
      const readers = Array.from({ length: 64 }, () => handler(ctxFor('/')) as Promise<{ get: () => Response }>);
      // Let the reads reach the slower layer, past the memory layer.
      await new Promise((resolve) => setTimeout(resolve, 0));
      // The first read answers: the page renders and is cached.
      heldReads.shift()?.();
      await readers[0];
      // Any later read answers the miss it saw before the page was cached.
      for (const release of heldReads.splice(0)) release();
      const bodies = await Promise.all(readers.map(async (reader) => (await reader).get().text()));

      expect(renders).toBe(1);
      // The waiting requests take the first request's read: one read of the slower layer, not one per request.
      expect(slowReads).toBe(1);
      expect(new Set(bodies)).toEqual(new Set(['FRESH 1']));
    } finally {
      holding = false;
      for (const release of heldReads.splice(0)) release();
      setCacheStorage(previous);
      rmSync(dir, { recursive: true, force: true });
    }
  });

  it('revalidateTag returns 0 for unknown tags', async () => {
    expect(await revalidateTag('nope')).toBe(0);
  });

  it('renders live on the first serve when the tag was revalidated before the page was cached', async () => {
    // A content-overlay swap on a cold instance calls revalidateTag('docs')
    // before any request has registered/cached this page. Its build output is
    // now stale, so the first serve must render live rather than cache the
    // prebuilt HTML for a full TTL.
    const dir = tempStaticDir({ 'index.html': '<html>BUILD</html>' });
    let renders = 0;
    const handler = staticServeHandler({
      route: '/',
      staticConfig: { mode: 'isr', revalidate: { seconds: 86_400, tags: ['docs'] } },
      staticDir: dir,
      render: async () => {
        renders += 1;
        return { html: `FRESH ${renders}`, status: 200 } as StaticRenderResult;
      },
    });

    expect(await revalidateTag('docs')).toBe(0); // nothing registered/cached yet

    const first = await (handler(ctxFor('/')) as Promise<{ get: () => Response }>);
    expect(await first.get().text()).toContain('FRESH 1');
    expect(renders).toBe(1);
    rmSync(dir, { recursive: true, force: true });
  });
});

describe('staticServeHandler — build version', () => {
  const recorded = JSON.stringify({ version: '0.1.0-rendered' });

  specTest(
    'serves a pre-rendered page under the running build version',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'static-build-version',
      check: 'an-ssg-page-serves-the-running-version',
    },
    async () => {
      const dir = tempStaticDir({
        'index.html': '<footer>v0.1.0-rendered</footer>',
        [STATIC_BUILD_VERSION_FILE]: recorded,
      });
      const handler = staticServeHandler({
        route: '/',
        staticConfig: { mode: 'ssg' },
        staticDir: dir,
        render: async () => ({ html: 'LIVE', status: 200 }) as StaticRenderResult,
        currentVersion: () => '0.1.0-running',
      });

      const res = (await handler(ctxFor('/'))) as { get: () => Response };
      expect(await res.get().text()).toBe('<footer>v0.1.0-running</footer>');
      rmSync(dir, { recursive: true, force: true });
    },
  );

  specTest(
    'restamps the build output an ISR route serves first',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'static-build-version',
      check: 'an-isr-build-output-serves-the-running-version',
    },
    async () => {
      const dir = tempStaticDir({
        'index.html': '<footer>v0.1.0-rendered</footer>',
        [STATIC_BUILD_VERSION_FILE]: recorded,
      });
      const handler = staticServeHandler({
        route: '/',
        staticConfig: { mode: 'isr', revalidate: { seconds: 3600, tags: ['docs'] } },
        staticDir: dir,
        render: async () => ({ html: 'LIVE', status: 200 }) as StaticRenderResult,
        currentVersion: () => '0.1.0-running',
      });

      const res = await (handler(ctxFor('/')) as Promise<{ get: () => Response }>);
      expect(await res.get().text()).toBe('<footer>v0.1.0-running</footer>');
      rmSync(dir, { recursive: true, force: true });
    },
  );

  it('serves the page as rendered without a running version or a record', async () => {
    const withRecord = tempStaticDir({
      'index.html': '<footer>v0.1.0-rendered</footer>',
      [STATIC_BUILD_VERSION_FILE]: recorded,
    });
    const withoutRecord = tempStaticDir({ 'index.html': '<footer>v0.1.0-rendered</footer>' });
    const render = async () => ({ html: 'LIVE', status: 200 }) as StaticRenderResult;

    const noVersion = staticServeHandler({ route: '/', staticConfig: { mode: 'ssg' }, staticDir: withRecord, render });
    const noRecord = staticServeHandler({
      route: '/',
      staticConfig: { mode: 'ssg' },
      staticDir: withoutRecord,
      render,
      currentVersion: () => '0.1.0-running',
    });

    for (const handler of [noVersion, noRecord]) {
      const res = (await handler(ctxFor('/'))) as { get: () => Response };
      expect(await res.get().text()).toBe('<footer>v0.1.0-rendered</footer>');
    }
    rmSync(withRecord, { recursive: true, force: true });
    rmSync(withoutRecord, { recursive: true, force: true });
  });
});

describe('staticServeHandler — the pre-rendered path', () => {
  const SPEC = {
    feature: 'typescript/web-application-delivery',
    requirement: 'prerendered-page-names-its-path',
  } as const;

  specTest(
    'names the path the build wrote the answered page for',
    { ...SPEC, check: 'a-prerendered-page-names-the-path-it-was-written-for' },
    async () => {
      const dir = tempStaticDir({
        'index.html': '<html>HOME</html>',
        'docs/frameworks/go/http.html': '<html>DOC</html>',
        'blog/hello.html': '<html>POST</html>',
      });
      const isr = tempStaticDir({ 'news.html': '<html>NEWS</html>' });
      const live = async () => ({ html: 'LIVE', status: 200 }) as StaticRenderResult;
      const docs = staticServeHandler({
        route: '/docs/*',
        staticConfig: { mode: 'ssg' },
        staticDir: dir,
        render: live,
      });
      const blog = staticServeHandler({
        route: '/blog/:slug',
        staticConfig: { mode: 'ssg' },
        staticDir: dir,
        render: live,
      });
      const home = staticServeHandler({ route: '/', staticConfig: { mode: 'ssg' }, staticDir: dir, render: live });
      const news = staticServeHandler({
        route: '/news',
        staticConfig: { mode: 'isr', revalidate: { tags: ['news'] } },
        staticDir: isr,
        render: live,
      });
      const mounted = staticServeHandler({
        route: '/docs/*',
        staticConfig: { mode: 'ssg' },
        staticDir: dir,
        basename: '/app',
        render: live,
      });

      const answer = async (handler: typeof docs, path: string) => {
        const ctx = ctxFor(path);
        await handler(ctx);
        return prerenderedPath(ctx);
      };
      expect(await answer(docs, '/docs/frameworks/go/http')).toBe('/docs/frameworks/go/http');
      // A trailing slash reaches the same page, under the path the build wrote it for.
      expect(await answer(docs, '/docs/frameworks/go/http/')).toBe('/docs/frameworks/go/http');
      expect(await answer(blog, '/blog/hello')).toBe('/blog/hello');
      // Repeated slashes reach the page file but name nothing: a client cannot mint values.
      expect(await answer(docs, '/docs///frameworks//go/http')).toBeUndefined();
      expect(await answer(home, '/')).toBe('/');
      // An ISR page names its path from the build output, then once refreshed live.
      expect(await answer(news, '/news')).toBe('/news');
      await revalidateTag('news');
      expect(await answer(news, '/news')).toBe('/news');
      // An application under a basename names the path as the request carries it.
      expect(await answer(mounted, '/app/docs/frameworks/go/http')).toBe('/app/docs/frameworks/go/http');
      rmSync(dir, { recursive: true, force: true });
      rmSync(isr, { recursive: true, force: true });
    },
  );

  specTest(
    'names no path for a request the build did not pre-render',
    { ...SPEC, check: 'a-path-the-build-did-not-pre-render-names-no-path' },
    async () => {
      const dir = tempStaticDir({ 'post.html': '<html>POST</html>' });
      symlinkSync(join(dir, 'post.html'), join(dir, 'alias.html'));
      const handler = staticServeHandler({
        route: '/:slug',
        staticConfig: { mode: 'ssg' },
        staticDir: dir,
        render: async (pathname) =>
          (pathname === '/old'
            ? { html: '', status: 301, redirect: '/post' }
            : pathname === '/gone'
              ? { html: 'GONE', status: 404 }
              : { html: `LIVE ${pathname}`, status: 200 }) as StaticRenderResult,
      });

      for (const path of ['/missing', '/alias', '/old', '/gone', '/post.json', '/%70ost']) {
        const ctx = ctxFor(path);
        await handler(ctx);
        expect(prerenderedPath(ctx)).toBeUndefined();
      }
      const served = ctxFor('/post');
      await handler(served);
      expect(prerenderedPath(served)).toBe('/post');
      rmSync(dir, { recursive: true, force: true });
    },
  );
});
