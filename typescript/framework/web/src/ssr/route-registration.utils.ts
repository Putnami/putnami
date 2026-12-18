import {
  type HttpMiddleware,
  type HttpPlugin,
  HttpResponse,
  type RouteHandler,
  type RouteOptions,
} from '@putnami/application';
import type { ReactNode } from 'react';
import type { LoaderFunction, RouteObject } from '../shared/router.types';
import { ACTION_REQUEST_HEADER } from '../shared/client-redirect';
import { generatePageId, insertPageNode, notFoundCatchAll, type RouteTreeHelper } from '../shared/route-tree.utils';
import type { ActionDefinition } from './action';
import RootHtml from './default.html';
import { documentSubmissions } from './document-submission';
import { followableRedirects } from './followable-redirect';
import { actionHandler, loaderHandler, recordActionFailure, recordActionOutcome } from './handlers';
import { fromWebResponse } from './loader-exceptions';
import type { LoaderDefinition } from './loader';
import type {
  ActionModule,
  LazyActionModule,
  LazyLoaderModule,
  LazyPageModule,
  LoaderModule,
  PageModule,
} from './module.types';
import type { PageCacheOptions, PageDefinition } from './page';
import type { I18nRuntimeOptions } from './i18n/runtime';
import { pageRenderer } from './page.renderer';
import type { StaticHandlerCache } from './static-handlers';
import { crawlerPattern, isCrawler } from './crawlers';
import type { LazyPageData, MiddlewareResolver, ReactModuleCache } from './react-module-cache';
import type { ReactPluginConfig } from './react-plugin';
import type { PutnamiReactConfigExtras } from './react-ssr.config';
import { inModuleOrDefault } from './react-ssr.utils';
import {
  buildJsonResponseWithCache,
  executeLoaderWithCache,
  runAndEvict,
  wrapPageWithCache,
} from './route-cache.utils';
import { projectedLoaderErrors } from './loader-exceptions';
import type { RouteDataRegistry } from './route-data';
import { applyMiddlewareSource, type MiddlewareSource, wrapWithMiddleware } from './route-middleware.utils';
import type { RouteScripts } from './route-scripts';
import type { RouteStylesheets } from './route-stylesheets';
import type { StaticRouteMeta } from './static';
import { serving } from './i18n/negotiation';

type ReactRuntimeConfig = ReactPluginConfig & PutnamiReactConfigExtras;

/**
 * Options accepted by `ReactApplication.reactPage`. Shared with collaborators
 * (e.g. not-found registration) that register catch-all page routes.
 */
export interface ReactPageOptions {
  page: ReactNode | PageModule | LazyPageModule;
  loader?: LoaderModule | LazyLoaderModule;
  action?: ActionModule | LazyActionModule;
  statusCode?: number;
  /** A not-found page's own middleware, composed after its ancestor layouts' in place of page middleware. */
  notFoundMiddleware?: HttpMiddleware[];
  /**
   * Static render metadata, emitted by the generator when the page used
   * `.static()`. When present the HTML route is served from the
   * pre-rendered static output (SSG/ISR) instead of rendered per request.
   */
  static?: StaticRouteMeta;
}

/**
 * Find or create the catch-all node of a not-found page, registered at `route`
 * (`${notFoundRoute}*`): it sits where the client route table places it (see
 * ReactClientGenerator.addNotFound), apart from any page at the same path.
 */
export function ensureNotFoundNode(routeHelper: RouteTreeHelper<RouteObject>, route: string): RouteObject {
  const catchAll = notFoundCatchAll(route);
  const { layout, remainingPath } = routeHelper.findNearestLayout(catchAll.treeRoute);
  layout.children ||= [];
  const existing = layout.children.find((c: RouteObject) => c.id === catchAll.id && c.path === remainingPath);
  if (existing) return existing;
  const node: RouteObject = { path: remainingPath, id: catchAll.id, index: false };
  layout.children.push(node);
  return node;
}

