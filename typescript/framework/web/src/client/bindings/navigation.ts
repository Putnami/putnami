import { joinBasename } from '../../shared/router/paths';
import type { RouterState } from '../../shared/router.types';
import { createNavigationTracker } from '../router/navigation-tracking';
import type { BindingRouter } from './contexts';

/**
 * Dispatches one `putnami:navigation` DOM event per client route change of
 * `router`, so a plugin observes navigation without patching the router. The
 * page the router starts on dispatches nothing: the server already rendered,
 * and recorded, that view.
 *
 * @returns The function that stops the dispatch.
 */
export function dispatchNavigations(router: BindingRouter): () => void {
  // The event carries the paths the browser shows: the basename included, as React Router's state holds them.
  const full = <L extends { pathname: string }>(location: L): L => ({
    ...location,
    pathname: joinBasename(router.basename, location.pathname),
  });
  const track = createNavigationTracker(full(router.state.location));
  const unsubscribe = router.subscribe((state) =>
    track({ ...state, location: full(state.location) } as unknown as RouterState),
  );
  return () => void unsubscribe();
}
