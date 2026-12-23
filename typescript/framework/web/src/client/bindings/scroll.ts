import { useEffect, useLayoutEffect } from 'react';
import type { Location } from '../../shared/router/types';
import { useRouter, useRouterState } from './contexts';

const STORAGE_KEY = 'putnami-scroll-positions';

/** The element the fragment of `location` names, when the page has one. */
export function hashTarget({ hash }: Location): HTMLElement | null {
  try {
    return hash ? document.getElementById(decodeURIComponent(hash.slice(1))) : null;
  } catch {
    return null;
  }
}

/**
 * Scrolls the window as a full page load does after each client navigation:
 * a new location to the top or to its hash target, a back or forward step to
 * the position saved for its entry, and nowhere when the navigation keeps its
 * position or the step only reloaded data. The positions survive a reload of
 * the document in `sessionStorage`, as React Router keeps them.
 */
export function useScrollRestoration({
  getKey,
  storageKey = STORAGE_KEY,
}: {
  getKey?: (location: Location) => string;
  storageKey?: string;
} = {}): void {
  const router = useRouter();
  const { location, restoreScrollPosition, preventScrollReset } = useRouterState();
  useEffect(() => {
    let saved: Record<string, number> = {};
    try {
      saved = JSON.parse(sessionStorage.getItem(storageKey) ?? '{}') as Record<string, number>;
    } catch {}
    const collect = router.enableScrollRestoration(saved, getKey);
    const onHide = () => {
      router.saveScroll();
      try {
        sessionStorage.setItem(storageKey, JSON.stringify(collect()));
      } catch {}
    };
    window.history.scrollRestoration = 'manual';
    window.addEventListener('pagehide', onHide);
    return () => {
      window.removeEventListener('pagehide', onHide);
      window.history.scrollRestoration = 'auto';
    };
  }, [router, getKey, storageKey]);
  useLayoutEffect(() => {
    if (restoreScrollPosition === false) return;
    if (typeof restoreScrollPosition === 'number') {
      window.scrollTo(0, restoreScrollPosition);
      return;
    }
    const target = hashTarget(location);
    if (target) {
      target.scrollIntoView();
      return;
    }
    if (!preventScrollReset) window.scrollTo(0, 0);
  }, [location, restoreScrollPosition, preventScrollReset]);
}

/**
 * Applies {@link useScrollRestoration} where it renders, inside the router's
 * provider. It renders nothing, so the server markup keeps its shape.
 */
export function ScrollRestoration(props: Parameters<typeof useScrollRestoration>[0]): null {
  useScrollRestoration(props);
  return null;
}
