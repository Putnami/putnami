import { getHttpStatusText } from './http-status.type';

/**
 * The inits of the native `Response`s built with one prebuilt `Headers`, by
 * status: each is built the first time a status is answered with those
 * headers, frozen, and shared by every later response, so a response
 * allocates no init of its own and looks no status text up again.
 */
const initsByHeaders = new WeakMap<Headers, ResponseInit[]>();

/** The highest status a shared init is kept for: a status past it gets an init of its own. */
const MAX_SHARED_STATUS = 999;

/**
 * The init of a native `Response` answered with `status` and the prebuilt
 * `headers`, with the status text of `status`: frozen and shared. `headers`
 * is shared too, and never mutated: the native `Response` copies it.
 */
export function sharedInit(headers: Headers, status: number): ResponseInit {
  if (!Number.isInteger(status) || status < 0 || status > MAX_SHARED_STATUS) {
    return { headers, status, statusText: getHttpStatusText(status) };
  }
  let inits = initsByHeaders.get(headers);
  if (inits === undefined) {
    inits = [];
    initsByHeaders.set(headers, inits);
  }
  let init = inits[status];
  if (init === undefined) {
    init = Object.freeze({ headers, status, statusText: getHttpStatusText(status) });
    inits[status] = init;
  }
  return init;
}

/** The header list of a JSON answer with no other header: shared, never mutated. */
export const JSON_HEADER_ENTRIES: readonly [string, string][] = Object.freeze([
  Object.freeze(['Content-Type', 'application/json']) as unknown as [string, string],
]);

/** {@link JSON_HEADER_ENTRIES}, prebuilt once: the native `Response` copies it instead of reading the list again. */
export const JSON_HEADERS = new Headers(JSON_HEADER_ENTRIES as [string, string][]);

/**
 * The native answer of a JSON `value` with `status` and no other header than
 * its `Content-Type: application/json`, as `HttpResponse.json(value)` answers
 * it: `Response.json` serializes the value, and its init is shared.
 */
export function jsonResponse(value: unknown, status: number): Response {
  return Response.json(value, sharedInit(JSON_HEADERS, status));
}
