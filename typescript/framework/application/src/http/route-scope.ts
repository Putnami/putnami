import type { HttpMiddleware } from './http-middleware.type';
import type { HttpRequestContext, HttpRequestContextInternal } from './http-context.type';
import type { HttpResponse } from './http-response';

/**
 * What a middleware can know, at start, about a route it may run on: the
 * method the route is registered for, its path pattern and the options that
 * change what the built-in middlewares do.
 */
export interface RouteTraits {
  readonly method: string;
  readonly route: string;
  readonly minimal: boolean;
  /** `false` when the route opted out of the secure response headers. */
  readonly securityHeaders: boolean;
  readonly csrfExempt: boolean;
}

/** Whether a middleware acts on a route with these traits. */
export type ActsOnRoute = (route: RouteTraits) => boolean;

/**
 * The key a middleware carries its route predicate under. `Symbol.for` keeps
 * the declaration readable when generated routes and the root HTTP plugin
 * resolve the framework from two locations.
 */
const ACTS_ON_ROUTE = Symbol.for('putnami.http.middleware.actsOnRoute');

type ScopedMiddleware = HttpMiddleware & { [ACTS_ON_ROUTE]?: ActsOnRoute };

/**
 * Declares on `middleware` which routes it acts on, and returns the same
 * function. A request matched to a route the predicate refuses does not run
 * the middleware at all.
 *
 * The predicate must be conservative: it may answer `false` only when the
 * middleware, on every request matched to that route alone, would call
 * `next()` and return its result unchanged. A request with no matched route,
 * or with several candidate routes, runs every middleware on the pipeline.
 *
 * The server also asks the predicate about a request no route matches at a
 * path whose pattern no other pattern overlaps: a HEAD, an OPTIONS or a
 * method no route serves there, with that method, the pattern, and neither
 * `minimal`, `csrfExempt` nor the headers opt-out. A `false` must then hold
 * for that request too: Bun's route table answers it with no middleware
 * when only the security headers act on it.
 */
export function actsOnRoutes(middleware: HttpMiddleware, actsOn: ActsOnRoute): HttpMiddleware {
  (middleware as ScopedMiddleware)[ACTS_ON_ROUTE] = actsOn;
  return middleware;
}

/**
 * The key a middleware carries the predicate of the routes it fronts under:
 * the routes it serves itself, ahead of the middlewares registered after it.
 */
const FRONTS_ROUTE = Symbol.for('putnami.http.middleware.frontsRoute');

type FrontingMiddleware = HttpMiddleware & { [FRONTS_ROUTE]?: ActsOnRoute };

/**
 * Declares on `middleware` the routes it fronts, and returns the same
 * function. A request matched to such a route alone runs only the middlewares
 * ahead of `middleware`, then the route's handler: neither `middleware` nor
 * any middleware after it in the pipeline runs on it. Any other request runs
 * the full chain, where `middleware` must answer such a route's requests
 * itself, as the route would: a probe of `platform()` is answered ahead of the
 * application's middlewares whether Bun's table or the JS router serves it.
 */
export function frontsRoutes(middleware: HttpMiddleware, fronts: ActsOnRoute): HttpMiddleware {
  (middleware as FrontingMiddleware)[FRONTS_ROUTE] = fronts;
  return middleware;
}

/** Whether `middleware` fronts `route`: the middlewares from it on do not run on it. */
export function middlewareFronts(middleware: HttpMiddleware, route: RouteTraits): boolean {
  const fronts = (middleware as FrontingMiddleware)[FRONTS_ROUTE];
  return fronts !== undefined && fronts(route);
}

/** Whether `middleware` acts on `route`. A middleware that declares nothing acts on every route. */
export function middlewareActsOn(middleware: HttpMiddleware, route: RouteTraits): boolean {
  const actsOn = (middleware as ScopedMiddleware)[ACTS_ON_ROUTE];
  return actsOn === undefined || actsOn(route);
}

