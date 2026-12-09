import React from 'react';
import { createRoot } from 'react-dom/client';
import { Outlet, RouterProvider } from '../../../src/client/bindings/provider';
import { routerRedirect } from '../../../src/client/form/follow-redirect';
import { loadRouteData, routeLoaderHandler } from '../../../src/client/form/loader.handler';
import { setRouterRoutes } from '../../../src/client/router/router-routes';
import { restoreScrollAtRoot } from '../../../src/client/router/scroll-restoration';
import { createBrowserRouter } from '../../../src/shared/router/router';

// The navigation the router-navigation fixtures run, in happy-dom (`browser.ts`)
// and in Chromium (`chromium.ts`): a browser router whose root route restores
// scroll, its navigations, and the redirects of its loaders.

/** One scroll the page made: `top <y>` for window.scrollTo, `into <id>` for scrollIntoView. */
export type Scroll = string;

export interface RouterNavigationReport {
  /** The scrolls of each navigation step, keyed by step name. */
  scrolls: Record<string, Scroll[]>;
  /** The URLs the window loaded as a new document. */
  documentLoads: string[];
  /** Where the router is after each redirect step, keyed by step name. */
  locations: Record<string, string>;
  /** Every render error React reported. */
  errors: string[];
  /** The route data requests of each data step, keyed by step name. */
  dataRequests: Record<string, DataRequest[]>;
}

/** One route data request the router sent: its path and query, and the routes it named. */
export interface DataRequest {
  url: string;
  routes: string[];
}

/** What a page gives the navigation: its window, where it renders, and how it reads and sets its scroll. */
export interface NavigationPage {
  /** The window the router steps through; its `location.assign` records a document load. */
  window: Window;
  container: HTMLElement;
  /** Puts the page at `y` before a step, without recording a scroll. */
  scrollTo(y: number): void;
  /** The scrolls recorded since the last call, which clears them. */
  takeScrolls(): Scroll[];
  documentLoads: string[];
}

const TIMEOUT_MS = 2000;

/** Wait until `done` holds, for at most the timeout. */
async function waitFor(done: () => boolean): Promise<void> {
  const deadline = Date.now() + TIMEOUT_MS;
  while (!done() && Date.now() < deadline) {
    await new Promise((resolve) => setTimeout(resolve, 5));
  }
}

const settle = () => new Promise((resolve) => setTimeout(resolve, 20));

/** A loader answer that redirects to `location`, as the server sends it. */
const serverRedirect = (location: string) =>
  new Response(null, { status: 204, headers: { 'X-Putnami-Redirect': location } });

const page = (name: string) => () =>
  React.createElement('main', null, React.createElement('h1', null, name), React.createElement('p', { id: 'target' }));

/** A layout that renders its outlet, and loads its data through the route data endpoint. */
const dataLayout = (path: string, id: string, children: unknown[]) => ({
  path,
  id,
  loader: routeLoaderHandler(id),
  Component: () => React.createElement('section', null, React.createElement(Outlet)),
  children,
});

/** A page that loads its data through the route data endpoint. */
const dataPage = (path: string, id: string) => ({ path, id, loader: routeLoaderHandler(id), Component: page(path) });

/**
 * Answers the route data requests the router sends in place of the server,
 * each named route with its id as its data, and records each request.
 */
function serveRouteData(base: () => string, requests: DataRequest[]): () => void {
  const realFetch = globalThis.fetch;
  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input), base());
    if (!url.pathname.endsWith('.data')) return realFetch(input, init);
    const named = new Headers(init?.headers).get('X-Putnami-Loader') ?? '';
    const routes = named.split(',').map(decodeURIComponent);
    requests.push({ url: `${url.pathname}${url.search}`, routes });
    const answer = (id: string) => ({ status: 200, headers: { 'content-type': 'application/json' }, body: `"${id}"` });
    return Response.json(Object.fromEntries(routes.map((id) => [id, answer(id)])));
  }) as typeof fetch;
  return () => {
    globalThis.fetch = realFetch;
  };
}

