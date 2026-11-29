/**
 * Route stylesheets on the client.
 *
 * The server links the stylesheets of the routes a page matches in its head,
 * and serializes the stylesheets of every route as
 * `window.__putnamiStylesheets`. On client navigation, a route that imports
 * CSS loads its stylesheets before it renders, so it never shows unstyled, and
 * a stylesheet the document already links is never linked twice.
 *
 * The generated client routes call it only when the application's bundle has
 * CSS: an application without CSS does not ship it.
 */
declare global {
  interface Window {
    /** The stylesheet URLs of each route, by route id, serialized by SSR. */
    __putnamiStylesheets?: Record<string, readonly string[]>;
  }
}

const loading = new Map<string, Promise<void>>();

/** The `<link rel="stylesheet">` the document already has for `href`, if any. */
function linkedStylesheet(href: string): HTMLLinkElement | undefined {
  for (const link of document.querySelectorAll<HTMLLinkElement>('link[rel="stylesheet"]')) {
    if (link.getAttribute('href') === href) return link;
  }
  return undefined;
}

/**
 * Insert a route stylesheet where the server writes them: after the route stylesheets the head
 * already links, or first in the head, so a style the page adds later in the head still wins.
 */
function insertStylesheet(link: HTMLLinkElement): void {
  // The build writes every stylesheet beside the others, so they share a directory.
  const href = link.getAttribute('href') ?? '';
  const dir = href.slice(0, href.lastIndexOf('/') + 1);
  let last: HTMLLinkElement | undefined;
  for (const existing of document.head.querySelectorAll<HTMLLinkElement>('link[rel="stylesheet"]')) {
    if (dir && existing.getAttribute('href')?.startsWith(dir)) last = existing;
  }
  if (last) last.after(link);
  else document.head.prepend(link);
}

/** Link one stylesheet once, and settle when it has loaded or failed. */
function loadStylesheet(href: string): Promise<void> {
  const pending = loading.get(href);
  if (pending) return pending;
  if (linkedStylesheet(href)) {
    // Linked by the server: the document's own load already waits for it.
    const done = Promise.resolve();
    loading.set(href, done);
    return done;
  }
  const link = document.createElement('link');
  link.rel = 'stylesheet';
  link.href = href;
  const promise = new Promise<void>((resolve) => {
    // A stylesheet that fails to load must not block the route: it renders unstyled.
    link.addEventListener('load', () => resolve(), { once: true });
    link.addEventListener('error', () => resolve(), { once: true });
  });
  loading.set(href, promise);
  insertStylesheet(link);
  return promise;
}

/** Load the stylesheets of route `id`, each once, and settle when they have loaded. */
export function loadRouteStylesheets(id: string): Promise<void> {
  if (typeof window === 'undefined' || typeof document === 'undefined') return Promise.resolve();
  const hrefs = window.__putnamiStylesheets?.[id];
  if (!hrefs || hrefs.length === 0) return Promise.resolve();
  return Promise.all(hrefs.map(loadStylesheet)).then(() => undefined);
}