const PLAIN_SEGMENT = /^[A-Za-z0-9._~!$&'+,;=@-]*$/;
const PARAM_SEGMENT = /^\[[A-Za-z_$][\w$]*\]$/;

/**
 * Whether the route pattern `route` may match the request path `path`.
 * Conservative: a pattern with any syntax beyond static segments and
 * whole-segment `[param]`s may match any path.
 */
export function routeMayMatch(route: string, path: string): boolean {
  const routeSegments = route.split('/');
  const pathSegments = path.split('/');
  for (const segment of routeSegments) {
    if (!PLAIN_SEGMENT.test(segment) && !PARAM_SEGMENT.test(segment)) return true;
  }
  if (routeSegments.length !== pathSegments.length) return false;
  for (let i = 0; i < routeSegments.length; i++) {
    if (routeSegments[i] !== pathSegments[i] && !PARAM_SEGMENT.test(routeSegments[i])) return false;
  }
  return true;
}

/** A middleware chain composed once: it runs the middlewares in order, then `dispatch`. */
export type MiddlewareChain = (
  ctx: HttpRequestContext,
  dispatch: () => Promise<HttpResponse | undefined>,
) => Promise<HttpResponse | undefined>;

const DISPATCH_ONLY: MiddlewareChain = (_ctx, dispatch) => dispatch();

/** Composes `middlewares`, the first one outermost, into one chain. */
export function composeMiddlewareChain(middlewares: readonly HttpMiddleware[]): MiddlewareChain {
  if (middlewares.length === 0) return DISPATCH_ONLY;
  // Compose from the inside out. The innermost middleware receives `dispatch`
  // itself as `next`, so no terminal `() => dispatch()` closure is allocated
  // per request.
  const innermost = middlewares[middlewares.length - 1];
  let chain: MiddlewareChain = (ctx, dispatch) => innermost(ctx, dispatch);
  for (let i = middlewares.length - 2; i >= 0; i--) {
    const mw = middlewares[i];
    const next = chain;
    chain = (ctx, dispatch) => mw(ctx, () => next(ctx, dispatch));
  }
  return chain;
}

const MINIMAL = 1;
const NO_SECURITY_HEADERS = 2;
const CSRF_EXEMPT = 4;
const TRAIT_VARIANTS = 8;

/**
 * The middleware chains of one server: the full chain, and for each matched
 * route the chain of only the middlewares that act on it, composed the first
 * time a request reaches that route.
 */
export class RouteChains {
  readonly full: MiddlewareChain;
  /** Chains by method, then route pattern, then option bits. */
  private readonly routes = new Map<string, Map<string, (MiddlewareChain | undefined)[]>>();

  constructor(private readonly middlewares: readonly HttpMiddleware[]) {
    this.full = composeMiddlewareChain(middlewares);
  }

  /**
   * The chain a request runs. A request matched to exactly one route runs
   * that route's chain; any other request, unmatched or with several
   * candidates, runs the full chain.
   */
  select(ctx: HttpRequestContext): MiddlewareChain {
    const matched = (ctx as HttpRequestContextInternal).__matchedHandlers;
    if (matched === undefined || matched.length !== 1) return this.full;
    const handler = matched[0];
    const bits =
      (handler.minimal === true ? MINIMAL : 0) |
      (handler.securityHeaders === false ? NO_SECURITY_HEADERS : 0) |
      (handler.csrfExempt === true ? CSRF_EXEMPT : 0);
    let byRoute = this.routes.get(ctx.method);
    if (byRoute === undefined) {
      byRoute = new Map();
      this.routes.set(ctx.method, byRoute);
    }
    let variants = byRoute.get(handler.route);
    if (variants === undefined) {
      variants = new Array(TRAIT_VARIANTS);
      byRoute.set(handler.route, variants);
    }
    let chain = variants[bits];
    if (chain === undefined) {
      chain = composeMiddlewareChain(this.middlewaresFor(traitsOf(ctx.method, handler.route, bits)));
      variants[bits] = chain;
    }
    return chain;
  }

  /**
   * The middlewares, in order, that act on a route with these traits: up to
   * the first one that fronts the route, which serves it ahead of the others.
   */
  middlewaresFor(route: RouteTraits): HttpMiddleware[] {
    const acting: HttpMiddleware[] = [];
    for (const mw of this.middlewares) {
      if (middlewareFronts(mw, route)) break;
      if (middlewareActsOn(mw, route)) acting.push(mw);
    }
    return acting;
  }
}

function traitsOf(method: string, route: string, bits: number): RouteTraits {
  return {
    method,
    route,
    minimal: (bits & MINIMAL) !== 0,
    securityHeaders: (bits & NO_SECURITY_HEADERS) === 0,
    csrfExempt: (bits & CSRF_EXEMPT) !== 0,
  };
}
