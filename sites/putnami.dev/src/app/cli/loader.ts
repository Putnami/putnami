import { loader } from '@putnami/web';
import type { SupportStatus } from '../../lib/support/catalog';
import { bundledSupportCatalog } from '../../lib/support/catalog.bundled';
import { catalogStatuses } from '../../lib/support/labs';
import { LANGUAGES, MONOREPO_TOOLS } from '../../lib/tools';

/** The catalog status of each language and monorepo tool the CLI page names, by extension id. */
export interface CliLoaderData {
  statuses: Record<string, SupportStatus>;
}

/**
 * Static: runs at build for the pre-rendered page, and again in the deployed
 * server when its ISR entry is refreshed. The catalog is compiled into the
 * server, so the page shows the statuses the build published.
 */
export default loader()
  .static()
  .handle(
    async (): Promise<CliLoaderData> => ({
      statuses: catalogStatuses(
        bundledSupportCatalog(),
        [...LANGUAGES, ...MONOREPO_TOOLS].map((target) => target.supportSubject),
      ),
    }),
  );
