import type { HttpMiddleware } from './http-middleware.type';

/**
 * The security headers a security headers middleware adds to an answer that
 * has no body, no header of its own and no CSP script source: `headers` for a
 * request secured or not, which differ only when `schemeDependent` (HSTS is
 * on). Internal: Bun's route table reads it to answer OPTIONS.
 */
export interface BodilessSecurityHeaders {
  readonly schemeDependent: boolean;
  headers(secured: boolean): readonly (readonly [string, string])[];
}

/** `Symbol.for` keeps the mark readable across two copies of the framework. */
const BODILESS_HEADERS = Symbol.for('putnami.http.securityHeaders.bodiless');

type MarkedSecurityHeaders = HttpMiddleware & { [BODILESS_HEADERS]?: BodilessSecurityHeaders };

/** Records on a security headers middleware the headers it adds to a bodiless answer. */
export function markBodilessSecurityHeaders(middleware: HttpMiddleware, headers: BodilessSecurityHeaders): void {
  (middleware as MarkedSecurityHeaders)[BODILESS_HEADERS] = headers;
}

/** The headers `middleware` adds to a bodiless answer, when it is a security headers middleware. */
export function bodilessSecurityHeadersOf(middleware: HttpMiddleware): BodilessSecurityHeaders | undefined {
  return (middleware as MarkedSecurityHeaders)[BODILESS_HEADERS];
}