export async function runRouterNavigation(nav: NavigationPage): Promise<RouterNavigationReport> {
  const errors: string[] = [];
  const record = (error: unknown) => errors.push(error instanceof Error ? error.message : String(error));
  const routes = [
    {
      path: '/',
      id: 'root-layout',
      Component: () => React.createElement('div', { id: 'layout' }, React.createElement(Outlet)),
      children: [
        { path: 'a', id: 'root-a-page', Component: page('a') },
        { path: 'b', id: 'root-b-page', Component: page('b') },
        {
          path: 'to-login',
          id: 'root-to-login-page',
          loader: ({ request }: { request: Request }) =>
            routerRedirect(serverRedirect('/login'), request.url, () => false),
          Component: page('to-login'),
        },
        {
          path: 'to-b',
          id: 'root-to-b-page',
          loader: ({ request }: { request: Request }) => routerRedirect(serverRedirect('/b'), request.url, () => false),
          Component: page('to-b'),
        },
        { path: 'form', id: 'root-form-page', action: () => ({ saved: true }), Component: page('form') },
        {
          path: 'form-redirect',
          id: 'root-form-redirect-page',
          action: () => new Response(null, { status: 302, headers: { Location: '/b' } }),
          Component: page('form-redirect'),
        },
        dataLayout('docs', 'root-docs-layout', [
          dataLayout('guide', 'root-docs-guide-layout', [
            dataPage('intro', 'root-docs-guide-intro-page'),
            dataPage('setup', 'root-docs-guide-setup-page'),
          ]),
        ]),
        { path: '*', Component: page('not found') },
      ],
    },
  ];

  restoreScrollAtRoot(routes[0] as never);
  setRouterRoutes(routes as never);
  const router = createBrowserRouter(routes as never, { window: nav.window, loadMatches: loadRouteData });
  const requests: DataRequest[] = [];
  const stopServing = serveRouteData(() => nav.window.location.href, requests);
  const { container } = nav;
  const root = createRoot(container, {
    onUncaughtError: record,
    onCaughtError: record,
    onRecoverableError: record,
  });
  root.render(React.createElement(RouterProvider, { router }));
  await waitFor(() => container.querySelector('h1') !== null);
  await settle();
  nav.takeScrolls();

  const report: RouterNavigationReport = {
    scrolls: {},
    documentLoads: nav.documentLoads,
    locations: {},
    errors,
    dataRequests: {},
  };

  /**
   * Run one navigation step from scroll position `y` and keep the scrolls it
   * made. The scroll runs in a layout effect of the commit that renders the new
   * page, and React commits that page after the router turns idle, so the step
   * waits until the page shows `heading`.
   */
  async function step(name: string, y: number, heading: string, go: () => Promise<void>): Promise<void> {
    nav.scrollTo(y);
    nav.takeScrolls();
    await go();
    await waitFor(() => container.querySelector('h1')?.textContent === heading);
    await settle();
    report.scrolls[name] = nav.takeScrolls();
  }

  const href = () => `${router.state.location.pathname}${router.state.location.search}${router.state.location.hash}`;

  await step('newPage', 400, 'b', () => router.navigate('/b'));
  await step('hash', 250, 'a', () => router.navigate('/a#target'));
  await step('back', 0, 'b', () => router.navigate(-1));
  await step('preventScrollReset', 120, 'a', () => router.navigate('/a', { preventScrollReset: true }));
  // A form posted below the fold keeps the position when its action does not redirect, as React Router keeps it.
  await step('formPage', 0, 'form', () => router.navigate('/form'));
  const post = () => ({ formMethod: 'POST', formData: new FormData() });
  await step('postKeeps', 600, 'form', () => router.navigate('/form', post()));
  await step('postRedirects', 600, 'b', async () => {
    await router.navigate('/form-redirect', post());
    await waitFor(() => router.state.navigation.state === 'idle' && router.state.location.pathname === '/b');
  });
  // A get form navigates as a link does: it scrolls to the top.
  await step('getForm', 600, 'a', () => router.navigate('/a?q=1', { formMethod: 'GET', formData: new FormData() }));
  // A fetcher's submission whose action redirects keeps the position when it says preventScrollReset, and scrolls
  // to the top otherwise: the redirect navigates as a link does, as React Router follows it.
  const fetcherRedirect = (preventScrollReset?: boolean) => async () => {
    await router.fetch('redirecting', 'root-form-page', '/form-redirect', { ...post(), preventScrollReset });
    await waitFor(() => router.state.navigation.state === 'idle' && router.state.location.pathname === '/b');
  };
  await step('fetcherFormPage', 0, 'form', () => router.navigate('/form'));
  await step('fetcherRedirectKeeps', 600, 'b', fetcherRedirect(true));
  await router.navigate('/form');
  await waitFor(() => container.querySelector('h1')?.textContent === 'form');
  await step('fetcherRedirectResets', 600, 'b', fetcherRedirect());

  await router.navigate('/to-login');
  await settle();
  report.locations['toLogin'] = href();
  await router.navigate('/to-b');
  await waitFor(() => router.state.navigation.state === 'idle');
  report.locations['toB'] = href();

  /** Run one step that loads route data, and keep the route data requests it sent. */
  async function dataStep(name: string, heading: string, go: () => Promise<void>): Promise<void> {
    requests.length = 0;
    await go();
    await waitFor(
      () => container.querySelector('h1')?.textContent === heading && router.state.navigation.state === 'idle',
    );
    await settle();
    report.dataRequests[name] = [...requests];
  }
  // Two layouts and their page load in one request; a sibling page loads alone; a revalidation reloads all three.
  await dataStep('twoLayouts', 'intro', () => router.navigate('/docs/guide/intro?tab=1'));
  await dataStep('sibling', 'setup', () => router.navigate('/docs/guide/setup?tab=1'));
  await dataStep('revalidation', 'setup', () => router.revalidate());
  report.locations['docsData'] = JSON.stringify(router.state.loaderData);

  stopServing();
  root.unmount();
  router.dispose();
  return report;
}