/**
 * Find or create a page route node within the nearest layout for `route`.
 */
export function ensurePageNode(routeHelper: RouteTreeHelper<RouteObject>, route: string): RouteObject {
  const { layout, remainingPath } = routeHelper.findNearestLayout(route);
  const node = placePageNode(layout, remainingPath);
  routeHelper.recordPage(node, route);
  return node;
}

/** The page node at `remainingPath` under `layout`, created when missing. */
function placePageNode(layout: RouteObject, remainingPath: string): RouteObject {
  layout.children ||= [];
  const pageId = generatePageId(layout.id || 'root', remainingPath);
  const isIndex = remainingPath === '';

  // A not-found catch-all at the same path stays a node of its own: its id is not the one its
  // position derives.
  const existingNode = layout.children.find(
    (c: RouteObject) =>
      c.path === remainingPath &&
      !c.id?.endsWith('-layout') &&
      (c.id === undefined || c.id === generatePageId(layout.id || 'root', remainingPath)),
  );

  if (existingNode) {
    existingNode.id = pageId;
    if (isIndex) existingNode.index = true;
    return existingNode;
  }

  const pageNode: RouteObject = { path: remainingPath, id: pageId, index: isIndex };
  insertPageNode(layout.children, pageNode);
  return pageNode;
}

/**
 * Shared rendering dependencies for a ReactApplication's page renderers: the
 * runtime config plus live accessors for the route tree, basename, and
 * hydration script (read lazily so they reflect later mutations).
 */
export interface PageRenderContext {
  config: ReactRuntimeConfig;
  routes: () => RouteObject[];
  basename: () => string | undefined;
  hydrateScript: () => string;
  /** URL of the React file the hydration script imports, when React is a file of its own. */
  reactVendorScript?: () => string | undefined;
  /** The stylesheets of the application's routes, when its client bundle has any. */
  stylesheets?: () => RouteStylesheets | undefined;
  /** The client modules of the entry and of each route, when the client bundle registered them. */
  routeScripts?: () => RouteScripts | undefined;
  /** The application's locales and catalogs, when it is localized. */
  i18n?: () => I18nRuntimeOptions | undefined;
  /** The application's static handlers, invalidated when its route tree changes. */
  staticHandlers?: StaticHandlerCache;
}

/**
 * Build the SSR page renderer for a route, wrapped with server-side caching
 * when the page sets a TTL. Shared by eager pages and the lazy first-request
 * renderer. `route` keys the page cache, so a localized registration passes
 * its locale-prefixed route.
 */
export function createPageRenderer(
  ctx: PageRenderContext,
  route: string,
  cacheOpts: PageCacheOptions | undefined,
): RouteHandler {
  const crawlers = crawlerPattern(ctx.config.crawlerUserAgents);
  // A page the server caches (ttl) serves one HTML to every caller, crawlers
  // included, so it waits for every boundary; a page a shared HTTP cache
  // stores does too, through the slot CacheMiddleware sets. Otherwise only a
  // crawler request does.
  const waitForAll = cacheOpts?.ttl ? () => true : (req: Request) => isCrawler(req, crawlers);
  const baseRenderer = pageRenderer(
    ctx.routes,
    () => ctx.config.page || RootHtml,
    ctx.hydrateScript,
    ctx.config.ssrTimeout,
    ctx.basename,
    ctx.config.clientFetchTimeout,
    ctx.i18n,
    waitForAll,
    ctx.staticHandlers,
    ctx.stylesheets,
    ctx.reactVendorScript,
    ctx.routeScripts,
  );
  // A localized page renders its links and router basename for the origin it
  // is served at, so each origin caches its own HTML.
  return wrapPageWithCache(baseRenderer, route, cacheOpts, (request) => {
    const settings = ctx.i18n?.()?.settings;
    return settings && Object.keys(settings.domains).length > 0 ? serving(request, settings) : undefined;
  });
}

