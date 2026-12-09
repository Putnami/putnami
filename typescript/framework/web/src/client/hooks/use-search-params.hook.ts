import { useSearchParams as useRouterSearchParams } from '../bindings/hooks';
import type { SetURLSearchParams, URLSearchParamsInit } from '../../shared/router.types';

/**
 * Returns the query of the current location and a function that sets it, from
 * a value or from a function of the current params.
 */
export function useSearchParams(defaultInit?: URLSearchParamsInit): [URLSearchParams, SetURLSearchParams] {
  return useRouterSearchParams(defaultInit) as [URLSearchParams, SetURLSearchParams];
}
