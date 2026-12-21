import { escapeHtml } from '../client/document/tag.utils';
import { safeJsonForScript } from './safe-json';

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
  private readonly moduleScriptByMatch = new Map<string, string>();

  constructor(
    private readonly byRoute: Readonly<Record<string, readonly string[]>>,
    private readonly entry: readonly string[] = [],
    private readonly locales: readonly string[] = [],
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
        for (const href of routeAssets(this.byRoute, id, this.locales) ?? []) found.add(href);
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

  /**
   * The module script that imports, before the hydration entry runs, the module of each route of
   * `routeIds` that has one, and hands each to the entry by route id on
   * `window.__putnamiRouteModules`, stamped with the request's nonce when it has one; empty when
   * no route has a module, each body computed once per set of matched routes. Module scripts run
   * before the document's `load` event, which an `import()` from the entry never delays. When a
   * route chunk imports the entry, the entry runs first and waits for this script's call to
   * `__putnamiRouteModulesReady` (see `hydratePage`); either way the root attaches before `load`.
   */
  moduleScript(routeIds: readonly string[], nonce?: string): string {
    const key = routeIds.join('\u0000');
    let body = this.moduleScriptByMatch.get(key);
    if (body === undefined) {
      body = this.moduleScriptBody(routeIds);
      this.moduleScriptByMatch.set(key, body);
    }
    if (body === '') return '';
    const nonceAttr = nonce ? ` nonce="${nonce}"` : '';
    return `<script type="module" data-putnami-route-modules${nonceAttr}>${body}</script>`;
  }

  /** The body of the route module script of `routeIds`, empty when no route has a module. */
  private moduleScriptBody(routeIds: readonly string[]): string {
    const imports: string[] = [];
    const entries: string[] = [];
    for (const id of routeIds) {
      const href = routeAssets(this.byRoute, id, this.locales)?.[0];
      if (href === undefined) continue;
      const name = `m${imports.length}`;
      imports.push(`import * as ${name} from ${safeJsonForScript(href)};`);
      entries.push(`${safeJsonForScript(id)}:${name}`);
    }
    if (imports.length === 0) return '';
    return `${imports.join('')}window.__putnamiRouteModules={${entries.join(',')}};window.__putnamiRouteModulesReady?.();`;
  }
}

/**
 * The assets of the route `id` in `byRoute`. A localized route copies its source route's id with
 * an `@<locale>` suffix, one of `locales`, and falls back to that route's assets; a route's own id
 * may hold an `@` too, such as `/@me` or `/foo-page@x`, so the exact id goes first, and any other
 * suffix falls back to nothing.
 */
export function routeAssets<T>(
  byRoute: Readonly<Record<string, T>>,
  id: string,
  locales: readonly string[],
): T | undefined {
  const own = byRoute[id];
  if (own !== undefined) return own;
  const at = id.lastIndexOf('@');
  return at > 0 && locales.includes(id.slice(at + 1)) ? byRoute[id.slice(0, at)] : undefined;
}
