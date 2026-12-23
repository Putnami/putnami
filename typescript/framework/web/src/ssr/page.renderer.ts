import {
  type Claims,
  type HttpRequestContext,
  HttpResponse,
  isRequestStop,
  recordRequestError,
  requestEnded,
  type RequestEnd,
  resolveRoles,
  resolveScopes,
  CSP_NONCE_CONTEXT_KEY,
  PRIVATE_RESPONSE_CONTEXT_KEY,
  type RouteHandler,
  SHARED_CACHE_CONTEXT_KEY,
  startTelemetrySpan,
} from '@putnami/application';
import { HttpException, type Logger, shouldExposeErrorStack, useConfig, useContext, useLogger } from '@putnami/runtime';
import { ROUTE_ANNOUNCER_ID } from '../shared/route-announcer';
import type { ClientSecurityContext } from '../shared/security.types';
import React, { type ReactElement, type ReactNode } from 'react';
import { type ReactDOMServerReadableStream, renderToReadableStream } from 'react-dom/server';
import { StaticRouterProvider } from '../client/bindings/provider';
import { createStaticRouter } from '../client/bindings/static-router';
import { isRouteErrorResponse } from '../shared/router/responses';
import { createStaticHandler, type StaticContext, type StaticHandler } from '../shared/router/static-handler';
import type { RouteObject } from '../shared/router.types';
import { answerLoaderExceptions, followedRedirect, fromWebResponse, isClientErrorException } from './loader-exceptions';
import type { StaticHandlerCache } from './static-handlers';
import { DocumentMetaContext } from '../client/document/document-context';
import type { DocumentMeta } from '../client/document/document.types';
import { escapeHtml } from '../client/document/tag.utils';
import { SsrDocumentHelper } from '../client/document/document-ssr.helper';
import { CsrfTokenContext } from '../shared/csrf-context';
import { CsrfTokenRenderedContext } from '../shared/csrf-render-context';
import { I18nProvider, type I18nState } from '../shared/i18n/messages';
import { localeRoutes } from '../shared/i18n/route-aliases';
import { generateCspNonce } from './csp';
import { type CspHeadCheck, cspHeadCheck, headResources, warnRefusedHeadResources } from './csp-head-check';
import { renderedCsrfToken } from './csrf-token';
import {
  applyLocaleHead,
  createI18nState,
  htmlAttributes,
  type I18nRuntimeOptions,
  i18nPayloadScript,
  localeBasename,
  pathBelowBase,
  seedDocumentLocale,
} from './i18n/runtime';
import { serving } from './i18n/negotiation';
import type { RouteScripts } from './route-scripts';
import { type RouteStylesheets, withStylesheetLinks } from './route-stylesheets';
import { safeJsonForScript } from './safe-json';
import { PutnamiReactConfig } from './react-ssr.config';
import {
  contextSlots,
  ensureDocumentMeta,
  markClientBootstrapEmitted,
  readClientBootstrap,
  readClientScripts,
  setContextSlot,
} from '../shared/context-slots';

export { safeJsonForScript };

/** The live region of the page, empty until a client navigation announces one (see `RouteAnnouncement`). */
const ROUTE_ANNOUNCER = `<div id="${ROUTE_ANNOUNCER_ID}" role="status" aria-live="polite" aria-atomic="true" hidden></div>`;

/** What resolves the static handler of a request: the route tree, basename, locales and handler cache. */
export interface RequestRouting {
  routes: () => RouteObject[];
  basename?: () => string | undefined;
  i18n?: () => I18nRuntimeOptions | undefined;
  staticHandlers?: StaticHandlerCache;
}

/**
 * The static handler a request at `pathname()` reads, with its locale and its
 * router basename: with i18n, the locale prefix extends the router basename
 * for this request only, since one route tree serves every locale. The routed
 * URL names the locale; on the locale's domain, the client's URL has no prefix
 * and the router matches it as it is. The page renderer and the route data
 * endpoint resolve it alike, so both match a URL to the same routes.
 *
 * `pageUrl` is the URL the router matches: the client's, or the one an
 * application's rewrite (`http().rewrite()`) gave the request, whose page
 * renders under the client's URL. A locale domain's rewrite is not one: the
 * router matches that domain's URL as it is, under the domain's basename.
 */
