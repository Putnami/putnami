import { beforeAll, describe, expect } from 'bun:test';
import { resolve } from 'node:path';
import { specTest } from '@putnami/runtime/spectest';
import { serverDocument } from '../fixtures/route-announcement/document';
import { ANNOUNCED_STEPS } from '../fixtures/route-announcement/expected';
import type { RouteAnnouncementReport } from '../fixtures/route-announcement/navigation';

const packageRoot = resolve(import.meta.dir, '..', '..');
const BROWSER_TIMEOUT_MS = 20_000;
const HOOK_TIMEOUT_MS = BROWSER_TIMEOUT_MS + 5000;
const announced = {
  feature: 'typescript/web-application-delivery',
  requirement: 'navigation-announced',
} as const;

/**
 * Hydrates the document the page renderer sends in a DOM, in a separate
 * browser process, navigates, and checks what the live region says and what
 * has the focus.
 */
describe('the announcement of a client navigation', () => {
  let html: string;
  let report: RouteAnnouncementReport;

  // The hook outlasts the spawn, so a browser process that runs out of time
  // reports its own error.
  beforeAll(async () => {
    html = await serverDocument();
    const child = Bun.spawnSync({
      cmd: [process.execPath, resolve(packageRoot, 'test/fixtures/route-announcement/browser.ts')],
      cwd: packageRoot,
      stdin: new TextEncoder().encode(html),
      stdout: 'pipe',
      stderr: 'pipe',
      timeout: BROWSER_TIMEOUT_MS,
    });
    if (child.exitCode !== 0) {
      throw new Error(`the browser process failed:\n${child.stderr.toString()}`);
    }
    report = JSON.parse(child.stdout.toString()) as RouteAnnouncementReport;
  }, HOOK_TIMEOUT_MS);

  const expectSteps = (...names: string[]) => {
    const pick = (steps: RouteAnnouncementReport['steps']) =>
      Object.fromEntries(names.map((name) => [name, steps[name]]));
    expect(pick(report.steps)).toEqual(pick(ANNOUNCED_STEPS));
  };

  specTest(
    'renders an empty live region after the root, on the server',
    { ...announced, check: 'the-server-renders-the-live-region' },
    () => {
      expect(html).toContain(
        '</div><div id="putnami-route-announcer" role="status" aria-live="polite" aria-atomic="true" hidden></div>',
      );
      expect(report.region).toEqual({ role: 'status', live: 'polite', text: '', insideRoot: false });
      expect(report.errors).toEqual([]);
    },
  );

  specTest(
    'announces the title of a new page, else its heading, else its path',
    { ...announced, check: 'a-navigation-to-another-page-announces-it' },
    () => {
      expectSteps('link', 'back', 'forward', 'formRedirect', 'untitled', 'same', 'bare', 'plain');
      expectSteps(
        'waiting',
        'late',
        'waitingAgain',
        'leaving',
        'hidden',
        'render error',
        'error',
        'missing',
        'backFromMissing',
      );
    },
  );

  specTest(
    'focuses the target of the fragment, else the heading, else the main landmark, else the root',
    { ...announced, check: 'a-navigation-focuses-the-new-page' },
    () => {
      expectSteps('hash', 'link', 'back', 'bare', 'plain', 'hidden', 'waiting', 'late');
      expect(report.heading).toEqual({ outline: 'none', tabIndex: '-1' });
    },
  );

  specTest(
    'leaves the focus where the page or preventScrollReset puts it',
    { ...announced, check: 'a-page-that-places-the-focus-keeps-it' },
    () => {
      expectSteps('autofocus', 'effect', 'keep', 'keepWithoutFocus', 'moved');
    },
  );

  specTest(
    'says nothing and moves nothing when the page stays',
    { ...announced, check: 'a-step-that-keeps-the-page-announces-nothing' },
    () => {
      expectSteps('hydration', 'query', 'fragmentLink', 'fragment', 'revalidate', 'fetcher');
    },
  );
});
