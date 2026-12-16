import { randomHex, requestTraceId } from '../telemetry/client-telemetry';

/** The W3C Trace Context Level 2 response header every response carries (telemetry/request-logs). */
export const TRACE_RESPONSE_HEADER = 'traceresponse';

/** The longest incoming legacy request id a record carries as `request_id`, in bytes. */
export const MAX_REQUEST_ID_BYTES = 128;

/** The slot of a request that holds its ids, once taken. */
const TRACE_IDS = Symbol('putnami.requestTraceIds');

type TracedRequest = Request & { [TRACE_IDS]?: RequestTraceIds };

/**
 * The W3C ids a request takes at entry (telemetry/request-logs): the trace id
 * of a valid traceparent, else of X-Cloud-Trace-Context, else a random one,
 * and a random span id. Its server span, when telemetry records one, adopts
 * both and sets `sampled`.
 */
export class RequestTraceIds {
  /** Whether the request's server span is sampled: the traceresponse flags. */
  sampled = false;

  constructor(
    readonly traceId: string,
    readonly spanId: string,
  ) {}

  /** The request's traceresponse value: 00-<trace id>-<span id>-<flags>. */
  get header(): string {
    return `00-${this.traceId}-${this.spanId}-${this.sampled ? '01' : '00'}`;
  }
}

/**
 * The ids of `req`, taken on the first call and held by the request, so its
 * context, its records and its response share them. `headers` are the
 * request's headers when the caller already read them: Bun builds them on
 * each first read.
 */
export function traceIdsOf(req: Request, headers?: Headers): RequestTraceIds {
  const traced = req as TracedRequest;
  const held = traced[TRACE_IDS];
  if (held !== undefined) return held;
  const ids = new RequestTraceIds(requestTraceId(headers ?? req.headers) ?? randomHex(16), randomHex(8));
  traced[TRACE_IDS] = ids;
  return ids;
}

/**
 * `response` with the traceresponse header of `req`: the same response, or a
 * copy when its headers are immutable. A request whose ids nothing read takes
 * them here, as the header alone: no span recorded them, so it is unsampled.
 */
export function withTraceResponse(req: Request, response: Response): Response {
  const held = (req as TracedRequest)[TRACE_IDS];
  const value =
    held !== undefined ? held.header : `00-${requestTraceId(req.headers) ?? randomHex(16)}-${randomHex(8)}-00`;
  try {
    response.headers.set(TRACE_RESPONSE_HEADER, value);
    return response;
  } catch {
    // A response another fetch answered holds immutable headers.
    const copy = new Response(response.body, response);
    copy.headers.set(TRACE_RESPONSE_HEADER, value);
    return copy;
  }
}

type BunHandler = (req: Request, server: never) => Response | Promise<Response | undefined> | undefined;

/** `handler`, whose responses carry the traceresponse header of their request. */
export function tracedHandler<H extends BunHandler>(handler: H): H {
  const traced = (req: Request, server: never) => {
    const answer = handler(req, server);
    if (answer instanceof Response) return withTraceResponse(req, answer);
    // A WebSocket upgrade answers nothing.
    if (answer === undefined) return answer;
    return answer.then((response) => (response === undefined ? response : withTraceResponse(req, response)));
  };
  return traced as H;
}

/**
 * A Bun route value whose responses carry the traceresponse header: a handler
 * wrapped, a method table of handlers. A static value, a Response or an HTML
 * bundle, stays as it is: Bun serves it with its ETag and answers a matching
 * If-None-Match with 304, and the same bytes to every request.
 */
function tracedRouteValue(value: unknown): unknown {
  if (typeof value === 'function') return tracedHandler(value as BunHandler);
  if (typeof value === 'object' && value !== null && Object.getPrototypeOf(value) === Object.prototype) {
    const byMethod: Record<string, unknown> = {};
    for (const [method, answer] of Object.entries(value)) byMethod[method] = tracedRouteValue(answer);
    return byMethod;
  }
  return value;
}

/** Bun's route table `routes`, each of whose responses carries the traceresponse header. */
export function tracedRoutes<T extends Record<string, unknown>>(routes: T): T {
  const traced: Record<string, unknown> = {};
  for (const [path, value] of Object.entries(routes)) traced[path] = tracedRouteValue(value);
  return traced as T;
}
