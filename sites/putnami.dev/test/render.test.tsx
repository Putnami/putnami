import { describe, expect, it } from 'bun:test';
import type { ReactElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { ThemeProvider } from '@putnami/ui';
import DocEnhancerIsland from '../src/app/docs/[...page]/doc-enhancer.island';
import DocTocIsland from '../src/app/docs/[...page]/doc-toc.island';
import { LabsIndex } from '../src/app/docs/[...page]/labs-index';
import { CliView } from '../src/app/cli/cli-view';
import GoPage from '../src/app/go/page';
import { SSR_BENCHMARK } from '../src/app/home.benchmark';
import home from '../src/app/home.messages';
import HomePage from '../src/app/page';
import TypeScriptPage from '../src/app/typescript/page';
import { SiteHeader } from '../src/components/site-header';
import { Sidebar } from '../src/components/sidebar';
import { StatusDot } from '../src/components/tool-glyph';
import type { NavItem } from '../src/lib/docs/navigation';
import { FIRST_APP_PATH, INSTALL } from '../src/lib/first-run';
import { UNCLASSIFIED_LABEL } from '../src/lib/support/languages';
import { LABS_SURFACES } from '../src/lib/support/labs';
import { MONOREPO_TOOLS } from '../src/lib/tools';

// Static pages are pre-rendered at build, so the integration suite (which serves
// the prebuilt HTML) never exercises these shell render paths. The shell is
// router-free (it hydrates as isolated island roots), so a plain ThemeProvider
// is all that's needed to render it here — mirroring the build-time SSG pass.
function ssr(ui: ReactElement): string {
  return renderToStaticMarkup(<ThemeProvider colorMode='light'>{ui}</ThemeProvider>);
}

const navItems: NavItem[] = [
  {
    name: 'Getting Started',
    order: 1,
    contentPath: '01-getting-started',
    children: [
      {
        name: 'Introduction',
        order: 1,
        contentPath: '01-getting-started/01-introduction.md',
        children: [{ name: 'Details', order: 1, contentPath: '01-getting-started/01-introduction/01-details.md' }],
      },
    ],
  },
];

const productNavItems: NavItem[] = [
  {
    name: 'Getting Started',
    order: 1,
    contentPath: '01-getting-started',
  },
  {
    name: 'How To',
    order: 3,
    contentPath: '03-how-to',
    children: [
      { name: 'Build A Web App', order: 1, contentPath: '03-how-to/01-build-a-web-app.md' },
      { name: 'Build An Api Service', order: 2, contentPath: '03-how-to/02-build-an-api-service.md' },
      { name: 'Share Code Between Projects', order: 3, contentPath: '03-how-to/03-share-code-between-projects.md' },
    ],
  },
  {
    name: 'Tooling & Workspace',
    order: 5,
    contentPath: '05-tooling-&-workspace',
    children: [{ name: 'CLI', order: 2, contentPath: '05-tooling-&-workspace/02-cli.md' }],
  },
  {
    name: 'Frameworks',
    order: 6,
    contentPath: '06-frameworks',
    children: [
      {
        name: 'Typescript',
        order: 1,
        contentPath: '06-frameworks/01-typescript',
        children: [
          { name: 'Getting Started', order: 0, contentPath: '06-frameworks/01-typescript/00-getting-started.md' },
          {
            name: 'Extension',
            order: 0,
            contentPath: '06-frameworks/01-typescript/00-extension.md',
            children: [
              {
                name: 'Project Detection',
                order: 1,
                contentPath: '06-frameworks/01-typescript/00-extension/01-project-detection.md',
              },
            ],
          },
          { name: 'Overview', order: 1, contentPath: '06-frameworks/01-typescript/01-overview.md' },
          { name: 'Web', order: 2, contentPath: '06-frameworks/01-typescript/02-web.md' },
        ],
      },
      {
        name: 'Go',
        order: 2,
        contentPath: '06-frameworks/02-go',
        children: [{ name: 'Overview', order: 1, contentPath: '06-frameworks/02-go/01-overview.md' }],
      },
      {
        name: 'Python',
        order: 3,
        contentPath: '06-frameworks/03-python',
      },
    ],
  },
  {
    name: 'Platform',
    order: 7,
    children: [{ name: 'CI', order: 1, contentPath: '07-platform/ci' }],
  },
];

describe('router-free shell components', () => {
  it('renders no status badge when a documented surface is unclassified', () => {
    expect(ssr(<StatusDot status={undefined} />)).toBe('');
  });

  it('renders the sidebar with the active link highlighted via currentPath', () => {
    const html = ssr(<Sidebar navItems={navItems} currentPath='/docs/getting-started/introduction' />);
    expect(html).toContain('href="/docs/getting-started/introduction"');
    expect(html).toContain('data-active="true"');
  });

  it('renders the sidebar with no active link when currentPath does not match', () => {
    const html = ssr(<Sidebar navItems={navItems} currentPath='/docs/elsewhere' />);
    expect(html).toContain('Start &amp; guides');
    expect(html).not.toContain('data-active="true"');
  });

  it('scopes framework language pages as first-level product surfaces', () => {
    const html = ssr(<Sidebar navItems={productNavItems} currentPath='/docs/frameworks/typescript/overview' />);
    expect(html).toContain('TypeScript');
    expect(html).toContain('language docs');
    expect(html).toContain('href="/docs/frameworks/typescript/overview"');
    expect(html).toContain('data-active="true"');
  });

  it('groups framework sidebars around start, guides, extension, and capabilities', () => {
    const html = ssr(<Sidebar navItems={productNavItems} currentPath='/docs/frameworks/typescript/overview' />);

    const start = html.indexOf('Getting Started');
    // The guides group shows the how-to index's title.
    const guides = html.indexOf('>How To<');
    const extension = html.indexOf('Extension');
    const capabilities = html.indexOf('Framework / Capabilities');

    expect(start).toBeGreaterThan(-1);
    expect(guides).toBeGreaterThan(start);
    expect(extension).toBeGreaterThan(guides);
    expect(capabilities).toBeGreaterThan(extension);
    expect(html).toContain('href="/docs/frameworks/typescript/extension/project-detection"');
  });

  it('renders the doc enhancer island to nothing (behaviour attaches on hydration)', () => {
    // The doc body is emitted once as static HTML; this island ships no markup,
    // only the enhancement behaviour.
    expect(ssr(<DocEnhancerIsland />)).toBe('');
  });

  it('renders the doc toc island without inheriting the layout theme provider', () => {
    const html = renderToStaticMarkup(<DocTocIsland items={[{ level: 2, id: 'install', text: 'Install' }]} />);
    expect(html).toContain('On this page');
    expect(html).toContain('href="#install"');
  });
});

// The designed pages are static too: the build renders them once, so the
// integration suite only reads their prerendered HTML.
describe('designed pages', () => {
  const placeholder = /\[(?:µs|N|M|x\.x|req\/s|±%|MiB|path)\]/;

  it('renders the benchmark-led home, its install command, its start path and its doors without a placeholder', () => {
    const html = ssr(<HomePage.component />);
    expect(html).toContain(home.definitions.heroTitle);
    expect(html).toContain(INSTALL);
    expect(html).toContain(`href="${SSR_BENCHMARK.source}"`);
    expect(html).toContain(`href="${FIRST_APP_PATH}"`);
    expect(html).toContain('data-bars');
    expect(html).toContain('<table');
    expect(html).toContain('ProjectService');
    expect(html).toContain('Property &#x27;price&#x27; does not exist on type &#x27;Item&#x27;.');
    for (const door of ['/typescript', '/go', '/cli']) expect(html).toContain(`href="${door}"`);
    expect(html).not.toMatch(placeholder);
  });

  for (const [name, Page, docs] of [
    ['TypeScript', TypeScriptPage.component, '/docs/frameworks/typescript'],
    ['Go', GoPage.component, '/docs/frameworks/go'],
    ['CLI', () => <CliView statuses={{}} />, '/docs/tooling-&amp;-workspace/cli'],
  ] as const) {
    it(`renders the ${name} door page with its docs link and no placeholder`, () => {
      const html = ssr(<Page />);
      expect(html).toContain(`href="${docs}"`);
      expect(html).not.toMatch(placeholder);
    });
  }

  it('renders the CLI panel with one row per kind and status, and counts the stable languages', () => {
    const html = ssr(
      <CliView statuses={{ '@putnami/typescript': 'stable', '@putnami/go': 'stable', '@putnami/nx': 'preview' }} />,
    );
    expect(html).toContain('Two stable today.');
    expect(html).toContain('<span class="t-mono t-st t-on">stable</span>');
    // Nx is promoted: it leaves the row of the other tools and carries its own tag.
    expect(html).toMatch(/>Nx<\/span><span class="t-mono t-st t-pv">preview<\/span>/);
    expect(html).toMatch(/>Bazel, moon, Pants, Rush, Turborepo<\/span><span class="t-mono t-st">/);
    expect(ssr(<CliView statuses={{}} />)).toContain('No stable today.');
  });

  it('renders the Labs index with the status it is handed, and links each surface, language and tool', () => {
    const html = ssr(
      <LabsIndex statuses={{ '@putnami/observe': 'stable', '@putnami/rust': 'preview', '@putnami/nx': 'stable' }} />,
    );
    expect(html).toContain('data-labs-status="several"');
    for (const href of [
      ...LABS_SURFACES.map((surface) => `/docs/labs/${surface.slug}`),
      ...MONOREPO_TOOLS.map((tool) => tool.href),
      '/docs/labs/languages/rust',
      '/docs/frameworks/python',
      '/docs/labs/languages',
      '/docs/labs/monorepo-tools/adopt-putnami-on-an-existing-monorepo',
    ]) {
      expect(html).toContain(`href="${href}"`);
    }
    for (const surface of LABS_SURFACES) expect(html).toContain(surface.summary);
    expect(html).toContain('<span class="t-mono t-st t-on">stable</span>');
    expect(html).toContain('<span class="t-mono t-st t-pv">preview</span>');
    // A surface the catalog does not review claims no status.
    expect(html).toContain(`<span class="t-mono t-st">${UNCLASSIFIED_LABEL}</span>`);
    expect(html).not.toContain('<span class="t-mono t-st">experimental</span>');
  });

  it('marks the current section in the site header', () => {
    const html = ssr(<SiteHeader path='/go' />);
    expect(html).toMatch(/<a[^>]*href="\/go"[^>]*aria-current="page"|<a[^>]*aria-current="page"[^>]*href="\/go"/);
    expect(html).toContain('href="/docs/platform"');
  });
});
