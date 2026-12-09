import { createPath, parsePath } from './paths';
import type { Location } from './types';

/**
 * The history the router steps through: the browser's, or one in memory for
 * tests and for a router no window carries. Locations it holds are whole
 * paths, the basename included; the router strips and adds the basename.
 */
export interface RouterHistory {
  /** The origin a same-origin redirect is told by, and that requests are made against. */
  readonly origin: string;
  /** The current entry; one the browser made itself (a page load, an in-page `#` link) gets a key of its own. */
  location(): Location;
  push(location: Location): void;
  replace(location: Location): void;
  go(delta: number): void;
  /** Calls `listener` with the entry a back or forward step reaches. */
  listen(listener: (location: Location) => void): () => void;
  /** Loads `href` as a new document: a redirect the router does not render. */
  assign(href: string): void;
  /** The vertical scroll of the page, saved per entry. */
  scrollY(): number;
}

let keySeed = 0;

/** A short key, unique within the page, for a history entry. */
export function createKey(): string {
  return (Date.now().toString(36) + (keySeed++).toString(36)).slice(-8);
}

interface EntryState {
  usr?: unknown;
  key?: string;
}

/** The history of `window`: entries carry `{ usr, key }` as their state, as React Router writes them. */
export function createBrowserHistory(w: Window): RouterHistory {
  const location = (): Location => {
    let entry = w.history.state as EntryState | null;
    if (!entry?.key) {
      entry = { usr: entry?.usr ?? null, key: createKey() };
      w.history.replaceState(entry, '');
    }
    return {
      pathname: w.location.pathname,
      search: w.location.search,
      hash: w.location.hash,
      state: entry.usr ?? null,
      key: entry.key as string,
    };
  };
  return {
    origin: w.location.origin,
    location,
    push: (to) => w.history.pushState({ usr: to.state, key: to.key }, '', createPath(to)),
    replace: (to) => w.history.replaceState({ usr: to.state, key: to.key }, '', createPath(to)),
    go: (delta) => w.history.go(delta),
    listen(listener) {
      const onPop = () => listener(location());
      w.addEventListener('popstate', onPop);
      return () => w.removeEventListener('popstate', onPop);
    },
    assign: (href) => w.location.assign(href),
    scrollY: () => w.scrollY,
  };
}

export interface MemoryHistory extends RouterHistory {
  /** The entries, oldest first, and the index of the current one. */
  readonly entries: Location[];
  readonly index: number;
  /** The documents `assign` loaded, in order. */
  readonly documents: string[];
  /** Sets what `scrollY` reads. */
  scrollTo(y: number): void;
}

/** A history in memory: `go` steps synchronously and calls the listeners, as a `popstate` would. */
export function createMemoryHistory(
  initialEntries: string[] = ['/'],
  { initialIndex, origin = 'http://localhost' }: { initialIndex?: number; origin?: string } = {},
): MemoryHistory {
  const entries: Location[] = initialEntries.map((href) => {
    const { pathname = '/', search = '', hash = '' } = parsePath(href);
    return { pathname, search, hash, state: null, key: createKey() };
  });
  let index = Math.min(Math.max(initialIndex ?? entries.length - 1, 0), entries.length - 1);
  const listeners = new Set<(location: Location) => void>();
  const documents: string[] = [];
  let y = 0;
  return {
    origin,
    get entries() {
      return entries;
    },
    get index() {
      return index;
    },
    documents,
    location: () => entries[index] as Location,
    push(to) {
      entries.splice(index + 1, entries.length, to);
      index = entries.length - 1;
    },
    replace(to) {
      entries[index] = to;
    },
    go(delta) {
      const next = Math.min(Math.max(index + delta, 0), entries.length - 1);
      if (next === index) return;
      index = next;
      for (const listener of listeners) listener(entries[index] as Location);
    },
    listen(listener) {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    assign: (href) => documents.push(href),
    scrollY: () => y,
    scrollTo(next) {
      y = next;
    },
  };
}
