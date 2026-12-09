/**
 * Drives the prototype end to end in a DOM: a server render, hydration from its
 * payload (a page, a page whose loader failed, an unmatched URL), links, a
 * same-URL link, a revalidation, fetcher submissions with and without
 * revalidation, and a step back. It prints one line per check and exits
 * non-zero on a failure.
 *
 * Run:  bun run bench/router-prototype/smoke.tsx   (from typescript/framework/web)
 *
 * No test, build or CI run executes it (see README.md).
 */

import { Window } from 'happy-dom';
import { renderToString } from 'react-dom/server';
import {
  Link,
  Outlet,
  RouterProvider,
  StaticRouterProvider,
  useFetcher,
  useLoaderData,
  useNavigation,
  useRevalidator,
  useRouteError,
  useRouteLoaderData,
} from './react';
import {
  createBrowserRouter,
  createStaticHandler,
  createStaticRouter,
  isRouteErrorResponse,
  type RouteObject,
  type StaticContext,
  serializeErrors,
} from './router';

const calls: string[] = [];
const navigationStates = new Set<string>();
/** The route ids each call of the router's loading seam received. */
const loadCalls: string[] = [];
let failed = 0;
const check = (name: string, ok: boolean, detail = '') => {
  if (!ok) failed++;
  process.stdout.write(`${ok ? 'ok  ' : 'FAIL'} ${name}${ok ? '' : ` ${detail}`}\n`);
};

function Layout() {
  const user = useLoaderData<string>();
  const revalidator = useRevalidator();
  navigationStates.add(useNavigation().state);
  return (
    <div>
      <nav>
        <span id='user'>{user}</span>
        <Link id='to-b' to='/b'>
          B
        </Link>
        <button type='button' id='revalidate' onClick={() => revalidator.revalidate()} />
      </nav>
      <Outlet />
    </div>
  );
}

function LayoutError() {
  const error = useRouteError();
  return (
    <p id='error'>{isRouteErrorResponse(error) ? `status ${error.status}` : `error ${(error as Error).message}`}</p>
  );
}

function PageA() {
  return <p id='page'>{useLoaderData<string>()}</p>;
}

function PageB() {
  const count = useLoaderData<number>();
  const fetcher = useFetcher<{ saved: string }>({ key: 'save' });
  const quiet = useFetcher<{ saved: string }>({ key: 'quiet' });
  return (
    <div>
      <p id='page'>b {count}</p>
      <p id='root-user'>{useRouteLoaderData<string>('root')}</p>
      <Link id='same' to='/b' />
      <button type='button' id='save' onClick={() => fetcher.submit({ name: 'x' }, { method: 'post', action: '/b' })} />
      <button
        type='button'
        id='quiet'
        onClick={() => quiet.submit({ name: 'y' }, { method: 'post', action: '/b', defaultShouldRevalidate: false })}
      />
      <p id='answer'>{fetcher.data?.saved ?? ''}</p>
      <p id='quiet-answer'>{quiet.data?.saved ?? ''}</p>
    </div>
  );
}

let bCount = 0;
function routes(): RouteObject[] {
  return [
    {
      id: 'root',
      path: '/',
      element: <Layout />,
      errorElement: <LayoutError />,
      // The layout asks to reload on a step to `#x`, to check that a fragment step keeps the others' errors.
      shouldRevalidate: ({ nextUrl, defaultShouldRevalidate }) => nextUrl.hash === '#x' || defaultShouldRevalidate,
      loader: () => {
        calls.push('root');
        return 'ada';
      },
      children: [
        {
          index: true,
          element: <PageA />,
          loader: () => {
            calls.push('a');
            return 'page a';
          },
        },
        {
          path: 'b',
          element: <PageB />,
          loader: () => {
            calls.push('b');
            return ++bCount;
          },
          action: async ({ request }) => {
            calls.push('action');
            return { saved: String((await request.formData()).get('name')) };
          },
        },
        {
          path: 'broken',
          element: <PageA />,
          loader: () => {
            calls.push('broken');
            throw new Error('down');
          },
        },
      ],
    },
  ];
}

const settle = () => new Promise((resolve) => setTimeout(resolve, 20));

