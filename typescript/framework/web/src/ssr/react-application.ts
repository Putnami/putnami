import {
  CsrfMiddleware,
  type HttpMethod,
  HttpPlugin,
  PutnamiConfig,
  type HttpMiddleware,
  type RouteHandler,
  type RouteOptions,
  SecurityHeadersMiddleware,
  servedByFetch,
} from '@putnami/application';
import { useConfig } from '@putnami/runtime';
import { joinPath } from '@putnami/utils';
import React, { type ReactNode } from 'react';
import type { RouteObject } from '../shared/router.types';
import {
  isLocalizedPath,
  type LocaleSettings,
  localePrefix,
  localizePath,
  parseLocaleSettings,
  translatePath,
} from '../shared/i18n/locale';
import type { LocaleMessages } from '../shared/i18n/messages';
import { createPageElement } from '../shared/page-element';
import { RouteTreeHelper, withoutRouteGroups } from '../shared/route-tree.utils';
import { matchRoutes, parseSegments, type Segment } from '../shared/router/route-table';
import type { RouteMatch } from '../shared/router/types';
import type { I18nRuntimeOptions } from './i18n/runtime';
import {
  excludedRouteRedirect,
  localeDomainRewrite,
  movedTo,
  negotiatingEntry,
  recordingChoice,
  servingOnDomain,
} from './i18n/negotiation';
import { SITEMAP_FILE, sitemapHandler } from './i18n/sitemap';
import type {
  ErrorModule,
  LayoutModule,
  LazyErrorModule,
  LazyLayoutModule,
  LazyLoaderModule,
  LazyNotFoundModule,
  LazyPageModule,
  LoaderModule,
  NotFoundModule,
  PageModule,
} from './module.types';
import type { PageDefinition } from './page';
import { ReactErrorRegistry } from './react-error-registry';
import { type MiddlewareResolver, ReactModuleCache } from './react-module-cache';
import type { ReactPluginConfig } from './react-plugin';
import { ReactScriptRegistry } from './react-script-registry';
import { ReactStaticServer } from './react-static-server';
import { PutnamiReactConfig, type PutnamiReactConfigExtras } from './react-ssr.config';
import { RouteMiddlewareResolver } from './route-middleware-resolver';
import { applyMiddlewareSource, type MiddlewareSource, wrapWithMiddleware } from './route-middleware.utils';
import { requestStaticHandler } from './page.renderer';
import { compressingPage } from './html-compression';
import { type StaticEtagSource, withStaticEtag } from './static-etag';
import { resolveLayoutOrDefinition, resolvePageComponent, resolvePageOrDefinition } from './route-module.utils';
import {
  createLazyPageRenderer,
  createPageRenderer,
  ensureNotFoundNode,
  ensurePageNode,
  type PageRenderContext,
  type ReactPageOptions,
  resolveLazyPageData,
  registerRouteAction,
  registerRouteLoader,
} from './route-registration.utils';
import type { StaticPathParams } from './static';
import { createStaticHandlerCache } from './static-handlers';
import {
  ROOT_DATA_PATH,
  ROUTE_DATA_PATHS,
  ROUTE_DATA_SUFFIX,
  RouteDataRegistry,
  routeDataEndpoint,
  servingRouteData,
} from './route-data';

/**
 * The HTTP plugin of a React application. Pages, their loaders and actions
 * stay on the server's fetch path, out of Bun's routes table.
 */
class PageHttpPlugin extends HttpPlugin {
  override route(method: HttpMethod, path: string, handler: RouteHandler, options?: RouteOptions): this {
    return super.route(method, path, servedByFetch(handler), options);
  }
}

/**
 * ReactApplication manages React routing configuration with SSR support.
 *
 * Uses an internal HttpPlugin to handle HTTP routes for pages, loaders, and
 * actions. Page and layout assembly lives here; error/not-found registration,
 * static (SSG/ISR) serving, and script endpoints are delegated to focused
 * collaborators ({@link ReactErrorRegistry}, {@link ReactStaticServer},
 * {@link ReactScriptRegistry}).
 */
export class ReactApplication {
  private readonly reactRouter: RouteObject[] = [{ path: '/' }];
  private readonly routeHelper: RouteTreeHelper<RouteObject>;
  /** The route each layout node registered with, which keys its middleware. */
  private readonly layoutRoutes = new WeakMap<RouteObject, string>();
  /** The route each layout registered with, by its node's id. */
  private readonly layoutRoutesById = new Map<string, string>();
  /** The page nodes this application registered: see {@link byRenderedLayouts}. */
  private readonly pageNodes = new Set<RouteObject>();
  /** {@link pageNodes} by id, read again once the tree changes: a layout registered later renames its pages. */
  private pagesById: Map<string, RouteObject> | undefined;
  /** The handler that serves each page node, by locale prefix, with its status: see {@link byRenderedLayouts}. */
  private readonly pageHandlers = new Map<RouteObject, Map<string, { serve: RouteHandler; status: () => number }>>();
  /** The 308 to its translated path that each translated page answers its untranslated one with, by locale prefix. */
  private readonly translatedMoves = new Map<RouteObject, Map<string, RouteHandler>>();
  private readonly middlewareResolver: RouteMiddlewareResolver;
  private readonly cache: ReactModuleCache;
  private _basename?: string;
  private readonly scripts: ReactScriptRegistry;
  private readonly statics: ReactStaticServer;
  private readonly errors: ReactErrorRegistry;
  private _i18n?: I18nRuntimeOptions;
  /**
   * The router's static handlers of the page renderers, built once per
   * route tree: every method that changes the tree invalidates them.
   */
  private readonly staticHandlers = createStaticHandlerCache();
  /** The loaders the route data endpoint runs, by locale prefix and route id. */
  private readonly routeData = new RouteDataRegistry();
  /** The route data endpoint of each locale prefix, built once. */
  private readonly routeDataEndpoints = new Map<string, RouteHandler>();
  /** Whether every route carries the boundaries its layouts declare, since the tree last changed. */
  private boundariesPlaced = true;

