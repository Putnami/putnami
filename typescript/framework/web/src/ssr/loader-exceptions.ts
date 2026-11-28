import { type HttpRequestContext, HttpResponse, type RouteHandler } from '@putnami/application';
import { getHttpStatusText, HttpException } from '@putnami/runtime';
import type { StaticHandlerContext } from 'react-router';
import { isRouteErrorResponse, UNSAFE_ErrorResponseImpl } from 'react-router';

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
  if (error instanceof HttpResponse) return error.redirected ? undefined : await respondedError(error);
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

/**
 * The `HttpResponse` of a web `Response` a loader returned or threw: a redirect
 * with its location and status, anything else with its status, headers and body.
 */
export function fromWebResponse(response: Response): HttpResponse {
  const location = response.headers.get('Location');
  if (location && response.status >= 300 && response.status < 400) {
    return HttpResponse.redirect(location, response.status as 301 | 302 | 307 | 308);
  }
  const headers: [string, string][] = [];
  response.headers.forEach((value, name) => {
    headers.push([name, value]);
  });
  return new HttpResponse(response.body ?? undefined, { status: response.status, headers });
}

/**
 * Makes the HTTP dispatcher answer an `HttpException` of 400 or more that a
 * page or layout loader throws with {@link loaderErrorData} instead of its
 * `getResponse()`, as a full page load gives it to the error boundary. The
 * exception still goes through the dispatcher as any route's does: it is
 * recorded as the request error, and the `onError` handler answers it first
 * when it returns a response. Wraps the loader alone, inside its route
 * middleware: an exception the middleware throws answers as on the page route.
 * API `endpoint()` routes do not use it.
 *
 * @param handler - The loader endpoint handler, without its middleware.
 * @returns The same handler, with its `HttpException` answered as its projection.
 */
export function projectedLoaderErrors(handler: RouteHandler): RouteHandler {
  return async (ctx: HttpRequestContext) => {
    try {
      return await handler(ctx);
    } catch (error) {
      // A response the loader threw is the answer it chose, as on a full page
      // load: it answers the request, with no error recorded, logged or passed to
      // `onError`. A redirect goes on to the client loader as one it can follow.
      const responded = error instanceof Response ? fromWebResponse(error) : error;
      if (responded instanceof HttpResponse) {
        if (responded.redirected) throw responded;
        return responded;
      }
      if (error instanceof HttpException && error.getStatus() >= 400) {
        (ctx as ProjectingContext).__httpExceptionBody = { exception: error, body: loaderErrorData(error) };
      }
      throw error;
    }
  };
}

/**
 * The dispatcher's slot for the body a route answers for its own `HttpException`,
 * read by `HttpDispatcher.handleError` (`application/src/http/http-dispatcher.ts`):
 * renaming it on one side alone sends the loader's `getResponse()`, details
 * included, to the browser.
 */
type ProjectingContext = HttpRequestContext & { __httpExceptionBody?: { exception: unknown; body: unknown } };
