import type { HttpRequestContext } from '../http/http-context.type';

/**
 * The requests whose refusal keeps its protocol's own form: a gRPC or Connect
 * stream and a first-party WebSocket admission project the refusal's status
 * into their protocol, so the server's `onError` does not reshape it.
 */
const PROTOCOL_REFUSALS = new WeakSet<object>();

/**
 * Marks `ctx` as a request whose `.secure()` refusal keeps its protocol's own
 * form, never reshaped by the server's `onError`.
 */
export function keepProtocolRefusal(ctx: HttpRequestContext): void {
  PROTOCOL_REFUSALS.add(ctx);
}

/** Whether `.secure()` refuses `ctx` in its protocol's own form. */
export function keepsProtocolRefusal(ctx: HttpRequestContext): boolean {
  return PROTOCOL_REFUSALS.has(ctx);
}
