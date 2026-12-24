import type { HttpMiddleware, HttpMiddlewareInput } from './http-middleware.type';
import { HttpResponse } from './http-response';
import { middlewareFormOf } from './middleware-form';

/**
 * The middleware `.use()` registers for `middleware`: a fetch `Response` it
 * answers or throws is read as the {@link HttpResponse} it gives, status, headers and
 * body kept, so the middlewares around it read it as any other answer. A
 * middleware built from a form answers an HttpResponse already and is
 * registered as it is; any other keeps its name and the markers set on it,
 * such as the routes it acts on.
 */
export function answeringNatively(middleware: HttpMiddlewareInput): HttpMiddleware {
  if (middlewareFormOf(middleware as HttpMiddleware) !== undefined) return middleware as HttpMiddleware;
  const answering: HttpMiddleware = (ctx, next) => {
    let answer: ReturnType<HttpMiddlewareInput>;
    try {
      answer = middleware(ctx, next);
    } catch (error) {
      return Promise.reject(asHttpResponse(error));
    }
    // A middleware that broke its contract and returned a plain value still works.
    return answer instanceof Promise
      ? answer.then(asHttpResponse, rethrowNatively)
      : Promise.resolve(asHttpResponse(answer));
  };
  // Its name, which diagnostics give, and the markers it carries under a string or a symbol key stay on it.
  Object.defineProperty(answering, 'name', { value: middleware.name });
  return Object.assign(answering, middleware);
}

/** `value`, a fetch `Response` read as the {@link HttpResponse} it gives. */
export function asHttpResponse<T>(value: T | Response): T | HttpResponse {
  return value instanceof Response ? HttpResponse.from(value) : value;
}

/** Throws `error`, a fetch `Response` as the {@link HttpResponse} it gives. */
function rethrowNatively(error: unknown): never {
  throw asHttpResponse(error);
}
