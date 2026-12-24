import { HttpException, NotAcceptableException, runInContext, tryContext, useLogger } from '@putnami/runtime';
import { stableWireCode } from '../api/route/error-codes';
import { asHttpResponse } from './answering-natively';
import { negotiateResponse, negotiatesJson } from './content-negotiation';
import { acceptsHtml, devErrorsEnabled, renderDevErrorPage } from './dev-error-page';
import type { RouteContinuation } from './compiled-route';
import { type EndpointAnswer, endpointAnswerOf } from './endpoint-answer';
import { buildHttpContext, NO_PARAMS, requestSecured } from './http-context.builder';
import type { HttpRequestContext, HttpRequestContextInternal, Server } from './http-context.type';
import { HttpResponse } from './http-response';
import { getHttpStatusText } from './http-status.type';
import { jsonResponse, sharedInit } from './response-init';
import {
  answersProblemDetails,
  type ProblemScope,
  problemDetailsBody,
  problemResponse,
  refusal,
  statusProblem,
} from './problem-details';
import type { RouteController } from './route.controller';
import type { HandlerResult } from './router';
import type { RouteHandler } from './route.type';

/**
 * A function that intercepts and optionally transforms errors.
 *
 * Return a value to use as the response body, or `undefined` to fall through
 * to the default error handling. Throwing from the handler replaces the
 * original error.
 */
export type ErrorHandler = (error: unknown, ctx: HttpRequestContext) => unknown;

/** Dispatches incoming HTTP requests to matched route handlers, with error handling and content negotiation. */
export class HttpDispatcher {
  errorHandler?: ErrorHandler;
  /** The requests whose errors answer RFC 9457 problem details; unset, every error keeps its default envelope. */
  problemDetails?: ProblemScope;

  /**
   * Whether an error answer exposes its details: the development rule, read once
   * when the server starts, so no request reads the environment.
   */
  readonly devErrors = devErrorsEnabled();

  /**
   * Whether an object answer takes the format the request's `Accept` header
   * asks for; `false` answers JSON and reads no header: the server's
   * `contentNegotiation` option.
   */
  contentNegotiation = true;

  /**
   * Whether a handler runs inside the request's async context, where
   * `useContext()` reads it: the server's `asyncContext` option. `false`
   * enters no async context for a handler.
   */
  asyncContext = true;

  constructor(private router: RouteController<HttpRequestContext>) {}

  /** Builds an HTTP context from a raw request and dispatches it through the router. */
  async dispatch(req: Request, server: Server): Promise<undefined | HttpResponse> {
    const httpContext = buildHttpContext<HttpRequestContextInternal>({ req, server });
    return this.handle(httpContext);
  }

  /**
   * Match route and populate context with route/params.
   * Call this before running middlewares to give them access to routing info.
   * Caches the matched handlers on the context so handle() can reuse them.
   */
  matchRoute(httpContext: HttpRequestContextInternal): void {
    this.useMatch(httpContext, this.router.find(httpContext));
  }

  /**
   * Records `handlers` as the request's match, as {@link matchRoute} does with
   * the router's: a route Bun's native router matched arrives with its match.
   */
  useMatch(httpContext: HttpRequestContextInternal, handlers: HandlerResult<RouteHandler<HttpRequestContext>>[]): void {
    httpContext.__matchedHandlers = handlers;
    httpContext.__dispatcher = this;
    if (handlers.length > 0) {
      const first = handlers[0];
      httpContext.route = first.route;
      httpContext.params = first.params ?? NO_PARAMS;
      httpContext.statusCode = first.statusCode;
      httpContext.__firstPartyErrors = first.firstPartyErrors;
    }
  }