export function requestStaticHandler(
  reqContext: HttpRequestContext,
  pathname: () => string,
  { routes, basename, i18n, staticHandlers }: RequestRouting,
): { i18nState: I18nState | undefined; basename: string | undefined; handler: StaticHandler; pageUrl: string } {
  const i18nOptions = i18n?.();
  const moduleBase = basename?.();
  const i18nState: I18nState | undefined = i18nOptions
    ? createI18nState(
        i18nOptions,
        pathBelowBase(pathname(), moduleBase),
        false,
        serving(reqContext, i18nOptions.settings),
      )
    : undefined;
  const resolvedBasename = i18nState ? localeBasename(i18nState, moduleBase) : moduleBase;
  const own = routes();
  const tree = () => (i18nState ? localeRoutes(own, i18nState.settings, i18nState.locale) : own);
  // Localized applications keep one handler per locale tree and basename.
  const handler = staticHandlers
    ? staticHandlers.handler(own, `${i18nState?.locale ?? ''}\u0000${resolvedBasename ?? ''}`, tree, resolvedBasename)
    : createStaticHandler(tree(), resolvedBasename ? { basename: resolvedBasename } : undefined);
  const pageUrl = (i18nState?.served === 'domain' ? undefined : reqContext.url) ?? reqContext.req.url;
  return { i18nState, basename: resolvedBasename, handler, pageUrl };
}

