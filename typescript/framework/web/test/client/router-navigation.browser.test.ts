/**
 * The router-navigation fixture in a real browser: the navigation the
 * happy-dom suite (`router-navigation.runtime.test.ts`) checks, built for the
 * browser and run in a headless Chromium, where the page scrolls for real.
 * It needs a Chromium: `PUTNAMI_TEST_CHROME`, Playwright's, or one on the
 * PATH. A host without one, such as the CI image, skips it, never passes it;
 * the happy-dom suite proves the requirements everywhere.
 */
import { afterAll, beforeAll, describe, expect, setDefaultTimeout, test } from 'bun:test';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import type { RouterNavigationReport } from '../fixtures/router-navigation/navigation';
import { CHROME, openBrowser } from '../utils/chromium';

setDefaultTimeout(120_000);

const packageRoot = join(import.meta.dir, '..', '..');
const run = CHROME ? test : test.skip;

describe('client navigation in a router, in Chromium', () => {
  let report: RouterNavigationReport | undefined;
  const outdir = mkdtempSync(join(tmpdir(), 'putnami-web-router-navigation-'));

  afterAll(() => {
    rmSync(outdir, { recursive: true, force: true });
  });

  beforeAll(async () => {
    if (!CHROME) return;
    const built = await Bun.build({
      entrypoints: [join(packageRoot, 'test/fixtures/router-navigation/chromium.ts')],
      target: 'browser',
      minify: true,
      outdir,
      define: { 'process.env.NODE_ENV': '"production"' },
    });
    if (!built.success) throw new Error(built.logs.map((log) => log.message).join('\n'));
    const script = await (built.outputs[0] as Blob).text();
    // Every path serves the same page, so the router decides what it renders and a step back reloads nothing.
    const server = Bun.serve({
      port: 0,
      hostname: '127.0.0.1',
      fetch: (request) =>
        new URL(request.url).pathname === '/app.js'
          ? new Response(script, { headers: { 'Content-Type': 'text/javascript' } })
          : new Response(
              '<!doctype html><html><body style="min-height:5000px;margin:0"><div id="root"></div><script type="module" src="/app.js"></script></body></html>',
              { headers: { 'Content-Type': 'text/html' } },
            ),
    });
    const page = await openBrowser(CHROME as string, `http://127.0.0.1:${server.port}/a`);
    try {
      await page.waitFor('typeof window.__routerNavigation', 'string', 'the navigation report');
      const answer = JSON.parse(String(await page.evaluate('window.__routerNavigation'))) as
        | RouterNavigationReport
        | { failed: string };
      if ('failed' in answer) throw new Error(`the navigation failed in Chromium:\n${answer.failed}`);
      report = answer;
    } finally {
      await page.close();
      await server.stop(true);
    }
  });

  run('scrolls to the top, the hash target, the saved position on back, nowhere when asked or after a post', () => {
    expect(report?.errors).toEqual([]);
    expect(report?.scrolls).toEqual({
      newPage: ['top 0'],
      hash: ['into target'],
      back: ['top 250'],
      preventScrollReset: [],
      formPage: ['top 0'],
      postKeeps: [],
      postRedirects: ['top 0'],
      getForm: ['top 0'],
      fetcherFormPage: ['top 0'],
      fetcherRedirectKeeps: [],
      fetcherRedirectResets: ['top 0'],
    });
  });

  run('loads a server-only redirect target as a document, and follows a router page in the router', () => {
    expect(report?.documentLoads).toEqual(['/login']);
    expect(report?.locations['toLogin']).not.toBe('/login');
    expect(report?.locations['toB']).toBe('/b');
  });

  run('loads the data of a navigation under two layouts in one request, and of a revalidation too', () => {
    if (!report) throw new Error('no navigation report');
    const intro = ['root-docs-layout', 'root-docs-guide-layout', 'root-docs-guide-intro-page'];
    const setup = ['root-docs-layout', 'root-docs-guide-layout', 'root-docs-guide-setup-page'];
    expect(report.dataRequests).toEqual({
      twoLayouts: [{ url: '/docs/guide/intro.data?tab=1', routes: intro }],
      sibling: [{ url: '/docs/guide/setup.data?tab=1', routes: ['root-docs-guide-setup-page'] }],
      revalidation: [{ url: '/docs/guide/setup.data?tab=1', routes: setup }],
    });
    expect(JSON.parse(report.locations['docsData'] ?? '{}')).toMatchObject(
      Object.fromEntries(setup.map((id) => [id, id])),
    );
  });
});
