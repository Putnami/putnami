import { hydratePage } from '../../../src/client/router/hydrate';
import { ROUTE_ANNOUNCER_ID } from '../../../src/shared/route-announcer';
import { announcedRoutes, showLate } from './app';

// The navigation the route-announcement fixtures run, in happy-dom
// (`browser.ts`) and in Chromium (`chromium.ts`): it hydrates the document the
// server rendered for `/a`, follows links and history steps, and reads what
// the live region says and what has the focus after each.

export interface AnnouncedStep {
  /** What the step wrote in the live region, or null when it wrote nothing. */
  announced: string | null;
  /** What has the focus: `#id`, a `data-testid`, or a tag name and its text. */
  focused: string;
}

export interface RouteAnnouncementReport {
  /** Whether the document the server sent had the live region, and how it was. */
  region: { role: string | null; live: string | null; text: string | null; insideRoot: boolean } | null;
  steps: Record<string, AnnouncedStep>;
  /** The outline and tabindex of the heading that took the focus. */
  heading: { outline: string; tabIndex: string | null };
  /** Every error React or `hydratePage` reported, without the one a page throws on purpose. */
  errors: string[];
}

// Longer than the wait for the name of a page that has none.
const TIMEOUT_MS = 4000;

async function waitFor(done: () => boolean, waiting: () => string): Promise<void> {
  const deadline = Date.now() + TIMEOUT_MS;
  while (!done()) {
    if (Date.now() >= deadline) throw new Error(`${waiting()} after ${TIMEOUT_MS} ms`);
    await new Promise((resolve) => setTimeout(resolve, 5));
  }
}
const settle = () => new Promise((resolve) => setTimeout(resolve, 30));

export async function runRouteAnnouncement(): Promise<RouteAnnouncementReport> {
  const errors: string[] = [];
  // biome-ignore lint/suspicious/noConsole: React reports a hydration mismatch on the console
  console.error = (...args: unknown[]) => {
    const error = args
      .map((arg) => (arg instanceof Error ? arg.message : typeof arg === 'object' ? JSON.stringify(arg) : String(arg)))
      .join(' ');
    if (!error.includes('broken while it renders')) errors.push(error);
  };
  const loads: string[] = [];
  const routes = announcedRoutes((id) => {
    loads.push(id);
    return null;
  });

  const region = document.getElementById(ROUTE_ANNOUNCER_ID);
  const report: RouteAnnouncementReport = {
    region: region && {
      role: region.getAttribute('role'),
      live: region.getAttribute('aria-live'),
      text: region.textContent,
      insideRoot: document.getElementById('root')?.contains(region) ?? false,
    },
    steps: {},
    heading: { outline: '', tabIndex: null },
    errors,
  };

  const query = (id: string) => document.querySelector<HTMLElement>(`[data-testid="${id}"]`);
  const describeFocus = () => {
    const element = document.activeElement;
    if (!element) return 'none';
    return element.id
      ? `#${element.id}`
      : (element.getAttribute('data-testid') ??
          (element === document.body ? 'body' : `${element.tagName.toLowerCase()} ${element.textContent}`));
  };

  let written = false;
  if (region)
    new MutationObserver(() => {
      written = true;
    }).observe(region, { childList: true, characterData: true, subtree: true });
  const says = () => (written && region?.textContent) || null;

  /** Runs one step, waits until `landed`, and keeps what it announced and focused. */
  async function step(name: string, go: () => void, landed: () => boolean): Promise<void> {
    // The region keeps its text between the steps, as in a page: what counts is that it changes.
    written = false;
    go();
    await waitFor(landed, () => `step ${name}: the page shows ${query('rendered')?.textContent} at ${location.href}`);
    await settle();
    report.steps[name] = { announced: says(), focused: describeFocus() };
  }
  const shows = (name: string) => () => query('rendered')?.textContent === name;
  /** Activates an element as a keyboard does: it has the focus, then it is clicked. */
  const activate = (id: string) => () => {
    query(id)?.focus();
    query(id)?.click();
  };

  await step(
    'hydration',
    () => void hydratePage('root', routes as never),
    () => true,
  );
  await settle();
  report.steps['hydration'] = { announced: says(), focused: describeFocus() };

  // Steps that keep the page.
  await step('query', activate('query'), () => location.search === '?tab=2');
  loads.length = 0;
  await step('revalidate', activate('revalidate'), () => loads.length > 0);
  await step('fetcher', activate('fetcher'), () => query('fetched')?.textContent === '{"saved":true}');

  // Steps to another page.
  await step('link', activate('b'), shows('b'));
  const heading = document.activeElement as HTMLElement;
  report.heading = { outline: heading.style.outlineStyle, tabIndex: heading.getAttribute('tabindex') };
  await step('fragmentLink', activate('fragment-link'), () => location.hash === '#main-b');
  await step('fragment', activate('fragment'), () => location.hash === '#part');
  await step('back', () => history.go(-3), shows('a'));
  await step('forward', () => history.go(1), shows('b'));
  await step('untitled', activate('untitled'), shows('untitled'));
  await step('same', activate('same'), shows('same'));
  await step('hidden', activate('hidden'), shows('hidden'));
  // A page without a title and a heading is named by its path, once it had the time to show one.
  await step('bare', activate('bare'), () => shows('bare')() && says() !== null);
  await step('plain', activate('plain'), () => shows('plain')() && says() !== null);
  await step('waiting', activate('late'), shows('loading'));
  await step('late', () => showLate['late']?.(), shows('late'));
  // The next navigation ends the wait: the page is announced once.
  await step('waitingAgain', activate('late-left'), shows('loading'));
  await step('leaving', activate('b'), shows('b'));
  // The reader moved on while the page loaded: it is announced, and the focus stays.
  await step('waitingLast', activate('late-moved'), shows('loading'));
  query('a')?.focus();
  await step('moved', () => showLate['late-moved']?.(), shows('late-moved'));
  await step('render error', activate('throws'), () => document.body.textContent?.includes('Oups') ?? false);
  await step('hash', activate('part'), shows('b'));
  await step('autofocus', activate('autofocus'), shows('autofocus'));
  await step('effect', activate('effect'), shows('effect'));
  await step('keep', activate('keep'), shows('b'));
  await step('error', activate('broken'), () => document.body.textContent?.includes('Oups') ?? false);
  await step('toForm', activate('a'), shows('a'));
  await step('formRedirect', activate('submit'), shows('b'));
  await step('backToForm', activate('a'), shows('a'));
  // The link that had the focus leaves with its page: the focus cannot stay on it.
  await step('keepWithoutFocus', activate('inside'), shows('b'));
  // The root renders the error of a path no route matches, in place of the layout.
  await step('missing', activate('missing'), () => query('missing') === null);
  await step('backFromMissing', () => history.back(), shows('b'));
  return report;
}
