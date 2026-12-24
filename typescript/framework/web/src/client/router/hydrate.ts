import React from 'react';
import { hydrateRoot } from 'react-dom/client';
import { createBrowserRouter, joinBasename, matchRoutes } from '../../shared/router';
import type { RouteObject } from '../../shared/router.types';
import { I18nProvider } from '../../shared/i18n/messages';
import { readI18nPayload } from '../../shared/i18n/payload';
import { localeRoutes } from '../../shared/i18n/route-aliases';
import { ANONYMOUS_SECURITY_CONTEXT, type ClientSecurityContext } from '../../shared/security.types';
import { dispatchNavigations } from '../bindings/navigation';
import { loadRouteData } from '../form/loader.handler';
import { RouterProvider } from '../bindings/provider';
import { SecurityContextProvider, setSecurityContext } from '../security/security-context';
import { RouteAnnouncement } from './route-announcement';
import { setRouterRoutes } from './router-routes';
import { restoreScrollAtRoot } from './scroll-restoration';

/**
 * Defined by the client build of an application without locales as `false`
 * (see `ssr/generator/localized-build.ts`); read inline, so that build drops
 * the locale code below. Every branch on the locale state reads it again: the
 * bundler does not always carry the folded state to the next statement.
 */
declare const __PUTNAMI_LOCALIZED__: boolean | undefined;

/** The data the server writes for hydration, by route id. */
interface StaticRouterHydrationData {
  loaderData?: Record<string, unknown>;
  actionData?: Record<string, unknown> | null;
  errors?: Record<string, unknown> | null;
  /** The path below the basename whose page a rewrite rendered under the URL. */
  routedPath?: string;
  /** Whether the server rewrites requests. */
  rewrites?: boolean;
}

declare global {
  interface Window {
    __staticRouterHydrationData?: StaticRouterHydrationData;
    __basename?: string;
    __securityContext?: ClientSecurityContext;
    /** The modules of the matched routes, by route id, which the page imported before the entry ran. */
    __putnamiRouteModules?: Record<string, unknown>;
    /** Called by the page's route module script once it set `__putnamiRouteModules`. */
    __putnamiRouteModulesReady?: () => void;
  }
}

const HYDRATION_LOG_PREFIX = '[putnami:hydration]';

function reportHydrationError(
  kind: 'uncaught' | 'caught' | 'recoverable' | 'blanked',
  error: unknown,
  errorInfo: React.ErrorInfo,
): void {
  const message = error instanceof Error ? error.message : String(error);
  const stack = error instanceof Error ? error.stack : undefined;
  // biome-ignore lint/suspicious/noConsole: client-side error reporting requires console
  console.error(HYDRATION_LOG_PREFIX, kind, {
    message,
    stack,
    componentStack: errorInfo.componentStack,
    route: window.location.pathname,
  });
}

/**
 * Schedule a post-commit DOM check. `hydrateRoot` renders asynchronously, so a
 * container that React tears down and re-renders empty is NOT observable
 * synchronously after the call returns. A double `requestAnimationFrame` runs
 * after React has committed and the browser has painted at least once; fall back
 * to a macrotask when rAF is unavailable, and skip entirely in non-browser
 * contexts where neither exists (there is no live DOM to heal there).
 */
function scheduleServerContentGuard(check: () => void): void {
  if (typeof window !== 'undefined' && typeof window.requestAnimationFrame === 'function') {
    window.requestAnimationFrame(() => window.requestAnimationFrame(check));
    return;
  }
  if (typeof setTimeout === 'function') {
    setTimeout(check, 0);
  }
}

/** The attribute of the module script that imports the modules of the page's matched routes. */
const ROUTE_MODULES_SCRIPT = 'script[data-putnami-route-modules]';

/**
 * The modules of the matched routes, by route id, from the page's route module script. A route
 * chunk may import code it shares with this entry, and the entry then runs before that script's
 * body: when the page has the script and its modules are not there yet, they come once its body
 * calls `__putnamiRouteModulesReady`, which settles before the `load` event. When a module failed
 * to load, its body never runs, and the routes load through `lazy()` at `load`, which reports the
 * failure. A page that already loaded does not wait.
 */
function routeModules(): Record<string, unknown> | undefined | Promise<Record<string, unknown> | undefined> {
  const script = window.__putnamiRouteModules === undefined ? document.querySelector(ROUTE_MODULES_SCRIPT) : null;
  if (!script || document.readyState === 'complete') return window.__putnamiRouteModules;
  return new Promise((resolve) => {
    const done = () => resolve(window.__putnamiRouteModules);
    window.__putnamiRouteModulesReady = done;
    window.addEventListener('load', done, { once: true });
  });
}

