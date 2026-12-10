import type { HttpRequestContext } from './http-context.type';
import type { HttpMethod } from './http-method.type';
import type { HttpMiddleware } from './http-middleware.type';
import type { MiddlewareForm } from './middleware-form';
import { withoutBody } from './http-methods.middleware';
import type { HttpResponse } from './http-response';
import { PROBLEM_JSON, statusProblem } from './problem-details';
import type { RouteTraits } from './route-scope';
import { type BodilessSecurityHeaders, bodilessSecurityHeadersOf } from './security-headers-bodiless';
import { securedRequest } from './url.scanner';

/**
 * Bun's route table answers HEAD, OPTIONS and a method a path does not serve
 * with no middleware chain, when the chain would add nothing to the answer
 * the methods middleware or the server gives: no middleware but the security
 * headers acts on those requests. The answers are those of the pipeline:
 * HEAD runs the GET route's compiled function and strips its answer's body
 * where the methods middleware strips it; OPTIONS is 204 with `Allow` and the
 * security headers; a wrong method is 405 with `Allow`.
 */

/** The traits of a request no route matches at `route` (an implicit HEAD or OPTIONS, a wrong method). */
export function unmatchedTraits(method: string, route: string): RouteTraits {
  return { method, route, minimal: false, securityHeaders: true, csrfExempt: false };
}

/**
 * The security headers of the answers to a request with these acting
 * middlewares: `null` when none acts but `methods` (the methods middleware),
 * those of the one security headers middleware that acts besides it, or
 * `undefined` when any other middleware acts, or two security headers
 * middlewares: the request keeps the pipeline.
 */
export function onlySecurityHeaders(
  acting: readonly HttpMiddleware[],
  methods: HttpMiddleware | undefined,
): BodilessSecurityHeaders | null | undefined {
  let headers: BodilessSecurityHeaders | null = null;
  for (const middleware of acting) {
    if (middleware === methods) continue;
    const bodiless = bodilessSecurityHeadersOf(middleware);
    if (bodiless === undefined || headers !== null) return undefined;
    headers = bodiless;
  }
  return headers;
}

/**
 * The OPTIONS answer at a path whose methods give `allow`: 204 with `Allow`
 * and the security headers, built for a request, and, when the headers do not
 * depend on the request's scheme (no HSTS), as one static `Response` Bun can
 * serve as is.
 */
export function nativeOptionsAnswer(
  allow: string,
  security: BodilessSecurityHeaders | null,
): { readonly answer: (req: Request) => Response; readonly static?: Response } {
  const init = (secured: boolean): ResponseInit =>
    Object.freeze({
      status: 204,
      headers: [['Allow', allow], ...(security?.headers(secured) ?? [])] as [string, string][],
    });
  const plain = init(false);
  if (security === null || !security.schemeDependent) {
    return { answer: () => new Response(null, plain), static: new Response(null, plain) };
  }
  const secured = init(true);
  return { answer: (req) => new Response(null, securedRequest(req.url, req) ? secured : plain) };
}

/**
 * The 405 answer at a path whose methods give `allow`, as the server answers
 * a request no handler answered: JSON, or problem details when the app opted
 * in. Built for each request: Bun would add an `ETag` to a static `Response`
 * with a body.
 */
export function nativeWrongMethodAnswer(allow: string, problemDetails: boolean): (req: Request) => Response {
  const body = problemDetails
    ? JSON.stringify(statusProblem(405))
    : JSON.stringify({ error: 'Method Not Allowed', statusCode: 405 });
  const init: ResponseInit = Object.freeze({
    status: 405,
    headers: [
      ['Content-Type', problemDetails ? PROBLEM_JSON : 'application/json'],
      ['Allow', allow],
    ] as [string, string][],
  });
  return () => new Response(body, init);
}

/**
 * The innermost form of a HEAD request served by its GET route: the GET
 * answer, with no body, as the methods middleware derives it; an error goes
 * on unchanged.
 */
export const HEAD_FORM: MiddlewareForm<unknown> = Object.freeze({
  option: 'http({ httpMethods: { head } })',
  leave: (ctx: HttpRequestContext, response: HttpResponse | undefined) => {
    // The request is a HEAD again once the GET handler answered, as on the pipeline.
    (ctx as { method: HttpMethod }).method = 'HEAD';
    return response && withoutBody(response);
  },
}) as MiddlewareForm<unknown>;