/**
 * Resolve lazy page data (definition + middleware + status) with LRU caching.
 * `resolveMiddleware` composes the route's ancestor-layout chain (loading lazy
 * layouts at request time, see {@link RouteMiddlewareResolver}) with the page's
 * own middleware, so a lazy `.secure()` layout is enforced on its descendants.
 */
export function resolveLazyPageData(
  cache: ReactModuleCache,
  resolveMiddleware: MiddlewareResolver,
  route: string,
  lazyPage: LazyPageModule,
  notFoundMiddleware?: HttpMiddleware[],
): Promise<LazyPageData> {
  return cache.resolveLazyPageData(route, lazyPage, resolveMiddleware, notFoundMiddleware);
}

/**
 * Create a renderer that loads a lazy page module on first request, caching the
 * resolved renderer, middleware, and status code for subsequent requests.
 * `cacheRoute` keys the page cache (see {@link createPageRenderer}).
 */
export function createLazyPageRenderer(
  ctx: PageRenderContext,
  cache: ReactModuleCache,
  resolveMiddleware: MiddlewareResolver,
  route: string,
  lazyPage: LazyPageModule,
  notFoundMiddleware?: HttpMiddleware[],
  cacheRoute = route,
  renderMiddleware?: (pageDef: PageDefinition | undefined) => Promise<HttpMiddleware[] | undefined>,
): RouteHandler {
  let cachedRenderer: RouteHandler | undefined;
  let cachedMiddleware: HttpMiddleware[] | undefined;
  let cachedStatusCode: number | undefined;

  return async (reqCtx) => {
    if (!cachedRenderer) {
      const { pageDef, middleware, statusCode } = await resolveLazyPageData(
        cache,
        resolveMiddleware,
        route,
        lazyPage,
        notFoundMiddleware,
      );
      // A render that runs its layouts' middleware around it runs the page's own alone.
      cachedMiddleware = renderMiddleware ? await renderMiddleware(pageDef) : middleware;
      cachedStatusCode = statusCode;
      cachedRenderer = createPageRenderer(ctx, cacheRoute, pageDef?.cache);
    }

    if (cachedStatusCode !== undefined) {
      reqCtx.statusCode = cachedStatusCode;
    }

    const handler = cachedMiddleware ? wrapWithMiddleware(cachedRenderer, cachedMiddleware) : cachedRenderer;
    return handler(reqCtx);
  };
}

/** Parameters for {@link registerRouteLoader}. */
interface RouteLoaderRegistration {
  registry: RouteDataRegistry;
  /** The locale prefix the loader answers under (`''` without one). */
  prefix: string;
  cache: ReactModuleCache;
  /** Original route, used to key the lazy module cache. */
  route: string;
  /** HTTP route (bracket form) of the route under its prefix: it keys the loader's server cache. */
  httpRoute: string;
  /** Route node the router loader is attached to. */
  node: RouteObject;
  loader: LoaderModule | LazyLoaderModule;
  isLazy: boolean;
  /** Module-cache key prefix (`loader` for pages, `layout-loader` for layouts). */
  cacheKeyPrefix: string;
  /**
   * The route's own middleware: its layouts' for a layout, its layouts' and
   * its own for a page, resolved at its first request (see
   * {@link RouteMiddlewareResolver}).
   */
  middleware: MiddlewareSource;
}

/**
 * Attach the router loader of a route (lazy or eager) to its route node, which
 * the server render runs, and record in the route data registry the handler
 * the route data endpoint runs for it: the loader under the route's own
 * middleware, its throws answered as a full page load renders them (see
 * {@link projectedLoaderErrors}). Shared by pages and layouts.
 */
