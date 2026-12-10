import { afterEach, describe, expect, it } from 'bun:test';
import { HttpPlugin, HttpResponse } from '@putnami/application';
import { createTestApp, type TestApp } from '@putnami/application/testing';
import { resetConfigLoader } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { ACTION_OUTCOME_CONTEXT_KEY, contextSlots, readClientBootstrap } from '@putnami/web';
import type { AnalyticsBootstrap } from '../src/server/http/bootstrap';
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
