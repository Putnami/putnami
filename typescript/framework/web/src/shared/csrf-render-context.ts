import { createContext } from 'react';

/**
 * Called during SSR when a component renders the request's CSRF token. The
 * page renderer provides it to mark its response private: a shared cache must
 * never store one visitor's token. Internal to the framework; the browser has
 * no provider.
 */
export const CsrfTokenRenderedContext = createContext<(() => void) | undefined>(undefined);