export function registerRouteLoader(reg: RouteLoaderRegistration): void {
  const { registry, prefix, cache, route, httpRoute, node, loader, isLazy, cacheKeyPrefix, middleware } = reg;
  const served = (handler: RouteHandler): RouteHandler =>
    applyMiddlewareSource(projectedLoaderErrors(handler), middleware);
  // A layout and its index page answer one URL: the node id keeps their cached data apart.
  const owner = { route: httpRoute, id: node.id as string };

  if (isLazy) {
    const lazyLoader = loader as LazyLoaderModule;
    const loadDefinition = async () =>
      inModuleOrDefault<LoaderDefinition, LoaderModule>(
        await cache.loadModule(`${cacheKeyPrefix}:${route}`, lazyLoader),
        'loader',
      );
    node.loader = loaderHandler(async (ctx) => (await loadDefinition())?.handler(ctx)) as LoaderFunction;
    registry.set(
      prefix,
      node.id as string,
      served(async (ctx) => {
        const loaderDef = await loadDefinition();
        if (!loaderDef) return HttpResponse.json(null, { status: 200 });
        return buildJsonResponseWithCache(
          await executeLoaderWithCache(loaderDef.handler, ctx, owner, loaderDef.cache),
          ctx,
        );
      }),
    );
    return;
  }

  const loaderDef = inModuleOrDefault<LoaderDefinition, LoaderModule>(loader as LoaderModule, 'loader');
  if (loaderDef) {
    const loaderFn = loaderDef.handler;
    node.loader = loaderHandler(loaderFn) as LoaderFunction;
    registry.set(
      prefix,
      node.id as string,
      served(async (ctx) =>
        buildJsonResponseWithCache(await executeLoaderWithCache(loaderFn, ctx, owner, loaderDef.cache), ctx),
      ),
    );
  }
}

/** Parameters for {@link registerRouteAction}. */
interface RouteActionRegistration {
  httpPlugin: HttpPlugin;
  cache: ReactModuleCache;
  route: string;
  httpRoute: string;
  node: RouteObject;
  action: ActionModule | LazyActionModule;
  isLazy: boolean;
  /**
   * Layout + page middleware for the action, resolved at its first request
   * (see {@link RouteMiddlewareResolver}).
   */
  middleware: MiddlewareSource;
  routeOptions?: RouteOptions;
  /**
   * The page's renderer, built at its first use: a form posted without
   * JavaScript whose action returns data answers the page (see
   * {@link documentSubmissions}). Without it, the route answers the data.
   */
  render?: () => RouteHandler;
}

/**
 * Register the POST action endpoint for a page (lazy or eager) and attach the
 * React-Router action to its route node. Evicts the action's cache patterns
 * after a successful run (see {@link runAndEvict}).
 */
export function registerRouteAction(reg: RouteActionRegistration): void {
  const { httpPlugin, cache, route, httpRoute, node, action, isLazy, middleware, routeOptions, render } = reg;
  const postOptions: RouteOptions = { ...routeOptions, accept: ['application/json', '*/*'] };
  const served = (handler: RouteHandler): RouteHandler => {
    const endpoint = followableRedirects(applyMiddlewareSource(publishing(handler), middleware), ACTION_REQUEST_HEADER);
    return render ? documentSubmissions(endpoint, render) : endpoint;
  };

  if (isLazy) {
    const lazyAction = action as LazyActionModule;
    const lazyActionHandler: RouteHandler = async (ctx) => {
      const actionModule = await cache.loadModule(`action:${route}`, lazyAction);
      const actionDef = inModuleOrDefault<ActionDefinition, ActionModule>(actionModule, 'action');
      if (actionDef) {
        return runAndEvict(() => answerOf(() => actionDef.handler(ctx)), actionDef.evict);
      }
      return undefined;
    };
    node.action = actionHandler(lazyActionHandler);
    httpPlugin.post(httpRoute, served(lazyActionHandler), postOptions);
    return;
  }

  const actionDef = inModuleOrDefault<ActionDefinition, ActionModule>(action as ActionModule, 'action');
  if (actionDef) {
    const actionFn: RouteHandler = (ctx) => runAndEvict(() => answerOf(() => actionDef.handler(ctx)), actionDef.evict);
    node.action = actionHandler(actionFn);
    httpPlugin.post(httpRoute, served(actionFn), postOptions);
  }
}

