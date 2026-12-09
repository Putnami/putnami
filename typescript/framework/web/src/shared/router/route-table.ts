import type { Params, Route, RouteMatch, RouteObject } from './types';

/**
 * The route table: a route tree compiled once into ranked branches, and the
 * matching of a pathname against it. The server and the browser compile the
 * same tree, so a route gets the same id on both: its own `id`, otherwise its
 * position in the tree (`0`, `0-1`), as React Router numbers it.
 */

/** 0 static, 1 dynamic, 2 optional dynamic, 3 splat, 4 optional static; then whether it matches case. */
export type Segment = [kind: 0 | 1 | 2 | 3 | 4, value: string, caseSensitive?: boolean];

export interface Branch {
  routes: Route[];
  /** Index in `segments` where each route of `routes` ends. */
  ends: number[];
  /** The position of each route of `routes` among its siblings. */
  indexes: number[];
  segments: Segment[];
  score: number;
}

export interface RouteTable {
  routes: RouteObject[];
  branches: Branch[];
  byId: Map<string, Route>;
}

/** The segments of a route path: `/w/:id?/*` gives a static, an optional dynamic and a splat segment. */
export function parseSegments(path: string, caseSensitive = false): Segment[] {
  const out: Segment[] = [];
  for (const part of path.split('/')) {
    if (!part) continue;
    const optional = part.endsWith('?');
    const name = optional ? part.slice(0, -1) : part;
    if (part === '*') out.push([3, '*']);
    else if (part[0] === ':') out.push([optional ? 2 : 1, name.slice(1)]);
    else out.push([optional ? 4 : 0, name, caseSensitive]);
  }
  return out;
}

/**
 * React Router's rank of a branch, computed on its whole path as React Router
 * writes it (`/`, `/users/:id`): each part weighs, a static one most, a
 * dynamic one less, an empty one least, a splat lowers the rank and an index
 * route raises it.
 */
function scoreOf(segments: Segment[], index: boolean | undefined): number {
  const parts = segments.length
    ? ['', ...segments.map(([kind, value]) => (kind === 1 ? `:${value}` : value))]
    : ['', ''];
  let score = parts.length + (index ? 2 : 0);
  for (const part of parts) score += part === '*' ? -2 : part[0] === ':' ? 3 : part === '' ? 1 : 10;
  return score;
}

/**
 * The variants of a route's own segments, one per combination of its optional
 * segments, present first, as React Router's `explodeOptionalSegments` orders
 * them: each variant ranks and matches as a branch of its own.
 */
function explode(segments: Segment[]): Segment[][] {
  if (!segments.length) return [[]];
  const [first, ...rest] = segments as [Segment, ...Segment[]];
  const tails = explode(rest);
  const required: Segment = first[0] === 2 ? [1, first[1]] : first[0] === 4 ? [0, first[1], first[2]] : first;
  const out = tails.map((tail) => [required, ...tail]);
  if (first[0] === 2 || first[0] === 4) out.push(...tails);
  return out;
}

/**
 * Ids, branches and ranks of a route tree, computed once per tree. A route
 * without an id gets its position as its id; a duplicate id is an error, as
 * two routes with one id would share their data.
 */
export function createRouteTable(routes: RouteObject[]): RouteTable {
  const branches: Branch[] = [];
  const byId = new Map<string, Route>();
  const walk = (list: RouteObject[], parentId: string, parents: Branch[]) => {
    list.forEach((route, i) => {
      const id = route.id ?? (parentId ? `${parentId}-${i}` : String(i));
      // A route under an optional segment is walked once per variant of its parent's path.
      if (byId.has(id) && byId.get(id) !== route) throw new Error(`Two routes share the id "${id}".`);
      if (route.index && route.children?.length) throw new Error(`The index route "${id}" cannot have children.`);
      route.id = id;
      const withId = route as Route;
      byId.set(id, withId);
      const own = explode(route.path ? parseSegments(route.path, route.caseSensitive) : []);
      const variants: Branch[] = [];
      for (const parent of parents)
        for (const variant of own) {
          const segments = route.path?.startsWith('/') ? variant : [...parent.segments, ...variant];
          variants.push({
            routes: [...parent.routes, withId],
            ends: [...parent.ends, segments.length],
            indexes: [...parent.indexes, i],
            segments,
            score: 0,
          });
        }
      for (const branch of variants) {
        if (route.children?.length) walk(route.children, id, [branch]);
        if (route.path !== undefined || route.index) {
          branch.score = scoreOf(branch.segments, route.index);
          branches.push(branch);
        }
      }
    });
  };
  walk(routes, '', [{ routes: [], ends: [], indexes: [], segments: [], score: 0 }]);
  // Stable, as React Router ranks: a higher score first, then siblings in the order of the tree.
  branches.sort((a, b) => {
    if (a.score !== b.score) return b.score - a.score;
    const n = a.indexes.length;
    const siblings = n === b.indexes.length && a.indexes.slice(0, -1).every((v, k) => v === b.indexes[k]);
    return siblings ? (a.indexes[n - 1] as number) - (b.indexes[n - 1] as number) : 0;
  });
  return { routes, branches, byId };
}

function safeDecode(value: string): string {
  try {
    return decodeURIComponent(value);
  } catch {
    return value;
  }
}

/**
 * Path parts, decoded once; an encoded slash stays one, as React Router reads
 * it. Trailing slashes are dropped; an empty part inside the path (`/a//b`)
 * stays, and no segment but a splat matches it.
 */
