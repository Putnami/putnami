import { createPath, joinBasename, resolveTo, routePathnames } from './paths';
import { internalError, type Outcome } from './responses';
import { type RouteTable, stripBasename } from './route-table';
import type { Location, Route, RouteMatch, RouteObject } from './types';

/** Properties that shape the table: a lazy module cannot change them once the tree is compiled. */
const TABLE_KEYS = new Set(['id', 'path', 'index', 'caseSensitive', 'children', 'lazy']);

const lazyLoads = new WeakMap<RouteObject, Promise<void>>();

/** Loads the lazy module of a route once, however many requests wait on it; a failed load is tried again. */
function loadLazy(route: RouteObject): Promise<void> {
  let load = lazyLoads.get(route);
  if (!load) {
    const lazy = route.lazy as () => Promise<Partial<RouteObject>>;
    load = lazy().then((loaded) => {
      const target = route as Record<string, unknown>;
      // A property the route defines itself wins over its module's, as in React Router.
      for (const [key, value] of Object.entries(loaded))
        if (!TABLE_KEYS.has(key) && target[key] === undefined) target[key] = value;
      route.lazy = undefined;
    });
    load.catch(() => lazyLoads.delete(route));
    lazyLoads.set(route, load);
  }
  return load;
}

/**
 * Loads the lazy modules of the matched routes, and answers the error of each
 * module that failed to load by the index of its match: it takes that match's
 * place among the loader outcomes, as React Router reads it.
 */
export async function resolveLazy(matches: RouteMatch[]): Promise<Map<number, unknown>> {
  const failures = new Map<number, unknown>();
  const pending = matches.filter((m) => m.route.lazy);
  if (!pending.length) return failures;
  const settled = await Promise.allSettled(pending.map(({ route }) => loadLazy(route)));
  settled.forEach((result, k) => {
    if (result.status === 'rejected') failures.set(matches.indexOf(pending[k] as RouteMatch), result.reason);
  });
  return failures;
}

/** The index of the match that renders an error thrown at match `index`: the nearest with an error element. */
export function boundaryOf(matches: RouteMatch[], index: number): number {
  for (let i = Math.min(index, matches.length - 1); i >= 0; i--) {
    const route = (matches[i] as RouteMatch).route;
    if (route.errorElement || route.ErrorBoundary) return i;
  }
  return 0;
}

/** The id of the route that renders an error thrown at match `index`. */
export function boundaryIdOf(matches: RouteMatch[], index: number): string {
  return (matches[boundaryOf(matches, index)] as RouteMatch).route.id;
}

/** The matches of a URL no route matches: the root, which renders the 404. */
export function notFound(table: RouteTable): { matches: RouteMatch[]; errors: Record<string, unknown> | null } {
  const root = table.routes[0] as Route | undefined;
  if (!root) return { matches: [], errors: null };
  return {
    matches: [{ route: root, params: {}, pathname: '', pathnameBase: '' }],
    errors: { [root.id]: internalError(404) },
  };
}

/**
 * Whether a step from `a` to `b` changes only the fragment, as React Router
 * decides it: the same path and query, and a fragment added, changed or kept.
 */
export function isHashChangeOnly(a: Location, b: Location): boolean {
  if (a.pathname !== b.pathname || a.search !== b.search) return false;
  if (a.hash === '') return b.hash !== '';
  return a.hash === b.hash || b.hash !== '';
}

/**
 * The match a submission or a fetcher load goes to, as React Router picks it,
 * with the route graph's rule for a layout: a naked `?index` query targets the
 * index route, otherwise the deepest route that adds to the path does; a layout
 * declares no action, so a submission to its address reaches its index route's
 * action when that route has one, and a load its index route's loader alike.
 * A route whose module failed to load (`failed`, by match index) stays the
 * target: its module error is the answer, as React Router targets it.
 */
export function targetMatchOf(
  matches: RouteMatch[],
  search: string | undefined,
  kind: 'action' | 'loader',
  failed?: Map<number, unknown>,
): RouteMatch {
  const leaf = matches[matches.length - 1] as RouteMatch;
  if (leaf.route.index && new URLSearchParams(search).getAll('index').some((v) => v === '')) return leaf;
  const contributing = matches.filter((m, i) => i === 0 || Boolean(m.route.path));
  const target = (contributing[contributing.length - 1] ?? leaf) as RouteMatch;
  return !target.route[kind] && !failed?.has(matches.indexOf(target)) && leaf.route.index && leaf.route[kind]
    ? leaf
    : target;
}

const ABSOLUTE_URL = /^(?:[a-z][a-z0-9+.-]*:|\/\/)/i;

/**
 * A loader's or an action's redirect as React Router normalizes it: a path is
 * resolved against the route at `index` that answered, under the basename (a
 * relative `../c` from that route, `/login` as `/fr/login` under `/fr`), and
 * every other header is kept. An absolute URL goes as written, unless its
 * protocol is neither `http:` nor `https:`: that redirect is an error.
 */
export function normalizeRedirect(
  outcome: Outcome,
  url: URL,
  matches: RouteMatch[],
  index: number,
  basename: string | undefined,
): Outcome {
  if (outcome.kind !== 'redirect') return outcome;
  const location = outcome.response.headers.get('Location') as string;
  if (ABSOLUTE_URL.test(location)) {
    let protocol: string;
    try {
      protocol = new URL(location, url).protocol;
    } catch {
      // A location no URL parser reads goes as written, as React Router sends it.
      return outcome;
    }
    return protocol === 'http:' || protocol === 'https:'
      ? outcome
      : { kind: 'error', value: new Error('Invalid redirect location') };
  }
  const from = stripBasename(url.pathname, basename) ?? url.pathname;
  const path = resolveTo(location, routePathnames(matches.slice(0, index + 1)), from);
  // A redirect to an index route itself keeps its `?index`, as React Router writes it.
  if (matches[index]?.route.index && (location === '' || location === '.') && !/[?&]index(&|$)/.test(path.search))
    path.search = path.search ? path.search.replace(/^\?/, '?index&') : '?index';
  const target = createPath({ ...path, pathname: joinBasename(basename, path.pathname) });
  if (target === location) return outcome;
  const headers = new Headers(outcome.response.headers);
  headers.set('Location', target);
  const { status, statusText } = outcome.response;
  return { kind: 'redirect', response: new Response(null, { status, statusText, headers }) };
}
