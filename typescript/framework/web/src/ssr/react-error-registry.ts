import type { HttpMiddleware } from '@putnami/application';
import React, { type ReactNode } from 'react';
import type { RouteObject } from '../shared/router.types';
import { DefaultErrorBoundary, LazyNotFoundErrorBoundary, NotFoundErrorBoundary } from './error-boundaries';
import type {
  ErrorModule,
  LazyErrorModule,
  LazyNotFoundModule,
  LazyPageModule,
  NotFoundModule,
  PageModule,
} from './module.types';
import type { ReactModuleCache } from './react-module-cache';
import { normalizeRoute } from './route-cache.utils';
import { resolveErrorOrDefinition, resolveNotFoundOrDefinition } from './route-module.utils';
import type { ReactPageOptions } from './route-registration.utils';
import { notFoundCatchAllRoute, withoutRouteGroups } from '../shared/route-tree.utils';

/** Resolves the nearest layout node for a route. */
type FindNearestLayout = (route: string) => { layout: RouteObject; remainingPath: string };

/** The error page and the not-found page a layout declares. */
interface DeclaredBoundaries {
  error?: ReactNode;
  /** The not-found boundary, around the error element it falls back to for any other error. */
  notFound?: (fallbackErrorElement: ReactNode | undefined) => ReactNode;
}

/** The boundaries in force below a layout: the nearest declared error and not-found pages, and their element. */
interface BoundaryScope extends DeclaredBoundaries {
  element: ReactNode;
}

/** The boundary of a route below no layout that declares an error or not-found page: the default error page. */
const DEFAULT_SCOPE: BoundaryScope = { element: React.createElement(DefaultErrorBoundary) };

/**
 * Registers error boundaries and not-found pages for a ReactApplication.
 *
 * Owns error-middleware tracking, registers each not-found page as a catch-all
 * page route, and records the error and not-found pages each layout declares.
 * {@link placeBoundaries} gives every route the boundary the generated client
 * routes give it, the default error page where no layout declares one, so a
 * loader error renders in place of the route that threw, inside the layouts
 * above it.
 */
export class ReactErrorRegistry {
  private readonly errorMiddleware = new Map<string, HttpMiddleware[]>();
  /** The URL prefixes a not-found catch-all answers. */
  private readonly catchAlls = new Set<string>();
  /** The error and not-found pages declared on each layout node. */
  private readonly declared = new Map<RouteObject, DeclaredBoundaries>();

  constructor(
    private readonly cache: ReactModuleCache,
    private readonly findNearestLayout: FindNearestLayout,
    private readonly registerPage: (route: string, options: ReactPageOptions) => void,
  ) {}

  /**
   * Declare an error page on the nearest layout for `route`.
   *
   * @param route - The route path (e.g., '/')
   * @param options - Error module (lazy or eager)
   */
  register(route: string, options: { error: ErrorModule | LazyErrorModule }): void {
    const { layout } = this.findNearestLayout(route);
    const isLazyError = typeof options.error === 'function';

    if (isLazyError) {
      const lazyError = options.error as LazyErrorModule;
      const LazyErrorComponent = React.lazy(async () => {
        const errorModule = await this.cache.loadModule(`error:${route}`, lazyError);
        const { element, errorDef } = resolveErrorOrDefinition(errorModule);
        if (errorDef?.middleware && errorDef.middleware.length > 0) {
          this.errorMiddleware.set(normalizeRoute(route), [...errorDef.middleware]);
        }
        return { default: () => element };
      });
      this.declare(layout, {
        error: React.createElement(React.Suspense, { fallback: null }, React.createElement(LazyErrorComponent)),
      });
    } else {
      const { element: errorElement, errorDef } = resolveErrorOrDefinition(options.error as ErrorModule);
      if (errorElement) {
        this.declare(layout, { error: errorElement });
      }
      if (errorDef?.middleware && errorDef.middleware.length > 0) {
        this.errorMiddleware.set(normalizeRoute(route), [...errorDef.middleware]);
      }
    }
  }

