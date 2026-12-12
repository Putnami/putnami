import type { AnalyticsRuntime } from '../runtime';

/** The served pre-rendered paths of each runtime, kept out of its public shape. */
const SERVED = new WeakMap<AnalyticsRuntime, Set<string>>();

/**
 * The paths `@putnami/web`'s static mount named for the pre-rendered pages
 * this runtime served.
 *
 * A browser send of such a page counts under its path, as the server's view
 * did. Each value comes from a page file the build wrote, so the set is
 * bounded by the build's pages. It lives here rather than on the runtime so
 * that a runtime built by hand still works, and so that only the page-view
 * middleware adds to it.
 *
 * @param rt - The analytics runtime.
 * @returns The runtime's set, created on first use.
 */
export function servedRoutes(rt: AnalyticsRuntime): ReadonlySet<string> {
  return served(rt);
}

/**
 * Records a path the static mount named for a page this runtime served.
 *
 * @param rt - The analytics runtime.
 * @param path - The pre-rendered path, as the static mount named it.
 */
export function recordServedRoute(rt: AnalyticsRuntime, path: string): void {
  served(rt).add(path);
}

function served(rt: AnalyticsRuntime): Set<string> {
  let set = SERVED.get(rt);
  if (!set) {
    set = new Set();
    SERVED.set(rt, set);
  }
  return set;
}
