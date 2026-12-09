import { createMemoryHistory } from '../../src/shared/router/history';
import type { HydrationData } from '../../src/shared/router/hydration';
import { createRouter, type Router } from '../../src/shared/router/router';
import type { RouteObject } from '../../src/shared/router.types';

/**
 * A router over an in-memory history at `http://localhost`, initialized: the
 * first page loads unless the hydration data completes it. It renders in
 * `RouterProvider` as the browser router does.
 */
export function createMemoryRouter(
  routes: RouteObject[],
  opts: { initialEntries?: string[]; initialIndex?: number; basename?: string; hydrationData?: HydrationData } = {},
): Router {
  const history = createMemoryHistory(opts.initialEntries ?? ['/'], { initialIndex: opts.initialIndex });
  const router = createRouter({ routes, history, basename: opts.basename, hydrationData: opts.hydrationData });
  router.initialize();
  return router;
}
