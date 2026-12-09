import { useContext, useMemo } from 'react';
import { resolveTo, routePathnames } from '../../shared/router/paths';
import type { Path, RouteMatch } from '../../shared/router/types';
import type { RelativeRoutingType, To } from '../../shared/router.types';
import { type BindingRouter, RouteContext, useRouterState } from './contexts';

/**
 * `to` resolved from the route `matches` ends on, as React Router resolves a
 * link: each leading `..` of a route-relative path climbs one route that adds
 * to the path, while a path-relative one leaves one segment of the URL.
 */
export function resolveFrom(
  to: To,
  matches: RouteMatch[],
  locationPathname: string,
  relative: RelativeRoutingType = 'route',
): Required<Path> {
  const pathnames = routePathnames(matches);
  const path = typeof to === 'string' ? to.replace(/[?#].*$/, '') : to.pathname;
  if (relative === 'path' || !path?.startsWith('..')) return resolveTo(to, pathnames, locationPathname);
  const segments = path.split('/');
  let index = pathnames.length - 1;
  while (segments[0] === '..') {
    segments.shift();
    index -= 1;
  }
  const from = index >= 0 ? (pathnames[index] as string) : '/';
  const rest = segments.join('/');
  // `../` keeps its trailing slash on the route it climbs to, as React Router writes it.
  const target = rest || (path.endsWith('/') && from !== '/' ? `${from}/` : from);
  const climbed = typeof to === 'string' ? to.replace(/^[^?#]*/, target) : { ...to, pathname: target };
  return resolveTo(climbed, [from], locationPathname);
}

/**
 * The matches down to the route `id` in the router's state as it is now: what
 * a stable callback resolves from when it runs, rather than when it rendered.
 */
export function matchesTo(router: BindingRouter, id: string | undefined): RouteMatch[] {
  const all = router.state.matches;
  const at = id === undefined ? -1 : all.findIndex((m) => m.route.id === id);
  return at < 0 ? all : all.slice(0, at + 1);
}

/** `to` resolved from the route the component renders in. */
export function useResolved(to: To, relative?: RelativeRoutingType): Required<Path> {
  const { matches } = useContext(RouteContext);
  const { pathname } = useRouterState().location;
  const key = typeof to === 'string' ? to : JSON.stringify(to);
  // The provider makes new matches on every update: the paths they resolve from change less often.
  const from = JSON.stringify(routePathnames(matches));
  // biome-ignore lint/correctness/useExhaustiveDependencies: `key` stands for `to` and `from` for `matches`, whose identities change on every render
  return useMemo(() => resolveFrom(to, matches, pathname, relative), [key, from, pathname, relative]);
}
