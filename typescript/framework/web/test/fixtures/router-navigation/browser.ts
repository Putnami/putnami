import { Window } from 'happy-dom';
import type { Scroll } from './navigation';

// Stands in for a browser tab: renders the browser router in a DOM, navigates,
// and prints where the window scrolled and which documents it loaded, as one
// JSON line. `chromium.ts` runs the same navigation in Chromium.
//
// Usage: bun browser.ts
//
// It runs in its own process: React keeps the context values of a server
// render on the shared context objects, so a router rendered in a process that
// already rendered on the server would read that state.

export type { RouterNavigationReport, Scroll } from './navigation';

const browser = new Window({ url: 'http://localhost/a' });
const documentLoads: string[] = [];
let scrolls: Scroll[] = [];
let scrollY = 0;
Object.defineProperty(browser, 'scrollY', { get: () => scrollY, configurable: true });
browser.scrollTo = ((_x: number, y: number) => {
  scrolls.push(`top ${y}`);
}) as typeof browser.scrollTo;
browser.HTMLElement.prototype.scrollIntoView = function scrollIntoView(this: { id: string }) {
  scrolls.push(`into ${this.id}`);
};
browser.location.assign = (url: string | URL) => {
  documentLoads.push(String(url));
};
Object.assign(globalThis, {
  window: browser,
  document: browser.document,
  navigator: browser.navigator,
  sessionStorage: browser.sessionStorage,
});

const { runRouterNavigation } = await import('./navigation');
const container = browser.document.createElement('div');
browser.document.body.appendChild(container);
const report = await runRouterNavigation({
  window: browser as unknown as typeof globalThis.window,
  container: container as unknown as HTMLElement,
  scrollTo: (y) => {
    scrollY = y;
  },
  takeScrolls: () => {
    const taken = scrolls;
    scrolls = [];
    return taken;
  },
  documentLoads,
});

process.stdout.write(`${JSON.stringify(report)}\n`);
// A router keeps timers and listeners alive, so the process does not end alone.
process.exit(0);