export async function hydratePage(containerId: string, generatedRoutes: RouteObject[]) {
  const basename = window.__basename;
  // A localized page carries its locale and catalog; the tree must read the
  // same text and match the same translated paths the server rendered, or
  // hydration mismatches.
  const i18nState =
    typeof __PUTNAMI_LOCALIZED__ === 'undefined' || __PUTNAMI_LOCALIZED__ ? readI18nPayload(document) : undefined;
  const routes =
    (typeof __PUTNAMI_LOCALIZED__ === 'undefined' || __PUTNAMI_LOCALIZED__) && i18nState
      ? localeRoutes(generatedRoutes, i18nState.settings, i18nState.locale)
      : generatedRoutes;

  // Read security context injected by SSR (roles, scopes, authenticated status).
  // Falls back to anonymous if no context was serialized.
  const securityContext: ClientSecurityContext = window.__securityContext ?? ANONYMOUS_SECURITY_CONTEXT;
  setSecurityContext(securityContext);

  const rootElem = document.getElementById(containerId);
  if (!rootElem) {
    throw new Error(`Hydration failed: root element with id "${containerId}" not found`);
  }

  // Snapshot the server-rendered markup up front. The SSR page is fully correct
  // on its own; if hydration blows up (a client chunk that throws at module
  // load, a broken component, a mismatch React can't recover) we restore this so
  // the user keeps the static server content instead of a torn-down blank page.
  const serverHtml = rootElem.innerHTML;
  const keepServerHtml = () => {
    // React may have already emptied the container while unwinding a failed
    // hydration; put the server HTML back so the page degrades to static
    // (non-interactive) content rather than a total outage.
    try {
      rootElem.innerHTML = serverHtml;
    } catch {
      // If we cannot restore the DOM there is nothing more to do; the error has
      // already been reported.
    }
  };

  // Resolve the matched lazy routes before hydration, so React renders what the server rendered
  // instead of a fallback. A route whose module the page imports in its route module script (see
  // `RouteScripts.moduleScript`) resolves from it at once: with every matched route resolved so,
  // the root attaches before the document's `load` event, which an `import()` never delays, and a
  // click right after `load` reaches its handler. Any other route loads through `lazy()`. A module that
  // fails to load or throws (the exact "throws at module load" failure mode) must NOT reject out of
  // hydratePage as an unhandled rejection; it is reported and hydration is skipped, keeping the
  // static server content.
  let preloadFailed = false;
  const announced = routeModules();
  const loadedModules = announced instanceof Promise ? await announced : announced;
  const pending: Promise<void>[] = [];
  // The page the server rendered: the URL's, or the one a rewrite rendered under it.
  const routedPath = window.__staticRouterHydrationData?.routedPath;
  const pagePath = routedPath === undefined ? window.location.pathname : joinBasename(basename, routedPath);
  for (const match of matchRoutes(routes, pagePath, basename) ?? []) {
    const route = match.route as RouteObject;
    if (!route.lazy) continue;
    const loaded = route.id !== undefined ? loadedModules?.[route.id] : undefined;
    if (loaded !== undefined && route.fromModule) {
      try {
        Object.assign(route, { ...route.fromModule(loaded), lazy: undefined });
      } catch (error) {
        preloadFailed = true;
        reportHydrationError('uncaught', error, { componentStack: null });
      }
      continue;
    }
    const lazy = route.lazy;
    pending.push(
      (async () => {
        try {
          const result = await lazy();
          Object.assign(route, { ...result, lazy: undefined });
        } catch (error) {
          preloadFailed = true;
          reportHydrationError('uncaught', error, { componentStack: null });
        }
      })(),
    );
  }
  if (pending.length > 0) await Promise.all(pending);

  if (preloadFailed) {
    // The active route's client chunk could not be loaded — hydrating now would
    // tear down the SSR tree. Leave the server HTML in place as static content.
    return undefined;
  }

  // Scroll on client navigation as a full page load does: to the top, to the
  // hash target, or back to the saved position.
  if (routes[0]) {
    restoreScrollAtRoot(routes[0]);
  }
  setRouterRoutes(routes, basename);
  const router = createBrowserRouter(routes, {
    basename,
    hydrationData: window.__staticRouterHydrationData,
    // One request loads the data of every route a navigation or a revalidation runs.
    loadMatches: loadRouteData,
  });

  // Announce client-side route changes on the DOM so plugins can observe
  // navigation without patching the router. Hydration itself dispatches
  // nothing: the server already rendered — and already recorded — this view.
  dispatchNavigations(router);

  // Tell assistive technology of each page a client navigation shows.
  const routerElement = React.createElement(
    RouteAnnouncement,
    { router, root: rootElem },
    React.createElement(RouterProvider, { router }),
  );

  const securedElement = React.createElement(SecurityContextProvider, { value: securityContext }, routerElement);
  const elem =
    (typeof __PUTNAMI_LOCALIZED__ === 'undefined' || __PUTNAMI_LOCALIZED__) && i18nState
      ? React.createElement(I18nProvider, { value: i18nState }, securedElement)
      : securedElement;

  // Container-level safety net that does NOT depend on which internal React path
  // fired. React 19's hydration-recovery path can discard the SSR subtree and
  // commit an empty outlet WITHOUT invoking any of the callbacks below — leaving
  // a blank page with a clean console (the exact failure this guards against).
  // After React has had a chance to commit, if the outlet ended up empty while
  // the server had rendered content, restore the SSR HTML (degrade to static
  // content) and report it so a blanking is never silent.
  const verifyServerContentPreserved = () => {
    const blanked = rootElem.innerHTML.trim() === '';
    const hadServerHtml = serverHtml.trim() !== '';
    if (blanked && hadServerHtml) {
      keepServerHtml();
      reportHydrationError('blanked', new Error('Hydration left the outlet empty; restored server-rendered HTML'), {
        componentStack: null,
      });
    }
  };

  try {
    const root = hydrateRoot(rootElem, elem, {
      onUncaughtError: (error, errorInfo) => {
        reportHydrationError('uncaught', error, errorInfo);
        keepServerHtml();
      },
      onCaughtError: (error, errorInfo) => {
        reportHydrationError('caught', error, errorInfo);
      },
      onRecoverableError: (error, errorInfo) => {
        reportHydrationError('recoverable', error, errorInfo);
      },
    });
    scheduleServerContentGuard(verifyServerContentPreserved);
    return root;
  } catch (error) {
    // hydrateRoot threw synchronously (e.g. an invalid container); keep the
    // server HTML instead of surfacing a blank page.
    reportHydrationError('uncaught', error, { componentStack: null });
    keepServerHtml();
    return undefined;
  }
}
