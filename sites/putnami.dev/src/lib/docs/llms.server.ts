/**
 * Server-only builders of the agent-facing documentation indexes: `/llms.txt`
 * links every page to its raw Markdown, and `/llms-full.txt` carries the
 * TypeScript framework section as one Markdown file. Both walk the nav tree
 * the pages, the sitemap and the SSG pre-render use, so neither can name a page
 * the site does not serve.
 */
import { joinPath } from '@putnami/utils';
import { type NavItem, navLabel, toUrlPath } from './navigation';
import { getDocsRoot, resolveContentPath } from './navigation.server';

export const BASE_URL = 'https://putnami.dev';

/** The content path of the TypeScript framework section in the docs tree. */
export const TYPESCRIPT_SECTION = '09-frameworks/01-typescript';

/** A page of the nav tree: the title a visitor reads and its `/docs/...` URL path. */
export interface DocPage {
  name: string;
  path: string;
}

/** The URL that serves a docs page's raw Markdown. */
export function markdownUrl(path: string): string {
  return `${BASE_URL}/doc-markdown?path=${encodeURIComponent(path)}`;
}

/** Every page of a nav subtree, in navigation order. */
export function collectPages(items: NavItem[], pages: DocPage[] = []): DocPage[] {
  for (const item of items) {
    const path = toUrlPath(item.contentPath);
    if (path !== '#') {
      pages.push({ name: navLabel(item), path });
    }
    if (item.children?.length) {
      collectPages(item.children, pages);
    }
  }
  return pages;
}

/** The pages under one content-path prefix, in navigation order. */
export function sectionPages(navTree: NavItem[], section: string): DocPage[] {
  const pages: DocPage[] = [];
  const visit = (items: NavItem[]): void => {
    for (const item of items) {
      const contentPath = item.contentPath;
      if (contentPath && (contentPath === section || contentPath.startsWith(`${section}/`))) {
        pages.push({ name: navLabel(item), path: toUrlPath(contentPath) });
      }
      if (item.children?.length) {
        visit(item.children);
      }
    }
  };
  visit(navTree);
  return pages;
}

/** The raw Markdown of a docs page, resolved like `/doc-markdown` resolves it. */
export async function pageMarkdown(path: string): Promise<string | undefined> {
  const contentPath = await resolveContentPath(path.replace(/^\/docs\/?/, ''));
  if (!contentPath) return undefined;
  return Bun.file(joinPath(getDocsRoot(), contentPath)).text();
}

// The full text built for one nav tree. The nav tree is rebuilt whenever the
// docs tree can have changed, so a body is reused only for the tree it was
// built from.
const fullTexts = new WeakMap<NavItem[], Promise<string>>();

async function buildTypescriptFullText(navTree: NavItem[]): Promise<string> {
  const pages = sectionPages(navTree, TYPESCRIPT_SECTION);
  const blocks: string[] = [
    `# Putnami TypeScript framework`,
    ``,
    `> Every page of ${BASE_URL}/docs/frameworks/typescript as raw Markdown, in navigation order. ` +
      `The index of the whole site is ${BASE_URL}/llms.txt.`,
  ];
  const markdowns = await Promise.all(pages.map((page) => pageMarkdown(page.path)));
  for (const [index, page] of pages.entries()) {
    const markdown = markdowns[index];
    if (markdown === undefined) continue;
    blocks.push(``, `---`, ``, `Page: ${page.name}`, `Source: ${markdownUrl(page.path)}`, ``, markdown.trimEnd());
  }
  return `${blocks.join('\n')}\n`;
}

/**
 * The `/llms-full.txt` body for a nav tree: every page of the TypeScript
 * framework section as raw Markdown, in navigation order, each introduced by
 * its title and its Markdown URL.
 */
export function typescriptFullText(navTree: NavItem[]): Promise<string> {
  let body = fullTexts.get(navTree);
  if (!body) {
    body = buildTypescriptFullText(navTree).catch((error: unknown) => {
      fullTexts.delete(navTree);
      throw error;
    });
    fullTexts.set(navTree, body);
  }
  return body;
}

/** The bytes/4 token estimate of a text, as `putnami context pack` states it. */
export function tokenEstimate(text: string): number {
  return Math.ceil(Buffer.byteLength(text, 'utf8') / 4);
}
