import React, { useCallback, useContext, useEffect } from 'react';
import { I18nContext } from '../../shared/i18n/context';
import { createPath } from '../../shared/router/paths';
import { matchRoutes, stripBasename } from '../../shared/router/route-table';
import type { RelativeRoutingType, RouterLinkProps, To } from '../../shared/router.types';
import { leavesLocale, localizedHref, translatedTo } from '../components/locale-link';
import { useInRouterContext, useRouter, useRouterState } from './contexts';
import { useNavigate } from './hooks';
import { useResolved } from './resolve';

/** When a link loads its target's code and data ahead of a click. */
export type PrefetchBehavior = 'intent' | 'render' | 'none';

export type LinkProps = RouterLinkProps & { prefetch?: PrefetchBehavior };

/**
 * Defined by the client build of an application without locales as `false`
 * (see `ssr/generator/localized-build.ts`); read inline, so that build drops
 * the locale code below.
 */
declare const __PUTNAMI_LOCALIZED__: boolean | undefined;

const ABSOLUTE_URL = /^(?:[a-z][a-z0-9+.-]*:|\/\/)/i;

/**
 * Names a component for React DevTools within the expression that creates it.
 * Called as `/* @__PURE__ *\/ named(...)`, a bundle that never renders the
 * component drops it, with the modules only it imports: an islands bundle
 * whose islands render no link carries neither this file nor the router.
 */
function named<T extends { displayName?: string }>(displayName: string, component: T): T {
  component.displayName = displayName;
  return component;
}

/**
 * Loads the route modules of `to`, so a navigation to it has them ready. It
 * sends no data request: a route data answer is never cached, so no later
 * navigation could read one, and a loader that redirects would navigate on a
 * hover.
 */
export function usePrefetch(
  to: To,
  prefetch: PrefetchBehavior = 'none',
  relative?: RelativeRoutingType,
): { load: () => void } {
  const router = useRouter();
  const path = useResolved(to, relative);
  const load = useCallback(() => {
    for (const match of matchRoutes(router.routes, path.pathname) ?? []) {
      // A lazy route module imported now leaves the navigation nothing to download.
      if (typeof match.route.lazy === 'function') Promise.resolve(match.route.lazy()).catch(() => undefined);
    }
  }, [router, path]);
  useEffect(() => {
    if (prefetch === 'render') load();
  }, [prefetch, load]);
  return { load };
}

/** The path below the basename of a same-origin URL, in the browser; undefined for any other URL. */
function sameOriginPath(href: string, basename: string | undefined): string | undefined {
  if (typeof window === 'undefined') return undefined;
  try {
    const url = new URL(href.startsWith('//') ? window.location.protocol + href : href);
    if (url.origin !== window.location.origin) return undefined;
    const pathname = stripBasename(url.pathname, basename);
    return pathname === undefined ? undefined : pathname + url.search + url.hash;
  } catch {
    return undefined;
  }
}

const isModifiedClick = (event: React.MouseEvent) =>
  event.button !== 0 || event.metaKey || event.altKey || event.ctrlKey || event.shiftKey;

/**
 * A link the router follows. A `#` or empty `to` marks a placeholder that
 * runs its own click handler without navigating. A link to the current URL
 * replaces its entry and runs the loaders again; one that changes only the
 * query or the hash navigates like any other.
 *
 * Outside a router (an island, a component test), it renders a plain
 * `<a href>` with the same anchor props.
 *
 * In a localized application an absolute path stays in the current locale; a
 * path served in the default locale only (`i18n.exclude`), and a path that
 * names a locale (`/fr/pricing`), link to it as written.
 */
export const Link = /* @__PURE__ */ named(
  'Link',
  /* @__PURE__ */ React.forwardRef<HTMLAnchorElement, LinkProps>(function Link(props, ref) {
    return useInRouterContext() ? <RoutedLink {...props} ref={ref} /> : <PlainLink {...props} ref={ref} />;
  }),
);