  /** Iterates through matched handlers until one produces a response, populating route context on each attempt. */
  handle(httpContext: HttpRequestContextInternal): Promise<undefined | HttpResponse> {
    httpContext.__dispatcher = this;
    let handlers: HandlerResult<RouteHandler<HttpRequestContext>>[];
    let alreadyInContext: boolean;
    try {
      // Reuse cached match from matchRoute() if available, otherwise find fresh
      handlers = httpContext.__matchedHandlers ?? this.router.find(httpContext);
      // The HTTP plugin already wraps the whole request in runInContext(httpContext),
      // so re-entering AsyncLocalStorage with the same store per handler is redundant.
      // Only establish the context here when called outside one (e.g. the standalone
      // dispatch() entrypoint used by gRPC / testing).
      alreadyInContext = !this.asyncContext || tryContext() === httpContext;
    } catch (error) {
      return Promise.reject(error);
    }
    // A body over the request's limit is refused in place of the handler.
    const refusal = httpContext.__bodyRefusal;
    if (refusal !== undefined && handlers.length > 0) {
      return this.handleError(refusal, httpContext).then((r) => flushContext(httpContext, r));
    }
    // One candidate, inside the request's context: no loop and no async frame of its own.
    if (handlers.length === 1 && alreadyInContext) {
      useCandidate(httpContext, handlers[0]);
      return this.runHandler(handlers[0].handler, httpContext).catch(skipNotAcceptable);
    }
    return this.handleEach(httpContext, handlers, alreadyInContext);
  }

  /**
   * Runs the one handler of a route compiled at start, inside the request's
   * context, as {@link handle} runs a single candidate, and hands its answer
   * to `continuation` in the same continuation: at once, with no promise,
   * when the handler answers at once. An error past the dispatcher's own
   * answer goes to `continuation.failed`. An endpoint is called through its
   * parts, so its empty answer adds no promise either.
   */
  runRoute<A>(
    httpContext: HttpRequestContextInternal,
    handler: RouteHandler<HttpRequestContext>,
    continuation: RouteContinuation<A>,
  ): A | Promise<Awaited<A>> {
    httpContext.__dispatcher = this;
    // A body over the request's limit is refused in place of the handler.
    const refusal = httpContext.__bodyRefusal;
    if (refusal !== undefined) return this.routeError(refusal, httpContext, continuation);
    const parts = endpointAnswerOf(handler as RouteHandler);
    const call = parts === undefined ? handler : (parts.inner as RouteHandler<HttpRequestContext>);
    let result: ReturnType<RouteHandler<HttpRequestContext>>;
    try {
      result = call(httpContext);
    } catch (e) {
      return this.routeError(e, httpContext, continuation);
    }
    if (isThenable(result)) {
      return Promise.resolve(result).then(
        (value) => this.routeValue(parts, value, httpContext, continuation),
        (e: unknown) => this.routeError(e, httpContext, continuation),
      ) as Promise<Awaited<A>>;
    }
    return this.routeValue(parts, result, httpContext, continuation);
  }

  /**
   * The answer of a compiled route's handler that gave `value`, as `runHandler` wraps and flushes it.
   * A generated route calls it with its endpoint's parts.
   *
   * @internal
   */
  routeValue<A>(
    parts: EndpointAnswer | undefined,
    value: unknown,
    httpContext: HttpRequestContextInternal,
    continuation: RouteContinuation<A>,
  ): A | Promise<Awaited<A>> {
    let wrapped: HttpResponse | Response | undefined;
    try {
      const answer = parts === undefined ? value : parts.answer(httpContext, value);
      // A JSON value nothing reads after the handler, or one whose headers
      // the forms after it add are known at start: its native answer at once,
      // with no HttpResponse in between.
      const fixed = continuation.jsonHeaders;
      wrapped =
        (continuation.native === true || fixed !== undefined) &&
        answersJsonNatively(answer, httpContext, this.contentNegotiation)
          ? fixed === undefined
            ? jsonResponse(answer, 200)
            : Response.json(
                answer,
                sharedInit(
                  fixed.secured !== fixed.plain && requestSecured(httpContext) ? fixed.secured : fixed.plain,
                  200,
                ),
              )
          : wrapResponse(answer, httpContext, this.contentNegotiation);
    } catch (e) {
      return this.routeError(e, httpContext, continuation);
    }
    if (wrapped instanceof Response) return continuation.answered(httpContext, wrapped);
    let flushed: HttpResponse | undefined;
    try {
      flushed = flushRequest(httpContext, wrapped);
    } catch (e) {
      return continuation.failed(httpContext, e);
    }
    return continuation.answered(httpContext, flushed);
  }

