import {
  answerRouteError,
  type DerivedPaths,
  type HttpRequestContext,
  HttpResponse,
  isRequestStop,
  recordRequestError,
  type RouteHandler,
} from '@putnami/application';
import { HttpException, runInContext, shouldExposeErrorStack, useLogger } from '@putnami/runtime';
import {
  ROUTE_DATA_HEADER,
  CLIENT_REDIRECT_HEADER,
  CLIENT_REDIRECT_STATUS_HEADER,
  LOADER_REQUEST_HEADER,
  LOADER_THROWN_HEADER,
} from '../shared/client-redirect';
import { matchRoutes } from '../shared/router/route-table';
import { followedRedirect, loaderErrorData } from './loader-exceptions';
import { type RequestRouting, requestStaticHandler } from './page.renderer';

/**
 * The route data endpoint: one request answers the data of every matched route
 * a client navigation or revalidation loads, in place of one request per
 * route.
 *
 * The client sends a GET to the page's path with the `.data` suffix, the root
 * page's to `<basename>/_root.data`, with its query string, and names the
 * routes it loads in {@link LOADER_REQUEST_HEADER}, each id URL-encoded and
 * separated by commas; without the header, as a prefetch link sends it, every
 * matched route with a loader answers. The
 * endpoint matches the path to the routes the page render matches, then runs
 * each named route's loader under that route's own middleware: a layout's
 * under the chain of its layouts, a page's under that chain and its own. A
 * route its middleware refuses answers that refusal, and its loader never
 * runs; every other route answers what its own loader endpoint answered.
 *
 * The answer is a JSON object keyed by route id. Each entry is the response
 * the route's own request got: its status, its headers and its body as text.
 * A route the request names that the path does not match, or that has no
 * loader on the server, has no entry. Each route's cookies go on the answer
 * itself.
 */

/** One route's answer, as its own request answered it. */
export interface RouteDataAnswer {
  status: number;
  headers?: Record<string, string>;
  body?: string;
}

/** The suffix of a route data request's path. */
export const ROUTE_DATA_SUFFIX = '.data';

/** The path of the route data request of a basename's root page: `/_root.data`, or `/docs/_root.data`. */
export const ROOT_DATA_PATH = '/_root.data';

/**
 * The data paths of the pages, as a rewrite reaches them: a rewrite that routes
 * a page path routes its data path to the data path of its target, so a page a
 * rewrite renders loads its data under the client's URL.
 */
export const ROUTE_DATA_PATHS: DerivedPaths = {
  page(path) {
    if (path.endsWith(ROOT_DATA_PATH)) return path.slice(0, -ROOT_DATA_PATH.length) || '/';
    return path.endsWith(ROUTE_DATA_SUFFIX) ? path.slice(0, -ROUTE_DATA_SUFFIX.length) : undefined;
  },
  derive(page) {
    const base = page.endsWith('/') ? page.slice(0, -1) : page;
    return base === '' ? [ROOT_DATA_PATH] : [`${base}${ROUTE_DATA_SUFFIX}`, `${base}${ROOT_DATA_PATH}`];
  },
};

/**
 * The loaders of an application's routes, by locale prefix and route id: the
 * handler of each runs the route's loader under the route's own middleware and
 * answers the response its loader endpoint answered.
 */
export class RouteDataRegistry {
  private readonly loaders = new Map<string, RouteHandler>();

  /** Records the loader handler of route `id` under locale `prefix` (`''` without one). */
  set(prefix: string, id: string, handler: RouteHandler): void {
    this.loaders.set(`${prefix}\u0000${id}`, handler);
  }

  get(prefix: string, id: string): RouteHandler | undefined {
    return this.loaders.get(`${prefix}\u0000${id}`);
  }
}

/**
 * The path of the page a route data request at `url` reads: its path without
 * the suffix. `<root>/_root.data` reads the root page `<root>/` only when
 * `<root>` is the request's basename (`''` at the site root): anywhere else,
 * `_root` is a segment of its own.
 */
function pagePath(url: string, basename: string | undefined): string {
  const { pathname } = new URL(url);
  const root = pathname.endsWith(ROOT_DATA_PATH) ? pathname.slice(0, -ROOT_DATA_PATH.length) : undefined;
  if (root !== undefined && root === (basename === '/' ? '' : (basename ?? ''))) return `${root}/`;
  return pathname.endsWith(ROUTE_DATA_SUFFIX) ? pathname.slice(0, -ROUTE_DATA_SUFFIX.length) : pathname;
}

