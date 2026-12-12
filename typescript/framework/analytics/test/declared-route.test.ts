import { afterEach, describe, expect, it } from 'bun:test';
import { HttpPlugin, HttpResponse } from '@putnami/application';
import { createTestApp, type TestApp } from '@putnami/application/testing';
import { resetConfigLoader } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import {
  ACTION_OUTCOME_CONTEXT_KEY,
  contextSlots,
  PRERENDERED_PATH_CONTEXT_KEY,
  readClientBootstrap,
} from '@putnami/web';
import type { AnalyticsBootstrap } from '../src/server/http/bootstrap';
import { registerIngestRoute } from '../src/server/http/ingest.route';
import { BOOTSTRAP_ATTRIBUTE } from '../src/server/http/inject';
import { declaredRoute } from '../src/server/http/known-routes';
import { pageViewMiddleware } from '../src/server/http/page-view.middleware';
import type { AnalyticsRuntime } from '../src/server/runtime';
import { createFakeSink, type FakeSink } from './utils/fake-sink';
import { restoreProjectRoot, testRuntime, useTempProjectRoot } from './utils/runtime';

const FEATURE = 'typescript/web-analytics-collection';
const DECLARED = 'a-view-counts-under-the-path-the-build-declared';
const HTML = { 'content-type': 'text/html;charset=utf-8' };
const CHROME_UA =
  'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0.0.0 Safari/537.36';
/** What the build declares for a docs catch-all it pre-rendered page by page, plus a dynamic page. */
const KNOWN = ['/', '/docs', '/docs/frameworks/go/http', '/docs/agents', '/docs/tooling-&-workspace', '/blog/[slug]'];

let testApp: TestApp | undefined;
let runtime: AnalyticsRuntime | undefined;
let seenBootstrap: AnalyticsBootstrap | undefined;

/**
 * Starts an application shaped like a pre-rendered documentation site: one
 * catch-all serves every docs page from build output, a parameterized page
 * serves the blog, and the docs catch-all answers a `.json` alias as JSON.
 */
async function startApp(): Promise<FakeSink> {
  useTempProjectRoot();
  const sink = createFakeSink();
  const rt = testRuntime({ sink: sink.sink, knownRoutes: KNOWN });
  runtime = rt;
  testApp = await createTestApp({
    configure: (app) => {
      const http = app.getPlugin(HttpPlugin);
      http.use(pageViewMiddleware(rt));
      http.get('/docs/*', (ctx) => {
        seenBootstrap = readClientBootstrap(ctx)?.['analytics'] as AnalyticsBootstrap | undefined;
        if (ctx.path().endsWith('.json')) {
          return HttpResponse.json({ page: ctx.params['*'] });
        }
        return new HttpResponse('<html lang="en"><body>docs</body></html>', { headers: HTML });
      });
      http.post('/docs/*', (ctx) => {
        contextSlots(ctx)[ACTION_OUTCOME_CONTEXT_KEY] = { route: '/docs/*', outcome: 'ok' };
        return new HttpResponse('<html lang="en"></html>', { headers: HTML });
      });
      http.get('/blog/[slug]', () => new HttpResponse('<html lang="en"><body>post</body></html>', { headers: HTML }));
    },
  });
  return sink;
}

/** Requests `path` as a browser and returns the rows it produced. */
async function visit(sink: FakeSink, path: string): Promise<FakeSink['rows']> {
  const before = sink.rows.length;
  await testApp?.fetch(path, { headers: { 'user-agent': CHROME_UA } });
  await runtime?.queue.drain(1000);
  return sink.rows.slice(before);
}

afterEach(async () => {
  await testApp?.stop();
  testApp = undefined;
  runtime = undefined;
  seenBootstrap = undefined;
  restoreProjectRoot();
  resetConfigLoader();
});