  constructor(
    private config: ReactPluginConfig & PutnamiReactConfigExtras = {
      ...useConfig(PutnamiConfig),
      ...useConfig(PutnamiReactConfig),
    },
    private httpPlugin: HttpPlugin = new PageHttpPlugin(),
    routeHelper?: RouteTreeHelper<RouteObject>,
  ) {
    this.cache = new ReactModuleCache(this.config.moduleCacheSize);
    // A route's middleware is that of the layouts the route tree places it
    // under: a page of a route group runs its group layout's, and a page of a
    // group without a layout the outer layout's it renders inside.
    this.middlewareResolver = new RouteMiddlewareResolver(this.cache, (route) =>
      this.routeHelper.layoutChain(route).flatMap((node) => {
        const layoutRoute = this.layoutRoutes.get(node);
        return layoutRoute === undefined ? [] : [layoutRoute];
      }),
    );
    // A node created on the path to a deeper layout (`w` for `/w/:workspace`)
    // nests the routes below it like a layout, as the client route tree does,
    // so a page under that layout renders inside it and runs its loader.
    const pathNodes = new WeakSet<RouteObject>();
    this.routeHelper =
      routeHelper ??
      new RouteTreeHelper<RouteObject>(this.reactRouter[0], {
        isLayout: (node) => node.id?.endsWith('-layout') === true || pathNodes.has(node),
        createLayoutNode: (path, id) => {
          const node: RouteObject = { path, id };
          pathNodes.add(node);
          return node;
        },
      });
    this.scripts = new ReactScriptRegistry(this.httpPlugin, this.config, () => this._i18n?.settings.locales ?? []);
    this.statics = new ReactStaticServer(
      this.config,
      () => this.renderedRoutes(),
      () => this._basename,
      () => this.scripts.islandsScript,
      () => this._i18n,
      () => this.scripts.stylesheets,
      this.staticHandlers,
      () => this.scripts.reactVendorScript,
    );
    this.errors = new ReactErrorRegistry(
      this.cache,
      (route) => this.findNearestLayout(route),
      (route, options) => {
        this.addPage(route, options, ensureNotFoundNode(this.routeHelper, route));
      },
    );

    // Secure-by-default: the framework ships a full CSRF token
    // round-trip (SSR provides the `_csrf` cookie token to <CsrfInput />, the
    // client action handler echoes it as X-CSRF-Token), so the server must
    // actually validate it. CsrfMiddleware issues the double-submit `_csrf`
    // cookie on safe methods, publishes the effective token on the request
    // context for the page renderer (first-visit no-JS forms), and rejects
    // action() POSTs whose header/form-field token doesn't match the cookie
    // (403). Routes registered with `csrfExempt` (e.g. api() routes) are
    // skipped. Prepended BEFORE SecurityHeadersMiddleware (whose prepend below
    // then lands outermost) so CSRF rejections still get the security headers.
    // When this plugin is merged into an HttpPlugin that already configures
    // CSRF, HttpPlugin keeps that single configured instance (and its options).
    // Opt out with `react({ csrf: false })` (or `putnami.react.csrf`).
    if (this.config.csrf !== false && typeof this.httpPlugin.prepend === 'function') {
      this.httpPlugin.prepend(CsrfMiddleware());
    }
    // A rewrite to a page rewrites the page's data path too: its data loads under the client's URL.
    if (typeof this.httpPlugin.rewriteDerivedPaths === 'function')
      this.httpPlugin.rewriteDerivedPaths(ROUTE_DATA_PATHS);

    // Secure-by-default: SSR ships inline hydration <script> blocks, so XSS
    // defense-in-depth (CSP + nosniff + Referrer-Policy) must be ON by default.
    // SecurityHeadersMiddleware weaves the per-request hydration nonce (published
    // on the request context as CSP_NONCE_CONTEXT_KEY by page.renderer) into the
    // CSP script-src after the handler runs, so the framework's own inline
    // scripts are permitted under a strict, nonce-based policy. Opt out with
    // `react({ securityHeaders: false })` (or `putnami.react.securityHeaders`).
    // The middleware is idempotent (it never clobbers headers an inner handler
    // already set unless forced), so stacking another securityHeaders() plugin
    // is safe. Guarded for the partial HttpPlugin test doubles that omit prepend.
    // `react({ securityHeaders: { contentSecurityPolicy } })` hands its options
    // to the server's own security headers instead, which a merge carries to
    // the root HttpPlugin: one middleware sets every header, so the options of
    // http() win header by header and a header set to `false` stays omitted.
    const headers = this.config.securityHeaders;
    if (typeof headers === 'object' && headers !== null && typeof this.httpPlugin.useSecurityHeaders === 'function') {
      this.httpPlugin.useSecurityHeaders(headers);
    } else if (headers !== false && typeof this.httpPlugin.prepend === 'function') {
      this.httpPlugin.prepend(SecurityHeadersMiddleware());
    }
  }

