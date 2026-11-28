import type { HttpRequestContext, RouteHandler } from '@putnami/application';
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
 * Answers a 4xx or 5xx `HttpException` a loader threw with its own status:
 * React Router keeps it as an unknown error and computes a 500, so each one is
 * replaced by the route error response of its status, which the not-found and
 * error boundaries render, with `{ statusCode, error, message }` as its
 * `data`, and the router status follows the first error as React Router
 * computes it. Live SSR runs it after it records the exception itself as the
 * request error; a static render runs it on the build-time query.
 */
export function answerLoaderExceptions(context: StaticHandlerContext | Response): void {
  if (context instanceof Response || !context.errors) return;
  let converted = false;
  const errors: Record<string, unknown> = {};
  for (const [routeId, error] of Object.entries(context.errors)) {
    // An exception with a status below 400 is not an error answer.
    if (error instanceof HttpException && error.getStatus() >= 400) {
      // Only the projection reaches the hydration payload or the static page,
      // the same body the loader endpoint answers on a client navigation: the
      // exception's details stay on the server.
      const data = loaderErrorData(error);
      errors[routeId] = new UNSAFE_ErrorResponseImpl(data.statusCode, data.error, data);
      converted = true;
    } else {
      errors[routeId] = error;
    }
  }
  if (!converted) return;
  context.errors = errors;
  const first = Object.values(errors)[0];
  context.statusCode = isRouteErrorResponse(first) ? first.status : 500;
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
