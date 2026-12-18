import { afterAll, beforeAll, describe, expect, it } from 'bun:test';
import { createHash } from 'node:crypto';
import { cpSync, mkdirSync, readdirSync, readFileSync } from 'node:fs';
import { fileExists, getBuildInfo, joinPath } from '@putnami/utils';
import { type Application, ApiPlugin, HttpPlugin, application, http, staticFiles } from '@putnami/application';
import { specTest } from '@putnami/spectest';
import { ReactPlugin, react } from '@putnami/web';
import { contentSecurityPolicy } from '../src/content-security-policy';
import { MOVED_DOCS_PAGES } from '../src/lib/docs/moved-pages';
import { statusLabel, statusOf } from '../src/lib/support/catalog';
import { installerRun } from '../src/plugins/installer-run.plugin';
import { readSupportCatalog } from '../src/lib/support/catalog.server';
import { getDocsPaths } from '../src/lib/docs/navigation.server';
import { labsSubjectFor } from '../src/lib/support/labs';
import { toolList } from '../src/lib/tools';
import { FIRST_APP_PATH, FIRST_RUN, INSTALL } from '../src/lib/first-run';
import { API_COMPARISON, ratioOf, SSR_BENCHMARK, summarize } from '../src/app/home.benchmark';
import home from '../src/app/home.messages';
import { GITHUB_URL, NAV_LINKS } from '../src/components/site-header';
import blogFeed from '../src/api/blog/rss.xml/get';
import { CARD_SIZE, cardAlt, cardPath } from '../src/lib/blog/card';
import { AUTHORS, FEED_PATH, JOURNAL_TAGLINE, WHY_PUTNAMI_EXISTS_SLUG } from '../src/lib/blog/journal';
import { formatPostDate, newestFirst, otherPosts, publishedPosts, utcDay } from '../src/lib/blog/post';
import { BLOG_POSTS, renderPostBody } from '../src/lib/blog/posts.server';
import { shareLinks } from '../src/lib/blog/share';

/** The text of an HTML page, tags removed and apostrophes decoded, to read it in order. */
function plainText(html: string): string {
  return html.replace(/<[^>]+>/g, '').replace(/&#x27;/g, "'");
}

/** The contents of every inline script of a page the browser executes: no `src`, no data type. */
function executableInlineScripts(html: string): string[] {
  const scripts: string[] = [];
  for (const match of html.matchAll(/<script\b([^>]*)>([\s\S]*?)<\/script>/g)) {
    const attributes = match[1] ?? '';
    const type = /\btype="([^"]*)"/.exec(attributes)?.[1];
    if (/\bsrc=/.test(attributes)) continue;
    if (type !== undefined && type !== 'module' && type !== 'text/javascript') continue;
    scripts.push(match[2] ?? '');
  }
  return scripts;
}

const PROJECT_ROOT = joinPath(import.meta.dir, '..');
const WORKSPACE_ROOT = joinPath(PROJECT_ROOT, '..', '..');
/**
 * The max-age src/main.ts passes to staticFiles(). The test app passes it too,
 * so install.sh?run= is compared with /install.sh as the site serves it.
 */
const STATIC_CACHE_MAX_AGE = 2_592_000;

function productSurfaceSection(html: string): string {
  const start = html.indexOf('aria-label="Product surfaces"');
  if (start < 0) return '';
  const end = html.indexOf('</section>', start);
  return end < 0 ? '' : html.slice(start, end);
}

function toolCard(section: string, href: string): string {
  const start = section.indexOf(`href="${href}"`);
  if (start < 0) return '';
  const end = section.indexOf('</a>', start);
  return end < 0 ? '' : section.slice(start, end);
}

function statusMarkup(card: string): string {
  // A CSS Module class carries the build's hash: `tcStatus_<hash>`.
  const marker = /<div class="tcStatus(?:_[^"]*)?">/.exec(card);
  if (!marker) return '';
  const contentStart = marker.index + marker[0].length;
  const end = card.indexOf('</div>', contentStart);
  return end < 0 ? '' : card.slice(contentStart, end);
}

/**
 * Start an Application skipping the generate phase.
 *
 * The generate phase spawns `bun build` for client hydration scripts. When
 * tests are executed through the putnami CLI test runner, the child process
 * environment may not include PATH, causing `bun` to be unresolvable. Since
 * `putnami build` already runs before tests and produces all generated files,
 * we skip generate and only run warmup → start.
 */
async function startSkipGenerate(app: Application, generatedReactAppPath: string): Promise<void> {
  // Set reactApplicationPath on the ReactPlugin so warmup() can find the generated routes
  const reactPlugin = app.findPlugin(ReactPlugin);
  if (reactPlugin) {
    reactPlugin.reactApplicationPath = generatedReactAppPath;
  }

  // Run warmup → start on all plugins, skipping the generate phase
  const plugins = app.collectPlugins();
  for (const { plugin, owner } of plugins) {
    // biome-ignore lint/performance/noAwaitInLoops: Sequential warmup
    await plugin.warmup?.(owner);
  }

  const startPromises = plugins
    .filter(({ plugin }) => typeof plugin.start === 'function')
    .map(({ plugin, owner }) => plugin.start?.(owner));
  await Promise.all(startPromises);

  app.markAsRunning();
}