/** The route ids a request names, or `undefined` when it names none: every matched route then answers. */
function namedRoutes(ctx: HttpRequestContext): Set<string> | undefined {
  const header = ctx.headers.get(LOADER_REQUEST_HEADER);
  if (!header || header === '1') return undefined;
  const ids = new Set<string>();
  for (const part of header.split(',')) {
    try {
      ids.add(decodeURIComponent(part.trim()));
    } catch {
      // An id that does not decode names no route.
    }
  }
  return ids;
}

/** A redirect in the form the client follows: a 204 that carries the location and status. */
function followable(response: HttpResponse): HttpResponse {
  const redirect = followedRedirect(response) as HttpResponse;
  return new HttpResponse(undefined, {
    status: 204,
    headers: [
      ...redirect.getHeaderEntries().filter(([name]) => name.toLowerCase() !== 'location'),
      [CLIENT_REDIRECT_HEADER, redirect.getHeader('Location') as string],
      [CLIENT_REDIRECT_STATUS_HEADER, String(redirect.status)],
    ],
  });
}

/** A context of its own for one route of the request: what its middleware and loader record stays its own. */
type RouteContext = HttpRequestContext & {
  __httpExceptionBody?: { exception: unknown; body: unknown; status?: number };
  __callbacks?: ((r: HttpResponse) => HttpResponse)[];
  __requestError?: unknown;
};

/**
 * What a route's own loader request answered, for the route's handler,
 * middleware included: what it returned, a redirect in the form the client
 * follows, a thrown response as it is, and an error as the dispatcher answers
 * a route's error, the application's `onError` first. The route runs on a
 * context derived from the request's, so the error body its loader's
 * projection records, its status and the callbacks its middleware adds stay
 * its own while the other routes run beside it.
 */
export async function routeAnswer(
  ctx: HttpRequestContext,
  run: RouteHandler,
  exposeErrors: boolean,
  params?: Record<string, string | undefined>,
): Promise<HttpResponse> {
  const routeCtx = Object.create(ctx) as RouteContext;
  // The callbacks a route's middleware adds answer its own response, not the request's.
  routeCtx.__callbacks = [];
  // The route reads the params of its own match of the page's path, not those of the HTTP
  // route that served the request, whose catch-all would hold the suffix.
  if (params)
    routeCtx.params = Object.fromEntries(Object.entries(params).filter(([, v]) => v !== undefined)) as Record<
      string,
      string
    >;
  let response: HttpResponse;
  try {
    // The route runs in its own context: `useContext()` reads what its middleware wrote on it.
    const outcome = await runInContext(routeCtx, run, routeCtx);
    // A handler that answers nothing leaves the request to no route: the endpoint's 404.
    response =
      outcome instanceof HttpResponse
        ? outcome
        : HttpResponse.json({ statusCode: 404, error: 'Not Found', message: 'Not Found' }, { status: 404 });
  } catch (error) {
    if (isRequestStop(error, ctx)) throw error;
    // A redirect the loader or its middleware throws is the answer it chose, as the endpoint followed it.
    response =
      error instanceof HttpResponse
        ? error
        : await runInContext(
            routeCtx,
            () => answerRouteError(routeCtx, error) ?? fallbackAnswer(routeCtx, error, exposeErrors),
          );
  }
  for (const callback of routeCtx.__callbacks ?? []) response = callback(response);
  // The request records the error of a route, as that route's own request recorded it.
  if (Object.hasOwn(routeCtx, '__requestError') && (ctx as RouteContext).__requestError === undefined)
    recordRequestError(ctx, routeCtx.__requestError);
  return followedRedirect(response) && !response.getHeader(LOADER_THROWN_HEADER) ? followable(response) : response;
}

/**
 * The dispatcher's answer to a route's error, for a context no dispatcher
 * serves: the body a loader's projection recorded, an `HttpException` of 400
 * or more its status and projection, any other error a 500 that keeps its
 * message only in development.
 */
