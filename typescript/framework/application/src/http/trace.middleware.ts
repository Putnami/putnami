import type { HttpMiddleware } from '.';
import { HttpResponse } from './http-response';
import { MAX_REQUEST_ID_BYTES } from './trace-ids';

/**
 * Creates a middleware that echoes a correlation ID in X-Correlation-ID: the
 * incoming value, else the request's trace id (telemetry/request-logs). It
 * leaves the trace id the records carry as it is: they carry an incoming
 * value other than the trace id, of at most 128 bytes, as `request_id`.
 */
export const TraceMiddleware = (): HttpMiddleware => {
  return async (ctx, next) => {
    const incoming = ctx.req.headers.get('X-Correlation-ID');
    const traceId = ctx.traceId;
    if (incoming && incoming !== traceId && incoming.length <= MAX_REQUEST_ID_BYTES) {
      ctx.requestId = incoming;
    }
    const echoed = incoming || traceId;

    let res = await next();

    // Propagate the correlation ID in response headers
    if (res instanceof HttpResponse && echoed) {
      res = res.setHeader('X-Correlation-ID', echoed);
    }

    return res;
  };
};