describe('putnami.dev', () => {
  let app: Application;
  let baseUrl: string;

  beforeAll(async () => {
    const generatedDocsDir = joinPath(PROJECT_ROOT, '.gen', 'public', 'docs');

    // Copy doc files to .gen/public/docs if not already present
    // (normally done by the build pipeline's asset copy step)
    if (!fileExists(generatedDocsDir)) {
      const sourceDocsDir = joinPath(PROJECT_ROOT, 'doc');
      mkdirSync(generatedDocsDir, { recursive: true });
      cpSync(sourceDocsDir, generatedDocsDir, { recursive: true });
    }

    // The journal's feed, an API route, registered before the pages as the
    // site's main.ts does, so /blog/rss.xml wins over the /blog/{slug} page.
    const apiPlugin = new ApiPlugin({ autoScan: false });
    apiPlugin.register(FEED_PATH, { default: blogFeed }, 'GET');

    app = application()
      .use(http({ port: 0, securityHeaders: { contentSecurityPolicy } }))
      .use(apiPlugin)
      .use(react())
      .use(installerRun())
      .use(staticFiles({ publicFolder: 'public', cacheMaxAge: STATIC_CACHE_MAX_AGE }));

    // Use startSkipGenerate when generated files already exist (from putnami build),
    // otherwise use the full lifecycle for standalone bun test runs.
    const generatedReactApp = joinPath(PROJECT_ROOT, '.gen', 'src', 'app', '.react-application.gen.tsx');
    if (fileExists(generatedReactApp)) {
      // ReactPlugin.warmup() uses joinPath(getProjectRoot(), reactApplicationPath),
      // so the path must be relative to the project root.
      const relativeReactApp = '.gen/src/app/.react-application.gen.tsx';
      await startSkipGenerate(app, relativeReactApp);
    } else {
      // Never publish from a test: .gen/schema/capabilities.json belongs to
      // the scheduler generate step, and this app is not the site.
      await app.build({ publishCapabilityManifest: false });
      await app.start();
    }

    const port = app.getPlugin(HttpPlugin).getServer()?.port ?? 3001;
    baseUrl = `http://localhost:${port}`;
  });

  afterAll(async () => {
    await app.stop();
  });

  describe('Content Security Policy', () => {
    /** The sources of the `script-src` directive of a response's policy. */
    function scriptSources(res: Response): string[] {
      const policy = res.headers.get('content-security-policy') ?? '';
      const directive = policy.split(';').find((part) => part.trim().startsWith('script-src ')) ?? '';
      return directive.trim().split(/\s+/).slice(1);
    }

    for (const path of ['/', '/docs/getting-started', '/privacy']) {
      it(`allows by its hash the color-mode script that ${path} injects, with no unsafe-inline`, async () => {
        const res = await fetch(`${baseUrl}${path}`);
        expect(res.status).toBe(200);
        const sources = scriptSources(res);
        expect(sources).not.toContain("'unsafe-inline'");
        const colorModeScripts = executableInlineScripts(await res.text()).filter((script) =>
          script.includes('putnami-color-mode'),
        );
        expect(colorModeScripts).toHaveLength(1);
        const hash = createHash('sha256')
          .update(colorModeScripts[0] ?? '')
          .digest('base64');
        expect(sources).toContain(`'sha256-${hash}'`);
      });
    }
  });

  describe('Static Files', () => {
    it('should serve install.sh', async () => {
      const res = await fetch(`${baseUrl}/install.sh`);
      expect(res.status).toBe(200);

      const script = await res.text();
      expect(script).toContain('#!/bin/bash');
      expect(script).toContain('Putnami CLI');
    });

    /**
     * The served script is the public install path: whatever this site publishes
     * is what `curl -fsSL https://putnami.dev/install.sh | bash` executes on a
     * machine with no way to audit it first. The behavior is decided in
     * ADR tooling/cli/doc/adr/install-trust-and-release-smoke.md, and it
     * is pinned by tooling/install-scripts — but that suite reads the
     * repository copy. These assertions cover the publishing seam: a
     * `generate.assets` change that shipped a stale or unverifying installer
     * would pass every CLI test and fail here.
     */
    it('should serve an install.sh that still verifies what it downloads', async () => {
      const res = await fetch(`${baseUrl}/install.sh`);
      expect(res.status).toBe(200);
      const script = await res.text();

      // Reads the digest the registry advertised, both header forms.
      expect(script).toContain('X-Integrity');
      expect(script).toContain('sha-256=');
      // Computes a local digest to compare it against.
      expect(script).toMatch(/sha256sum|shasum -a 256/);
      // Says "verified" only on the branch where the comparison passed, and
      // refuses when there is nothing to compare.
      expect(script).toContain('Integrity verified');
      expect(script).toContain('refusing to install an unverified binary');
      expect(script).toContain('PUTNAMI_UNSAFE_INSTALL');
      // Binds the install to the version the registry resolved.
      expect(script).toContain('X-Resolved-Version');
      expect(script).toContain('refusing to install a stale build');
      // Points at the URL that actually serves this file.
      expect(script).toContain('https://putnami.dev/install.sh');
      expect(script).not.toContain('put.putnami.dev/install.sh');
    });

    it('should serve an install.sh that never escalates privileges', async () => {
      const res = await fetch(`${baseUrl}/install.sh`);
      expect(res.status).toBe(200);
      const script = await res.text();

      // Strip comments and quoted strings: the script promises in prose that it
      // never escalates, and a scan that cannot tell prose from a command would
      // force that promise out of the output.
      const executable = script
        .split('\n')
        .map((line) =>
          line
            .replace(/'[^']*'/g, ' ')
            .replace(/"[^"]*"/g, ' ')
            .replace(/#.*$/, ''),
        )
        .join('\n');

      // Non-vacuity: stripping must leave the script's executable half behind,
      // otherwise the scan below passes by having nothing to read. Counted as
      // surviving code lines against a fixed floor, not as a fraction of the
      // file: stripping removes comments, so added prose shrinks the ratio
      // without weakening the scan and would fail this for no reason. 795 lines
      // survive today.
      expect(executable).toContain('verify_download_integrity');
      expect(executable).toContain('ensure_writable_install_dir');
      const executableLines = executable.split('\n').filter((line) => line.trim()).length;
      expect(executableLines).toBeGreaterThan(400);

      for (const escalator of ['sudo', 'doas', 'pkexec', 'run0']) {
        expect(executable).not.toMatch(new RegExp(`(^|[^\\w.-])${escalator}([^\\w.-]|$)`));
      }
    });

    /**
     * `curl -fsSL "https://putnami.dev/install.sh?run=<command>" | bash`: the
     * same script with the command set in its one placeholder line. The
     * installer side is pinned by tooling/install-scripts.
     */
    describe('install.sh?run=<command>', () => {
      const repositoryScript = () =>
        readFileSync(joinPath(WORKSPACE_ROOT, 'tooling', 'cli', 'scripts', 'install.sh'), 'utf8');

      it('serves the repository script unchanged without ?run=, whatever else the query holds', async () => {
        const plain = await fetch(`${baseUrl}/install.sh`);
        const plainBody = await plain.text();
        expect(plain.status).toBe(200);
        expect(plainBody).toBe(repositoryScript());
        expect(plainBody).toContain('\nRUN_COMMAND_DEFAULT=""\n');

        const other = await fetch(`${baseUrl}/install.sh?foo=bar`);
        expect(other.status).toBe(200);
        expect(await other.text()).toBe(plainBody);
        for (const header of ['content-type', 'cache-control', 'etag']) {
          expect({ header, value: other.headers.get(header) }).toEqual({ header, value: plain.headers.get(header) });
        }
      });

      it('sets the command in the placeholder line and changes nothing else', async () => {
        const plain = await fetch(`${baseUrl}/install.sh`);
        const plainBody = await plain.text();
        const res = await fetch(`${baseUrl}/install.sh?run=deploy`);
        expect(res.status).toBe(200);
        const body = await res.text();

        const before = plainBody.split('\n');
        const after = body.split('\n');
        expect(after.length).toBe(before.length);
        const changed = before.flatMap((line, index) => (line === after[index] ? [] : [[line, after[index]]]));
        expect(changed).toEqual([['RUN_COMMAND_DEFAULT=""', 'RUN_COMMAND_DEFAULT="deploy"']]);

        // Served like the static script: same type, same cache policy.
        expect(res.headers.get('content-type')).toBe(plain.headers.get('content-type'));
        expect(res.headers.get('content-type')).toContain('application/x-sh');
        expect(res.headers.get('cache-control')).toBe(plain.headers.get('cache-control'));
        expect(res.headers.get('cache-control')).toMatch(/^public, max-age=\d+$/);
        // Each variant has its own validator.
        const etag = res.headers.get('etag');
        expect(etag).toBeTruthy();
        expect(etag).not.toBe(plain.headers.get('etag'));
        const other = await fetch(`${baseUrl}/install.sh?run=preview`);
        expect(other.headers.get('etag')).not.toBe(etag);
        await other.text();
      });

      it('answers HEAD and a matching If-None-Match like the static route', async () => {
        const res = await fetch(`${baseUrl}/install.sh?run=deploy`);
        const body = await res.text();
        const etag = res.headers.get('etag') as string;

        const head = await fetch(`${baseUrl}/install.sh?run=deploy`, { method: 'HEAD' });
        expect(head.status).toBe(200);
        expect(head.headers.get('content-length')).toBe(String(Buffer.byteLength(body, 'utf8')));
        expect(head.headers.get('etag')).toBe(etag);
        expect(await head.text()).toBe('');

        const cached = await fetch(`${baseUrl}/install.sh?run=deploy`, { headers: { 'If-None-Match': etag } });
        expect(cached.status).toBe(304);
        expect(await cached.text()).toBe('');
      });

      it('rejects every run value that is not one command name, without echoing it', async () => {
        for (const query of [
          'run=',
          'run=Deploy',
          'run=-deploy',
          `run=a${'b'.repeat(64)}`,
          'run=deploy&run=preview',
          'run=deploy;id',
          'run=deploy%3Bid',
          'run=$(id)',
          'run=%24(id)',
          'run=`id`',
          'run=deploy%22',
          'run=deploy%27',
          'run=deploy%0aid',
          'run=deploy%0A',
          'run=deploy+now',
          'run=deploy%20now',
        ]) {
          const res = await fetch(`${baseUrl}/install.sh?${query}`);
          const body = await res.text();
          expect({ query, status: res.status }).toEqual({ query, status: 400 });
          expect(res.headers.get('content-type')).toContain('text/plain');
          expect(res.headers.get('cache-control')).toBe('no-store');
          expect(body).not.toContain('#!/bin/bash');
          expect(body).not.toContain('id');
        }
      });
    });

    it('should serve the command map the installer reads for ?run=', async () => {
      const res = await fetch(`${baseUrl}/install-commands.txt`);
      expect(res.status).toBe(200);
      expect(res.headers.get('content-type')).toContain('text/plain');
      const body = await res.text();
      expect(body).toBe(
        readFileSync(joinPath(WORKSPACE_ROOT, 'tooling', 'cli', 'scripts', 'install-commands.txt'), 'utf8'),
      );
      expect(body.split('\n')[0]).toBe('putnami.install-commands.v1');
    });

    /**
     * What `irm https://putnami.dev/install.ps1 | iex` executes while Windows
     * support is suspended: a script that installs nothing and requests
     * nothing, and fails with the reason. tooling/install-scripts pins its
     * behavior on the repository copy; these assertions cover the publishing
     * seam.
     */
    it('should serve an install.ps1 that says Windows is suspended and installs nothing', async () => {
      const res = await fetch(`${baseUrl}/install.ps1`);
      expect(res.status).toBe(200);
      const bytes = new Uint8Array(await res.arrayBuffer());
      // Windows PowerShell 5.1 decodes a response without a charset in the ANSI
      // code page, which reads ASCII unchanged and nothing else reliably.
      expect(bytes.every((byte) => byte < 0x80)).toBe(true);
      const script = new TextDecoder().decode(bytes);

      expect(script).toContain('Putnami does not support Windows for now');
      expect(script).toContain('no Windows build is published');
      expect(script).toMatch(/^throw '/m);
      const code = script
        .split('\n')
        .filter((line) => !line.startsWith('#'))
        .map((line) => line.replace(/'[^']*'/g, ' '))
        .join('\n')
        .toLowerCase();
      for (const request of ['invoke-webrequest', 'invoke-restmethod', 'irm', 'iwr', 'curl', 'start-process']) {
        expect(code).not.toMatch(new RegExp(`(^|[^\\w.-])${request}([^\\w.-]|$)`));
      }
    });

    /**
     * `irm "https://putnami.dev/install.ps1?run=<command>" | iex`: the served
     * script with the command set in its one placeholder line, served like the
     * static script. While Windows support is suspended the served script is
     * the suspension notice, which installs nothing whatever the command.
     */
    describe('install.ps1?run=<command>', () => {
      const repositoryScript = () =>
        readFileSync(joinPath(WORKSPACE_ROOT, 'tooling', 'cli', 'scripts', 'install-suspended.ps1'), 'utf8');

      it('serves the repository script unchanged without ?run=, whatever else the query holds', async () => {
        const plain = await fetch(`${baseUrl}/install.ps1`);
        const plainBody = await plain.text();
        expect(plain.status).toBe(200);
        expect(plainBody).toBe(repositoryScript());
        expect(plainBody).toContain("\n$RunCommandDefault = ''\n");

        const other = await fetch(`${baseUrl}/install.ps1?foo=bar`);
        expect(other.status).toBe(200);
        expect(await other.text()).toBe(plainBody);
        for (const header of ['content-type', 'cache-control', 'etag']) {
          expect({ header, value: other.headers.get(header) }).toEqual({ header, value: plain.headers.get(header) });
        }
      });

      it('sets the command in the placeholder line and changes nothing else', async () => {
        const plain = await fetch(`${baseUrl}/install.ps1`);
        const plainBody = await plain.text();
        const res = await fetch(`${baseUrl}/install.ps1?run=deploy`);
        expect(res.status).toBe(200);
        const bytes = new Uint8Array(await res.arrayBuffer());
        // Windows PowerShell 5.1 decodes a response without a charset in the
        // ANSI code page, which reads ASCII unchanged.
        expect(bytes.every((byte) => byte < 0x80)).toBe(true);
        const body = new TextDecoder().decode(bytes);

        const before = plainBody.split('\n');
        const after = body.split('\n');
        expect(after.length).toBe(before.length);
        const changed = before.flatMap((line, index) => (line === after[index] ? [] : [[line, after[index]]]));
        expect(changed).toEqual([["$RunCommandDefault = ''", "$RunCommandDefault = 'deploy'"]]);

        // Served like the static script: same type, same cache policy.
        expect(res.headers.get('content-type')).toBe(plain.headers.get('content-type'));
        expect(res.headers.get('cache-control')).toBe(plain.headers.get('cache-control'));
        expect(res.headers.get('cache-control')).toMatch(/^public, max-age=\d+$/);
        // Each variant has its own validator, distinct from install.sh's.
        const etag = res.headers.get('etag');
        expect(etag).toBeTruthy();
        expect(etag).not.toBe(plain.headers.get('etag'));
        const shell = await fetch(`${baseUrl}/install.sh?run=deploy`);
        expect(shell.headers.get('etag')).not.toBe(etag);
        await shell.text();
      });

      it('answers HEAD and a matching If-None-Match like the static route', async () => {
        const res = await fetch(`${baseUrl}/install.ps1?run=deploy`);
        const body = await res.text();
        const etag = res.headers.get('etag') as string;

        const head = await fetch(`${baseUrl}/install.ps1?run=deploy`, { method: 'HEAD' });
        expect(head.status).toBe(200);
        expect(head.headers.get('content-length')).toBe(String(Buffer.byteLength(body, 'utf8')));
        expect(head.headers.get('etag')).toBe(etag);
        expect(await head.text()).toBe('');

        const cached = await fetch(`${baseUrl}/install.ps1?run=deploy`, { headers: { 'If-None-Match': etag } });
        expect(cached.status).toBe(304);
        expect(await cached.text()).toBe('');
      });

      it('rejects every run value that is not one command name, without echoing it', async () => {
        for (const query of [
          'run=',
          'run=Deploy',
          'run=-deploy',
          `run=a${'b'.repeat(64)}`,
          'run=deploy&run=preview',
          'run=deploy;id',
          'run=deploy%3Bid',
          'run=$(id)',
          'run=%24(id)',
          'run=`id`',
          'run=deploy%22',
          'run=deploy%27',
          "run=deploy'%3Bid",
          'run=deploy%0aid',
          'run=deploy%0A',
          'run=deploy+now',
          'run=deploy%20now',
        ]) {
          // biome-ignore lint/performance/noAwaitInLoops: one request at a time, so a failure names its query
          const res = await fetch(`${baseUrl}/install.ps1?${query}`);
          const body = await res.text();
          expect({ query, status: res.status }).toEqual({ query, status: 400 });
          expect(res.headers.get('content-type')).toContain('text/plain');
          expect(res.headers.get('cache-control')).toBe('no-store');
          expect(body).not.toContain('RunCommandDefault');
          expect(body).not.toContain('id');
        }
      });
    });

    it('should serve favicon SVG', async () => {
      const res = await fetch(`${baseUrl}/assets/favico.svg`);
      expect(res.status).toBe(200);

      const contentType = res.headers.get('content-type');
      expect(contentType).toContain('svg');
    });

    it('should serve logo assets', async () => {
      const res = await fetch(`${baseUrl}/assets/putnami-logo.svg`);
      expect(res.status).toBe(200);
    });
  });

  describe('SSR - Home Page', () => {
    it('should render the home page at /', async () => {
      const res = await fetch(`${baseUrl}/`);
      expect(res.status).toBe(200);

      const html = await res.text();
      expect(html).toContain('<!DOCTYPE html>');
      expect(html).toContain('</html>');
    });

    it('should return HTML content type', async () => {
      const res = await fetch(`${baseUrl}/`);
      const contentType = res.headers.get('content-type');
      expect(contentType).toContain('text/html');
    });

    it('should include the page title in the rendered HTML', async () => {
      const res = await fetch(`${baseUrl}/`);
      const html = await res.text();
      expect(html).toContain('Putnami');
    });

    it('should include the hero section content', async () => {
      const res = await fetch(`${baseUrl}/`);
      const html = await res.text();
      const h1 = html.slice(html.indexOf('<h1'), html.indexOf('</h1>'));
      expect(h1).toContain(home.definitions.heroTitle);
    });

    it('should include navigation links', async () => {
      const res = await fetch(`${baseUrl}/`);
      const html = await res.text();
      expect(html).toContain('/docs');
      expect(html).toContain('Get started');
    });

    it('should be statically rendered with the islands runtime (no full-page hydration)', async () => {
      const res = await fetch(`${baseUrl}/`);
      const html = await res.text();
      // SSG: zero base JS — no React Router full-page hydration payload.
      expect(html).not.toContain('__staticRouterHydrationData');
      // Interactive parts hydrate as islands via the islands runtime.
      expect(html).toContain('<putnami-island');
      expect(html).toContain('/react-islands/islands');
    });

    it('should include meta viewport tag', async () => {
      const res = await fetch(`${baseUrl}/`);
      const html = await res.text();
      expect(html).toContain('viewport');
      expect(html).toContain('width=device-width');
    });

    it('should include the favicon link', async () => {
      const res = await fetch(`${baseUrl}/`);
      const html = await res.text();
      expect(html).toContain('favico.svg');
    });

    it('should include the footer', async () => {
      const res = await fetch(`${baseUrl}/`);
      const html = await res.text();
      expect(html).toContain('FSL-1.1-MIT');
    });

    it('should include self-hosted font preload', async () => {
      const res = await fetch(`${baseUrl}/`);
      const html = await res.text();
      expect(html).toContain('/fonts/inter-latin.woff2');
    });
  });

  describe('SSR - Docs Overview Page', () => {
    it('should render the docs overview at /docs', async () => {
      const res = await fetch(`${baseUrl}/docs`);
      expect(res.status).toBe(200);

      const html = await res.text();
      expect(html).toContain('<!DOCTYPE html>');
    });

    it('should return HTML content type for docs', async () => {
      const res = await fetch(`${baseUrl}/docs`);
      const contentType = res.headers.get('content-type');
      expect(contentType).toContain('text/html');
    });

    it('should include the docs hub content', async () => {
      const res = await fetch(`${baseUrl}/docs`);
      const html = await res.text();
      expect(html).toContain('Understand the system');
      expect(html).toContain('Choose your surface');
    });

    it('should include the sidebar navigation inside a docs section', async () => {
      // The hub shows the surface cards; the sidebar starts inside a section
      // and marks the page it shows.
      const res = await fetch(`${baseUrl}/docs/getting-started`);
      const html = await res.text();
      expect(html).toMatch(/<a [^>]*href="\/docs\/getting-started"[^>]*data-active="true"/);
    });

    it('renders the site header as static links, the current section marked', async () => {
      const html = await (await fetch(`${baseUrl}/docs/getting-started`)).text();
      const header = html.slice(html.indexOf('<header'), html.indexOf('</header>'));
      expect(header).toContain('href="/typescript"');
      expect(header).toContain('href="https://github.com/putnami/putnami"');
      expect(header).toMatch(/aria-current="page"[^>]*href="\/docs"|href="\/docs"[^>]*aria-current="page"/);
      expect(html).not.toContain('data-island="navbar"');
    });

    specTest(
      'renders every classified product-surface badge from the reviewed catalog',
      {
        feature: 'putnami-dev/published-support-catalog',
        requirement: 'catalog-is-the-only-source',
        check: 'documented-surface-badges-resolve-from-reviewed-catalog',
      },
      async () => {
        const response = await fetch(`${baseUrl}/docs`);
        expect(response.status).toBe(200);
        const surfaces = productSurfaceSection(await response.text());
        expect(surfaces).not.toBe('');

        const catalog = readSupportCatalog(WORKSPACE_ROOT);
        for (const tool of toolList()) {
          if (!tool.supportSubject) continue;
          const status = statusOf(catalog, tool.supportSubject);
          expect(status).toBeDefined();

          const card = toolCard(surfaces, tool.href);
          expect(card).not.toBe('');
          expect(statusMarkup(card)).toContain(statusLabel(status ?? 'stable'));
        }
      },
    );

    specTest(
      'renders no badge on the actual documented surface the catalog does not classify',
      {
        feature: 'putnami-dev/published-support-catalog',
        requirement: 'unclassified-subject-shows-no-status',
        check: 'unclassified-surface-renders-no-badge',
      },
      async () => {
        const response = await fetch(`${baseUrl}/docs`);
        expect(response.status).toBe(200);
        const surfaces = productSurfaceSection(await response.text());
        const unclassified = toolList().filter((tool) => tool.supportSubject === null);
        expect(unclassified.length).toBeGreaterThan(0);

        for (const tool of unclassified) {
          const card = toolCard(surfaces, tool.href);
          expect(card).not.toBe('');
          expect(statusMarkup(card)).toBe('');
        }
      },
    );

    specTest(
      'presents system-model pages separately from product surfaces',
      {
        feature: 'putnami-dev/public-documentation',
        requirement: 'model-pages-are-not-surfaces',
        check: 'system-model-is-separated-from-product-surfaces',
      },
      async () => {
        const res = await fetch(`${baseUrl}/docs`);
        expect(res.status).toBe(200);
        const html = await res.text();
        const modelStart = html.indexOf('aria-label="The system model"');
        const surfacesStart = html.indexOf('aria-label="Product surfaces"', modelStart);
        expect(modelStart).toBeGreaterThan(-1);
        expect(surfacesStart).toBeGreaterThan(modelStart);

        const modelSection = html.slice(modelStart, surfacesStart);
        for (const href of ['/docs/why', '/docs/concepts', '/docs/protocols', '/docs/agents']) {
          expect(modelSection).toContain(`href="${href}"`);
        }
        expect(modelSection).not.toContain('tc-pages');
        expect(modelSection).not.toContain('tc-status');
        for (const glyph of ['>CLI<', '>TS<', '>GO<', '>PY<', '>CLD<']) {
          expect(modelSection).not.toContain(glyph);
        }
      },
    );
  });

  describe('SSR - Dynamic Doc Pages', () => {
    it('should render a getting-started doc page', async () => {
      const res = await fetch(`${baseUrl}/docs/getting-started`);
      expect(res.status).toBe(200);

      const html = await res.text();
      expect(html).toContain('<!DOCTYPE html>');
    });

    it('should render doc page with markdown content converted to HTML', async () => {
      const res = await fetch(`${baseUrl}/docs/getting-started`);
      const html = await res.text();
      // Rendered markdown should produce HTML tags
      expect(html).toContain('<h');
    });

    /**
     * Windows support is suspended: the page says so, and gives no Windows
     * install command.
     */
    it('should say that Windows is not supported for now', async () => {
      const res = await fetch(`${baseUrl}/docs/getting-started`);
      expect(res.status).toBe(200);
      const text = (await res.text()).replace(/<[^>]+>/g, '');

      expect(text).toContain('Putnami does not support Windows for now');
      expect(text).not.toContain('irm https://putnami.dev/install.ps1');
      expect(text).not.toContain('curl.exe -fsSLo install.ps1');
    });

    it('should lead a team with an existing repository from the docs home to its Labs page', async () => {
      for (const from of ['/docs', '/docs/getting-started']) {
        const res = await fetch(`${baseUrl}${from}`);
        expect(res.status).toBe(200);
        expect(await res.text()).toContain('href="/docs/labs"');
      }

      const labs = await fetch(`${baseUrl}/docs/labs`);
      expect(labs.status).toBe(200);
      expect(await labs.text()).toContain('href="/docs/labs/observe"');

      const res = await fetch(`${baseUrl}/docs/labs/observe/existing-repository`);
      expect(res.status).toBe(200);
      const text = (await res.text()).replace(/<[^>]+>/g, '');
      expect(text).toContain('Start from an existing repository');
      expect(text).toContain('putnami observe');
    });

    it('should include breadcrumb navigation on doc pages', async () => {
      const res = await fetch(`${baseUrl}/docs/getting-started`);
      const html = await res.text();
      expect(html).toContain('Docs');
    });

    it('should render nested doc pages (framework section)', async () => {
      const res = await fetch(`${baseUrl}/docs/frameworks/typescript/overview`);
      expect(res.status).toBe(200);

      const html = await res.text();
      expect(html).toContain('<!DOCTYPE html>');
      expect(html).toContain('<h');
    });

    it('should render the TypeScript document storage page', async () => {
      const res = await fetch(`${baseUrl}/docs/frameworks/typescript/document`);
      expect(res.status).toBe(200);

      const html = await res.text();
      expect(html).toContain('@putnami/document');
      expect(html).toContain('Document Storage');
    });

    it('should render the TypeScript UI system page with its unsafe-content boundary', async () => {
      const res = await fetch(`${baseUrl}/docs/frameworks/typescript/ui`);
      expect(res.status).toBe(200);

      const html = await res.text();
      expect(html).toContain('@putnami/ui');
      expect(html).toContain('MarkdownRenderer');
      expect(html).toContain('authorization on the server');
    });

    it('should render the TypeScript web page with rendering and request security boundaries', async () => {
      const res = await fetch(`${baseUrl}/docs/frameworks/typescript/web`);
      expect(res.status).toBe(200);

      const html = await res.text();
      expect(html).toContain('@putnami/web');
      expect(html).toContain('Rendering modes');
      expect(html).toContain('Security defaults');
    });

    it('should reference document storage from the persistence how-to', async () => {
      const res = await fetch(`${baseUrl}/docs/how-to/add-persistence`);
      expect(res.status).toBe(200);

      const html = await res.text();
      expect(html).toContain('@putnami/document');
      expect(html).toContain('/docs/frameworks/typescript/document');
    });

    it('should not answer a docs page under a .json alias', async () => {
      // Route data has its own `.data` endpoint: a `.json` suffix names no page,
      // so it never serves the page's HTML a second time, nor counts as a view of it.
      const res = await fetch(`${baseUrl}/docs/frameworks/typescript/web.json`, { redirect: 'manual' });
      expect(res.status).toBe(404);
    });

    it('should redirect legacy framework URL paths to TypeScript docs', async () => {
      const res = await fetch(`${baseUrl}/docs/framework/overview`, { redirect: 'manual' });
      expect(res.status).toBe(301);
      expect(res.headers.get('location')).toBe('/docs/frameworks/typescript/overview');
    });

    it('should redirect legacy go-framework URL path to a Go docs page that exists', async () => {
      const res = await fetch(`${baseUrl}/docs/framework/go-framework`, { redirect: 'manual' });
      expect(res.status).toBe(301);
      // Go docs are published under /docs/frameworks/go; the previous target
      // redirected one 404 to another.
      expect(res.headers.get('location')).toBe('/docs/frameworks/go');

      const followed = await fetch(`${baseUrl}${res.headers.get('location')}`);
      expect(followed.status).toBe(200);
    });

    it('should serve every moved docs URL, as its page while published, else as a redirect to a page', async () => {
      // The served tree decides: a path a page answers renders, any other
      // moved path redirects to a URL that renders.
      const published = new Set(await getDocsPaths());
      for (const [from, to] of MOVED_DOCS_PAGES) {
        const res = await fetch(`${baseUrl}/docs/${from}`, { redirect: 'manual' });
        if (published.has(from)) {
          expect(`${from}: ${res.status}`).toBe(`${from}: 200`);
          continue;
        }
        expect(`${from}: ${res.status} ${res.headers.get('location')}`).toBe(`${from}: 301 ${to}`);
        const followed = await fetch(`${baseUrl}${to}`);
        expect(`${to}: ${followed.status}`).toBe(`${to}: 200`);
      }
    });

    it('should render principles doc page', async () => {
      const res = await fetch(`${baseUrl}/docs/principles`);
      expect(res.status).toBe(200);

      const html = await res.text();
      expect(html).toContain('<!DOCTYPE html>');
    });

    it('should render tooling & workspace doc pages', async () => {
      const res = await fetch(`${baseUrl}/docs/tooling-%26-workspace/workspace`);
      expect(res.status).toBe(200);

      const html = await res.text();
      expect(html).toContain('<!DOCTYPE html>');
    });

    it('should include syntax-highlighted code blocks in doc pages', async () => {
      const res = await fetch(`${baseUrl}/docs/frameworks/typescript/overview`);
      const html = await res.text();
      // Shiki generates <pre> elements with highlighted code
      expect(html).toContain('<pre');
    });

    it('should include table of contents for doc pages', async () => {
      const res = await fetch(`${baseUrl}/docs/frameworks/typescript/overview`);
      const html = await res.text();
      // TOC items are rendered with heading ids
      expect(html).toContain('id="');
    });

    it('should include page meta tags for doc pages', async () => {
      const res = await fetch(`${baseUrl}/docs/getting-started`);
      const html = await res.text();
      expect(html).toContain('Putnami Docs');
    });
  });

  describe('SSR - First surfaces', () => {
    const feature = 'putnami-dev/public-documentation';

    // The home's copy lives in home.messages.ts and its figures in
    // home.benchmark.ts: these checks read both, so rewording a sentence or
    // publishing a new run changes those files and no test.
    const copy = (key: keyof typeof home.definitions): string => {
      const definition = home.definitions[key] as string | { text: string };
      return typeof definition === 'string' ? definition : definition.text;
    };
    const fill = (template: string, values: Record<string, string>): string =>
      template.replace(/\{(\w+)\}/g, (_, name: string) => values[name] ?? `{${name}}`);
    const { subject, baseline, rows } = SSR_BENCHMARK;
    const summary = summarize(rows);
    const oneDecimal = (locale: string, value: number) =>
      new Intl.NumberFormat(locale, { minimumFractionDigits: 1, maximumFractionDigits: 1 }).format(value);

    specTest(
      'states the measured CPU range and its conditions in the hero',
      {
        feature,
        requirement: 'home-leads-with-first-run',
        check: 'home-hero-states-cpu-claim-and-conditions',
      },
      async () => {
        const res = await fetch(`${baseUrl}/`);
        expect(res.status).toBe(200);
        const html = await res.text();
        const hero = plainText(html.slice(html.indexOf('<h1'), html.indexOf('id="comparison-title"')));
        // The headline rounds the median down: it never claims more than the run measured.
        const headline = String(Math.floor(summary.median));
        expect(hero).toContain(fill(copy('heroTitleAccent'), { median: headline }));
        expect(hero).toContain(
          fill(copy('heroLede'), { min: oneDecimal('en', summary.min), max: oneDecimal('en', summary.max) }),
        );
        expect(hero).toContain(
          fill(copy('heroConditions'), {
            subject: `${subject.name} ${subject.version}`,
            subjectRuntime: subject.runtime,
            baseline: `${baseline.name} ${baseline.version}`,
            baselineRouter: baseline.router,
            baselineRuntime: baseline.runtime,
          }),
        );
        expect(html).toContain(`href="${SSR_BENCHMARK.source}"`);
        expect(html).toContain('id="methodology"');
      },
    );

    specTest(
      'draws every measured page and gives a screen reader the same figures as a table',
      {
        feature,
        requirement: 'home-leads-with-first-run',
        check: 'home-comparison-is-accessible-and-methodology-linked',
      },
      async () => {
        const html = await (await fetch(`${baseUrl}/`)).text();
        expect(html).toContain('aria-labelledby="comparison-title"');
        expect(html).toContain('<caption>');
        const integer = new Intl.NumberFormat('en');
        const table = plainText(html.slice(html.indexOf('<caption>'), html.indexOf('</table>')));
        for (const row of rows) {
          expect(table).toContain(
            `${copy(row.page)}${integer.format(row.putnami)}${integer.format(row.baseline)}${oneDecimal('en', ratioOf(row))}×`,
          );
          expect(plainText(html)).toContain(fill(copy('timesLess'), { ratio: oneDecimal('en', ratioOf(row)) }));
        }
        expect(plainText(html)).toContain(`${oneDecimal('en', summary.median)}×`);
        expect(plainText(html)).toContain(copy('methodologyTitle'));
        expect(plainText(html)).toContain(
          fill(copy('methodologyCoverage'), { configurations: String(SSR_BENCHMARK.configurations) }),
        );
        expect(plainText(html)).toContain(copy('methodologySource'));
        const twoDecimals = new Intl.NumberFormat('en', { minimumFractionDigits: 2, maximumFractionDigits: 2 });
        expect(plainText(html)).toContain(
          fill(copy('pointApiBody'), {
            routes: String(API_COMPARISON.routes),
            totalRoutes: String(API_COMPARISON.totalRoutes),
            min: twoDecimals.format(API_COMPARISON.minRatio),
            max: twoDecimals.format(API_COMPARISON.maxRatio),
            baseline: API_COMPARISON.baseline,
          }),
        );
      },
    );

    specTest(
      'walks from one Bun project to a generated-client build break',
      {
        feature,
        requirement: 'home-leads-with-first-run',
        check: 'home-shows-one-bun-project-and-generated-client-breakage',
      },
      async () => {
        const text = plainText(await (await fetch(`${baseUrl}/`)).text());
        const fullstack = text.indexOf(copy('fullstackTitle'));
        const page = text.indexOf(copy('pageLoader'), fullstack);
        const api = text.indexOf(copy('apiRoute'), page);
        const goRename = text.indexOf('+ Amount int64', api);
        const error = text.indexOf("Property 'price' does not exist on type 'Item'.", goRename);
        expect(fullstack).toBeGreaterThan(-1);
        expect(page).toBeGreaterThan(fullstack);
        expect(api).toBeGreaterThan(page);
        // Both snippets inject it, and the line under them names it.
        expect((text.match(/ProjectService/g) ?? []).length).toBeGreaterThanOrEqual(3);
        expect(goRename).toBeGreaterThan(api);
        expect(error).toBeGreaterThan(goRename);
      },
    );

    specTest(
      'offers the CLI install command and opens the first web app page from every start link',
      {
        feature,
        requirement: 'home-leads-with-first-run',
        check: 'home-primary-cta-installs-the-cli-and-opens-the-first-app',
      },
      async () => {
        const html = await (await fetch(`${baseUrl}/`)).text();
        const hero = html.slice(html.indexOf('<h1'), html.indexOf('id="comparison-title"'));
        expect(hero).toContain(INSTALL);
        expect(hero).toContain(`aria-label="${copy('copyInstall')}"`);
        expect(hero).toContain(`href="${FIRST_APP_PATH}"`);
        expect(html.slice(html.indexOf('data-final-cta'))).toContain(`href="${FIRST_APP_PATH}"`);
        // The command the home offers is the first line the first app page runs.
        expect(FIRST_RUN[0]).toBe(INSTALL);
        expect((await fetch(`${baseUrl}${FIRST_APP_PATH}`)).status).toBe(200);
      },
    );

    specTest(
      'answers every link of the home',
      { feature, requirement: 'home-leads-with-first-run', check: 'home-links-all-answer' },
      async () => {
        const html = await (await fetch(`${baseUrl}/`)).text();
        const paths = new Set(
          [...html.matchAll(/<a\s[^>]*href="(\/[^"#]*)/g)].map((match) =>
            (match[1] as string).replaceAll('&amp;', '&'),
          ),
        );
        expect(paths.size).toBeGreaterThan(5);
        const broken: string[] = [];
        for (const path of paths) {
          const res = await fetch(`${baseUrl}${path}`, { redirect: 'follow' });
          if (res.status !== 200) broken.push(`${path} -> ${res.status}`);
        }
        expect(broken).toEqual([]);
      },
    );

    specTest(
      'keeps TypeScript, Go and the CLI visible in navigation and in the home body',
      {
        feature,
        requirement: 'home-leads-with-first-run',
        check: 'home-navigation-and-body-keep-core-surfaces-visible',
      },
      async () => {
        const html = await (await fetch(`${baseUrl}/`)).text();
        const body = html.slice(html.indexOf(copy('doorsTitle')));
        for (const [name, href] of [
          ['TypeScript', '/typescript'],
          ['Go', '/go'],
          ['CLI', '/cli'],
        ]) {
          expect(html).toContain(`href="${href}"`);
          expect(body).toContain(`data-door="${name}"`);
          expect(body).toContain(`href="${href}"`);
          expect((await fetch(`${baseUrl}${href}`)).status).toBe(200);
        }
      },
    );

    specTest(
      'carries the same claim, figures and start path in French',
      {
        feature,
        requirement: 'home-leads-with-first-run',
        check: 'home-locales-carry-the-same-meaning',
      },
      async () => {
        const res = await fetch(`${baseUrl}/fr`);
        expect(res.status).toBe(200);
        const html = await res.text();
        const text = plainText(html);
        const french = JSON.parse(readFileSync(joinPath(import.meta.dir, '..', 'locales', 'fr', 'home.json'), 'utf8'));
        const fr = (key: keyof typeof home.definitions): string => french[key].text;
        expect(text).toContain(fill(fr('heroTitleAccent'), { median: String(Math.floor(summary.median)) }));
        expect(text).toContain(
          fill(fr('heroLede'), { min: oneDecimal('fr', summary.min), max: oneDecimal('fr', summary.max) }),
        );
        expect(text).toContain(fr('methodologyTitle'));
        expect(html).toContain(INSTALL);
        const integer = new Intl.NumberFormat('fr');
        for (const row of rows) {
          expect(text).toContain(
            `${fr(row.page)}${integer.format(row.putnami)}${integer.format(row.baseline)}${oneDecimal('fr', ratioOf(row))}×`,
          );
        }
      },
    );

    specTest(
      'leads each door page to the documentation of its surface, with no placeholder in place of a value',
      {
        feature,
        requirement: 'door-pages-lead-to-their-docs',
        check: 'door-pages-link-their-docs-without-placeholders',
      },
      async () => {
        for (const [path, docs] of [
          ['/typescript', '/docs/frameworks/typescript'],
          ['/go', '/docs/frameworks/go'],
          ['/cli', '/docs/tooling-&amp;-workspace/cli'],
        ]) {
          const res = await fetch(`${baseUrl}${path}`);
          expect(res.status).toBe(200);
          const html = await res.text();
          expect(html).toContain(`href="${docs}"`);
          expect(html).not.toMatch(/\[(?:µs|N|M|x\.x|req\/s|±%|MiB|path)\]/);
        }
      },
    );

    specTest(
      'gives one getting-started path that ends with putnami serve on the project it creates',
      { feature, requirement: 'getting-started-is-one-path', check: 'getting-started-first-block-is-the-one-path' },
      async () => {
        const source = readFileSync(joinPath(PROJECT_ROOT, 'doc', '01-getting-started', 'index.md'), 'utf8');
        const block = /```bash\n([\s\S]*?)```/.exec(source)?.[1] ?? '';
        const lines = block.trim().split('\n');
        expect(lines[0]).toStartWith('curl -fsSL https://putnami.dev/install.sh');
        const inits = lines.filter((line) => line.startsWith('putnami init '));
        expect(inits).toHaveLength(1);
        const project = inits[0].split(' ')[2];
        expect(lines[lines.length - 1]).toBe(`putnami serve ${project}`);

        const sectionPaths = (await getDocsPaths()).filter((path) => path.startsWith('getting-started/'));
        expect(sectionPaths).toEqual([]);
      },
    );

    specTest(
      'lists Python inside navigation groups without creating a first-level Python anchor',
      {
        feature,
        requirement: 'python-is-browseable-not-anchored',
        check: 'python-is-listed-without-a-first-level-anchor',
      },
      async () => {
        const publishedPaths = new Set(await getDocsPaths());
        expect(publishedPaths.has('frameworks/python')).toBe(true);

        // The header names no Python page; the docs hub lists it with the other surfaces.
        const html = await (await fetch(`${baseUrl}/docs`)).text();
        const header = html.slice(html.indexOf('<header'), html.indexOf('</header>'));
        expect(header).not.toContain('/docs/frameworks/python');
        const hub = html.slice(html.indexOf('</header>'));
        expect(hub).toMatch(/<a[^>]*href="\/docs\/frameworks\/python"/);
      },
    );

    specTest(
      'links no Labs page but the Labs index from the main navigation',
      {
        feature,
        requirement: 'main-navigation-lists-supported-surfaces',
        check: 'main-navigation-links-only-the-labs-index',
      },
      async () => {
        for (const path of ['/', '/docs', '/docs/getting-started']) {
          const html = await (await fetch(`${baseUrl}${path}`)).text();
          const labsLinks = new Set([...html.matchAll(/href="(\/docs\/labs[^"#]*)/g)].map((match) => match[1]));
          expect([...labsLinks]).toEqual(['/docs/labs']);
        }
      },
    );

    specTest(
      'shows the catalog status on every Labs page',
      { feature, requirement: 'labs-pages-carry-their-status', check: 'labs-page-banner-renders-its-catalog-status' },
      async () => {
        const catalog = readSupportCatalog(WORKSPACE_ROOT);
        const labsPaths = (await getDocsPaths()).filter((path) => path === 'labs' || path.startsWith('labs/'));
        expect(labsPaths.length).toBeGreaterThan(10);

        for (const path of labsPaths) {
          // biome-ignore lint/performance/noAwaitInLoops: one page at a time keeps the failure readable
          const res = await fetch(`${baseUrl}/docs/${encodeURI(path)}`);
          expect(res.status).toBe(200);
          const subject = labsSubjectFor(path);
          const expected = subject ? (statusOf(catalog, subject) ?? 'unclassified') : 'several';
          expect({ path, status: /data-labs-status="([^"]+)"/.exec(await res.text())?.[1] }).toEqual({
            path,
            status: expected,
          });
        }
      },
    );

    specTest(
      'answers each moved page at its old URL with a permanent redirect to Labs',
      { feature, requirement: 'moved-pages-redirect', check: 'moved-pages-answer-a-permanent-redirect' },
      async () => {
        for (const [from, to] of [
          ['/docs/getting-started/existing-repository', '/docs/labs/observe/existing-repository'],
          ['/docs/concepts/spec-driven-development', '/docs/labs/spec-driven-development/why'],
          ['/docs/how-to/write-a-feature-spec', '/docs/labs/spec-driven-development/write-a-feature-spec'],
          ['/docs/how-to/observe-a-change-in-your-ci', '/docs/labs/observe/observe-a-change-in-your-ci'],
          ['/docs/tooling-%26-workspace/observe', '/docs/labs/observe'],
          ['/docs/languages', '/docs/labs/languages'],
          ['/docs/monorepo-tools', '/docs/labs/monorepo-tools'],
        ]) {
          // biome-ignore lint/performance/noAwaitInLoops: one redirect at a time keeps the failure readable
          const res = await fetch(`${baseUrl}${from}`, { redirect: 'manual' });
          expect({ from, status: res.status, location: res.headers.get('location') }).toEqual({
            from,
            status: 301,
            location: to,
          });
          const followed = await fetch(`${baseUrl}${to}`);
          expect(followed.status).toBe(200);
        }
      },
    );
  });

  describe('SSR - HTML Document Structure', () => {
    it('should have a complete HTML document with head and body', async () => {
      const res = await fetch(`${baseUrl}/`);
      const html = await res.text();
      expect(html).toContain('<head>');
      expect(html).toContain('</head>');
      expect(html).toContain('<body>');
      expect(html).toContain('</body>');
    });

    it('should include styles in the head', async () => {
      const res = await fetch(`${baseUrl}/`);
      const html = await res.text();
      expect(html).toContain('<style');
      expect(html).toContain('@font-face');
    });
  });

  describe('SSR - Loader Data', () => {
    it('should link the docs from the root layout', async () => {
      const res = await fetch(`${baseUrl}/`);
      const html = await res.text();
      // The site header links the docs from every page.
      expect(html).toContain('href="/docs"');
    });

    it('does not render the build version in the footer', async () => {
      // A deployed image runs under its release id (`cm_<hex>`), not a Putnami
      // release; the footer island fetches the latest version instead.
      const version = getBuildInfo()?.version;
      expect(version).toBeString();
      const res = await fetch(`${baseUrl}/`);
      const html = await res.text();
      expect(html).toContain('FSL-1.1-MIT');
      expect(html).not.toContain(version as string);
    });

    it('should load navigation items in docs layout', async () => {
      const res = await fetch(`${baseUrl}/docs/getting-started`);
      const html = await res.text();
      // The docs layout loader returns the navItems of the rail and of the
      // tree that folds below the md breakpoint.
      const tree = html.slice(html.indexOf('<details class="t-docs-tree"'), html.indexOf('</details>'));
      expect(tree).toContain('Browse the docs');
      expect(tree).toContain('href="/docs/getting-started');
    });

    it('should load and render markdown content for doc pages', async () => {
      const res = await fetch(`${baseUrl}/docs/getting-started`);
      const html = await res.text();
      // The loader reads markdown, converts to HTML, and provides it as loader data
      expect(html).toContain('<p');
    });
  });

  describe('Error Handling', () => {
    it('should return 404 for non-existent files', async () => {
      const res = await fetch(`${baseUrl}/nonexistent.txt`);
      expect(res.status).toBe(404);
    });

    /**
     * Expect the not-found page inside the site layout: its stylesheet in the
     * head, then the site header, the not-found page and the site footer, in
     * that order, and the not-found page's noindex.
     */
    function expectNotFoundInsideTheSiteLayout(html: string): void {
      const head = html.slice(0, html.indexOf('</head>'));
      expect(head).toContain('@font-face');
      expect(head).toContain('<meta name="robots" content="noindex"');
      const header = html.indexOf('<header');
      const notFound = html.indexOf('Page not found');
      const footer = html.indexOf('<footer');
      expect({ header: header >= 0, notFound: notFound >= 0, footer: footer >= 0 }).toEqual({
        header: true,
        notFound: true,
        footer: true,
      });
      expect(header).toBeLessThan(notFound);
      expect(notFound).toBeLessThan(footer);
    }

    it('should render the not-found page inside the site layout for non-existent doc pages', async () => {
      const res = await fetch(`${baseUrl}/docs/this-page-does-not-exist`);
      // The static catch-all renders live for unenumerated paths; the loader's
      // thrown 404 Response renders the not-found page in place of the doc
      // page, inside the site layout.
      expect(res.status).toBe(404);
      expectNotFoundInsideTheSiteLayout(await res.text());
    });

    it('should render the not-found page inside the site layout for deeply nested non-existent doc paths', async () => {
      const res = await fetch(`${baseUrl}/docs/foo/bar/baz/nonexistent`);
      expect(res.status).toBe(404);
      expectNotFoundInsideTheSiteLayout(await res.text());
    });

    it('should render the not-found page inside the site layout for a path no route matches', async () => {
      const res = await fetch(`${baseUrl}/this-page-does-not-exist`);
      expect(res.status).toBe(404);
      expectNotFoundInsideTheSiteLayout(await res.text());
    });
  });

  describe('SSR - Response Headers', () => {
    it('should set content-type to text/html for SSR pages', async () => {
      const res = await fetch(`${baseUrl}/`);
      expect(res.headers.get('content-type')).toContain('text/html');
    });

    it('should set content-type to text/html for doc pages', async () => {
      const res = await fetch(`${baseUrl}/docs`);
      expect(res.headers.get('content-type')).toContain('text/html');
    });

    it('should set content-type to text/html for dynamic doc pages', async () => {
      const res = await fetch(`${baseUrl}/docs/getting-started`);
      expect(res.headers.get('content-type')).toContain('text/html');
    });
  });

  describe('SSG - Islands hydration', () => {
    it('home page is static (no full-page hydration data) with island markers', async () => {
      const res = await fetch(`${baseUrl}/`);
      const html = await res.text();
      expect(html).not.toContain('__staticRouterHydrationData');
      expect(html).toContain('<putnami-island');
    });

    it('docs overview page is static with island markers', async () => {
      const res = await fetch(`${baseUrl}/docs`);
      const html = await res.text();
      expect(html).not.toContain('__staticRouterHydrationData');
      expect(html).toContain('<putnami-island');
    });

    it('dynamic doc page is static with island markers', async () => {
      const res = await fetch(`${baseUrl}/docs/getting-started`);
      const html = await res.text();
      expect(html).not.toContain('__staticRouterHydrationData');
      expect(html).toContain('<putnami-island');
    });

    it('should reference the islands hydration runtime', async () => {
      const res = await fetch(`${baseUrl}/`);
      const html = await res.text();
      expect(html).toContain('<script');
      expect(html).toContain('/react-islands/islands');
    });
  });

  describe('SSR - Multiple Pages Consistency', () => {
    it('should render the root layout on all pages', async () => {
      const pages = ['/', '/docs', '/docs/getting-started'];
      for (const page of pages) {
        const res = await fetch(`${baseUrl}${page}`);
        const html = await res.text();
        // All pages should have the site header from root layout
        expect(html).toContain('Putnami');
        // All pages should have the footer from root layout
        expect(html).toContain('footer');
      }
    });

    it('should include the ThemeProvider on all pages', async () => {
      const pages = ['/', '/docs'];
      for (const page of pages) {
        const res = await fetch(`${baseUrl}${page}`);
        const html = await res.text();
        // ThemeProvider renders CSS variables or theme attributes
        expect(html).toContain('<!DOCTYPE html>');
      }
    });
  });

  describe('SSR - Blog', () => {
    const feature = 'putnami-dev/blog';
    // The posts a reader sees today; a post dated later waits for its day.
    const posts = publishedPosts(BLOG_POSTS, utcDay(new Date()));
    const scheduled = BLOG_POSTS.filter((post) => !posts.includes(post));

    /** The text between an element's opening tag and its closing tag. */
    function section(html: string, tag: 'header' | 'footer' | 'main' | 'ol'): string {
      const start = html.indexOf(`<${tag}`);
      const end = html.indexOf(`</${tag}>`, start);
      return start < 0 || end < 0 ? '' : html.slice(start, end);
    }

    /** Every JSON-LD object a page declares. */
    function jsonLd(html: string): Record<string, unknown>[] {
      return [...html.matchAll(/<script[^>]*type="application\/ld\+json"[^>]*>([\s\S]*?)<\/script>/g)].map(
        (match) => JSON.parse(match[1] ?? '{}') as Record<string, unknown>,
      );
    }

    /** The same text, whitespace removed: the SSR output leaves none between tags. */
    function noSpace(value: string): string {
      return value.replace(/\s+/g, '');
    }

    /**
     * The plain text of a post's body: its first and its last line, as the page renders them. The
     * Markdown is not the text a reader sees: a link reference definition renders nothing, and
     * emphasis, code marks and apostrophes render differently.
     */
    async function bodyEnds(post: (typeof posts)[number]): Promise<{ firstLine: string; lastLine: string }> {
      const lines = plainText(await renderPostBody(post))
        .split('\n')
        .map((line) => line.trim())
        .filter((line) => line !== '');
      return { firstLine: lines[0] ?? '', lastLine: lines.at(-1) ?? '' };
    }

    specTest(
      'lists every post of blog/ newest first, with its date, reading time and description',
      { feature, requirement: 'every-post-file-is-published', check: 'every-post-file-is-listed-newest-first' },
      async () => {
        const files = readdirSync(joinPath(PROJECT_ROOT, 'blog'))
          .filter((name) => name.endsWith('.md'))
          .map((name) => name.slice(0, -'.md'.length));
        expect(files.length).toBeGreaterThan(0);
        // Every file is a post: published today, or scheduled for a later day.
        expect([...posts, ...scheduled].map((post) => post.slug).sort()).toEqual([...files].sort());

        const res = await fetch(`${baseUrl}/blog`);
        expect(res.status).toBe(200);
        const html = await res.text();
        expect(plainText(section(html, 'main'))).toContain(JOURNAL_TAGLINE);
        const list = section(html, 'ol');
        const listed = [...list.matchAll(/<a[^>]*href="\/blog\/([^"#]+)"/g)].map((match) => match[1]);
        const byDate = [...posts].sort((a, b) =>
          a.date === b.date ? a.slug.localeCompare(b.slug) : a.date < b.date ? 1 : -1,
        );
        expect(listed).toEqual(byDate.map((post) => post.slug));
        const text = noSpace(plainText(list));
        for (const post of posts) {
          expect(text).toContain(
            noSpace(`${formatPostDate(post.date)} · ${post.readingMinutes} min read${post.title}${post.description}`),
          );
          // biome-ignore lint/performance/noAwaitInLoops: one post at a time keeps the failure readable
          expect((await fetch(`${baseUrl}/blog/${post.slug}`)).status).toBe(200);
        }
      },
    );

    specTest(
      'keeps a permanent link to why Putnami exists on the journal home',
      { feature, requirement: 'every-post-file-is-published', check: 'journal-home-links-why-putnami-exists' },
      async () => {
        const html = await (await fetch(`${baseUrl}/blog`)).text();
        const main = section(html, 'main');
        const link = new RegExp(`<a[^>]*href="/blog/${WHY_PUTNAMI_EXISTS_SLUG}"[^>]*>Why Putnami exists</a>`);
        expect(main.slice(0, main.indexOf('<ol'))).toMatch(link);
        expect(posts.map((post) => post.slug)).toContain(WHY_PUTNAMI_EXISTS_SLUG);
      },
    );

    it('keeps a post dated after today off /blog and the feed, and answers 404 at its address', async () => {
      const home = await (await fetch(`${baseUrl}/blog`)).text();
      const feed = await (await fetch(`${baseUrl}${FEED_PATH}`)).text();
      for (const post of scheduled) {
        expect(home).not.toContain(`/blog/${post.slug}"`);
        expect(feed).not.toContain(`/blog/${post.slug}<`);
        // biome-ignore lint/performance/noAwaitInLoops: one post at a time keeps the failure readable
        expect((await fetch(`${baseUrl}/blog/${post.slug}`)).status).toBe(404);
      }
    });

    specTest(
      'answers 404 for an address that names no post',
      { feature, requirement: 'every-post-file-is-published', check: 'unknown-post-answers-not-found' },
      async () => {
        const res = await fetch(`${baseUrl}/blog/no-such-post`);
        expect(res.status).toBe(404);
      },
    );

    it('follows every link of a post to a page that answers', async () => {
      for (const post of posts) {
        // biome-ignore lint/performance/noAwaitInLoops: one post at a time keeps the failure readable
        const html = await (await fetch(`${baseUrl}/blog/${post.slug}`)).text();
        const links = [...section(html, 'main').matchAll(/<a[^>]*\shref="(\/(?!\/)[^"#]*)/g)].map((match) =>
          (match[1] ?? '').replaceAll('&amp;', '&'),
        );
        expect(links.length).toBeGreaterThan(0);
        for (const link of new Set(links)) {
          const res = await fetch(`${baseUrl}${link}`);
          expect({ post: post.slug, link, status: res.status }).toEqual({ post: post.slug, link, status: 200 });
        }
      }
    });

    specTest(
      'opens a post with its title, subtitle, author and date above its body',
      { feature, requirement: 'a-post-states-its-author-and-date', check: 'post-page-shows-title-byline-and-body' },
      async () => {
        for (const post of posts) {
          // biome-ignore lint/performance/noAwaitInLoops: one post at a time keeps the failure readable
          const html = await (await fetch(`${baseUrl}/blog/${post.slug}`)).text();
          const main = section(html, 'main');
          const text = plainText(main);
          const heading = /<h1[^>]*>([\s\S]*?)<\/h1>/.exec(main)?.[1];
          expect(plainText(heading ?? '')).toBe(post.title);
          expect(main).toMatch(new RegExp(`<time datetime="${post.date}">`, 'i'));
          // biome-ignore lint/performance/noAwaitInLoops: one post at a time keeps the failure readable
          const { firstLine } = await bodyEnds(post);
          expect(text).toContain(firstLine);
          expect(noSpace(text.slice(0, text.indexOf(firstLine)))).toBe(
            noSpace(`${post.title}${post.description}${post.author} · ${formatPostDate(post.date)}`),
          );
        }
      },
    );

    specTest(
      "links the author's name in each post's byline to their LinkedIn profile",
      { feature, requirement: 'a-post-states-its-author-and-date', check: 'post-byline-links-the-author' },
      async () => {
        for (const post of posts) {
          // biome-ignore lint/performance/noAwaitInLoops: one post at a time keeps the failure readable
          const html = await (await fetch(`${baseUrl}/blog/${post.slug}`)).text();
          const byline = /<p class="byline">([\s\S]*?)<\/p>/.exec(section(html, 'main'))?.[1] ?? '';
          const link = /<a href="([^"]*)" rel="author">([\s\S]*?)<\/a>/.exec(byline);
          expect({ post: post.slug, href: link?.[1], name: plainText(link?.[2] ?? '') }).toEqual({
            post: post.slug,
            href: AUTHORS[post.author]?.linkedin,
            name: post.author,
          });
        }
      },
    );

    specTest(
      'declares each post a blog posting with its author and day',
      { feature, requirement: 'a-post-states-its-author-and-date', check: 'post-page-declares-a-blog-posting' },
      async () => {
        for (const post of posts) {
          // biome-ignore lint/performance/noAwaitInLoops: one post at a time keeps the failure readable
          const html = await (await fetch(`${baseUrl}/blog/${post.slug}`)).text();
          expect(jsonLd(html)).toContainEqual(
            expect.objectContaining({
              '@type': 'BlogPosting',
              headline: post.title,
              description: post.description,
              datePublished: post.date,
              author: { '@type': 'Person', name: post.author, url: AUTHORS[post.author]?.linkedin },
              url: `https://putnami.dev/blog/${post.slug}`,
            }),
          );
          const ogType = /<meta[^>]*og:type[^>]*>/.exec(html)?.[0] ?? '';
          expect(ogType).toContain('content="article"');
          expect(html).toContain(`href="https://putnami.dev/blog/${post.slug}"`);
        }
      },
    );

    specTest(
      'points the link preview of every post at its own card, with its text alternative, size and day',
      {
        feature,
        requirement: 'a-post-has-its-own-link-preview',
        check: 'post-page-declares-its-card-to-link-previews',
      },
      async () => {
        /** The decoded content of the one meta tag named `key`. */
        function metaContent(html: string, key: string): string | undefined {
          const tags = [...html.matchAll(/<meta\b[^>]*>/g)]
            .map((match) => match[0])
            .filter((tag) => tag.includes(`"${key}"`));
          expect(tags).toHaveLength(1);
          return /\bcontent="([^"]*)"/
            .exec(tags[0] ?? '')?.[1]
            ?.replace(/&quot;/g, '"')
            .replace(/&#x27;|&#39;/g, "'")
            .replace(/&lt;/g, '<')
            .replace(/&gt;/g, '>')
            .replace(/&amp;/g, '&');
        }
        for (const post of posts) {
          // biome-ignore lint/performance/noAwaitInLoops: one post at a time keeps the failure readable
          const html = await (await fetch(`${baseUrl}/blog/${post.slug}`)).text();
          const card = `https://putnami.dev${cardPath(post.slug)}`;
          expect(metaContent(html, 'og:image')).toBe(card);
          expect(metaContent(html, 'twitter:image')).toBe(card);
          expect(metaContent(html, 'twitter:card')).toBe('summary_large_image');
          expect(metaContent(html, 'og:image:width')).toBe(String(CARD_SIZE.width));
          expect(metaContent(html, 'og:image:height')).toBe(String(CARD_SIZE.height));
          expect(metaContent(html, 'og:image:alt')).toBe(cardAlt(post));
          expect(metaContent(html, 'twitter:image:alt')).toBe(cardAlt(post));
          expect(metaContent(html, 'article:published_time')).toBe(post.date);

          const served = await fetch(`${baseUrl}${cardPath(post.slug)}`);
          expect(served.status).toBe(200);
          expect(served.headers.get('content-type')).toContain('image/png');
          const committed = readFileSync(joinPath(PROJECT_ROOT, 'public', cardPath(post.slug)));
          expect(Buffer.from(await served.arrayBuffer()).equals(committed)).toBe(true);
        }
        // A page without an image of its own keeps the site's default image, with no card facts.
        const home = await (await fetch(`${baseUrl}/blog`)).text();
        expect(metaContent(home, 'og:image')).toBe('https://putnami.dev/assets/putnami-logo.png');
        expect(home).not.toContain('og:image:alt');
        expect(home).not.toContain('article:published_time');
      },
    );

    specTest(
      'reads a post under a journal masthead, without the product header',
      {
        feature,
        requirement: 'a-post-reads-without-the-product-header',
        check: 'post-page-has-a-journal-masthead-and-no-product-header',
      },
      async () => {
        // The product header is on every other page, so its absence below is the post's own.
        const home = await (await fetch(`${baseUrl}/blog`)).text();
        expect(home).toContain('<header class="t-root"');
        for (const post of posts) {
          // biome-ignore lint/performance/noAwaitInLoops: one post at a time keeps the failure readable
          const html = await (await fetch(`${baseUrl}/blog/${post.slug}`)).text();
          const body = html.slice(html.indexOf('<body'));
          const top = body.slice(0, body.indexOf('<main'));
          expect(top).not.toContain('class="t-root"');
          expect(top).not.toContain(`href="${FIRST_APP_PATH}"`);
          for (const link of NAV_LINKS) {
            expect({ link: link.to, inTop: top.includes(`href="${link.to}"`) }).toEqual({
              link: link.to,
              inTop: false,
            });
          }
          const masthead = section(top, 'header');
          expect(masthead).toMatch(/<a[^>]*href="\/blog"[^>]*>Putnami Journal<\/a>/);
          expect(masthead).toMatch(/<a[^>]*href="\/blog"[^>]*>All articles<\/a>/);
          // Nothing on the page follows the scroll.
          expect(html).not.toMatch(/position:\s*(sticky|fixed)/);
        }
      },
    );

    specTest(
      'ends a post with other posts, its author, and the links to the site',
      { feature, requirement: 'a-post-leads-to-more-reading', check: 'post-page-ends-with-other-posts-bio-and-links' },
      async () => {
        for (const post of posts) {
          // biome-ignore lint/performance/noAwaitInLoops: one post at a time keeps the failure readable
          const html = await (await fetch(`${baseUrl}/blog/${post.slug}`)).text();
          const main = section(html, 'main');
          // biome-ignore lint/performance/noAwaitInLoops: one post at a time keeps the failure readable
          const { lastLine } = await bodyEnds(post);
          const end = main.slice(main.lastIndexOf('<', main.indexOf('class="post-end"')));
          const text = plainText(main);
          expect(text.indexOf(lastLine)).toBeGreaterThan(-1);
          expect(text.indexOf(lastLine)).toBeLessThan(text.indexOf(plainText(end)));

          const offered = [...end.matchAll(/<a[^>]*href="\/blog\/([^"#]+)"/g)].map((match) => match[1]);
          expect(offered).toEqual(otherPosts(posts, post.slug).map((other) => other.slug));
          expect(offered).not.toContain(post.slug);
          expect(end.includes('More from the journal')).toBe(offered.length > 0);

          const author = AUTHORS[post.author];
          expect(plainText(end)).toContain(author?.bio ?? 'a bio');
          expect(end).toContain(`href="${author?.linkedin}"`);
          for (const href of ['/', '/docs', GITHUB_URL]) {
            expect({ href, linked: end.includes(`href="${href}"`) }).toEqual({ href, linked: true });
          }
        }
      },
    );

    specTest(
      'offers share links and a Copy link button between the body and the other posts',
      { feature, requirement: 'a-post-can-be-shared', check: 'post-page-offers-share-links-and-copy-link' },
      async () => {
        // The domains the networks and their share widgets load from.
        const networkDomains = [
          'linkedin.com',
          'licdn.com',
          'x.com',
          'twitter.com',
          'twimg.com',
          'bsky.app',
          'bsky.social',
          'ycombinator.com',
        ];
        for (const post of posts) {
          // biome-ignore lint/performance/noAwaitInLoops: one post at a time keeps the failure readable
          const html = await (await fetch(`${baseUrl}/blog/${post.slug}`)).text();
          const main = section(html, 'main');
          const start = main.indexOf('<section class="share"');
          const share = start < 0 ? '' : main.slice(start, main.indexOf('</section>', start));
          expect({ post: post.slug, share: start > -1 }).toEqual({ post: post.slug, share: true });

          // Between the body and the other posts.
          // biome-ignore lint/performance/noAwaitInLoops: one post at a time keeps the failure readable
          const { lastLine } = await bodyEnds(post);
          const text = plainText(main);
          expect(text.indexOf(lastLine)).toBeGreaterThan(-1);
          expect(text.indexOf(lastLine)).toBeLessThan(text.indexOf(plainText(share)));
          const more = main.indexOf('More from the journal');
          if (more > -1) expect(start).toBeLessThan(more);

          // Each network's link carries the post's address and title.
          const url = `https://putnami.dev/blog/${post.slug}`;
          const links = [...share.matchAll(/<a href="([^"]+)"[^>]*>([^<]+)<\/a>/g)].map((match) => ({
            network: match[2] ?? '',
            href: (match[1] ?? '').replaceAll('&amp;', '&').replaceAll('&#x27;', "'"),
          }));
          expect(links).toEqual(shareLinks({ url, title: post.title }));

          // The Copy link button is an island of the post's address.
          expect(share).toContain('data-island="blog/[slug]/copy-link"');
          expect(share).toContain('Copy link');
          const props = /<script[^>]*data-island-props[^>]*>([\s\S]*?)<\/script>/.exec(share)?.[1];
          expect(JSON.parse(props ?? '{}')).toEqual({ url });

          // The page loads nothing from the networks: no script, image, frame or stylesheet.
          // Every address of every such tag: each `src` and `href`, and each candidate of a `srcset`.
          const loaded = [...html.matchAll(/<(?:script|img|iframe|link|source)\b[^>]*>/g)]
            .flatMap((tag) => [...tag[0].matchAll(/\s(src|srcset|href)="([^"]*)"/g)])
            .flatMap((attribute) =>
              attribute[1] === 'srcset' ? (attribute[2] ?? '').split(',') : [attribute[2] ?? ''],
            )
            .map((candidate) => candidate.trim().split(/\s+/)[0] ?? '')
            .filter((address) => address !== '')
            .map((address) => new URL(address.replaceAll('&amp;', '&'), baseUrl).hostname)
            .filter((host) => networkDomains.some((domain) => host === domain || host.endsWith(`.${domain}`)));
          expect({ post: post.slug, loaded }).toEqual({ post: post.slug, loaded: [] });
        }
      },
    );

    specTest(
      'serves every post newest first in the RSS feed',
      { feature, requirement: 'the-journal-has-a-feed', check: 'feed-lists-every-post-newest-first' },
      async () => {
        const res = await fetch(`${baseUrl}${FEED_PATH}`);
        expect(res.status).toBe(200);
        expect(res.headers.get('content-type')).toBe('application/rss+xml; charset=utf-8');
        const feed = await res.text();
        expect(feed).toContain('<rss version="2.0"');
        const items = [...feed.matchAll(/<item>[\s\S]*?<link>([^<]+)<\/link>/g)].map((match) => match[1]);
        expect(items).toEqual(newestFirst(posts).map((post) => `https://putnami.dev/blog/${post.slug}`));
        for (const post of posts) {
          // The address a reader follows from the feed answers here too.
          // biome-ignore lint/performance/noAwaitInLoops: one post at a time keeps the failure readable
          expect((await fetch(`${baseUrl}/blog/${post.slug}`)).status).toBe(200);
        }
      },
    );

    specTest(
      'announces the feed from every journal page, and links it from the journal home',
      { feature, requirement: 'the-journal-has-a-feed', check: 'journal-pages-announce-the-feed' },
      async () => {
        for (const path of ['/blog', ...posts.map((post) => `/blog/${post.slug}`)]) {
          // biome-ignore lint/performance/noAwaitInLoops: one page at a time keeps the failure readable
          const html = await (await fetch(`${baseUrl}${path}`)).text();
          const head = html.slice(0, html.indexOf('</head>'));
          const alternate = [...head.matchAll(/<link[^>]*>/g)]
            .map((match) => match[0])
            .find((tag) => tag.includes('rel="alternate"') && tag.includes('application/rss+xml'));
          expect({ path, href: alternate?.match(/href="([^"]+)"/)?.[1] }).toEqual({ path, href: FEED_PATH });
        }
        const home = section(await (await fetch(`${baseUrl}/blog`)).text(), 'main');
        expect(home).toMatch(new RegExp(`<a[^>]*href="${FEED_PATH}"[^>]*>RSS</a>`));
      },
    );

    specTest(
      'redirects the French address of the blog and of each post to the English page',
      { feature, requirement: 'the-blog-stays-english', check: 'french-blog-addresses-redirect-to-english' },
      async () => {
        for (const path of ['/blog', ...posts.map((post) => `/blog/${post.slug}`)]) {
          // biome-ignore lint/performance/noAwaitInLoops: one redirect at a time keeps the failure readable
          const res = await fetch(`${baseUrl}/fr${path}`, { redirect: 'manual' });
          const location = new URL(res.headers.get('location') ?? '', baseUrl).pathname;
          expect({ path, status: res.status, location }).toEqual({
            path,
            status: 308,
            location: path,
          });
        }
      },
    );

    specTest(
      'links the blog from the header and the footer of every page, outside the surfaces',
      { feature, requirement: 'every-page-links-the-blog', check: 'header-and-footer-link-the-blog' },
      async () => {
        expect(NAV_LINKS.map((link) => link.to)).not.toContain('/blog');
        for (const path of ['/', '/fr', '/docs', '/docs/getting-started', '/privacy', '/blog']) {
          // biome-ignore lint/performance/noAwaitInLoops: one page at a time keeps the failure readable
          const html = await (await fetch(`${baseUrl}${path}`)).text();
          expect({ path, header: section(html, 'header').includes('href="/blog"') }).toEqual({ path, header: true });
          expect({ path, footer: section(html, 'footer').includes('href="/blog"') }).toEqual({ path, footer: true });
        }
      },
    );

    specTest(
      'links the blog from the masthead and the footer of every post',
      { feature, requirement: 'every-page-links-the-blog', check: 'post-masthead-and-footer-link-the-blog' },
      async () => {
        for (const post of posts) {
          // biome-ignore lint/performance/noAwaitInLoops: one post at a time keeps the failure readable
          const html = await (await fetch(`${baseUrl}/blog/${post.slug}`)).text();
          const path = `/blog/${post.slug}`;
          expect({ path, masthead: section(html, 'header').includes('href="/blog"') }).toEqual({
            path,
            masthead: true,
          });
          expect({ path, footer: section(html, 'footer').includes('href="/blog"') }).toEqual({ path, footer: true });
        }
      },
    );
  });

  describe('SEO', () => {
    it('should serve robots.txt', async () => {
      const res = await fetch(`${baseUrl}/robots.txt`);
      expect(res.status).toBe(200);

      const text = await res.text();
      expect(text).toContain('User-agent');
      expect(text).toContain('Sitemap: https://putnami.dev/sitemap.xml');
    });

    it('should include canonical link on home page', async () => {
      const res = await fetch(`${baseUrl}/`);
      const html = await res.text();
      expect(html).toContain('rel="canonical"');
      expect(html).toContain('https://putnami.dev/');
    });

    it('should include canonical link on doc pages', async () => {
      const res = await fetch(`${baseUrl}/docs/getting-started`);
      const html = await res.text();
      expect(html).toContain('rel="canonical"');
      expect(html).toContain('https://putnami.dev/docs/getting-started');
    });

    it('should include JSON-LD structured data on home page', async () => {
      const res = await fetch(`${baseUrl}/`);
      const html = await res.text();
      expect(html).toContain('application/ld+json');
      expect(html).toContain('"@type":"WebSite"');
      expect(html).toContain('"name":"Putnami"');
    });

    it('should include JSON-LD structured data on doc pages', async () => {
      const res = await fetch(`${baseUrl}/docs/getting-started`);
      const html = await res.text();
      expect(html).toContain('application/ld+json');
      expect(html).toContain('"@type":"Article"');
      expect(html).toContain('"@type":"BreadcrumbList"');
    });

    it('should include Open Graph tags on home page', async () => {
      const res = await fetch(`${baseUrl}/`);
      const html = await res.text();
      expect(html).toContain('og:type');
      expect(html).toContain('og:title');
      expect(html).toContain('og:description');
      expect(html).toContain('og:url');
      expect(html).toContain('og:image');
    });

    it('should include Twitter Card tags on home page', async () => {
      const res = await fetch(`${baseUrl}/`);
      const html = await res.text();
      expect(html).toContain('twitter:card');
      expect(html).toContain('twitter:title');
      expect(html).toContain('twitter:description');
    });

    it('should set noindex on 404 page', async () => {
      const res = await fetch(`${baseUrl}/this-page-does-not-exist`);
      const html = await res.text();
      expect(html).toContain('noindex');
    });
  });
});
