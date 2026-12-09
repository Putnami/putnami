import { useNavigate as useRouterNavigate } from '../bindings/hooks';
import type { NavigateFunction } from '../../shared/router.types';

/** Returns a function that navigates to a location, or steps through the history. */
export function useNavigate(): NavigateFunction {
  return useRouterNavigate() as NavigateFunction;
}
