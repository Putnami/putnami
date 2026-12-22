import './bun-serve-http2';
import type { ServerWebSocket, WebSocketHandler } from 'bun';
import { negotiatesJson } from './content-negotiation';
import { answersLiteral, constantJsonOf } from './literal-handler';
import type { Server } from 'bun';
import { type ContainerContext, HttpException, runInContext, tryContext, useConfig, useLogger } from '@putnami/runtime';
import { fileExists, getProjectRoot, joinPath } from '@putnami/utils';
import { READY_LOG_KEY, type ReadyEndpoint, readyMarker } from '@putnami/runtime/jobs';
import type { WsDataType } from '../api/ws-context.type';
import { WebSocketDispatcher } from '../api/ws-dispatcher';
import { Application, type GenerateResult, type Module, type Plugin } from '../application';
import { PutnamiConfig } from '../application/putnami.config';
import { loadRegisteredModule } from '../bundled/module-registry';
import { type GeneratedHttpRoute, normalizeGeneratedHttpRoutePath } from '../http-routes/generation';
import { commitRequestSession, loadRequestSession } from '../session/request-session';
import { SessionConfig } from '../session/session.config';
import {
  type CompiledAnswer,
  CompiledRequest,
  compiledForms,
  nativeForms,
  type RouteContinuation,
} from './compiled-route';
import { answerBeforeClose, answerTableBeforeClose } from './answer-before-close';
import { CompressionMiddleware } from './compression.middleware';
import { CsrfMiddleware, isCsrfMiddleware } from './csrf.middleware';
import { DeferredWork } from './deferred-work';
import { acceptsHtml, renderDevErrorPage } from './dev-error-page';
import { type EndpointAnswer, endpointAnswerOf } from './endpoint-answer';
import { inputChecksOf } from './route-checks';
import { carried, carry } from './route-continuations';
import {
  DEFAULT_MAX_BODY_SIZE_BYTES,
  endRequestScope,
  failServed,
  finishServed,
  followsRequests,
  holdRouteServed,
  NO_PARAMS,
  releaseServed,
  requestTimedOut,
  routeContextFactory,
  routeServedArrival,
  routeServedHeld,
  ServedBy,
  serveContext,
  settleServed,
  startServed,
} from './http-context.builder';
import type { HttpRequestContext, HttpRequestContextInternal, Server as HttpServer } from './http-context.type';
import { HttpDispatcher, isRequestStop, requestEnded } from './http-dispatcher';
import type { HttpMethod } from './http-method.type';
import { computeAllowHeader, HttpMethodsMiddleware, resolveHttpMethodsOptions } from './http-methods.middleware';
import { answeringNatively } from './answering-natively';
import type { HttpMiddleware, HttpMiddlewareInput } from './http-middleware.type';
import { HttpResponse } from './http-response';
import {
  type FixedJsonHeaders,
  fixedJsonEffects,
  formAtRoute,
  keepsNoStateOf,
  type MiddlewareForm,
  nativeJsonHeaders,
  readsNativeAnswerOf,
} from './middleware-form';
import { alonePatterns, type NativeEndpoint, nativeEndpoints, paramsAgree, routerRoute } from './native-endpoints';
import {
  HEAD_FORM,
  nativeOptionsAnswer,
  nativeWrongMethodAnswer,
  onlySecurityHeaders,
  securityHeadersAndChecks,
  unmatchedTraits,
} from './native-method-answers';
import { UrlScanner } from './url.scanner';
import { OriginGuardMiddleware } from './origin-guard.middleware';
import {
  answersProblemDetails,
  type ProblemScope,
  problemDetailsBody,
  problemResponse,
  problemRouteKey,
  refusal,
  registerProblemScope,
  statusProblem,
} from './problem-details';
import { retainRawHttpStreamScope } from './raw-http-stream';
import { requestAcceptOf } from './request-accept';
import { pathnameOf, securedRequest } from './url.scanner';
import { boundRequestBody, requestBodyBound } from './request-body-bound';
import { RequestDeadlines } from './request-deadlines';
import { JSON_HEADERS, sharedInit } from './response-init';
import { RouteController } from './route.controller';
import type { DerivedPaths, NativeResponder, RequestRewrite, RouteHandler, RouteOptions } from './route.type';
import {
  BUILD_ROUTES_MODULE,
  type GeneratedForm,
  type GeneratedRoute,
  type GeneratedRouteShape,
  type GeneratedRoutes,
  type RouteContext,
  type RouteResponse,
  type RouteResult,
  ROUTES_LOADER_KEY,
  type RouteContextOf,
  type RouteRuntime,
  routesOfShape,
  type ServerRouteShape,
} from './route-generation';
import { type MiddlewareChain, RouteChains } from './route-scope';
import { acceptScore, type HandlerResult } from './router';
import { SecurityHeadersMiddleware, type SecurityHeadersOptions } from './security-headers.middleware';
import type { ServerOptions } from './server.config';
import { tracedHandler, tracedRoutes } from './trace-ids';

type RouteEntry = { method: HttpMethod; path: string; handler: RouteHandler; options?: RouteOptions };
type NativeRouteEntry = { method?: HttpMethod; path: string; responder: NativeResponder };

/** A Bun native route handler: it gets the request, and the server for the routes the pipeline serves. */
type BunNativeHandler = (req: Request, server: Server<WsDataType>) => Response | Promise<Response>;

/** A Bun native route value: a static response, a bare handler, or a per-method map of either. */
type BunNativeRoute = Response | BunNativeHandler | Record<string, Response | BunNativeHandler>;

/** Serves a request through the pipeline: with Bun's match, or matched by the JS router. */
type ServeRequest = (
  req: Request,
  server: Server<WsDataType>,
  matched?: HandlerResult<RouteHandler<HttpRequestContext>>[],
  url?: string,
  method?: HttpMethod,
) => Promise<Response>;

/** Serves a request Bun matched to a compiled route, with Bun's params. */
type CompiledServe = (
  req: Request,
  server: Server<WsDataType>,
  params: Record<string, string> | undefined,
) => Response | Promise<Response>;

/** The answers Bun's table gives at an endpoint's path to the methods its handler does not serve. */
interface MethodAnswers {
  /** The compiled HEAD of each GET endpoint whose HEAD leaves the pipeline. */
  readonly heads: Map<NativeEndpoint, CompiledServe>;
  /** The method map entries the answers below took, filled as the table is built. */
  readonly answered: [Record<string, unknown>, string][];
  /** The OPTIONS answer at a pattern's paths, or `undefined` when OPTIONS keeps the pipeline. */
  options(route: string): ReturnType<typeof nativeOptionsAnswer> | undefined;
  /** The 405 answer to `method` at a pattern's paths, or `undefined` when it keeps the pipeline. */
  wrongMethod(method: string, route: string): ((req: Request) => Response | undefined) | undefined;
}

/** The methods Bun serves by name that a path's table answers 405 when no route serves them. */
const NATIVE_ANSWERED_METHODS = ['GET', 'POST', 'PUT', 'PATCH', 'DELETE'] as const;

/** An endpoint Bun matches, compiled at start: its match, its handler and its middlewares' forms. */
interface CompiledRoute {
  readonly method: HttpMethod;
  readonly route: string;
  /** The one candidate a request to the route is matched to, frozen: its params are the context's. */
  readonly matched: HandlerResult<RouteHandler<HttpRequestContext>>[];
  readonly statusCode?: number;
  readonly firstPartyErrors?: boolean;
  readonly handler: RouteHandler<HttpRequestContext>;
  /** The forms of the middlewares acting on the route, the first outermost. */
  readonly forms: readonly MiddlewareForm<unknown>[];
  /** No form leaves: the handler's JSON value is answered with its native Response. */
  readonly native: boolean;
  /** Runs the handler of the {@link takeContext pending} request straight to its Response: the route has no form. */
  readonly runFinished: () => FinishedAnswer;
  /** Runs the forms and the handler of the {@link takeRequest pending} compiled request. */
  readonly runForms: () => CompiledAnswer;
}

/** An endpoint Bun matches, compiled at start: what route generation reads. */
interface CompiledEndpoint {
  readonly endpoint: NativeEndpoint;
  readonly compiled: CompiledRoute;
  /** The media types the route answers; empty when it answers any. */
  readonly accept: ReadonlySet<string>;
}

/** A compiled route, with what its generated function reads: built only when generation reads the server. */
interface GeneratableRoute {
  readonly endpoint: NativeEndpoint;
  readonly compiled: CompiledRoute;
  /** The handler the generated function calls: an endpoint's, its input validated. */
  readonly handler: RouteHandler<HttpRequestContext>;
  /** The endpoint's answer to its handler's result, when the route is an endpoint's. */
  readonly parts: EndpointAnswer | undefined;
  /** Where the handler's answer goes once the route's forms are known, decided at start. */
  readonly left: RouteContinuation<RouteResult>;
  readonly shape: GeneratedRouteShape;
}

/** The input checks a generated route writes for `handler`, as the shape's `checks` member; none when it validates no input. */
function checksOf(handler: RouteHandler): Pick<GeneratedRouteShape, 'checks'> {
  const sources = inputChecksOf(handler)?.sources();
  return sources !== undefined && Object.keys(sources).length > 0 ? { checks: sources } : {};
}

/** The hooks a form may run, in the order a generated route lists them. */
const FORM_HOOKS = ['passes', 'answer', 'enter', 'leave', 'fail'] as const;

/** What a generated route's forms leave: the answer as it is; an error past it rejects. */
const leftAsIs = (native: boolean): RouteContinuation<RouteResult> => ({
  native,
  answered: (_context, response) => response,
  failed: (_context, error) => Promise.reject(error),
});
const LEFT_NATIVE = leftAsIs(true);
const LEFT = leftAsIs(false);

/**
 * What a generated route's forms leave, when the headers they answer a JSON
 * value with are known at start: that value is answered natively with them.
 */
const leftWithHeaders = (jsonHeaders: FixedJsonHeaders): RouteContinuation<RouteResult> => ({
  jsonHeaders,
  answered: (_context, response) => response,
  failed: (_context, error) => Promise.reject(error),
});

/** What the forms of `compiled` leave: the continuation its handler's answer goes to. */
function leftOf(compiled: CompiledRoute): RouteContinuation<RouteResult> {
  if (compiled.native) return LEFT_NATIVE;
  // A form that does something per request (a log record counted) runs its hooks: on the native answer
  // when it reads only its status, else on an HttpResponse.
  const headers = nativeJsonHeaders(compiled.forms, compiled.matched, JSON_HEADERS);
  return headers !== undefined ? leftWithHeaders(headers) : LEFT;
}

/** `METHOD route` of a generated route, for an error. */
const describeRoute = (route: GeneratedRoute): string => {
  const { compiled } = route as GeneratableRoute;
  return `${compiled.method} ${compiled.route}`;
};

/** The response a settled request answers with, as it is. */
const sameResponse = (response: Response | Promise<Response>): Response | Promise<Response> => response;

/** The Response of a compiled route, or its promise: what the server's finishing continuation makes. */
type FinishedAnswer = Response | Promise<Response>;

/*
 * What the action `runInContext` calls next runs on: set just before the
 * call, and taken at once by the action, so running a request in its
 * context passes no argument and builds no function. `runInContext` calls
 * its action synchronously: no other request sets them in between.
 */
let pendingContext: HttpRequestContextInternal | undefined;
let pendingRequest: CompiledRequest<undefined> | undefined;
let pendingChain: MiddlewareChain | undefined;
let pendingDispatch: (() => Promise<HttpResponse | undefined>) | undefined;
let pendingAnswerError: ((error: unknown) => HttpResponse | Promise<HttpResponse>) | undefined;

/** The context the next action runs on, taken. */
function takeContext(): HttpRequestContextInternal {
  const context = pendingContext as HttpRequestContextInternal;
  pendingContext = undefined;
  return context;
}

