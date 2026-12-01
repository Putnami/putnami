/**
 * Documentation pages that moved to a new URL: the old path under `/docs/`
 * (the docs route splat) mapped to the new URL.
 *
 * A moved path redirects only when no published page answers it. The docs
 * loader resolves the path first, so a page published at an old path wins over
 * its redirect. The site therefore stays correct while a content bundle still
 * serves the old tree, and a path reused by a new page is never hidden.
 *
 * Pages that moved into Labs redirect before any lookup: see
 * `resolveMovedToLabs` in `lib/support/labs.ts`.
 */
export const MOVED_DOCS_PAGES: ReadonlyMap<string, string> = new Map([
  // The platform docs were regrouped by the reader's path: start, how it
  // works, hosting, factory, agents and reference.
  ['platform/overview', '/docs/platform'],
  ['platform/install', '/docs/platform/start/connect-your-repository'],
  ['platform/setup', '/docs/platform/start/connect-your-repository'],
  ['platform/login', '/docs/platform/reference/workspace-settings'],
  ['platform/deploy/first-deploy', '/docs/platform/start/first-deploy'],
  ['platform/deploy/environments-follow-channels', '/docs/platform/how-it-works/releases-and-environments'],
  ['platform/deploy', '/docs/platform/hosting/add-an-environment'],
  ['platform/build-cache', '/docs/platform/reference/build-cache-and-registries'],
  ['platform/registries', '/docs/platform/reference/build-cache-and-registries'],
  ['platform/runtime', '/docs/platform/hosting/config-and-secrets'],
  ['platform/database', '/docs/platform/hosting/database-and-migrations'],
  ['platform/storage', '/docs/platform/hosting/storage-and-events'],
  ['platform/events', '/docs/platform/hosting/storage-and-events'],
  ['platform/observability', '/docs/platform/hosting/debug-a-service'],
  ['platform/cli', '/docs/platform/reference/cli'],
  ['platform/contracts', '/docs/platform/reference/files'],
  ['platform/ci', '/docs/platform/factory/hosted-ci'],
  ['platform/agency', '/docs/platform/factory/set-up-review'],
  ['platform/agent-environments', '/docs/platform/agents/agent-and-ci-environments'],
  ['platform/notifications', '/docs/platform/agents/notifications'],
  ['platform/source', '/docs/platform/factory/connect-code-and-tickets'],
  ['platform/mcp', '/docs/platform/agents/connect-an-agent'],
  ['platform/factory', '/docs/platform/how-it-works/journey-of-a-change'],
  ['platform/factory/validation', '/docs/platform/factory/validate-a-change'],
  ['platform/factory/verdict-policy', '/docs/platform/reference/verdict-policy'],
  ['platform/security', '/docs/platform/how-it-works/security-and-data'],
]);

/** What a docs URL path answers: a published page, a moved page, or nothing. */
export type DocsPathResolution =
  | { kind: 'page'; contentPath: string }
  | { kind: 'moved'; location: string }
  | { kind: 'missing' };

/**
 * Resolve a docs URL path (the route splat, without `/docs/`) against the
 * published tree first, and against {@link MOVED_DOCS_PAGES} only when no page
 * answers it.
 */
export async function resolveDocsPath(
  urlPath: string,
  resolveContentPath: (urlPath: string) => Promise<string | undefined>,
): Promise<DocsPathResolution> {
  const contentPath = await resolveContentPath(urlPath);
  if (contentPath) {
    return { kind: 'page', contentPath };
  }
  const location = MOVED_DOCS_PAGES.get(urlPath);
  return location ? { kind: 'moved', location } : { kind: 'missing' };
}
