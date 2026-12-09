/**
 * The router core of `@putnami/web`: the route table, paths, histories, the
 * browser router and the server's match-and-load. It holds no React.
 */
export {
  createBrowserHistory,
  createKey,
  createMemoryHistory,
  type MemoryHistory,
  type RouterHistory,
} from './history';
export { deserializeErrors, type HydrationData, serializeErrors } from './hydration';
export {
  createPath,
  createSearchParams,
  generatePath,
  joinBasename,
  parsePath,
  resolveTo,
  routePathnames,
  type SearchParamsInit,
  searchParamsOf,
} from './paths';
export {
  DataWithResponseInit,
  data,
  ErrorResponse,
  isRedirectResponse,
  isRouteErrorResponse,
  RELOAD_DOCUMENT_HEADER,
  redirect,
  redirectDocument,
} from './responses';
export { createRouteTable, matchPath, matchRoutes, type RouteTable, rendersPage } from './route-table';
export {
  createBrowserRouter,
  createRouter,
  type Fetcher,
  type NavigateOptions,
  type Navigation,
  type Router,
  type RouterInit,
  type RouterState,
} from './router';
export {
  createStaticHandler,
  hydrationPayload,
  type StaticContext,
  type StaticHandler,
  staticHref,
} from './static-handler';
export type * from './types';
