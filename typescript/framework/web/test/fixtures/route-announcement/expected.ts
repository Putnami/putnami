import type { AnnouncedStep } from './navigation';

/** What each step of the fixture announces and focuses, in happy-dom and in Chromium alike. */
export const ANNOUNCED_STEPS: Record<string, AnnouncedStep> = {
  // The page stays: nothing is announced, and the focus stays on what was activated.
  hydration: { announced: null, focused: 'body' },
  query: { announced: null, focused: 'query' },
  revalidate: { announced: null, focused: 'revalidate' },
  fetcher: { announced: null, focused: 'fetcher' },
  fragmentLink: { announced: null, focused: 'fragment-link' },
  fragment: { announced: null, focused: 'fragment' },
  // Another page: its title, or its heading when the title says nothing new, or its path.
  link: { announced: 'Page B', focused: 'h1 Heading B' },
  back: { announced: 'Page A', focused: 'h1 Heading A' },
  forward: { announced: 'Page B', focused: 'h1 Heading B' },
  untitled: { announced: 'No title', focused: 'h1 No title' },
  // The text is the one the region already holds: a space makes it a change.
  same: { announced: 'No title\u00a0', focused: 'h1 No title' },
  hidden: { announced: 'Seen', focused: 'h1 Seen' },
  bare: { announced: '/bare', focused: '#main-bare' },
  plain: { announced: '/plain/été', focused: '#root' },
  // A page that suspends is announced once it shows its name.
  waiting: { announced: null, focused: '#main-late' },
  late: { announced: 'Late page', focused: 'h1 Late heading' },
  waitingAgain: { announced: null, focused: '#main-late' },
  leaving: { announced: 'Page B', focused: 'h1 Heading B' },
  waitingLast: { announced: null, focused: '#main-late' },
  moved: { announced: 'Late page', focused: 'a' },
  // A link to a part of a page lands on that part.
  hash: { announced: 'Page B', focused: '#part' },
  // The page, or the navigation, decides where the focus goes.
  autofocus: { announced: 'Sign in', focused: '#email' },
  effect: { announced: 'Search', focused: '#search' },
  keep: { announced: 'Page B', focused: 'keep' },
  keepWithoutFocus: { announced: 'Page B', focused: 'h1 Heading B' },
  // An error page is a page.
  error: { announced: 'Oups, we met an issue!', focused: 'h2 Oups, we met an issue!' },
  'render error': { announced: 'Oups, we met an issue!', focused: 'h2 Oups, we met an issue!' },
  missing: { announced: 'Oups, we met an issue!', focused: 'h2 Oups, we met an issue!' },
  // The error page set no title, so the title of this one is not new.
  backFromMissing: { announced: 'Heading B', focused: 'h1 Heading B' },
  toForm: { announced: 'Page A', focused: 'h1 Heading A' },
  formRedirect: { announced: 'Page B', focused: 'h1 Heading B' },
  backToForm: { announced: 'Page A', focused: 'h1 Heading A' },
};
