import { escapeHtml } from '../client/document/tag.utils';

/**
 * The client modules of an application's routes, which the client build wrote.
 *
 * The hydration entry imports a route's module only once it runs and matches
 * the route: without a hint, the browser requests the page's chunk one round
 * trip after the entry. A page therefore preloads, in its head, the entry with
 * the chunks it imports statically, then the chunk of each route it matches,
 * root first, with the chunks that chunk imports statically, each once. The
 * links of a set of matched routes are computed once: a page pays a map lookup.
 */
export class RouteScripts {
  private readonly hrefsByMatch = new Map<string, readonly string[]>();

  constructor(
    private readonly byRoute: Readonly<Record<string, readonly string[]>>,
    private readonly entry: readonly string[] = [],
  ) {}

  /** Whether any route, or the entry, has a module to preload. */
  get isEmpty(): boolean {
    return this.entry.length === 0 && Object.keys(this.byRoute).length === 0;
  }

  /** The module URLs a page whose matched route ids are `routeIds` preloads, in order, each once. */
  hrefs(routeIds: readonly string[]): readonly string[] {
    const key = routeIds.join('\u0000');
    let hrefs = this.hrefsByMatch.get(key);
    if (hrefs === undefined) {
      const found = new Set(this.entry);
      for (const id of routeIds) {
        // A localized route copies its source route's id with an `@<locale>` suffix; a route's own
        // id may hold an `@` too, such as `/@me`, so the exact id goes first.
        const at = id.lastIndexOf('@');
        const own = this.byRoute[id] ?? (at > 0 ? this.byRoute[id.slice(0, at)] : undefined);
        for (const href of own ?? []) found.add(href);
      }
      hrefs = [...found];
      this.hrefsByMatch.set(key, hrefs);
    }
    return hrefs;
  }

  /**
   * The `<link rel="modulepreload">` tags of a page whose matched route ids are `routeIds`,
   * stamped with the request's nonce when it has one.
   */
  links(routeIds: readonly string[], nonce?: string): string {
    const nonceAttr = nonce ? ` nonce="${nonce}"` : '';
    return this.hrefs(routeIds)
      .map((href) => `<link rel="modulepreload"${nonceAttr} href="${escapeHtml(href)}">`)
      .join('');
  }
}
