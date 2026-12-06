import { CSRF_TOKEN_CONTEXT_KEY, type HttpRequestContext } from '@putnami/application';
import { contextSlots } from '../shared/context-slots';

/**
 * The CSRF token a page renders for its request, for `<CsrfInput />`.
 *
 * The CSRF middleware publishes the request's token on its context. On a first
 * visit the request carries no `_csrf` cookie yet, but the middleware has
 * already generated the token this response's Set-Cookie establishes, so the
 * rendered form works without JavaScript on the first response. Without the
 * middleware, the token is the request's `_csrf` cookie.
 */
export function requestCsrfToken(ctx: HttpRequestContext): string | undefined {
  const published = contextSlots(ctx)[CSRF_TOKEN_CONTEXT_KEY];
  if (typeof published === 'string' && published.length > 0) return published;
  const cookieHeader = ctx.headers.get('Cookie');
  if (!cookieHeader) return undefined;
  const match = cookieHeader.split('; ').find((c) => c.startsWith('_csrf='));
  return match ? match.slice('_csrf='.length) : undefined;
}
