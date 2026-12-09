import type { Params } from '../../shared/router.types';
import type { LoadMatches } from '../../shared/router/router';
import { data } from '../../shared/router/responses';
import { LOADER_REQUEST_HEADER, LOADER_THROWN_HEADER, ROUTE_DATA_HEADER } from '../../shared/client-redirect';
import { clientFetchTimeoutMs } from './fetch-timeout';
import { routerRedirect } from './follow-redirect';
import { routeDataPath } from './route-data-path';
import { httpStatusText } from './status-text';

type LoaderHandlerArgs = {
  request: Request;
  params: Params;
  context?: unknown;
};

/** One route's answer in the route data response: the response its own request answered. */
interface RouteDataAnswer {
  status: number;
  headers?: Record<string, string>;
  body?: string;
}

/** The loaders this module makes: the router loads their routes together, in one request. */
const routeLoaders = new WeakSet<object>();

/**
 * The router loader of route `id`, which the generated client attaches to
 * each route with a loader. A navigation or a revalidation loads every such
 * route it runs in one request (see {@link loadRouteData}); a fetcher calls
 * the loader of its route alone, which requests that route alone.
 */
export const routeLoaderHandler = (id: string) => {
  const loader = async ({ request }: LoaderHandlerArgs) => (await fetchRouteData(request, [id]))(id);
  routeLoaders.add(loader);
  return loader;
};

/**
 * Loads the routes a navigation or a revalidation runs: those whose loader is
 * a {@link routeLoaderHandler} in one request to the route data endpoint, any
 * other through its own loader.
 */
export const loadRouteData: LoadMatches = ({ request, matches, load }) => {
  const own = matches.filter((m) => routeLoaders.has(m.route.loader as object));
  const answers = own.length
    ? fetchRouteData(
        request,
        own.map((m) => m.route.id),
      )
    : undefined;
  return Promise.allSettled(
    matches.map((m) => (answers && own.includes(m) ? answers.then((answer) => answer(m.route.id)) : load(m))),
  );
};

/**
 * Requests the data of routes `ids` for `request`: the request's path with the
 * `.data` suffix (see {@link routeDataPath}), then its query string, so each loader reads the same query
 * as on a full page load, with the routes named in the loader header. The
 * request URL carries the mounted basename already. The router aborts the
 * request of a navigation another one interrupts: the fetch stops with it, so
 * a stale navigation downloads no data it drops.
 *
 * @returns A function that answers one route's loader result, or throws its error.
 */
async function fetchRouteData(request: Request, ids: string[]): Promise<(id: string) => Promise<unknown>> {
  const url = new URL(request.url);
  url.pathname = routeDataPath(url.pathname);
  url.hash = '';
  const res = await fetch(url.href, {
    headers: { Accept: 'application/json', [LOADER_REQUEST_HEADER]: ids.map(encodeURIComponent).join(',') },
    signal: AbortSignal.any([request.signal, AbortSignal.timeout(clientFetchTimeoutMs())]),
  });
  // An answer before any route, such as an app-wide middleware's redirect or
  // refusal, is every route's: as each route's own request got it before.
  const redirected = routerRedirect(res, request.url, isLoaderEndpoint);
  if (redirected) return async () => redirected;
  // A route data answer carries a route's server error as its status: its entries still answer.
  if (res.status >= 400 && !res.headers.get(ROUTE_DATA_HEADER)) {
    const error = await loaderError(res);
    return async () => {
      throw error;
    };
  }
  let answers: Record<string, RouteDataAnswer> | null = null;
  let failure: unknown;
  try {
    answers = (await res.json()) as Record<string, RouteDataAnswer>;
  } catch (error) {
    failure = error;
  }
  // An answer that is no route data, such as a proxy's page, fails every
  // route: with its status when it failed, as an answer that came before any
  // route, even when an intermediary kept the route data mark on its own body.
  if (!holdsRouteData(answers, ids, res.status)) {
    const error = res.status >= 400 ? await loaderError(res) : (failure ?? new TypeError('No route data'));
    return async () => {
      throw error;
    };
  }
  return (id) => {
    const answer = Object.hasOwn(answers, id) ? answers[id] : undefined;
    // A route the server does not load answers 404, as its missing endpoint did.
    const res = new Response(answer?.body ?? null, { status: answer?.status ?? 404, headers: answer?.headers });
    return answerRoute(res, request.url);
  };
}

