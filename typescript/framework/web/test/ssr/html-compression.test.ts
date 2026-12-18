/**
 * Page HTML goes Brotli- or gzip-encoded to a request that accepts it: a
 * rendered page as it streams, a pre-rendered page compressed once per
 * document. `react({ compression: false })` sends it plain.
 */
import { afterAll, afterEach, describe, expect, mock } from 'bun:test';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import zlib from 'node:zlib';
import React, { Suspense, use } from 'react';
import {
  application,
  clearCache,
  HttpPlugin,
  type HttpRequestContext,
  HttpResponse,
  type RouteHandler,
} from '@putnami/application';
import { createTestApp, type TestApp } from '@putnami/application/testing';
import { specTest } from '@putnami/runtime/spectest';
// putnami:allow-import white-box: reads the source module, not the package entry
import { buildHttpContext } from '../../../application/src/http/http-context.builder';
// putnami:allow-import white-box: reads the source module, not the package entry
import { runInContext } from '../../../runtime/src/context/context.utils';
import RootHtml from '../../src/ssr/default.html';
import { codedEtag, compressedStream, compressHtml, compressingPage } from '../../src/ssr/html-compression';
import { page } from '../../src/ssr/page';
import { pageRenderer } from '../../src/ssr/page.renderer';
import { ReactApplication } from '../../src/ssr/react-application';
import type { ReactPluginConfig } from '../../src/ssr/react-plugin';
import { clearTagRegistry, revalidateTag } from '../../src/ssr/static-serve.utils';
import profiles from '../fixtures/html-compression-profiles.json';
import { createMockReactConfig } from '../fixtures/route.fixtures';

const spec = (check: string) =>
  ({ feature: 'typescript/web-application-delivery', requirement: 'html-encoding', check }) as const;

const BROWSER_ACCEPT = 'text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8';
const ROWS = 200;

function decode(bytes: Uint8Array, coding: string | null): string {
  const flushed = { finishFlush: zlib.constants.Z_SYNC_FLUSH };
  if (coding === 'br') {
    return zlib.brotliDecompressSync(bytes, { finishFlush: zlib.constants.BROTLI_OPERATION_FLUSH }).toString();
  }
  if (coding === 'gzip') return zlib.gunzipSync(bytes, flushed).toString();
  return new TextDecoder().decode(bytes);
}

function TablePage() {
  return React.createElement(
    'table',
    null,
    Array.from({ length: ROWS }, (_, i) =>
      React.createElement('tr', { key: i }, React.createElement('td', null, `row ${i}`)),
    ),
  );
}

const apps: TestApp[] = [];
const dirs: string[] = [];

/** A real server whose react() takes `options`, with a table page at `/table`. */
async function serveTable(
  options: Partial<ReactPluginConfig>,
  httpOptions: ConstructorParameters<typeof HttpPlugin>[0] = {},
): Promise<string> {
  const packageRoot = resolve(import.meta.dir, '..', '..');
  process.env['PUTNAMI_WORKSPACE_ROOT'] = resolve(packageRoot, '..', '..', '..');
  const root = new HttpPlugin({ port: 0, secure: false, ...httpOptions });
  const react = new ReactApplication(createMockReactConfig({ isDevelopment: false, ...options }), new HttpPlugin());
  react.reactPage('/table', { page: { default: page().render(TablePage) } });
  root.merge(react.getHttpPlugin());
  // createTestApp builds the application, and the build writes a `./serve`
  // export into the package.json of the project root: build against an empty one.
  const emptyRoot = mkdtempSync(join(tmpdir(), 'putnami-web-html-compression-'));
  dirs.push(emptyRoot);
  process.env['PUTNAMI_PROJECT_ROOT'] = emptyRoot;
  try {
    const app = await createTestApp({ app: application().use(root), generate: false });
    apps.push(app);
    return app.baseUrl;
  } finally {
    process.env['PUTNAMI_PROJECT_ROOT'] = packageRoot;
  }
}

async function getTable(base: string, acceptEncoding: string | undefined) {
  const res = await fetch(`${base}/table`, {
    headers: { Accept: BROWSER_ACCEPT, ...(acceptEncoding === undefined ? {} : { 'Accept-Encoding': acceptEncoding }) },
    decompress: false,
  });
  const coding = res.headers.get('Content-Encoding');
  return { res, coding, html: decode(new Uint8Array(await res.arrayBuffer()), coding) };
}

