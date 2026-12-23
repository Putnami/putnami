import type React from 'react';
import { useCallback, useEffect, useRef, useSyncExternalStore } from 'react';
import { ROUTE_ANNOUNCER_ID } from '../../shared/route-announcer';
import type { BindingRouter } from '../bindings/contexts';
import { hashTarget } from '../bindings/scroll';

/** Out of sight, and still read. Set by script: a Content-Security-Policy can refuse a `style` attribute. */
const VISUALLY_HIDDEN =
  'position:absolute;width:1px;height:1px;margin:-1px;overflow:hidden;clip-path:inset(50%);white-space:nowrap';

/** What the page showed before a navigation: what is still there after it does not name the new page. */
interface PageLeft {
  title: string;
  focused: Element | null;
  headings: Map<Element, string | null>;
}

/** Focuses `element`, made focusable when it is not, without a scroll. Answers whether it took the focus. */
function focusOn(element: HTMLElement): boolean {
  const options = { preventScroll: true };
  element.focus(options);
  if (document.activeElement !== element) {
    element.tabIndex = -1;
    element.style.outline = 'none';
    element.focus(options);
  }
  return document.activeElement === element;
}

/**
 * Tells assistive technology that a client navigation showed another page, as
 * a document load does: a live region announces the page, and the focus moves
 * into it. The page is another one when its path changes; the first render, a
 * revalidation and a change of the query or the fragment do nothing.
 *
 * It renders its single child and no element of its own, so the server markup
 * and the hydrated tree keep the same shape. It wraps the router's provider,
 * so an error page the root renders is announced too, and its effect runs
 * after those of the page: the title is written, and a page that placed the
 * focus itself keeps it.
 */
export function RouteAnnouncement({
  router,
  root,
  children,
}: {
  router: BindingRouter;
  root: HTMLElement;
  children?: React.ReactNode;
}): React.ReactNode {
  const shown = useRef(router.state.location.pathname);
  const left = useRef<PageLeft>(undefined);
  const subscribe = useCallback(
    (onChange: () => void) => {
      const unsubscribe = router.subscribe(({ location }) => {
        // The router tells its new state before React renders it.
        if (location.pathname !== shown.current)
          left.current = {
            title: document.title,
            focused: document.activeElement,
            headings: new Map(Array.from(root.querySelectorAll('h1,h2'), (h) => [h, h.textContent])),
          };
        onChange();
      });
      return () => void unsubscribe();
    },
    [router, root],
  );
  const getLocation = () => router.state.location;
  const location = useSyncExternalStore(subscribe, getLocation, getLocation);

  useEffect(() => {
    const region = document.getElementById(ROUTE_ANNOUNCER_ID);
    if (region) region.style.cssText = VISUALLY_HIDDEN;
  }, []);

  useEffect(() => {
    const before = left.current;
    if (location.pathname === shown.current || !before) return;
    shown.current = location.pathname;

    const main = root.querySelector<HTMLElement>('main,[role=main]');
    // A heading the navigation brought, in the main landmark first: a layout's own is not the page's.
    // The framework's error page is titled by an `h2`.
    const headings = Array.from(root.querySelectorAll<HTMLElement>(router.state.errors ? 'h1,h2' : 'h1')).filter(
      (h) => before.headings.get(h) !== h.textContent,
    );
    const heading = headings.find((h) => main?.contains(h)) ?? headings[0];

    const focused = document.activeElement;
    // The page placed the focus itself, with `autoFocus` or in an effect.
    const placed = focused !== before.focused && focused !== document.body;
    // The navigation keeps its place, unless what had the focus left with the page.
    const kept = router.state.preventScrollReset && before.focused?.isConnected;
    if (!placed && !kept) [hashTarget(location), heading, main, root].some((element) => element && focusOn(element));

    // After the focus moved: a screen reader that reads a new focus drops what it was reading.
    const region = document.getElementById(ROUTE_ANNOUNCER_ID);
    if (region)
      region.textContent =
        (document.title !== before.title && document.title) || heading?.textContent?.trim() || window.location.pathname;
  }, [router, root, location]);

  return children;
}