export const pageRenderer = (
  routes: () => RouteObject[],
  _page: () => ({ children }: { children?: ReactNode }) => ReactElement,
  hydrateScript: () => string,
  ssrTimeout = 3000,
  basename?: () => string | undefined,
  clientFetchTimeout?: number,
  i18n?: () => I18nRuntimeOptions | undefined,
  /** Whether a request waits for every Suspense boundary before the head. */
  waitForAll?: (req: Request) => boolean,
  /**
   * The application's static handlers, rebuilt only when its route tree
   * changes. Without it, the handler is built for every request.
   */
  staticHandlers?: StaticHandlerCache,
  /** The stylesheets of the application's routes, when its client bundle has any. */
  stylesheets?: () => RouteStylesheets | undefined,
  /** URL of the React file the hydration script imports, when React is a file of its own. */
  reactVendorScript?: () => string | undefined,
  /** The client modules of the entry and of each route, when the client bundle registered them. */
  routeScripts?: () => RouteScripts | undefined,
): RouteHandler => {
  // The development rule, decided once when the renderer is built, as the HTTP
  // dispatcher decides it when the server starts: a page and its loader
  // endpoint expose the same.
  const exposeErrors = shouldExposeErrorStack();
  return async () => {
    const logger = useLogger();
    const reqContext = useContext<HttpRequestContext>();

    const { req } = reqContext;

    // Per-request CSP nonce. Threaded onto every framework-emitted inline/module
    // <script> tag and published on the request context so security middleware
    // can add it to Content-Security-Policy when CSP headers are enabled.
    const nonce = generateCspNonce();
    setContextSlot(reqContext, CSP_NONCE_CONTEXT_KEY, nonce);

    // The locale and router basename of this request (see requestStaticHandler).
    const {
      i18nState,
      basename: resolvedBasename,
      handler: reactStaticHandler,
      pageUrl,
    } = requestStaticHandler(reqContext, () => new URL(reqContext.url).pathname, {
      routes,
      basename,
      i18n,
      staticHandlers,
    });
    // The loaders, or the action of a form post, run under their own span.
    const loaders = startTelemetrySpan({ name: 'ssr loaders', kind: 'internal' });
    let reactStaticContext: Awaited<ReturnType<typeof reactStaticHandler.query>>;
    try {
      reactStaticContext = await loaders.within(() =>
        reactStaticHandler.query(req, pageUrl === req.url ? undefined : { routedUrl: pageUrl }),
      );
    } catch (error) {
      loaders.finish({ code: failedStepCode(error, reqContext) });
      throw error;
    }
    const loaderCode = reportLoaderErrors(reactStaticContext, reqContext, logger);
    loaders.finish(loaderCode ? { code: loaderCode } : undefined);
    // In production an unexpected loader error renders, and hydrates, as the
    // generic 500 its loader endpoint answers; in development it keeps its message.
    await answerLoaderExceptions(reactStaticContext, { exposeErrors });
    // The request ended while its loaders ran: the HTTP plugin answers it, so
    // nothing is rendered.
    if (requestEnded(reqContext))
      throw reqContext.signal?.reason ?? new DOMException('Request Timeout', 'TimeoutError');

    const validationResult = handleStaticContext(reactStaticContext);
    if (validationResult) {
      return validationResult;
    }

    const context = reactStaticContext as StaticContext;
    const router = createStaticRouter(routes(), context);

    // Create a shared document meta object that all components can access.
    // Stored on the request context (AsyncLocalStorage — concurrent-safe)
    // and via React Context (for lazy-loaded components across Suspense boundaries).
    // No globalThis fallback: shared mutable SSR state would bleed/clear
    // between concurrent requests.
    const documentMeta = ensureDocumentMeta(reqContext);
    if (i18nState) seedDocumentLocale(documentMeta, i18nState);

    // The CSRF token for SSR components (<CsrfInput />), masked for this
    // response. A component that renders it marks the response private:
    // CacheMiddleware then sends it with a Cache-Control no shared cache stores.
    const csrfToken = renderedCsrfToken(reqContext);
    const csrfTokenRendered = () => setContextSlot(reqContext, PRIVATE_RESPONSE_CONTEXT_KEY, true);

    // Wrap the router with context providers to ensure all components
    // (including lazy-loaded ones) can access shared state during SSR
    const routerTree = React.createElement(
      CsrfTokenContext.Provider,
      { value: csrfToken },
      React.createElement(
        CsrfTokenRenderedContext.Provider,
        { value: csrfTokenRendered },
        React.createElement(
          DocumentMetaContext.Provider,
          { value: documentMeta },
          // wrapInHtmlDocument emits the hydration data in one nonced script
          // before #root: the provider renders the routes alone.
          React.createElement(StaticRouterProvider, { router }),
        ),
      ),
    );
    const staticRouter = i18nState ? React.createElement(I18nProvider, { value: i18nState }, routerTree) : routerTree;

    // Declared in the function scope so the catch can release it, but the
    // lifetime itself is only created inside the try below — a throw before
    // that leaves nothing to leak, and a throw after it is released in the catch.
    let lifetime: RenderLifetime | undefined;

    try {
      // The render stops at its timeout, and when the request ends: its client
      // left or it outlived the HTTP plugin's request timeout.
      const renderLifetime = new RenderLifetime(ssrTimeout, reqContext.signal);
      lifetime = renderLifetime;
      // The span ends once React has rendered the shell the stream starts with.
      const render = startTelemetrySpan({ name: 'ssr render', kind: 'internal' });
      let reactStream: ReactDOMServerReadableStream;
      try {
        reactStream = await render.within(() =>
          createReactStream(staticRouter, {
            signal: renderLifetime.signal,
            nonce,
            onError: (error) => {
              // A request that ended stops its render on purpose: that stop is
              // not a failure. Any other error still is.
              if (!isRequestStop(error, reqContext)) logger.error('SSR streaming error:', error);
            },
          }),
        );
        render.finish();
      } catch (error) {
        render.finish({ code: failedStepCode(error, reqContext) });
        throw error;
      }

      // A response a shared cache stores (CacheMiddleware, on the page or a
      // layout) waits for every boundary before its head anyway. It waits
      // before this handler returns, so a boundary that renders the CSRF token
      // late has marked the response private when CacheMiddleware writes its
      // Cache-Control.
      const shared = contextSlots(reqContext)[SHARED_CACHE_CONTEXT_KEY] === true;
      if (shared) {
        try {
          await reactStream.allReady;
        } catch (error) {
          await reactStream.cancel(error).catch(() => undefined);
          throw error;
        }
      }

      // Build client-side security context from the authenticated user (if any).
      // Only roles and scopes — never tokens or PII.
      let securityContext: ClientSecurityContext | undefined;
      if (reqContext.user) {
        const claims = reqContext.user as Claims;
        securityContext = {
          authenticated: true,
          roles: resolveRoles(claims, {}),
          scopes: resolveScopes(claims, {}),
        };
      }

      // Create document helper that reads from the shared documentMeta.
      // Head HTML is collected after allReady so that SEO meta tags from lazy
      // components are included, but the React body streams progressively.
      const docHelper = new SsrDocumentHelper(documentMeta, nonce);
      // Before the document is built, not after: a plugin reading the slot on
      // the way back out of the middleware chain must see that this response
      // carries what it published, whether or not the stream completes.
      markClientBootstrapEmitted(reqContext);
      const readable = await wrapInHtmlDocument(reactStream, docHelper, {
        release: () => renderLifetime.release(),
        context: context,
        logger,
        request: reqContext,
        hydrateScript: hydrateScript(),
        reactVendorScript: reactVendorScript?.(),
        basename: resolvedBasename,
        securityContext,
        nonce,
        clientFetchTimeout,
        bootstrap: readClientBootstrap(reqContext),
        clientScripts: readClientScripts(reqContext),
        stylesheets: stylesheets?.(),
        routeScripts: routeScripts?.(),
        i18n: i18nState ? { options: i18n?.() as I18nRuntimeOptions, state: i18nState, documentMeta } : undefined,
        cspCheck: cspHeadCheck(reqContext),
        rewrites: reqContext.hasRewrites === true,
        // A response a shared cache stores (CacheMiddleware, on the page or a
        // layout) is served to crawlers too.
        waitForAll: (waitForAll?.(req) ?? false) || shared,
        exposeErrors,
      });

      // Use the router's computed status code (e.g. 404 from a loader-thrown Response),
      // falling back to the HTTP route's status code or 200.
      const status = context.statusCode !== 200 ? context.statusCode : reqContext.statusCode || 200;
      const headers: Record<string, string> = { 'content-type': 'text/html;charset=utf-8' };
      if (i18nState) headers['content-language'] = i18nState.locale;
      const response = new HttpResponse(readable, { status, headers });

      return response;
    } catch (error) {
      // On the happy path wrapInHtmlDocument releases this once the document
      // is written or its response stops reading. When createReactStream, or
      // anything after the lifetime is created above, throws, the document
      // never exists, so release it here: no timer and no request listener
      // outlive a failed render. (A finally around the whole try would release
      // it too early: the lifetime must outlive this return to cover streaming.)
      lifetime?.release();
      // The request ended (its client left or it passed its timeout): the
      // HTTP plugin answers it, quietly, so its stop is not a render failure.
      if (isRequestStop(error, reqContext)) throw error;
      recordRequestError(reqContext, error);
      logger.error(error);
      return handleRenderError(error);
    }
  };
};

