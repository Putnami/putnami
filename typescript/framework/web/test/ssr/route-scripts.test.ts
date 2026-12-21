/**
 * A server-rendered page preloads, in its head, the client modules its
 * hydration loads: the entry with the chunks it imports statically, and the
 * chunk of each matched route with the chunks that chunk imports statically.
 * The browser requests them with the HTML, not one round trip after the entry
 * runs and matches the route.
 */
import { afterAll, beforeAll, describe, expect, it, setDefaultTimeout, test } from 'bun:test';
import { mkdirSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { gunzipSync } from 'bun';
import { specTest } from '@putnami/runtime/spectest';
import { SsrDocumentHelper } from '../../src/client/document/document-ssr.helper';
import type { StaticContext } from '../../src/shared/router/static-handler';
import { bundleScripts } from '../../src/ssr/generator/build';
import { wrapInHtmlDocument } from '../../src/ssr/page.renderer';
import { RouteScripts } from '../../src/ssr/route-scripts';
import { RouteStylesheets } from '../../src/ssr/route-stylesheets';
import { CHROME, openBrowser } from '../utils/chromium';
import type { BuiltHydrationReport } from '../fixtures/route-scripts/hydrate-built';
import {
  generateStylesheetApp,
  packageRoot,
  readGenerated,
  type ServedStylesheetApp,
  serveStylesheetApp,
} from '../stylesheets/stylesheet-app';

// The project is built by the web build hook in a child process, and served by another.
setDefaultTimeout(120_000);

const SPEC = { feature: 'typescript/web-application-delivery', requirement: 'route-chunks-preloaded' } as const;

/** A page whose button counts its clicks. */
const CLICK_PAGE = `import { useState } from 'react';
import { page } from '@putnami/web';

export default page().render(function ClickPage() {
  const [count, setCount] = useState(0);
  return <button id="count" type="button" onClick={() => setCount((c) => c + 1)}>{\`Clicked \${count}\`}</button>;
});
`;

/** Clicks the button in the page's first `load` listener, as a test acting right after the page loads does. */
const CLICK_AT_LOAD = `addEventListener('load', () => {
  document.getElementById('count')?.click();
  window.__clickedAtLoad = true;
});`;

const run = CHROME ? test : test.skip;

const context = (routeIds: string[]): StaticContext => ({
  basename: '/',
  location: { pathname: '/', search: '', hash: '', state: null, key: 'default' },
  matches: routeIds.map((id) => ({ route: { id } })) as never,
  loaderData: {},
  actionData: null,
  errors: null,
  statusCode: 200,
  loaderHeaders: {},
  actionHeaders: {},
});

/** A rendered page: the document around a React body, for the matched route ids. */
async function renderPage(
  routeIds: string[],
  routeScripts?: RouteScripts,
  nonce?: string,
  stylesheets?: RouteStylesheets,
): Promise<string> {
  const chunks = ['<main>Body</main>'];
  const readable = await wrapInHtmlDocument(
    {
      allReady: Promise.resolve(),
      getReader: () => ({
        read: async () =>
          chunks.length > 0
            ? { done: false, value: new TextEncoder().encode(chunks.shift()) }
            : { done: true, value: undefined },
      }),
    } as never,
    new SsrDocumentHelper(),
    {
      release: () => {},
      context: context(routeIds),
      hydrateScript: '/react/hydrate.main.abc.js',
      reactVendorScript: '/react-vendor/react.0123456789ab.js',
      routeScripts,
      stylesheets,
      nonce,
    },
  );
  return new Response(readable).text();
}

const head = (html: string) => html.slice(0, html.indexOf('</head>'));
const preloads = (html: string) =>
  [...head(html).matchAll(/<link rel="modulepreload"(?: nonce="[^"]*")? href="([^"]+)">/g)].map((m) => m[1] ?? '');

describe('the module closure of a bundle', () => {
  it('gives each lazily loaded module its chunk, then the chunks it imports statically, each once', () => {
    const scripts = bundleScripts(
      {
        outputs: {
          './hydrate.main.abc.js': {
            entryPoint: 'app/.react-client.gen.tsx',
            imports: [
              { path: '/react-vendor/react.0123456789ab.js', kind: 'import-statement', external: true },
              { path: './chunk.shared.js', kind: 'import-statement' },
              { path: './chunk.layout.js', kind: 'dynamic-import' },
              { path: './chunk.page.js', kind: 'dynamic-import' },
            ],
          },
          './chunk.shared.js': { imports: [] },
          './chunk.layout.js': {
            entryPoint: 'app/layout.tsx',
            imports: [{ path: './chunk.shared.js', kind: 'import-statement' }],
          },
          './chunk.page.js': {
            entryPoint: 'app/page.tsx',
            imports: [
              { path: './chunk.lib.js', kind: 'import-statement' },
              { path: './chunk.shared.js', kind: 'import-statement' },
              { path: './chunk.later.js', kind: 'dynamic-import' },
            ],
          },
          './chunk.lib.js': { imports: [{ path: './chunk.shared.js', kind: 'import-statement' }] },
          './chunk.later.js': { entryPoint: 'app/later.tsx', imports: [] },
          './chunk.page.css': {},
        },
      },
      '/workspace',
      'react',
      'hydrate.main',
    );
    expect(scripts.entry).toEqual(['/react/hydrate.main.abc.js', '/react/chunk.shared.js']);
    expect(scripts.byModule[resolve('/workspace/app/layout.tsx')]).toEqual([
      '/react/chunk.layout.js',
      '/react/chunk.shared.js',
    ]);
    expect(scripts.byModule[resolve('/workspace/app/page.tsx')]).toEqual([
      '/react/chunk.page.js',
      '/react/chunk.lib.js',
      '/react/chunk.shared.js',
    ]);
    expect(scripts.byModule[resolve('/workspace/app/later.tsx')]).toEqual(['/react/chunk.later.js']);
  });
});

describe('the module preloads of a server-rendered page', () => {
  const routeScripts = new RouteScripts(
    {
      'root-layout': ['/react/chunk.layout.js', '/react/chunk.shared.js'],
      'root-page': ['/react/chunk.page.js', '/react/chunk.shared.js'],
      'root-about-page': ['/react/chunk.about.js'],
      'root-@me-page': ['/react/chunk.me.js'],
      'root-foo-page': ['/react/chunk.foo.js'],
    },
    ['/react/hydrate.main.abc.js', '/react/chunk.shared.js'],
    ['en', 'fr'],
  );

  specTest(
    'preloads in its head the entry and the chunks of its matched layout and page, each once, with its nonce',
    { ...SPEC, check: 'a-server-rendered-page-preloads-the-chunks-of-its-matched-routes' },
    async () => {
      const html = await renderPage(['root-layout', 'root-page'], routeScripts, 'nonce-1');
      expect(preloads(html)).toEqual([
        '/react-vendor/react.0123456789ab.js',
        '/react/hydrate.main.abc.js',
        '/react/chunk.shared.js',
        '/react/chunk.layout.js',
        '/react/chunk.page.js',
      ]);
      expect(head(html)).toContain('<link rel="modulepreload" nonce="nonce-1" href="/react/chunk.page.js">');
      // A localized route keeps its source route's modules.
      expect(preloads(await renderPage(['root-layout', 'root-about-page@fr'], routeScripts))).toContain(
        '/react/chunk.about.js',
      );
      // A route whose own id holds an `@` keeps its modules.
      expect(preloads(await renderPage(['root-layout', 'root-@me-page'], routeScripts))).toContain(
        '/react/chunk.me.js',
      );
      // An `@` that names no locale is part of the route's own id: `/foo-page@x` is not `/foo`.
      expect(preloads(await renderPage(['root-layout', 'root-foo-page@x-page'], routeScripts))).not.toContain(
        '/react/chunk.foo.js',
      );
    },
  );

  it('preloads only the React file when the bundle registered no route modules', async () => {
    expect(preloads(await renderPage(['root-layout', 'root-page']))).toEqual(['/react-vendor/react.0123456789ab.js']);
  });
  specTest(
    'imports the module of each matched route before the hydration entry, by route id, with its nonce',
    { ...SPEC, requirement: 'hydrates-before-load', check: 'the-page-imports-its-route-modules-before-the-entry' },
    async () => {
      const html = await renderPage(['root-layout', 'root-about-page@fr', 'root-group'], routeScripts, 'nonce-1');
      const script =
        '<script type="module" data-putnami-route-modules nonce="nonce-1">' +
        'import * as m0 from "/react/chunk.layout.js";import * as m1 from "/react/chunk.about.js";' +
        'window.__putnamiRouteModules={"root-layout":m0,"root-about-page@fr":m1};window.__putnamiRouteModulesReady?.();</script>';
      // In the tail, right before the entry: module scripts run in document order.
      expect(html).toContain(`${script}<script type="module" nonce="nonce-1" src="/react/hydrate.main.abc.js">`);
      expect(head(html)).not.toContain('__putnamiRouteModules');
      // A route id is written as script-safe JSON.
      expect(new RouteScripts({ '</script>': ['/react/x.js'] }).moduleScript(['</script>'])).toContain(
        '"\\u003c/script\\u003e":m0',
      );
    },
  );

  it('writes no module script when no matched route has a module', async () => {
    expect(await renderPage(['root-layout', 'root-page'])).not.toContain('__putnamiRouteModules');
    expect(routeScripts.moduleScript(['root-group'])).toBe('');
  });
});

describe('the stylesheet links of a server-rendered page', () => {
  specTest(
    'links in its head the stylesheets of a matched route whose own id holds an @, and of a localized route',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'stylesheets-compile-at-build-time',
      check: 'a-route-links-the-stylesheets-its-modules-import',
    },
    async () => {
      const stylesheets = new RouteStylesheets(
        {
          'root-layout': ['/react/layout.css'],
          'root-@me-page': ['/react/me.css'],
          'root-about-page': ['/react/about.css'],
          'root-foo-page': ['/react/foo.css'],
        },
        [],
        ['en', 'fr'],
      );
      const links = (html: string) =>
        [...head(html).matchAll(/<link rel="stylesheet" href="([^"]+)">/g)].map((m) => m[1] ?? '');
      expect(links(await renderPage(['root-layout', 'root-@me-page'], undefined, undefined, stylesheets))).toEqual([
        '/react/layout.css',
        '/react/me.css',
      ]);
      expect(links(await renderPage(['root-layout', 'root-about-page@fr'], undefined, undefined, stylesheets))).toEqual(
        ['/react/layout.css', '/react/about.css'],
      );
      // An `@` that names no locale is part of the route's own id: `/foo-page@x` is not `/foo`.
      expect(
        links(await renderPage(['root-layout', 'root-foo-page@x-page'], undefined, undefined, stylesheets)),
      ).toEqual(['/react/layout.css']);
    },
  );
});

describe('the hydration of a built application', () => {
  const projectRoot = join(packageRoot, 'node_modules', '.putnami-test', 'route-scripts-app');
  const publicFolder = join(projectRoot, 'served');
  let served: ServedStylesheetApp;

  beforeAll(async () => {
    generateStylesheetApp(projectRoot, { 'src/app/click/page.tsx': CLICK_PAGE });
    served = await serveStylesheetApp(projectRoot);
    // The built files, plain, at their URL paths: what the page's module loader reads.
    const built = join(projectRoot, '.gen', 'public');
    for (const dir of ['react', 'react-vendor']) {
      mkdirSync(join(publicFolder, dir), { recursive: true });
      for (const name of readdirSync(join(built, dir))) {
        if (!name.endsWith('.js.gz')) continue;
        writeFileSync(join(publicFolder, dir, name.slice(0, -3)), gunzipSync(readFileSync(join(built, dir, name))));
      }
    }
  }, 180_000);

  afterAll(async () => {
    await served?.stop();
    rmSync(projectRoot, { recursive: true, force: true });
  });

  specTest(
    'loads, until the page settles, no module its HTML did not preload',
    { ...SPEC, check: 'hydration-starts-without-a-module-request-discovered-at-runtime' },
    async () => {
      expect(readGenerated(projectRoot, 'src/app/.react-application.gen.tsx')).toContain('.reactRouteScripts(');
      for (const path of ['/', '/about']) {
        const html = await (await fetch(`${served.origin}${path}`)).text();
        const htmlFile = join(projectRoot, `page${path.replaceAll('/', '_')}.html`);
        writeFileSync(htmlFile, html);
        const run = Bun.spawnSync(
          [
            process.execPath,
            join(packageRoot, 'test', 'fixtures', 'route-scripts', 'hydrate-built.ts'),
            `http://localhost${path}`,
            htmlFile,
            publicFolder,
          ],
          { cwd: projectRoot, stdout: 'pipe', stderr: 'pipe', timeout: 60_000 },
        );
        const out = run.stdout.toString().trim().split('\n').at(-1) ?? '';
        if (run.exitCode !== 0 || !out.startsWith('{')) {
          throw new Error(`the page ${path} did not run:\n${run.stderr.toString()}${run.stdout.toString()}`);
        }
        const report = JSON.parse(out) as BuiltHydrationReport;
        const preloaded = new Set(preloads(html));
        // The measure is not empty: the page loaded the chunk of its matched page beyond the entry.
        expect(report.modules.length).toBeGreaterThan(2);
        expect(report.errors).toEqual([]);
        expect(report.modules.filter((module) => !preloaded.has(module))).toEqual([]);
      }
    },
  );

  run('hydrates before the load event, so a click right after load reaches its handler', async () => {
    const page = await openBrowser(CHROME as string, `${served.origin}/click`, {
      initScript: CLICK_AT_LOAD,
    });
    try {
      await page.waitFor('window.__clickedAtLoad === true', true, 'the click at load');
      await page.waitFor("document.getElementById('count')?.textContent", 'Clicked 1', 'the handled click');
    } finally {
      await page.close();
    }
  });
});