/**
 * Whether a parsed answer is route data: an object, holding an entry for one
 * of the named routes at least when its status is a failure.
 */
function holdsRouteData(
  answers: Record<string, RouteDataAnswer> | null,
  ids: string[],
  status: number,
): answers is Record<string, RouteDataAnswer> {
  if (answers === null || typeof answers !== 'object' || Array.isArray(answers)) return false;
  return status < 400 || ids.some((id) => Object.hasOwn(answers, id));
}

/** One route's loader result for the response its own request answered. */
async function answerRoute(res: Response, requestUrl: string): Promise<unknown> {
  // A response the loader threw: the route error response a full page load
  // renders, with its status and body, whatever its status.
  if (res.headers.get(LOADER_THROWN_HEADER)) throw await thrownError(res);
  // A loader that redirects: resolved against the page the router navigates
  // to, not the data endpoint, as the server render does on a full page load.
  const redirected = routerRedirect(res, requestUrl, isLoaderEndpoint);
  if (redirected) return redirected;
  // A loader that failed, an `HttpException` among them, reaches the error
  // boundary with its status, as on a full page load: the not-found page for a
  // 404, the error page otherwise, never the page rendered with the error as
  // its data.
  if (res.status >= 400) throw await loaderError(res);
  return res;
}

/**
 * The route error of a loader endpoint that failed. The server answers an
 * `HttpException` with the `data` a full page load gives the boundary,
 * `{ statusCode, error, message }`, which the client keeps as it came. Any
 * other answer, such as a proxy's 502 page or an unexpected error's 500, gets
 * the status and its text from the status table: HTTP/2 answers carry none.
 * The table is the client's own (`status-text.ts`), which keeps the runtime's
 * error barrel out of the client bundles.
 */
async function loaderError(res: Response) {
  let body: unknown;
  try {
    body = await res.json();
  } catch {
    body = undefined;
  }
  if (isLoaderErrorData(body, res.status)) {
    return data(body, { status: res.status, statusText: body.error });
  }
  const statusText = httpStatusText(res.status) ?? (res.statusText || 'Error');
  return data({ statusCode: res.status, error: statusText, message: statusText }, { status: res.status, statusText });
}

/**
 * The route error response of a response the loader threw, read as React Router
 * reads a thrown `Response` on the server: its JSON body for a JSON content
 * type, its text otherwise, and nothing when the body is unreadable.
 */
async function thrownError(res: Response) {
  let body: unknown = null;
  try {
    const contentType = res.headers.get('Content-Type');
    body = contentType && /\bapplication\/json\b/.test(contentType) ? await res.json() : await res.text();
  } catch {
    // An unreadable body answers its status alone.
  }
  return data(body, { status: res.status, statusText: httpStatusText(res.status) ?? 'Error' });
}

/** Whether `body` is the error projection the server answers for `status`. */
function isLoaderErrorData(
  body: unknown,
  status: number,
): body is { statusCode: number; error: string; message: string } {
  if (typeof body !== 'object' || body === null || Array.isArray(body)) return false;
  const { statusCode, error, message, ...rest } = body as Record<string, unknown>;
  return (
    statusCode === status &&
    typeof error === 'string' &&
    error !== '' &&
    typeof message === 'string' &&
    Object.keys(rest).length === 0
  );
}

/** Whether a followed loader fetch ended on a loader JSON endpoint. */
function isLoaderEndpoint(followed: Response): boolean {
  return new URL(followed.url).pathname.endsWith('.data');
}
