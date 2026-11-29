import { HttpException } from '@putnami/runtime';
import { getHttpStatusText } from './http-status.type';

/**
 * The answer of `ctx.error(status, body)`: a status the endpoint declared with
 * `.throws()` and the body its schema types.
 *
 * It is an `HttpException` whose response is the body itself, so the error
 * path answers it as any exception: the body as given in the default
 * envelope's place, the body as `details` under a first-party client
 * contract, and extension members under problem details. A status declared
 * without a schema answers the default `{ statusCode, message, error }` body.
 */
export class DeclaredErrorException extends HttpException {
  constructor(
    status: number,
    readonly body: unknown,
  ) {
    super(DeclaredErrorException.response(status, body), status);
    const message = (this.getResponse() as { message?: unknown }).message;
    this.message = typeof message === 'string' ? message : statusPhrase(status);
  }

  /** The body's own `code`, otherwise the status phrase, as a framework exception names it (`Conflict`). */
  override get code(): string {
    const own = (this.getResponse() as { code?: unknown }).code;
    return typeof own === 'string' && own !== '' ? own : statusPhrase(this.getStatus()).replace(/[^A-Za-z0-9]/g, '');
  }

  private static response(status: number, body: unknown): string | object {
    if (typeof body === 'object' && body !== null) return body;
    const error = statusPhrase(status);
    return { statusCode: status, message: body === undefined ? error : String(body), error };
  }
}

function statusPhrase(status: number): string {
  return getHttpStatusText(status) ?? `HTTP ${status}`;
}

/** Throws the declared error `status` with `body`; `ctx.error` on every request context. */
export function declaredError(status: number, body?: unknown): never {
  if (!Number.isInteger(status) || status < 400 || status > 599) {
    throw new TypeError(`ctx.error: ${status} is not an error status; declare a 4xx or 5xx status with .throws()`);
  }
  throw new DeclaredErrorException(status, body);
}
