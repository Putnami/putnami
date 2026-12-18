import { afterEach, describe, expect, it, mock } from 'bun:test';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { clearCache, type HttpPlugin, type HttpResponse, type RouteHandler } from '@putnami/application';
import { specTest } from '@putnami/runtime/spectest';
// putnami:allow-import white-box: reads the source module, not the package entry
import { runInContext } from '../../../runtime/src/context/context.utils';
import { layout } from '../../src/ssr/layout';
import { page } from '../../src/ssr/page';
import { ReactApplication } from '../../src/ssr/react-application';
import type { StaticRouteMeta } from '../../src/ssr/static';
import { clearTagRegistry, revalidateTag } from '../../src/ssr/static-serve.utils';
import { createMockReactConfig } from '../fixtures/route.fixtures';

const FEATURE = 'typescript/web-application-delivery';
const REQUIREMENT = 'static-route-middleware';

const dirs: string[] = [];

/** An application whose static output holds `files`, with the GET handlers it registers. */
function staticApp(files: Record<string, string>) {
  const assetsDir = mkdtempSync(join(tmpdir(), 'putnami-static-mw-'));
  dirs.push(assetsDir);
  for (const [rel, content] of Object.entries(files)) {
    const full = join(assetsDir, 'static', rel);
    mkdirSync(join(full, '..'), { recursive: true });
    writeFileSync(full, content);
  }
  const httpPlugin = { get: mock(), post: mock() };
  const app = new ReactApplication(
    createMockReactConfig({ assetsDir, isDevelopment: false }),
    httpPlugin as unknown as HttpPlugin,
  );
  const handler = (route: string): RouteHandler => {
    const call = httpPlugin.get.mock.calls.find((c: unknown[]) => c[0] === route);
    if (!call) throw new Error(`no GET handler at ${route}`);
    return call[1] as RouteHandler;
  };
  return { app, handler, assetsDir };
}

async function request(handler: RouteHandler, url: string, headers: Record<string, string> = {}) {
  const ctx = {
    req: new Request(url, { headers }),
    url,
    method: 'GET',
    headers: new Headers(headers),
    params: {},
    queryParams: () => ({}),
    body: async () => undefined,
    path: () => new URL(url).pathname,
    host: () => new URL(url).host,
    statusCode: 0,
  } as never;
  return (await runInContext(ctx, async () => handler(ctx))) as HttpResponse;
}

afterEach(async () => {
  clearTagRegistry();
  await clearCache();
  for (const dir of dirs.splice(0)) rmSync(dir, { recursive: true, force: true });
});

const cases: { name: string; check: string; meta: StaticRouteMeta }[] = [
  { name: 'an SSG page', check: 'an-ssg-page-sends-its-cache-headers-and-answers-304', meta: { mode: 'ssg' } },
  {
    name: 'an ISR page',
    check: 'an-isr-page-sends-its-cache-headers-and-answers-304',
    meta: { mode: 'isr', revalidate: { seconds: 5 } },
  },
];

