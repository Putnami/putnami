import { describe, expect, it } from 'bun:test';
import { specTest } from '@putnami/spectest';
import { MOVED_DOCS_PAGES, resolveDocsPath } from '../src/lib/docs/moved-pages';

const REQUIREMENT = {
  feature: 'putnami-dev/public-documentation',
  requirement: 'moved-pages-redirect-when-unresolved',
} as const;

/** A published tree that holds only the given paths. */
function tree(pages: Record<string, string>): (urlPath: string) => Promise<string | undefined> {
  return async (urlPath) => pages[urlPath];
}

describe('moved documentation pages', () => {
  specTest(
    'redirects a moved path that no published page answers to its new URL',
    { ...REQUIREMENT, check: 'moved-path-redirects-to-its-new-url' },
    async () => {
      const resolved = await resolveDocsPath('platform/deploy', tree({}));
      expect(resolved).toEqual({ kind: 'moved', location: '/docs/platform/hosting/add-an-environment' });
    },
  );

  specTest(
    'never redirects a moved path that a published page answers',
    { ...REQUIREMENT, check: 'published-path-is-never-redirected' },
    async () => {
      const resolved = await resolveDocsPath(
        'platform/deploy',
        tree({ 'platform/deploy': 'platform/05-deploy/index.md' }),
      );
      expect(resolved).toEqual({ kind: 'page', contentPath: 'platform/05-deploy/index.md' });
    },
  );

  it('answers missing for a path that is neither published nor moved', async () => {
    expect(await resolveDocsPath('platform/not-a-page', tree({}))).toEqual({ kind: 'missing' });
  });

  it('keys each move by its docs route splat and points it at a docs URL', () => {
    for (const [from, to] of MOVED_DOCS_PAGES) {
      expect(from).not.toStartWith('/');
      expect(from).not.toEndWith('/');
      expect(to).toStartWith('/docs/');
    }
  });

  it('never points a move at another moved path', () => {
    // A chain answers with two redirects, and a loop never answers.
    for (const to of MOVED_DOCS_PAGES.values()) {
      expect(MOVED_DOCS_PAGES.has(to.slice('/docs/'.length))).toBe(false);
    }
  });
});