/**
 * The abort signal of one render: it aborts at the render's timeout, and with
 * the request's reason when the request ends.
 *
 * React renders with a plain signal of its own, never one `AbortSignal.any`
 * builds over the request's: React before 19.3 removes its abort listener only
 * when the signal aborts, that listener reaches the request through `onError`,
 * and Bun keeps a signal `AbortSignal.any` built, listeners included, alive
 * while one of its sources is. The request's end reaches this signal through
 * one listener that `release` removes, with the timer, once the render settles.
 */
class RenderLifetime {
  private readonly controller = new AbortController();
  private readonly timer: ReturnType<typeof setTimeout>;

  constructor(
    timeoutMs: number,
    private readonly request: AbortSignal | undefined,
  ) {
    this.timer = setTimeout(() => this.controller.abort(), timeoutMs);
    if (request?.aborted) {
      this.controller.abort(request.reason);
    } else {
      // The request aborts once, and `release` removes the listener: an
      // options object `{ once: true }` adds nothing but 1.2 µs per page.
      request?.addEventListener('abort', this);
    }
  }

  get signal(): AbortSignal {
    return this.controller.signal;
  }

  /** The request ended: the render stops with the request's reason. */
  handleEvent(): void {
    this.controller.abort(this.request?.reason);
  }

  /** The render settled: its timer and its listener on the request go. */
  release(): void {
    clearTimeout(this.timer);
    this.request?.removeEventListener('abort', this);
  }
}

/**
 * Creates the React readable stream from the static router element. React
 * stamps `nonce` on the inline scripts it writes into the stream, such as the
 * ones that move a large Suspense boundary into place.
 */
async function createReactStream(
  staticRouter: ReactElement,
  options: { signal: AbortSignal; nonce: string; onError: (err: unknown) => void },
) {
  return await renderToReadableStream(staticRouter, {
    signal: options.signal,
    nonce: options.nonce,
    onError: options.onError,
  });
}

export function sanitizeErrors(
  errors: Record<string, unknown> | null | undefined,
): Record<string, unknown> | null | undefined {
  if (errors == null) return errors;
  return Object.fromEntries(
    Object.entries(errors).map(([key, err]) => [
      key,
      err instanceof Error ? { message: err.message, status: (err as { status?: number }).status } : err,
    ]),
  );
}

/**
 * Wraps the React stream in an HTML document structure.
 */
