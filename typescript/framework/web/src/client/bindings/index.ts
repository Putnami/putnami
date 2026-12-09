/**
 * The React bindings of the Putnami router: the provider, the outlet, links,
 * forms, fetchers, scroll restoration and the kept hooks, on the router core
 * of `src/shared/router`. They render live in the browser and static on the
 * server, and export the kept API by React Router's names.
 */
export {
  createBrowserRouter,
  createPath,
  data,
  generatePath,
  matchRoutes,
  parsePath,
  redirect,
  redirectDocument,
} from '../../shared/router';
export { type BindingRouter, RouteContext, RouterContext, RouterStateContext, useInRouterContext } from './contexts';
export { Form, useFetcher } from './form';
export {
  matchPattern,
  useHref,
  useLocation,
  useMatch,
  useNavigate,
  useNavigation,
  useParams,
  useRevalidator,
  useSearchParams,
} from './hooks';
export { Link, type LinkProps, type PrefetchBehavior, usePrefetch } from './link';
export { dispatchNavigations } from './navigation';
export { Outlet, RouterProvider, renderMatches, StaticRouterProvider } from './provider';
export { isRouteErrorResponse, useActionData, useLoaderData, useRouteError, useRouteLoaderData } from './route-data';
export { ScrollRestoration, useScrollRestoration } from './scroll';
export { createStaticRouter } from './static-router';
