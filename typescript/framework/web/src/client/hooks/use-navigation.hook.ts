import { useNavigation as useRouterNavigation } from '../bindings/hooks';
import type { Navigation } from '../../shared/router.types';

/** Returns the navigation in flight, or an `idle` one. */
export function useNavigation(): Navigation {
  return useRouterNavigation() as Navigation;
}
