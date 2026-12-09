import { useNavigate as useRouterNavigate } from 'react-router';
import type { NavigateFunction } from '../../shared/router.types';

/** Returns a function that navigates to a location, or steps through the history. */
export function useNavigate(): NavigateFunction {
  return useRouterNavigate() as NavigateFunction;
}
