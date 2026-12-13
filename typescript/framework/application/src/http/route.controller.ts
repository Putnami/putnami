import type { HttpRequestContext } from './http-context.type';
import type { HttpMethod } from './http-method.type';
import type { RouteHandler, RouteOptions } from './route.type';
import { requestAcceptOf } from './request-accept';
import { type HandlerResult, Router } from './router';

/** Manages per-method route trees and dispatches lookups to the appropriate router. */
export class RouteController<CONTEXT extends HttpRequestContext = HttpRequestContext> {
  protected routes?: Record<string, Router<RouteHandler<CONTEXT>>>;
  /**
   * Whether {@link find} matches a route on the request's `Accept` header;
   * `false` reads no header and matches as for `*​/*`.
   */
  contentNegotiation = true;

  /**
   * Creates a new RouteController by merging this controller's routes with another's.
   * The new controller owns its routers: a route added to it later reaches
   * neither source, and a route added to a source later does not reach it. It
   * takes this controller's {@link contentNegotiation}, since it replaces this
   * controller where a plugin merges another into itself.
   */
  merge<C extends HttpRequestContext = CONTEXT>(router: RouteController<C>): RouteController<CONTEXT> {
    const newRouteController = new RouteController<CONTEXT>();
    newRouteController.contentNegotiation = this.contentNegotiation;
    const visit = <C2 extends HttpRequestContext>(routes?: Record<string, Router<RouteHandler<C2>>>) => {
      if (routes) {
        for (const [k, router] of Object.entries(routes)) {
          newRouteController.routes ||= {};
          const routerForContext = router as unknown as Router<RouteHandler<CONTEXT>>;
          if (newRouteController.routes[k]) {
            newRouteController.routes[k] = newRouteController.routes[k].merge(routerForContext);
          } else {
            // A merge with an empty router copies the trie, so no router is shared with a source.
            newRouteController.routes[k] = routerForContext.merge(new Router());
          }
        }
      }
    };

    visit(this.routes);
    visit(router.routes);

    return newRouteController;
  }

  /** Registers a route handler for the given HTTP method and path. */
  route(method: HttpMethod, path: string, handler: RouteHandler, options?: RouteOptions) {
    this.routes ||= {} as Record<HttpMethod, Router<RouteHandler>>;
    this.routes[method] ||= new Router();
    this.routes[method].add(path, handler, options);

    return this;
  }

  /** Returns the highest-scoring handler matching the request context, or undefined if none match. */
  findFirst<FC extends CONTEXT = CONTEXT>(context: CONTEXT): HandlerResult<RouteHandler<FC>> | undefined {
    const handlers = this.find(context);

    if (handlers.length) {
      // find() returns matches ordered best-first (highest score), so index 0 is the most specific match.
      return handlers[0];
    }

    return undefined;
  }

  /** Returns all handlers matching the request context's method and path, ordered by score. */
  find<FC extends CONTEXT = CONTEXT>(context: CONTEXT): HandlerResult<RouteHandler<FC>>[] {
    const router = this.routes?.[context.method];
    if (router === undefined) return [];
    const requestAccept = requestAcceptOf(this.contentNegotiation ? context.headers.get('Accept') : null);
    // A pipeline request context gives its path with the leading slash the
    // router matches, so the router need not prefix one again.
    const pathname = (context as { __pathname?: () => string }).__pathname;
    return router.find(pathname === undefined ? context.path() : pathname.call(context), requestAccept);
  }

  /**
   * Returns all handlers of `method` matching `path`, ordered by score, for a
   * request whose `Accept` header is `accept`: {@link find} for a path the
   * caller already holds, such as the pattern of a static route Bun matched.
   */
  findPath<FC extends CONTEXT = CONTEXT>(
    method: string,
    path: string,
    accept: string | null,
  ): HandlerResult<RouteHandler<FC>>[] {
    const router = this.routes?.[method];
    if (router === undefined) return [];
    return router.find(path, requestAcceptOf(this.contentNegotiation ? accept : null));
  }

  /**
   * Return all HTTP methods that have at least one handler matching the given path.
   */
  findMethods(path: string): string[] {
    if (!this.routes) return [];
    const methods: string[] = [];
    for (const [method, router] of Object.entries(this.routes)) {
      if (router.find(path, ['*/*']).length > 0) {
        methods.push(method);
      }
    }
    return methods;
  }

  sumup(): string {
    let out = '';
    for (const [method, routes] of Object.entries(this.routes || {})) {
      out += `${method}\n\t`;
      out += JSON.stringify(routes.tree, undefined, 2);
    }

    return out;
  }
}