  /**
   * The answer of a compiled route's handler that failed with `e`, as `runHandler` answers it.
   *
   * @internal
   */
  routeError<A>(
    e: unknown,
    httpContext: HttpRequestContextInternal,
    continuation: RouteContinuation<A>,
  ): Promise<Awaited<A>> {
    // exception: an error answer that waits: its continuations carry the request
    return this.handleError(e, httpContext).then(
      (answer) => {
        let flushed: HttpResponse | undefined;
        try {
          flushed = flushRequest(httpContext, answer);
        } catch (x) {
          return continuation.failed(httpContext, x);
        }
        return continuation.answered(httpContext, flushed);
      },
      (x: unknown) => continuation.failed(httpContext, x),
    ) as Promise<Awaited<A>>;
  }

  private async handleEach(
    httpContext: HttpRequestContextInternal,
    handlers: HandlerResult<RouteHandler<HttpRequestContext>>[],
    alreadyInContext: boolean,
  ): Promise<undefined | HttpResponse> {
    for (let i = 0; i < handlers.length; i++) {
      const handlerResult = handlers[i];
      useCandidate(httpContext, handlerResult);

      const handler = handlerResult.handler;
      try {
        const res = alreadyInContext
          ? await this.runHandler(handler, httpContext)
          : await runInContext(httpContext, this.runHandler, handler, httpContext);
        if (res) {
          return res;
        }
      } catch (e) {
        if (!(e instanceof NotAcceptableException)) {
          throw e;
        }
      }
    }

    return undefined;
  }

  /**
   * Runs one handler and wraps its result, or answers its error. A handler
   * that answers synchronously goes through no async frame.
   */
  private runHandler = <CONTEXT extends HttpRequestContext = HttpRequestContext>(
    handler: RouteHandler<CONTEXT>,
    context: CONTEXT,
  ): Promise<HttpResponse | undefined> => {
    const answerError = (e: unknown) => this.handleError(e, context).then((r) => flushContext(context, r));
    let result: ReturnType<RouteHandler<CONTEXT>>;
    try {
      result = handler(context);
    } catch (e) {
      return answerError(e);
    }
    if (isThenable(result)) {
      return Promise.resolve(result).then((value) => {
        let wrapped: HttpResponse | undefined;
        try {
          wrapped = wrapResponse(value, context, this.contentNegotiation);
        } catch (e) {
          return answerError(e);
        }
        return flushContext(context, wrapped);
      }, answerError);
    }
    let wrapped: HttpResponse | undefined;
    try {
      wrapped = wrapResponse(result, context, this.contentNegotiation);
    } catch (e) {
      return answerError(e);
    }
    try {
      return Promise.resolve(flushContext(context, wrapped));
    } catch (e) {
      return Promise.reject(e);
    }
  };

  /**
   * Calls the user's error handler for an error whose request already ended:
   * the answer stays 408. Returns whether the handler answered the error.
   */
  private async notifyErrorHandler(e: unknown, context: HttpRequestContext): Promise<boolean> {
    if (!this.errorHandler) return false;
    try {
      return (await this.errorHandler(e, context)) !== undefined;
    } catch (handlerError) {
      useLogger().error('Error handler threw:', handlerError);
      return false;
    }
  }

  /**
   * The answer to a route's error, as this dispatcher answers a handler that
   * throws it: the request records it, the error handler answers it first, and
   * the default answer follows. A handler that answers several parts of one
   * request apart, such as the route data endpoint of `@putnami/web`, answers
   * each part's error this way through {@link answerRouteError}.
   */
  answerError(e: unknown, context: HttpRequestContext): Promise<HttpResponse> {
    return this.handleError(e, context);
  }

