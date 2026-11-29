import { type HttpRequestContext, HttpResponse, type RouteHandler } from '@putnami/application';
import { getHttpStatusText, HttpException, shouldExposeErrorStack } from '@putnami/runtime';
import type { StaticHandlerContext } from 'react-router';
import { isRouteErrorResponse, UNSAFE_ErrorResponseImpl } from 'react-router';
import { LOADER_THROWN_HEADER } from '../shared/client-redirect';

/** Whether a loader error is a 4xx `HttpException`: an answer the loader chose, not a failure. */
export function isClientErrorException(error: unknown): boolean {
  if (!(error instanceof HttpException)) return false;
  const status = error.getStatus();
  return status >= 400 && status < 500;
}

/**
 * Gives each loader error what the loader endpoint answers for the same throw
 * on a client navigation, so a full page load, its hydration payload and a
 * pre-rendered page carry no more than that answer, with the same status:
 *
 * - a 4xx or 5xx `HttpException`: React Router keeps it as an unknown error and
 *   computes a 500, so it becomes the route error response of its status, with
 *   {@link loaderErrorData} as its `data`, which the not-found and error
 *   boundaries render;
 * - a thrown `HttpResponse` that is no redirect: the route error response of its
 *   status and body, as React Router makes of a thrown web `Response`;
 * - any other error, unless `exposeErrors` holds: the route error response of a
 *   500 with the generic projection, `Internal Server Error` and nothing the
 *   error carries, as the endpoint answers it in production.
 *
 * The router status follows the first error as React Router computes it. Live
 * SSR runs it after it records the errors themselves, with `exposeErrors` set in
 * development, where an unexpected error keeps its message; a static render
 * runs it on the build-time query without, so no message reaches a prebuilt page.
 */
export async function answerLoaderExceptions(
  context: StaticHandlerContext | Response,
  options: { exposeErrors: boolean },
): Promise<void> {
  if (context instanceof Response || !context.errors) return;
  let converted = false;
  const errors: Record<string, unknown> = {};
  for (const [routeId, error] of Object.entries(context.errors)) {
    const answer = await loaderErrorAnswer(error, options.exposeErrors);
    errors[routeId] = answer ?? error;
    if (answer) converted = true;
  }
  if (!converted) return;
  context.errors = errors;
  const first = Object.values(errors)[0];
  context.statusCode = isRouteErrorResponse(first) ? first.status : 500;
}

/** The route error response that replaces a loader error, or `undefined` to keep it. */
async function loaderErrorAnswer(error: unknown, exposeErrors: boolean): Promise<unknown> {
  // An answer the router already made: a thrown `Response` or `data()`, or a
  // route that does not match. Its status line carries the status table's text,
  // as the endpoint's does, never a text the loader set.
  if (isRouteErrorResponse(error)) {
    // A status outside the table answers `Error`, as the client loader does.
    const statusText = getHttpStatusText(error.status) ?? 'Error';
    if ((error as { internal?: boolean }).internal || error.statusText === statusText) return undefined;
    return new UNSAFE_ErrorResponseImpl(error.status, statusText, error.data);
  }
  // An exception with a status below 400 is not an error answer.
  if (error instanceof HttpException && error.getStatus() >= 400) {
    // Only the projection reaches the browser: the exception's details stay on
    // the server.
    const data = loaderErrorData(error);
    return new UNSAFE_ErrorResponseImpl(data.statusCode, data.error, data);
  }
  // A redirect leaves before the render (see `handleStaticContext`).
  if (error instanceof HttpResponse) return followedRedirect(error) ? undefined : await respondedError(error);
  if (exposeErrors) return undefined;
  const data = unexpectedLoaderErrorData();
  return new UNSAFE_ErrorResponseImpl(data.statusCode, data.error, data);
}

/**
 * The route error response of a thrown `HttpResponse`, read as React Router
 * reads a thrown web `Response`: its JSON body for a JSON content type, its
 * text otherwise.
 */
async function respondedError(thrown: HttpResponse): Promise<unknown> {
  const response = thrown.copy().get();
  const status = response.status;
  const statusText = getHttpStatusText(status) ?? 'Error';
  try {
    const contentType = response.headers.get('Content-Type');
    const data =
      contentType && /\bapplication\/json\b/.test(contentType)
        ? response.body == null
          ? null
          : await response.json()
        : await response.text();
    return new UNSAFE_ErrorResponseImpl(status, statusText, data);
  } catch {
    // An unreadable body answers its status alone.
    return new UNSAFE_ErrorResponseImpl(status, statusText, null);
  }
}

