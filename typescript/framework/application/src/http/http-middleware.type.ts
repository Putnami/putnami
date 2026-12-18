import type { HttpRequestContext } from './http-context.type';
import type { HttpResponse } from './http-response';

/** An async function that intercepts HTTP requests, optionally delegating to the next middleware in the chain. */
export type HttpMiddleware = (
  context: HttpRequestContext,
  next: () => Promise<HttpResponse | undefined>,
) => Promise<HttpResponse | undefined>;

/**
 * A middleware as `.use()` takes it: it may answer a fetch `Response`, which
 * answers as returned, status, headers and body kept; the middlewares around
 * it read it as the {@link HttpResponse} it gives (see `answeringNatively`).
 */
export type HttpMiddlewareInput = (
  context: HttpRequestContext,
  next: () => Promise<HttpResponse | undefined>,
) => Promise<HttpResponse | Response | undefined>;