  /**
   * The response the error handler answers to a refusal the framework writes
   * itself, such as the 401 or 403 of `.secure()`, or `undefined` when there is
   * no handler, or it answers no `HttpResponse` or fetch `Response`, or it throws: the
   * refusal then keeps its default body. A catch-all handler that returns a
   * plain body for every error therefore never turns a refusal into a 500.
   */
  async answerRefusal(e: unknown, context: HttpRequestContext): Promise<HttpResponse | undefined> {
    if (!this.errorHandler) return undefined;
    try {
      const result = asHttpResponse(await this.errorHandler(e, context));
      return result instanceof HttpResponse ? result : undefined;
    } catch (handlerError) {
      useLogger().error('Error handler threw:', handlerError);
      return undefined;
    }
  }

  private async handleError(thrown: unknown, context: HttpRequestContext): Promise<HttpResponse> {
    const e = asHttpResponse(thrown);
    // The request ended (it passed its timeout or its client left): the HTTP
    // plugin answers 408. Work that stopped with it did not fail; any other
    // error is still the handler's own failure: it is recorded, passed to the
    // error handler and logged as it would be during the request.
    if (requestEnded(context) && !(e instanceof HttpResponse)) {
      if (!isRequestStop(e, context)) {
        recordRequestError(context, e);
        const answered = await this.notifyErrorHandler(e, context);
        if (!answered && !(e instanceof HttpException)) useLogger().error(e);
      }
      return refusal(context, 408, { error: 'Request Timeout', statusCode: 408 });
    }
    recordRequestError(context, e);

    // Give the user's error handler first chance
    if (this.errorHandler) {
      try {
        const result = asHttpResponse(await this.errorHandler(e, context));
        if (result !== undefined) {
          // If the handler already returned an HttpResponse, honour its status.
          // Otherwise wrap as JSON 500 so error responses never accidentally 200.
          if (result instanceof HttpResponse) {
            return result;
          }
          return HttpResponse.json(result, { status: 500 });
        }
      } catch (handlerError) {
        // Error handler itself threw — log and fall through to defaults
        useLogger().error('Error handler threw:', handlerError);
      }
    }

    // Intentional HttpResponse (e.g. redirect()) — return as-is, not an error
    if (e instanceof HttpResponse) {
      return e;
    }

    // Dev error page — rich HTML overlay for browser requests in development
    if (this.devErrors && acceptsHtml(context)) {
      return renderDevErrorPage(e, context);
    }
    const problem = answersProblemDetails(this.problemDetails, context);
    if (e instanceof HttpException) {
      const status = e.getStatus();
      const own = (context as HttpRequestContextInternal).__httpExceptionBody;
      if (own && own.exception === e) {
        return HttpResponse.json(own.body, { status: own.status ?? status });
      }
      if (problem) {
        return problemResponse(
          status,
          problemDetailsBody(e, status, (context as HttpRequestContextInternal).__firstPartyErrors === true),
        );
      }
      if ((context as HttpRequestContextInternal).__firstPartyErrors) {
        return HttpResponse.json(firstPartyErrorBody(e, status), { status });
      }
      return HttpResponse.json(e.getResponse(), { status });
    }
    useLogger().error(e);
    if (problem) {
      return problemResponse(500, statusProblem(500, this.devErrors && e instanceof Error ? e.message : undefined));
    }
    const body = this.devErrors
      ? {
          error: e instanceof Error ? e.message : String(e),
          stack: e instanceof Error ? e.stack : undefined,
        }
      : { error: 'Internal Server Error' };
    return HttpResponse.json(body, { status: 500 });
  }
}

const REQUEST_STOP_NAMES = new Set(['AbortError', 'TimeoutError', 'QueryAbortError', 'ClientCanceledError']);