/**
 * The `data` of a loader error the server did not expect, in production: the
 * status text of a 500 alone, which the client builds from the endpoint's
 * `{ error: 'Internal Server Error' }` answer.
 */
export function unexpectedLoaderErrorData(): LoaderErrorData {
  const statusText = getHttpStatusText(500) ?? 'Internal Server Error';
  return { statusCode: 500, error: statusText, message: statusText };
}

/** What a failed loader shows the browser: the `data` of its route error response. */
export interface LoaderErrorData {
  statusCode: number;
  error: string;
  message: string;
}

/**
 * Projects a loader `HttpException` onto what reaches the browser, on a full
 * page load (the hydration payload), on a pre-rendered page (the static
 * render) and on a client navigation (the loader endpoint's body) alike: its status, the status text of the status table
 * (the exception's name for a status outside it), and its message. A response
 * built on an `Error` answers the status text instead: the cause's message,
 * which `HttpException` takes as its own, may carry a driver's detail. The rest
 * of `getResponse()` stays on the server.
 *
 * @param exception - The exception the loader threw, with a status of 400 or more.
 * @returns The projection, the same on both paths.
 */
export function loaderErrorData(exception: HttpException): LoaderErrorData {
  const status = exception.getStatus();
  const statusText = getHttpStatusText(status) ?? exception.name;
  // Fails closed: the cause's message may change after the exception took it.
  const message = exception.getResponse() instanceof Error ? statusText : exception.message;
  return { statusCode: status, error: statusText, message };
}

/** The statuses React Router follows as a redirect, with a `Location`. */
const REDIRECT_STATUSES = new Set([301, 302, 303, 307, 308]);

/** The statuses a response carries no body with. */
const NULL_BODY_STATUSES = new Set([101, 204, 205, 304]);

/**
 * The redirect a thrown `HttpResponse` makes, read as React Router reads a
 * thrown `Response`, or `undefined` when it makes none: a status React Router
 * follows, with a location whatever the case of its header name. The redirect
 * names its location in `Location`, so `HttpResponse.redirected` holds, and
 * keeps every other header.
 */
export function followedRedirect(response: HttpResponse): HttpResponse | undefined {
  if (response.status === undefined || !REDIRECT_STATUSES.has(response.status)) return undefined;
  const entries = response.rawHeaderEntries();
  const location = entries.find(([name]) => name.toLowerCase() === 'location')?.[1];
  if (!location) return undefined;
  if (response.redirected) return response;
  const redirect = HttpResponse.redirect(location, response.status as 301 | 302 | 303 | 307 | 308);
  for (const [name, value] of entries) if (name.toLowerCase() !== 'location') redirect.pushHeader(name, value);
  return redirect;
}

/**
 * The `HttpResponse` of a web `Response` a loader returned or threw: a redirect
 * (a status React Router follows, with a location) with its location, status
 * and every other header, `Set-Cookie` included; anything else with its status,
 * headers and body.
 */
export function fromWebResponse(response: Response): HttpResponse {
  const location = response.headers.get('Location');
  const redirect =
    location && REDIRECT_STATUSES.has(response.status)
      ? HttpResponse.redirect(location, response.status as 301 | 302 | 303 | 307 | 308)
      : undefined;
  const headers: [string, string][] = [];
  response.headers.forEach((value, name) => {
    if (name === 'set-cookie' || (redirect && name === 'location')) return;
    headers.push([name, value]);
  });
  // Each cookie stays its own header: joined, a browser keeps the first alone.
  for (const cookie of response.headers.getSetCookie()) headers.push(['set-cookie', cookie]);
  if (!redirect) return new HttpResponse(response.body ?? undefined, { status: response.status, headers });
  for (const [name, value] of headers) redirect.pushHeader(name, value);
  return redirect;
}

/** A `data()` value of React Router, which a loader throws as a route error response. */
interface ThrownData {
  type: 'DataWithResponseInit';
  data: unknown;
  init: ResponseInit | null;
}

/** Whether `value` is a `data()` value, recognized as React Router recognizes it. */
function isThrownData(value: unknown): value is ThrownData {
  return (
    typeof value === 'object' &&
    value !== null &&
    'data' in value &&
    'init' in value &&
    (value as { type?: unknown }).type === 'DataWithResponseInit'
  );
}

