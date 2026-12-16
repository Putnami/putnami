import { type HttpException, PayloadTooLargeException } from '@putnami/runtime';
import { namesClose, spareBody } from './answer-before-close';
import { markBodyLengthChecked } from './http-context.builder';
import type { HttpRequestContextInternal } from './http-context.type';
import type { HandlerResult } from './router';

/**
 * The refusal of a request body over `limit` bytes: the 413 every read of the
 * body answers, whose wire code is `http.payload_too_large`.
 */
export function bodyTooLarge(limit: number): HttpException {
  return new PayloadTooLargeException(`Payload Too Large: body exceeds ${limit} bytes`);
}

/** Whether `limit` bounds a body: a positive, finite byte count. `0`, a negative or an infinite limit bounds none. */
function bounds(limit: number | undefined): limit is number {
  return limit !== undefined && limit > 0 && limit !== Number.POSITIVE_INFINITY;
}

/**
 * The body limit of a request the router matched to `handlers`: the route's
 * own `maxBodySizeBytes`, or `serverLimit`. A request with several candidates
 * takes the largest, and none when one candidate sets none.
 */
export function routeBodyLimit(handlers: readonly HandlerResult<unknown>[] | undefined, serverLimit: number): number {
  if (handlers === undefined || handlers.length === 0) return serverLimit;
  let limit = 0;
  for (let i = 0; i < handlers.length; i++) {
    const own = handlers[i].maxBodySizeBytes ?? serverLimit;
    if (!bounds(own)) return 0;
    if (own > limit) limit = own;
  }
  return limit;
}

/** The body readers of a request, each replaced by its bounded counterpart. */
const BODY_READERS = ['arrayBuffer', 'blob', 'bytes', 'formData', 'json', 'text'] as const;

/**
 * Bounds every read of `req`'s body at `limit` bytes, in place: the request
 * keeps its identity, which `server.requestIP` and `server.upgrade` read.
 * Its body becomes a stream that counts the bytes it passes and errors with
 * the 413 past `limit`, cancelling the rest of the upload; `body`, `clone()`
 * and each reader (`formData()`, `text()`, `json()`, `arrayBuffer()`...)
 * read that stream. The first refusal is recorded on `ctx`.
 *
 * The stream reads the native body only once something reads it. A request
 * that closes its connection keeps the rest of its native body readable when
 * the bound refuses it or its reader cancels it: the server reads that rest
 * before it answers (`answer-before-close.ts`), so its close sends no reset.
 */
function boundBody(
  ctx: HttpRequestContextInternal,
  req: Request,
  body: ReadableStream<Uint8Array>,
  limit: number,
): void {
  let total = 0;
  let reader: ReadableStreamDefaultReader<Uint8Array> | undefined;
  /** Stops reading the native body: releases it on a request that closes its connection, cancels it otherwise. */
  const stop = (reason: unknown): Promise<void> => {
    if (namesClose(req.headers.get('connection'))) {
      reader?.releaseLock();
      spareBody(req);
      return Promise.resolve();
    }
    return (reader ?? body).cancel(reason);
  };
  const counted = new ReadableStream<Uint8Array>(
    {
      async pull(controller) {
        reader ??= body.getReader();
        const item = await reader.read();
        if (item.done) {
          controller.close();
          return;
        }
        total += item.value.byteLength;
        if (total > limit) {
          const refusal = bodyTooLarge(limit);
          if (ctx.__bodyRefusal === undefined) ctx.__bodyRefusal = refusal;
          controller.error(refusal);
          await stop(refusal).catch(() => {});
          return;
        }
        controller.enqueue(item.value);
      },
      cancel: stop,
    },
    // Nothing is read before a reader asks.
    { highWaterMark: 0 },
  );
  readThrough(req, counted);
}

/**
 * Refuses every read of `req`'s body with `refusal`, in place, without
 * reading a byte of it: its `Content-Length` was already over the limit.
 */
function refuseBody(req: Request, refusal: HttpException): void {
  spareBody(req);
  readThrough(
    req,
    new ReadableStream<Uint8Array>({
      start(controller) {
        controller.error(refusal);
      },
    }),
  );
}