/** The parts of a request context that tell whether the request ended. */
export interface RequestEnd {
  readonly signal?: AbortSignal;
  readonly deadlineAt?: number;
}

/**
 * Tells whether the request ended: its signal aborted (its client left or it
 * passed its timeout), or its deadline passed. A client call bound by the
 * deadline can stop a moment before the timeout fires: the request then ends
 * here, and its signal aborts at once, so the rest of its work stops too.
 */
export function requestEnded(request: RequestEnd | undefined): boolean {
  if (request?.signal?.aborted) return true;
  if (request?.deadlineAt === undefined || Date.now() < request.deadlineAt) return false;
  (request as { __endRequest?: () => void }).__endRequest?.();
  return true;
}

/**
 * Tells whether `error` is the stop of a request that ended: the reason of its
 * aborted signal, or an abort, timeout, query abort or canceled client call,
 * directly or as the `cause` of the error thrown. A client call that met its
 * deadline counts too when the request ended at its own deadline. Any other
 * error is a failure of its own, even when the request ended before it was thrown.
 */
export function isRequestStop(error: unknown, request: RequestEnd | undefined): boolean {
  if (!requestEnded(request)) return false;
  const reason: unknown = request?.signal?.aborted ? request.signal.reason : undefined;
  const timedOut =
    (request?.deadlineAt !== undefined && Date.now() >= request.deadlineAt) ||
    (reason as { name?: unknown } | undefined)?.name === 'TimeoutError';
  let current: unknown = error;
  for (let depth = 0; depth < 8 && current; depth++) {
    if (reason !== undefined && current === reason) return true;
    if (typeof current !== 'object') return false;
    const name = (current as { name?: unknown }).name;
    if (typeof name === 'string' && REQUEST_STOP_NAMES.has(name)) return true;
    if (timedOut && name === 'ClientDeadlineError') return true;
    current = (current as { cause?: unknown }).cause;
  }
  return false;
}

/**
 * The answer the dispatcher serving `context` gives to a route that throws
 * `error`, `onError` first, or `undefined` for a context no dispatcher serves,
 * such as one a test builds.
 */
export function answerRouteError(context: HttpRequestContext, error: unknown): Promise<HttpResponse> | undefined {
  return (context as HttpRequestContextInternal).__dispatcher?.answerError(error, context);
}

/**
 * Records `error` as the error of the request `context` serves. When the response
 * status is 500 or more, the request log line of `LoggerMiddleware` carries it.
 */
export function recordRequestError(context: HttpRequestContext, error: unknown): void {
  (context as HttpRequestContextInternal).__requestError = error;
}

/** The first-party client-contract error envelope — identical in shape to `go/framework/errors/http.go`'s `HTTPErrorBody`. */
interface FirstPartyErrorBody {
  readonly code: string;
  readonly error: string;
  readonly message: string;
  readonly details?: unknown;
}

/**
 * Projects an `HttpException` into the first-party envelope: a stable wire `code`
 * (`stableWireCode`), the canonical HTTP status phrase as `error` (matching Go's
 * `WriteHTTPError`, which always uses `http.StatusText(status)` rather than a
 * caller-supplied description), the exception's own `message`, and — when the
 * exception was constructed with a plain details object rather than a string —
 * that object (minus the `statusCode`/`message`/`error` fields `createBody` adds)
 * as `details`.
 */
function firstPartyErrorBody(e: HttpException, status: number): FirstPartyErrorBody {
  const code = stableWireCode(e.code, status);
  const error = getHttpStatusText(status) ?? e.name;
  const response = e.getResponse();
  if (typeof response === 'object' && response !== null) {
    const {
      statusCode: _statusCode,
      message: _message,
      error: _error,
      ...details
    } = response as Record<string, unknown>;
    if (Object.keys(details).length > 0) {
      return { code, error, message: e.message, details };
    }
  }
  return { code, error, message: e.message };
}

