import type React from 'react';
import { createContext, useContext } from 'react';
import type { Router, RouterState } from '../../shared/router/router';
import type { RouteMatch } from '../../shared/router/types';

/**
 * The contexts the React bindings of the Putnami router read: the router, its
 * state, and the route a component renders in. The provider fills them, live
 * in the browser and static on the server.
 */

/** What the bindings call on a router: the browser router, or the static router of one server render. */
export type BindingRouter = Pick<
  Router,
  | 'state'
  | 'routes'
  | 'basename'
  | 'initialize'
  | 'subscribe'
  | 'navigate'
  | 'fetch'
  | 'revalidate'
  | 'retainFetcher'
  | 'getFetcher'
  | 'deleteFetcher'
  | 'createHref'
  | 'enableScrollRestoration'
  | 'saveScroll'
>;

/** The route a component renders in: its match, the matches down to it, its outlet and the error it shows. */
export interface RouteContextValue {
  match?: RouteMatch;
  matches: RouteMatch[];
  outlet: React.ReactNode;
  /** The error the route's boundary renders, set inside the boundary alone. */
  error?: unknown;
}

export const RouterContext = /* @__PURE__ */ createContext<BindingRouter | null>(null);
export const RouterStateContext = /* @__PURE__ */ createContext<RouterState | null>(null);
export const RouteContext = /* @__PURE__ */ createContext<RouteContextValue>({ matches: [], outlet: null });

const OUTSIDE = 'This hook must be used inside a <RouterProvider>.';

/** The router of the provider above, or a thrown error outside one. */
export function useRouter(): BindingRouter {
  const router = useContext(RouterContext);
  if (!router) throw new Error(OUTSIDE);
  return router;
}

/** The state the provider above renders, or a thrown error outside one. */
export function useRouterState(): RouterState {
  const state = useContext(RouterStateContext);
  if (!state) throw new Error(OUTSIDE);
  return state;
}

/** Whether a router provider renders the component. */
export const useInRouterContext = (): boolean => useContext(RouterContext) !== null;
