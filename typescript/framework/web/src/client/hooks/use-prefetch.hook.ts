import type { FetcherWithComponents, RelativeRoutingType, To } from '../../shared/router.types';
import { type PrefetchBehavior, usePrefetch as useRouterPrefetch } from '../bindings/link';
import { useFetcher } from './use-fetcher.hook';

export type { PrefetchBehavior } from '../bindings/link';

/**
 * Prefetches a route's code and data when triggered.
 *
 * It loads the route modules and warms the JSON loader endpoint
 * (`{basename}{path}.json{query}`) so that client-side navigation has both
 * ready. It does not run the route's loader: a loader that redirects would
 * navigate on a hover.
 */
export function usePrefetch(
  to: To,
  prefetch: PrefetchBehavior = 'none',
  relative?: RelativeRoutingType,
): {
  load: () => void;
  /** @deprecated The prefetch no longer loads this fetcher; it stays idle. */
  fetcher: FetcherWithComponents;
} {
  const fetcher = useFetcher();
  const { load } = useRouterPrefetch(to, prefetch, relative);
  return { load, fetcher };
}
