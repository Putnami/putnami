import type { BaseRouteNode } from '../shared/route.types';

/**
 * Shared utilities for working with route trees.
 * Used by both ReactApplication (server) and ReactClientGenerator (client).
 */

/**
 * Callbacks for node-specific operations.
 * Allows the helper to work with different node types.
 */
interface RouteTreeCallbacks<T extends BaseRouteNode> {
  /** Check if a node is a layout */
  isLayout: (node: T) => boolean;
  /** Create a new layout node with the given path and id; a route group's node has no path */
  createLayoutNode: (path: string | undefined, id: string) => T;
}

/**
 * Converts Next.js-style bracket params to the router's params.
 * @example convertBracketToParam('[id]') => ':id'
 * @example convertBracketToParam('[...path]') => '*'
 * @example convertBracketToParam('[[...path]]') => '*'
 */
export function convertBracketToParam(segment: string): string {
  if (segment.startsWith('[') && segment.endsWith(']')) {
    const inner = segment.slice(1, -1);
    // Handle catch-all: [...param] or optional catch-all: [[...param]]
    if (inner.startsWith('...') || (inner.startsWith('[...') && inner.endsWith(']'))) {
      return '*';
    }
    // Handle optional catch-all: [[...param]]
    if (inner.startsWith('[') && inner.endsWith(']') && inner.slice(1, -1).startsWith('...')) {
      return '*';
    }
    return `:${inner}`;
  }
  return segment;
}

/**
 * Parses a route string into segments, filtering empty ones.
 * @example parseRouteSegments('/users/[id]/settings') => ['users', '[id]', 'settings']
 */
function parseRouteSegments(route: string): string[] {
  return route.split('/').filter((s) => s.length > 0);
}

/**
 * Whether a segment names a route group: `(auth)`. A segment that opens a
 * parenthesis is one, as the URL of a route file drops it (see asRoute).
 */
function isRouteGroup(segment: string): boolean {
  return segment.startsWith('(');
}

/**
 * Filters out route group segments (parentheses notation).
 * @example filterRouteGroups(['(auth)', 'login']) => ['login']
 */
function filterRouteGroups(segments: string[]): string[] {
  return segments.filter((s) => !isRouteGroup(s));
}

/**
 * The URL of a route whose segments may name route groups: the groups add no
 * URL segment.
 * @example withoutRouteGroups('/(chat)/chat/[id]') => '/chat/[id]'
 * @example withoutRouteGroups('/(chat)') => '/'
 */
export function withoutRouteGroups(route: string): string {
  // The catch-all of a not-found page, `/(app)/dashboard*`, keeps its star.
  if (route.endsWith('*') && !route.endsWith('/*')) {
    const base = withoutRouteGroups(route.slice(0, -1));
    return base === route.slice(0, -1) ? route : `${base}*`;
  }
  const segments = parseRouteSegments(route);
  if (!segments.some(isRouteGroup)) return route;
  return `/${filterRouteGroups(segments).join('/')}`;
}

/**
 * Builds an ID path from segments, cleaning special characters.
 * @example buildIdPath('root', ['users', '[id]']) => 'root-users-id'
 */
function buildIdPath(base: string, segments: string[]): string {
  let idPath = base;
  for (const segment of segments) {
    idPath += `-${segment.replace(/[:[\]]/g, '')}`;
  }
  return idPath;
}

/**
 * Generic helper for working with route trees.
 * Provides common operations for both server and client routing.
 */
export class RouteTreeHelper<T extends BaseRouteNode> {
  constructor(
    private readonly root: T,
    private readonly callbacks: RouteTreeCallbacks<T>,
  ) {}

