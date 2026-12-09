import { useNavigation as useRouterNavigation } from 'react-router';
import type { Navigation } from '../../shared/router.types';

/** Returns the navigation in flight, or an `idle` one. */
export function useNavigation(): Navigation {
  return useRouterNavigation() as Navigation;
}