  /**
   * Add a not-found page to `route`, registered as a catch-all page route and
   * declared on its nearest layout, whose routes render it for a 404 their
   * loaders throw.
   *
   * @param route - The route path (e.g., '/')
   * @param options - NotFound module (lazy or eager)
   */
  registerNotFound(route: string, options: { notFound: NotFoundModule | LazyNotFoundModule }): void {
    const isLazyNotFound = typeof options.notFound === 'function';
    const catchAll = this.catchAllOf(route);

    if (isLazyNotFound) {
      const lazyNotFound = options.notFound as LazyNotFoundModule;

      // Convert LazyNotFoundModule to LazyPageModule for the catch-all page.
      const lazyPageAdapter: LazyPageModule = async () => {
        const notFoundModule = await lazyNotFound();
        return { default: notFoundModule.default } as PageModule;
      };

      if (catchAll) {
        this.registerPage(`${catchAll}*`, {
          page: lazyPageAdapter,
          statusCode: 404,
        });
      }

      const LazyNotFoundComponent = React.lazy(async () => {
        const notFoundModule = await this.cache.loadModule(`not-found:${route}`, lazyNotFound);
        const { element } = resolveNotFoundOrDefinition(notFoundModule);
        return { default: () => element };
      });
      const lazyNotFoundElement = React.createElement(
        React.Suspense,
        { fallback: null },
        React.createElement(LazyNotFoundComponent),
      );
      this.declare(this.findNearestLayout(route).layout, {
        notFound: (fallbackErrorElement) =>
          React.createElement(LazyNotFoundErrorBoundary, { lazyNotFoundElement, fallbackErrorElement }),
      });
    } else {
      const { element: notFoundElement, notFoundDef } = resolveNotFoundOrDefinition(options.notFound as NotFoundModule);

      // Register as a catch-all page route — pass the component as a ReactNode.
      // The page composes its ancestor layouts' middleware with the not-found
      // page's own at the first request.
      if (catchAll) {
        this.registerPage(`${catchAll}*`, {
          page: notFoundElement as ReactNode,
          statusCode: 404,
          notFoundMiddleware:
            notFoundDef?.middleware && notFoundDef.middleware.length > 0 ? [...notFoundDef.middleware] : undefined,
        });
      }

      if (notFoundElement) {
        this.declare(this.findNearestLayout(route).layout, {
          notFound: (fallbackErrorElement) =>
            React.createElement(NotFoundErrorBoundary, { notFoundElement, fallbackErrorElement }),
        });
      }
    }
  }

  /**
   * The route of the catch-all page of the not-found page of `route`, or
   * undefined when another not-found page's catch-all already answers its URLs:
   * the first registered answers a URL prefix (the generator registers the
   * outermost first), so the page that renders and the middleware that runs
   * are one page's. The other page still renders for the 404s its layout's
   * routes throw.
   */
  private catchAllOf(route: string): string | undefined {
    const catchAll = notFoundCatchAllRoute(route);
    const url = withoutRouteGroups(catchAll);
    if (this.catchAlls.has(url)) return undefined;
    this.catchAlls.add(url);
    return catchAll;
  }

  /**
   * Give every route of the tree under `root` the boundary the generated
   * client routes give it: each route, a layout included, renders for a 404
   * the not-found page of the nearest layout at or above it that declares
   * one, for any other error the error page of the nearest layout that
   * declares one, and the default error page where no layout declares the
   * page it needs. React Router renders a loader error at the nearest route
   * with a boundary, here the route whose loader threw, so it renders inside
   * the layouts above that route.
   *
   * @param root - The root of the route tree.
   */
  placeBoundaries(root: RouteObject): void {
    const visit = (node: RouteObject, inherited: BoundaryScope): void => {
      const own = this.declared.get(node);
      const scope = own ? scopeBelow(inherited, own) : inherited;
      node.errorElement = scope.element;
      for (const child of node.children ?? []) visit(child, scope);
    };
    visit(root, DEFAULT_SCOPE);
  }

  /** Record what `layout` declares, keeping what it declared before. */
  private declare(layout: RouteObject, boundaries: DeclaredBoundaries): void {
    this.declared.set(layout, { ...this.declared.get(layout), ...boundaries });
  }
}

/** The boundaries in force below a layout that declares `own`, under those of its ancestors. */
function scopeBelow(inherited: BoundaryScope, own: DeclaredBoundaries): BoundaryScope {
  const error = own.error ?? inherited.error;
  const notFound = own.notFound ?? inherited.notFound;
  // A not-found boundary without an error page falls back to the default error page itself.
  const element = notFound ? notFound(error) : (error ?? DEFAULT_SCOPE.element);
  return { error, notFound, element };
}