  /**
   * Set the basename for this ReactApplication.
   * Used by ReactPlugin to apply module-level path at warmup time.
   * Updates the router's root path for correct SSR URL matching.
   */
  setBasename(basename: string): void {
    if (this._i18n && basename !== '' && basename !== '/') {
      throw new Error(
        `@putnami/web i18n serves an application mounted at the site root; this one is mounted at '${basename}'`,
      );
    }
    this._basename = basename;
    // Update the root route path so the server render matches prefixed URLs
    if (this.reactRouter[0]) {
      this.reactRouter[0].path = basename;
    }
    this.treeChanged();
  }

  /**
   * Get the basename, if set.
   */
  getBasename(): string | undefined {
    return this._basename;
  }

  /**
   * Localize the application: every page, loader and action outside
   * `settings.exclude` is served once per locale, the default locale
   * unprefixed and every other one under `/<locale>`. A locale with a domain
   * is served at the root of that domain too. Called by the generated module
   * before any route, with the catalogs of the non-default locales, when the
   * project configures `i18n`: that configuration also keeps the locale code
   * in the client build, which drops it otherwise, so an application localized
   * by calling this method itself still configures `i18n`.
   */
  i18n(options: { settings: unknown; messages?: Readonly<Record<string, LocaleMessages>> }) {
    if (this.reactRouter[0]?.children?.length || this.reactRouter[0]?.element) {
      throw new Error('ReactApplication.i18n() must be called before any route is registered');
    }
    this._i18n = { settings: parseLocaleSettings(options.settings), messages: options.messages ?? {} };
    this.httpPlugin.get(
      '/sitemap.xml',
      sitemapHandler(joinPath(this.statics.getPublicOutputDir(), SITEMAP_FILE)),
      this.routeOptions(),
    );
    if (Object.keys(this._i18n.settings.domains).length > 0) {
      this.httpPlugin.rewrite(localeDomainRewrite(this._i18n.settings));
    }
    return this;
  }

  /** The locale settings of a localized application; only called once i18n is set. */
  private i18nSettings(): LocaleSettings {
    if (!this._i18n) throw new Error('ReactApplication i18n settings read before i18n()');
    return this._i18n.settings;
  }

  /** The locales and catalogs of a localized application. */
  getI18n(): I18nRuntimeOptions | undefined {
    return this._i18n;
  }

  /**
   * The pathnames a locale-free pathname is served under: itself, then one per
   * other locale when the path is localized.
   */
  localizedPathnames(pathname: string): string[] {
    const i18n = this._i18n;
    if (!i18n || !isLocalizedPath(i18n.settings, pathname)) return [pathname];
    return i18n.settings.locales.map((locale) => localizePath(i18n.settings, pathname, locale));
  }

  /** The locale prefixes a route is registered under (`''` for the default locale). */
  private localePrefixes(route: string): string[] {
    const i18n = this._i18n;
    if (!i18n || !isLocalizedPath(i18n.settings, route)) return [''];
    return i18n.settings.locales.map((locale) => localePrefix(i18n.settings, locale));
  }

  /**
   * The locales a page is registered under: each one's prefix and the route as
   * that locale names it, translated when `i18n.paths` translates it.
   */
  private localizedPages(route: string): { prefix: string; route: string }[] {
    const i18n = this._i18n;
    if (!i18n || !isLocalizedPath(i18n.settings, route)) return [{ prefix: '', route }];
    return i18n.settings.locales.map((locale) => ({
      prefix: localePrefix(i18n.settings, locale),
      route: translatePath(i18n.settings, route, locale),
    }));
  }

  /** The locale prefixes under which an excluded route redirects to its one URL. */
  private excludedPrefixes(route: string): string[] {
    const i18n = this._i18n;
    if (!i18n || isLocalizedPath(i18n.settings, route)) return [];
    return i18n.settings.locales
      .filter((l) => l !== i18n.settings.defaultLocale)
      .map((l) => localePrefix(i18n.settings, l));
  }

  /**
   * Get the internal HttpPlugin for merging routes.
   */
  getHttpPlugin(): HttpPlugin {
    return this.httpPlugin;
  }

  private renderContext(): PageRenderContext {
    return {
      config: this.config,
      routes: () => this.renderedRoutes(),
      basename: () => this._basename,
      hydrateScript: () => this.scripts.hydrateScript || '/hydrate.main.js',
      reactVendorScript: () => this.scripts.reactVendorScript,
      stylesheets: () => this.scripts.stylesheets,
      routeScripts: () => this.scripts.routeScripts,
      i18n: () => this._i18n,
      staticHandlers: this.staticHandlers,
    };
  }