const RoutedLink = /* @__PURE__ */ React.forwardRef<HTMLAnchorElement, LinkProps>(function RoutedLink(
  {
    to,
    prefetch = 'none',
    replace,
    state,
    preventScrollReset,
    reloadDocument,
    relative,
    defaultShouldRevalidate,
    target,
    onClick,
    onMouseEnter,
    onFocus,
    onTouchStart,
    ...anchor
  },
  ref,
) {
  const i18n = useContext(I18nContext);
  const router = useRouter();
  const location = useRouterState().location;
  const placeholder = to === '#' || !to;
  let written = placeholder ? location.pathname : typeof to === 'string' ? to : createPath(to);
  let external = ABSOLUTE_URL.test(written);
  // An absolute URL keeps its href on the server and in the browser, as React Router writes it.
  const absolute = external ? written : undefined;
  if (external) {
    // A same-origin URL under the basename stays in the router, as React Router reads it in the browser.
    const inside = sameOriginPath(written, router.basename);
    if (inside !== undefined) {
      written = inside;
      to = inside;
      external = false;
    }
  }
  const leaves =
    (typeof __PUTNAMI_LOCALIZED__ === 'undefined' || __PUTNAMI_LOCALIZED__) &&
    !placeholder &&
    leavesLocale(i18n, written);
  // The router's routes carry the locale's paths: `/privacy` reads `/confidentialite` in French.
  const target_ = placeholder
    ? written
    : (typeof __PUTNAMI_LOCALIZED__ === 'undefined' || __PUTNAMI_LOCALIZED__) && i18n && !external && !leaves
      ? translatedTo(i18n, to)
      : to;
  const routed = external || leaves ? '.' : target_;
  const resolved = useResolved(routed, relative);
  const href = router.createHref(resolved);
  const navigate = useNavigate();
  const { load } = usePrefetch(routed, external || leaves ? 'none' : prefetch, relative);
  const intent = prefetch === 'intent' && !external && !leaves;

  if (leaves) {
    // The page lives under another locale prefix, or none: the router does not render it.
    return <PlainLink {...anchor} target={target} onClick={onClick} ref={ref} to={written} />;
  }

  const handleClick = (event: React.MouseEvent<HTMLAnchorElement>) => {
    onClick?.(event);
    if (placeholder) {
      event.preventDefault();
      return;
    }
    if (event.defaultPrevented || external || reloadDocument || isModifiedClick(event)) return;
    if (target && target !== '_self') return;
    event.preventDefault();
    void navigate(resolved, { replace, state, preventScrollReset, defaultShouldRevalidate });
  };
  const warm =
    <E extends React.SyntheticEvent<HTMLAnchorElement>>(handler: ((event: E) => void) | undefined) =>
    (event: E) => {
      if (intent) load();
      handler?.(event);
    };
  return (
    <a
      {...anchor}
      ref={ref}
      href={absolute ?? href}
      target={target}
      onClick={handleClick}
      onMouseEnter={warm(onMouseEnter)}
      onFocus={warm(onFocus)}
      onTouchStart={warm(onTouchStart)}
    />
  );
});

const PlainLink = /* @__PURE__ */ React.forwardRef<HTMLAnchorElement, LinkProps>(function PlainLink(
  {
    to,
    prefetch: _prefetch,
    reloadDocument: _reloadDocument,
    replace: _replace,
    state: _state,
    preventScrollReset: _preventScrollReset,
    relative: _relative,
    defaultShouldRevalidate: _defaultShouldRevalidate,
    ...anchor
  },
  ref,
) {
  const i18n = useContext(I18nContext);
  const path = typeof to === 'string' ? to : createPath(to);
  return (
    <a
      {...anchor}
      ref={ref}
      href={typeof __PUTNAMI_LOCALIZED__ === 'undefined' || __PUTNAMI_LOCALIZED__ ? localizedHref(i18n, path) : path}
    />
  );
});
