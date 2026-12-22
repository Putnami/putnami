import type { Context, HttpException } from '@putnami/runtime';
import type { Principal } from '../security/security.types';
import type { HttpMethod } from './http-method.type';
import type { HttpResponse } from './http-response';
import type { HandlerResult } from './router';
import type { RouteHandler } from './route.type';

export type Server = {
  upgrade<T = undefined>(
    request: Request,
    options?: {
      headers?: HeadersInit;
      data?: T;
    },
  ): boolean;
  /** Bun-specific: resolve client IP from the underlying socket. */
  requestIP?(req: Request): { address: string } | undefined;
};

/**
 * The request context every handler and middleware receives.
 *
 * This is the public, supported surface. Framework-internal plumbing (cached
 * route matches, captured errors, response callbacks, the forwarded
 * Authorization header) is intentionally NOT part of this type — it lives on
 * {@link HttpRequestContextInternal}, which is not exported from the package.
 *
 * A handler may write any key on its context except `handleEvent` and the
 * names that start with an underscore, which the framework uses. The context
 * is the listener object on its client's signal, and the signal calls
 * `handleEvent` when the client leaves: a handler that writes it stops the
 * request's cancellation.
 */
export type HttpRequestContext = Context & {
  /**
   * The URL the request is routed and handled at. A request rewrite replaces
   * its path; `req.url` keeps the URL the client sent.
   */
  url: string;
  /**
   * Whether the server that serves the request rewrites requests
   * (`http().rewrite()`): a path its routes do not name may still be served.
   */
  readonly hasRewrites?: boolean;
  method: HttpMethod;
  headers: Headers;
  req: Request;
  server?: Server;
  route?: string;
  /**
   * The route's path parameters, always defined: an empty object on a route
   * without parameters and on a request no route matched. Read a value with
   * the bracket form, `ctx.params['id']`. The empty object is one frozen object
   * shared by every such request: assign a new object, `ctx.params = { ...ctx.params, x }`,
   * rather than mutate it.
   */
  params: Record<string, string>;
  statusCode?: number;
  queryParams: () => Record<string, string>;
  /**
   * The parsed request body: JSON as sent, and a form as a `FormBody`, where
   * a name sent several times reads as the list of its values.
   */
  body: <T>() => Promise<T | undefined>;
  secured: () => boolean;
  host: () => string;
  domain: () => string;
  path: () => string;
  query: () => string;

  /**
   * Optional authenticated principal set by auth middleware: typed well-known
   * claims plus any other claim by key (the {@link Principal} index signature
   * keeps existing `ctx.user['someClaim']` readers working).
   */
  user?: Principal;

  /**
   * Hands work to run once the response is handed to the server, while a
   * streamed body may still stream: an audit record, a cache eviction, an
   * outgoing call. The work runs in registration order, inside
   * the request's context (its logger and trace), before the request's DI
   * scope closes; a failure is logged and never changes the response. A
   * graceful stop waits for pending work within its drain deadline.
   */
  defer: (task: () => unknown) => void;

  /**
   * Abort request processing and respond with given status.
   * @throws HttpAbortException
   */
  throw: (status: number, message?: string) => never;
};

/**
 * @internal Framework-internal augmentation of {@link HttpRequestContext}.
 *
 * Carries the mutable plumbing the dispatcher, middleware, and cookie layer
 * use to coordinate request handling. Kept out of the public `HttpRequestContext`
 * so user code neither sees nor depends on these fields. Not re-exported from
 * the package barrel.
 */
export type HttpRequestContextInternal = HttpRequestContext & {
  /** Raw HTTP response owns the request scope until EOF or cancellation. */
  __rawHttpStreamResponse?: boolean;
  /** Raw Authorization header, captured for downstream service-to-service forwarding. */
  __authorizationHeader?: string;

  /** Identity resolvers captured during the HTTP upgrade and replayed for a bounded WS init frame. */
  __identityResolvers?: Array<
    (context: HttpRequestContext, next: () => Promise<HttpResponse | undefined>) => Promise<HttpResponse | undefined>
  >;

  /** Error caught during request handling, available for middleware logging. */
  __requestError?: unknown;

  /** Whether the request completion middleware already emitted the terminal error. */
  __requestErrorLogged?: boolean;

  /** Ends the request now: aborts its signal with a `TimeoutError`, once its deadline passed. */
  __endRequest?: () => void;

  /** Response transform callbacks (e.g. Set-Cookie) applied before the response is sent. */
  __callbacks?: ((r: HttpResponse) => HttpResponse)[];

  /** Cached route match results to avoid double lookup. */
  __matchedHandlers?: HandlerResult<RouteHandler<HttpRequestContext>>[];

  /** Whether the matched route is a first-party `api({ client })` endpoint — see `RouteOptions.firstPartyErrors`. */
  __firstPartyErrors?: boolean;

  /** The dispatcher serving the request: {@link answerRouteError} answers an error through it. */
  __dispatcher?: {
    answerError(e: unknown, context: HttpRequestContext): Promise<HttpResponse>;
    answerRefusal(e: unknown, context: HttpRequestContext): Promise<HttpResponse | undefined>;
  };

  /**
   * The request's body limit in bytes, `0` for none: the server's, or the
   * matched route's own `maxBodySizeBytes`. `ctx.body()` and the CSRF
   * form-token read take it.
   */
  __maxBodySizeBytes?: number;

  /**
   * The 413 of a body over the request's limit: its `Content-Length` was over
   * it, or a read of the body passed it. The dispatcher answers it in place
   * of the handler. Set by `boundRequestBody`.
   */
  __bodyRefusal?: HttpException;

  /**
   * The body a route answers for one `HttpException` it threw, in place of its
   * `getResponse()`, when `onError` answers nothing: a page or layout loader
   * endpoint of `@putnami/web` sets it to the projection a full page load shows
   * (`projectedLoaderErrors` in `web/src/ssr/loader-exceptions.ts`): renaming it on one
   * side alone sends the loader's `getResponse()`, details included, to the browser.
   * `status`, when set, answers in place of the exception's own status.
   */
  __httpExceptionBody?: { exception: unknown; body: unknown; status?: number };

  /**
   * Aborted when the HTTP plugin serving this request begins draining: a
   * graceful stop, a scale to zero, an instance replacement. A negotiated SSE
   * stream ends with no terminal on it, so its consumer reads an interruption
   * and continues on another instance. A WebSocket conversation upgraded from
   * this request ends with its shutdown terminal. Owned by the serving plugin,
   * never by a route: a scanned route folder is shared by every instance in a
   * process.
   */
  __drain?: AbortSignal;
};