/** The compiled request the next action runs, taken. */
function takeRequest(): CompiledRequest<undefined> {
  const request = pendingRequest as CompiledRequest<undefined>;
  pendingRequest = undefined;
  return request;
}

/** Runs the middleware chain of the pending request; see {@link runRequestChain}. */
function runPendingChain(): Promise<HttpResponse | undefined> {
  const chain = pendingChain as MiddlewareChain;
  const dispatch = pendingDispatch as () => Promise<HttpResponse | undefined>;
  const answerError = pendingAnswerError as (error: unknown) => HttpResponse | Promise<HttpResponse>;
  pendingChain = undefined;
  pendingDispatch = undefined;
  pendingAnswerError = undefined;
  return runRequestChain(takeContext(), chain, dispatch, answerError);
}

/**
 * Runs a request's middleware chain, then its dispatch, and answers what
 * fails with `answerError`.
 */
function runRequestChain(
  context: HttpRequestContextInternal,
  middlewareChain: MiddlewareChain,
  dispatch: () => Promise<HttpResponse | undefined>,
  answerError: (error: unknown) => HttpResponse | Promise<HttpResponse>,
): Promise<HttpResponse | undefined> {
  let chained: Promise<HttpResponse | undefined>;
  try {
    // A middleware that returns a plain value still answers, as `await` let it.
    chained = Promise.resolve(middlewareChain(context, dispatch));
  } catch (error) {
    chained = Promise.reject(error);
  }
  return chained.then(undefined, answerError);
}

/**
 * The address a bound server accepts traffic on, or `undefined` when it is not
 * addressable.
 *
 * The port comes from the BOUND server (`server.port`), not from the requested
 * one, so `PORT=0` still announces an address a client can reach. A port that
 * is absent (a unix-socket listener) or outside `[1,65535]` is not addressable:
 * the listening record then carries no readiness marker, and the application's
 * own ready record announces completed startup.
 */
function boundHttpEndpoint(port: number | undefined): ReadyEndpoint | undefined {
  if (port === undefined || !Number.isInteger(port) || port < 1 || port > 65_535) {
    return undefined;
  }
  // "localhost" matches the address the log message prints and the one a
  // developer can actually open; Bun binds every interface.
  return { scheme: 'http', host: 'localhost', port };
}

/**
 * The attributes of the listening log record. An addressable server adds a
 * server claim under the reserved key {@link READY_LOG_KEY}.
 *
 * A served app's stdout is a LOG stream — the `@putnami/typescript` extension
 * re-emits each line as a log event — so this is how the framework reaches the
 * runtime event stream it does not own: the extension's forwarder recognizes
 * the key and emits the typed `ready` event
 * (`protocols/runtime/ready_marker.go`). The human message is untouched.
 */
export function listeningRecord(port: number | undefined, durationMs: number): Record<string, unknown> {
  const endpoint = boundHttpEndpoint(port);
  if (!endpoint) {
    return { durationMs };
  }
  return { durationMs, [READY_LOG_KEY]: readyMarker({ target: 'server', endpoints: [endpoint], durationMs }) };
}

/**
 * Maximum time to let in-flight requests drain on shutdown before force-closing
 * remaining connections. Kept below the orchestrator-facing graceful-shutdown
 * budget (see `SHUTDOWN_TIMEOUT_MS`, 10s) so the process-level force-exit timer
 * never fires before the drain completes.
 */
const DRAIN_TIMEOUT_MS = 8000;

/** How often a graceful stop reads whether the server still has a request or a WebSocket in flight. */
const IN_FLIGHT_POLL_MS = 10;

/**
 * How long nothing must stay in flight before a graceful stop closes the open
 * connections: a request whose head completes within this window is served.
 */
const IN_FLIGHT_QUIET_MS = 40;

/**
 * Closes every connection of `server` once it has had no request and no
 * WebSocket in flight for {@link IN_FLIGHT_QUIET_MS}, then settles; never
 * settles once `cancelled` aborts. The close happens in the tick that reads
 * the counts, so no request is dispatched between the read and the close.
 * Bun's `server.stop(false)` also waits for a kept-alive connection whose last
 * request carried a body the server answered without reading, although
 * nothing is in flight on it: a graceful stop reads the counts as well.
 */
function closeOnceQuiet(server: Server<WsDataType>, cancelled: AbortSignal): Promise<void> {
  return new Promise<void>((resolve) => {
    let quietSince: number | undefined;
    const check = () => {
      if (server.pendingRequests > 0 || server.pendingWebSockets > 0) {
        quietSince = undefined;
        return;
      }
      quietSince ??= performance.now();
      if (performance.now() - quietSince < IN_FLIGHT_QUIET_MS) return;
      clearInterval(poll);
      void server.stop(true);
      resolve();
    };
    const poll = setInterval(check, IN_FLIGHT_POLL_MS);
    (poll as unknown as { unref?: () => void }).unref?.();
    cancelled.addEventListener('abort', () => clearInterval(poll), { once: true });
    check();
  });
}

/** HTTP methods representable by v1 for a Bun native route without a method map. */
const METHODLESS_NATIVE_HTTP_METHODS = ['DELETE', 'GET', 'HEAD', 'OPTIONS', 'PATCH', 'POST', 'PUT'] as const;

/** Default max inbound WebSocket message size (1 MiB) — bounds client-controlled memory. */
const DEFAULT_WS_MAX_PAYLOAD_BYTES = 1_048_576;
/** Default max buffered outbound WebSocket bytes (16 MiB) before the connection is closed. */
const DEFAULT_WS_BACKPRESSURE_BYTES = 16_777_216;

/** Loads an asynchronous store's session before the inner middlewares and writes it back after them. */
const requestSessionMiddleware: HttpMiddleware = async (context, next) => {
  await loadRequestSession();
  let response: HttpResponse | undefined;
  try {
    response = await next();
  } catch (chainError) {
    // A response the chain throws (a redirect) is an answer, not a failure:
    // like a returned one, it needs its session written.
    if (chainError instanceof HttpResponse && !requestEnded(context)) {
      await commitRequestSession();
      throw chainError;
    }
    // The commit still runs, but the chain's own error is the one this
    // request reports.
    await commitRequestSession().catch((commitError: unknown) => {
      if (!isRequestStop(commitError, context)) useLogger().error('Session commit failed', commitError);
    });
    throw chainError;
  }
  await commitRequestSession();
  return response;
};

/**
 * Whether the configured session store may keep its sessions behind
 * asynchronous reads, so each request needs {@link requestSessionMiddleware}.
 * The cookie store, the default, never does: an app on it runs no session
 * middleware. A session config that cannot be read keeps the middleware, which
 * reports the problem on the request as before.
 */
function sessionStoreMayBeAsync(): boolean {
  try {
    return useConfig(SessionConfig).store !== 'cookie';
  } catch {
    return true;
  }
}

/**
 * Resolves an explicit socket idle timeout (seconds) for `serve()`, derived
 * from the request timeout with a small buffer so the application-level 408
 * fires first. This bounds slow-loris / stalled sockets instead of relying on
 * the runtime's implicit default. Clamped to Bun's supported range [1, 255].
 */
export function resolveIdleTimeoutSeconds(requestTimeoutMs: number): number {
  const baseMs = requestTimeoutMs > 0 ? requestTimeoutMs : 30_000;
  return Math.min(255, Math.max(1, Math.ceil(baseMs / 1000) + 5));
}

export class HttpPlugin implements Plugin {
  /**
   * Aborted when this run of the server begins draining, before its in-flight
   * requests are waited on, so a negotiated SSE stream ends with no terminal
   * at once instead of at the forced close, and a WebSocket conversation,
   * hijacked from the server and out of `server.stop()`'s reach, sends its
   * shutdown terminal before any force-close. A stopped plugin that starts again
   * arms a new one: the aborted signal of the previous run must not end the
   * streams of the next one as they open. The Go twin is
   * `ServerPlugin.drainSignal()`.
   */
  private _drain = new AbortController();
  /** The work the requests of this server deferred with `ctx.defer`; a graceful stop waits for it. */
  private readonly _deferredWork = new DeferredWork();
  /** How long a graceful stop waits for in-flight requests and deferred work; see {@link DRAIN_TIMEOUT_MS}. */
  private readonly drainTimeoutMs = DRAIN_TIMEOUT_MS;
  private router = new RouteController<HttpRequestContext>();
  private server: Server<WsDataType> | undefined;
  /**
   * Adds the websocket handler to a running server that has none; set while
   * the server runs without one. A WebSocket route registered after start calls it.
   */
  private _addWebSocket: (() => void) | undefined;
  /**
   * Takes Bun's answers to HEAD, OPTIONS and wrong methods out of its table,
   * once: a route registered after start may change them, and the pipeline
   * reads the routes live.
   */
  private _dropMethodAnswers: (() => void) | undefined;
  private options: ServerOptions;
  private middlewares: HttpMiddleware[] = [];
  private outermostMiddlewares: HttpMiddleware[] = [];
  /** The security header options plugins contributed, such as `react({ securityHeaders })`. */
  private _contributedSecurityHeaders: SecurityHeadersOptions | undefined;
  private _routeEntries: RouteEntry[] = [];
  /** `METHOD route` of each route registered with `problemDetails`. */
  private readonly _problemRoutes = new Set<string>();
  private _nativeRoutes: NativeRouteEntry[] = [];
  /** The methods middleware of the last start, when the server answers HEAD, OPTIONS or TRACE itself. */
  private _httpMethodsMiddleware: HttpMiddleware | undefined;
  /** The shape of the routes the last start compiled, built on its first read; see {@link routeShape}. */
  private _routeShape: (() => ServerRouteShape) | undefined;
  /** Set while {@link compileRouteShape} runs: the start compiles the routes and serves nothing. */
  private _shapeOnly = false;
  private _rewrites: RequestRewrite[] = [];
  private _derivedPaths: DerivedPaths[] = [];
  /** The paths a route names literally, with no parameter: built on first use, dropped when a route is added. */
  private _literalPaths: Set<string> | undefined;

  constructor(options: ServerOptions = {}) {
    this.options = options;
  }

  use(middleware: HttpMiddlewareInput): this {
    this.middlewares.push(answeringNatively(middleware));
    return this;
  }

  /**
   * Contributes security header options to every response of the server, as
   * `http({ securityHeaders })` sets them, and turns the headers on. A header
   * the server options set keeps their value, a header an earlier
   * contribution set keeps its own, and `http({ securityHeaders: false })`
   * still turns every header off. A merge carries the contribution along.
   */
  useSecurityHeaders(options: SecurityHeadersOptions): this {
    this._contributedSecurityHeaders = { ...options, ...this._contributedSecurityHeaders };
    return this;
  }

  prepend(middleware: HttpMiddlewareInput): this {
    this.middlewares.unshift(answeringNatively(middleware));
    return this;
  }

  /**
   * Register a middleware in front of every other one, the server's own
   * compression, security headers and origin guard included, so it sees every
   * request and every response, a refusal included. Telemetry uses it to count
   * the requests an inner middleware turns away. A later call runs inside an
   * earlier one.
   */
  useOutermost(middleware: HttpMiddleware): this {
    if (!this.outermostMiddlewares.includes(middleware)) {
      this.outermostMiddlewares.push(middleware);
    }
    return this;
  }

  /**
   * Register a request rewrite. Before route matching, the first rewrite, in
   * registration order, that returns a path a route serves replaces the
   * request's path; the query stays. Route matching, middleware and the
   * handler see the rewritten URL in `ctx.url` and `ctx.path()`; `ctx.req.url`
   * keeps the client's. Native routes are not rewritten. A rewrite of a page
   * path rewrites the paths derived from it too, such as `/feed.data` for the
   * page `/feed` of `@putnami/web`, even where a route of their own serves them.
   *
   * @example Serve a host's pages under a prefix
   * ```ts
   * http().rewrite((req, path) => (new URL(req.url).hostname === 'fr.example.com' ? `/fr${path}` : undefined));
   * ```
   */
  rewrite(rewrite: RequestRewrite): this {
    this._rewrites.push(rewrite);
    return this;
  }

