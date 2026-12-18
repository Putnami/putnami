import { HttpResponse } from '../../http/http-response';

/**
 * The serializable body of a handler result, for the development check of a
 * declared response: a plain value as is, a string read as JSON, and nothing
 * for an `HttpResponse` or a fetch `Response`, whose body cannot be read
 * without consuming it.
 */
export function extractResponseBody(result: unknown): unknown {
  if (result === undefined || result === null) {
    return undefined;
  }
  if (result instanceof HttpResponse || result instanceof Response) {
    // Cannot introspect an opaque response — skip validation
    return undefined;
  }
  if (typeof result === 'string') {
    try {
      return JSON.parse(result);
    } catch {
      return undefined;
    }
  }
  // Plain object / array — the most common case
  return result;
}