  private routeOptions(options: RouteOptions = {}): RouteOptions {
    let opts = options;
    if (this.config.securityHeaders === false) {
      opts = { ...opts, securityHeaders: false };
    }
    if (this.config.csrf === false) {
      // The opt-out must survive merging into a root HttpPlugin where another
      // module (or the server options) wires CsrfMiddleware: mark this app's
      // routes exempt so any CSRF middleware skips them.
      opts = { ...opts, csrfExempt: true };
    }
    return opts;
  }

  /**
   * Register a page-serving GET handler with the standard HTML route options.
   *
   * Every page route (eager, lazy, and static) is served with the same option
   * shape — base {@link routeOptions} plus an HTML-first `accept` and the
   * resolved `statusCode`. Centralizing it here keeps that route-assembly
   * invariant in one place; behavior is identical to inlining the options.
   */
  private registerPageGet(httpRoute: string, handler: RouteHandler, statusCode: number, prefix: string): void {
    // Every page records a locale link's choice; the unprefixed root is the one
    // URL that negotiates the reader's locale.
    const settings = this._i18n?.settings;
    // A route data request that no page's own data route takes, such as one
    // under a not-found catch-all, reaches the page route: it answers the data.
    let served = servingRouteData(handler, this.routeDataEndpoint(prefix));
    if (settings && settings.locales.length > 1) {
      served = recordingChoice(httpRoute === '/' ? negotiatingEntry(served, settings) : served, settings);
    }
    // A locale with a domain is served there: its prefix on the site moves to it.
    if (settings && Object.keys(settings.domains).length > 0) served = servingOnDomain(served, settings);
    // Outermost: the page's ETag and its cache see the document as rendered.
    // A pre-rendered page is compressed once per document, any other per request.
    if (this.config.compression !== false) served = compressingPage(served);
    this.httpPlugin.get(httpRoute, served, {
      ...this.routeOptions(),
      accept: ['text/html', '*/*'],
      statusCode,
    });
  }

  /** The route data endpoint of locale `prefix` (`''` without one): see {@link routeDataEndpoint}. */
  private routeDataEndpoint(prefix: string): RouteHandler {
    let endpoint = this.routeDataEndpoints.get(prefix);
    if (!endpoint) {
      endpoint = routeDataEndpoint(prefix, this.renderContext(), this.routeData);
      this.routeDataEndpoints.set(prefix, endpoint);
    }
    return endpoint;
  }

  /**
   * Adds a layout component to the specified route.
   *
   * @param route - The route path (e.g., '/dashboard'). A `(group)` segment
   *   names a route group: its layout nests inside the layouts above it, wraps
   *   the pages registered under the same group only, and adds no URL segment.
   * @param options - Layout module (lazy or eager) and optional loader module
   * @returns The ReactApplication instance for chaining
   */
  reactLayout(
    route: string,
    options: { layout: LayoutModule | LazyLayoutModule; loader?: LoaderModule | LazyLoaderModule },
  ) {
    // `route` keeps its route groups: it places the layout in the route tree
    // and keys its middleware, so a group's layout secures its group only.
    const urlRoute = withoutRouteGroups(route);
    const node = this.ensureLayoutRoute(route);
    this.layoutRoutes.set(node, route);
    node.id ||= 'root-layout';
    if (!node.id.endsWith('-layout')) {
      node.id += '-layout';
    }
    this.layoutRoutesById.set(node.id, route);
    const isLazyLayout = typeof options.layout === 'function';
    const isLazyLoader = typeof options.loader === 'function';

    if (isLazyLayout) {
      // Lazy layout: create a lazy React component that loads on first render.
      //
      // A lazy layout's `.secure()`/middleware cannot be known until its module
      // loads. Registering it with the middleware resolver lets descendant
      // handlers resolve — and enforce — that security at request time, closing
      // the fail-open where a child page/loader/action under a lazy secured
      // layout could otherwise ship with no server-side enforcement. The SSR
      // generator still imports layouts eagerly; this branch covers hand-written
      // lazy layouts.
      const lazyLayout = options.layout as LazyLayoutModule;
      this.middlewareResolver.registerLazyLayout(route, lazyLayout);
      const LazyLayoutComponent = React.lazy(async () => {
        const layoutModule = await this.cache.loadModule(`layout:${route}`, lazyLayout);
        const { element } = resolveLayoutOrDefinition(layoutModule);
        return { default: () => element };
      });
      node.element = React.createElement(React.Suspense, { fallback: null }, React.createElement(LazyLayoutComponent));
    } else {
      // Eager layout: the generator uses this path, so its middleware is known
      // before any request reaches a route below it.
      const { element: layoutElement, layoutDef } = resolveLayoutOrDefinition(options.layout as LayoutModule);
      if (layoutElement) {
        node.element = layoutElement;
      }
      if (layoutDef?.middleware) {
        this.middlewareResolver.registerEagerLayout(route, layoutDef.middleware);
      }
    }

    if (options.loader) {
      // The ancestor chain resolves at the first request, after every layout
      // registered, so an ancestor that registers later still secures it.
      const middleware: MiddlewareSource = () => this.middlewareResolver.resolveLayoutMiddleware(route);
      for (const prefix of this.localePrefixes(urlRoute)) {
        registerRouteLoader({
          registry: this.routeData,
          prefix,
          cache: this.cache,
          route,
          // It keys the loader's server cache: the URL, which eviction patterns
          // name, then for a group layout its route, apart from the root
          // layout's at the same URL.
          httpRoute: `${prefix}${toHttpRoute(urlRoute)}${urlRoute === route ? '' : `#${route}`}`,
          node,
          loader: options.loader,
          isLazy: isLazyLoader,
          cacheKeyPrefix: 'layout-loader',
          middleware,
        });
      }
    }

    this.treeChanged();
    return this;
  }

