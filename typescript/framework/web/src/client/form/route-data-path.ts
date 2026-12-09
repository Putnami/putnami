/**
 * The path of the route data request of the page at `pathname`: the page's
 * path with the `.data` suffix, a trailing slash dropped, and the root of the
 * mounted basename (`/`, or `/docs` under `/docs`) as `<basename>/_root.data`.
 * The server registers each page's data route at the same path.
 *
 * @param pathname - The page's path, basename included.
 * @param basename - The mounted basename, `''` at the site root.
 */
export function routeDataPath(pathname: string, basename = clientBasename()): string {
  const path = pathname.length > 1 && pathname.endsWith('/') ? pathname.slice(0, -1) : pathname;
  return path === '/' || path === basename ? `${basename}/_root.data` : `${path}.data`;
}

/**
 * The mounted basename SSR writes (`window.__basename`, e.g. `/docs`), with a
 * leading slash and no trailing one, or `''` at the site root.
 */
function clientBasename(): string {
  const basename = typeof window !== 'undefined' ? (window as Window & { __basename?: string }).__basename : undefined;
  if (!basename || basename === '/') return '';
  const withLeadingSlash = basename.startsWith('/') ? basename : `/${basename}`;
  return withLeadingSlash.endsWith('/') ? withLeadingSlash.slice(0, -1) : withLeadingSlash;
}
