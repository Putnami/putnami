import { Window } from 'happy-dom';
import React from 'react';

// Stands in for a browser tab: renders a memory router over the head the
// server rendered for its first page, navigates, and prints the head after
// each step, as one JSON line.
//
// Usage: bun browser.ts
//
// It runs in its own process: React keeps the context values of a server
// render on the shared context objects, so a router rendered in a process that
// already rendered on the server would read that state.

/** The document title and each meta tag, as `<name, property, http-equiv or itemprop>=<content>`, sorted. */
export interface HeadSnapshot {
  title: string;
  metas: string[];
}

export interface HeadNavigationReport {
  /** The head after each step, keyed by step name. */
  heads: Record<string, HeadSnapshot>;
  /** Every render error React reported. */
  errors: string[];
}

const TIMEOUT_MS = 2000;

const browser = new Window({ url: 'http://localhost/' });
Object.assign(globalThis, {
  window: browser,
  document: browser.document,
  navigator: browser.navigator,
});

// The head the server rendered for /missing: the layout's description and
// version, and the page's title and robots tag.
browser.document.title = 'Not found';
for (const [attribute, value, content] of [
  ['name', 'description', 'Site'],
  ['itemprop', 'version', '1'],
  ['name', 'robots', 'noindex'],
]) {
  const meta = browser.document.createElement('meta');
  meta.setAttribute(attribute, value);
  meta.setAttribute('content', content);
  browser.document.head.appendChild(meta);
}

const { createRoot } = await import('react-dom/client');
const { createMemoryRouter } = await import('../../utils/memory-router');
const { Outlet, RouterProvider } = await import('../../../src/client/bindings/provider');
const { Meta, Title } = await import('../../../src/client/document');

const errors: string[] = [];
const record = (error: unknown) => errors.push(error instanceof Error ? error.message : String(error));

/** Wait until `done` holds, for at most the timeout. */
async function waitFor(done: () => boolean): Promise<void> {
  const deadline = Date.now() + TIMEOUT_MS;
  while (!done() && Date.now() < deadline) {
    await new Promise((resolve) => setTimeout(resolve, 5));
  }
}

const h = React.createElement;
const heading = (name: string) => h('h1', null, name);

const routes = [
  {
    path: '/',
    id: 'root-layout',
    Component: () =>
      h(
        React.Fragment,
        null,
        h(Title, null, 'Site'),
        h(Meta, { name: 'description', content: 'Site' }),
        h(Meta, { itemProp: 'version', content: '1' }),
        h(Outlet),
      ),
    children: [
      {
        path: 'missing',
        Component: () =>
          h(
            React.Fragment,
            null,
            h(Title, null, 'Not found'),
            h(Meta, { name: 'robots', content: 'noindex' }),
            heading('missing'),
          ),
      },
      {
        path: 'docs',
        Component: () =>
          h(
            React.Fragment,
            null,
            h(Title, null, 'Docs'),
            h(Meta, { name: 'description', content: 'Docs' }),
            h(Meta, { property: 'og:title', content: 'Docs' }),
            h(Meta, { httpEquiv: 'x-ua-compatible', content: 'IE=edge' }),
            // The layout's version tag, with its props in another order.
            h(Meta, { content: '1', itemProp: 'version' }),
            heading('docs'),
          ),
      },
      { path: 'about', Component: () => heading('about') },
    ],
  },
  // Outside the layout: no route sets a tag.
  { path: '/plain', Component: () => heading('plain') },
];

const router = createMemoryRouter(routes as never, { initialEntries: ['/missing'] });
const container = browser.document.createElement('div');
browser.document.body.appendChild(container);
const root = createRoot(container as unknown as HTMLElement, {
  onUncaughtError: record,
  onCaughtError: record,
  onRecoverableError: record,
});

function head(): HeadSnapshot {
  const metas = Array.from(browser.document.head.querySelectorAll('meta')).map(
    (meta) =>
      `${meta.getAttribute('name') ?? meta.getAttribute('property') ?? meta.getAttribute('http-equiv') ?? meta.getAttribute('itemprop')}=${meta.getAttribute('content')}`,
  );
  return { title: browser.document.title, metas: metas.sort() };
}

const report: HeadNavigationReport = { heads: {}, errors };

root.render(h(RouterProvider, { router }));
await waitFor(() => container.querySelector('h1')?.textContent === 'missing');
report.heads['first'] = head();

for (const page of ['docs', 'about', 'missing', 'plain']) {
  await router.navigate(`/${page}`);
  await waitFor(() => container.querySelector('h1')?.textContent === page);
  report.heads[page] = head();
}

process.stdout.write(`${JSON.stringify(report)}\n`);
// A router keeps timers and listeners alive, so the process does not end alone.
process.exit(0);
