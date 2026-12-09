/**
 * The shapes the router core reads and writes. A route, a location, a path and
 * the params are the public router types of `@putnami/web`: one route type
 * serves the generated route table, the core and the API. The core adds what
 * only it reads: a compiled route, whose id is set, its match, and the
 * submission a step carries.
 */
import type {
  LoaderFunctionArgs,
  Location,
  Params,
  Path,
  RouteObject,
  ShouldRevalidateFunctionArgs,
} from '../router.types';

export type { Location, Params, Path, RouteObject };

/** What a route's loader or action receives. */
export type LoaderArgs = LoaderFunctionArgs;

/** What a route's `shouldRevalidate` receives. */
export type ShouldRevalidateArgs = ShouldRevalidateFunctionArgs;

export interface Submission {
  formMethod?: string;
  formAction?: string;
  formData?: FormData;
}

/** A route of a compiled table: its id is set. */
export type Route = RouteObject & { id: string };

/** A route a location matched, in a compiled table. */
export interface RouteMatch {
  route: Route;
  params: Params;
  pathname: string;
  pathnameBase: string;
}
