import { useContext } from 'react';
import type { ActionFailure, ActionResult } from '../hooks/use-action-data.hook';
import { shouldExposeClientErrors } from '../error/expose-errors';
import { RouteContext, useRouterState } from './contexts';

/**
 * The data hooks of the router API, on the Putnami router: what the loaders,
 * the actions and the boundaries of the current route hold.
 */

export { isRouteErrorResponse } from '../../shared/router/responses';

/** The id of the route the component renders in, or a thrown error outside one. */
function useRouteId(): string {
  const { matches } = useContext(RouteContext);
  const id = matches[matches.length - 1]?.route.id;
  if (!id) throw new Error('This hook must be used inside a route.');
  return id;
}

/**
 * Returns the loader data of the current route, typed by the reader. In
 * development, a layout that has no loader throws a message that names
 * `layout.loader.ts`: a `loader.ts` beside a layout is its index page's loader,
 * and the layout would otherwise read `undefined` and fail further on.
 */
export function useLoaderData<R = unknown>(): R {
  const { loaderData } = useRouterState();
  const { matches } = useContext(RouteContext);
  const id = useRouteId();
  if (!(id in loaderData) && id.endsWith('-layout') && shouldExposeClientErrors()) {
    const route = matches[matches.length - 1]?.route;
    if (route && !route.loader && !route.lazy) throw new Error(layoutWithoutLoaderMessage(id));
  }
  return loaderData[id] as R;
}

/** The development error of a layout that reads loader data it has no loader for. */
export function layoutWithoutLoaderMessage(id: string): string {
  return (
    `The layout '${id}' calls useLoaderData(), but it has no loader: put its loader in layout.loader.ts ` +
    "beside its layout.tsx. A loader.ts beside a layout is the loader of that folder's index page."
  );
}

/** Returns the loader data of the route `id`, when it is on the page. */
export const useRouteLoaderData = <R = unknown>(id: string): R => useRouterState().loaderData[id] as R;

/**
 * Returns the result of the current route's last action, if any. In an index
 * page, it also returns the result of a post to its layout's address: a layout
 * declares no action, so the router runs the page's action on the layout route
 * when the form's address carries no `?index`, and stores the result there.
 */
export function useActionData<R = unknown, F = ActionFailure>(): ActionResult<R, F> | undefined {
  const { actionData } = useRouterState();
  const { matches } = useContext(RouteContext);
  const id = useRouteId();
  const own = actionData?.[id];
  if (own !== undefined) return own as ActionResult<R, F>;
  const route = matches.at(-1)?.route;
  const parent = matches.at(-2)?.route;
  if (!route?.index || !parent?.id) return undefined;
  return actionData?.[parent.id] as ActionResult<R, F> | undefined;
}

/**
 * Returns the error the nearest error boundary renders: the one the route's
 * element threw, or the one the router holds for the route.
 */
export function useRouteError<E = unknown>(): E {
  const route = useContext(RouteContext);
  const { errors } = useRouterState();
  if (route.error !== undefined) return route.error as E;
  const id = route.matches[route.matches.length - 1]?.route.id;
  return (id ? errors?.[id] : undefined) as E;
}
