import { AnalyticsPlugin } from '@putnami/analytics';
import { application, type Application } from '@putnami/application';
import { createPutnamiSiteApp } from 'putnami.dev';
import { getProjectRoot, joinPath } from '@putnami/utils';

export function resolveProductionContentLockPath(projectRoot: string = getProjectRoot()): string {
  return joinPath(projectRoot, '..', 'putnami.dev', 'content.lock.json');
}

export function createStagingApp(port?: number): Application {
  const site = createPutnamiSiteApp({
    analytics: false,
    // Keep generated loader identities owned by the staging workload even
    // though its composition is shared with putnami.dev.
    application: application(),
    // The feature declarations belong to the owning putnami.dev project. This
    // workload publishes its own staging requirements instead of re-attributing
    // the production site's authored evidence to a wrapper project.
    featureEvidence: false,
    api: {
      scanPath: 'src/api',
    },
    react: {
      scanPath: 'src/app',
    },
    http: port === undefined ? undefined : { port },
    // Generate runs with the staging project as its root, so the adjacent
    // production lock remains the one canonical content pin. At runtime the
    // container root is /app and the overlay is disabled; resolving from the
    // project root is still safe and never requires a packaged workspace.
    contentLockPath: resolveProductionContentLockPath(),
    responseHeaders: {
      'X-Robots-Tag': 'noindex, nofollow',
    },
  });
  if (site.findPlugin(AnalyticsPlugin)) {
    throw new Error('staging.putnami.dev must not compose audience analytics');
  }
  return site;
}

export const app = () => createStagingApp();
