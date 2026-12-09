import type { FetcherWithComponents } from '../../shared/router.types';
import { useFetcher as useRouterFetcher } from '../bindings/form';

/**
 * Returns a fetcher: it loads a route's data or submits to an action without
 * navigating, with a `Form` bound to it. A submission runs the page's loaders
 * again after its action unless it says `defaultShouldRevalidate: false`.
 */
// biome-ignore lint/suspicious/noExplicitAny: the data is what the route answered, typed by the reader
export function useFetcher<TData = any>(options?: { key?: string }): FetcherWithComponents<TData> {
  return useRouterFetcher<TData>(options);
}
