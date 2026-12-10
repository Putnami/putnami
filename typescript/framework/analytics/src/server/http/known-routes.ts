import { readFileSync } from 'node:fs';
import { useLogger } from '@putnami/runtime';
import { fileExists, getProjectRoot, joinPath } from '@putnami/utils';

/** The build fragment `@putnami/web`'s pre-build hook writes. */
const FRAGMENT = ['.gen', 'http-routes.d', 'web.json'];

/** Only file routes are pages; API and static mounts are not navigable. */
const PAGE_SOURCE_KIND = 'file-route';

/** One route fact, reduced to the two members this reader needs. */
interface RouteFact {
  path?: unknown;
  provenance?: { sourceKind?: unknown };
}

/**
 * Converts a generated route template to the file-route spelling the browser
 * reports (`{id}` → `[id]`, `{path...}` → `[...path]`).
 *
 * The fragment is written in the v1 protocol spelling by
 * `normalizeGeneratedHttpRoutePath`, while the client router reports the
 * bracket form its file names are written in. Comparing the two spellings
 * without this conversion would file every parameterized page as unknown.
 *
 * @param path - The generated route path.
 * @returns The same route in file-route form.
 */
export function toFileRoute(path: string): string {
  return path.replace(/\{([A-Za-z0-9_]+)\.\.\.\}/g, '[...$1]').replace(/\{([A-Za-z0-9_]+)\}/g, '[$1]');
}

/**
 * Reads the bounded set of page routes a client event may name (body §E.4).
 *
 * The set is what keeps `route` a bounded counter dimension: a browser is free
 * to POST any string, so a value outside this set is stored as `__unknown__`
 * rather than minting a new series. An absent fragment — a test, or a dev run
 * that never generated — yields the empty set, which is the safe direction:
 * every client route folds under `__unknown__` and nothing unbounded is stored.
 *
 * @param projectRoot - The application root; defaults to the current project.
 * @returns The known page routes, in file-route form.
 */
export function loadKnownRoutes(projectRoot: string = getProjectRoot()): ReadonlySet<string> {
  const file = joinPath(projectRoot, ...FRAGMENT);
  if (!fileExists(file)) {
    useLogger('@putnami/analytics').debug(
      `analytics: no ${FRAGMENT.join('/')} fragment; every client route is recorded as __unknown__`,
    );
    return new Set();
  }
  let routes: RouteFact[];
  try {
    routes = (JSON.parse(readFileSync(file, 'utf8')) as { routes?: RouteFact[] }).routes ?? [];
  } catch (error) {
    useLogger('@putnami/analytics').warn(
      `analytics: could not read the web route fragment: ${error instanceof Error ? error.message : String(error)}`,
    );
    return new Set();
  }
  const known = new Set<string>();
  for (const route of routes) {
    if (route?.provenance?.sourceKind === PAGE_SOURCE_KIND && typeof route.path === 'string') {
      known.add(toFileRoute(route.path));
    }
  }
  return known;
}

/**
 * The route a page view of `path` records when the build declared that path
 * as a page of its own, or `undefined` when it did not.
 *
 * A request reports the pattern that matched it: a docs page the build
 * pre-rendered from a `[...page]` catch-all reports the catch-all, and every
 * page it serves would count as one. The build declared each of those pages
 * by its path, so a path in the known-route set is a route in its own right,
 * and the set stays the bound: a path outside it keeps the pattern that
 * matched it, and a browser cannot mint a value the build did not write.
 *
 * The query, the fragment and one trailing slash are not part of the path,
 * and each segment is compared percent-decoded: the build declares
 * `/docs/tooling-&-workspace`, and a link reaches it as
 * `/docs/tooling-%26-workspace`.
 *
 * @param path - The requested path, rooted or not (the empty path is the root), as the request or the browser carries it.
 * @param known - The known page routes, from {@link loadKnownRoutes}.
 * @returns The declared path, or `undefined` when the build did not declare it.
 */
export function declaredRoute(path: string | null | undefined, known: ReadonlySet<string>): string | undefined {
  if (path === null || path === undefined || known.size === 0) {
    return undefined;
  }
  const cut = path.search(/[?#]/);
  const bare = cut === -1 ? path : path.slice(0, cut);
  const rooted = bare.startsWith('/') ? bare : `/${bare}`;
  const trimmed = rooted.length > 1 && rooted.endsWith('/') ? rooted.slice(0, -1) : rooted;
  const candidate = trimmed.includes('%') ? trimmed.split('/').map(decodeSegment).join('/') : trimmed;
  return known.has(candidate) ? candidate : undefined;
}

/**
 * One path segment, percent-decoded. A segment that does not decode, or that
 * would decode to a `/`, stays as written: a segment never becomes two.
 */
function decodeSegment(segment: string): string {
  try {
    const decoded = decodeURIComponent(segment);
    return decoded.includes('/') ? segment : decoded;
  } catch {
    return segment;
  }
}
