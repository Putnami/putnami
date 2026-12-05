/**
 * Sub-resource spans: the spans of the calls a service makes outside itself —
 * an outbound HTTP request ({@link tracedFetch}), an object storage operation,
 * an event publish. Each is the child of the active span and follows the
 * telemetry protocol's conventions (`span-conventions.ts`). Outside a span
 * nothing is recorded, and in an unsampled trace nothing is either.
 */

import {
  type ActiveTelemetrySpan,
  activeTelemetryContext,
  startTelemetrySpan,
  telemetryContextSampled,
} from './client-telemetry';
import { httpClientSpan, type SpanShape, transportErrorTypeOf } from './span-conventions';

/** How a sub-resource call ended: its value, or the error it threw. */
export type SubResourceOutcome<T> = { readonly value: T } | { readonly error: unknown };

/**
 * Runs a call to a sub-resource in a child span of the active span, and
 * records it with the shape `describe` returns once the call settles.
 *
 * Outside a span the call runs with no span, as `action(undefined)`. Inside
 * one, `action` receives the started span, whose context it can propagate
 * (for example into the attributes of an event), and runs as that span's
 * parent, so a nested sub-resource call becomes its child. `describe` is
 * called only when the trace is sampled; a `describe` that throws drops the
 * span and never the call's own outcome.
 */
export async function traceSubResource<T>(
  kind: 'client' | 'producer',
  action: (span: ActiveTelemetrySpan | undefined) => Promise<T>,
  describe: (outcome: SubResourceOutcome<T>) => SpanShape,
): Promise<T> {
  if (!activeTelemetryContext()) return action(undefined);
  const span = startTelemetrySpan({ name: kind, kind });
  const finish = (outcome: SubResourceOutcome<T>): void => {
    if (!telemetryContextSampled(span.context)) return;
    let shape: SpanShape;
    try {
      shape = describe(outcome);
    } catch {
      return;
    }
    span.finish({ shape });
  };
  let value: T;
  try {
    value = await span.run(() => action(span));
  } catch (error) {
    finish({ error });
    throw error;
  }
  finish({ value });
  return value;
}

/** The methods fetch sends in upper case whatever the caller's case. */
const NORMALIZED_METHODS = new Set(['DELETE', 'GET', 'HEAD', 'OPTIONS', 'POST', 'PUT']);

/** The fetch the platform installed, for a process that replaced the global with {@link tracedFetch}. */
const platformFetch = globalThis.fetch;

/**
 * `fetch`, traced: inside a span it records the request as the telemetry
 * protocol's HTTP client span, the child of that span, and sends that span's
 * context in `traceparent` and `x-putnami-traceparent`; outside a span it is
 * `fetch` itself, and the request goes out unchanged.
 *
 * `url.full` is the URL the caller passed, without its credentials, query
 * string or fragment. The span ends when the response headers arrive, with
 * status error for a response of 400 or more, and with a transport error type
 * (`timeout`, `canceled`, `connection`, `_OTHER`) when fetch throws. In an
 * unsampled trace nothing is recorded and the request carries the unsampled
 * flag. The request goes through the current `globalThis.fetch`, so a test
 * stub sees it.
 *
 * @example
 * ```ts
 * import { tracedFetch } from '@putnami/application';
 *
 * const response = await tracedFetch('https://api.example.com/v1/rates', { headers: { accept: 'application/json' } });
 * ```
 */
export async function tracedFetch(input: string | URL | Request, init?: RequestInit): Promise<Response> {
  const send = currentFetch();
  if (!activeTelemetryContext()) return send(input, init);
  const request = input instanceof Request ? input : undefined;
  const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url;
  const method = normalizeMethod(init?.method ?? request?.method ?? 'GET');
  const signal = init?.signal ?? request?.signal;
  return traceSubResource(
    'client',
    (span) => {
      const headers = new Headers(init?.headers ?? request?.headers);
      span?.inject(headers);
      return send(input, { ...init, headers });
    },
    (outcome) =>
      httpClientSpan(
        'value' in outcome
          ? { method, url, statusCode: outcome.value.status }
          : { method, url, errorType: transportErrorTypeOf(outcome.error, signal) },
      ),
  );
}

function currentFetch(): typeof fetch {
  const current = globalThis.fetch;
  return current === (tracedFetch as unknown) ? platformFetch : current;
}

function normalizeMethod(method: string): string {
  const upper = method.toUpperCase();
  return NORMALIZED_METHODS.has(upper) ? upper : method;
}