  /**
   * Adds a page component to the specified route.
   *
   * @param treeRoute - The route path (e.g., '/users/[id]'). A `(group)`
   *   segment names a route group: the page nests under the group's layout,
   *   and the group adds no URL segment.
   * @param options - Page options including component (lazy or eager), loader, action, and status code
   * @returns The ReactApplication instance for chaining
   */
  reactPage(treeRoute: string, options: ReactPageOptions) {
    return this.addPage(treeRoute, options, ensurePageNode(this.routeHelper, treeRoute));
  }

  /** Registers a page at `treeRoute`, rendered at `pageNode` of the route tree. */
  private addPage(treeRoute: string, options: ReactPageOptions, pageNode: RouteObject) {
    this.pageNodes.add(pageNode);
    this.pagesById = undefined;
    // The URL of the page; `treeRoute` places it in the route tree and keys its
    // middleware and its modules, under the layouts of its route groups.
    const route = withoutRouteGroups(treeRoute);
    // Each HTTP registration below repeats once per locale, at the route as the
    // locale names it; the request's prefix becomes the router basename, and
    // a translated path matches its locale's alias in the route tree.
    const pages = this.localizedPages(route);
    const staticMeta = options.static;
    const notFoundMiddleware = options.notFoundMiddleware;

    const isLazyPage = typeof options.page === 'function';
    const isLazyLoader = typeof options.loader === 'function';
    const isLazyAction = typeof options.action === 'function';

    // Async resolver for this route's full middleware (ancestor layout chain,
    // loading lazy layouts, composed with the page's own middleware).
    const composePageMiddleware: MiddlewareResolver = (r, pageDef, nfMw) =>
      this.middlewareResolver.resolvePageMiddleware(r, pageDef, nfMw);
    // A page render runs the page's own middleware inside the layouts' middleware of
    // the routes the router matches for its request (see byRenderedLayouts).
    const ownPageMiddleware = (pageDef: PageDefinition | undefined) =>
      this.middlewareResolver.resolveOwnPageMiddleware(pageDef, notFoundMiddleware);

    // For lazy pages, we can't know the statusCode until the module loads.
    // Default to 200; the renderer overrides it on first request.
    let statusCode = options.statusCode ?? 200;
    // The route's composed page middleware (layout chain + the page's own),
    // shared by the page renderer, loader, and action, resolved at the first
    // request so a layout that registers after this page still wraps it.
    let pageMiddleware: MiddlewareSource;
    // The page's own middleware, which its render runs inside its layouts'.
    let renderMiddleware: MiddlewareSource;
    // The ETag option the page declares with `.cache()`; a static route stamps
    // that ETag once per served document.
    let pageEtag: StaticEtagSource;

    if (isLazyPage) {
      const lazyPage = options.page as LazyPageModule;
      // Resolved on first request via the page-data cache, which composes the
      // ancestor layout chain (lazy layouts included) with the page's own.
      pageMiddleware = async () =>
        (await resolveLazyPageData(this.cache, composePageMiddleware, treeRoute, lazyPage, notFoundMiddleware))
          .middleware;
      renderMiddleware = async () =>
        ownPageMiddleware(
          (await resolveLazyPageData(this.cache, composePageMiddleware, treeRoute, lazyPage, notFoundMiddleware))
            .pageDef,
        );
      pageEtag = async () =>
        (await resolveLazyPageData(this.cache, composePageMiddleware, treeRoute, lazyPage, notFoundMiddleware)).pageDef
          ?.cache?.etag;

      const LazyPageComponent = React.lazy(async () => {
        const pageModule = await this.cache.loadModule(`page:${treeRoute}`, lazyPage);
        const { component, pageDef } = resolvePageComponent(pageModule, `the page of ${route}`);
        // Update statusCode if defined in page definition
        if (pageDef?.statusCode) {
          statusCode = pageDef.statusCode;
        }
        return { default: component };
      });
      // The lazy component stands for the page component inside the page boundary.
      pageNode.element = createPageElement(LazyPageComponent);

      // The lazy renderer resolves and applies its own middleware on first
      // request, so it is registered directly. Skipped for static routes (below).
      if (!staticMeta) {
        for (const { prefix, route: localeRoute } of pages) {
          const lazyRenderer = createLazyPageRenderer(
            this.renderContext(),
            this.cache,
            composePageMiddleware,
            treeRoute,
            lazyPage,
            notFoundMiddleware,
            `${prefix}${localeRoute}`,
            ownPageMiddleware,
          );
          this.registerPageGet(
            localizedHttpRoute(prefix, localeRoute),
            this.byRenderedLayouts(lazyRenderer, treeRoute, pageNode, prefix, () => statusCode),
            statusCode,
            prefix,
          );
        }
      }
    } else {
      // Eager page: used by eager not-found registration and direct/manual routes.
      const { page: pageElement, pageDef } = resolvePageOrDefinition(options.page as ReactNode | PageModule);
      statusCode = pageDef?.statusCode ?? options.statusCode ?? 200;
      // Resolved at the first request, after every layout registered: an
      // ancestor layout that registers after this page still secures it.
      pageMiddleware = () => this.middlewareResolver.resolvePageMiddleware(treeRoute, pageDef, notFoundMiddleware);
      renderMiddleware = () => this.middlewareResolver.resolveOwnPageMiddleware(pageDef, notFoundMiddleware);
      pageEtag = () => pageDef?.cache?.etag;

      if (pageElement) {
        pageNode.element = pageElement;
        if (!staticMeta) {
          for (const { prefix, route: localeRoute } of pages) {
            const renderer = createPageRenderer(this.renderContext(), `${prefix}${localeRoute}`, pageDef?.cache);
            this.registerPageGet(
              localizedHttpRoute(prefix, localeRoute),
              this.byRenderedLayouts(
                applyMiddlewareSource(renderer, renderMiddleware),
                treeRoute,
                pageNode,
                prefix,
                () => statusCode,
              ),
              statusCode,
              prefix,
            );
          }
        }
      }
    }

    for (const prefix of this.excludedPrefixes(route)) {
      const redirect = excludedRouteRedirect(prefix, this.i18nSettings());
      this.httpPlugin.get(localizedHttpRoute(prefix, route), redirect, this.routeOptions());
      // A locale's tree keeps the excluded page: a URL it renders there redirects too.
      this.servesPage(pageNode, prefix, redirect, () => 308);
    }

    // Static routes (SSG/ISR) serve pre-rendered, zero-JS HTML from the build
    // output instead of rendering per request.
    for (const { prefix, route: localeRoute } of pages) {
      // The path a locale translates answers its untranslated one with a 308.
      if (localeRoute !== route) {
        const moved = movedTo(localizedHttpRoute(prefix, localeRoute), this.i18nSettings());
        this.httpPlugin.get(localizedHttpRoute(prefix, route), moved, this.routeOptions());
        let byPrefix = this.translatedMoves.get(pageNode);
        if (byPrefix === undefined) {
          byPrefix = new Map();
          this.translatedMoves.set(pageNode, byPrefix);
        }
        byPrefix.set(prefix, moved);
      }
      const httpRoute = localizedHttpRoute(prefix, localeRoute);
      if (staticMeta) {
        // A static page runs the middleware an SSR page runs: its layouts'
        // `.secure()` and its own `.cache()`, `.use()`, `.rateLimit()`...
        this.registerPageGet(
          httpRoute,
          this.byRenderedLayouts(
            applyMiddlewareSource(
              withStaticEtag(this.statics.buildStaticServe(route, staticMeta), pageEtag),
              renderMiddleware,
            ),
            treeRoute,
            pageNode,
            prefix,
            () => statusCode,
          ),
          statusCode,
          prefix,
        );
      }

      // The page's data route answers the data of every route the page
      // matches, its layouts' too, whether or not the page has a loader. A
      // catch-all has none: its page route answers it (see registerPageGet).
      if (!route.includes('*')) {
        // A basename's root page, `/` or a locale's `/fr`, answers at `<root>/_root.data`.
        const dataRoute =
          route === '/' ? `${httpRoute === '/' ? '' : httpRoute}${ROOT_DATA_PATH}` : `${httpRoute}${ROUTE_DATA_SUFFIX}`;
        this.httpPlugin.get(dataRoute, this.routeDataEndpoint(prefix), {
          ...this.routeOptions(),
          accept: ['application/json', '*/*'],
        });
      }

      if (options.loader) {
        registerRouteLoader({
          registry: this.routeData,
          prefix,
          cache: this.cache,
          route: treeRoute,
          httpRoute,
          node: pageNode,
          loader: options.loader,
          isLazy: isLazyLoader,
          cacheKeyPrefix: 'loader',
          middleware: pageMiddleware,
        });
      }

      if (options.action) {
        registerRouteAction({
          httpPlugin: this.httpPlugin,
          cache: this.cache,
          route: treeRoute,
          httpRoute,
          node: pageNode,
          action: options.action,
          isLazy: isLazyAction,
          middleware: pageMiddleware,
          routeOptions: this.routeOptions(),
          // Never cached: the page answers one submission.
          render: () => {
            const renderer = createPageRenderer(this.renderContext(), `${prefix}${localeRoute}`, undefined);
            return this.config.compression === false ? renderer : compressingPage(renderer);
          },
        });
      }
    }

    // The route that holds an index page answers its submissions too, as in
    // the generated client: the router picks the parent of an index child
    // unless the URL carries `?index`, and a layout declares no action.
    const { layout, remainingPath } = this.findNearestLayout(treeRoute);
    if (remainingPath === '' && pageNode.action) {
      layout.action = pageNode.action;
    }

    this.treeChanged();
    return this;
  }

