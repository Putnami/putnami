import { type FetcherWithComponents as RouterFetcher, useFetcher as useRouterFetcher } from 'react-router';
import type { FetcherWithComponents } from '../../shared/router.types';

/** Holds when every field of the framework's fetcher exists on React Router's: the cast below hides no missing one. */
type EveryFieldExists<Missing> = [Missing] extends [never] ? true : never;
const fieldsExist: EveryFieldExists<Exclude<keyof FetcherWithComponents, keyof RouterFetcher<unknown>>> = true;
void fieldsExist;

/**
 * Returns a fetcher: it loads a route's data or submits to an action without
 * navigating, with a `Form` bound to it. A submission runs the page's loaders
 * again after its action unless it says `defaultShouldRevalidate: false`.
 */
// biome-ignore lint/suspicious/noExplicitAny: the data is what the route answered, typed by the reader
export function useFetcher<TData = any>(options?: { key?: string }): FetcherWithComponents<TData> {
  return useRouterFetcher(options) as unknown as FetcherWithComponents<TData>;
}
