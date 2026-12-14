import type { HttpMiddleware } from './http-middleware.type';

/**
 * Whether a middleware lets a request through untouched, read from the
 * native `Request` alone, before any context is built: `true` only when the
 * middleware would pass it, `false` when it may not (the request then keeps
 * the pipeline, which runs the middleware). Internal: Bun's route table reads
 * it to answer a method a path does not serve (405) without the chain.
 */
export type RequestPasses = (req: Request) => boolean;

/** `Symbol.for` keeps the mark readable across two copies of the framework. */
const REQUEST_PASSES = Symbol.for('putnami.http.middleware.requestPasses');

type MarkedMiddleware = HttpMiddleware & { [REQUEST_PASSES]?: RequestPasses };

/** Records on `middleware` how it reads, from the native request alone, a request it lets through. */
export function markRequestPasses(middleware: HttpMiddleware, passes: RequestPasses): void {
  (middleware as MarkedMiddleware)[REQUEST_PASSES] = passes;
}

/** How `middleware` reads, from the native request alone, a request it lets through, when it is marked. */
export function requestPassesOf(middleware: HttpMiddleware): RequestPasses | undefined {
  return (middleware as MarkedMiddleware)[REQUEST_PASSES];
}