  /**
   * Adds an error boundary component to the specified route.
   *
   * @param route - The route path (e.g., '/')
   * @param options - Error module (lazy or eager)
   */
  reactError(route: string, options: { error: ErrorModule | LazyErrorModule }) {
    this.errors.register(route, options);
    this.treeChanged();
    return this;
  }

  /**
   * Adds a not-found page to the specified route.
   *
   * @param route - The route path (e.g., '/')
   * @param options - NotFound module (lazy or eager)
   */
  reactNotFound(route: string, options: { notFound: NotFoundModule | LazyNotFoundModule }) {
    this.errors.registerNotFound(route, options);
    this.treeChanged();
    return this;
  }

  /**
   * The route tree the server renders: every route carries the not-found and
   * error boundaries its layouts declare, placed once after the tree changed,
   * whatever order its pages and its error and not-found pages registered in.
   */
  private renderedRoutes(): RouteObject[] {
    if (!this.boundariesPlaced) {
      const root = this.reactRouter[0];
      if (root) this.errors.placeBoundaries(root);
      this.boundariesPlaced = true;
    }
    return this.reactRouter;
  }

  /** The route tree changed: its boundaries are placed again and its static handlers rebuilt. */
  private treeChanged(): void {
    this.boundariesPlaced = false;
    this.pagesById = undefined;
    this.staticHandlers.invalidate();
  }

