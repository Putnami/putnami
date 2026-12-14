import { describe, expect, it } from 'bun:test';
import { readdirSync, readFileSync } from 'node:fs';
import type { ReactElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { ThemeProvider } from '@putnami/ui';
import { joinPath } from '@putnami/utils';
import { Sidebar } from '../src/components/sidebar';
import { SiteHeader } from '../src/components/site-header';
import { docsBreadcrumbs, getNavTree } from '../src/lib/docs/navigation.server';

const SRC = joinPath(import.meta.dir, '..', 'src');

/**
 * The files that may set the page width: the theme defines it, and the shell
 * (the root layout, the docs layout, the header, the footer and the design
 * blocks every designed page is built from) applies it. A page or any other
 * component that sets its own outer width makes the header and the footer
 * move when a visitor changes page.
 */
const WIDTH_OWNERS = new Set([
  'theme.ts',
  'app/layout.tsx',
  'app/docs/layout.tsx',
  'components/site-header.tsx',
  'components/footer.tsx',
  'design/blocks.tsx',
]);

/** Below this width, a max-width is a text column inside the page, not a page width. */
const TEXT_COLUMN_LIMIT = 960;

function sourceFiles(dir: string, prefix = ''): string[] {
  return readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
    const path = prefix ? `${prefix}/${entry.name}` : entry.name;
    if (entry.isDirectory()) return sourceFiles(joinPath(dir, entry.name), path);
    return /\.tsx?$/.test(entry.name) ? [path] : [];
  });
}

