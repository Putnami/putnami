/**
 * The kept client API of the router, by the names the ADR keeps: the module
 * `bench.ts` weighs as the router's client. A later router points
 * `ROUTER_CLIENT_ENTRY` at its own module that exports the same names.
 */
export {
  createBrowserRouter,
  createPath,
  data,
  generatePath,
  isRouteErrorResponse,
  type LoadMatches,
  matchRoutes,
  parsePath,
  redirect,
  redirectDocument,
} from './router';
export {
  Form,
  Link,
  Outlet,
  RouteContext,
  RouterContext,
  RouterProvider,
  RouterStateContext,
  useActionData,
  useFetcher,
  useHref,
  useInRouterContext,
  useLoaderData,
  useLocation,
  useMatch,
  useNavigate,
  useNavigation,
  useParams,
  useRevalidator,
  useRouteError,
  useRouteLoaderData,
  useScrollRestoration,
  useSearchParams,
} from './react';
