/**
 * What a loader or an action answers, and how the router reads it, as React
 * Router reads it: a value or `data()` is data, a thrown response or `data()`
 * is a route error response, a redirect response is followed, and anything
 * else thrown is an error.
 */

export class ErrorResponse {
  constructor(
    public status: number,
    public statusText = '',
    public data: unknown = undefined,
    public internal = false,
  ) {}
}

/** A response error the router makes itself: a path no route matches, or a method no route answers. */
export function internalError(status: 404 | 405): ErrorResponse {
  return new ErrorResponse(status, status === 404 ? 'Not Found' : 'Method Not Allowed', null, true);
}

/** By shape, as React Router reads it: a response error the hydration payload carries is plain JSON. */
export function isRouteErrorResponse(value: unknown): value is ErrorResponse {
  const e = value as ErrorResponse | null;
  return (
    e != null &&
    typeof e.status === 'number' &&
    typeof e.statusText === 'string' &&
    typeof e.internal === 'boolean' &&
    'data' in e
  );
}

export class DataWithResponseInit<T> {
  type = 'DataWithResponseInit' as const;
  constructor(
    public data: T,
    public init?: ResponseInit,
  ) {}
}

/** A loader or action value with a status and headers. */
export function data<T>(value: T, init?: number | ResponseInit): DataWithResponseInit<T> {
  return new DataWithResponseInit(value, typeof init === 'number' ? { status: init } : init);
}

/** The header that tells a redirect to load its target as a new document. */
export const RELOAD_DOCUMENT_HEADER = 'X-Putnami-Reload-Document';

export function redirect(url: string, init: number | ResponseInit = 302): Response {
  const responseInit = typeof init === 'number' ? { status: init } : { status: 302, ...init };
  const headers = new Headers(responseInit.headers);
  headers.set('Location', url);
  return new Response(null, { ...responseInit, headers });
}

/** A redirect that loads its target as a new document, even one the router renders. */
export function redirectDocument(url: string, init: number | ResponseInit = 302): Response {
  const response = redirect(url, init);
  response.headers.set(RELOAD_DOCUMENT_HEADER, 'true');
  return response;
}

const REDIRECT_STATUSES = new Set([301, 302, 303, 307, 308]);

export function isRedirectResponse(value: unknown): value is Response {
  return value instanceof Response && REDIRECT_STATUSES.has(value.status) && value.headers.has('Location');
}

/** What a loader or an action settled to. */
export type Outcome =
  | { kind: 'data'; value: unknown; status?: number; headers?: Headers }
  | { kind: 'error'; value: unknown; status?: number; headers?: Headers }
  | { kind: 'redirect'; response: Response };

async function bodyOf(response: Response): Promise<unknown> {
  const type = response.headers.get('Content-Type');
  if (type && /\bapplication\/json\b/.test(type)) return response.body == null ? null : response.json();
  return response.text();
}

function headersOf(init: ResponseInit | undefined): Headers | undefined {
  return init?.headers ? new Headers(init.headers) : undefined;
}

/** Runs a loader or an action and reads its answer. */
export async function settle(work: () => unknown): Promise<Outcome> {
  try {
    return await outcomeOf({ status: 'fulfilled', value: await work() });
  } catch (error) {
    return outcomeOf({ status: 'rejected', reason: error });
  }
}

/** Reads what a loader or an action returned (fulfilled) or threw (rejected). */
export async function outcomeOf(result: PromiseSettledResult<unknown>): Promise<Outcome> {
  const thrown = result.status === 'rejected';
  const value = thrown ? result.reason : result.value;
  if (isRedirectResponse(value)) return { kind: 'redirect', response: value };
  if (value instanceof Response) {
    let body: unknown;
    try {
      body = await bodyOf(value);
    } catch (error) {
      return { kind: 'error', value: error };
    }
    return thrown
      ? {
          kind: 'error',
          value: new ErrorResponse(value.status, value.statusText, body),
          status: value.status,
          headers: value.headers,
        }
      : { kind: 'data', value: body, status: value.status, headers: value.headers };
  }
  if (value instanceof DataWithResponseInit) {
    const init = value.init;
    if (!thrown) return { kind: 'data', value: value.data, status: init?.status, headers: headersOf(init) };
    if (value.data instanceof Error)
      return { kind: 'error', value: value.data, status: init?.status, headers: headersOf(init) };
    // The error carries the status; the outcome does not, as React Router reads a thrown `data()`, so an
    // action that throws one still reloads the routes above its boundary.
    return {
      kind: 'error',
      value: new ErrorResponse(init?.status ?? 500, init?.statusText ?? 'Internal Server Error', value.data),
      headers: headersOf(init),
    };
  }
  if (!thrown) return { kind: 'data', value };
  return { kind: 'error', value, status: isRouteErrorResponse(value) ? value.status : undefined };
}