  /**
   * Registers a family of paths derived from a page path, such as the path of
   * its data: a rewrite that routes the page path routes each derived path to
   * the one derived from its target, so a request for the derived path reads
   * the page the rewrite renders.
   *
   * @internal Reserved to the `@putnami/*` packages, such as `@putnami/web`.
   */
  rewriteDerivedPaths(derived: DerivedPaths): this {
    if (!this._derivedPaths.includes(derived)) this._derivedPaths.push(derived);
    return this;
  }

  route(method: HttpMethod, path: string, handler: RouteHandler, options?: RouteOptions): this {
    this._routeEntries.push({ method, path, handler, options });
    this._literalPaths = undefined;
    if (options?.problemDetails) this._problemRoutes.add(problemRouteKey(method, path));
    this.router.route(method, path, handler, options);
    if (this._dropMethodAnswers !== undefined) this._dropMethodAnswers();
    if (this._addWebSocket !== undefined && WEBSOCKET_METHODS.has(method)) this._addWebSocket();
    return this;
  }

  get(path: string, handler: RouteHandler, options?: RouteOptions): this {
    return this.route('GET', path, handler, options);
  }

  post(path: string, handler: RouteHandler, options?: RouteOptions): this {
    return this.route('POST', path, handler, options);
  }

  put(path: string, handler: RouteHandler, options?: RouteOptions): this {
    return this.route('PUT', path, handler, options);
  }

  delete(path: string, handler: RouteHandler, options?: RouteOptions): this {
    return this.route('DELETE', path, handler, options);
  }

  patch(path: string, handler: RouteHandler, options?: RouteOptions): this {
    return this.route('PATCH', path, handler, options);
  }

  /**
   * Register a **native** route that bypasses the framework pipeline entirely.
   *
   * Native routes are served by Bun's own router — no request context, no
   * middleware, no secure-by-default headers, no DI scope, no content
   * negotiation. A fixed `Response`/`HttpResponse` is served at bare-metal speed
   * (Bun answers it without invoking JS per request); a function gets the raw
   * `Request`, which no `maxBodySizeBytes` bounds. Use only for trusted, self-contained hot paths (health, version,
   * static payloads). Path params use the usual `[name]` syntax.
   *
   * @example Static health/version (bare-metal)
   * ```ts
   * http().native('/healthz', HttpResponse.json({ status: 'ok' }));
   * ```
   *
   * @example Bare handler for a single method
   * ```ts
   * http().native('GET', '/version', () => HttpResponse.json({ version }));
   * ```
   */
  native(path: string, responder: NativeResponder): this;
  native(method: HttpMethod, path: string, responder: NativeResponder): this;
  native(
    methodOrPath: HttpMethod | string,
    pathOrResponder: string | NativeResponder,
    responder?: NativeResponder,
  ): this {
    if (responder === undefined) {
      this._nativeRoutes.push({ path: methodOrPath, responder: pathOrResponder as NativeResponder });
    } else {
      this._nativeRoutes.push({ method: methodOrPath as HttpMethod, path: pathOrResponder as string, responder });
    }
    return this;
  }

  merge(other: HttpPlugin): this {
    this.router = this.router.merge(other.router);
    this.mergeMiddlewares(other.middlewares);
    for (const middleware of other.outermostMiddlewares) this.useOutermost(middleware);
    if (other._contributedSecurityHeaders) this.useSecurityHeaders(other._contributedSecurityHeaders);
    this._routeEntries.push(...other._routeEntries);
    this._literalPaths = undefined;
    for (const route of other._problemRoutes) this._problemRoutes.add(route);
    this._nativeRoutes.push(...other._nativeRoutes);
    this._rewrites.push(...other._rewrites);
    for (const derived of other._derivedPaths) this.rewriteDerivedPaths(derived);
    return this;
  }

  /**
   * Merge another HttpPlugin's routes with a prefix applied to all paths.
   * Used by plugins (e.g. ReactPlugin) to apply module-level paths at warmup time.
   */
  mergeWithPrefix(other: HttpPlugin, prefix: string, prefixFn: (path: string, prefix: string) => string): this {
    for (const { method, path, handler, options } of other._routeEntries) {
      this.route(method, prefixFn(path, prefix), handler, options);
    }
    this.mergeMiddlewares(other.middlewares);
    for (const middleware of other.outermostMiddlewares) this.useOutermost(middleware);
    if (other._contributedSecurityHeaders) this.useSecurityHeaders(other._contributedSecurityHeaders);
    for (const { method, path, responder } of other._nativeRoutes) {
      this._nativeRoutes.push({ method, path: prefixFn(path, prefix), responder });
    }
    this._rewrites.push(...other._rewrites);
    for (const derived of other._derivedPaths) this.rewriteDerivedPaths(derived);
    return this;
  }

  /**
   * The URL the first rewrite whose path a route serves gives the request, or
   * `undefined`. A path derived from a page path (see
   * {@link rewriteDerivedPaths}) is rewritten as its page path is.
   */
  private rewrittenUrl(req: Request): string | undefined {
    const url = new URL(req.url);
    for (const rewrite of this._rewrites) {
      // Of the paths a route serves, the one a route names literally wins: a page's data path is
      // `<page>.data`, or `<page>/_root.data` at a basename's root, and a pattern route (a catch-all,
      // a `:slug`) may serve the other one.
      let served: string | undefined;
      for (const path of this.rewriteTargets(rewrite, req, url.pathname)) {
        if (path === url.pathname || this.router.findMethods(path).length === 0) continue;
        served ??= path;
        if (this.literalPaths().has(path)) {
          served = path;
          break;
        }
      }
      if (served === undefined) continue;
      url.pathname = served;
      return url.href;
    }
    return undefined;
  }

