import { escapeHtml } from '../client/document/tag.utils';
import { safeJsonForScript } from './safe-json';

/**
 * The stylesheets of an application's routes, which the client build wrote.
 *
 * A page links, in its head, the entry's stylesheet when there is one, then
 * the stylesheets of the routes it matches, root first, each once. Everything
 * it renders per request is computed once per set of matched routes: a page
 * pays a map lookup, and an application without CSS pays nothing, since it
 * registers no stylesheets.
 */
export class RouteStylesheets {
  /** The script statement that hands every route's stylesheets to the client. */
  readonly clientScript: string;
  private readonly linksByMatch = new Map<string, string>();

  constructor(
    private readonly byRoute: Readonly<Record<string, readonly string[]>>,
    private readonly entry: readonly string[] = [],
  ) {
    this.clientScript =
      Object.keys(byRoute).length > 0 ? `window.__putnamiStylesheets=${safeJsonForScript(byRoute)};` : '';
  }

  /** Whether any route, or the entry, has a stylesheet. */
  get isEmpty(): boolean {
    return this.entry.length === 0 && Object.keys(this.byRoute).length === 0;
  }

  /** The stylesheet URLs a page whose matched route ids are `routeIds` links, in order, each once. */
  hrefs(routeIds: readonly string[]): string[] {
    const hrefs = new Set(this.entry);
    for (const id of routeIds) {
      // A localized route copies its source route's id with an `@<locale>` suffix; a route's own
      // id may hold an `@` too, such as `/@me`, so the exact id goes first.
      const at = id.lastIndexOf('@');
      const own = this.byRoute[id] ?? (at > 0 ? this.byRoute[id.slice(0, at)] : undefined);
      for (const href of own ?? []) hrefs.add(href);
    }
    return [...hrefs];
  }

  /** The `<link rel="stylesheet">` tags of a page whose matched route ids are `routeIds`. */
  links(routeIds: readonly string[]): string {
    const key = routeIds.join('\u0000');
    let links = this.linksByMatch.get(key);
    if (links === undefined) {
      links = this.hrefs(routeIds)
        .map((href) => `<link rel="stylesheet" href="${escapeHtml(href)}">`)
        .join('');
      this.linksByMatch.set(key, links);
    }
    return links;
  }
}

/** Insert stylesheet links at the start of a `<head>` element's content. */
export function withStylesheetLinks(headHtml: string, links: string): string {
  if (!links) return headHtml;
  return headHtml.startsWith('<head>')
    ? `<head>${links}${headHtml.slice('<head>'.length)}`
    : `<head>${links}</head>${headHtml}`;
}