export async function wrapInHtmlDocument(
  reactStream: ReactDOMServerReadableStream,
  docHelper: SsrDocumentHelper,
  options: {
    /** Releases the render's lifetime (its timer and request listener) once the document is written. */
    release: () => void;
    context: StaticContext;
    hydrateScript: string;
    /** URL of the React file the hydration script imports: the head preloads it. */
    reactVendorScript?: string;
    basename?: string;
    securityContext?: ClientSecurityContext;
    /** Per-request CSP nonce stamped on every framework-emitted <script> tag. */
    nonce?: string;
    /** Client loader/action fetch timeout (ms), surfaced to the browser bundle. */
    clientFetchTimeout?: number;
    /** Plugin-owned data serialized as `window.__putnamiBootstrap`. */
    bootstrap?: Record<string, unknown>;
    /** Plugin-owned module script URLs emitted after the hydrate script. */
    clientScripts?: readonly string[];
    /** The stylesheets of the application's routes: the head links those of the matched routes. */
    stylesheets?: RouteStylesheets;
    /** The client modules of the entry and of each route: the head preloads those of the matched routes. */
    routeScripts?: RouteScripts;
    /** The locale of the render, when the application is localized. */
    i18n?: { options: I18nRuntimeOptions; state: I18nState; documentMeta: DocumentMeta };
    /**
     * Wait for every Suspense boundary before the head, as a crawler request
     * does. Otherwise the head and the shell are sent once the shell is ready.
     */
    waitForAll?: boolean;
    /**
     * Whether the browser may render error diagnostics: the development rule
     * the renderer read when it was built. Read from the environment when absent.
     */
    exposeErrors?: boolean;
    /** The request the document answers: a stream it stops does not log. */
    request?: RequestEnd;
    /** In development, the policy the security headers apply: the head's resources are checked against it. */
    cspCheck?: CspHeadCheck;
    /** Whether the server rewrites requests: the client router then loads a path it has no page for as a document. */
    rewrites?: boolean;
    // biome-ignore lint/suspicious/noExplicitAny: logger type
    logger?: any;
  },
) {
  const encoder = new TextEncoder();
  const logger = options.logger || console;
  let reader: ReadableStreamDefaultReader<Uint8Array> | undefined;
  let tail: () => string = () => '';
  // Set once the response stops reading: its client left, or a middleware
  // dropped the body (a 304 from the cache).
  let canceled = false;
  // Stops React's render: before the shell is read, the stream itself.
  const stopReact = (reason?: unknown) =>
    (reader ? reader.cancel(reason) : reactStream.cancel(reason)).catch(() => undefined);
  let settled = false;
  const settle = (controller: ReadableStreamDefaultController<Uint8Array>, last: string) => {
    if (settled) return;
    settled = true;
    options.release();
    if (canceled) return;
    controller.enqueue(encoder.encode(last));
    controller.close();
  };
  const fail = (controller: ReadableStreamDefaultController<Uint8Array>, error: unknown) => {
    // A client that closed its connection mid-stream ends its request: that
    // stop is not a failure. Any other error still is.
    if (!canceled && !isRequestStop(error, options.request)) logger.error('Streaming error:', error);
    settle(controller, '</div><!-- SSR error --></body></html>');
  };

  // The head and the shell, once React has them.
  const open = async (controller: ReadableStreamDefaultController<Uint8Array>) => {
    try {
      // Serialize hydration data
      const hydrationData = {
        loaderData: options.context.loaderData,
        actionData: options.context.actionData,
        errors: sanitizeErrors(options.context.errors),
        // The page a rewrite rendered under the client's URL, and whether the server rewrites at all.
        ...(options.context.routedPathname === undefined ? {} : { routedPath: options.context.routedPathname }),
        ...(options.rewrites ? { rewrites: true } : {}),
      };
      const basenameScript = options.basename ? `window.__basename=${safeJsonForScript(options.basename)};` : '';
      const securityScript = options.securityContext
        ? `window.__securityContext=${safeJsonForScript(options.securityContext)};`
        : '';
      const fetchTimeoutScript =
        typeof options.clientFetchTimeout === 'number' && options.clientFetchTimeout > 0
          ? `window.__reactClientFetchTimeoutMs=${safeJsonForScript(options.clientFetchTimeout)};`
          : '';
      // Plugin-owned bootstrap data. Goes through safeJsonForScript like every
      // other inline payload, so a value containing `</script>` cannot close the
      // tag it is embedded in.
      const bootstrapScript =
        options.bootstrap && Object.keys(options.bootstrap).length > 0
          ? `window.__putnamiBootstrap=${safeJsonForScript(options.bootstrap)};`
          : '';
      // Tell the browser whether it may render error diagnostics. The client
      // boundaries cannot work this out on their own: a browser has no
      // `process` to read, and an inline `process.env.NODE_ENV` check is
      // constant-folded into the published bundle. Emitted only when this
      // server exposes, so production HTML never carries it and an absent flag
      // fails closed. The same rule as the server-side boundaries, so the
      // hydrated markup matches what was streamed.
      const exposeErrorsScript =
        (options.exposeErrors ?? shouldExposeErrorStack()) ? 'window.__putnamiExposeErrors=true;' : '';
      // Stamp the per-request nonce so a strict CSP (`script-src 'nonce-...'`)
      // permits these framework-injected scripts. base64 nonces never contain
      // a double quote, so they are safe inside the quoted attribute.
      const nonceAttr = options.nonce ? ` nonce="${options.nonce}"` : '';
      const stylesheetsScript = options.stylesheets?.clientScript ?? '';
      const hydrationScript = `<script${nonceAttr}>${basenameScript}${securityScript}${fetchTimeoutScript}${bootstrapScript}${exposeErrorsScript}${stylesheetsScript}window.__staticRouterHydrationData = ${safeJsonForScript(hydrationData)};</script>`;

      const hydrateSrc = options.hydrateScript.startsWith('/') ? options.hydrateScript : `/${options.hydrateScript}`;

      // A crawler waits for every Suspense boundary, so the head it reads
      // holds every contribution, lazy components (PageMeta) included. A
      // browser gets the head and the shell as soon as the shell is ready:
      // what a boundary adds after that is written after the root (lateHeadHtml).
      if (options.waitForAll) await reactStream.allReady;

      // A page's own canonical link and `<Lang>` are known only now.
      const i18n = options.i18n;
      if (i18n) applyLocaleHead(i18n.documentMeta, i18n.state);
      const stylesheets = options.stylesheets;
      // The hydration script imports the React file: the head starts its download.
      const reactPreload = options.reactVendorScript
        ? `<link rel="modulepreload"${nonceAttr} href="${escapeHtml(options.reactVendorScript)}">`
        : '';
      // The entry imports a route's module only once it runs: the head starts the download of the
      // entry and of the modules of the matched routes, so hydration waits on no second round trip.
      const routeIds = options.context.matches.map((match) => match.route.id);
      // The stylesheets, which block the first paint, go first.
      const headLinks =
        (stylesheets?.links(routeIds) ?? '') +
        reactPreload +
        (options.routeScripts?.links(routeIds, options.nonce) ?? '');
      const headHtml = headLinks ? withStylesheetLinks(docHelper.headHtml || '', headLinks) : docHelper.headHtml || '';
      if (options.cspCheck) checkHeadResources(options.cspCheck, docHelper, options.nonce, logger);
      const i18nScript = i18n ? i18nPayloadScript(i18n.options, i18n.state, true) : '';

      // The modules of the matched routes, imported before the hydration entry runs.
      const routeModules = options.routeScripts?.moduleScript(routeIds, options.nonce) ?? '';
      // Plugin-owned module scripts, emitted after the hydrate script so they
      // observe a router that already exists. Same nonce, same escaping.
      const extraScripts = (options.clientScripts ?? [])
        .map(
          (src) =>
            `<script type="module"${nonceAttr} src="${escapeHtml(src.startsWith('/') ? src : `/${src}`)}"></script>`,
        )
        .join('');
      // The bootstrap script goes after the root div, outside the hydration
      // boundary, with what a late boundary added to the head.
      tail = () => {
        const lateHead = docHelper.lateHeadHtml();
        if (options.cspCheck) checkHeadResources(options.cspCheck, docHelper, options.nonce, logger);
        return `</div>${ROUTE_ANNOUNCER}${lateHead}${routeModules}<script type="module"${nonceAttr} src="${hydrateSrc}"></script>${extraScripts}</body></html>`;
      };

      if (canceled) return;
      controller.enqueue(
        encoder.encode(
          `<!DOCTYPE html><html ${htmlAttributes(docHelper.lang, i18n?.state)}>${headHtml}<body>${i18nScript}${hydrationScript}<div id="root">`,
        ),
      );
      reader = reactStream.getReader();
    } catch (error) {
      fail(controller, error);
      await stopReact(error);
    }
  };

  // One stream writes the document: the head and the shell, then each chunk
  // React renders when the response reads the next one, then the tail. No
  // second stream is piped, and no write is awaited per chunk.
  return new ReadableStream<Uint8Array>({
    start: open,
    pull: async (controller) => {
      if (!reader || settled) return;
      try {
        const { done, value } = await reader.read();
        if (canceled) return;
        if (done) return settle(controller, tail());
        controller.enqueue(value);
      } catch (error) {
        fail(controller, error);
      }
    },
    // The response stopped reading: React stops rendering, and the render's
    // lifetime goes.
    cancel: async (reason) => {
      canceled = true;
      if (!settled) {
        settled = true;
        options.release();
      }
      // Before the shell is read too: a page that waits for every boundary
      // still renders, and its timer is gone with the lifetime.
      await stopReact(reason);
    },
  });
}

