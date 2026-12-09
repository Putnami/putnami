import { useEffect, useLayoutEffect } from 'react';
import type { Location } from '../../shared/router/types';
import { useRouter, useRouterState } from './contexts';
import { takeHydratedLocation } from './provider';

const STORAGE_KEY = 'putnami-scroll-positions';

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
    // The page the router hydrated keeps the reader's scroll, as React Router leaves it.
    if (takeHydratedLocation(router, location)) return;
    if (restoreScrollPosition === false) return;
    if (typeof restoreScrollPosition === 'number') {
      window.scrollTo(0, restoreScrollPosition);
      return;
    }
    if (location.hash) {
      let target: HTMLElement | null = null;
      try {
        target = document.getElementById(decodeURIComponent(location.hash.slice(1)));
      } catch {}
      if (target) {
        target.scrollIntoView();
        return;
      }
    }
    if (!preventScrollReset) window.scrollTo(0, 0);
  }, [router, location, restoreScrollPosition, preventScrollReset]);
}

/**
 * Applies {@link useScrollRestoration} where it renders, inside the router's
 * provider. It renders nothing, so the server markup keeps its shape.
 */
export function ScrollRestoration(props: Parameters<typeof useScrollRestoration>[0]): null {
  useScrollRestoration(props);
  return null;
}
