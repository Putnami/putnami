/**
 * The fragment-navigation fixture in a real browser: a page the server
 * rendered hydrates with `hydratePage` in a headless Chromium, which follows a
 * link to an in-page `#section`, steps back and forward, and scrolls for real.
 * The happy-dom suite (`fragment-navigation.runtime.test.ts`) stands in for
 * the browser's own fragment steps; this one lets Chromium take them. It needs
 * a Chromium: `PUTNAMI_TEST_CHROME`, Playwright's, or one on the PATH. A host
 * without one, such as the CI image, skips it, never passes it.
 */
import { afterAll, beforeAll, describe, expect, setDefaultTimeout, test } from 'bun:test';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import React from 'react';
import { renderToString } from 'react-dom/server';
import { StaticRouterProvider } from '../../src/client/bindings/provider';
import { createStaticRouter } from '../../src/client/bindings/static-router';
import { safeJsonForScript } from '../../src/ssr/safe-json';
import { createStaticHandler, hydrationPayload, type StaticContext } from '../../src/shared/router/static-handler';
import { fragmentRoutes } from '../fixtures/fragment-navigation/app';
import type { ChromiumFragmentReport } from '../fixtures/fragment-navigation/chromium';
import { CHROME, openBrowser } from '../utils/chromium';

setDefaultTimeout(120_000);

const packageRoot = join(import.meta.dir, '..', '..');
const run = CHROME ? test : test.skip;

/** The document the server sends for `/page`: its markup and the data the router hydrates from. */
async function serverDocument(): Promise<string> {
  const routes = fragmentRoutes((id) => ({ id }));
  const context = (await createStaticHandler(routes).query(new Request('http://127.0.0.1/page'))) as StaticContext;
  const html = renderToString(
    React.createElement(StaticRouterProvider, { router: createStaticRouter(routes, context) }),
  );
  return (
    '<!doctype html><html><body style="margin:0"><div id="root">' +
    html +
    `</div><script>window.__staticRouterHydrationData = ${safeJsonForScript(hydrationPayload(context))};</script>` +
    '<script type="module" src="/app.js"></script></body></html>'
  );
}

describe('fragment navigation in a hydrated page, in Chromium', () => {
  let report: ChromiumFragmentReport | undefined;
  const outdir = mkdtempSync(join(tmpdir(), 'putnami-web-fragment-navigation-'));

  afterAll(() => {
    rmSync(outdir, { recursive: true, force: true });
  });

  beforeAll(async () => {
    if (!CHROME) return;
    const built = await Bun.build({
      entrypoints: [join(packageRoot, 'test/fixtures/fragment-navigation/chromium.ts')],
      target: 'browser',
      minify: true,
      outdir,
      define: { 'process.env.NODE_ENV': '"production"' },
    });
    if (!built.success) throw new Error(built.logs.map((log) => log.message).join('\n'));
    const script = await (built.outputs[0] as Blob).text();
    const page = await serverDocument();
    const server = Bun.serve({
      port: 0,
      hostname: '127.0.0.1',
      fetch: (request) =>
        new URL(request.url).pathname === '/app.js'
          ? new Response(script, { headers: { 'Content-Type': 'text/javascript' } })
          : new Response(page, { headers: { 'Content-Type': 'text/html' } }),
    });
    const browser = await openBrowser(CHROME as string, `http://127.0.0.1:${server.port}/page`);
    try {
      await browser.waitFor('typeof window.__fragmentNavigation', 'string', 'the fragment navigation report');
      const answer = JSON.parse(String(await browser.evaluate('window.__fragmentNavigation'))) as
        | ChromiumFragmentReport
        | { failed: string };
      if ('failed' in answer) throw new Error(`the navigation failed in Chromium:\n${answer.failed}`);
      report = answer;
    } finally {
      await browser.close();
      await server.stop(true);
    }
  });

  run('hydrates without a mismatch, and keeps the scroll to the target of a fragment link', () => {
    expect(report?.errors).toEqual([]);
    expect(report?.sectionY).toBeGreaterThan(1000);
    expect(report?.steps['fragmentLink']).toEqual({ rendered: '/page#section', scrolls: ['into section'], loads: [] });
  });

  run('keeps the loaded data on back and forward, and restores each position', () => {
    expect(report?.steps['backDropsTheFragment']).toEqual({ rendered: '/page', scrolls: ['top 0'], loads: [] });
    expect(report?.steps['forwardToTheFragment']).toEqual({
      rendered: '/page#section',
      scrolls: [`top ${report?.sectionY}`],
      loads: [],
    });
  });

  run('still runs the loaders for a link that drops the fragment, a revalidation and a query change', () => {
    const loads = (name: string) => [...(report?.steps[name]?.loads ?? [])].sort();
    expect(loads('linkDropsTheFragment')).toEqual(['layout', 'page']);
    expect(loads('revalidate')).toEqual(['layout', 'page']);
    expect(loads('queryLink')).toEqual(['layout', 'page']);
  });
});
