import { Window } from 'happy-dom';
import React from 'react';
import type { FetcherWithComponents, RouteObject, SubmitOptions } from '../../../src/shared/router.types';

// Stands in for a browser tab: renders a page whose fetcher posts to its
// action, through the framework's `useFetcher`, and prints how many times the
// page's loader ran after each post, as one JSON line.
//
// Usage: bun browser.ts
//
// It runs in its own process: React keeps the context values of a server
// render on the shared context objects, so a router rendered in a process that
// already rendered on the server would read that state.

export interface FetcherRevalidationReport {
  /** The loader runs each post added, keyed by post name. */
  loaderRuns: Record<string, number>;
  /** What the action returned to the fetcher, keyed by post name. */
  data: Record<string, unknown>;
  /** Every error the page or the router reported. */
  errors: string[];
}

const TIMEOUT_MS = 2000;

const browser = new Window({ url: 'http://localhost/' });
Object.assign(globalThis, {
  window: browser,
  document: browser.document,
  navigator: browser.navigator,
});

const { createRoot } = await import('react-dom/client');
const { createMemoryRouter, RouterProvider } = await import('react-router');
const { useFetcher } = await import('../../../src/client/hooks/use-fetcher.hook');
const { toReactRouterRoutes } = await import('../../../src/shared/react-router.types');

const errors: string[] = [];
const record = (error: unknown) => errors.push(error instanceof Error ? error.message : String(error));

/** Wait until `done` holds, for at most the timeout. */
async function waitFor(done: () => boolean): Promise<void> {
  const deadline = Date.now() + TIMEOUT_MS;
  while (!done() && Date.now() < deadline) {
    await new Promise((resolve) => setTimeout(resolve, 5));
  }
}

let loaderRuns = 0;
let fetcher: FetcherWithComponents<{ saved: number }> | undefined;
let posts = 0;

function Page() {
  fetcher = useFetcher<{ saved: number }>();
  return React.createElement('p', null, fetcher.state);
}

const routes: RouteObject[] = [
  {
    path: '/',
    id: 'root-page',
    loader: () => {
      loaderRuns += 1;
      return { runs: loaderRuns };
    },
    action: () => {
      posts += 1;
      return { saved: posts };
    },
    Component: Page,
  },
];

const router = createMemoryRouter(toReactRouterRoutes(routes));
const container = browser.document.createElement('div');
browser.document.body.appendChild(container);
const root = createRoot(container as unknown as Element, { onUncaughtError: record, onCaughtError: record });
root.render(React.createElement(RouterProvider, { router }));
await waitFor(() => router.state.initialized && fetcher !== undefined);

/** Posts through the fetcher, waits for it to settle, and answers the loader runs it added. */
async function post(options: SubmitOptions): Promise<{ runs: number; data: unknown }> {
  const before = loaderRuns;
  const done = posts + 1;
  await fetcher?.submit({ value: 'x' }, { method: 'post', action: '/', ...options });
  // The fetcher turns idle with the action's data once the revalidation, if any, ended.
  await waitFor(() => fetcher?.data?.saved === done && fetcher.state === 'idle');
  return { runs: loaderRuns - before, data: fetcher?.data };
}

const report: FetcherRevalidationReport = { loaderRuns: {}, data: {}, errors };
for (const [name, options] of [
  ['withoutRevalidation', { defaultShouldRevalidate: false }],
  ['default', {}],
] as const) {
  try {
    const { runs, data } = await post(options);
    report.loaderRuns[name] = runs;
    report.data[name] = data;
  } catch (error) {
    record(error);
  }
}

root.unmount();
router.dispose();
process.stdout.write(`${JSON.stringify(report)}\n`);
process.exit(0);