  /**
   * Find or create the layout node for `route`, and every node on the path to
   * it. Only layout nodes are matched: a page already registered at or below
   * an address on that path moves under the node created for it, as the child
   * it would have been had the layout registered first, so the tree does not
   * depend on the order in which layouts and pages register. An index page that
   * moves gives its action to its new parent.
   *
   * A route group segment, `(chat)`, gets a node without a path: its layout
   * nests inside the layouts above it and wraps the routes of its group only,
   * and the group adds no URL segment.
   */
  ensureLayoutRoute(route: string): T {
    const segments = parseRouteSegments(route);

    let current = this.root;
    let idPath = 'root';
    let created = false;

    for (const segment of segments) {
      const group = isRouteGroup(segment);
      const converted = group ? undefined : convertBracketToParam(segment);
      idPath = buildIdPath(idPath, [segment]);

      let found = this.layoutChild(current, segment, idPath);

      if (!found) {
        found = this.callbacks.createLayoutNode(converted, idPath);
        current.children ||= [];
        (current.children as T[]).push(found);
        if (converted !== undefined) {
          this.adoptPages(current, found, converted);
        }
        created = true;
      }

      current = found;
    }

    this.layoutCache.clear();
    if (created) {
      this.placeGroupedPages();
    }
    return current;
  }

  /**
   * The layout child of `parent` for `segment`: the child at its path, or for
   * a route group the child without a path whose id `idPath` derives.
   */
  private layoutChild(parent: T, segment: string, idPath: string): T | undefined {
    const group = isRouteGroup(segment);
    const converted = group ? undefined : convertBracketToParam(segment);
    for (const child of (parent.children || []) as T[]) {
      if (!this.callbacks.isLayout(child)) continue;
      if (group) {
        if (child.path === undefined && (child.id === idPath || child.id === `${idPath}-layout`)) return child;
      } else if (child.path === converted) {
        return child;
      }
    }
    return undefined;
  }

  /** The route each page registered under a route group was placed for (see {@link recordPage}). */
  private readonly groupedPages = new WeakMap<T, string>();

  /**
   * Record the route a page node was placed for. A page whose route names a
   * route group moves under that group's node when the node is created after
   * the page, so the tree does not depend on the order in which they register.
   */
  recordPage(node: T, route: string): void {
    if (parseRouteSegments(route).some(isRouteGroup)) {
      this.groupedPages.set(node, route);
    }
  }

  /** Move each recorded page that no longer sits under its nearest layout under it. */
  private placeGroupedPages(): void {
    const moves: { parent: T; child: T; route: string }[] = [];
    const visit = (parent: T) => {
      for (const child of (parent.children || []) as T[]) {
        const route = this.groupedPages.get(child);
        if (route !== undefined) moves.push({ parent, child, route });
        visit(child);
      }
    };
    visit(this.root);
    for (const { parent, child, route } of moves) {
      const { layout, remainingPath } = this.findNearestLayout(route);
      if (layout === parent) continue;
      const siblings = parent.children as T[];
      siblings.splice(siblings.indexOf(child), 1);
      // An index page answered the submissions of its parent: they move with it.
      if (child.index && child.action !== undefined && parent.action === child.action) {
        parent.action = undefined;
      }
      this.movePage(parent, layout, child, remainingPath);
    }
  }

  /** Put the page `child` of `parent` under `node`, at `remainingPath`. */
  private movePage(parent: T, node: T, child: T, remainingPath: string): void {
    // An id derived from the page's position follows it; one given otherwise, such as a
    // not-found catch-all's (see notFoundCatchAll), stays.
    const derivedId = child.id === generatePageId(parent.id || 'root', child.path ?? '');
    child.path = remainingPath;
    child.index = remainingPath === '';
    if (derivedId) {
      child.id = generatePageId(node.id || 'root', remainingPath);
    }
    if (child.index && child.action !== undefined) {
      node.action = child.action;
    }
    node.children ||= [];
    (node.children as T[]).push(child);
  }

  /**
   * Move each page child of `parent` whose path starts with `segment` under
   * `node`, the node just created for that segment.
   */
  private adoptPages(parent: T, node: T, segment: string): void {
    const siblings = parent.children as T[];
    for (const child of [...siblings]) {
      if (child === node || this.callbacks.isLayout(child) || child.path === undefined) {
        continue;
      }
      const [head, ...tail] = child.path.split('/');
      if (head !== segment) {
        continue;
      }
      siblings.splice(siblings.indexOf(child), 1);
      this.movePage(parent, node, child, tail.join('/'));
    }
  }

  private layoutCache = new Map<string, { chain: T[]; remainingPath: string }>();

  /**
   * Find the nearest parent layout for a given route.
   * Returns the layout node and the remaining path segments (converted to the router's format).
   * A route group segment descends into its group's node when one exists, and
   * never adds to the remaining path.
   */
  findNearestLayout(route: string): { layout: T; remainingPath: string } {
    const { chain, remainingPath } = this.walk(route);
    return { layout: chain[chain.length - 1] as T, remainingPath };
  }

