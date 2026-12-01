/**
 * Client-safe navigation types and utilities.
 * Server-only functions are in navigation.server.ts
 */

export interface NavItem {
  /**
   * The key the sidebar groups and looks the item up by, derived from the
   * file or folder name ("Build An Api Service"). Never shown to a visitor.
   */
  name: string;
  /**
   * What a visitor reads: the page's own H1, the surface name of a section
   * root (lib/tools.ts), or, for a folder without a page, its name in
   * sentence case. Absent only in a tree built by hand (tests).
   */
  title?: string;
  contentPath?: string;
  order: number;
  children?: NavItem[];
}

/**
 * Convert contentPath to URL path.
 * e.g., "01-getting-started/02-introduction.md" -> "/docs/getting-started/introduction"
 */
export function toUrlPath(contentPath: string | undefined): string {
  if (!contentPath) return '#';
  return (
    '/docs/' +
    contentPath
      .replace(/\.md$/, '')
      .replace(/\/?\d+-/g, '/')
      .replace(/^\//, '')
  );
}

/** The label a visitor reads for a nav item. */
export function navLabel(item: NavItem): string {
  return item.title ?? item.name;
}

/** One step of a docs page's breadcrumb. */
export interface DocsCrumb {
  label: string;
  /** Absent on a folder that has no page of its own: the crumb is plain text. */
  href?: string;
}