/** Renders `path` on the server, then hydrates it in a fresh DOM. */
async function serveAndHydrate(path: string, tree: () => RouteObject[] = routes) {
  calls.length = 0;
  const context = (await createStaticHandler(tree()).query(new Request(`http://localhost${path}`))) as StaticContext;
  const serverCalls = calls.join();
  const html = renderToString(<StaticRouterProvider router={createStaticRouter(context)} />);
  const payload = JSON.parse(
    JSON.stringify({
      loaderData: context.loaderData,
      actionData: context.actionData,
      errors: serializeErrors(context.errors),
    }),
  );
  const browser = new Window({ url: `http://localhost${path}` });
  const document = browser.document;
  document.body.innerHTML = `<div id="root">${html}</div>`;
  Object.assign(globalThis, {
    window: browser,
    document,
    navigator: browser.navigator,
    HTMLElement: browser.HTMLElement,
    HTMLFormElement: browser.HTMLFormElement,
    sessionStorage: browser.sessionStorage,
  });
  const { hydrateRoot } = await import('react-dom/client');
  const errors: unknown[] = [];
  calls.length = 0;
  const router = createBrowserRouter(tree(), {
    hydrationData: payload,
    window: browser as never,
    loadMatches: ({ matches, load }) => {
      loadCalls.push(matches.map((m) => m.route.id).join());
      return Promise.allSettled(matches.map(load));
    },
  });
  hydrateRoot(document.getElementById('root') as unknown as Element, <RouterProvider router={router} />, {
    onRecoverableError: (error) => errors.push(error),
  });
  await settle();
  const text = (id: string) => document.getElementById(id)?.textContent;
  const click = (id: string) => (document.getElementById(id) as unknown as HTMLElement).click();
  return { browser, router, errors, serverCalls, text, click };
}

/** A fragment entry `#x` behind the current one `#y`, so a back step lands on `#x` (POP). */
async function stepBackToX(page: Awaited<ReturnType<typeof serveAndHydrate>>, pathname: string) {
  await page.router.navigate({ pathname, hash: '#x' });
  await page.router.navigate({ pathname, hash: '#y' });
  await settle();
}

const askOnX = ({ nextUrl, defaultShouldRevalidate }: { nextUrl: URL; defaultShouldRevalidate: boolean }) =>
  nextUrl.hash === '#x' || defaultShouldRevalidate;

/** Fragment steps that reload some routes, behind a fetcher's action and above a failed route. */
async function fragmentStepsBehindMutations() {
  // A step that reloads the layout while the page's revalidation after an action is held reloads the
  // page too: the page never keeps data older than the action.
  let pageLoads = 0;
  let hold: Promise<void> | undefined;
  let release = () => {};
  const held = () => [
    {
      id: 'root',
      path: '/',
      element: <Outlet />,
      loader: () => 'r',
      shouldRevalidate: askOnX,
      children: [
        {
          id: 'page',
          path: 'a',
          element: <p id='page'>{'a'}</p>,
          loader: async () => {
            const n = pageLoads++;
            if (hold && n === 1) await hold;
            return `a${n}`;
          },
          action: () => ({ ok: true }),
        },
      ],
    },
  ];
  const one = await serveAndHydrate('/a', held);
  await stepBackToX(one, '/a');
  hold = new Promise((resolve) => {
    release = resolve;
  });
  const posted = one.router.fetch('k', '/a', { formMethod: 'post', formData: new FormData() });
  await settle();
  one.browser.history.back();
  await settle();
  release();
  await posted;
  await settle();
  check(
    'fragment step behind an unseen action reloads the page too',
    one.router.state.loaderData['page'] === 'a2',
    JSON.stringify(one.router.state.loaderData),
  );
  one.router.dispose();
  await one.browser.happyDOM.close();

  // A route whose revalidation failed after an action answers anew when a fragment step reloads it.
  let throwNext = false;
  const failing = () => [
    {
      id: 'page',
      path: '/a',
      element: <p id='page'>{'a'}</p>,
      errorElement: <LayoutError />,
      shouldRevalidate: askOnX,
      loader: () => {
        if (throwNext) {
          throwNext = false;
          throw new Error('once');
        }
        return 'a';
      },
      action: () => ({ ok: true }),
    },
  ];
  const two = await serveAndHydrate('/a', failing);
  await stepBackToX(two, '/a');
  throwNext = true;
  await two.router.fetch('k', '/a', { formMethod: 'post', formData: new FormData() });
  await settle();
  const failed = Object.keys(two.router.state.errors ?? {}).join();
  two.browser.history.back();
  await settle();
  check(
    'fragment step reloading a route that failed after an action clears its error',
    failed === 'page' && two.router.state.errors === null && two.router.state.loaderData['page'] === 'a',
    `${failed} ${JSON.stringify(two.router.state.errors)} ${JSON.stringify(two.router.state.loaderData)}`,
  );
  two.router.dispose();
  await two.browser.happyDOM.close();

  // A page that threw two levels below its boundary keeps its error when a fragment step reloads the layout.
  const deep = () => [
    {
      id: 'root',
      path: '/',
      element: <Outlet />,
      errorElement: <LayoutError />,
      loader: () => 'r',
      children: [
        {
          id: 'layout',
          path: 'a',
          element: <Outlet />,
          loader: () => 'l',
          shouldRevalidate: askOnX,
          children: [
            {
              id: 'page',
              index: true,
              loader: () => {
                throw new Error('deep');
              },
            },
          ],
        },
      ],
    },
  ];
  const three = await serveAndHydrate('/a', deep);
  await stepBackToX(three, '/a');
  calls.length = 0;
  three.browser.history.back();
  await settle();
  check(
    'fragment step reloading the layout keeps an error thrown below it',
    three.text('error') === 'error deep' && Object.keys(three.router.state.errors ?? {}).join() === 'root',
    `${three.text('error')} ${JSON.stringify(three.router.state.errors)}`,
  );
  three.router.dispose();
  await three.browser.happyDOM.close();
}

