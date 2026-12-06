import { describe, expect, it } from 'bun:test';
import { Glob } from 'bun';
import { readFileSync } from 'node:fs';
import { specTest } from '@putnami/spectest';
import { fileExists, joinPath } from '@putnami/utils';
import { getDocsPaths, getDocsRoot } from '../src/lib/docs/navigation.server';
import {
  docsRouteOf,
  publishedRoutes,
  REPOSITORY_BLOB_URL,
  repositoryLinkResolver,
} from '../src/lib/docs/repository-links';

/**
 * Internal-link guard over every published documentation section.
 *
 * A published page that links to `/docs/how-to/create-an-extension` or to a
 * repository path like `/typescript/samples/03-web` renders fine and 404s for
 * the reader — nothing else in the build notices. This suite resolves every
 * site-internal link against the same path map the docs loader uses, so a
 * renamed or deleted page fails here instead of in production.
 *
 * Scope is the whole published tree, including the sections copied from
 * `tooling/doc` and `<language>/doc/framework` and the lock-pinned content
 * bundle. It was originally narrowed to this project's own `doc/`, on the
 * reasoning that failing here on content this project may not edit would only
 * move the breakage. That exclusion hid 64 dead links: 59 in
 * `go/doc/framework/**` using the `/docs/go/frameworks/<page>` prefix instead
 * of the served `/docs/frameworks/go/<page>`, and 5 in
 * `typescript/doc/framework/**`. Every one of them 404'd in production while
 * this suite reported green, and two verticals closed without fixing them
 * because nothing failed. The reader does not care which project owns a page,
 * so the guard now covers what the site actually serves; a broken cross-link
 * fails the build that publishes it.
 */

/** Routes the site serves that are not docs pages. */
const NON_DOCS_ROUTES = new Set([
  '/',
  '/docs',
  '/install.sh',
  '/install.ps1',
  '/LICENSE.md',
  '/llms.txt',
  '/llms-full.txt',
  '/sitemap.xml',
  '/doc-markdown',
  '/robots.txt',
  '/favicon.ico',
]);

interface DocLink {
  file: string;
  target: string;
}

function publishedDocFiles(docsRoot: string): string[] {
  return [...new Glob('**/*.md').scanSync({ cwd: docsRoot })];
}

/** Markdown inline links, excluding images and reference definitions. */
function internalLinks(docsRoot: string, files: string[]): DocLink[] {
  const links: DocLink[] = [];
  for (const file of files) {
    const source = readFileSync(joinPath(docsRoot, file), 'utf8');
    for (const match of source.matchAll(/(!?)\[[^\]]*\]\(([^)\s]+)[^)]*\)/g)) {
      if (match[1] === '!') continue;
      const target = match[2] as string;
      // Site-internal links only: absolute URLs and pure fragments are out of
      // scope for this guard.
      if (!target.startsWith('/')) continue;
      links.push({ file, target });
    }
  }
  return links;
}

/** Every link of a markdown document that is neither a URL, a site path nor a fragment. */
function relativeLinks(source: string): string[] {
  const links: string[] = [];
  for (const match of source.matchAll(/(!?)\[[^\]]*\]\(([^)\s]+)[^)]*\)/g)) {
    const target = match[2] as string;
    if (target.startsWith('/') || target.startsWith('#') || /^[a-z][a-z0-9+.-]*:/i.test(target)) continue;
    links.push(target);
  }
  return links;
}

/** The `generate.assets` copies that publish one markdown file under the docs tree. */
function singleFileDocCopies(): { from: string; to: string }[] {
  const config = JSON.parse(readFileSync(joinPath(import.meta.dir, '..', 'putnami.json'), 'utf8')) as {
    options?: { generate?: { assets?: { from: string; to: string }[] } };
  };
  return (config.options?.generate?.assets ?? []).filter(
    (entry) => entry.to.startsWith('public/docs/') && entry.from.toLowerCase().endsWith('.md'),
  );
}

function withoutFragment(target: string): string {
  const hash = target.indexOf('#');
  return hash === -1 ? target : target.slice(0, hash);
}