  /** The paths a route names literally: no parameter, no wildcard. */
  private literalPaths(): Set<string> {
    this._literalPaths ??= new Set(this._routeEntries.map(({ path }) => path).filter((path) => !/[:*[]/.test(path)));
    return this._literalPaths;
  }

  /**
   * The paths `rewrite` routes `pathname` to, in order: those derived from the
   * answer for its page path, when it derives from one, then its own answer. A
   * rewrite that answers one path for many, or a path unchanged, still routes a
   * derived path as it routes its page.
   */
  private rewriteTargets(rewrite: RequestRewrite, req: Request, pathname: string): string[] {
    const answer = rewrite(req, pathname);
    const own = answer !== undefined && answer !== pathname ? answer : undefined;
    const targets: string[] = [];
    for (const derived of this._derivedPaths) {
      const page = derived.page(pathname);
      if (page === undefined) continue;
      const to = rewrite(req, page);
      if (to !== undefined && to !== page) targets.push(...derived.derive(to));
    }
    if (own !== undefined && !targets.includes(own)) targets.push(own);
    return targets;
  }

  /**
   * Merge middleware while keeping a single CSRF authority for the resulting
   * request pipeline. Server-level `csrf` options are resolved at startup and
   * take precedence over middleware contributed by merged plugins (notably the
   * secure-by-default React plugin).
   */
  private mergeMiddlewares(incoming: readonly HttpMiddleware[]): void {
    let hasCsrfMiddleware = Boolean(this.options.csrf) || this.middlewares.some(isCsrfMiddleware);
    for (const middleware of incoming) {
      if (isCsrfMiddleware(middleware)) {
        if (hasCsrfMiddleware) continue;
        hasCsrfMiddleware = true;
      }
      this.middlewares.push(middleware);
    }
  }

  /**
   * Look up a route handler for the given method and path.
   * Returns the handler, matched params, and route pattern — or undefined if no match.
   *
   * Used by GrpcPlugin for direct handler invocation (bypassing server.fetch()).
   */
  resolveHandler(
    method: HttpMethod,
    path: string,
    accept: string[] = ['*/*'],
  ): { handler: RouteHandler; params: Record<string, string>; route: string } | undefined {
    const mockContext = {
      method,
      path: () => path,
      headers: new Headers({ Accept: accept.join(', ') }),
    } as HttpRequestContext;

    const handlers = this.router.find(mockContext);
    if (handlers.length === 0) return undefined;

    const first = handlers[0];
    return { handler: first.handler, params: first.params ?? {}, route: first.route };
  }

  async start(app: Module): Promise<void> {
    const logger = useLogger('putnami');
    const startedAt = Date.now();
    // The generated routes this start serves; a start that only compiles the shape serves none.
    const generatedRoutes = this._shapeOnly ? undefined : await this.generatedRoutes(app.getRoot().packaged);

    const config = useConfig(PutnamiConfig, { confInit: this.options });
    // `port: 0` is passed straight to Bun's serve(), which binds an ephemeral
    // port atomically and reports it via server.port. Pre-resolving the port
    // here would open a TOCTOU window where a concurrent process binds it first.
    const port = this.options.port ?? process.env['PORT'] ?? config.port;
    const maxBodySizeBytes =
      typeof this.options.maxBodySizeBytes === 'number' ? this.options.maxBodySizeBytes : DEFAULT_MAX_BODY_SIZE_BYTES;
    const requestTimeoutMs = typeof this.options.requestTimeoutMs === 'number' ? this.options.requestTimeoutMs : 30_000;

    const httpDispatcher = new HttpDispatcher(this.router);
    const contentNegotiation = this.options.contentNegotiation !== false;
    httpDispatcher.contentNegotiation = contentNegotiation;
    this.router.contentNegotiation = contentNegotiation;
    // With `asyncContext: false`, a request runs in no async context: no
    // AsyncLocalStorage entry per request.
    const asyncContext = this.options.asyncContext !== false;
    httpDispatcher.asyncContext = asyncContext;
    // One timer for the deadlines of every request this run serves.
    const deadlines = requestTimeoutMs > 0 ? new RequestDeadlines(requestTimeoutMs) : undefined;
    if (this._drain.signal.aborted) this._drain = new AbortController();
    const drain = this._drain.signal;
    if (this.options.onError) {
      httpDispatcher.errorHandler = this.options.onError;
    }
    const problemScope = this.problemScope();
    httpDispatcher.problemDetails = problemScope;
    const wsDispatcher = new WebSocketDispatcher(this.router);

    // Capture ContainerContext for per-request DI scoping.
    // Uses getActiveContext() to avoid triggering the lazy context getter
    // when no DI registrations exist (which would create an unstarted context).
    const containerContext: ContainerContext | undefined =
      app instanceof Application ? app.getActiveContext() : undefined;

    // Whether a plugin follows the end of the requests (the SQL layer, for
    // its queries): only then does a request context carry the client sweep's
    // entry. A plugin declares it; the server allocates nothing for it in case.
    const followed = app
      .getRoot()
      .collectPlugins()
      .some(({ plugin }) => followsRequests(plugin));

    // What every request of this run shares, in one slot of its context.
    const served = new ServedBy(
      drain,
      containerContext,
      deadlines,
      (context) => refusal(context, 408, { error: 'Request Timeout', statusCode: 408 }).get(),
      followed,
      this._rewrites.length > 0,
    );

    // The full chain, and for each matched route the chain of only the
    // middlewares that act on it, composed on the route's first request.
    const routeChains = new RouteChains(this.buildMiddlewares());

    // Secure-by-default opt-out must be explicit and loud.
    if (this.options.secure === false && !this._shapeOnly) {
      logger.warn(
        '⚠️  security middleware disabled (secure: false) — origin guard, security headers, and auto HEAD/OPTIONS are off',
      );
    }

    // An error the chain throws becomes the request's answer; it runs in the
    // request context, so the logger has its traceId / logContext.
    const answerChainError = (
      context: HttpRequestContextInternal,
      e: unknown,
    ): HttpResponse | Promise<HttpResponse> => {
      // A request that ended (its timeout fired or its client left)
      // answers 408. Its stopped work unwinds quietly; any other
      // error is logged as it would be during the request.
      // exception: an error's answer builds its body and its init for that error
      if (requestTimedOut(context) || requestEnded(context)) {
        const loggedLive = e instanceof HttpResponse || e instanceof HttpException;
        if (!loggedLive && !isRequestStop(e, context) && !context.__requestErrorLogged) {
          useLogger().error('Unhandled error', e);
        }
        return refusal(context, 408, { error: 'Request Timeout', statusCode: 408 });
      }
      if (e instanceof HttpResponse) {
        return e;
      }
      if (httpDispatcher.devErrors && acceptsHtml(context)) {
        return renderDevErrorPage(e, context);
      }
      const problem = answersProblemDetails(problemScope, context);
      if (e instanceof HttpException) {
        if (problem) {
          const status = e.getStatus();
          return problemResponse(status, problemDetailsBody(e, status, context.__firstPartyErrors === true));
        }
        return HttpResponse.json(e.getResponse(), { status: e.getStatus() });
      }
      if (!context.__requestErrorLogged) {
        useLogger().error('Unhandled error', e);
      }
      if (problem) return problemResponse(500, statusProblem(500));
      return new HttpResponse('Internal Server Error', { status: 500 });
    };

    // What a compiled request's forms hand an error to: the chain's answer.
    const answerCompiledError = (
      context: HttpRequestContextInternal,
      _served: undefined,
      e: unknown,
    ): HttpResponse | Promise<HttpResponse> => answerChainError(context, e);

    // The request's scope ends with endRequestScope: at once when it deferred
    // no work, as most do; otherwise once its deferred work, started after
    // the response, ran.
    const deferredWork = this._deferredWork;

    // The request failed outside the chain's own answer: its scope closes, then the error goes on.
    const failResponse = (context: HttpRequestContextInternal, error: unknown): Promise<never> => {
      const closed = endRequestScope(context, deferredWork);
      // exception: a request that deferred work: its scope closes first, then the error goes on
      return closed === undefined ? Promise.reject(error) : closed.then(() => Promise.reject(error));
    };

    // The native response, once the request scope is closed: at once when
    // the request never opened one, as most do.
    const finishResponse = (
      context: HttpRequestContextInternal,
      res: HttpResponse | Response | undefined,
    ): Response | Promise<Response> => {
      let response: Response;
      try {
        if (!res) {
          response = this.unmatchedResponse(context);
        } else {
          // A form of another copy of the framework answers its own HttpResponse:
          // only a native Response goes to Bun as it is.
          response = res instanceof Response ? res : res.get();
          const timedOut = requestTimedOut(context);
          if (context.__rawHttpStreamResponse && response.body && !timedOut) {
            // The stream owns the scope from here, and closes it.
            // exception: a raw HTTP stream: the function closes the request's scope once the stream ends
            return retainRawHttpStreamScope(response, context, () => endRequestScope(context, deferredWork));
          }
          if (timedOut && response.body) {
            // exception: an answer past its deadline: its body is cancelled before the scope closes
            const answered = response;
            return response.body
              .cancel()
              .catch(() => {})
              .then(() => endRequestScope(context, deferredWork))
              .then(() => answered);
          }
        }
      } catch (error) {
        return failResponse(context, error);
      }
      const closed = endRequestScope(context, deferredWork);
      return closed === undefined ? response : closed.then(() => response);
    };

    /**
     * Runs a request's middleware chain and its dispatch, in its context.
     * No async frame of its own: the chain's promise carries the request, and
     * its answer becomes the response in the continuation its caller adds.
     */
    const executeRequest = (
      context: HttpRequestContextInternal,
      matched: HandlerResult<RouteHandler<HttpRequestContext>>[] | undefined,
    ): Promise<HttpResponse | undefined> => {
      let middlewareChain: MiddlewareChain;
      let dispatch: () => Promise<HttpResponse | undefined>;
      try {
        // Match route BEFORE running middlewares so ctx.route/params are available
        if (matched === undefined) httpDispatcher.matchRoute(context);
        else httpDispatcher.useMatch(context, matched);
        // Bound the body before any middleware or handler reads it.
        boundRequestBody(context, maxBodySizeBytes);
        middlewareChain = routeChains.select(context);
        // The context holds the run's DI context: a per-request scope is
        // created lazily, only if a handler or middleware resolves a
        // dependency (useContainer(), resolve(), .inject()).
        dispatch = () => httpDispatcher.handle(context);
      } catch (error) {
        return Promise.reject(error);
      }

      let answered: Promise<HttpResponse | undefined>;
      try {
        if (asyncContext) {
          pendingContext = context;
          pendingChain = middlewareChain;
          pendingDispatch = dispatch;
          pendingAnswerError = (e: unknown) => answerChainError(context, e);
          answered = runInContext(context, runPendingChain) as Promise<HttpResponse | undefined>;
        } else {
          answered = runRequestChain(context, middlewareChain, dispatch, (e: unknown) => answerChainError(context, e));
        }
      } catch (error) {
        return Promise.reject(error);
      }
      return answered;
    };

    /**
     * Serves one request through the framework pipeline. `matched` is the
     * match Bun's native router already made; without it, the JS router
     * matches the request. `url` and `method` are the request's own, when
     * the caller already read them: the context does not read them again.
     */
    const serveRequest = (
      req: Request,
      server: Server<WsDataType>,
      matched?: HandlerResult<RouteHandler<HttpRequestContext>>[],
      url?: string,
      method?: HttpMethod,
    ): Promise<Response> => {
      // A request with a deadline is its own lifetime: its signal aborts when
      // the client disconnects (Bun's req.signal) and when the request
      // outlives requestTimeoutMs, so its queries, client calls and render
      // stop instead of running on after the 408. The signal is built the
      // first time something reads it: a request that never reads it pays for
      // no controller. Its abort hooks follow its client: on a server some
      // plugin follows the requests of, its queries are swept, not each
      // listened to.
      const context = serveContext(
        req,
        method,
        this._rewrites.length > 0 ? (this.rewrittenUrl(req) ?? url) : url,
        // Bun.serve returns a Server type that is structurally compatible with HttpServer
        server as unknown as HttpServer,
        maxBodySizeBytes,
        served,
      );

      if (deadlines === undefined) {
        return executeRequest(context, matched).then(
          (res) => finishResponse(context, res),
          (error: unknown) => failResponse(context, error),
        );
      }
      // The promise the deadline also answers. The chain's answer settles it
      // directly: no promise waits on the response in between.
      const response = startServed(context);
      executeRequest(context, matched).then(
        (res) => finishServed(context, finishResponse, res),
        (error: unknown) => failServed(context, failResponse, error),
      );
      return response;
    };

    /**
     * The continuation of every compiled route with no middleware form,
     * served without a deadline: it makes the Response of the handler's
     * answer, or of its error, as `serveCompiled` does after the request's
     * forms. The answer of an asynchronous handler then takes one promise
     * past the handler's own, and the request builds no `CompiledRequest`.
     */
    const finishing: RouteContinuation<FinishedAnswer> = {
      // Nothing runs between the handler and the Response.
      native: true,
      answered: finishResponse,
      failed: (context, error) => {
        let answer: HttpResponse | Promise<HttpResponse>;
        try {
          answer = answerChainError(context, error);
        } catch (thrown) {
          return failResponse(context, thrown);
        }
        if (!(answer instanceof Promise)) return finishResponse(context, answer);
        // exception: an error answer that waits: its continuations carry the request
        return answer.then(
          (res) => finishResponse(context, res),
          (thrown: unknown) => failResponse(context, thrown),
        );
      },
    };

    /**
     * The Response of a compiled request's `answered`, once its forms ran:
     * held to the request's deadline, counted from `arrivedAt`, when the run
     * has one. Only an answer that waits is queued on the deadline.
     */
    const answerCompiled = (
      context: HttpRequestContextInternal,
      answered: CompiledAnswer,
      arrivedAt: number,
    ): Response | Promise<Response> => {
      if (!(answered instanceof Promise)) {
        // Answered at once: no sweep of the deadlines could have run since
        // the request arrived.
        const response = finishResponse(context, answered);
        if (deadlines === undefined) return response;
        if (!(response instanceof Promise)) {
          releaseServed(context);
          return response;
        }
        const held = startServed(context, arrivedAt);
        settleServed(context, sameResponse, response);
        return held;
      }
      // exception: an answer that waits, which no continuation of the route settles (no deadline, or
      // a form's state, or an error): its continuations carry the request, outside its async context
      if (deadlines === undefined) {
        return answered.then(
          (res) => finishResponse(context, res),
          (error: unknown) => failResponse(context, error),
        );
      }
      const held = startServed(context, arrivedAt);
      answered.then(
        (res) => finishServed(context, finishResponse, res),
        (error: unknown) => failServed(context, failResponse, error),
      );
      return held;
    };

    /**
     * Serves a request Bun matched to a compiled route: the same context,
     * protections and answers as `serveRequest`, with the route's match built
     * at start and its middlewares run through their forms, with no chain. A
     * handler that answers at once is answered with the `Response` itself;
     * only an answer that waits is held to the request's deadline.
     */
    const serveCompiled = (
      req: Request,
      server: Server<WsDataType>,
      route: CompiledRoute,
      params: Record<string, string> | undefined,
    ): Response | Promise<Response> => {
      // The deadline counts from the request's arrival, as on the chain, even
      // though the request is queued on it only once its answer waits.
      const arrivedAt = deadlines !== undefined ? performance.now() : 0;
      // The context reads the request's URL the first time code asks for it.
      const context = serveContext(
        req,
        route.method,
        undefined,
        server as unknown as HttpServer,
        maxBodySizeBytes,
        served,
      );
      context.__matchedHandlers = route.matched;
      context.route = route.route;
      context.params = params ?? NO_PARAMS;
      context.statusCode = route.statusCode;
      context.__firstPartyErrors = route.firstPartyErrors;

      if (deadlines === undefined && route.forms.length === 0) {
        try {
          // Bound the body before the handler reads it, as below.
          boundRequestBody(context, maxBodySizeBytes);
          if (!asyncContext) return httpDispatcher.runRoute(context, route.handler, finishing);
          pendingContext = context;
          return runInContext(context, route.runFinished) as FinishedAnswer;
        } catch (error) {
          return failResponse(context, error);
        }
      }

      let answered: CompiledAnswer;
      try {
        // Bound the body before any middleware or handler reads it.
        boundRequestBody(context, maxBodySizeBytes);
        const request = new CompiledRequest(context, route.forms, undefined, answerCompiledError, route.native);
        if (asyncContext) {
          pendingRequest = request;
          answered = runInContext(context, route.runForms) as CompiledAnswer;
        } else {
          answered = request.run(httpDispatcher, route.handler);
        }
      } catch (error) {
        answered = Promise.reject(error);
      }
      return answerCompiled(context, answered, arrivedAt);
    };

    /**
     * The compiled form of an endpoint Bun matches, when every middleware
     * acting on it has a synchronous form; otherwise the reason it keeps the
     * middleware chain.
     */
    const compileEndpoint = (endpoint: NativeEndpoint): CompiledServe | string => {
      const { match } = endpoint;
      const candidate: HandlerResult<RouteHandler<HttpRequestContext>> = Object.freeze({
        route: match.route,
        handler: match.handler,
        accept: match.accept,
        statusCode: match.statusCode,
        params: undefined,
        score: endpoint.slashes * 10,
        headMeta: match.headMeta,
        csrfExempt: match.csrfExempt,
        minimal: match.minimal,
        securityHeaders: match.securityHeaders,
        firstPartyErrors: match.firstPartyErrors,
        maxBodySizeBytes: match.maxBodySizeBytes,
      });
      const acting = routeChains.middlewaresFor({
        method: endpoint.method,
        route: match.route,
        minimal: match.minimal === true,
        securityHeaders: match.securityHeaders !== false,
        csrfExempt: match.csrfExempt === true,
      });
      const compiled = compiledForms(acting);
      if ('reason' in compiled) return compiled.reason;
      const route: CompiledRoute = {
        method: endpoint.method,
        route: match.route,
        matched: Object.freeze([candidate]) as unknown as HandlerResult<RouteHandler<HttpRequestContext>>[],
        statusCode: match.statusCode,
        firstPartyErrors: match.firstPartyErrors,
        handler: match.handler,
        forms: compiled.forms,
        native: nativeForms(compiled.forms),
        runFinished: () => httpDispatcher.runRoute(takeContext(), match.handler, finishing),
        runForms: () => takeRequest().run(httpDispatcher, match.handler),
      };
      compiledEndpoints.push({ endpoint, compiled: route, accept: match.accept });
      if (endpoint.method === 'GET' && headServed(endpoint, acting)) {
        // HEAD runs the GET route, its answer stripped of its body where the
        // methods middleware strips it: innermost, before any form leaves.
        const head: CompiledRoute = { ...route, forms: [...route.forms, HEAD_FORM], native: false };
        compiledHeads.set(endpoint, (req, server, params) => serveCompiled(req, server, head, params));
      }
      return (req, server, params) => serveCompiled(req, server, route, params);
    };
    // The compiled HEAD of each GET endpoint Bun answers HEAD for.
    const compiledHeads = new Map<NativeEndpoint, CompiledServe>();

    // Bun's table answers HEAD, OPTIONS and a wrong method at a path whose
    // pattern no other pattern overlaps, when no middleware but the security
    // headers acts on those requests: the chain would add nothing.
    const methodsConfig = this.resolveHttpMethodsConfig();
    const methodsMiddleware = this._httpMethodsMiddleware;
    const alone = this._rewrites.length === 0 ? alonePatterns(this._routeEntries) : new Set<string>();
    const routedAt = new Map<string, Set<string>>();
    for (const { method, path } of this._routeEntries) {
      const route = routerRoute(path);
      let methods = routedAt.get(route);
      if (methods === undefined) {
        methods = new Set();
        routedAt.set(route, methods);
      }
      methods.add(method);
    }
    /** Whether a HEAD request at a GET endpoint's path runs as the GET route plus its body stripped, as the chain would. */
    const headServed = (endpoint: NativeEndpoint, acting: readonly HttpMiddleware[]): boolean => {
      const { route, headMeta } = endpoint.match;
      if (!methodsConfig.head || headMeta !== undefined || !alone.has(route) || routedAt.get(route)?.has('HEAD')) {
        return false;
      }
      // The middlewares a HEAD request runs around the GET handler are the GET route's own.
      const head = routeChains.middlewaresFor(unmatchedTraits('HEAD', route)).filter((m) => m !== methodsMiddleware);
      if (onlySecurityHeaders(head, undefined) === undefined || head.length !== acting.length) return false;
      return head.every((middleware, i) => middleware === acting[i]);
    };
    /** The methods the JS router routes at the paths of an alone pattern. */
    const methodsAt = (route: string): string[] =>
      this.router.findMethods(new UrlScanner(`http://localhost${route.replace(/\[[^\]]+\]/g, '_')}`).path);
    const methodAnswers: MethodAnswers = {
      heads: compiledHeads,
      answered: [],
      options: (route) => {
        if (!methodsConfig.options || !alone.has(route) || routedAt.get(route)?.has('OPTIONS')) return undefined;
        const security = onlySecurityHeaders(
          routeChains.middlewaresFor(unmatchedTraits('OPTIONS', route)),
          methodsMiddleware,
        );
        if (security === undefined) return undefined;
        return nativeOptionsAnswer(computeAllowHeader(methodsAt(route), methodsConfig), security);
      },
      wrongMethod: (method, route) => {
        if (!alone.has(route) || routedAt.get(route)?.has(method)) return undefined;
        // The security headers decorate no answer here: the server answers after the chain.
        // A middleware that reads from the native request whether it lets it through checks it first.
        const acting = securityHeadersAndChecks(
          routeChains.middlewaresFor(unmatchedTraits(method, route)),
          methodsMiddleware,
        );
        if (acting === undefined) return undefined;
        return nativeWrongMethodAnswer(
          formatAllowHeader(methodsAt(route)),
          this.options.problemDetails === true,
          acting.checks,
        );
      },
    };
    // The compiled endpoints, in the order Bun's table takes them: what route generation reads.
    const compiledEndpoints: CompiledEndpoint[] = [];

    // Native routes are served by Bun's own router, ahead of (and bypassing)
    // the JS pipeline below. Anything not matched here falls through to fetch().
    // Endpoints Bun can match alone join them, through the pipeline.
    const nativeRoutes = this.buildNativeRoutes(serveRequest, compileEndpoint, methodAnswers);
    // What generation reads, built the first time it reads it: a server that
    // serves no generated routes builds it only when `routeShape()` is called.
    let generation: { routes: GeneratableRoute[]; shape: ServerRouteShape } | undefined;
    const generationOf = () => {
      if (generation !== undefined) return generation;
      const routes = compiledEndpoints.map(({ endpoint, compiled, accept }): GeneratableRoute => {
        const parts = endpointAnswerOf(compiled.handler as RouteHandler);
        const method = endpoint.method;
        const handler = parts === undefined ? compiled.handler : (parts.inner as RouteHandler<HttpRequestContext>);
        const left = leftOf(compiled);
        return {
          endpoint,
          compiled,
          handler,
          parts,
          left,
          shape: {
            method,
            route: compiled.route,
            bunPath: endpoint.bunPath,
            params: endpoint.rest !== undefined ? [...endpoint.paramNames, '*'] : endpoint.paramNames,
            checkedParams: endpoint.checkedParams,
            shadowed: endpoint.shadowed !== undefined,
            rest: endpoint.rest !== undefined,
            forms: compiled.forms.map((form) => ({
              option: form.option ?? 'a middleware of the application',
              hooks: FORM_HOOKS.filter((hook) => form[hook] !== undefined),
              ...(keepsNoStateOf(form, compiled.forms) ? { keepsNoState: true as const } : {}),
              // A native answer reaches its leave only when the route answers JSON natively with the forms' headers.
              ...(left.jsonHeaders !== undefined && form.leave !== undefined && readsNativeAnswerOf(form)
                ? { readsNativeAnswer: true as const }
                : {}),
            })),
            anyAccept: !contentNegotiation || accept.size === 0 || accept.has('*/*'),
            endpoint: parts !== undefined,
            bodyBound:
              method === 'GET' || method === 'HEAD' ? undefined : requestBodyBound(compiled.matched, maxBodySizeBytes),
            ...checksOf(endpoint.match.handler as RouteHandler),
            ...(fixedJsonEffects(compiled.forms, compiled.matched, JSON_HEADERS) !== undefined &&
            (answersLiteral(handler) || constantJsonOf(handler) !== undefined)
              ? { literal: true as const }
              : {}),
          },
        };
      });
      generation = {
        routes,
        shape: {
          asyncContext,
          deadlines: deadlines !== undefined,
          rewrites: this._rewrites.length > 0,
          routes: routes.map((g) => g.shape),
        },
      };
      return generation;
    };
    this._routeShape = () => generationOf().shape;
    if (this._shapeOnly) return;
    if (generatedRoutes !== undefined && nativeRoutes !== undefined) {
      const { routes: generatable, shape } = generationOf();
      const byKey = new Map(generatable.map((g) => [`${g.shape.method} ${g.shape.route}`, g]));
      // Each route's native handler, read before the generated functions take its place.
      const nativeOf = new Map<GeneratableRoute, BunNativeHandler>();
      for (const g of generatable) {
        const native = (nativeRoutes[g.endpoint.bunPath] as Record<string, BunNativeHandler> | undefined)?.[
          g.endpoint.method
        ];
        if (native !== undefined) nativeOf.set(g, native);
      }
      // A held request's answer, settled in its async context: `settled` is called inside the
      // continuations a generated route attached in `inContext`, so the request is the current context.
      const settledInContext = (res: RouteResponse): void =>
        finishServed(tryContext() as HttpRequestContextInternal, finishResponse, res);
      const failedInContext = (error: unknown): void =>
        failServed(tryContext() as HttpRequestContextInternal, failResponse, error);
      // The same, without async context: the request is the context `carry` carried for them.
      const settledCarried = (res: RouteResponse): void =>
        finishServed(carried<HttpRequestContextInternal>(), finishResponse, res);
      const failedCarried = (error: unknown): void =>
        failServed(carried<HttpRequestContextInternal>(), failResponse, error);
      const runtime: RouteRuntime = {
        route: (method, route) => {
          const found = byKey.get(`${method} ${route}`);
          if (found === undefined) throw new Error(`the server compiled no route ${method} ${route}`);
          return found;
        },
        checks: (route, checks) => {
          const input = inputChecksOf((route as GeneratableRoute).endpoint.match.handler as RouteHandler);
          if (input === undefined) throw new Error(`the route ${describeRoute(route)} validates no input`);
          input.install(checks);
        },
        serve: (req, server) => serveRequest(req, server as Server<WsDataType>),
        // The route's native handler serves Bun's HEAD from its GET entry: its compiled HEAD, or the pipeline.
        otherMethod: (req, server, route) => {
          const native = nativeOf.get(route as GeneratableRoute);
          return native === undefined
            ? serveRequest(req, server as Server<WsDataType>)
            : native(req, server as Server<WsDataType>);
        },
        form: (route, index) => {
          const form = (route as GeneratableRoute).compiled.forms[index];
          if (form === undefined) throw new Error(`the route ${describeRoute(route)} has no form ${index}`);
          // A `passes` known at start answers its constant.
          return formAtRoute(form, (route as GeneratableRoute).compiled.matched) as unknown as GeneratedForm;
        },
        paramsAgree: (params, route) => paramsAgree(params, (route as GeneratableRoute).endpoint.checkedParams),
        shadowed: (params, route) => {
          const { shadowed } = (route as GeneratableRoute).endpoint;
          return shadowed !== undefined && (shadowed === true || shadowed(params));
        },
        rest: (req, route) => ((route as GeneratableRoute).endpoint.rest as RestParams)(pathnameOf(req.url)),
        rewritten: (req) => this._rewrites.length !== 0 && this.rewrittenUrl(req) !== undefined,
        // A route whose Accept is matched keeps the native handler that matches it.
        negotiated: (req, server, route) =>
          (nativeOf.get(route as GeneratableRoute) as BunNativeHandler)(req, server as Server<WsDataType>),
        contextOf: (route) => {
          const compiled = (route as GeneratableRoute).compiled;
          return routeContextFactory(served, {
            method: compiled.method,
            route: compiled.route,
            statusCode: compiled.statusCode,
            matched: compiled.matched,
            firstPartyErrors: compiled.firstPartyErrors,
            dispatcher: httpDispatcher,
            maxBodySizeBytes,
          }) as unknown as RouteContextOf;
        },
        literal: (route) => {
          const { handler, parts, compiled } = route as GeneratableRoute;
          // A framework route marked as answering one JSON value: that value.
          const constant = constantJsonOf(handler);
          // Checked again here: the module may have been written where another printer read the source.
          if (constant === undefined && !answersLiteral(handler)) return undefined;
          // The forms acting on the route: their effect on a JSON answer, known at start, or the route runs them.
          const effects = fixedJsonEffects(compiled.forms, compiled.matched, JSON_HEADERS);
          if (effects === undefined) return undefined;
          // The handler reads nothing: its value is the same on every call, and the same as at start.
          const value = constant ?? (handler as () => unknown)();
          const kind = typeof value;
          if (!((kind === 'object' && value !== null) || kind === 'number' || kind === 'boolean')) return undefined;
          // An endpoint answers its handler's value itself when it is not `undefined`, natively as JSON.
          try {
            if (parts !== undefined && parts.answer(undefined as unknown as HttpRequestContext, value) !== value) {
              return undefined;
            }
          } catch {
            return undefined;
          }
          const text = JSON.stringify(value);
          const plain = sharedInit(effects.headers.plain, 200);
          const secured = sharedInit(effects.headers.secured, 200);
          // HSTS: an HTTPS request carries it, as the security headers' leave adds it.
          const schemed = plain !== secured;
          const each = effects.each;
          // A constant JSON answer is JSON whatever the request accepts: no negotiation reads its Accept.
          const negotiated = contentNegotiation && constant === undefined;
          if (!negotiated && each === undefined && !schemed) return () => new Response(text, plain);
          return (req) => {
            // http({ contentNegotiation }): an Accept that chooses another type than JSON, or none, runs the route.
            if (negotiated && !negotiatesJson(req.headers.get('Accept'))) return undefined;
            if (each !== undefined && !each()) return undefined;
            return new Response(text, schemed && securedRequest(req.url, req.headers) ? secured : plain);
          };
        },
        bound: (context) => boundRequestBody(context as HttpRequestContextInternal, maxBodySizeBytes),
        refusal: (context) => (context as HttpRequestContextInternal).__bodyRefusal,
        inContext: <T>(context: RouteContext, action: () => T): T => {
          pendingContext = context as HttpRequestContextInternal;
          // exception: runInContext's rest arguments: called without one, the JIT builds no array for them
          return runInContext(context, action) as T;
        },
        taken: takeContext,
        current: () => tryContext() as RouteContext,
        carry,
        carried,
        isThenable: (value): value is PromiseLike<unknown> =>
          value instanceof Promise ||
          (typeof value === 'object' && value !== null && typeof (value as PromiseLike<unknown>).then === 'function'),
        answer: (context, route, value) =>
          httpDispatcher.routeValue(
            (route as GeneratableRoute).parts,
            value,
            context as HttpRequestContextInternal,
            finishing,
          ) as FinishedAnswer,
        failed: (context, error) =>
          httpDispatcher.routeError(error, context as HttpRequestContextInternal, finishing) as FinishedAnswer,
        unanswered: (context, error) => failResponse(context as HttpRequestContextInternal, error),
        respond: (context, route, value) => {
          const { parts, left } = route as GeneratableRoute;
          return httpDispatcher.routeValue(parts, value, context as HttpRequestContextInternal, left) as RouteResult;
        },
        failure: (context, error) =>
          httpDispatcher.routeError(error, context as HttpRequestContextInternal, LEFT) as Promise<RouteResponse>,
        answerError: (context, error) => answerChainError(context as HttpRequestContextInternal, error),
        finish: (context, answer) => answerCompiled(context as HttpRequestContextInternal, answer, 0),
        held: (context, answer) =>
          routeServedHeld(context as HttpRequestContextInternal)
            ? (answer as Promise<Response>)
            : answerCompiled(
                context as HttpRequestContextInternal,
                answer,
                routeServedArrival(context as HttpRequestContextInternal),
              ),
        hold: (context) => holdRouteServed(context as HttpRequestContextInternal),
        settled: (context, answer) => {
          const served = context as HttpRequestContextInternal;
          if (!(answer instanceof Promise)) {
            finishServed(served, finishResponse, answer);
            return;
          }
          // In the request's async context, the continuations read the request there: built once, they capture nothing.
          if (asyncContext) {
            answer.then(settledInContext, failedInContext);
            return;
          }
          // Without it, the request is carried for them: built once, they capture nothing either.
          carry(served, answer, settledCarried, failedCarried);
        },
      };
      this.serveGeneratedRoutes(generatedRoutes, runtime, nativeRoutes, shape);
    } else if (generatedRoutes !== undefined) {
      this.logNotServed('Bun matches no route of this server (no endpoint, or a rewrite routes every request)');
    }
    // The input checks no build wrote and no generated module installed are
    // compiled now, at start, rather than on a route's first request.
    for (const { handler } of this._routeEntries) inputChecksOf(handler)?.prepare();

    const websocket: WebSocketHandler<WsDataType> = {
      // Bound client-controlled memory: reject oversized inbound frames and
      // close connections that build up unbounded outbound back-pressure (DoS).
      maxPayloadLength: this.options.webSocket?.maxPayloadLength ?? DEFAULT_WS_MAX_PAYLOAD_BYTES,
      backpressureLimit: this.options.webSocket?.backpressureLimit ?? DEFAULT_WS_BACKPRESSURE_BYTES,
      closeOnBackpressureLimit: true,
      // Bun's websocket handler types use a narrower WebSocket than ServerWebSocket<WsDataType>;
      // the runtime objects are identical — cast bridges the bun.serve / dispatcher type gap.
      message: async (ws, message) => wsDispatcher.message(ws as unknown as ServerWebSocket<WsDataType>, message),
      open: async (ws) => wsDispatcher.open(ws as unknown as ServerWebSocket<WsDataType>),
      close: async (ws, code, reason) => wsDispatcher.close(ws as unknown as ServerWebSocket<WsDataType>, code, reason),
    };
    // Native routes bypass the framework pipeline entirely (no context,
    // middleware, security, DI, or negotiation). The cast bridges our dynamic
    // builder to Bun's path-literal-generic `routes` type.
    // The answer of a request that closes its connection waits for the rest of
    // its unread body: Bun's close then sends no reset. The table is wrapped in
    // place, once, so its method tables keep their identity.
    if (nativeRoutes) answerTableBeforeClose(nativeRoutes);
    // Every response carries the request's traceresponse header
    // (telemetry/request-logs), native routes' included: the table is wrapped
    // again on each reload, after a change to its method tables. A server with
    // `traceResponse: false` wraps nothing.
    const traceResponse = this.options.traceResponse !== false;
    const tracedRoutesOf = () =>
      nativeRoutes ? { routes: (traceResponse ? tracedRoutes(nativeRoutes) : nativeRoutes) as never } : {};
    const routes = tracedRoutesOf();
    const answer = answerBeforeClose((req: Request, server: Server<WsDataType>) => serveRequest(req, server));
    const fetch = traceResponse ? tracedHandler(answer) : answer;
    // A server with a websocket handler costs each request a WebSocket check:
    // one with no WebSocket route and no `webSocket` option registers none.
    const takesWebSocket =
      this.options.webSocket !== undefined || this._routeEntries.some(({ method }) => WEBSOCKET_METHODS.has(method));

    const options = {
      port,
      hostname: '0.0.0.0',
      ...routes,
      // Explicit idle timeout bounds stalled/slow-loris sockets (Bun's default
      // is implicit). Derived from requestTimeoutMs so the 408 path fires first.
      idleTimeout: resolveIdleTimeoutSeconds(requestTimeoutMs),
      // HTTP/2 in cleartext for a client that opens with the HTTP/2 preface
      // (prior knowledge), beside HTTP/1.1 and WebSocket upgrades on the same
      // port. Its request body is read as it arrives, which is what carries a
      // Connect client or bidirectional stream.
      http2: this.options.http2 !== false,
      fetch,
    };
    this.server = takesWebSocket ? Bun.serve<WsDataType>({ ...options, websocket }) : Bun.serve<WsDataType>(options);
    // A WebSocket route registered after start adds the handler, once.
    let webSocketAdded = takesWebSocket;
    this._addWebSocket = takesWebSocket
      ? undefined
      : () => {
          this._addWebSocket = undefined;
          webSocketAdded = true;
          this.server?.reload({ ...tracedRoutesOf(), fetch, websocket } as never);
        };
    // A route registered after start takes Bun's answers to the other methods
    // out of its table: the pipeline answers them from the live routes.
    this._dropMethodAnswers =
      methodAnswers.answered.length === 0 && compiledHeads.size === 0
        ? undefined
        : () => {
            this._dropMethodAnswers = undefined;
            for (const [byMethod, method] of methodAnswers.answered) delete byMethod[method];
            compiledHeads.clear();
            const reloaded = tracedRoutesOf();
            this.server?.reload((webSocketAdded ? { ...reloaded, fetch, websocket } : { ...reloaded, fetch }) as never);
          };
    // The framework's own refusals read the scope from the server a request arrived on.
    registerProblemScope(this.server, problemScope);

    logger.info(
      `⚡️ listening http://localhost:${this.server.port}`,
      listeningRecord(this.server.port, Date.now() - startedAt),
    );

    app.onStop(async () => {
      await this.drainServer();
    });
  }

  /**
   * The requests whose errors answer problem details: all of them with
   * `problemDetails: true`, otherwise the routes registered with it, read
   * live so a route registered after start counts too.
   */
  /** Whether every error of the app answers problem details (`problemDetails: true`). */
  get answersProblemDetails(): boolean {
    return this.options.problemDetails === true;
  }

  private problemScope(): ProblemScope {
    return this.options.problemDetails ? true : this._problemRoutes;
  }

  /** The answer to a request no handler answered: 404, or 405 with `Allow` when another method serves the path. */
  private unmatchedResponse(context: HttpRequestContextInternal): Response {
    if (this.options.problemDetails) return this.unmatchedProblem(context);
    if ((context.__matchedHandlers?.length || 0) > 0) {
      return createJsonErrorResponse(404, 'Not Found');
    }
    const requestMethod = context.req.method.toUpperCase();
    if (requestMethod === 'HEAD' || requestMethod === 'OPTIONS' || requestMethod === 'TRACE') {
      return createJsonErrorResponse(404, 'Not Found');
    }
    const methods = this.router.findMethods(context.path());
    if (methods.length > 0) {
      return createJsonErrorResponse(405, 'Method Not Allowed', { Allow: formatAllowHeader(methods) });
    }
    return createJsonErrorResponse(404, 'Not Found');
  }

  /** {@link unmatchedResponse} as problem details, when the app opted in. */
  private unmatchedProblem(context: HttpRequestContextInternal): Response {
    const requestMethod = context.req.method.toUpperCase();
    const unmatched =
      (context.__matchedHandlers?.length || 0) > 0 || ['HEAD', 'OPTIONS', 'TRACE'].includes(requestMethod);
    const methods = unmatched ? [] : this.router.findMethods(context.path());
    if (methods.length > 0) {
      return problemResponse(405, statusProblem(405), { Allow: formatAllowHeader(methods) }).get();
    }
    return problemResponse(404, statusProblem(404)).get();
  }

  /**
   * Gracefully drains the HTTP server during shutdown:
   * 1. Stop accepting new connections and let in-flight requests finish
   *    (`server.stop(false)`, or, once no request and no WebSocket has been in
   *    flight for a moment, by closing every connection: see
   *    {@link closeOnceQuiet}), then the work they deferred with `ctx.defer`,
   *    both bounded by {@link DRAIN_TIMEOUT_MS}; deferred work still pending
   *    then is abandoned and logged.
   * 2. Force-close the connections still open, idle ones and stragglers
   *    past the deadline (`server.stop(true)`).
   *
   * Owns server teardown in one place and is idempotent, so it is safe to call
   * from both the `onStop` hook and {@link stop}. Skipping this step aborts
   * in-flight requests and surfaces as user-visible 502s.
   */
  private async drainServer(): Promise<void> {
    const server = this.server;
    if (!server) return;
    this.server = undefined;
    this._addWebSocket = undefined;
    this._dropMethodAnswers = undefined;
    // Told first, so every negotiated stream and WebSocket conversation this
    // run serves ends now — the in-flight wait below would otherwise hold each
    // one to the deadline.
    this._drain.abort();

    let timer: ReturnType<typeof setTimeout> | undefined;
    const quiet = new AbortController();
    const deadline = new Promise<void>((resolve) => {
      timer = setTimeout(resolve, this.drainTimeoutMs);
      (timer as unknown as { unref?: () => void }).unref?.();
    });

    try {
      await Promise.race([Promise.resolve(server.stop(false)), closeOnceQuiet(server, quiet.signal), deadline]);
      // The work the answered requests deferred, within the same deadline.
      // Each abandoned run is logged in its own context: its request's route and trace.
      const abandoned = await this._deferredWork.settle(deadline);
      for (const context of abandoned) {
        runInContext(context, () =>
          useLogger('putnami').warn('Deferred work abandoned at shutdown', { drainTimeoutMs: this.drainTimeoutMs }),
        );
      }
    } finally {
      if (timer) clearTimeout(timer);
      quiet.abort();
      // Force-close what is still open: idle connections, and stragglers past the drain deadline.
      await server.stop(true);
    }
  }

  /** The server's middlewares, outermost first. */
  private buildMiddlewares(): HttpMiddleware[] {
    const middlewares: HttpMiddleware[] = [];
    // Keep one explicit CSRF middleware at most. When server-level CSRF is
    // configured, it is materialised below with the authoritative options, so
    // discard contributed instances rather than silently losing those options.
    let hasCsrfMiddleware = Boolean(this.options.csrf);
    for (const middleware of this.middlewares) {
      if (isCsrfMiddleware(middleware)) {
        if (hasCsrfMiddleware) continue;
        hasCsrfMiddleware = true;
      }
      middlewares.push(middleware);
    }

    // Secure-by-default master switch. `secure: false` flips the always-on
    // security middleware (origin guard, security headers, auto HEAD/OPTIONS) off
    // by default; an explicit per-option setting still takes precedence.
    const secureByDefault = this.options.secure !== false;

    // Auto-enable origin guard (CSRF protection via Origin / Sec-Fetch-Site)
    const originGuardEnabled =
      this.options.originGuard === undefined ? secureByDefault : this.options.originGuard !== false;
    if (originGuardEnabled) {
      const guardOpts = typeof this.options.originGuard === 'object' ? this.options.originGuard : {};
      middlewares.unshift(OriginGuardMiddleware(guardOpts));
    }

    // Auto-enable secure-by-default response headers (nosniff, X-Frame-Options,
    // CSP, etc.). Placed in front of the origin guard so the headers are applied
    // even to rejection responses; sits inside compression so they are set
    // before the body is encoded.
    // Options a plugin contributed turn the headers on; those of the server win, header by header.
    const contributed = this._contributedSecurityHeaders;
    const securityHeadersEnabled =
      this.options.securityHeaders === undefined
        ? secureByDefault || contributed !== undefined
        : this.options.securityHeaders !== false;
    if (securityHeadersEnabled) {
      const securityOpts = {
        ...contributed,
        ...(typeof this.options.securityHeaders === 'object' ? this.options.securityHeaders : {}),
      };
      middlewares.unshift(SecurityHeadersMiddleware(securityOpts));
    }

    // Auto-enable compression when opted in (outermost middleware so it compresses the final response)
    if (this.options.compression) {
      const compressionOpts = typeof this.options.compression === 'object' ? this.options.compression : {};
      middlewares.unshift(CompressionMiddleware(compressionOpts));
    }

    // An asynchronous session store (database) is read before every other
    // middleware and written after the response is built: the session API
    // that handlers and middlewares call is synchronous. It sits inside the
    // outermost slot, so the request's span covers the read and the write.
    if (sessionStoreMayBeAsync()) middlewares.unshift(requestSessionMiddleware);

    // Outermost slot (telemetry): in front of compression, so a request any
    // other middleware refuses is still observed.
    middlewares.unshift(...this.outermostMiddlewares);

    // Auto-enable CSRF token protection (double-submit cookie) when opted in
    if (this.options.csrf) {
      const csrfOpts = typeof this.options.csrf === 'object' ? this.options.csrf : {};
      // Thread the server's body-size limit into the CSRF form-token extraction
      // so it enforces the same bound as ctx.body(); an explicit CsrfOptions
      // value still wins.
      middlewares.push(CsrfMiddleware(csrfOpts));
    }

    // Auto-handle HEAD / OPTIONS / TRACE (part of the secure defaults — skipped
    // under `secure: false` unless `httpMethods` is explicitly configured).
    const httpMethodsConfig = this.resolveHttpMethodsConfig();
    this._httpMethodsMiddleware = undefined;
    if (httpMethodsConfig.head || httpMethodsConfig.options || httpMethodsConfig.trace) {
      this._httpMethodsMiddleware = HttpMethodsMiddleware(this.router, httpMethodsConfig);
      middlewares.push(this._httpMethodsMiddleware);
    }

    return middlewares;
  }

  /**
   * Assemble the Bun `routes` map, or `undefined` when it would be empty.
   *
   * Registered native routes come first: static responders are passed
   * through as raw `Response`s (Bun's bare-metal static path), functions are
   * wrapped to coerce `HttpResponse` results, per-method routes become a
   * method map.
   *
   * Then each endpoint Bun can match ({@link nativeEndpoints}) joins the
   * map under its method, unless a native route may share a path with it:
   * Bun matches it and hands the match to `serveRequest`, which runs the
   * whole pipeline without the JS router. A request that could be answered
   * differently goes back to `serveRequest` unmatched: a HEAD Bun serves from
   * the GET route, a path Bun reads another way (an encoded param, a leading
   * `//`), a path another route may also match, an Accept the endpoint
   * refuses, a request a rewrite routes elsewhere. A static route another
   * route also matches hands the JS router's whole match on its path to the
   * pipeline, its fallthrough included.
   */
  private buildNativeRoutes(
    serveRequest: ServeRequest,
    compile: (endpoint: NativeEndpoint) => CompiledServe | string,
    methodAnswers: MethodAnswers,
  ): Record<string, BunNativeRoute> | undefined {
    const routes: Record<string, BunNativeRoute> = {};
    let empty = true;
    for (const { method, path, responder } of this._nativeRoutes) {
      const bunPath = toBunPath(path);
      const value = toBunNativeValue(responder);
      empty = false;
      if (method) {
        let byMethod = routes[bunPath] as Record<string, typeof value> | undefined;
        if (byMethod === undefined) {
          byMethod = {};
          routes[bunPath] = byMethod;
        }
        byMethod[method] = value;
      } else {
        routes[bunPath] = value;
      }
    }

    // A native route runs ahead of the pipeline: an endpoint whose pattern any
    // native route may share a path with stays on the fetch path.
    const endpoints = nativeEndpoints(
      this._routeEntries,
      this._nativeRoutes.map(({ path }) => path),
    );
    const compiledRoutes: string[] = [];
    const chained: { method: string; route: string; reason: string }[] = [];
    // The method map of each endpoint pattern, and the endpoint's param names, by pattern.
    const answeredPatterns = new Map<
      string,
      { byMethod: Record<string, BunNativeHandler | Response>; paramNames: readonly string[] }
    >();
    const rewrites = this._rewrites;
    const rewritten = (req: Request) => this.rewrittenUrl(req) !== undefined;
    for (const endpoint of endpoints) {
      let byMethod = routes[endpoint.bunPath] as Record<string, BunNativeHandler> | undefined;
      if (byMethod === undefined) {
        byMethod = {};
        routes[endpoint.bunPath] = byMethod;
      }
      // A route another route matches on every path Bun hands it runs the JS router's match.
      const compiled = endpoint.shadowed === true ? 'another route matches its paths' : compile(endpoint);
      if (typeof compiled === 'string')
        chained.push({ method: endpoint.method, route: endpoint.route, reason: compiled });
      else compiledRoutes.push(`${endpoint.method} ${endpoint.route}`);
      byMethod[endpoint.method] = nativeEndpointHandler(
        endpoint,
        serveRequest,
        typeof compiled === 'string' ? undefined : compiled,
        methodAnswers.heads,
        this.options.contentNegotiation !== false,
        rewrites,
        rewritten,
        (req) => this.router.findPath(endpoint.method, endpoint.route, req.headers.get('Accept')),
      );
      empty = false;
      if (!answeredPatterns.has(endpoint.route)) {
        answeredPatterns.set(endpoint.route, { byMethod, paramNames: endpoint.paramNames });
      }
    }
    // The answers at each endpoint's path to the other methods Bun serves by name.
    const methodAnswered: string[] = [];
    for (const [route, { byMethod, paramNames }] of answeredPatterns) {
      // A param Bun reads otherwise than the JS router sends the request to the pipeline, as its endpoint does.
      const guarded =
        (answer: (req: Request) => Response | undefined): BunNativeHandler =>
        (req, server) =>
          (paramsAgree((req as Request & { params: Record<string, string> }).params, paramNames)
            ? answer(req)
            : undefined) ?? serveRequest(req, server);
      const options = methodAnswers.options(route);
      if (options !== undefined && byMethod['OPTIONS'] === undefined) {
        byMethod['OPTIONS'] = paramNames.length > 0 ? guarded(options.answer) : options.answer;
        methodAnswers.answered.push([byMethod, 'OPTIONS']);
        methodAnswered.push(`OPTIONS ${route}`);
      }
      for (const method of NATIVE_ANSWERED_METHODS) {
        if (byMethod[method] !== undefined) continue;
        const wrong = methodAnswers.wrongMethod(method, route);
        if (wrong === undefined) continue;
        // An answer a middleware may refuse (`undefined`) keeps the pipeline.
        const answer: BunNativeHandler =
          paramNames.length > 0 ? guarded(wrong) : (req, server) => wrong(req) ?? serveRequest(req, server);
        // Bun serves HEAD from the GET entry: a HEAD request there keeps the pipeline.
        byMethod[method] =
          method === 'GET'
            ? (req, server) => (req.method === 'HEAD' ? serveRequest(req, server) : answer(req, server))
            : answer;
        methodAnswers.answered.push([byMethod, method]);
        methodAnswered.push(`${method} ${route}`);
      }
    }
    if (endpoints.length > 0) {
      // Which routes run compiled, and why the others keep the chain: a
      // middleware with no synchronous form returns a route to the chain.
      useLogger('putnami').debug('compiled routes', { compiled: compiledRoutes, chained, methodAnswered });
    }
    return empty ? undefined : routes;
  }

  /**
   * The generated routes module this server serves: the one `routes` gives,
   * or with `routes: true` the one the build wrote, registered by a packaged
   * build (`packaged`) or, outside one, read from the project's `.gen`. `undefined` when it serves none;
   * when the build's module is missing or is not a routes module, the
   * compiled routes answer and the log says why.
   */
  private async generatedRoutes(packaged: boolean): Promise<GeneratedRoutes | undefined> {
    const option = this.options.routes;
    if (option === false) return undefined;
    if (option !== true && option !== undefined) return option;
    // A packaged build reads nothing from the project's .gen: it registers the module, or serves none.
    const path = joinPath(getProjectRoot(), BUILD_ROUTES_MODULE);
    let reason: string;
    try {
      const module =
        (await loadRegisteredModule(ROUTES_LOADER_KEY)) ??
        (!packaged && fileExists(path) ? await import(path) : undefined);
      if (module === undefined) {
        reason = packaged
          ? 'this packaged build registers no routes module: its build wrote none'
          : `the build wrote no routes module at ${path}: run putnami build or putnami generate (a server a plugin creates, with no http() in the source, serves its compiled routes)`;
      } else if (typeof module['fingerprint'] === 'string' && typeof module['createRoutes'] === 'function') {
        return module as unknown as GeneratedRoutes;
      } else {
        reason = `${path} is not a generated routes module: it exports no fingerprint and createRoutes`;
      }
    } catch (error) {
      reason = `the routes module at ${path} could not be loaded: ${error instanceof Error ? error.message : String(error)}`;
    }
    this.logNotServed(reason);
    return undefined;
  }

  /**
   * Logs why this server serves its compiled routes: a warning when it opted
   * in with `routes`, otherwise an information, as a server that serves the
   * build's routes by default has no module before its first build.
   */
  private logNotServed(reason: string): void {
    const logger = useLogger('putnami');
    const message = 'generated routes not served: the compiled routes answer';
    if (this.options.routes === undefined) logger.info(message, { reason });
    else logger.warn(message, { reason });
  }

  /** Whether this server serves the routes module the build writes: by default, or with `http({ routes: true })`. */
  servesBuildRoutes(): boolean {
    return this.options.routes === undefined || this.options.routes === true;
  }

  /** Whether this server serves the build's routes because it sets no `routes`. */
  servesBuildRoutesByDefault(): boolean {
    return this.options.routes === undefined;
  }

  /**
   * The shape of the routes this server compiles at start, compiled without
   * serving: what the build writes the routes module from. The plugins acting
   * on the server must have warmed up, as before a start. `outermost`, the
   * middlewares a start would put in front of every other one (the telemetry
   * the environment switches on), act on the shape compiled here alone.
   */
  async compileRouteShape(app: Module, outermost: HttpMiddleware[] = []): Promise<ServerRouteShape | undefined> {
    const added = outermost.filter((middleware) => !this.outermostMiddlewares.includes(middleware));
    this.outermostMiddlewares.push(...added);
    this._shapeOnly = true;
    try {
      await this.start(app);
    } finally {
      this._shapeOnly = false;
      this.outermostMiddlewares = this.outermostMiddlewares.filter((middleware) => !added.includes(middleware));
    }
    return this.routeShape();
  }

  /**
   * Puts the functions of the generated `routes` in Bun's table in place of
   * the compiled routes they serve, when they were generated for this
   * server's shape; otherwise the compiled routes stay, and the log says why.
   */
  private serveGeneratedRoutes(
    routes: GeneratedRoutes,
    runtime: RouteRuntime,
    table: Record<string, BunNativeRoute>,
    shape: ServerRouteShape,
  ): void {
    const logger = useLogger('putnami');
    const serving = routesOfShape(routes, shape);
    if (typeof serving === 'string') {
      this.logNotServed(serving);
      return;
    }
    let generated: ReturnType<GeneratedRoutes['createRoutes']>;
    try {
      generated = serving.createRoutes(runtime);
    } catch (error) {
      this.logNotServed(error instanceof Error ? error.message : String(error));
      return;
    }
    const served: string[] = [];
    for (const [path, methods] of Object.entries(generated)) {
      const byMethod = table[path] as Record<string, BunNativeHandler> | undefined;
      for (const [method, handler] of Object.entries(methods)) {
        if (byMethod?.[method] === undefined) continue;
        byMethod[method] = handler as BunNativeHandler;
        served.push(`${method} ${path}`);
      }
    }
    logger.debug('generated routes', { served });
  }

  /**
   * The shape of the routes the last start compiled, as `emitRoutes` reads it
   * to write the routes this server serves through `http({ routes })`.
   */
  routeShape(): ServerRouteShape | undefined {
    return this._routeShape?.();
  }

  async stop(): Promise<void> {
    await this.drainServer();
  }

  /**
   * The address this server's listener bound, from `start()` until it stops.
   * A listener that is not addressable reports none. Go twin:
   * `ServerPlugin.ReadyEndpoints`.
   */
  readyEndpoints(): ReadyEndpoint[] {
    const endpoint = boundHttpEndpoint(this.server?.port);
    return endpoint ? [endpoint] : [];
  }

  getServer(): Server<WsDataType> | undefined {
    return this.server;
  }

  /**
   * Make the next `start()` bind an ephemeral port, whatever port the options,
   * `PORT` or the config name. `createTestApp({ app })` calls it on the servers
   * of the application a project composes, so its test never collides with a
   * running server.
   *
   * @internal
   */
  bindEphemeralPort(): void {
    this.options = { ...this.options, port: 0 };
  }

  /** Whether this server derives HEAD responses from framework GET routes. */
  servesImplicitHead(): boolean {
    return this.resolveHttpMethodsConfig().head;
  }

  async generate(app: Module): Promise<GenerateResult> {
    const logger = useLogger('@putnami/application');
    const debug = app.buildOptions?.debug;
    const log = debug ? (msg: string) => logger.debug(`HttpPlugin.generate: ${msg}`) : undefined;
    const httpRoutes = this.buildGeneratedHttpRoutes();
    // The serve entrypoint and its ./serve export belong to the application's
    // workload, never to a test app.
    if (app.buildOptions?.writeServeExport === false) {
      return { httpRoutes };
    }

    const { generateServeFiles } = await import('./http-serve-gen');
    const result = generateServeFiles(log);
    return { ...(result.exports ? { exports: result.exports } : {}), httpRoutes };
  }

  private buildGeneratedHttpRoutes(): GeneratedHttpRoute[] {
    type RouteGroup = Omit<GeneratedHttpRoute, 'methods'> & { methods: Set<string> };
    const grouped = new Map<string, RouteGroup>();
    const add = (path: string, methods: readonly string[]) => {
      const normalized = normalizeGeneratedHttpRoutePath(path);
      const key = `${normalized.match}\0${normalized.path}`;
      let group = grouped.get(key);
      if (!group) {
        group = {
          ...normalized,
          methods: new Set<string>(),
          publicEdge: true,
          provenance: { package: '@putnami/application', sourceKind: 'manual' },
        };
        grouped.set(key, group);
      }
      for (const method of methods) group.methods.add(method);
    };

    const implicitHead = this.servesImplicitHead();
    for (const route of this._routeEntries) {
      add(route.path, route.method === 'GET' && implicitHead ? ['GET', 'HEAD'] : [route.method]);
    }
    for (const route of this._nativeRoutes) {
      add(route.path, route.method ? [route.method] : METHODLESS_NATIVE_HTTP_METHODS);
    }

    return [...grouped.values()].map((route) => ({ ...route, methods: [...route.methods].sort() }));
  }

  private resolveHttpMethodsConfig(): { head: boolean; options: boolean; trace: boolean } {
    const secureByDefault = this.options.secure !== false;
    return this.options.httpMethods === undefined && !secureByDefault
      ? { head: false, options: false, trace: false }
      : resolveHttpMethodsOptions(this.options.httpMethods);
  }
}

export function http(options: ServerOptions = {}): HttpPlugin {
  return new HttpPlugin(options);
}

function formatAllowHeader(methods: string[]): string {
  const allow = new Set(methods);
  if (allow.has('GET')) {
    allow.add('HEAD');
  }
  allow.add('OPTIONS');
  return [...allow].join(', ');
}

function createJsonErrorResponse(status: number, error: string, headers?: HeadersInit): Response {
  return new Response(JSON.stringify({ error, statusCode: status }), {
    status,
    headers: { 'Content-Type': 'application/json', ...(headers || {}) },
  });
}

/** The params a wildcard route reads from a request's URL path; see {@link NativeEndpoint.rest}. */
type RestParams = NonNullable<NativeEndpoint['rest']>;

const NATIVE_PARAM_RE = /\[([^\]]+)\]/g;