async function main() {
  // A page: the server loads, the browser hydrates without loading.
  const { browser, router, errors, serverCalls, text, click } = await serveAndHydrate('/');
  check('server loads the root and the page', serverCalls === 'root,a', serverCalls);
  check(
    'hydration runs no loader and recovers no error',
    calls.length === 0 && errors.length === 0,
    `${calls} ${errors}`,
  );
  check('hydrated page shows the server data', text('page') === 'page a' && text('user') === 'ada');

  // An in-page link adds a fragment; back drops it and keeps the data (spec `fragment-history-steps`).
  await router.navigate({ pathname: '/', hash: '#x' });
  await settle();
  browser.history.back();
  await settle();
  check(
    'back drops the fragment, runs no loader',
    browser.location.hash === '' && calls.length === 0 && text('page') === 'page a',
    `${browser.location.href} ${calls}`,
  );

  // A link loads the new page's loader only.
  click('to-b');
  await settle();
  check(
    'link navigates and runs the new loader only',
    browser.location.pathname === '/b' && text('page') === 'b 1' && calls.join() === 'b',
    `${browser.location.pathname} ${text('page')} ${calls}`,
  );
  check('route loader data of an ancestor', text('root-user') === 'ada');

  // A link to the current URL runs every loader again.
  calls.length = 0;
  loadCalls.length = 0;
  click('same');
  await settle();
  check(
    'one loading call per navigation, with every route it loads',
    loadCalls.join('|') === 'root,root-1',
    loadCalls.join('|'),
  );
  check(
    'same-URL link runs every loader',
    calls.join() === 'root,b' && text('page') === 'b 2',
    `${calls} ${text('page')}`,
  );

  // A revalidation runs the loaders and leaves the navigation idle.
  calls.length = 0;
  navigationStates.clear();
  click('revalidate');
  await settle();
  check(
    'revalidate runs the loaders, navigation stays idle',
    calls.join() === 'root,b' && text('page') === 'b 3' && !navigationStates.has('loading'),
    `${calls} ${text('page')} ${[...navigationStates]}`,
  );

  // A fetcher submission revalidates the page behind its answer.
  calls.length = 0;
  click('save');
  await settle();
  check(
    'fetcher submission revalidates',
    calls.join() === 'action,root,b' && text('page') === 'b 4' && text('answer') === 'x',
    `${calls} ${text('page')} ${text('answer')}`,
  );

  // A submission with defaultShouldRevalidate false runs the action alone.
  calls.length = 0;
  click('quiet');
  await settle();
  check(
    'defaultShouldRevalidate: false skips the loaders',
    calls.join() === 'action' && text('page') === 'b 4' && text('quiet-answer') === 'y',
    `${calls} ${text('page')} ${text('quiet-answer')}`,
  );

  // A step back restores the first page.
  calls.length = 0;
  browser.history.back();
  await settle();
  check(
    'back returns to the first page',
    browser.location.pathname === '/' && text('page') === 'page a',
    `${browser.location.pathname} ${text('page')} ${calls}`,
  );
  router.dispose();
  await browser.happyDOM.close();

  // A page whose loader failed hydrates its error without loading again.
  const broken = await serveAndHydrate('/broken');
  check(
    'failed loader: hydrates the boundary, runs no loader',
    calls.length === 0 && broken.errors.length === 0 && broken.text('error') === 'error down',
    `${calls} ${broken.errors} ${broken.text('error')}`,
  );
  // A fragment step that reloads the layout alone keeps the page's error.
  await broken.router.navigate({ pathname: '/broken', hash: '#x' });
  await broken.router.navigate({ pathname: '/broken', hash: '#y' });
  await settle();
  calls.length = 0;
  broken.browser.history.back();
  await settle();
  check(
    'fragment step reloading the layout keeps the page error',
    calls.join() === 'root' && broken.text('error') === 'error down',
    `${calls} ${broken.text('error')} ${broken.browser.location.hash}`,
  );
  broken.router.dispose();
  await broken.browser.happyDOM.close();

  // An unmatched URL hydrates the 404 the server rendered.
  const missing = await serveAndHydrate('/nowhere');
  check(
    'unmatched URL: hydrates the 404',
    calls.length === 0 && missing.errors.length === 0 && missing.text('error') === 'status 404',
    `${calls} ${missing.errors} ${missing.text('error')}`,
  );
  missing.router.dispose();
  await missing.browser.happyDOM.close();

  await fragmentStepsBehindMutations();

  process.exit(failed ? 1 : 0);
}

main().catch((error) => {
  process.stderr.write(`${error instanceof Error ? error.stack : String(error)}\n`);
  process.exit(1);
});
