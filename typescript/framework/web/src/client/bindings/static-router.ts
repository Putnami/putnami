import type { Fetcher, RouterState } from '../../shared/router/router';
import { stripBasename } from '../../shared/router/route-table';
import { type StaticContext, staticHref } from '../../shared/router/static-handler';
import type { RouteObject } from '../../shared/router/types';
import type { BindingRouter } from './contexts';

const IDLE_FETCHER: Fetcher = { state: 'idle' };

const serverOnly = (name: string) => () => {
  throw new Error(`router.${name}() cannot run on the server: it needs the browser router.`);
};

/**
 * The router of one server render: the state the static handler answered for
 * the request, frozen. It renders and resolves hrefs; a navigation, a fetcher
 * or a revalidation throws, as React Router's static router does.
 */
export function createStaticRouter(routes: RouteObject[], context: StaticContext): BindingRouter {
  const state: RouterState = {
    historyAction: 'POP',
    // The location below the basename, as the browser router holds it.
    location: {
      ...context.location,
      pathname: stripBasename(context.location.pathname, context.basename) ?? context.location.pathname,
    },
    matches: context.matches,
    loaderData: context.loaderData,
    actionData: context.actionData,
    errors: context.errors,
    navigation: { state: 'idle' },
    revalidation: 'idle',
    fetchers: new Map(),
    initialized: true,
    restoreScrollPosition: false,
    preventScrollReset: false,
  };
  const router: BindingRouter = {
    state,
    routes,
    basename: context.basename,
    initialize: () => router as ReturnType<BindingRouter['initialize']>,
    subscribe: () => () => false,
    navigate: serverOnly('navigate'),
    fetch: serverOnly('fetch'),
    revalidate: serverOnly('revalidate'),
    retainFetcher: () => undefined,
    getFetcher: () => IDLE_FETCHER,
    deleteFetcher: () => undefined,
    createHref: (to) => staticHref(context, to),
    enableScrollRestoration: () => () => ({}),
    saveScroll: () => undefined,
  };
  return router;
}