/**
 * What an action answers for what its handler returned or threw. A web
 * `Response` answers as the `HttpResponse` it stands for, returned or thrown
 * alike (see {@link fromActionResponse}). Left a web `Response`, the route
 * middleware would serialize it as action data (`{}`).
 */
async function answerOf(run: () => unknown): Promise<unknown> {
  let result: unknown;
  try {
    result = await run();
  } catch (error) {
    throw error instanceof Response ? await fromActionResponse(error) : error;
  }
  return result instanceof Response ? fromActionResponse(result) : noContentIfEmpty(result);
}

/** The statuses the router follows as a redirect. */
const REDIRECT_STATUSES: ReadonlySet<number> = new Set([301, 302, 303, 307, 308]);

/**
 * The `HttpResponse` of a web `Response` an action returned or threw: a
 * redirect with its location, status and every other header, `Set-Cookie`
 * included, which the router follows; a JSON response as `json()` of its data,
 * with its status and headers, so it is action data as `json()` is, a form
 * posted without JavaScript included; any other response, and a JSON-labelled
 * body that does not parse, sent as `HttpResponse.from` sends a fetched
 * response, with its status and without its connection headers.
 */
async function fromActionResponse(response: Response): Promise<HttpResponse> {
  if (response.headers.has('Location') && REDIRECT_STATUSES.has(response.status)) return fromWebResponse(response);
  if (!response.body || !JSON_TYPE.test(response.headers.get('Content-Type') ?? '')) {
    return HttpResponse.from(response);
  }
  // The headers `HttpResponse.from` keeps, read from a copy without the body: the body is read here.
  const kept = HttpResponse.from(new Response(null, { status: response.status, headers: response.headers }));
  const headers = kept.getHeaderEntries().filter(([name]) => !REWRITTEN_BODY_HEADERS.has(name.toLowerCase()));
  const text = await response.text();
  let data: unknown;
  try {
    data = JSON.parse(text);
  } catch {
    const contentType = response.headers.get('Content-Type') as string;
    return new HttpResponse(text, { status: response.status, headers: [...headers, ['Content-Type', contentType]] });
  }
  return HttpResponse.json(data, { status: response.status, headers });
}

/** A JSON media type: `application/json`, or a `+json` one such as `application/problem+json`. */
const JSON_TYPE = /^\s*application\/(?:[\w.-]+\+)?json\s*(?:;|$)/i;

/** The headers that describe the body as received, which the answer writes anew. */
const REWRITTEN_BODY_HEADERS: ReadonlySet<string> = new Set([
  'content-type',
  'content-length',
  'content-encoding',
  'etag',
]);

/**
 * An action that returns nothing answers 204 No Content, on its HTTP route as
 * in the router. Left as `undefined`, the HTTP dispatcher would fall through
 * to the next match and answer 404 for an action that succeeded.
 */
function noContentIfEmpty(result: unknown): unknown {
  return result === undefined || result === null ? new HttpResponse(undefined, { status: 204 }) : result;
}

/**
 * Publishes the action outcome on the request context, and changes nothing
 * else about the response.
 *
 * The client route node is wrapped in `actionHandler`, which already
 * writes the slot — but that node only runs in the browser. A form POST, with
 * or without JavaScript, reaches this HTTP route instead, so without this
 * wrapper the slot is never written server-side and a reader of it observes no
 * submission at all.
 *
 * @param handler - The action route handler.
 * @returns The same handler, publishing the outcome on the way out.
 */
function publishing(handler: RouteHandler): RouteHandler {
  return async (ctx) => {
    try {
      const result = await handler(ctx);
      recordActionOutcome(ctx, result);
      return result;
    } catch (error) {
      recordActionFailure(ctx, error);
      throw error;
    }
  };
}
