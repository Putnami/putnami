/**
 * Build-time docs path enumeration.
 *
 * The web generate hook asks the page for its static paths before the
 * application generate hook runs. Materialize the lock-pinned bundles and write
 * the pages generated from the support catalog here so a cold build sees the
 * same docs tree as every later build.
 */
import { getProjectRoot, getWorkspaceRoot, joinPath } from '@putnami/utils';
import { materializeContentBundles } from '../content/materialize';
import { publishSupportPage } from '../support/publish';
import { getDocsPaths, invalidateNavCache } from './navigation.server';

export interface DocsStaticPathDependencies {
  materialize: typeof materializeContentBundles;
  publishSupport: typeof publishSupportPage;
  invalidate: typeof invalidateNavCache;
  enumerate: typeof getDocsPaths;
  projectRoot: string;
  workspaceRoot: string;
  lockPath: string;
}

export async function getMaterializedDocsPaths(overrides: Partial<DocsStaticPathDependencies> = {}): Promise<string[]> {
  const projectRoot = overrides.projectRoot ?? getProjectRoot();
  const workspaceRoot = overrides.workspaceRoot ?? getWorkspaceRoot();
  // The page tree is shared by the production and staging workloads, so the
  // content pin belongs to its owning source project rather than whichever
  // workload happens to be generating it.
  const lockPath = overrides.lockPath ?? joinPath(workspaceRoot, 'sites', 'putnami.dev', 'content.lock.json');

  await (overrides.materialize ?? materializeContentBundles)({ projectRoot, workspaceRoot, lockPath });
  (overrides.publishSupport ?? publishSupportPage)({ projectRoot, workspaceRoot });

  // A path reader may already have populated the process-local cache before
  // this callback. Always rescan the now-complete tree.
  (overrides.invalidate ?? invalidateNavCache)();
  return (overrides.enumerate ?? getDocsPaths)();
}
