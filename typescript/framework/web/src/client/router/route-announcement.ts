import type React from 'react';
import { useCallback, useEffect, useRef, useSyncExternalStore } from 'react';
import { ROUTE_ANNOUNCER_ID } from '../../shared/route-announcer';
import type { Location } from '../../shared/router/types';
import type { BindingRouter } from '../bindings/contexts';
import { renderFailures } from '../bindings/provider';
import { hashTarget } from '../bindings/scroll';

/** Out of sight, and still read. Set by script: a Content-Security-Policy can refuse a `style` attribute. */
const VISUALLY_HIDDEN =
  'position:absolute;width:1px;height:1px;margin:-1px;overflow:hidden;clip-path:inset(50%);white-space:nowrap';

/** How long a page that suspends has to show its title or its heading before its path names it. */
const NAME_TIMEOUT_MS = 2000;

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
  if (document.activeElement === element) return true;
  const { outline } = element.style;
  const tabIndex = element.getAttribute('tabindex');
  element.tabIndex = -1;
  element.style.outline = 'none';
  element.focus(options);
  if (document.activeElement === element) return true;
  // A hidden element takes no focus.
  if (tabIndex === null) element.removeAttribute('tabindex');
  else element.setAttribute('tabindex', tabIndex);
  element.style.outline = outline;
  return false;
}

/** The path of the page as a reader knows it, without percent codes. */
function readablePath(): string {
  const { pathname } = window.location;
  try {
    return decodeURIComponent(pathname);
  } catch {
    return pathname;
  }
}

/** Writes `text` in the live region. The same text twice is no change, so a trailing space makes it one. */
function announce(text: string): void {
  const region = document.getElementById(ROUTE_ANNOUNCER_ID);
  if (region) region.textContent = region.textContent === text ? `${text}\u00a0` : text;
}

/**
 * Focuses and announces the page `location` shows. A page that suspends has
 * neither its title nor its heading yet: the focus goes to its landmark, and
 * the page is announced, and its heading focused, as soon as it has one.
 * Answers what stops that wait.
 */
function announcePage(router: BindingRouter, root: HTMLElement, location: Location, before: PageLeft): () => void {
  const main = () => root.querySelector<HTMLElement>('main,[role=main]');

  /** A heading the navigation brought, in the main landmark first: a layout's own is not the page's. */
  const newHeading = () => {
    // The framework's error page is titled by an `h2`.
    const failed = router.state.errors || renderFailures.has(location);
    const headings = Array.from(root.querySelectorAll<HTMLElement>(failed ? 'h1,h2' : 'h1')).filter(
      (h) => before.headings.get(h) !== h.textContent && h.checkVisibility?.({ visibilityProperty: true }) !== false,
    );
    return headings.find((h) => main()?.contains(h)) ?? headings[0];
  };
  const nameOf = (heading: HTMLElement | undefined) =>
    (document.title !== before.title && document.title) || heading?.textContent?.trim();
  const focusFirst = (...elements: (HTMLElement | null | undefined)[]) =>
    elements.find((element) => element && focusOn(element));

  const heading = newHeading();
  const focused = document.activeElement;
  // The page placed the focus itself, with `autoFocus` or in an effect.
  const placed = focused !== before.focused && focused !== document.body;
  // The navigation keeps its place, unless what had the focus left with the page.
  const kept = router.state.preventScrollReset && before.focused?.isConnected;
  const landed = placed || kept ? undefined : focusFirst(hashTarget(location), heading, main(), root);

  // After the focus moved: a screen reader that reads a new focus drops what it was reading.
  const name = nameOf(heading);
  if (name) {
    announce(name);
    return () => undefined;
  }

  const stop = () => {
    observer.disconnect();
    clearTimeout(timer);
  };
  const observer = new MutationObserver(() => {
    const late = newHeading();
    const lateName = nameOf(late);
    if (!lateName) return;
    stop();
    // The reader is still where the navigation left them, or what they were on is gone.
    if (landed && (document.activeElement === landed || document.activeElement === document.body))
      focusFirst(hashTarget(location), late, main(), root);
    announce(lateName);
  });
  observer.observe(document, { subtree: true, childList: true, characterData: true });
  const timer = setTimeout(() => {
    stop();
    announce(readablePath());
  }, NAME_TIMEOUT_MS);
  return stop;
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
  const stopWaiting = useRef<() => void>(undefined);
  const subscribe = useCallback(
    (onChange: () => void) => {
      const unsubscribe = router.subscribe(({ location }) => {
        // The router tells its new state before React renders it.
        if (location.pathname !== shown.current) {
          // The page that still waits for its name leaves without it.
          stopWaiting.current?.();
          left.current = {
            title: document.title,
            focused: document.activeElement,
            headings: new Map(Array.from(root.querySelectorAll('h1,h2'), (h) => [h, h.textContent])),
          };
        }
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
    if (region) {
      region.style.cssText = VISUALLY_HIDDEN;
      // The server hides it from the layout, where the style is not there yet.
      region.hidden = false;
    }
    return () => stopWaiting.current?.();
  }, []);

  useEffect(() => {
    const before = left.current;
    if (location.pathname === shown.current || !before) return;
    shown.current = location.pathname;
    stopWaiting.current = announcePage(router, root, location, before);
  }, [router, root, location]);

  return children;
}