/** A pre-rendered page at `/about`, served through the handler react() registers. */
function prerenderedAbout(html: string, mode: 'ssg' | 'isr' = 'ssg', tags?: string[]) {
  const assetsDir = mkdtempSync(join(tmpdir(), 'putnami-html-compression-static-'));
  dirs.push(assetsDir);
  mkdirSync(join(assetsDir, 'static'), { recursive: true });
  writeFileSync(join(assetsDir, 'static', 'about.html'), html);
  const httpPlugin = { get: mock(), post: mock() };
  const app = new ReactApplication(
    createMockReactConfig({ assetsDir, isDevelopment: false }),
    httpPlugin as unknown as HttpPlugin,
  );
  app.reactPage('/about', {
    page: {
      // A live render, as an ISR refresh makes, gives a page over 1 KiB unlike the build's file.
      default: page()
        .cache({ etag: true })
        .render(() => React.createElement('div', null, 'rendered again '.repeat(200))),
    },
    static: mode === 'ssg' ? { mode } : { mode, revalidate: tags ? { tags } : { seconds: 60 } },
  });
  const call = httpPlugin.get.mock.calls.find((c: unknown[]) => c[0] === '/about');
  if (!call) throw new Error('no GET handler at /about');
  return call[1] as RouteHandler;
}

async function request(handler: RouteHandler, url: string, headers: Record<string, string> = {}) {
  const ctx = buildHttpContext<HttpRequestContext>({ req: new Request(url, { headers }) });
  Object.assign(ctx, { params: {}, statusCode: 0 });
  return (await runInContext(ctx as never, async () => handler(ctx as never))) as HttpResponse;
}

afterEach(async () => {
  clearTagRegistry();
  await clearCache();
});

afterAll(async () => {
  for (const app of apps.splice(0)) await app.stop();
  for (const dir of dirs.splice(0)) rmSync(dir, { recursive: true, force: true });
});

