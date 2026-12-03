import { AnalyticsPlugin } from '@putnami/analytics';
import { application, type Application } from '@putnami/application';
import { createPutnamiSiteApp } from 'putnami.dev';
import { getWorkspaceRoot, joinPath } from '@putnami/utils';

const productionSiteRoot = joinPath(getWorkspaceRoot(), 'sites', 'putnami.dev');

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
    contentLockPath: joinPath(productionSiteRoot, 'content.lock.json'),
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
