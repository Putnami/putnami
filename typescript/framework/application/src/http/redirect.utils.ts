import { HttpResponse } from './http-response';

/**
 * Redirects by throwing the response, as the `redirect()` of Next.js does: the
 * function stops where it is called, with or without `return`. To prepare a
 * redirect before a branch, or to add a header to it, use
 * {@link HttpResponse.redirect}, which returns it.
 */
export function redirect(uri: string, status: 300 | 301 | 302 | 303 | 304 | 307 | 308 = 302): never {
  throw HttpResponse.redirect(uri, status);
}
