import { createContext, useContext } from 'react';
import { CsrfTokenRenderedContext } from './csrf-render-context';

/**
 * React context for the CSRF token during SSR.
 * Populated by the page renderer with the request's token, masked for its response.
 */
export const CsrfTokenContext = createContext<string | undefined>(undefined);

/**
 * Hook to access the CSRF token in a React component.
 * During SSR, reads from CsrfTokenContext, the token masked for this response,
 * and tells the page renderer that its HTML carries the token, so the page is
 * never stored by a shared cache; on the client, reads the raw token from
 * document.cookie. The CSRF middleware accepts either value.
 */
export function useCsrfToken(): string | undefined {
  const ssrToken = useContext(CsrfTokenContext);
  const rendered = useContext(CsrfTokenRenderedContext);
  if (ssrToken) {
    rendered?.();
    return ssrToken;
  }
  if (typeof document === 'undefined') return undefined;
  const match = document.cookie.split('; ').find((c) => c.startsWith('_csrf='));
  if (!match) return undefined;
  const eqIndex = match.indexOf('=');
  return eqIndex >= 0 ? match.slice(eqIndex + 1) : undefined;
}
