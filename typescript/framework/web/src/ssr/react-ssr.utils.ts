import { getDirectoryName, toPosixPath } from '@putnami/utils';
import { convertBracketToParam } from '../shared/route-tree.utils';

/** The URL route of a route file: its directory, without its route groups. */
export const asRoute = (fileName: string) => routeOf(fileName, false);

/**
 * The route-tree route of a layout or page file: its directory, with its route
 * groups, so a group's layout nests inside the layouts above it and wraps the
 * pages of its group only.
 * @example asTreeRoute('(chat)/chat/[id]/page.tsx') => '/(chat)/chat/:id'
 */
export const asTreeRoute = (fileName: string) => routeOf(fileName, true);

const routeOf = (fileName: string, keepGroups: boolean) => {
  // A route key uses forward slashes whatever separator the scan yielded.
  let route = getDirectoryName(toPosixPath(fileName));
  route = route
    .split('/')
    .filter((s) => s && (keepGroups || s.charAt(0) !== '(') && s.length > 0)
    .map(convertBracketToParam)
    .join('/');
  const lastChar = route.charAt(route.length - 1);
  if (lastChar === '.' || lastChar === '/') {
    route = route.substring(0, route.length - 1);
  }
  if (route.charAt(0) !== '/') {
    route = `/${route}`;
  }
  return route;
};

/** An optional catch-all folder, `[[...name]]`, as its last route segment. */
const OPTIONAL_CATCH_ALL = /^\[\[\.\.\.[^\]]+\]\]$/;

/**
 * The pages, among `pages`, of an optional catch-all (`[[...slug]]/page.tsx`) that also
 * render the URL of their folder, as its index page, unless another page answers that
 * URL. A splat child does not match its folder's URL ahead of a layout there, the root's
 * always, and the HTTP router matches `/shop/*` on `/shop/...` only: the index answers
 * `/shop` on both. A required catch-all does not.
 *
 * @param pages - Every page of the application, across its scan roots, with its URL route (prefix included)
 */
export function optionalCatchAllIndexes<T extends { file: string; route: string }>(pages: readonly T[]): T[] {
  // Two routes answer the same URLs whatever their params are named: `/blog/:id` is `/blog/:slug`.
  const shape = (route: string) => route.replace(/:[^/]+/g, ':');
  const urls = new Set(pages.map((page) => shape(page.route)));
  return pages.filter(({ file, route }) => {
    const segments = getDirectoryName(toPosixPath(file)).split('/').filter(Boolean);
    return OPTIONAL_CATCH_ALL.test(segments.at(-1) ?? '') && !urls.has(shape(folderIndexRoute(route)));
  });
}

/** The route of a page registered as its folder's index: `route` without its final `*`. */
export const folderIndexRoute = (route: string): string => route.replace(/\/?\*$/, '') || '/';

/**
 * Route files sorted outermost first, then by path: of two not-found pages whose
 * catch-alls answer the same URLs, the first registered answers them.
 */
export const outermostFirst = (files: Iterable<string>): string[] =>
  [...files].sort((a, b) => toPosixPath(a).split('/').length - toPosixPath(b).split('/').length || a.localeCompare(b));

export const normalizeRoutePrefix = (prefix?: string): string | undefined => {
  if (!prefix) return undefined;
  const trimmed = prefix.trim();
  if (!trimmed) return undefined;
  const withLeadingSlash = trimmed.startsWith('/') ? trimmed : `/${trimmed}`;
  const normalized = withLeadingSlash.replace(/\/+/g, '/');
  if (normalized === '/') return '/';
  return normalized.endsWith('/') ? normalized.slice(0, -1) : normalized;
};

export const applyRoutePrefix = (route: string, prefix?: string): string => {
  const normalizedPrefix = normalizeRoutePrefix(prefix);
  if (!normalizedPrefix || normalizedPrefix === '/') return route;
  if (route === '/') return normalizedPrefix;
  return `${normalizedPrefix}${route}`;
};

export const inModuleOrDefault = <T, M extends object = Record<string, unknown>>(
  module: M | undefined,
  ...elemNames: (keyof M)[]
): T | undefined => {
  if (!module) {
    return undefined;
  }
  for (const elemName of elemNames) {
    if (module[elemName]) {
      return module[elemName] as T;
    }
  }
  // Dynamic modules may have a 'default' export not captured in the generic M type
  return (module as Record<string, unknown>)['default'] as T;
};