  private ensureLayoutRoute(route: string): RouteObject {
    return this.routeHelper.ensureLayoutRoute(route);
  }

  /**
   * A page render under the middleware of the layouts the router renders for its
   * request, root first, around the page's own: the layouts that render are the
   * ones whose `.secure()` holds, whatever page handler the HTTP router chose for
   * the URL. A catch-all serves unknown URLs whose layouts differ from its own,
   * and a group's section layout can match a URL a page outside the group
   * registered. A request the router matches no route for runs the layouts the
   * page registered under.
   *
   * The page's own middleware and status go with the page that renders: when
   * the router renders another page of this application for the URL, this
   * handler answers nothing, and the request goes on to the next HTTP match,
   * that page's own handler. The HTTP router ranks routes by path specificity,
   * the route table as React Router does, and two pages can match one URL,
   * such as a page and a not-found catch-all at the same path. A URL that only
   * the route table matches to the rendered page (another letter case, a
   * splat with no rest, a percent-encoded literal) has no HTTP route of that
   * page to go on to: this handler hands it to that page's own handler, with
   * that page's status, or, for the untranslated path of a page its locale
   * translates, to the 308 that path answers.
   */
  private byRenderedLayouts(
    handler: RouteHandler,
    treeRoute: string,
    pageNode: RouteObject,
    prefix: string,
    status: () => number,
  ): RouteHandler {
    const registered = treeRoute.endsWith('*') && !treeRoute.endsWith('/*') ? `${treeRoute.slice(0, -1)}/*` : treeRoute;
    const serve: RouteHandler = async (ctx) => {
      const {
        handler: staticHandler,
        basename,
        i18nState,
        pageUrl,
      } = requestStaticHandler(ctx, () => new URL(ctx.url).pathname, this.renderContext());
      // A locale's translated route is a copy of its route, by the id `<id>@<locale>`.
      const translated = i18nState ? `@${i18nState.locale}` : undefined;
      // The page URL: the client's, or the one a rewrite routed the request to.
      const requestPath = new URL(pageUrl).pathname;
      const matches = matchRoutes(staticHandler.table, requestPath, basename);
      const leaf = matches?.[matches.length - 1];
      if (leaf?.route.id !== undefined && matches !== undefined) {
        const id = leaf.route.id;
        const rendered = translated && id.endsWith(translated) ? id.slice(0, -translated.length) : id;
        this.pagesById ??= new Map(
          [...this.pageNodes].flatMap((node) => (node.id === undefined ? [] : [[node.id, node] as const])),
        );
        const renderedNode = rendered === pageNode.id ? undefined : this.pagesById.get(rendered);
        if (renderedNode !== undefined) {
          if (httpRouterMatches(matches, pastBasename(requestPath, basename))) return undefined;
          // The untranslated path of a page its locale translates, in another letter case,
          // moves to the translated path as the untranslated path itself does.
          const moved = rendered === id ? this.translatedMoves.get(renderedNode)?.get(prefix) : undefined;
          if (moved !== undefined) return moved(ctx);
          // A page with no handler under this prefix gets none of the other page's middleware.
          const own = this.pageHandlers.get(renderedNode)?.get(prefix);
          if (own === undefined) return undefined;
          ctx.statusCode = own.status();
          return own.serve(ctx);
        }
      }
      let layouts: HttpMiddleware[] | undefined;
      if (matches === undefined) {
        layouts = await this.middlewareResolver.resolveLayoutMiddleware(registered);
      } else {
        const chain: HttpMiddleware[] = [];
        for (const { route } of matches) {
          if (route.id === undefined) continue;
          // A layout keeps its own id in a locale's tree; the copy's `@<locale>` id is
          // looked up too, so a layout that a locale copies still runs its middleware.
          const layoutRoute =
            this.layoutRoutesById.get(route.id) ??
            (translated && route.id.endsWith(translated)
              ? this.layoutRoutesById.get(route.id.slice(0, -translated.length))
              : undefined);
          if (layoutRoute === undefined) continue;
          const middleware = await this.middlewareResolver.resolveOwnLayoutMiddleware(layoutRoute);
          if (middleware) chain.push(...middleware);
        }
        layouts = chain.length > 0 ? chain : undefined;
      }
      return layouts ? wrapWithMiddleware(handler, layouts)(ctx) : handler(ctx);
    };
    this.servesPage(pageNode, prefix, serve, status);
    return serve;
  }