describe('a page view of a page the build declared', () => {
  specTest(
    'counts a pre-rendered catch-all page under its own path',
    { feature: FEATURE, requirement: DECLARED, check: 'a-pre-rendered-page-counts-under-its-declared-path' },
    async () => {
      const sink = await startApp();

      const rows = await visit(sink, '/docs/frameworks/go/http');

      expect(rows).toHaveLength(1);
      expect(rows[0]?.route).toBe('/docs/frameworks/go/http');
      expect(rows[0]?.path).toBe('/docs/frameworks/go/http');
      // The browser is told the same route, so its sends complete the same view.
      expect(seenBootstrap?.route).toBe('/docs/frameworks/go/http');
      // A trailing slash and a query name the same page.
      expect((await visit(sink, '/docs/agents/?ref=nav'))[0]?.route).toBe('/docs/agents');
      // A link reaches a declared path percent-encoded.
      expect((await visit(sink, '/docs/tooling-%26-workspace'))[0]?.route).toBe('/docs/tooling-&-workspace');
    },
  );

  specTest(
    'keeps the matched pattern for a path the build did not declare',
    { feature: FEATURE, requirement: DECLARED, check: 'a-path-the-build-did-not-declare-keeps-its-route-pattern' },
    async () => {
      const sink = await startApp();

      expect((await visit(sink, '/docs/not/a/declared/page'))[0]?.route).toBe('/docs/*');
      expect((await visit(sink, '/blog/hello-world'))[0]?.route).toBe('/blog/[slug]');
    },
  );

  specTest(
    'counts no view for a response that is not an HTML document',
    { feature: FEATURE, requirement: DECLARED, check: 'a-response-that-is-not-an-html-document-counts-no-view' },
    async () => {
      const sink = await startApp();

      expect(await visit(sink, '/docs/frameworks/go/http.json')).toHaveLength(0);
      expect(await visit(sink, '/docs/frameworks/go/http')).toHaveLength(1);
    },
  );
});

/** The pages a build wrote, as the static mount of a deployed workload serves them. */
const WRITTEN = new Set(['/docs/frameworks/go/http', '/blog/hello-world', '/fr/blog/hello-world']);

/**
 * Starts an application shaped like a deployed pre-rendered site: the build's
 * route fragment is not there, so the known-route set is empty, and one
 * catch-all serves every page from build output, naming the path the build
 * wrote it for as `@putnami/web`'s static mount does.
 */
async function startDeployedApp(): Promise<FakeSink> {
  useTempProjectRoot();
  const sink = createFakeSink();
  const rt = testRuntime({ sink: sink.sink, trackerUrl: '/analytics/analytics.abc123.js' });
  runtime = rt;
  testApp = await createTestApp({
    configure: (app) => {
      const http = app.getPlugin(HttpPlugin);
      http.use(pageViewMiddleware(rt));
      http.get('/*', (ctx) => {
        const page = `/${ctx
          .path()
          .replace(/^\/|\/$/g, '')
          .replace(/\.json$/, '')}`;
        if (!WRITTEN.has(page)) {
          return new HttpResponse('<html lang="en"><body>live</body></html>', { headers: HTML });
        }
        // What @putnami/web's static mount writes for a page the build wrote.
        contextSlots(ctx)[PRERENDERED_PATH_CONTEXT_KEY] = page;
        if (ctx.path().endsWith('.json')) {
          return HttpResponse.json({ page });
        }
        return new HttpResponse('<html lang="en"><body>page</body></html>', { headers: HTML });
      });
      registerIngestRoute(http, rt);
    },
  });
  return sink;
}

/** Sends one browser page view of `path`, naming `route`, and returns the rows it produced. */
async function send(sink: FakeSink, path: string, route: string, id: number): Promise<FakeSink['rows']> {
  const before = sink.rows.length;
  const event = {
    eventId: `01920000-0000-7000-8000-00000000000${id}`,
    name: 'page_view',
    clientTs: '2026-09-02T09:59:58.000Z',
    seq: 1,
    sessionId: '01920000-0000-7000-8000-0000000000aa',
    engagementMs: 1000,
    viewportClass: 'lg',
    page: { path, route },
  };
  await testApp?.fetch('/_putnami/analytics/events', {
    method: 'POST',
    headers: { 'content-type': 'application/json', 'user-agent': CHROME_UA },
    body: JSON.stringify({ protocolVersion: 1, sentAt: '2026-09-02T10:00:00.000Z', events: [event] }),
  });
  await runtime?.queue.drain(1000);
  return sink.rows.slice(before);
}

