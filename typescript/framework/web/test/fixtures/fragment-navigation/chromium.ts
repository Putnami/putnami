import { hydratePage } from '../../../src/client/router/hydrate';
import { fragmentRoutes } from './app';
import type { FragmentNavigationReport, Scroll } from './browser';

// The fragment-navigation fixture in a Chromium page: the page the server
// rendered hydrates with `hydratePage`, then a click on an in-page `#section`
// link, back and forward run as the browser runs them. Each scroll the router
// asks for is recorded before it runs. The report, with where the section
// sits, lands on `window.__fragmentNavigation` for the test to read.

export interface ChromiumFragmentReport extends FragmentNavigationReport {
  /** Where the browser scrolled the fragment target to. */
  sectionY: number;
}

const TIMEOUT_MS = 2000;
const errors: string[] = [];
// biome-ignore lint/suspicious/noConsole: React reports a hydration mismatch on the console
console.error = (...args: unknown[]) => {
  errors.push(args.map((arg) => (arg instanceof Error ? arg.message : String(arg))).join(' '));
};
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

let loads: string[] = [];

const routes = fragmentRoutes((id) => {
  loads.push(id);
  return { id };
});

async function waitFor(done: () => boolean): Promise<void> {
  const deadline = Date.now() + TIMEOUT_MS;
  while (!done() && Date.now() < deadline) await new Promise((resolve) => setTimeout(resolve, 5));
}
const settle = () => new Promise((resolve) => setTimeout(resolve, 50));
const rendered = () => document.querySelector('[data-testid="rendered"]')?.textContent ?? '';
const click = (id: string) => (document.querySelector(`[data-testid="${id}"]`) as HTMLElement).click();

async function run(): Promise<ChromiumFragmentReport> {
  await hydratePage('root', routes as never);
  await settle();
  const report: ChromiumFragmentReport = { steps: {}, errors, sectionY: 0 };
  async function step(name: string, y: number, target: string, go: () => void): Promise<void> {
    scrollTo(0, y);
    scrolls = [];
    loads = [];
    go();
    await waitFor(() => rendered() === target);
    await settle();
    report.steps[name] = { rendered: rendered(), scrolls, loads };
  }
  await step('fragmentLink', 0, '/page#section', () => click('fragment'));
  report.sectionY = Math.round(window.scrollY);
  await step('backDropsTheFragment', report.sectionY, '/page', () => history.back());
  await step('forwardToTheFragment', 0, '/page#section', () => history.forward());
  await step('linkDropsTheFragment', report.sectionY, '/page', () => click('page'));
  await step('revalidate', 0, '/page', () => click('revalidate'));
  await step('queryLink', 0, '/page?tab=2', () => click('query'));
  return report;
}

const done = (value: unknown) => {
  (window as unknown as { __fragmentNavigation?: string }).__fragmentNavigation = JSON.stringify(value);
};
run().then(done, (error: unknown) =>
  done({ failed: error instanceof Error ? (error.stack ?? error.message) : String(error) }),
);