/**
 * Wrap handler return value into HttpResponse.
 * - HttpResponse: return as-is
 * - fetch Response: the HttpResponse it gives
 * - string: wrap as text response
 * - object/array: negotiate content type based on Accept header, or JSON when `negotiate` is false
 * - undefined: return as-is (no response)
 */
const wrapResponse = (result: unknown, context: HttpRequestContext, negotiate: boolean): HttpResponse | undefined => {
  if (result === undefined || result === null) {
    return undefined;
  }
  if (result instanceof HttpResponse) {
    return result;
  }
  if (result instanceof Response) {
    return HttpResponse.from(result);
  }
  if (typeof result === 'string') {
    return new HttpResponse(result);
  }
  // Object, array, or other — negotiate based on Accept header
  if (!negotiate) return HttpResponse.json(result);
  return negotiateResponse(result, context.headers.get('Accept'));
};

/**
 * Whether `answer` is a value {@link wrapResponse} answers as JSON with
 * status 200 and its `Content-Type` alone, for a request whose response no
 * callback changes: an object, an array, a number or a boolean, with the
 * negotiation off or an `Accept` it answers with JSON at once. A string, an
 * `HttpResponse`, a fetch `Response`, and a value JSON cannot serialize keep `wrapResponse`.
 */
function answersJsonNatively(answer: unknown, context: HttpRequestContextInternal, negotiate: boolean): boolean {
  const kind = typeof answer;
  if (kind === 'object') {
    if (answer === null || answer instanceof HttpResponse || answer instanceof Response) return false;
  } else if (kind !== 'number' && kind !== 'boolean') {
    return false;
  }
  if ((context as ContextWithCallback).__callbacks !== undefined) return false;
  return !negotiate || negotiatesJson(context.headers.get('Accept'));
}

/** The request's response callbacks applied to `r`, read from the request's own context. */
const flushContext = <R = undefined | HttpResponse | Promise<HttpResponse>>(context: object, r: R | undefined): R => {
  const cbs = (context as ContextWithCallback).__callbacks;
  if (cbs && r instanceof HttpResponse) {
    let rh = r as HttpResponse;
    for (let i = 0; i < cbs.length; i++) rh = cbs[i](rh);

    return rh as R;
  }

  return r as R;
};

type ContextWithCallback = {
  __callbacks?: ((r: HttpResponse) => HttpResponse)[];
};

/**
 * The request's response callbacks applied to `r`, read from the request's
 * own context; a callback that refuses the request's Accept leaves it
 * unanswered, as {@link skipNotAcceptable} does for a single candidate.
 */
function flushRequest(httpContext: HttpRequestContextInternal, r: HttpResponse | undefined): HttpResponse | undefined {
  const cbs = (httpContext as ContextWithCallback).__callbacks;
  if (!cbs || !(r instanceof HttpResponse)) return r;
  try {
    let rh = r;
    for (let i = 0; i < cbs.length; i++) rh = cbs[i](rh);
    return rh;
  } catch (e) {
    if (e instanceof NotAcceptableException) return undefined;
    throw e;
  }
}

/** Records `candidate` as the handler the request now tries. */
function useCandidate(
  httpContext: HttpRequestContextInternal,
  candidate: HandlerResult<RouteHandler<HttpRequestContext>>,
): void {
  httpContext.route = candidate.route;
  httpContext.params = candidate.params ?? NO_PARAMS;
  httpContext.statusCode = candidate.statusCode;
  httpContext.__firstPartyErrors = candidate.firstPartyErrors;
}

/** A candidate that refused the request's Accept leaves it unanswered, as the next candidate would. */
function skipNotAcceptable(e: unknown): undefined {
  if (e instanceof NotAcceptableException) return undefined;
  throw e;
}

function isThenable(value: unknown): value is PromiseLike<unknown> {
  return (
    value instanceof Promise ||
    (typeof value === 'object' && value !== null && typeof (value as PromiseLike<unknown>).then === 'function')
  );
}