  /** Records `serve` as the handler of `pageNode` under locale `prefix`: see {@link byRenderedLayouts}. */
  private servesPage(pageNode: RouteObject, prefix: string, serve: RouteHandler, status: () => number): void {
    let byPrefix = this.pageHandlers.get(pageNode);
    if (byPrefix === undefined) {
      byPrefix = new Map();
      this.pageHandlers.set(pageNode, byPrefix);
    }
    byPrefix.set(prefix, { serve, status });
  }

  private findNearestLayout(route: string): { layout: RouteObject; remainingPath: string } {
    return this.routeHelper.findNearestLayout(route);
  }

  /**
   * Absolute directory holding pre-rendered static HTML files
   * (`.gen/<public>/static`).
   */
  getStaticOutputDir(): string {
    return this.statics.getStaticOutputDir();
  }

  /**
   * Render a route to a complete, zero-JavaScript HTML document.
   *
   * Used by the build pipeline to emit SSG/ISR output and at runtime to refresh
   * stale ISR pages.
   */
  prerender(pathname: string, params: StaticPathParams = {}, route = pathname) {
    return this.statics.prerender(pathname, params, route);
  }

  /**
   * Register the islands hydration entry. Static pages that contain island
   * markers load this script to hydrate their islands; pages without islands
   * stay zero-JavaScript.
   */
  reactIslandsScript(route: string, path: string) {
    this.scripts.registerIslands(route, path);
    return this;
  }

  /**
   * Register the React file the hydration and islands bundles import: it is
   * served like the other scripts, and every page that loads one of them
   * preloads it.
   */
  reactVendorScript(route: string, path: string) {
    this.scripts.registerReactVendor(route, path);
    return this;
  }

  /**
   * Registers a static script file to be served (typically for hydration).
   */
  reactScript(route: string, path: string, isEntry = true) {
    this.scripts.register(route, path, isEntry);
    return this;
  }

  /**
   * Registers the stylesheets the client build wrote: each route's, by route id, and the
   * entry's, which every page links. Their files are served with {@link reactScript}.
   */
  reactStylesheets(byRoute: Record<string, string[]>, entry: string[] = []) {
    this.scripts.setStylesheets(byRoute, entry);
    return this;
  }

  /**
   * Registers the client modules the client build wrote: each route's, by route id, and the
   * entry's. A server-rendered page preloads the entry's and those of the routes it matches.
   * Their files are served with {@link reactScript}.
   */
  reactRouteScripts(byRoute: Record<string, string[]>, entry: string[] = []) {
    this.scripts.setRouteScripts(byRoute, entry);
    return this;
  }
}

/**
 * Convert the router's param format (`:param`) to bracket format (`[param]`)
 * used by the HTTP router.
 *
 * @example toHttpRoute('/tasks/:id') => '/tasks/[id]'
 * @example toHttpRoute('/users/:id/posts/:postId') => '/users/[id]/posts/[postId]'
 */
function toHttpRoute(route: string): string {
  return route.replace(/:([a-zA-Z_]\w*)/g, '[$1]');
}

/** The HTTP route of a route under a locale prefix: `/fr` + `/` is `/fr`. */
function localizedHttpRoute(prefix: string, route: string): string {
  const httpRoute = toHttpRoute(route);
  if (!prefix) return httpRoute;
  return httpRoute === '/' ? prefix : `${prefix}${httpRoute}`;
}

/** `pathname` as the request writes it, percent-encoded, past `basename`. */
function pastBasename(pathname: string, basename: string | undefined): string {
  if (!basename || basename === '/') return pathname;
  return pathname.toLowerCase().startsWith(basename.toLowerCase()) ? pathname.slice(basename.length) || '/' : pathname;
}

/**
 * Whether the HTTP router also matches the route branch `matches` on `pathname`, the
 * path past the basename as the request writes it: it reads a literal segment as written,
 * percent-encoded and in its own letter case, and a splat
 * only with a rest, but at the root, where `/*` answers `/`. An optional segment, which
 * the HTTP router has no form for, answers false.
 */
function httpRouterMatches(matches: readonly RouteMatch[], pathname: string): boolean {
  const segments: Segment[] = [];
  for (const { route } of matches) {
    const own = route.path ? parseSegments(route.path) : [];
    if (route.path?.startsWith('/')) segments.length = 0;
    segments.push(...own);
  }
  const parts = pathname.split('/').filter((part) => part !== '');
  for (let i = 0; i < segments.length; i++) {
    const [kind, value] = segments[i] as Segment;
    if (kind === 3) return i === 0 || parts.length > i;
    if (kind === 2 || kind === 4) return false;
    if (kind === 0 && parts[i] !== value) return false;
  }
  return true;
}
