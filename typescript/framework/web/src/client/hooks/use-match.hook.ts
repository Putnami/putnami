import { useMatch as useRouterMatch } from '../bindings/hooks';
import type { PathMatch, PathParamKey } from '../../shared/router.types';

/**
 * Returns the match of a path pattern against the current location, or
 * `null`; a literal pattern types its params (`useMatch('/posts/:id')?.params.id`).
 */
export function useMatch<Path extends string>(
  pattern: Path | { path: Path; caseSensitive?: boolean; end?: boolean },
): PathMatch<PathParamKey<Path>> | null {
  return useRouterMatch(pattern) as PathMatch<PathParamKey<Path>> | null;
}
