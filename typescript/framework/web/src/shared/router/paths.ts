import { parseSegments } from './route-table';
import type { Params, Path, RouteMatch } from './types';

/** `/a?b=1#c` as its parts; a part the path lacks stays undefined. */
export function parsePath(path: string): Path {
  const out: Path = {};
  let rest = path;
  const h = rest.indexOf('#');
  if (h >= 0) {
    out.hash = rest.slice(h);
    rest = rest.slice(0, h);
  }
  const q = rest.indexOf('?');
  if (q >= 0) {
    out.search = rest.slice(q);
    rest = rest.slice(0, q);
  }
  if (rest) out.pathname = rest;
  return out;
}

/** The parts as a path: a bare `?` or `#` is dropped, a missing `?` or `#` is added. */
export function createPath({ pathname = '/', search = '', hash = '' }: Path): string {
  return (
    pathname +
    (search && search !== '?' ? (search[0] === '?' ? search : `?${search}`) : '') +
    (hash && hash !== '#' ? (hash[0] === '#' ? hash : `#${hash}`) : '')
  );
}

/** `pathname` under `basename`; the root of a base is the base itself. */
export function joinBasename(basename: string | undefined, pathname: string): string {
  if (!basename || basename === '/') return pathname;
  const base = basename.endsWith('/') ? basename.slice(0, -1) : basename;
  return pathname === '/' ? base : base + pathname;
}

/**
 * A pattern filled with params, as React Router's `generatePath` writes it: a
 * param is URL-encoded, a missing optional one is dropped, a missing required
 * one throws, and a splat goes as given.
 */
export function generatePath(pattern: string, params: Params = {}): string {
  const out: string[] = [];
  const segments = parseSegments(pattern, true);
  segments.forEach(([kind, value], i) => {
    if (kind === 0 || kind === 4) out.push(value);
    // Only a final splat is filled; another `*` stays as written.
    else if (kind === 3) out.push(i === segments.length - 1 ? (params['*'] ?? '') : '*');
    else if (params[value] != null) out.push(encodeURIComponent(params[value] as string));
    else if (kind === 1) throw new Error(`Missing ":${value}" param`);
  });
  return `${pattern.startsWith('/') ? '/' : ''}${out.filter(Boolean).join('/')}`;
}

/** The pathnames a relative `to` resolves against: each route that adds to the path, the last one whole. */
export function routePathnames(matches: RouteMatch[]): string[] {
  const contributing = matches.filter((m, i) => i === 0 || Boolean(m.route.path));
  return contributing.map((m, i) => (i === contributing.length - 1 ? m.pathname : m.pathnameBase));
}

function resolvePathname(relative: string, from: string): string {
  const segments = from.replace(/\/+$/, '').split('/');
  for (const segment of relative.split('/')) {
    if (segment === '..') {
      if (segments.length > 1) segments.pop();
    } else if (segment !== '.') segments.push(segment);
  }
  return segments.length > 1 ? segments.join('/') : '/';
}

/**
 * `to` resolved as a link inside a route reads it, as React Router resolves
 * it: from the pathname of the deepest route that adds to the path, `..`
 * leaving one segment of it. An empty `to` stays on the current location.
 */
export function resolveTo(to: string | Path, pathnames: string[], locationPathname: string): Required<Path> {
  const path = typeof to === 'string' ? parsePath(to) : { ...to };
  const empty = to === '' || path.pathname === '';
  const toPathname = empty ? '/' : path.pathname;
  const from = toPathname === undefined ? locationPathname : (pathnames[pathnames.length - 1] ?? '/');
  const target = path.pathname?.replace(/\/\/+/g, '/');
  let pathname = target
    ? resolvePathname(target[0] === '/' ? target.slice(1) : target, target[0] === '/' ? '/' : from)
    : from;
  const explicitSlash = toPathname && toPathname !== '/' && toPathname.endsWith('/');
  const currentSlash = (empty || toPathname === '.') && locationPathname.endsWith('/');
  if (!pathname.endsWith('/') && (explicitSlash || currentSlash)) pathname += '/';
  return { pathname, search: normalize(path.search, '?'), hash: normalize(path.hash, '#') };
}

const normalize = (part: string | undefined, mark: string) =>
  part && part !== mark ? (part[0] === mark ? part : mark + part) : '';

export type SearchParamsInit = string | [string, string][] | URLSearchParams | Record<string, string | string[]>;

/** Search params from a query string, pairs, params or a record whose array values repeat their key. */
export function createSearchParams(init: SearchParamsInit = ''): URLSearchParams {
  if (typeof init === 'string' || Array.isArray(init) || init instanceof URLSearchParams)
    return new URLSearchParams(init);
  const params = new URLSearchParams();
  for (const [key, value] of Object.entries(init))
    for (const one of Array.isArray(value) ? value : [value]) params.append(key, one);
  return params;
}

/** The search params of a location, with each default whose key the location does not carry. */
export function searchParamsOf(search: string, defaults?: URLSearchParams): URLSearchParams {
  const params = createSearchParams(search);
  defaults?.forEach((_, key) => {
    if (!params.has(key)) for (const value of defaults.getAll(key)) params.append(key, value);
  });
  return params;
}
