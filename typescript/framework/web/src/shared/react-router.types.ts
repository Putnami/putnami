import type { RouteObject as ReactRouterRoute, RouterState as ReactRouterState } from 'react-router';
import type { RouteObject, RouterState } from './router.types';

/*
 * The route tables and the router state cross between the framework's types
 * and React Router, which runs the routes for now, here. React Router types a
 * few fields wider than the framework (a loader may be `true` in its framework
 * mode). Each hook, `Form` and `Outlet` casts React Router's value to the
 * framework's type at its own call site.
 */

/** The framework's routes, as React Router takes them. */
export const toReactRouterRoutes = (routes: RouteObject[]): ReactRouterRoute[] => routes as ReactRouterRoute[];

/** React Router's routes, as the framework types them. */
export const fromReactRouterRoutes = (routes: ReactRouterRoute[]): RouteObject[] => routes as unknown as RouteObject[];

/** React Router's state, as the framework types it. */
export const fromReactRouterState = (state: ReactRouterState): RouterState => state as unknown as RouterState;
