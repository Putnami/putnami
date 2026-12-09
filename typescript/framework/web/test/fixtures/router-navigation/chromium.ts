import { runRouterNavigation, type Scroll } from './navigation';

// The router-navigation fixture in a Chromium page: the page scrolls for real,
// and each scroll the router asks for is recorded before it runs. A document
// load is recorded instead of leaving the page. The report lands on
// `window.__routerNavigation` for the test that drives the browser to read.

const documentLoads: string[] = [];
let scrolls: Scroll[] = [];
const scrollTo = window.scrollTo.bind(window);
window.scrollTo = ((x: number, y: number) => {
  scrolls.push(`top ${y}`);
  scrollTo(x, y);
}) as typeof window.scrollTo;
const scrollIntoView = HTMLElement.prototype.scrollIntoView;
HTMLElement.prototype.scrollIntoView = function recordedScrollIntoView(this: HTMLElement, options) {
  scrolls.push(`into ${this.id}`);
  scrollIntoView.call(this, options);
};
// The window the router steps through: the page's own, with a location whose `assign` records. The page's
// `location.assign` cannot be replaced, nor answered otherwise by a proxy of the location.
const location = {
  get pathname() {
    return window.location.pathname;
  },
  get search() {
    return window.location.search;
  },
  get hash() {
    return window.location.hash;
  },
  get origin() {
    return window.location.origin;
  },
  get href() {
    return window.location.href;
  },
  assign: (url: string | URL) => {
    documentLoads.push(String(url));
  },
};
const routerWindow = new Proxy(window, {
  get: (target, key) => {
    if (key === 'location') return location;
    const value = Reflect.get(target, key) as unknown;
    return typeof value === 'function' ? value.bind(target) : value;
  },
});

const container = document.getElementById('root') as HTMLElement;
runRouterNavigation({
  window: routerWindow,
  container,
  scrollTo: (y) => scrollTo(0, y),
  takeScrolls: () => {
    const taken = scrolls;
    scrolls = [];
    return taken;
  },
  documentLoads,
}).then(
  (report) => {
    (window as unknown as { __routerNavigation?: string }).__routerNavigation = JSON.stringify(report);
  },
  (error: unknown) => {
    (window as unknown as { __routerNavigation?: string }).__routerNavigation = JSON.stringify({
      failed: error instanceof Error ? (error.stack ?? error.message) : String(error),
    });
  },
);