/** Convert a Putnami route path (`/users/[id]`) to Bun's native router syntax (`/users/:id`). */
function toBunPath(path: string): string {
  let p = path.trim();
  if (p === '') {
    p = '/';
  } else if (p[0] !== '/') {
    p = `/${p}`;
  }
  return p.replace(NATIVE_PARAM_RE, ':$1');
}

/** Coerce a native responder into a Bun route value: a raw static `Response`, or a handler wrapper. */
function toBunNativeValue(responder: NativeResponder): Response | ((req: Request) => Response | Promise<Response>) {
  if (responder instanceof Response) {
    return responder;
  }
  if (responder instanceof HttpResponse) {
    // Materialise once; copy() so a responder reused across routes isn't consumed.
    return responder.copy().get();
  }
  return (req: Request) => {
    const result = responder(req);
    return result instanceof Promise ? result.then(toNativeResponse) : toNativeResponse(result);
  };
}

function toNativeResponse(result: Response | HttpResponse): Response {
  return result instanceof HttpResponse ? result.get() : result;
}

/** The WebSocket lifecycle methods: a route of one of them makes the server take WebSocket upgrades. */
const WEBSOCKET_METHODS: ReadonlySet<string> = new Set(['OPEN', 'MESSAGE', 'CLOSE']);

