/**
 * The route-announcement fixture in a real browser: the document the page
 * renderer sends hydrates in a headless Chromium, whose focus rules happy-dom
 * (`route-announcement.runtime.test.ts`) only stands in for. It needs a
 * Chromium: `PUTNAMI_TEST_CHROME`, Playwright's, or one on the PATH. A host
 * without one, such as the CI image, skips it, never passes it.
 */
import { afterAll, beforeAll, describe, expect, setDefaultTimeout, test } from 'bun:test';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { serverDocument } from '../fixtures/route-announcement/document';
import { ANNOUNCED_STEPS } from '../fixtures/route-announcement/expected';
import type { RouteAnnouncementReport } from '../fixtures/route-announcement/navigation';
import { CHROME, openBrowser } from '../utils/chromium';

setDefaultTimeout(120_000);

const packageRoot = join(import.meta.dir, '..', '..');
const run = CHROME ? test : test.skip;

describe('the announcement of a client navigation, in Chromium', () => {
  let report: RouteAnnouncementReport | undefined;
  const outdir = mkdtempSync(join(tmpdir(), 'putnami-web-route-announcement-'));

  afterAll(() => {
    rmSync(outdir, { recursive: true, force: true });
  });

  beforeAll(async () => {
    if (!CHROME) return;
    const built = await Bun.build({
      entrypoints: [join(packageRoot, 'test/fixtures/route-announcement/chromium.ts')],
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
    const browser = await openBrowser(CHROME as string, `http://127.0.0.1:${server.port}/a`);
    try {
      await browser.waitFor('typeof window.__routeAnnouncement', 'string', 'the announcement report');
      const answer = JSON.parse(String(await browser.evaluate('window.__routeAnnouncement'))) as
        | RouteAnnouncementReport
        | { failed: string };
      if ('failed' in answer) throw new Error(`the navigation failed in Chromium:\n${answer.failed}`);
      report = answer;
    } finally {
      await browser.close();
      await server.stop(true);
    }
  });

  run('hydrates without a mismatch the document that carries the live region', () => {
    expect(report?.errors).toEqual([]);
    expect(report?.region).toEqual({ role: 'status', live: 'polite', text: '', insideRoot: false });
  });

  run('announces each new page and focuses it, and stays silent when the page stays', () => {
    // Chromium itself takes the focus off a plain link it follows to a fragment, as on any page.
    expect(report?.steps).toEqual({ ...ANNOUNCED_STEPS, fragment: { announced: null, focused: 'body' } });
  });

  run('focuses the heading without an outline', () => {
    expect(report?.heading).toEqual({ outline: 'none', tabIndex: '-1' });
  });
});