describe('a page view of a page served from build output', () => {
  specTest(
    'counts under the path the build pre-rendered the page for, without the route fragment',
    {
      feature: FEATURE,
      requirement: DECLARED,
      check: 'a-page-served-from-build-output-counts-under-its-pre-rendered-path',
    },
    async () => {
      const sink = await startDeployedApp();

      const doc = await visit(sink, '/docs/frameworks/go/http');
      expect(doc).toHaveLength(1);
      expect(doc[0]?.route).toBe('/docs/frameworks/go/http');
      // A pre-rendered article counts on its own, not under its pattern.
      expect((await visit(sink, '/blog/hello-world'))[0]?.route).toBe('/blog/hello-world');
      // The browser is told the same route in the tag injected into the document.
      const res = await testApp?.fetch('/docs/frameworks/go/http/', { headers: { 'user-agent': CHROME_UA } });
      const html = (await res?.text()) ?? '';
      const raw = new RegExp(`${BOOTSTRAP_ATTRIBUTE}="([^"]*)"`).exec(html)?.[1] ?? '';
      expect(raw).toContain('/docs/frameworks/go/http');
      expect(raw).not.toContain('/*');
      await runtime?.queue.drain(1000);
      // A path the build did not pre-render keeps the pattern that matched it.
      expect((await visit(sink, '/docs/not/a/page'))[0]?.route).toBe('/*');
      // A pre-rendered path answered as JSON is no view.
      expect(await visit(sink, '/docs/frameworks/go/http.json')).toHaveLength(0);
      // The browser's send of a page the instance served counts under the same path;
      // a path it never served stays outside the set.
      expect((await send(sink, '/blog/hello-world', '/blog/hello-world', 1))[0]?.route).toBe('/blog/hello-world');
      expect((await send(sink, '/blog/forged', '/blog/forged', 2))[0]?.route).toBe('__unknown__');
      // On a locale's domain the browser's path lacks the prefix the server's view recorded:
      // the route it was told wins over its path.
      expect((await visit(sink, '/fr/blog/hello-world'))[0]?.route).toBe('/fr/blog/hello-world');
      expect((await send(sink, '/blog/hello-world', '/fr/blog/hello-world', 4))[0]?.route).toBe('/fr/blog/hello-world');
      // A page the instance answered live, not from build output, is no served path either.
      expect((await send(sink, '/docs/not/a/page', '/docs/not/a/page', 3))[0]?.route).toBe('__unknown__');
    },
  );
});

describe('a form submitted from a page the build declared', () => {
  it('counts under the path its views count under', async () => {
    const sink = await startApp();

    await testApp?.fetch('/docs/agents', { method: 'POST', headers: { 'user-agent': CHROME_UA } });
    await runtime?.queue.drain(1000);

    expect(sink.named('form_submit').map((row) => row.route)).toEqual(['/docs/agents']);
  });
});

describe('declaredRoute', () => {
  const known = new Set(KNOWN);

  it('answers a declared path, rooted or not, without its query, fragment or trailing slash', () => {
    expect(declaredRoute('/docs/agents', known)).toBe('/docs/agents');
    expect(declaredRoute('docs/agents', known)).toBe('/docs/agents');
    expect(declaredRoute('/docs/agents/', known)).toBe('/docs/agents');
    expect(declaredRoute('/docs/agents?x=1#top', known)).toBe('/docs/agents');
    expect(declaredRoute('/', known)).toBe('/');
    expect(declaredRoute('', known)).toBe('/');
    expect(declaredRoute('/docs/tooling-%26-workspace', known)).toBe('/docs/tooling-&-workspace');
  });

  it('never decodes a segment into two, nor fails on a malformed escape', () => {
    expect(declaredRoute('/docs%2Fagents', known)).toBeUndefined();
    expect(declaredRoute('/docs/%E0%A4%A', known)).toBeUndefined();
  });

  it('answers nothing for a path outside the set', () => {
    expect(declaredRoute('/docs/agents.json', known)).toBeUndefined();
    expect(declaredRoute('/blog/hello-world', known)).toBeUndefined();
    expect(declaredRoute(null, known)).toBeUndefined();
    expect(declaredRoute(undefined, known)).toBeUndefined();
    expect(declaredRoute('/docs/agents', new Set())).toBeUndefined();
  });
});
