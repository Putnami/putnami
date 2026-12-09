/**
 * The shapes the router core reads and writes: route objects, matches,
 * locations and paths. They keep the shape `@putnami/web` reads from React
 * Router today, so routes and hooks move to the core unchanged.
 */

export type Params = Record<string, string | undefined>;

export interface LoaderArgs {
  request: Request;
  params: Params;
  context?: unknown;
}

export interface Submission {
  formMethod?: string;
  formAction?: string;
  formData?: FormData;
}

export interface ShouldRevalidateArgs extends Submission {
  currentUrl: URL;
  currentParams: Params;
  nextUrl: URL;
  nextParams: Params;
  actionResult?: unknown;
  defaultShouldRevalidate: boolean;
}

export interface RouteObject {
  id?: string;
  path?: string;
  index?: boolean;
  caseSensitive?: boolean;
  children?: RouteObject[];
  loader?: (args: LoaderArgs) => unknown;
  action?: (args: LoaderArgs) => unknown;
  shouldRevalidate?: (args: ShouldRevalidateArgs) => boolean;
  lazy?: () => Promise<Partial<RouteObject>>;
  element?: unknown;
  errorElement?: unknown;
  Component?: unknown;
  ErrorBoundary?: unknown;
  handle?: unknown;
}

/** A route of a compiled table: its id is set. */
export type Route = RouteObject & { id: string };

export interface RouteMatch {
  route: Route;
  params: Params;
  pathname: string;
  pathnameBase: string;
}

export interface Path {
  pathname?: string;
  search?: string;
  hash?: string;
}

export interface Location {
  pathname: string;
  search: string;
  hash: string;
  state: unknown;
  key: string;
}