describe('page HTML compression', () => {
  specTest(
    'answers a page with Brotli, else gzip, as Accept-Encoding allows, else plain, always with Vary: Accept-Encoding',
    spec('a-page-answers-brotli-gzip-or-plain-by-accept-encoding'),
    async () => {
      const base = await serveTable({});
      const cases: [string | undefined, string | null][] = [
        [undefined, null],
        ['identity', null],
        ['gzip', 'gzip'],
        ['gzip, deflate, br, zstd', 'br'],
        ['gzip, br;q=0', 'gzip'],
        ['br;q=0.5, gzip', 'gzip'],
        ['gzip;q=0, br;q=0', null],
      ];
      for (const [acceptEncoding, expected] of cases) {
        const { res, coding, html } = await getTable(base, acceptEncoding);
        const label = String(acceptEncoding);
        expect([label, res.status]).toEqual([label, 200]);
        expect([label, coding]).toEqual([label, expected]);
        expect([label, res.headers.get('Vary')]).toEqual([label, 'Accept-Encoding']);
        expect(html.startsWith('<!DOCTYPE html>')).toBe(true);
        expect(html).toContain(`row ${ROWS - 1}`);
        expect(html.trimEnd().endsWith('</html>')).toBe(true);
      }
    },
  );

  for (const coding of ['br', 'gzip'] as const) {
    specTest(
      `sends a streamed page in ${coding}, its shell decodable before a pending boundary resolves`,
      spec('a-streamed-page-sends-its-compressed-shell-before-a-pending-boundary'),
      async () => {
        let open!: () => void;
        const data = new Promise<string>((done) => {
          open = () => done('Late content');
        });
        function Late() {
          return React.createElement('p', null, use(data));
        }
        const element = React.createElement(
          'main',
          null,
          React.createElement('h1', null, 'Shell'),
          React.createElement(
            Suspense,
            { fallback: React.createElement('p', null, 'Loading') },
            React.createElement(Late),
          ),
        );
        const handler = compressingPage(
          pageRenderer(
            () => [{ path: '/', element } as never],
            () => RootHtml,
            () => 'hydrate.js',
            5000,
          ),
        );
        const res = await request(handler, 'http://localhost/', {
          'Accept-Encoding': coding,
          'User-Agent': 'Mozilla/5.0',
        });
        expect(res.getHeader('Content-Encoding')).toBe(coding);
        const reader = (res.get().body as ReadableStream<Uint8Array>).getReader();
        const received: Uint8Array[] = [];
        const decoded = () => decode(Buffer.concat(received), coding);
        const readUntil = async (marker: string) => {
          while (!decoded().includes(marker)) {
            const { done, value } = await reader.read();
            if (done) break;
            received.push(value);
          }
          return decoded();
        };

        const early = await readUntil('Loading');
        expect(early).toContain('<h1>Shell</h1>');
        expect(early).not.toContain('Late content');

        open();
        const whole = await readUntil('</html>');
        expect(whole).toContain('Late content');
        expect((await reader.read()).done).toBe(true);
      },
    );
  }

  specTest(
    'compresses a pre-rendered page once per document and coding, then serves the same bytes',
    spec('a-pre-rendered-page-is-compressed-once-per-document'),
    async () => {
      const html = `<!DOCTYPE html><html><body>${'<p>about us</p>'.repeat(200)}</body></html>`;
      const handler = prerenderedAbout(html);
      const url = 'http://localhost/about';

      const first = await request(handler, url, { 'Accept-Encoding': 'br' });
      const second = await request(handler, url, { 'Accept-Encoding': 'br' });
      expect(first.getHeader('Content-Encoding')).toBe('br');
      expect(second.getBodyInit()).toBe(first.getBodyInit());
      expect(decode(first.getBodyInit() as Uint8Array, 'br')).toBe(html);

      const gzipped = await request(handler, url, { 'Accept-Encoding': 'gzip' });
      expect(gzipped.getHeader('Content-Encoding')).toBe('gzip');
      expect((await request(handler, url, { 'Accept-Encoding': 'gzip' })).getBodyInit()).toBe(gzipped.getBodyInit());
      expect(decode(gzipped.getBodyInit() as Uint8Array, 'gzip')).toBe(html);

      const plain = await request(handler, url);
      expect(plain.getHeader('Content-Encoding')).toBeUndefined();
      expect(plain.getHeader('Vary')).toBe('Accept-Encoding');
      expect(await plain.get().text()).toBe(html);
    },
  );

  specTest(
    'sends each profile of the fixture with the coding it names',
    spec('the-profiles-of-the-fixture-send-the-coding-they-name'),
    async () => {
      for (const [name, profile] of Object.entries(profiles.profiles)) {
        const base = await serveTable(profile.react as Partial<ReactPluginConfig>);
        const { coding, html } = await getTable(base, profiles.acceptEncoding);
        expect([name, coding ?? 'identity']).toEqual([name, profile.contentEncoding]);
        expect(html).toContain(`row ${ROWS - 1}`);
      }
    },
  );

  specTest(
    'leaves an answer that is not HTML, or already encoded, as it is',
    spec('a-page-answers-brotli-gzip-or-plain-by-accept-encoding'),
    async () => {
      const body = JSON.stringify({ rows: Array.from({ length: ROWS }, (_, i) => i) });
      const json = compressingPage(() => new HttpResponse(body, { headers: { 'content-type': 'application/json' } }));
      const res = await request(json, 'http://localhost/', { 'Accept-Encoding': 'br' });
      expect(res.getHeader('Content-Encoding')).toBeUndefined();
      expect(res.getHeader('Vary')).toBeUndefined();

      const gzipped = Bun.gzipSync(new TextEncoder().encode('<html></html>'.repeat(200)));
      const encoded = compressingPage(
        () => new HttpResponse(gzipped, { headers: { 'content-type': 'text/html', 'content-encoding': 'gzip' } }),
      );
      const kept = await request(encoded, 'http://localhost/', { 'Accept-Encoding': 'br' });
      expect(kept.getBodyInit()).toBe(gzipped);
    },
  );
  for (const mode of ['ssg', 'isr'] as const) {
    specTest(
      `gives each coding of a pre-rendered ${mode} page its own ETag and answers its If-None-Match with 304`,
      spec('a-pre-rendered-page-is-compressed-once-per-document'),
      async () => {
        const html = `<!DOCTYPE html><html><body>${'<p>about us</p>'.repeat(200)}</body></html>`;
        const handler = prerenderedAbout(html, mode);
        const url = 'http://localhost/about';
        const tags = new Map<string, string>();
        for (const coding of ['br', 'gzip', 'identity']) {
          const res = await request(handler, url, { 'Accept-Encoding': coding });
          expect(res.status).toBe(200);
          tags.set(coding, res.getHeader('ETag') as string);
        }
        const plain = tags.get('identity') as string;
        expect(plain).toMatch(/^".+"$/);
        expect(tags.get('br')).toBe(`W/${plain.slice(0, -1)}-br"`);
        expect(tags.get('gzip')).toBe(`W/${plain.slice(0, -1)}-gzip"`);

        for (const [coding, etag] of tags) {
          const revalidated = await request(handler, url, { 'Accept-Encoding': coding, 'If-None-Match': etag });
          expect([coding, revalidated.status]).toEqual([coding, 304]);
          expect([coding, revalidated.getHeader('ETag')]).toEqual([coding, etag]);
          expect([coding, revalidated.getHeader('Vary')]).toEqual([coding, 'Accept-Encoding']);
        }
        // The tag of another coding names another representation: the page is sent.
        const other = await request(handler, url, {
          'Accept-Encoding': 'br',
          'If-None-Match': tags.get('gzip') as string,
        });
        expect(other.status).toBe(200);
        expect(other.getHeader('Content-Encoding')).toBe('br');

        // If-None-Match compares weakly, in a list, and `*` names any representation.
        const strong = (tags.get('br') as string).replace(/^W\//, '');
        for (const header of [strong, `"other", ${tags.get('br')}`, '*']) {
          const res = await request(handler, url, { 'Accept-Encoding': 'br', 'If-None-Match': header });
          expect([header, res.status]).toEqual([header, 304]);
          expect([header, res.getHeader('ETag')]).toEqual([header, tags.get('br')]);
        }
      },
    );
  }

  specTest(
    'cancels the source of a compressed stream when the client leaves, and fails with a source that fails',
    spec('a-streamed-page-sends-its-compressed-shell-before-a-pending-boundary'),
    async () => {
      let cancelled: unknown;
      const endless = new ReadableStream<Uint8Array>({
        pull: async (controller) => {
          await Bun.sleep(1);
          controller.enqueue(new TextEncoder().encode('<p>chunk</p>'.repeat(50)));
        },
        cancel: (reason) => {
          cancelled = reason;
        },
      });
      const compressed = compressedStream(endless, 'gzip', 3).getReader();
      expect((await compressed.read()).done).toBe(false);
      expect((await compressed.read()).done).toBe(false);
      await compressed.cancel('client left');
      expect(cancelled).toBe('client left');

      let sent = 0;
      const failing = new ReadableStream<Uint8Array>({
        pull: async (controller) => {
          await Bun.sleep(1);
          if (sent++ === 2) throw new Error('render failed');
          controller.enqueue(new TextEncoder().encode('<p>chunk</p>'.repeat(50)));
        },
      });
      const reader = compressedStream(failing, 'br', 2).getReader();
      let failure: unknown;
      try {
        for (;;) if ((await reader.read()).done) break;
      } catch (error) {
        failure = error;
      }
      expect(String(failure)).toContain('render failed');
    },
  );
  specTest(
    'keeps the compressed bytes of a cached ISR page while the cache serves it',
    spec('a-pre-rendered-page-is-compressed-once-per-document'),
    async () => {
      const html = `<!DOCTYPE html><html><body>${'<p>about us</p>'.repeat(200)}</body></html>`;
      const handler = prerenderedAbout(html, 'isr');
      const url = 'http://localhost/about';
      const first = await request(handler, url, { 'Accept-Encoding': 'br' });
      expect(first.getHeader('Content-Encoding')).toBe('br');
      for (let i = 0; i < 3; i++) {
        expect((await request(handler, url, { 'Accept-Encoding': 'br' })).getBodyInit()).toBe(first.getBodyInit());
      }
      expect(decode(first.getBodyInit() as Uint8Array, 'br')).toBe(html);

      // Another handler, as after a restart or on another instance, serves the
      // entry the first one filled: it keeps that entry's bytes at its first serve.
      const restarted = prerenderedAbout(html, 'isr');
      const again = await request(restarted, url, { 'Accept-Encoding': 'br' });
      expect(again.getHeader('Content-Encoding')).toBe('br');
      expect((await request(restarted, url, { 'Accept-Encoding': 'br' })).getBodyInit()).toBe(again.getBodyInit());
    },
  );

  specTest(
    'keeps the compressed bytes of every page the build wrote, past any count of paths',
    spec('a-pre-rendered-page-is-compressed-once-per-document'),
    async () => {
      const assetsDir = mkdtempSync(join(tmpdir(), 'putnami-html-compression-many-'));
      dirs.push(assetsDir);
      mkdirSync(join(assetsDir, 'static', 'posts'), { recursive: true });
      const paths = Array.from({ length: 130 }, (_, i) => i);
      for (const i of paths) {
        writeFileSync(
          join(assetsDir, 'static', 'posts', `${i}.html`),
          `<html><body>${`<p>post ${i}</p>`.repeat(100)}</body></html>`,
        );
      }
      const httpPlugin = { get: mock(), post: mock() };
      const app = new ReactApplication(
        createMockReactConfig({ assetsDir, isDevelopment: false }),
        httpPlugin as unknown as HttpPlugin,
      );
      app.reactPage('/posts/:id', { page: { default: page().render(() => null) }, static: { mode: 'ssg' } });
      const call = httpPlugin.get.mock.calls.find((c: unknown[]) => String(c[0]).startsWith('/posts/'));
      const handler = call?.[1] as RouteHandler;
      const firstBodies = new Map<number, unknown>();
      for (const round of [0, 1]) {
        for (const i of paths) {
          const res = await request(handler, `http://localhost/posts/${i}`, { 'Accept-Encoding': 'br' });
          expect(res.getHeader('Content-Encoding')).toBe('br');
          if (round === 0) firstBodies.set(i, res.getBodyInit());
          else expect([i, res.getBodyInit() === firstBodies.get(i)]).toEqual([i, true]);
        }
      }
    },
  );
  specTest(
    'compresses per request, never at the once levels, a cached page past the bound of kept documents',
    spec('a-pre-rendered-page-is-compressed-once-per-document'),
    async () => {
      const assetsDir = mkdtempSync(join(tmpdir(), 'putnami-html-compression-isr-many-'));
      dirs.push(assetsDir);
      mkdirSync(join(assetsDir, 'static', 'p'), { recursive: true });
      const html = (i: number) => `<html><body>${`<p>page ${i}</p>`.repeat(100)}</body></html>`;
      const paths = Array.from({ length: 1100 }, (_, i) => i);
      for (const i of paths) writeFileSync(join(assetsDir, 'static', 'p', `${i}.html`), html(i));
      const httpPlugin = { get: mock(), post: mock() };
      const app = new ReactApplication(
        createMockReactConfig({ assetsDir, isDevelopment: false }),
        httpPlugin as unknown as HttpPlugin,
      );
      app.reactPage('/p/:id', {
        page: { default: page().render(() => null) },
        static: { mode: 'isr', revalidate: { seconds: 600 } },
      });
      const call = httpPlugin.get.mock.calls.find((c: unknown[]) => String(c[0]).startsWith('/p/'));
      const handler = call?.[1] as RouteHandler;
      const first = new Map<number, unknown>();
      for (const round of [0, 1]) {
        for (const i of paths) {
          const body = (await request(handler, `http://localhost/p/${i}`, { 'Accept-Encoding': 'br' })).getBodyInit();
          if (round === 0) first.set(i, body);
          else if (i < 1024) expect([i, body === first.get(i)]).toEqual([i, true]);
          else {
            const perRequest = compressHtml(new TextEncoder().encode(html(i)), 'br', 2);
            expect([i, Buffer.compare(body as Uint8Array, perRequest)]).toEqual([i, 0]);
          }
        }
      }
    },
  );
  specTest(
    'answers a HEAD for a page with the headers of its compressed GET and no body',
    spec('a-page-answers-brotli-gzip-or-plain-by-accept-encoding'),
    async () => {
      const base = await serveTable({}, { httpMethods: { head: true, options: true } });
      const res = await fetch(`${base}/table`, {
        method: 'HEAD',
        headers: { Accept: BROWSER_ACCEPT, 'Accept-Encoding': 'br' },
        decompress: false,
      });
      expect(res.status).toBe(200);
      expect(res.headers.get('Content-Encoding')).toBe('br');
      expect(res.headers.get('Vary')).toBe('Accept-Encoding');
      expect((await res.arrayBuffer()).byteLength).toBe(0);
    },
  );

  specTest(
    'replaces the kept bytes of an ISR page once revalidateTag renders it again',
    spec('a-pre-rendered-page-is-compressed-once-per-document'),
    async () => {
      const html = `<!DOCTYPE html><html><body>${'<p>about us</p>'.repeat(200)}</body></html>`;
      const handler = prerenderedAbout(html, 'isr', ['about']);
      const url = 'http://localhost/about';
      const before = (await request(handler, url, { 'Accept-Encoding': 'br' })).getBodyInit() as Uint8Array;
      expect(decode(before, 'br')).toBe(html);

      await revalidateTag('about');
      const after = await request(handler, url, { 'Accept-Encoding': 'br' });
      const plain = await (await request(handler, url)).get().text();
      expect(plain).toContain('rendered again');
      expect(after.getHeader('Content-Encoding')).toBe('br');
      expect(decode(after.getBodyInit() as Uint8Array, 'br')).toBe(plain);
      expect((await request(handler, url, { 'Accept-Encoding': 'br' })).getBodyInit()).toBe(after.getBodyInit());
    },
  );
  specTest(
    'reads the headers of a page answer in any letter case and drops the length of the plain body',
    spec('a-page-answers-brotli-gzip-or-plain-by-accept-encoding'),
    async () => {
      const html = `<html><body>${'<p>case</p>'.repeat(200)}</body></html>`;
      const handler = compressingPage(
        () =>
          new HttpResponse(html, {
            headers: { 'content-type': 'text/html', 'content-length': String(html.length), etag: '"case"' },
          }),
      );
      const res = await request(handler, 'http://localhost/', { 'Accept-Encoding': 'gzip' });
      const names = res.rawHeaderEntries().map(([name]) => name.toLowerCase());
      expect(names).not.toContain('content-length');
      expect(names.filter((name) => name === 'etag')).toHaveLength(1);
      expect(res.getHeader('ETag')).toBe('W/"case-gzip"');
      expect(decode(res.getBodyInit() as Uint8Array, 'gzip')).toBe(html);

      const encoded = compressingPage(
        () => new HttpResponse(html, { headers: { 'Content-Type': 'text/html', 'content-ENCODING': 'identity' } }),
      );
      expect((await request(encoded, 'http://localhost/', { 'Accept-Encoding': 'gzip' })).getBodyInit()).toBe(html);
    },
  );
  specTest(
    'answers If-None-Match with 304 only for a GET or HEAD whose page would be 2xx',
    spec('a-page-answers-brotli-gzip-or-plain-by-accept-encoding'),
    async () => {
      const html = `<html><body>${'<p>not found</p>'.repeat(100)}</body></html>`;
      const answer = (status: number) =>
        compressingPage(
          () => new HttpResponse(html, { status, headers: { 'Content-Type': 'text/html', ETag: '"page"' } }),
        );
      const missing = await request(answer(404), 'http://localhost/', {
        'Accept-Encoding': 'br',
        'If-None-Match': '*',
      });
      expect(missing.status).toBe(404);
      expect(missing.getHeader('Content-Encoding')).toBe('br');

      const ctx = buildHttpContext<HttpRequestContext>({
        req: new Request('http://localhost/', {
          method: 'POST',
          headers: { 'Accept-Encoding': 'br', 'If-None-Match': 'W/"page-br"' },
        }),
      });
      Object.assign(ctx, { params: {}, statusCode: 0 });
      const posted = (await runInContext(ctx as never, async () => answer(200)(ctx as never))) as HttpResponse;
      expect(posted.status).toBe(200);

      const fresh = await request(answer(200), 'http://localhost/', { 'Accept-Encoding': 'br', 'If-None-Match': '*' });
      expect(fresh.status).toBe(304);
      expect(codedEtag('abc', 'br')).toBe('W/"abc-br"');
      expect(codedEtag('W/"abc"', 'gzip')).toBe('W/"abc-gzip"');
    },
  );
});