describe('documentation internal links', () => {
  const docsRoot = getDocsRoot();
  const available = fileExists(docsRoot);

  it('has a generated docs tree to check', () => {
    // The generate phase populates .gen/public/docs before tests run. A missing
    // tree would silently make every assertion below vacuous.
    expect(available).toBe(true);
    expect(publishedDocFiles(docsRoot).length).toBeGreaterThan(0);
  });

  it('resolves every /docs/ link to a page the loader can serve', async () => {
    const splats = new Set(await getDocsPaths());
    const broken: string[] = [];

    for (const link of internalLinks(docsRoot, publishedDocFiles(docsRoot))) {
      const path = withoutFragment(link.target);
      if (!path.startsWith('/docs/')) continue;
      const splat = path.slice('/docs/'.length).replace(/\/+$/, '');
      if (splat === '' || splats.has(splat)) continue;
      broken.push(`${link.file} -> ${link.target}`);
    }

    expect(broken).toEqual([]);
  });

  it('never links to a repository path the site does not serve', () => {
    // `/typescript/samples/03-web` and `/samples` are repository directories,
    // not site routes. Linking one produces a 404 for every reader.
    const offenders: string[] = [];

    for (const link of internalLinks(docsRoot, publishedDocFiles(docsRoot))) {
      const path = withoutFragment(link.target);
      if (path.startsWith('/docs/') || NON_DOCS_ROUTES.has(path)) continue;
      if (path.startsWith('/dl/') || path.startsWith('/schemas/') || path.startsWith('/assets/')) continue;
      offenders.push(`${link.file} -> ${link.target}`);
    }

    expect(offenders).toEqual([]);
  });

  specTest(
    'never leaves a relative link in a page published as a single file',
    {
      feature: 'putnami-dev/public-documentation',
      requirement: 'every-language-and-tool-is-published',
      check: 'single-file-copies-carry-no-relative-link',
    },
    () => {
      // A page copied on its own is published without the files beside it in
      // the repository, so a relative link resolves against a directory the
      // site does not serve. Such a page links a published page by its /docs
      // route and anything else by its full URL.
      const copies = singleFileDocCopies();
      expect(copies.length).toBeGreaterThanOrEqual(13);
      const offenders: string[] = [];
      for (const copy of copies) {
        const published = copy.to.slice('public/docs/'.length);
        for (const target of relativeLinks(readFileSync(joinPath(docsRoot, published), 'utf8'))) {
          offenders.push(`${published} -> ${target}`);
        }
      }
      expect(offenders).toEqual([]);
    },
  );

  it('renders no link that a browser would resolve against the page URL', async () => {
    // A page copied from a project's doc/ folder links its neighbours by their
    // repository path. The prerender resolves each one in the repository and
    // writes the route that publishes it, or the file on GitHub: a relative
    // href left in the HTML lands on a 404.
    const splats = new Set(await getDocsPaths());
    const rendered = [...new Glob('**/*.md.rendered.json').scanSync({ cwd: docsRoot })];
    expect(rendered.length).toBeGreaterThan(0);
    const offenders: string[] = [];
    for (const file of rendered) {
      const { html } = JSON.parse(readFileSync(joinPath(docsRoot, file), 'utf8')) as { html: string };
      for (const match of html.matchAll(/<a\s[^>]*href="([^"]*)"/g)) {
        const href = (match[1] as string).replaceAll('&amp;', '&');
        if (href.startsWith('#') || /^[a-z][a-z0-9+.-]*:/i.test(href) || href.startsWith('//')) continue;
        const path = withoutFragment(href).split('?')[0] as string;
        if (path.startsWith('/docs/')) {
          const splat = decodeURIComponent(path.slice('/docs/'.length)).replace(/\/+$/, '');
          if (splat === '' || splats.has(splat)) continue;
        } else if (path === '/docs' || NON_DOCS_ROUTES.has(path) || /^\/(dl|schemas|assets)\//.test(path)) {
          continue;
        }
        offenders.push(`${file} -> ${href}`);
      }
    }
    expect(offenders).toEqual([]);
  });

  it('publishes the generated support page as a resolvable route', async () => {
    const splats = new Set(await getDocsPaths());
    expect(splats.has('support')).toBe(true);
  });

  it('keeps every documented section reachable from an index page', async () => {
    // Each top-level section must expose an index the nav can point at, or the
    // section exists in the tree but has no front door.
    const splats = new Set(await getDocsPaths());
    for (const section of [
      'getting-started',
      'concepts',
      'how-to',
      'principles',
      'frameworks',
      'labs',
      'labs/languages',
      'labs/monorepo-tools',
      'support',
    ]) {
      expect(splats.has(section)).toBe(true);
    }
  });

  specTest(
    'publishes the complete cross-cutting system model in the docs tree',
    {
      feature: 'putnami-dev/public-documentation',
      requirement: 'system-model-is-published',
      check: 'system-model-pages-are-published',
    },
    async () => {
      const splats = new Set(await getDocsPaths());
      for (const path of ['why', 'concepts', 'protocols', 'agents']) {
        expect(splats.has(path)).toBe(true);
      }

      expect(readFileSync(joinPath(docsRoot, '00-why', 'index.md'), 'utf8')).toContain('What follows from the bet');
      expect(readFileSync(joinPath(docsRoot, '02-concepts', 'index.md'), 'utf8')).toContain(
        'the layers that make the system legible',
      );
      expect(readFileSync(joinPath(docsRoot, '05-protocols', 'index.md'), 'utf8')).toContain(
        'A protocol is a wire contract',
      );
      expect(readFileSync(joinPath(docsRoot, '06-agents', 'index.md'), 'utf8')).toContain('It can **operate** it');
    },
  );
});