/**
 * Handles rendering errors by returning a formatted error response.
 */
export function handleRenderError(error: unknown) {
  const config = useConfig(PutnamiReactConfig);
  const errorMessage = config.isDevelopment
    ? `<h1>Something went wrong</h1><pre>${escapeHtml(String(error))}</pre>`
    : '<h1>Something went wrong</h1><p>An unexpected error occurred. Please try again later.</p>';

  return new HttpResponse(errorMessage, {
    status: 500,
    headers: { 'content-type': 'text/html;charset=utf-8' },
  });
}

/** The status code of a step that failed: canceled when it is the stop of its ended request. */
function failedStepCode(error: unknown, request: RequestEnd): 'canceled' | 'error' {
  return isRequestStop(error, request) ? 'canceled' : 'error';
}

/**
 * Handles the errors the router kept from loaders and actions, one per error
 * boundary, the way the dispatcher handles a route handler's error: records the
 * first one as the request error, and logs each one at ERROR with its stack
 * unless it is an `HttpException`. A thrown `Response` or `HttpResponse` is a
 * redirect or a status the loader chose, not an error, and a loader that stopped
 * with its ended request did not fail. Returns the loaders span's status code:
 * `error` when a loader failed with a 5xx `HttpException` or an unknown error,
 * `canceled` when a loader only stopped. A 4xx `HttpException` stays the
 * request error, which the request log writes below ERROR, but is the answer
 * the loader chose, not a failure of the span.
 */
