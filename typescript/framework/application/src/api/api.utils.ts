import { getDirectoryName, toPosixPath } from '@putnami/utils';

/**
 * The URL route of a scanned route file: its folders, without its route
 * groups, as a page's URL drops them.
 * @example asRoute('(collect)/q/[slug]/route.ts') => 'q/[slug]'
 */
export const asRoute = (fileName: string) => {
  // A route key uses forward slashes whatever separator the scan yielded.
  let route = getDirectoryName(toPosixPath(fileName))
    .split('/')
    .filter((segment) => !isRouteGroup(segment))
    .join('/');
  const lastChar = route.charAt(route.length - 1);
  if (lastChar === '.' || lastChar === '/') {
    route = route.substring(0, route.length - 1);
  }

  return route.length === 0 ? '/' : route;
};

/** Whether a folder names a route group, such as `(admin)`: it adds no URL segment. */
function isRouteGroup(segment: string): boolean {
  return segment.startsWith('(') && segment.endsWith(')');
}

/**
 * Apply a prefix to a route path.
 * Handles edge cases: root path `/`, empty path, trailing slashes.
 *
 * @example
 * applyPrefix('/', '/tasks')       → '/tasks'
 * applyPrefix('/[id]', '/tasks')   → '/tasks/[id]'
 * applyPrefix('[id]', '/tasks')    → '/tasks/[id]'
 * applyPrefix('/', undefined)      → '/'
 */
export function applyPrefix(path: string, prefix?: string): string {
  if (!prefix) {
    return path.startsWith('/') ? path : `/${path}`;
  }
  const p = prefix.endsWith('/') ? prefix.slice(0, -1) : prefix;
  if (path === '/' || path === '') return p || '/';
  const normalized = path.startsWith('/') ? path : `/${path}`;
  return `${p}${normalized}`;
}