describe('repository links', () => {
  const routes = publishedRoutes([
    { source: '/tooling/sdd-extension/doc/index.md', dist: 'public/docs/13-labs/01-spec-driven-development/index.md' },
    {
      source: '/tooling/sdd-extension/doc/03-commands.md',
      dist: 'public/docs/13-labs/01-spec-driven-development/03-commands.md',
    },
    { source: '/go/doc/framework/22-api-endpoints.md', dist: 'public/docs/09-frameworks/02-go/22-api-endpoints.md' },
  ]);

  it('names a published page by the route the navigation gives it', () => {
    expect(docsRouteOf('public/docs/08-tooling-&-workspace/01-cli.md')).toBe('/docs/tooling-&-workspace/cli');
    expect(docsRouteOf('public/docs/01-getting-started/index.md')).toBe('/docs/getting-started');
    expect(docsRouteOf('public/docs/index.md')).toBe('/docs');
  });

  it('sends a link to a published page to its route, with its anchor', () => {
    const resolve = repositoryLinkResolver('/tooling/sdd-extension/doc/index.md', routes);
    expect(resolve('./03-commands.md')).toBe('/docs/labs/spec-driven-development/commands');
    expect(resolve('03-commands.md#flags')).toBe('/docs/labs/spec-driven-development/commands#flags');
    // GitHub keeps a hyphen per space; the site folds them into one.
    expect(resolve('03-commands.md#init-and-sync--the-authoring-half')).toBe(
      '/docs/labs/spec-driven-development/commands#init-and-sync-the-authoring-half',
    );
    // A directory whose index the site publishes is its route.
    expect(resolve('.')).toBe('/docs/labs/spec-driven-development');
    expect(resolve('../../../go/doc/framework/22-api-endpoints.md')).toBe('/docs/frameworks/go/api-endpoints');
  });

  it('sends a link to a file the site does not publish to GitHub', () => {
    const resolve = repositoryLinkResolver('/tooling/sdd-extension/doc/03-commands.md', routes);
    expect(resolve('../../cli/doc/adr/0013-sdd-as-a-standalone-extension.md')).toBe(
      `${REPOSITORY_BLOB_URL}/tooling/cli/doc/adr/0013-sdd-as-a-standalone-extension.md`,
    );
    expect(resolve('../../../protocols/features/README.md#scope')).toBe(
      `${REPOSITORY_BLOB_URL}/protocols/features/README.md#scope`,
    );
  });

  it('leaves URLs, site paths, anchors and links out of the repository unchanged', () => {
    const resolve = repositoryLinkResolver('/tooling/sdd-extension/doc/index.md', routes);
    for (const href of ['https://bun.sh', '/docs/why', '#usage', 'mailto:a@b.c', '../../../../outside.md']) {
      expect(resolve(href)).toBe(href);
    }
  });
});
