import { Window } from 'happy-dom';

// Stands in for a browser tab: loads the document it reads on stdin, runs the
// navigation and prints its report as one JSON line.
//
// It runs in its own process: React keeps the context values of a server
// render on the shared context objects, so a router rendered in a process that
// already rendered on the server would read that state.

const html = await Bun.stdin.text();
const browser = new Window({ url: 'http://localhost/a' });
browser.scrollTo = (() => undefined) as typeof browser.scrollTo;
// A browser gives the focus to a control, a link or an element with a tabindex; happy-dom gives it to any element.
const focus = browser.HTMLElement.prototype.focus;
browser.HTMLElement.prototype.focus = function focusAsABrowser(this: InstanceType<typeof browser.HTMLElement>) {
  if (this.matches('a[href],button,input,[tabindex]')) focus.call(this);
};
Object.assign(globalThis, {
  window: browser,
  document: browser.document,
  location: browser.location,
  history: browser.history,
  navigator: browser.navigator,
  sessionStorage: browser.sessionStorage,
  CustomEvent: browser.CustomEvent,
  FormData: browser.FormData,
  MutationObserver: browser.MutationObserver,
  requestAnimationFrame: browser.requestAnimationFrame.bind(browser),
});
// The page's scripts do not run here: this process hydrates in their place.
browser.document.write(html.replace(/<script[\s\S]*?<\/script>/g, ''));
Object.assign(browser, {
  __staticRouterHydrationData: { loaderData: { layout: null }, actionData: null, errors: null },
});

const { runRouteAnnouncement } = await import('./navigation');
process.stdout.write(`${JSON.stringify(await runRouteAnnouncement())}\n`);
// A router keeps listeners on the window, so the process does not end alone.
process.exit(0);