function reportLoaderErrors(
  context: StaticContext | Response,
  reqContext: HttpRequestContext,
  logger: Logger,
): 'canceled' | 'error' | undefined {
  if (!('errors' in context) || !context.errors) return undefined;
  let recorded = false;
  let failed = false;
  let stopped = false;
  for (const error of Object.values(context.errors)) {
    if (isRouteErrorResponse(error) || error instanceof Response || error instanceof HttpResponse) continue;
    if (isRequestStop(error, reqContext)) {
      stopped = true;
      continue;
    }
    if (!recorded) {
      recordRequestError(reqContext, error);
      recorded = true;
    }
    if (!isClientErrorException(error)) failed = true;
    if (!(error instanceof HttpException)) logger.error(error);
  }
  return failed ? 'error' : stopped ? 'canceled' : undefined;
}

function handleStaticContext(reactStaticContext: StaticContext | Response): HttpResponse | undefined {
  if (reactStaticContext instanceof HttpResponse) {
    return reactStaticContext as HttpResponse;
  }
  if (reactStaticContext instanceof Response) {
    // A native Response (e.g. a redirect thrown by a loader) becomes an
    // HttpResponse, so downstream code (caching, middleware) can use its API.
    return fromWebResponse(reactStaticContext);
  }
  if (reactStaticContext.errors) {
    for (const error of Object.values(reactStaticContext.errors)) {
      // A thrown redirect, as React Router reads one (see `followedRedirect`).
      const redirect = error instanceof HttpResponse ? followedRedirect(error) : undefined;
      if (redirect) return redirect;
    }
  }
  return undefined;
}

/** Warns of each resource the head of the page refuses under the policy of `check` (development only). */
function checkHeadResources(
  check: CspHeadCheck,
  docHelper: SsrDocumentHelper,
  nonce: string | undefined,
  logger: { warn: (message: string) => void },
): void {
  const { links, scripts } = docHelper.headElements();
  warnRefusedHeadResources(check, headResources(links, scripts, nonce), logger);
}