/**
 * Redefines `req`'s `body`, `bodyUsed`, `clone()` and body readers, as own
 * properties, to read `stream` in place of the native body.
 */
function readThrough(req: Request, stream: ReadableStream<Uint8Array>): void {
  const bounded = new Request(req.url, {
    method: req.method,
    headers: req.headers,
    body: stream,
    duplex: 'half',
  } as RequestInit);
  const properties: PropertyDescriptorMap = {
    body: { get: () => bounded.body, configurable: true },
    bodyUsed: { get: () => bounded.bodyUsed, configurable: true },
    clone: { value: () => bounded.clone(), configurable: true, writable: true },
  };
  for (const reader of BODY_READERS) {
    properties[reader] = {
      value: () => (bounded[reader] as () => Promise<unknown>).call(bounded),
      configurable: true,
      writable: true,
    };
  }
  Object.defineProperties(req, properties);
}

/** The limit {@link boundRequestBody} holds a request matched to `handlers` to. */
function requestBodyLimit(handlers: readonly HandlerResult<unknown>[] | undefined, serverLimit: number): number {
  return handlers !== undefined && handlers.length === 1 && handlers[0].maxBodySizeBytes === undefined
    ? serverLimit
    : routeBodyLimit(handlers, serverLimit);
}

/**
 * The option whose limit {@link boundRequestBody} holds the body of a request
 * matched to `handlers` to: `server`, `http({ maxBodySizeBytes })`, or
 * `route`, the route's own `maxBodySizeBytes`, also when it lifts the
 * server's bound. `undefined` when neither bounds it: the call changes
 * nothing a read of the body sees.
 */
export function requestBodyBound(
  handlers: readonly HandlerResult<unknown>[] | undefined,
  serverLimit: number,
): 'server' | 'route' | undefined {
  const limit = requestBodyLimit(handlers, serverLimit);
  if (!bounds(limit) && !bounds(serverLimit)) return undefined;
  return limit === serverLimit ? 'server' : 'route';
}

/**
 * Bounds the body of a request the server serves, before any middleware or
 * handler reads it, whatever API reads it: `ctx.body()`, or `ctx.req`'s own
 * `formData()`, `text()`, `json()`, `arrayBuffer()` or `body` stream.
 *
 * - A `Content-Length` within the limit costs one comparison: the server
 *   reads no more than the length it announced, and `ctx.body()` does not
 *   check it again.
 * - A `Content-Length` over the limit is refused at once: the dispatcher
 *   answers 413 in place of the handler, and a middleware's read fails with
 *   the same 413 without reading a byte.
 * - A body without a length (chunked, or HTTP/2) is counted as it streams,
 *   and its read fails with the 413 at the limit.
 *
 * GET and HEAD carry no body the server reads. The route's own
 * `maxBodySizeBytes`, else `serverLimit`, is the limit; `0` lifts it. The
 * context's `ctx.body()` and the CSRF form-token read take the same limit.
 */
export function boundRequestBody(ctx: HttpRequestContextInternal, serverLimit: number): void {
  const method = ctx.method;
  if (method === 'GET' || method === 'HEAD') return;
  const limit = requestBodyLimit(ctx.__matchedHandlers, serverLimit);
  if (limit !== serverLimit) ctx.__maxBodySizeBytes = limit;
  if (!bounds(limit)) return;
  const length = ctx.headers.get('content-length');
  if (length !== null) {
    const declared = Number(length);
    if (declared <= limit) {
      // Only a length of digits is a length `body()` need not check again.
      if (declared >= 0 && Number.isInteger(declared) && length !== '') markBodyLengthChecked(ctx);
      return;
    }
    const refusal = bodyTooLarge(limit);
    ctx.__bodyRefusal = refusal;
    refuseBody(ctx.req, refusal);
    return;
  }
  const req = ctx.req;
  const body = req.body;
  if (body === null) return;
  boundBody(ctx, req, body, limit);
}