/**
 * The Bun route handler of an endpoint: it hands Bun's match to the
 * compiled route or to the pipeline, or the request alone when the JS router
 * could answer it differently (see `buildNativeRoutes`).
 */
function nativeEndpointHandler(
  endpoint: NativeEndpoint,
  serveRequest: ServeRequest,
  compiled: CompiledServe | undefined,
  heads: ReadonlyMap<NativeEndpoint, CompiledServe>,
  negotiate: boolean,
  rewrites: readonly unknown[],
  rewritten: (req: Request) => boolean,
  matchAll: (req: Request) => HandlerResult<RouteHandler<HttpRequestContext>>[],
): BunNativeHandler {
  const { method, match, slashes, hasParams, checkedParams, shadowed, rest } = endpoint;
  // No Accept header refuses a route that declares no media type or `*​/*`, nor
  // any route of a server that does not negotiate: a compiled route then reads
  // no header to match.
  const answersAnyAccept = !negotiate || match.accept.size === 0 || match.accept.has('*/*');
  return (req, server) => {
    // A rewrite may route the request elsewhere: the pipeline rewrites it and the JS router matches it.
    if (rewrites.length !== 0 && rewritten(req)) return serveRequest(req, server);
    // Bun serves HEAD from the GET route: its compiled HEAD answers it, when
    // it has one, and the pipeline derives it otherwise.
    let serve = compiled;
    if (req.method !== method) {
      const head = req.method === 'HEAD' ? heads.get(endpoint) : undefined;
      if (head === undefined) return serveRequest(req, server);
      serve = head;
    }
    // Bun hands a route only a target that spells it (`/health`, with a
    // query or in absolute form); `//health`, `/./health`, `/h%65alth` or
    // `/HEALTH` go to fetch (bun-router.test.ts). A route Bun matches reads
    // no URL: Bun builds `req.url` on each read, and the context reads it on
    // demand. Bun's decoded params stand when the JS router reads them the
    // same way, and no other route may match the path.
    let params: Record<string, string> | undefined;
    if (rest !== undefined) {
      // A wildcard route reads the path the JS router reads.
      params = rest(pathnameOf(req.url));
      if (params === undefined) return serveRequest(req, server);
    } else if (hasParams) {
      params = (req as Request & { params: Record<string, string> }).params;
      if (checkedParams.length > 0 && !paramsAgree(params, checkedParams)) return serveRequest(req, server);
      if (shadowed !== undefined && (shadowed === true || shadowed(params))) return serveRequest(req, server);
    } else if (shadowed === true) {
      // A static route another route also matches: the JS router's whole match on its path, in its order.
      const matched = matchAll(req);
      return matched.length === 0 ? serveRequest(req, server) : serveRequest(req, server, matched, undefined, method);
    }
    if (serve !== undefined && answersAnyAccept) return serve(req, server, params);
    const accepted = acceptScore(match.accept, requestAcceptOf(negotiate ? req.headers.get('Accept') : null));
    if (accepted === 0) return serveRequest(req, server);
    if (serve !== undefined) return serve(req, server, params);
    const matched = [
      {
        route: match.route,
        handler: match.handler,
        accept: match.accept,
        statusCode: match.statusCode,
        params,
        score: slashes * 10 * accepted,
        headMeta: match.headMeta,
        csrfExempt: match.csrfExempt,
        minimal: match.minimal,
        securityHeaders: match.securityHeaders,
        firstPartyErrors: match.firstPartyErrors,
        maxBodySizeBytes: match.maxBodySizeBytes,
      },
    ];
    // The context takes the method read here.
    return serveRequest(req, server, matched, undefined, method);
  };
}
