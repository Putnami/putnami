import { isLocalizedPath, localeHref, splitLocalePath, translatePath } from '../../shared/i18n/locale';
import type { I18nState } from '../../shared/i18n/context';
import type { To } from '../../shared/router.types';

/**
 * The locale paths of a link in a localized application: an absolute path
 * stays in the current locale, a path served in the default locale only, or
 * one that names a locale, links to it as written.
 */

/** Split a site-absolute href into its path and its query plus hash. */
function splitHref(href: string): { path: string; rest: string } | undefined {
  if (!href.startsWith('/') || href.startsWith('//')) return undefined;
  const end = href.search(/[?#]/);
  return end === -1 ? { path: href, rest: '' } : { path: href.slice(0, end), rest: href.slice(end) };
}

/** Whether a site-absolute path already names a non-default locale. */
function namesLocale(i18n: I18nState, path: string): boolean {
  return splitLocalePath(i18n.settings, path).locale !== i18n.settings.defaultLocale;
}

/**
 * Whether a site-absolute link sits outside the router's locale basename: it
 * names a locale, or it targets a default-locale-only path from another locale.
 */
export function leavesLocale(i18n: I18nState | undefined, href: string): boolean {
  const parts = i18n ? splitHref(href) : undefined;
  if (!i18n || !parts) return false;
  if (namesLocale(i18n, parts.path)) return true;
  return i18n.locale !== i18n.settings.defaultLocale && !isLocalizedPath(i18n.settings, parts.path);
}

/** A router `to` with its site-absolute path as the current locale names it: `/privacy` reads `/confidentialite` in French. */
export function translatedTo(i18n: I18nState, to: To): To {
  if (typeof to !== 'string') {
    return to.pathname?.startsWith('/')
      ? { ...to, pathname: translatePath(i18n.settings, to.pathname, i18n.locale) }
      : to;
  }
  const parts = splitHref(to);
  if (!parts || !isLocalizedPath(i18n.settings, parts.path)) return to;
  return `${translatePath(i18n.settings, parts.path, i18n.locale)}${parts.rest}`;
}

/**
 * The href of a site-absolute path in the current locale, absolute when
 * another origin serves it; a path that names a locale stays as written.
 */
export function localizedHref(i18n: I18nState | undefined, href: string): string {
  const parts = i18n ? splitHref(href) : undefined;
  if (!i18n || !parts || namesLocale(i18n, parts.path)) return href;
  return `${localeHref(i18n.settings, parts.path, i18n.locale, i18n)}${parts.rest}`;
}
