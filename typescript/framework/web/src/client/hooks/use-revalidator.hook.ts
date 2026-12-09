import { useRevalidator as useRouterRevalidator } from '../bindings/hooks';
import type { Revalidator } from '../../shared/router.types';

/** Returns a function that runs the page's loaders again outside a navigation, and its state. */
export function useRevalidator(): Revalidator {
  return useRouterRevalidator() as Revalidator;
}
