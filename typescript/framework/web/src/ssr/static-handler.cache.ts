import type { DataRouter, RouteObject, StaticHandler, StaticHandlerContext } from 'react-router';
import { createStaticHandler, createStaticRouter } from 'react-router';

/**
 * The React Router static handlers of one application, built once per route
 * tree and basename instead of once per request.
 *
 * Building a handler converts the tree to data routes, flattens it, ranks its
 * branches and compiles every path: work that grows with the route count and
 * that a tree which does not change makes once. The application mutates its
 * tree in place while routes register, so it calls {@link invalidate} after
 * each registration; a handler is also rebuilt when the accessor returns
 * another tree than the one it was built from.
 */
export interface StaticHandlerCache {
  /**
   * The handler of `source` for `key` (the locale and the basename), built
   * from the tree `tree` returns when none is cached for that source.
   */
  handler(source: RouteObject[], key: string, tree: () => RouteObject[], basename: string | undefined): StaticHandler;
  /** Drop every handler: the route tree changed. */
  invalidate(): void;
}

export function createStaticHandlerCache(): StaticHandlerCache {
  // One entry per locale and basename: a bounded set for one application.
  const entries = new Map<string, { source: RouteObject[]; handler: StaticHandler }>();
  return {
    handler(source, key, tree, basename) {
      const entry = entries.get(key);
      if (entry && entry.source === source) return entry.handler;
      const handler = createStaticHandler(tree(), basename ? { basename } : undefined);
      entries.set(key, { source, handler });
      return handler;
    },
    invalidate() {
      entries.clear();
    },
  };
}

/**
 * The static router of each handler, its routes converted once; `null` for a
 * handler with a `lazy` route, whose routes change as they resolve.
 */
const routers = new WeakMap<StaticHandler, DataRouter | null>();

/** Whether a route of `routes`, at any depth, resolves its properties lazily. */
function hasLazyRoute(routes: readonly { lazy?: unknown; children?: readonly unknown[] }[]): boolean {
  return routes.some(
    (route) =>
      route.lazy !== undefined ||
      (route.children !== undefined && hasLazyRoute(route.children as { lazy?: unknown }[])),
  );
}

/** The context of a static router no request renders: its state is replaced per request. */
const NO_REQUEST: StaticHandlerContext = {
  basename: '/',
  location: { pathname: '/', search: '', hash: '', state: null, key: 'default' },
  matches: [],
  loaderData: {},
  actionData: null,
  errors: null,
  statusCode: 200,
  loaderHeaders: {},
  actionHeaders: {},
};

/**
 * React Router's static router of one request on `handler`.
 *
 * `createStaticRouter` converts the handler's data routes again, and builds
 * its whole router object, on every call. The routes do not change with the
 * request: they are converted once per handler, and a request's router only
 * carries what its context changes, its basename and its state, the location,
 * the matches mapped to the converted routes, and the loader, action and error
 * data, over React Router's own defaults. The state is read from `context`
 * once, when the router is made, as `createStaticRouter` reads its matches.
 *
 * A handler with a `lazy` route gets `createStaticRouter`'s router on every
 * request: a lazy route resolves on the handler's route when a request first
 * matches it, after a template would have copied it unresolved.
 */
export function requestStaticRouter(handler: StaticHandler, context: StaticHandlerContext): DataRouter {
  let template = routers.get(handler);
  if (template === undefined) {
    template = hasLazyRoute(handler.dataRoutes) ? null : createStaticRouter(handler.dataRoutes, NO_REQUEST);
    routers.set(handler, template);
  }
  if (template === null) return createStaticRouter(handler.dataRoutes, context);
  const { manifest } = template;
  const state = {
    ...template.state,
    location: context.location,
    matches: context.matches.map((match) => {
      const route = manifest[match.route.id];
      return route ? { ...match, route } : match;
    }),
    loaderData: context.loaderData,
    actionData: context.actionData,
    errors: context.errors,
  };
  return Object.create(template, {
    basename: { value: context.basename, enumerable: true },
    state: { value: state, enumerable: true },
  }) as DataRouter;
}