function partsOf(pathname: string, decode = true): string[] {
  const parts = pathname.split('/');
  parts.shift();
  while (parts.length && parts[parts.length - 1] === '') parts.pop();
  return decode ? parts.map((part) => safeDecode(part).replace(/\//g, '%2F')) : parts;
}

/** Matches path parts from `at` against segments from `s`; fills `taken` with the parts each segment consumed. */
function matchFrom(
  segments: Segment[],
  s: number,
  parts: string[],
  at: number,
  params: Record<string, string | undefined>,
  taken: number[],
): boolean {
  if (s === segments.length) return at === parts.length;
  const [kind, value, caseSensitive] = segments[s] as Segment;
  if (kind === 3) {
    params['*'] = parts.slice(at).join('/').replace(/%2F/g, '/');
    taken[s] = parts.length;
    return true;
  }
  const part = parts[at];
  if (kind === 0 || kind === 4) {
    const same = part !== undefined && (caseSensitive ? part === value : part.toLowerCase() === value.toLowerCase());
    if (same) {
      taken[s] = at + 1;
      if (matchFrom(segments, s + 1, parts, at + 1, params, taken)) return true;
    }
    if (kind === 0) return false;
    taken[s] = at;
    return matchFrom(segments, s + 1, parts, at, params, taken);
  }
  if (part) {
    params[value] = part.replace(/%2F/g, '/');
    taken[s] = at + 1;
    if (matchFrom(segments, s + 1, parts, at + 1, params, taken)) return true;
    delete params[value];
  }
  if (kind === 1) return false;
  taken[s] = at;
  return matchFrom(segments, s + 1, parts, at, params, taken);
}

/**
 * The pathname below `basename`, or undefined when it lies outside, as React
 * Router reads it: the base matches whatever its case, and a base written with
 * a trailing slash needs it in the pathname.
 */
export function stripBasename(pathname: string, basename: string | undefined): string | undefined {
  if (!basename || basename === '/') return pathname;
  if (!pathname.toLowerCase().startsWith(basename.toLowerCase())) return undefined;
  const start = basename.endsWith('/') ? basename.length - 1 : basename.length;
  const next = pathname.charAt(start);
  if (next && next !== '/') return undefined;
  return pathname.slice(start) || '/';
}

const tables = new WeakMap<RouteObject[], RouteTable>();

/** The table of a route tree, compiled on its first use. */
export function tableOf(routes: RouteObject[] | RouteTable): RouteTable {
  if (!Array.isArray(routes)) return routes;
  let table = tables.get(routes);
  if (!table) {
    table = createRouteTable(routes);
    tables.set(routes, table);
  }
  return table;
}

/** The matched routes of a pathname, root first, or undefined when no route matches it. */
export function matchRoutes(
  routes: RouteTable | RouteObject[],
  location: string | { pathname: string },
  basename?: string,
): RouteMatch[] | undefined {
  const table = tableOf(routes);
  const full = typeof location === 'string' ? location.replace(/[?#].*$/, '') || '/' : location.pathname;
  const pathname = stripBasename(full, basename);
  if (pathname === undefined) return undefined;
  const parts = partsOf(pathname);
  const trailing = pathname.length > 1 && pathname.endsWith('/') ? '/' : '';
  for (const branch of table.branches) {
    const params: Params = {};
    const taken: number[] = [];
    if (!matchFrom(branch.segments, 0, parts, 0, params, taken)) continue;
    const last = branch.routes.length - 1;
    return branch.routes.map((route, i) => {
      const end = branch.ends[i] as number;
      const consumed = end === 0 ? 0 : (taken[end - 1] as number);
      const base = `/${parts.slice(0, consumed).join('/')}`;
      if (end > 0 && branch.segments[end - 1]?.[0] === 3)
        return {
          route,
          params,
          // React Router joins the parts of a pathname without the empty ones between them.
          pathname: `/${parts.join('/')}${trailing}`.replace(/\/\/+/g, '/'),
          pathnameBase: `/${parts.slice(0, taken[end - 2] ?? 0).join('/')}`,
        };
      // The leaf's pathname keeps the request's trailing slash, and an index route's ends with one,
      // as React Router writes them; the base never does.
      const slash = i === last && base !== '/' ? (route.index ? '/' : trailing) : '';
      return { route, params, pathname: base + slash, pathnameBase: base };
    });
  }
  return undefined;
}

/**
 * Whether a pattern matches a whole pathname, with the params it reads, as
 * React Router's `matchPath` reads them: without decoding the pathname.
 */
export function matchPath(
  pattern: string | { path: string; caseSensitive?: boolean },
  pathname: string,
): { params: Params; pathname: string } | null {
  const { path, caseSensitive } = typeof pattern === 'string' ? { path: pattern, caseSensitive: false } : pattern;
  const params: Params = {};
  return matchFrom(parseSegments(path, caseSensitive), 0, partsOf(pathname, false), 0, params, [])
    ? { params, pathname }
    : null;
}

/**
 * Whether the router renders a page at the end of `matches`. A path no route
 * matches is not a router page, nor one only a not-found catch-all matches
 * (a bare `*` route whose id does not end in `-page`): the server owns those.
 * A catch-all page (`[...path]/page.tsx`) is a router page.
 */
export function rendersPage(matches: RouteMatch[] | undefined): boolean {
  const leaf = matches?.[matches.length - 1]?.route;
  return Boolean(leaf) && (leaf?.path !== '*' || leaf.id.endsWith('-page'));
}