/** Every width a file sets on a box, with media queries left out. */
function widthsIn(source: string): Array<{ line: number; text: string; px?: number; constant?: string }> {
  const found: Array<{ line: number; text: string; px?: number; constant?: string }> = [];
  source.split('\n').forEach((text, index) => {
    if (/@media/.test(text)) return;
    for (const match of text.matchAll(/\b(?:max-?[wW]idth|width)\s*:\s*['"`]?([A-Z_]+|\d+)/g)) {
      const value = match[1];
      found.push(
        /^\d+$/.test(value) ? { line: index + 1, text, px: Number(value) } : { line: index + 1, text, constant: value },
      );
    }
  });
  return found;
}

function ssr(ui: ReactElement): string {
  return renderToStaticMarkup(<ThemeProvider colorMode='dark'>{ui}</ThemeProvider>);
}

/** The text of the first link to `href` in some HTML, tags stripped. */
function linkLabel(html: string, href: string): string | undefined {
  const escaped = href.replace(/[.*+?^${}()|[\]\\]/g, '\\$&').replace(/&/g, '&(?:amp;)?');
  const match = new RegExp(`<a[^>]*href="${escaped}"[^>]*>([\\s\\S]*?)</a>`).exec(html);
  return (
    match?.[1]
      .replace(/<[^>]*>/g, '')
      .replace(/&amp;/g, '&')
      .trim() || undefined
  );
}

describe('one page width', () => {
  it('lets only the shell set the page width', () => {
    const offenders: string[] = [];
    for (const file of sourceFiles(SRC)) {
      const source = readFileSync(joinPath(SRC, file), 'utf8');
      for (const width of widthsIn(source)) {
        const pageWidth =
          (width.px !== undefined && width.px >= TEXT_COLUMN_LIMIT) || width.constant?.startsWith('PAGE_');
        if (pageWidth && !WIDTH_OWNERS.has(file)) offenders.push(`${file}:${width.line}: ${width.text.trim()}`);
      }
    }
    expect(offenders).toEqual([]);
  });

  it('gives the header, the footer and the designed pages the same width as the docs shell', () => {
    const theme = readFileSync(joinPath(SRC, 'theme.ts'), 'utf8');
    expect(theme).toMatch(/PAGE_SHELL_WIDTH = `calc\(\$\{PAGE_MAX_WIDTH\} \+ 48px\)`/);
    for (const file of ['components/site-header.tsx', 'components/footer.tsx', 'design/blocks.tsx']) {
      expect(readFileSync(joinPath(SRC, file), 'utf8')).toContain('maxWidth: PAGE_MAX_WIDTH');
    }
    for (const file of ['app/layout.tsx', 'app/docs/layout.tsx']) {
      expect(readFileSync(joinPath(SRC, file), 'utf8')).toContain('maxWidth: PAGE_SHELL_WIDTH');
    }
  });
});

describe('one name per section', () => {
  // A header link and the docs section it leads to: the header, the sidebar
  // and the breadcrumb must name the section the same way.
  const SECTIONS = [
    { header: '/typescript', docs: '/docs/frameworks/typescript' },
    { header: '/go', docs: '/docs/frameworks/go' },
    { header: '/cli', docs: '/docs/tooling-&-workspace' },
    { header: '/docs/platform', docs: '/docs/platform' },
    { header: '/docs/labs', docs: '/docs/labs' },
  ];

  // A CSS Module class is `name` alone when the module runs without the
  // generated server (test/css-modules.setup.ts), and `name_<hash>` once the
  // application of another test file has adopted the build's class names.
  it('names each section in the sidebar and the breadcrumb as the header names it', async () => {
    const navItems = await getNavTree({} as Parameters<typeof getNavTree>[0]);
    const header = ssr(<SiteHeader path='/docs' />);
    for (const section of SECTIONS) {
      const name = linkLabel(header, section.header);
      expect({ section: section.header, name }).toEqual({ section: section.header, name: expect.any(String) });

      const sidebar = ssr(<Sidebar navItems={navItems} currentPath={section.docs} />);
      const scope = /<span class="scopeName(?:_[^"]*)?">([^<]*)<\/span>/.exec(sidebar)?.[1].replace(/&amp;/g, '&');
      expect({ section: section.docs, sidebar: scope }).toEqual({ section: section.docs, sidebar: name });
      const row = /<a[^>]*href="([^"]*)"[^>]*class="switchRow(?:_[^"]*)?"[^>]*><span>([^<]*)<\/span>/g;
      const rows = [...sidebar.matchAll(row)].map((m) => ({ href: decodeURIComponent(m[1]), label: m[2] }));
      const switcher = rows.find((r) => r.href === section.docs)?.label;
      expect({ section: section.docs, switcher }).toEqual({ section: section.docs, switcher: name });

      const crumbs = await docsBreadcrumbs(section.docs.replace(/^\/docs\//, '').split('/'));
      expect({ section: section.docs, breadcrumb: crumbs.at(-1)?.label }).toEqual({
        section: section.docs,
        breadcrumb: name,
      });
    }
  });

  it('counts in the switcher the pages each scope lists, and lists each page in one scope', async () => {
    const navItems = await getNavTree({} as Parameters<typeof getNavTree>[0]);
    const scopes = [
      ...ssr(<Sidebar navItems={navItems} currentPath='/docs/elsewhere' />).matchAll(
        /<a[^>]*href="([^"]*)"[^>]*class="switchRow(?:_[^"]*)?"[^>]*><span>([^<]*)<\/span><span class="switchCount(?:_[^"]*)?">(\d+)<\/span>/g,
      ),
    ].map((m) => ({ href: decodeURIComponent(m[1]), name: m[2].replace(/&amp;/g, '&'), count: Number(m[3]) }));
    expect(scopes.length).toBeGreaterThan(5);

    // Two pages show in two scopes on purpose: each surface lists the how-to
    // guides that apply to it, and Python, which has no lifecycle pages of
    // its own, links the CLI's templates and jobs pages.
    const shared = (href: string) =>
      href.includes('/how-to/') ||
      ['/docs/tooling-&amp;-workspace/templates', '/docs/tooling-&amp;-workspace/jobs-&amp;-caching'].includes(href);
    const homes = new Map<string, string>();
    const repeated: string[] = [];
    for (const scope of scopes) {
      const sidebar = ssr(<Sidebar navItems={navItems} currentPath={scope.href} />);
      const nav = sidebar.slice(sidebar.indexOf('<nav aria-label='));
      // A leaf link carries its indent; a group link opens its group.
      const leaves = [...nav.matchAll(/<a href="([^"]*)"[^>]*style="padding-left/g)].map((m) => m[1]);
      expect({ scope: scope.name, count: scope.count }).toEqual({ scope: scope.name, count: leaves.length });
      for (const href of leaves) {
        const home = homes.get(href);
        if (home && home !== scope.name && !shared(href)) repeated.push(`${href}: ${home}, ${scope.name}`);
        homes.set(href, scope.name);
      }
    }
    expect(repeated).toEqual([]);
  });

  it('shows each page by its H1, never by its file name', async () => {
    const navItems = await getNavTree({} as Parameters<typeof getNavTree>[0]);
    const titles = new Map<string, string>();
    const visit = (items: typeof navItems) => {
      for (const item of items) {
        if (item.title) titles.set(item.name, item.title);
        if (item.children) visit(item.children);
      }
    };
    visit(navItems);
    expect(titles.get('Build An Api Service')).toBe('Build an API service');
    expect(titles.get('Ui')).toBe('UI System');
    expect(titles.get('Typescript')).toBe('TypeScript');
    expect(titles.get('Platform')).toBe('Cloud');
    expect(titles.get('Tooling & Workspace')).toBe('CLI');
    expect(titles.get('How To')).toBe('How-to guides');
  });
});
