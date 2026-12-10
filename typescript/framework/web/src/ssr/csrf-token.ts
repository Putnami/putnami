import { CSRF_TOKEN_CONTEXT_KEY, type HttpRequestContext, maskCsrfToken } from '@putnami/application';
import { contextSlots, setContextSlot } from '../shared/context-slots';

/**
 * Request slot the page cache sets while it renders a page for the cache: the
 * marker the render writes in place of the token, which each response then
 * replaces with its own masked token.
 */
const CSRF_RENDER_MARKER_CONTEXT_KEY = 'csrfRenderMarker';

/**
 * The CSRF token of a request.
 *
 * The CSRF middleware publishes the request's token on its context. On a first
 * visit the request carries no `_csrf` cookie yet, but the middleware has
 * already generated the token this response's Set-Cookie establishes, so the
 * rendered form works without JavaScript on the first response. Without the
 * middleware, the token is the request's `_csrf` cookie.
 */
export function requestCsrfToken(ctx: HttpRequestContext): string | undefined {
  return publishedCsrfToken(ctx) ?? cookieCsrfToken(ctx);
}

/**
 * The value a page renders for the request's CSRF token, for `<CsrfInput />`.
 *
 * The token the CSRF middleware published is masked anew on each call, so no
 * two responses carry the same value and a compressed page reveals nothing of
 * the token (BREACH); the middleware accepts the masked value. A token read
 * from the cookie alone, with no middleware on the request, stays raw: only
 * the middleware unmasks. While the page cache renders, the value is its
 * marker.
 */
export function renderedCsrfToken(ctx: HttpRequestContext): string | undefined {
  const marker = contextSlots(ctx)[CSRF_RENDER_MARKER_CONTEXT_KEY];
  if (typeof marker === 'string') return marker;
  const published = publishedCsrfToken(ctx);
  return published ? maskCsrfToken(published) : cookieCsrfToken(ctx);
}

/** Makes the page renderer render `marker` in place of the CSRF token, or stops it with undefined. */
export function setCsrfRenderMarker(ctx: HttpRequestContext, marker: string | undefined): void {
  setContextSlot(ctx, CSRF_RENDER_MARKER_CONTEXT_KEY, marker);
}

function publishedCsrfToken(ctx: HttpRequestContext): string | undefined {
  const published = contextSlots(ctx)[CSRF_TOKEN_CONTEXT_KEY];
  return typeof published === 'string' && published.length > 0 ? published : undefined;
}

function cookieCsrfToken(ctx: HttpRequestContext): string | undefined {
  const cookieHeader = ctx.headers.get('Cookie');
  if (!cookieHeader) return undefined;
  const match = cookieHeader.split('; ').find((c) => c.startsWith('_csrf='));
  return match ? match.slice('_csrf='.length) : undefined;
}
