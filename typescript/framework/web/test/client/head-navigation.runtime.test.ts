import { beforeAll, describe, expect } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { resolve } from 'node:path';
import type { HeadNavigationReport } from '../fixtures/head-navigation/browser';

const packageRoot = resolve(import.meta.dir, '..', '..');
const BROWSER_TIMEOUT_MS = 20_000;
const HOOK_TIMEOUT_MS = BROWSER_TIMEOUT_MS + 5000;
const navigationHead = {
  feature: 'typescript/web-application-delivery',
  requirement: 'navigation-head',
} as const;

/**
 * Renders a memory router over the head the server rendered for its first
 * page, in a DOM, in a separate browser process, navigates, and checks the
 * title and meta tags after each step.
 */
describe('the head on client navigation', () => {
  let report: HeadNavigationReport;

  // The hook outlasts the spawn, so a browser process that runs out of time
  // reports its own error.
  beforeAll(() => {
    const child = Bun.spawnSync({
      cmd: [process.execPath, resolve(packageRoot, 'test/fixtures/head-navigation/browser.ts')],
      cwd: packageRoot,
      stdout: 'pipe',
      stderr: 'pipe',
      timeout: BROWSER_TIMEOUT_MS,
    });
    if (child.exitCode !== 0) {
      throw new Error(`the browser process failed:\n${child.stderr.toString()}`);
    }
    report = JSON.parse(child.stdout.toString()) as HeadNavigationReport;
  }, HOOK_TIMEOUT_MS);

  specTest(
    'keeps the head the server rendered for the first page',
    { ...navigationHead, check: 'the-first-render-keeps-the-server-head' },
    () => {
      expect(report.errors).toEqual([]);
      expect(report.heads['first']).toEqual({
        title: 'Not found',
        metas: ['description=Site', 'robots=noindex', 'version=1'],
      });
    },
  );

  specTest(
    'removes a tag that no mounted route renders',
    { ...navigationHead, check: 'a-tag-no-mounted-route-renders-leaves-the-head' },
    () => {
      expect(report.heads['docs']).toEqual({
        title: 'Docs',
        metas: ['description=Docs', 'og:title=Docs', 'version=1', 'x-ua-compatible=IE=edge'],
      });
      // The http-equiv tag of docs leaves, and the robots tag of missing comes back.
      expect(report.heads['about']?.metas).not.toContain('x-ua-compatible=IE=edge');
      expect(report.heads['missing']).toEqual({
        title: 'Not found',
        metas: ['description=Site', 'robots=noindex', 'version=1'],
      });
      expect(report.heads['plain']?.metas).toEqual([]);
    },
  );

  specTest(
    'gives back the layout tag when the page that replaced it unmounts',
    { ...navigationHead, check: 'a-layout-tag-comes-back-when-its-page-unmounts' },
    () => {
      // docs renders the layout's version tag with its props in another order:
      // it stays while the layout holds it.
      expect(report.heads['about']).toEqual({ title: 'Site', metas: ['description=Site', 'version=1'] });
    },
  );

  specTest(
    'keeps the title when no mounted route sets one',
    { ...navigationHead, check: 'the-title-stays-when-no-mounted-route-sets-one' },
    () => {
      expect(report.heads['plain']?.title).toBe('Not found');
    },
  );
});