  /**
   * The nodes a route nests under, the root first and its nearest layout last:
   * the layouts whose middleware guards it, whatever URL its route groups give it.
   */
  layoutChain(route: string): T[] {
    return this.walk(route).chain;
  }

  private walk(route: string): { chain: T[]; remainingPath: string } {
    const cached = this.layoutCache.get(route);
    if (cached) {
      return cached;
    }

    const segments = parseRouteSegments(route);

    const chain = [this.root];
    let consumedSegments = 0;
    let idPath = 'root';

    for (let i = 0; i < segments.length; i++) {
      const segment = segments[i] as string;
      idPath = buildIdPath(idPath, [segment]);
      const found = this.layoutChild(chain[chain.length - 1] as T, segment, idPath);

      if (found) {
        chain.push(found);
        consumedSegments = i + 1;
      }
    }

    const remainingSegments = filterRouteGroups(segments.slice(consumedSegments));
    const remainingPath = remainingSegments.map(convertBracketToParam).join('/');

    const result = { chain, remainingPath };
    this.layoutCache.set(route, result);
    return result;
  }
}

/**
 * Add a page node to `siblings`, before a not-found catch-all at the same path: of two routes
 * that rank alike, the router matches the first, so the route tree matches the page at its URLs
 * whatever the order in which the two registered.
 */
export function insertPageNode<T extends { path?: string }>(siblings: T[], page: T): void {
  const at = siblings.findIndex((sibling) => sibling.path === page.path);
  if (at === -1) siblings.push(page);
  else siblings.splice(at, 0, page);
}

/**
 * The route of the catch-all page of the not-found page declared at `route`:
 * `route` without its trailing route groups, so the not-found page of
 * `(app)/` answers the URLs of the root's, under the same layouts, and the not-found
 * page of `(app)/dashboard/` those of `/dashboard` inside its layout.
 * @example notFoundCatchAllRoute('/docs/(g)') => '/docs'
 */
export function notFoundCatchAllRoute(route: string): string {
  const segments = parseRouteSegments(route);
  while (segments.length > 0 && isRouteGroup(segments[segments.length - 1] as string)) {
    segments.pop();
  }
  return `/${segments.join('/')}`;
}

/**
 * Generates a consistent page ID based on the layout ID and remaining path.
 * Used by both ReactApplication (server) and ReactClientGenerator (client).
 *
 * @param layoutId - The ID of the parent layout (e.g. 'root-layout' or 'root')
 * @param remainingPath - The path remaining after the layout (e.g. 'users/:id')
 */
export function generatePageId(layoutId: string, remainingPath: string): string {
  const pageIdBase = layoutId.replace(/-layout$/, '');

  const pathForId = remainingPath
    .replace(/[/:[\]]/g, '-')
    .replace(/-+/g, '-')
    .replace(/^-|-$/g, '');

  return pathForId ? `${pageIdBase}-${pathForId}-page` : `${pageIdBase}-page`;
}

/**
 * Where the catch-all page of a not-found page sits in a route tree, and its id. The server
 * registers the not-found page of `/docs` at `/docs*`; in the route tree it sits at `/docs/*`,
 * under the nearest layout of `/docs`, so the server and the client match a nested unknown URL
 * to the same routes whatever layouts exist. Its id does not depend on the layouts:
 * `root-docs*-page`, unlike a `docs/[...path]` page's `root-docs-*-page`. The root not-found
 * page's, registered at `/*`, is `root*-page`, unlike a root `[...path]` page's `root-*-page`.
 *
 * @param route - The catch-all route of a not-found page, `${notFoundRoute}*` (e.g. '/docs*', '/*')
 */
export function notFoundCatchAll(route: string): { treeRoute: string; id: string } {
  const base = route.slice(0, -1).replace(/\/$/, '');
  // A route group stays in the id: the not-found page of `(chat)/` and the root's
  // answer the same URLs from two nodes.
  const segments = parseRouteSegments(base).map(convertBracketToParam);
  const id = segments.length > 0 ? generatePageId('root', `${segments.join('/')}*`) : 'root*-page';
  return { treeRoute: `${base}/*`, id };
}
