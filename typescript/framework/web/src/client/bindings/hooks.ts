import { useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef } from 'react';
import { createSearchParams, searchParamsOf } from '../../shared/router/paths';
import { matchPath } from '../../shared/router/route-table';
import type {
  Location,
  NavigateFunction,
  NavigateOptions,
  Navigation,
  Params,
  PathMatch,
  PathParamKey,
  Revalidator,
  SetURLSearchParams,
  To,
  URLSearchParamsInit,
} from '../../shared/router.types';
import { RouteContext, useRouter, useRouterState } from './contexts';
import { matchesTo, resolveFrom, useResolved } from './resolve';

/**
 * The kept hooks of the router API, on the Putnami router: each reads the
 * provider's contexts and answers in the framework's public types, as React
 * Router's hook of the same name answers.
 */

const useIsomorphicLayoutEffect = typeof document === 'undefined' ? useEffect : useLayoutEffect;

/** Returns the history entry the router renders. */
// biome-ignore lint/suspicious/noExplicitAny: state is what a navigation passed, typed by the reader
export function useLocation<State = any>(): Location<State> {
  return useRouterState().location as Location<State>;
}

/** Returns the navigation in flight, or an `idle` one. */
export function useNavigation(): Navigation {
  return useRouterState().navigation as Navigation;
}

/**
 * Returns the params the current location matched, by name. Name the params
 * as keys (`useParams<'id'>()`) or as a record (`useParams<{ id: string }>()`).
 */
export function useParams<ParamsOrKey extends string | Record<string, string | undefined> = string>(): Readonly<
  [ParamsOrKey] extends [string] ? Params<ParamsOrKey> : Partial<ParamsOrKey>
> {
  const { matches } = useContext(RouteContext);
  return (matches[matches.length - 1]?.params ?? {}) as Readonly<
    [ParamsOrKey] extends [string] ? Params<ParamsOrKey> : Partial<ParamsOrKey>
  >;
}

/** Each segment decoded, a `/` it encodes kept encoded, as React Router decodes a pathname to match it. */
function decodePath(pathname: string): string {
  try {
    return pathname
      .split('/')
      .map((segment) => decodeURIComponent(segment).replace(/\//g, '%2F'))
      .join('/');
  } catch {
    return pathname;
  }
}

/**
 * The match of `pattern` against `pathname`, as React Router's `matchPath`
 * answers it: `end: false` matches a prefix of the path, and the base leaves
 * out what a splat matched.
 */
export function matchPattern<Key extends string>(
  pattern: { path: string; caseSensitive?: boolean; end?: boolean },
  pathname: string,
): PathMatch<Key> | null {
  const { path, end = true } = pattern;
  const prefix = !end && !path.endsWith('*');
  const matched = matchPath({ ...pattern, path: prefix ? `${path.replace(/\/+$/, '')}/*` : path }, pathname);
  if (!matched) return null;
  const params: Record<string, string | undefined> = { ...matched.params };
  const rest = params['*'] ?? '';
  if (prefix) delete params['*'];
  const base = pathname.slice(0, pathname.length - rest.length).replace(/(.)\/+$/, '$1');
  return { params: params as Params<Key>, pathname: prefix ? base : pathname, pathnameBase: base, pattern };
}

/**
 * Returns the match of a path pattern against the current location, or
 * `null`; a literal pattern types its params (`useMatch('/posts/:id')?.params.id`).
 */
export function useMatch<Path extends string>(
  pattern: Path | { path: Path; caseSensitive?: boolean; end?: boolean },
): PathMatch<PathParamKey<Path>> | null {
  const { pathname } = useRouterState().location;
  const { path, caseSensitive, end } = typeof pattern === 'string' ? { path: pattern } : pattern;
  return useMemo(
    () => matchPattern<PathParamKey<Path>>({ path, caseSensitive, end }, decodePath(pathname)),
    [path, caseSensitive, end, pathname],
  );
}

/** Returns the href of `to` resolved from the current route, the basename included. */
export function useHref(to: To, { relative }: { relative?: NavigateOptions['relative'] } = {}): string {
  return useRouter().createHref(useResolved(to, relative));
}

/**
 * Returns a function that navigates to a location resolved from the current
 * route, or steps through the history. A call made while the component
 * renders, before it mounts, does nothing, as in React Router.
 */
export function useNavigate(): NavigateFunction {
  const router = useRouter();
  const { matches } = useContext(RouteContext);
  const id = matches[matches.length - 1]?.route.id;
  const mounted = useRef(false);
  useIsomorphicLayoutEffect(() => {
    mounted.current = true;
  });
  // Stable for the route: an effect that depends on it runs once, and resolves from the state of the call.
  return useCallback(
    (to: To | number, options: NavigateOptions = {}) => {
      if (!mounted.current) return;
      if (typeof to === 'number') return router.navigate(to);
      const { relative, ...rest } = options;
      return router.navigate(resolveFrom(to, matchesTo(router, id), router.state.location.pathname, relative), rest);
    },
    [router, id],
  ) as NavigateFunction;
}

/**
 * Returns the query of the current location and a function that sets it, from
 * a value or from a function of the current params. The defaults fill the keys
 * the location lacks until the query is first set.
 */
export function useSearchParams(defaultInit?: URLSearchParamsInit): [URLSearchParams, SetURLSearchParams] {
  const defaults = useRef(createSearchParams(defaultInit));
  const set = useRef(false);
  const { search } = useRouterState().location;
  const navigate = useNavigate();
  const params = useMemo(() => searchParamsOf(search, set.current ? undefined : defaults.current), [search]);
  const router = useRouter();
  const setParams = useCallback<SetURLSearchParams>(
    (next, options) => {
      const current = searchParamsOf(router.state.location.search, set.current ? undefined : defaults.current);
      const value = createSearchParams(typeof next === 'function' ? next(current) : next);
      set.current = true;
      void navigate(`?${value}`, options);
    },
    [navigate, router],
  );
  return [params, setParams];
}

/** Returns a function that runs the page's loaders again outside a navigation, and its state. */
export function useRevalidator(): Revalidator {
  const router = useRouter();
  const { revalidation } = useRouterState();
  return useMemo(() => ({ revalidate: () => router.revalidate(), state: revalidation }), [router, revalidation]);
}