/**
 * The answer of a response a loader threw, as the loader endpoint sends it, or
 * `undefined` when `error` is none. React Router makes a route error response of
 * a thrown `Response` that is no redirect, and of `data()`, whatever their
 * status; the endpoint answers their status and body, marked with
 * {@link LOADER_THROWN_HEADER} so the client loader throws them as the same. A
 * redirect is unmarked: the client follows it.
 */
function thrownResponse(error: unknown): HttpResponse | undefined {
  let response: HttpResponse;
  if (error instanceof Response) response = fromWebResponse(error);
  else if (error instanceof HttpResponse) response = followedRedirect(error) ?? error.copy();
  else if (isRouteErrorResponse(error)) response = jsonAnswer(error.status, error.data);
  else if (isThrownData(error) && !(error.data instanceof Error))
    response = jsonAnswer(error.init?.status ?? 500, error.data);
  else return undefined;
  return followedRedirect(response) ? response : response.pushHeader(LOADER_THROWN_HEADER, '1');
}

/** A JSON answer of `data` with `status`; `undefined` answers `null`, a null-body status nothing. */
function jsonAnswer(status: number, data: unknown): HttpResponse {
  if (NULL_BODY_STATUSES.has(status)) return new HttpResponse(undefined, { status });
  return HttpResponse.json(data === undefined ? null : data, { status });
}

/**
 * What the loader endpoint answers for an `HttpException` below 400, which a
 * full page load treats as an unexpected error: a 500 with its message and stack
 * in development, as the dispatcher answers an unexpected error, and the generic
 * body otherwise.
 */
function unexpectedEndpointBody(exception: HttpException, exposeErrors: boolean): unknown {
  return exposeErrors ? { error: exception.message, stack: exception.stack } : { error: 'Internal Server Error' };
}

/**
 * Makes the loader endpoint answer every loader throw as a full page load
 * renders it:
 *
 * - an `HttpException` of 400 or more answers {@link loaderErrorData} instead of
 *   its `getResponse()`, as a full page load gives it to the error boundary;
 * - an `HttpException` below 400 is no error answer: it answers the 500 of an
 *   unexpected error, as on a full page load;
 * - a thrown response (a `Response`, an `HttpResponse` or `data()`) that is no
 *   redirect answers its status and body, which the client loader throws as the
 *   route error response a full page load renders (see {@link thrownResponse});
 * - a redirect goes on to the client loader as one it can follow, every header
 *   kept.
 *
 * An exception still goes through the dispatcher as any route's does: it is
 * recorded as the request error, and the `onError` handler answers it first
 * when it returns a response. A thrown response is the answer the loader chose,
 * as on a full page load: it answers the request, with no error recorded, logged
 * or passed to `onError`. Wraps the loader alone, inside its route middleware:
 * an exception the middleware throws answers as on the page route. API
 * `endpoint()` routes do not use it.
 *
 * The development rule is read once, when the route is registered.
 *
 * @param handler - The loader endpoint handler, without its middleware.
 * @returns The same handler, with every throw answered as a full page load renders it.
 */
export function projectedLoaderErrors(handler: RouteHandler): RouteHandler {
  const exposeErrors = shouldExposeErrorStack();
  return async (ctx: HttpRequestContext) => {
    try {
      return await handler(ctx);
    } catch (error) {
      const responded = thrownResponse(error);
      if (responded) {
        if (followedRedirect(responded)) throw responded;
        return responded;
      }
      // `data()` of an error: React Router keeps the error itself.
      const failure = isThrownData(error) ? error.data : error;
      if (failure instanceof HttpException) {
        (ctx as ProjectingContext).__httpExceptionBody =
          failure.getStatus() >= 400
            ? { exception: failure, body: loaderErrorData(failure) }
            : { exception: failure, body: unexpectedEndpointBody(failure, exposeErrors), status: 500 };
      }
      throw failure;
    }
  };
}

/**
 * The dispatcher's slot for the body a route answers for its own `HttpException`,
 * read by `HttpDispatcher.handleError` (`application/src/http/http-dispatcher.ts`):
 * renaming it on one side alone sends the loader's `getResponse()`, details
 * included, to the browser.
 */
type ProjectingContext = HttpRequestContext & {
  __httpExceptionBody?: { exception: unknown; body: unknown; status?: number };
};
