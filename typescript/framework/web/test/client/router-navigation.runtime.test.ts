import { beforeAll, describe, expect, it } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { resolve } from 'node:path';
import type { RouterNavigationReport } from '../fixtures/router-navigation/browser';

const packageRoot = resolve(import.meta.dir, '..', '..');
const BROWSER_TIMEOUT_MS = 20_000;
const HOOK_TIMEOUT_MS = BROWSER_TIMEOUT_MS + 5000;
const scroll = {
  feature: 'typescript/web-application-delivery',
  requirement: 'navigation-scroll',
} as const;

/**
 * Navigates a memory router whose root route restores scroll, in a DOM, in a
 * separate browser process, and checks where the window scrolled and which
 * documents it loaded.
 */
describe('client navigation in a router', () => {
  let report: RouterNavigationReport;

  // The hook outlasts the spawn, so a browser process that runs out of time
  // reports its own error.
  beforeAll(() => {
    const child = Bun.spawnSync({
      cmd: [process.execPath, resolve(packageRoot, 'test/fixtures/router-navigation/browser.ts')],
      cwd: packageRoot,
      stdout: 'pipe',
      stderr: 'pipe',
      timeout: BROWSER_TIMEOUT_MS,
    });
    if (child.exitCode !== 0) {
      throw new Error(`the browser process failed:\n${child.stderr.toString()}`);
    }
    report = JSON.parse(child.stdout.toString()) as RouterNavigationReport;
  }, HOOK_TIMEOUT_MS);

  specTest('scrolls a new page to the top', { ...scroll, check: 'a-new-location-scrolls-to-the-top' }, () => {
    expect(report.errors).toEqual([]);
    expect(report.scrolls['newPage']).toEqual(['top 0']);
  });

  specTest('scrolls to the hash target', { ...scroll, check: 'a-new-location-scrolls-to-its-hash-target' }, () => {
    expect(report.scrolls['hash']).toEqual(['into target']);
  });

  specTest(
    'restores the saved position on back',
    { ...scroll, check: 'back-and-forward-restore-the-saved-position' },
    () => {
      expect(report.scrolls['back']).toEqual(['top 250']);
    },
  );

  it('keeps the position when the navigation asks to', () => {
    expect(report.scrolls['preventScrollReset']).toEqual([]);
  });

  it('keeps the position after a post that does not redirect, and resets it after one that does or a get form', () => {
    expect(report.scrolls['formPage']).toEqual(['top 0']);
    expect(report.scrolls['postKeeps']).toEqual([]);
    expect(report.scrolls['postRedirects']).toEqual(['top 0']);
    expect(report.scrolls['getForm']).toEqual(['top 0']);
  });

  it("keeps the position after a fetcher's redirect that says preventScrollReset, and resets it without", () => {
    expect(report.scrolls['fetcherRedirectKeeps']).toEqual([]);
    expect(report.scrolls['fetcherRedirectResets']).toEqual(['top 0']);
  });

  specTest(
    'loads a server-only redirect target as a document',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'redirect-outside-the-router',
      check: 'a-redirect-to-a-page-the-router-does-not-render-loads-a-document',
    },
    () => {
      expect(report.documentLoads).toEqual(['/login']);
      expect(report.locations['toLogin']).not.toBe('/login');
    },
  );

  specTest(
    'follows a redirect to a router page in the router',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'redirect-outside-the-router',
      check: 'a-redirect-to-a-router-page-stays-in-the-router',
    },
    () => {
      expect(report.locations['toB']).toBe('/b');
      expect(report.documentLoads).not.toContain('/b');
    },
  );

  specTest(
    'loads the data of a navigation under two layouts in one request, and of a revalidation too',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'layout-loader-endpoint',
      check: 'a-navigation-under-two-layouts-sends-one-data-request',
    },
    () => {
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
    },
  );
});
