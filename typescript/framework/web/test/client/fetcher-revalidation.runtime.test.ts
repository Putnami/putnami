import { beforeAll, describe, expect } from 'bun:test';
import { specTest } from '@putnami/runtime/spectest';
import { resolve } from 'node:path';
import type { FetcherRevalidationReport } from '../fixtures/fetcher-revalidation/browser';

const packageRoot = resolve(import.meta.dir, '..', '..');
const BROWSER_TIMEOUT_MS = 20_000;
const HOOK_TIMEOUT_MS = BROWSER_TIMEOUT_MS + 5000;

/**
 * Posts through the framework's `useFetcher` in a DOM, in a separate browser
 * process, and checks which posts ran the page's loader again.
 */
describe('a fetcher submission', () => {
  let report: FetcherRevalidationReport;

  // The hook outlasts the spawn, so a browser process that runs out of time
  // reports its own error.
  beforeAll(() => {
    const child = Bun.spawnSync({
      cmd: [process.execPath, resolve(packageRoot, 'test/fixtures/fetcher-revalidation/browser.ts')],
      cwd: packageRoot,
      stdout: 'pipe',
      stderr: 'pipe',
      timeout: BROWSER_TIMEOUT_MS,
    });
    if (child.exitCode !== 0) {
      throw new Error(`the browser process failed:\n${child.stderr.toString()}`);
    }
    report = JSON.parse(child.stdout.toString()) as FetcherRevalidationReport;
  }, HOOK_TIMEOUT_MS);

  specTest(
    'runs no loader after its action when it says defaultShouldRevalidate: false',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'router-api',
      check: 'a-fetcher-submission-without-revalidation-runs-no-loader',
    },
    () => {
      expect(report.errors).toEqual([]);
      expect(report.data['withoutRevalidation']).toEqual({ saved: 1 });
      expect(report.loaderRuns['withoutRevalidation']).toBe(0);
      // The same post without the option runs the loader again: the check above is not vacuous.
      expect(report.data['default']).toEqual({ saved: 2 });
      expect(report.loaderRuns['default']).toBe(1);
    },
  );
});