function fallbackAnswer(routeCtx: RouteContext, error: unknown, exposeErrors: boolean): HttpResponse {
  const own = routeCtx.__httpExceptionBody;
  if (own && own.exception === error && error instanceof HttpException)
    return HttpResponse.json(own.body, { status: own.status ?? error.getStatus() });
  if (error instanceof HttpException && error.getStatus() >= 400) {
    const data = loaderErrorData(error);
    return HttpResponse.json(data, { status: data.statusCode });
  }
  useLogger().error(error);
  const body = exposeErrors
    ? {
        error: error instanceof Error ? error.message : String(error),
        stack: error instanceof Error ? error.stack : undefined,
      }
    : { error: 'Internal Server Error' };
  return HttpResponse.json(body, { status: 500 });
}

/** One route's answer for the client, and the cookies it sets. */
async function serialize(response: HttpResponse): Promise<{ answer: RouteDataAnswer; cookies: string[] }> {
  const web = response.copy().get();
  const headers: Record<string, string> = {};
  // Every header but the cookies, which go on the answer itself.
  web.headers.forEach((value, name) => {
    if (name !== 'set-cookie') headers[name] = value;
  });
  const body = web.body ? await web.text() : undefined;
  const answer: RouteDataAnswer = { status: web.status };
  if (Object.keys(headers).length) answer.headers = headers;
  if (body !== undefined && body !== '') answer.body = body;
  return { answer, cookies: web.headers.getSetCookie() };
}

/**
 * The route data endpoint of one locale prefix (`''` without one).
 *
 * @param prefix - The locale prefix the endpoint is registered under; it selects that locale's loaders.
 * @param routing - What resolves the static handler of a request, as the page render resolves it.
 * @param registry - The application's route loaders.
 */
export function routeDataEndpoint(prefix: string, routing: RequestRouting, registry: RouteDataRegistry): RouteHandler {
  const exposeErrors = shouldExposeErrorStack();
  return async (ctx) => {
    // The locale reads the routed URL, which a locale's domain rewrites to its prefix; the
    // router matches the page URL, as the page render does.
    const { handler, basename, i18nState, pageUrl } = requestStaticHandler(
      ctx,
      () => pagePath(ctx.url, undefined),
      routing,
    );
    // A locale's translated route is a copy of its route, by the id `<id>@<locale>`: the
    // client names it by either id, and its loader is its route's.
    const translated = i18nState ? `@${i18nState.locale}` : undefined;
    const matches = matchRoutes(handler.table, pagePath(pageUrl, basename), basename) ?? [];
    const named = namedRoutes(ctx);
    const loading: Promise<[string, { answer: RouteDataAnswer; cookies: string[] }]>[] = [];
    for (const { route, params } of matches) {
      const own = translated && route.id.endsWith(translated) ? route.id.slice(0, -translated.length) : route.id;
      const name = !named || named.has(route.id) ? route.id : named.has(own) ? own : undefined;
      const run = name === undefined ? undefined : registry.get(prefix, own);
      if (!run) continue;
      // Each route runs under its own middleware: one that refuses answers its refusal alone.
      loading.push(
        routeAnswer(ctx, run, exposeErrors, params)
          .then(serialize)
          .then((answered) => [name as string, answered] as [string, typeof answered]),
      );
    }
    const answers: Record<string, RouteDataAnswer> = {};
    const cookies: string[] = [];
    for (const [id, answered] of await Promise.all(loading)) {
      answers[id] = answered.answer;
      cookies.push(...answered.cookies);
    }
    // A route that failed with a server error fails the request too, for its log line and its
    // metrics; the client reads the answer as data by its mark, whatever its status.
    const failed = Math.max(0, ...Object.values(answers).map((answer) => answer.status));
    const response = HttpResponse.json(answers, {
      status: failed >= 500 ? failed : 200,
      headers: {
        [ROUTE_DATA_HEADER]: '1',
        // The routes a request names select what it answers, and the answer holds data of the
        // user it serves: no cache may keep it, whatever a route's own entry says.
        'Cache-Control': 'private, no-store',
        Vary: LOADER_REQUEST_HEADER,
      },
    });
    // Each cookie stays its own header: joined, a browser keeps the first alone.
    for (const cookie of cookies) response.pushHeader('Set-Cookie', cookie);
    return response;
  };
}

/**
 * Answers a route data request that reaches a page's own route, as one under
 * a not-found catch-all does: a request whose path ends with the suffix, with
 * the loader header or without it. Any other request reaches `handler`.
 */
export function servingRouteData(handler: RouteHandler, data: RouteHandler): RouteHandler {
  return (ctx) => (ctx.url && new URL(ctx.url).pathname.endsWith(ROUTE_DATA_SUFFIX) ? data(ctx) : handler(ctx));
}
