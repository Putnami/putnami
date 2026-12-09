import React, { useCallback, useContext, useEffect, useSyncExternalStore } from 'react';
import { isRouteErrorResponse } from '../../shared/router/responses';
import type { RouterState } from '../../shared/router/router';
import type { Location, RouteMatch } from '../../shared/router/types';
import {
  type BindingRouter,
  RouteContext,
  type RouteContextValue,
  RouterContext,
  RouterStateContext,
} from './contexts';

/**
 * The provider of the Putnami router and its outlet: it renders the matched
 * routes nested, each in its parent's outlet, with an error boundary on every
 * route that declares one and on the root, as React Router renders them.
 */

interface BoundaryProps {
  location: Location;
  revalidation: RouterState['revalidation'];
  /** The error the router holds for the route, from a loader, an action or the server. */
  error: unknown;
  fallback: React.ReactNode;
  route: RouteContextValue;
  children: React.ReactNode;
}

interface BoundaryState {
  error: unknown;
  location: Location;
  revalidation: RouterState['revalidation'];
}

/**
 * Shows the route's error element for the error the router holds, or for one
 * its element throws while it renders. A new location, or a revalidation that
 * ends, clears a caught error, as React Router's boundary does.
 */
class RouteErrorBoundary extends React.Component<BoundaryProps, BoundaryState> {
  override state: BoundaryState = {
    error: this.props.error,
    location: this.props.location,
    revalidation: this.props.revalidation,
  };

  static getDerivedStateFromError(error: unknown): Partial<BoundaryState> {
    return { error };
  }

  static getDerivedStateFromProps(props: BoundaryProps, state: BoundaryState): BoundaryState {
    if (props.location !== state.location || (state.revalidation !== 'idle' && props.revalidation === 'idle')) {
      return { error: props.error, location: props.location, revalidation: props.revalidation };
    }
    return {
      error: props.error !== undefined ? props.error : state.error,
      location: state.location,
      revalidation: props.revalidation,
    };
  }

  override render(): React.ReactNode {
    return this.state.error === undefined ? (
      this.props.children
    ) : (
      <RouteContext.Provider value={{ ...this.props.route, error: this.state.error }}>
        {this.props.fallback}
      </RouteContext.Provider>
    );
  }
}

/** The error element of the root when the application declares none, as React Router's production build writes it. */
function DefaultError(): React.ReactNode {
  const error = useContext(RouteContext).error;
  const message = isRouteErrorResponse(error)
    ? `${error.status} ${error.statusText}`
    : error instanceof Error
      ? error.message
      : JSON.stringify(error);
  return (
    <>
      <h2>Unexpected Application Error!</h2>
      <h3 style={{ fontStyle: 'italic' }}>{message}</h3>
    </>
  );
}

function errorElementOf(match: RouteMatch, root: boolean): React.ReactNode {
  const { ErrorBoundary, errorElement } = match.route;
  if (ErrorBoundary) return React.createElement(ErrorBoundary as React.ComponentType);
  if (errorElement) return errorElement as React.ReactNode;
  return root ? <DefaultError /> : undefined;
}

function elementOf(match: RouteMatch): React.ReactNode {
  const { Component, element } = match.route;
  if (Component) return React.createElement(Component as React.ComponentType);
  return element ? (element as React.ReactNode) : <Outlet />;
}

/**
 * Renders the matches from the deepest up, each inside its parent's outlet.
 * An error stops the tree at the route whose boundary renders it; before the
 * first load completes, at the first route whose data is missing, which
 * renders nothing.
 */
export function renderMatches(state: RouterState): React.ReactNode {
  const { matches, errors, loaderData, location, revalidation } = state;
  let last = matches.length - 1;
  if (errors) {
    const at = matches.findIndex((m) => errors[m.route.id] !== undefined);
    if (at >= 0) last = at;
  }
  let waiting = -1;
  if (!state.initialized) {
    waiting = matches.findIndex(
      (m, i) => i <= last && m.route.loader && !(m.route.id in loaderData) && errors?.[m.route.id] === undefined,
    );
    if (waiting >= 0) last = waiting;
  }
  let outlet: React.ReactNode = null;
  for (let i = last; i >= 0; i--) {
    const match = matches[i] as RouteMatch;
    const error = errors?.[match.route.id];
    const fallback = errorElementOf(match, i === 0);
    const route: RouteContextValue = { match, matches: matches.slice(0, i + 1), outlet };
    const children = i === waiting ? null : error !== undefined ? null : elementOf(match);
    let node: React.ReactNode = <RouteContext.Provider value={route}>{children}</RouteContext.Provider>;
    if (fallback !== undefined || error !== undefined) {
      node = (
        <RouteErrorBoundary
          location={location}
          revalidation={revalidation}
          error={error}
          fallback={fallback ?? <DefaultError />}
          route={route}
        >
          {node}
        </RouteErrorBoundary>
      );
    }
    outlet = node;
  }
  return outlet;
}

const initialized = new WeakSet<BindingRouter>();

/** The location each router first rendered with its data already loaded, as after hydration; null once taken. */
const hydratedLocations = new WeakMap<BindingRouter, Location | null>();

/**
 * Whether `location` is the one `router` first rendered with its data already
 * loaded, the first time it is asked: the page the server rendered, whose
 * scroll stays the reader's, as React Router leaves it.
 */
export function takeHydratedLocation(router: BindingRouter, location: Location): boolean {
  if (hydratedLocations.get(router) !== location) return false;
  hydratedLocations.set(router, null);
  return true;
}

/**
 * Renders the browser router: its state through `useSyncExternalStore`, so
 * every navigation, load and fetcher re-renders the routes. Once mounted, it
 * initializes the router, which listens to back and forward steps.
 */
export function RouterProvider({ router }: { router: BindingRouter }): React.ReactNode {
  const subscribe = useCallback(
    (onChange: () => void) => {
      const unsubscribe = router.subscribe(onChange);
      return () => void unsubscribe();
    },
    [router],
  );
  const state = useSyncExternalStore(
    subscribe,
    () => router.state,
    () => router.state,
  );
  if (!hydratedLocations.has(router)) hydratedLocations.set(router, state.initialized ? state.location : null);
  useEffect(() => {
    if (initialized.has(router)) return;
    initialized.add(router);
    router.initialize();
  }, [router]);
  return (
    <RouterContext.Provider value={router}>
      <RouterStateContext.Provider value={state}>{renderMatches(state)}</RouterStateContext.Provider>
    </RouterContext.Provider>
  );
}

/** Renders the static router of one server render, which `createStaticRouter` makes from the handler's context. */
export function StaticRouterProvider({ router }: { router: BindingRouter }): React.ReactNode {
  return (
    <RouterContext.Provider value={router}>
      <RouterStateContext.Provider value={router.state}>{renderMatches(router.state)}</RouterStateContext.Provider>
    </RouterContext.Provider>
  );
}

/** Renders the child route of a layout. */
export function Outlet(): React.ReactNode {
  return useContext(RouteContext).outlet;
}
