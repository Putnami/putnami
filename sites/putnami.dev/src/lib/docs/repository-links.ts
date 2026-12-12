/**
 * Relative links of a page copied from the repository.
 *
 * A document under a project's `doc/` folder links its neighbours by their
 * repository path (`./03-commands.md`, `../../cli/doc/adr/sdd-as-a-standalone-extension.md`): the
 * links the workspace's `docs-links-validate` check holds valid. The site serves the
 * same document at another path, so a browser would resolve such a link
 * against the page URL and land on a 404.
 *
 * At prerender time the site knows both sides: the repository path of the
 * page, and the repository path of every page it publishes. A relative link is
 * resolved in the repository, then sent to the page that publishes its target,
 * or, when the site does not publish it, to the file on GitHub.
 */
import { posix } from 'node:path';
import { toUrlPath } from './navigation';

export const REPOSITORY_BLOB_URL = 'https://github.com/putnami/putnami/blob/main';

const DOCS_PREFIX = 'public/docs/';

/** The docs route of a published file, from its path under `public/docs/`. */
export function docsRouteOf(distPath: string): string {
  const contentPath = distPath.startsWith(DOCS_PREFIX) ? distPath.slice(DOCS_PREFIX.length) : distPath;
  const withoutIndex = contentPath.replace(/(^|\/)index\.md$/, '');
  return toUrlPath(withoutIndex === '' ? undefined : withoutIndex).replace(/^#$/, '/docs');
}

/** The repository path of a published page, without a leading slash, mapped to its route. */
export type PublishedRoutes = ReadonlyMap<string, string>;

function stripLeadingSlash(path: string): string {
  return path.replace(/^\/+/, '');
}

/** Maps each published page's repository path to its route. */
export function publishedRoutes(pages: Iterable<{ source: string; dist: string }>): PublishedRoutes {
  const routes = new Map<string, string>();
  for (const page of pages) {
    routes.set(stripLeadingSlash(page.source), docsRouteOf(page.dist));
  }
  return routes;
}

const SCHEME = /^[a-z][a-z0-9+.-]*:/i;

/**
 * The site's id for a heading a repository link names by its GitHub anchor.
 * GitHub keeps a hyphen per space (`init-and-sync--the-authoring-half`); the
 * site slugger folds every run of other characters into one hyphen.
 */
export function siteAnchorOf(fragment: string): string {
  const slug = fragment
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '');
  return slug || fragment;
}

/**
 * The resolver of one page: given an `href` as the page writes it, the `href`
 * the site serves. A link with a scheme, an absolute site path, a
 * protocol-relative URL or a bare anchor is returned unchanged, as is a link
 * that climbs out of the repository.
 */
export function repositoryLinkResolver(pageSource: string, routes: PublishedRoutes): (href: string) => string {
  const pageDir = posix.dirname(stripLeadingSlash(pageSource));
  return (href) => {
    if (href === '' || href.startsWith('#') || href.startsWith('/') || SCHEME.test(href)) return href;

    const fragmentAt = href.search(/[?#]/);
    const path = fragmentAt === -1 ? href : href.slice(0, fragmentAt);
    const suffix = fragmentAt === -1 ? '' : href.slice(fragmentAt);
    if (path === '') return href;

    let decoded: string;
    try {
      decoded = decodeURIComponent(path);
    } catch {
      return href;
    }
    const target = posix.normalize(posix.join(pageDir, decoded)).replace(/\/$/, '');
    if (target === '..' || target.startsWith('../')) return href;

    const route = routes.get(target) ?? routes.get(`${target}/index.md`);
    if (route) return suffix.startsWith('#') ? `${route}#${siteAnchorOf(suffix.slice(1))}` : route;
    return `${REPOSITORY_BLOB_URL}/${encodeURI(target)}${suffix}`;
  };
}
