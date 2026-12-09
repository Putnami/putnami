import { useLocation as useRouterLocation } from '../bindings/hooks';
import type { Location } from '../../shared/router.types';

/** Returns the history entry the router renders. */
// biome-ignore lint/suspicious/noExplicitAny: state is what a navigation passed, typed by the reader
export function useLocation<State = any>(): Location<State> {
  return useRouterLocation<State>();
}