describe('static route middleware', () => {
  for (const { name, check, meta } of cases) {
    specTest(
      `${name} sends its .cache() headers and answers a matching If-None-Match with 304`,
      { feature: FEATURE, requirement: REQUIREMENT, check },
      async () => {
        const { app, handler } = staticApp({ 'about.html': '<html>ABOUT</html>' });
        app.reactPage('/about', {
          page: {
            default: page()
              .cache({ sMaxAge: 31_536_000, etag: true })
              .render(() => null),
          },
          static: meta,
        });

        const first = await request(handler('/about'), 'http://localhost/about');
        expect(first.status).toBe(200);
        expect(await first.get().text()).toContain('ABOUT');
        expect(first.getHeader('Cache-Control')).toBe('s-maxage=31536000');
        const etag = first.getHeader('ETag');
        expect(etag).toMatch(/^".+"$/);

        const revalidated = await request(handler('/about'), 'http://localhost/about', {
          'If-None-Match': etag as string,
        });
        expect(revalidated.status).toBe(304);
        expect(revalidated.getHeader('ETag')).toBe(etag);
      },
    );
  }

  it('a lazy static page runs its .cache() too', async () => {
    const { app, handler } = staticApp({ 'news.html': '<html>NEWS</html>' });
    app.reactPage('/news', {
      page: async () => ({
        default: page()
          .cache({ sMaxAge: 5, staleWhileRevalidate: 60, etag: true })
          .render(() => null),
      }),
      static: { mode: 'isr', revalidate: { tags: ['news'] } },
    });

    const res = await request(handler('/news'), 'http://localhost/news');
    expect(res.status).toBe(200);
    expect(res.getHeader('Cache-Control')).toBe('s-maxage=5, stale-while-revalidate=60');
    expect(res.getHeader('ETag')).toBeDefined();
  });

  specTest(
    'computes the ETag of a static document once, not per request',
    { feature: FEATURE, requirement: REQUIREMENT, check: 'a-static-etag-is-computed-once-per-document' },
    async () => {
      const { app, handler } = staticApp({ 'about.html': '<html>ABOUT</html>' });
      const etag = mock((body: string) => `"${body.length}"`);
      app.reactPage('/about', {
        page: {
          default: page()
            .cache({ maxAge: 60, etag })
            .render(() => null),
        },
        static: { mode: 'ssg' },
      });

      for (let i = 0; i < 3; i++) {
        const res = await request(handler('/about'), 'http://localhost/about');
        expect(res.getHeader('ETag')).toBe('"18"');
      }
      expect(etag).toHaveBeenCalledTimes(1);
    },
  );

  it('gives a changed document a new ETag and answers the old one with 200', async () => {
    // An SSG document is read once and never changes while the process runs:
    // the document an ISR page serves changes once its tag is revalidated.
    const { app, handler } = staticApp({ 'about.html': '<html>v1</html>' });
    app.reactPage('/about', {
      page: {
        default: page()
          .cache({ maxAge: 60, etag: true })
          .render(() => 'v2'),
      },
      static: { mode: 'isr', revalidate: { tags: ['about'] } },
    });

    const first = await request(handler('/about'), 'http://localhost/about');
    expect(await first.get().text()).toContain('v1');
    const oldEtag = first.getHeader('ETag') as string;
    await revalidateTag('about');

    const changed = await request(handler('/about'), 'http://localhost/about', { 'If-None-Match': oldEtag });
    expect(changed.status).toBe(200);
    expect(await changed.get().text()).toContain('v2');
    expect(changed.getHeader('ETag')).not.toBe(oldEtag);
  });

  it('sends no Cache-Control or ETag when the page declares no .cache()', async () => {
    const { app, handler } = staticApp({ 'about.html': '<html>ABOUT</html>' });
    app.reactPage('/about', { page: { default: page().render(() => null) }, static: { mode: 'ssg' } });

    const res = await request(handler('/about'), 'http://localhost/about');
    expect(res.status).toBe(200);
    expect(res.getHeader('Cache-Control')).toBeUndefined();
    expect(res.getHeader('ETag')).toBeUndefined();
  });

  specTest(
    'a .secure() layout above a static page refuses an anonymous request',
    {
      feature: FEATURE,
      requirement: REQUIREMENT,
      check: 'a-secure-layout-refuses-an-anonymous-request-to-a-static-page',
    },
    async () => {
      const { app, handler } = staticApp({ 'admin/report.html': '<html>SECRET</html>' });
      app.reactLayout('/admin', {
        layout: {
          default: layout()
            .secure({ roles: ['admin'] })
            .render(() => null),
        },
      });
      app.reactPage('/admin/report', { page: { default: page().render(() => null) }, static: { mode: 'ssg' } });

      const res = await request(handler('/admin/report'), 'http://localhost/admin/report');
      expect(res.status).toBe(401);
    },
  );

  it('a lazy .secure() layout above a lazy ISR page refuses an anonymous request', async () => {
    const { app, handler } = staticApp({ 'admin/feed.html': '<html>SECRET</html>' });
    app.reactLayout('/admin', {
      layout: async () => ({
        default: layout()
          .secure({ roles: ['admin'] })
          .render(() => null),
      }),
    });
    app.reactPage('/admin/feed', {
      page: async () => ({ default: page().render(() => null) }),
      static: { mode: 'isr', revalidate: { seconds: 5 } },
    });

    const res = await request(handler('/admin/feed'), 'http://localhost/admin/feed');
    expect(res.status).toBe(401);
  });

  it('runs a .use() middleware declared on a static page', async () => {
    const { app, handler } = staticApp({ 'about.html': '<html>ABOUT</html>' });
    app.reactPage('/about', {
      page: {
        default: page()
          .use(async (_ctx, next) => (await next())?.setHeader('X-Page', 'about'))
          .render(() => null),
      },
      static: { mode: 'ssg' },
    });

    const res = await request(handler('/about'), 'http://localhost/about');
    expect(res.getHeader('X-Page')).toBe('about');
  });
});
