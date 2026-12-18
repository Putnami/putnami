import { afterAll, beforeAll, describe, expect, it, setDefaultTimeout } from 'bun:test';
import { cpSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { gunzipSync } from 'bun';
import { specTest } from '@putnami/runtime/spectest';
import { Window } from 'happy-dom';
import { loadRouteStylesheets } from '../../src/client/document/route-stylesheets';
import { adoptCssModule } from '../../src/ssr/css-modules';
import { RouteStylesheets, withStylesheetLinks } from '../../src/ssr/route-stylesheets';
import {
  generateStylesheetApp,
  packageRoot,
  readGenerated,
  type ServedStylesheetApp,
  serveStylesheetApp,
  workspaceRoot,
} from './stylesheet-app';

// Each project is built by the web build hook in a child process, and served by another.
setDefaultTimeout(120_000);

const testRoot = join(packageRoot, 'node_modules', '.putnami-test');
const projectRoot = join(testRoot, 'stylesheet-app');
const feature = { feature: 'typescript/web-application-delivery', requirement: 'stylesheets-compile-at-build-time' };

/** The built files of a project's client bundle, by name. */
function bundleFiles(root: string): string[] {
  return readdirSync(join(root, '.gen', 'public', 'react')).sort();
}

/** A built stylesheet's text. */
function stylesheet(root: string, href: string): string {
  return new TextDecoder().decode(gunzipSync(readFileSync(join(root, '.gen', 'public', `${href.slice(1)}.gz`))));
}

const allLinkedHrefs = (html: string) =>
  [...html.matchAll(/<link rel="stylesheet" href="([^"]+)">/g)].map((m) => m[1] ?? '');
/** The route stylesheets a page links, without the entry's own (`eager.*`), which every page links. */
const linkedHrefs = (html: string) => allLinkedHrefs(html).filter((href) => !href.includes('/eager.'));
const eagerHrefs = (html: string) => allLinkedHrefs(html).filter((href) => href.includes('/eager.'));
const head = (html: string) => html.slice(0, html.indexOf('</head>'));

let served: ServedStylesheetApp;

beforeAll(async () => {
  generateStylesheetApp(projectRoot);
  served = await serveStylesheetApp(projectRoot);
}, 180_000);

afterAll(async () => {
  await served?.stop();
});

describe('build-time stylesheets', () => {
  specTest(
    'builds hashed stylesheets and serves them gzipped with immutable cache headers',
    { ...feature, check: 'a-css-import-builds-a-hashed-stylesheet-served-immutable' },
    async () => {
      const css = bundleFiles(projectRoot).filter((name) => name.endsWith('.css.gz'));
      expect(css.length).toBeGreaterThanOrEqual(4);
      for (const name of css) expect(name).toMatch(/^(chunk|eager)\.[a-z0-9]{8}\.css\.gz$/);
      // Every stylesheet in the public folder is one a page links: none is left unlinked.
      const registered =
        readGenerated(projectRoot, 'src/app/.react-application.gen.tsx').match(/\.reactStylesheets\(.*\)/)?.[0] ?? '';
      for (const name of css) expect(registered).toContain(`/react/${name.replace(/\.gz$/, '')}`);

      const html = await (await fetch(`${served.origin}/`)).text();
      for (const href of allLinkedHrefs(html)) {
        const res = await fetch(`${served.origin}${href}`);
        expect(res.status).toBe(200);
        expect(res.headers.get('content-type')).toBe('text/css; charset=utf-8');
        expect(res.headers.get('cache-control')).toBe('public, max-age=31536000, immutable');
        expect(await res.text()).toBe(stylesheet(projectRoot, href));
      }
    },
  );

  specTest(
    'serves each built script and stylesheet gzipped only to a request that accepts gzip',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'client-file-encoding',
      check: 'a-built-client-file-is-served-plain-to-a-request-that-refuses-gzip',
    },
    async () => {
      // The build ships each script and stylesheet gzipped alone: no plain file for another route to serve.
      const files = bundleFiles(projectRoot);
      expect(files.some((name) => name.endsWith('.js.gz'))).toBe(true);
      expect(files.some((name) => name.endsWith('.css.gz'))).toBe(true);
      expect(files.filter((name) => name.endsWith('.js') || name.endsWith('.css'))).toEqual([]);

      const html = await (await fetch(`${served.origin}/`)).text();
      const script = html.match(/<script[^>]+src="(\/react\/[^"]+\.js)"/)?.[1] ?? '';
      expect(script).not.toBe('');
      for (const href of [script, ...allLinkedHrefs(html)]) {
        const built = readFileSync(join(projectRoot, '.gen', 'public', `${href.slice(1)}.gz`));
        const plain = await fetch(`${served.origin}${href}`, { decompress: false });
        expect(plain.headers.get('content-encoding')).toBeNull();
        expect(plain.headers.get('vary')).toBe('Accept-Encoding');
        expect(new Uint8Array(await plain.arrayBuffer())).toEqual(new Uint8Array(gunzipSync(built)));
        const gzip = await fetch(`${served.origin}${href}`, {
          headers: { 'Accept-Encoding': 'gzip' },
          decompress: false,
        });
        expect(gzip.headers.get('content-encoding')).toBe('gzip');
        expect(gzip.headers.get('vary')).toBe('Accept-Encoding');
        expect(new Uint8Array(await gzip.arrayBuffer())).toEqual(new Uint8Array(built));
      }
    },
  );

  specTest(
    "links in the head the stylesheets of the matched routes' modules, root first, each once",
    { ...feature, check: 'a-route-links-the-stylesheets-its-modules-import' },
    async () => {
      const pages = Object.fromEntries(
        await Promise.all(
          ['/', '/about', '/plain'].map(async (path) => [path, await (await fetch(`${served.origin}${path}`)).text()]),
        ),
      ) as Record<string, string>;
      const [layout, home] = linkedHrefs(head(pages['/']));
      const [layoutOfAbout, about] = linkedHrefs(head(pages['/about']));
      expect(layoutOfAbout).toBe(layout);
      expect(linkedHrefs(head(pages['/plain']))).toEqual([layout]);
      expect(linkedHrefs(head(pages['/']))).toHaveLength(2);
      expect(linkedHrefs(head(pages['/about']))).toHaveLength(2);

      expect(stylesheet(projectRoot, layout)).toContain('.shell');
      expect(stylesheet(projectRoot, home)).toMatch(/\.title_[\w-]+/);
      expect(stylesheet(projectRoot, about)).toContain('.about-heading');
      expect(stylesheet(projectRoot, about)).not.toMatch(/\.title_/);
      // Only the routes whose modules import CSS are handed to the client.
      expect(pages['/plain']).toContain('window.__putnamiStylesheets={"root-layout":');

      // The not-found page the entry imports eagerly: every page links its stylesheet first, which
      // holds its CSS alone, not the rest of the application's.
      const [eager] = eagerHrefs(head(pages['/']));
      for (const path of ['/', '/about', '/plain']) {
        expect(eagerHrefs(head(pages[path]))).toEqual([eager]);
        expect(allLinkedHrefs(head(pages[path]))[0]).toBe(eager);
      }
      expect(stylesheet(projectRoot, eager)).toContain('.nf');
      expect(stylesheet(projectRoot, eager)).not.toMatch(/\.title_|\.shell|\.about-heading/);

      // An unknown URL renders the not-found page with its stylesheet, and its catch-all route is mapped.
      const missing = await fetch(`${served.origin}/nope`);
      expect(missing.status).toBe(404);
      const nope = await missing.text();
      expect(nope).toContain('<h1 class="nf">Nothing here</h1>');
      expect(eagerHrefs(head(nope))).toEqual([eager]);
      // Its CSS is linked once, by the eager stylesheet: its catch-all route links none of its own.
      expect(linkedHrefs(head(nope))).toEqual([layout]);
      expect(pages['/']).not.toContain('"root*-page"');
    },
  );

  specTest(
    'renders the class names of the client bundle on the server, whatever loads the server',
    { ...feature, check: 'a-css-module-renders-the-same-class-names-on-server-and-client' },
    async () => {
      const html = await (await fetch(`${served.origin}/`)).text();
      const title = html.match(/<h1 class="([^"]+)">Home<\/h1>/)?.[1];
      const card = html.match(/<p class="([^"]+)">A card<\/p>/)?.[1];
      expect(title).toMatch(/^title_[\w-]+$/);
      expect(card).toBe(`${title} ${title?.replace('title_', 'card_')}`);
      const [, home] = linkedHrefs(head(html));
      expect(stylesheet(projectRoot, home)).toContain(`.${title}{`);
      // The styles module the server loads first holds the same names.
      expect(readGenerated(projectRoot, 'src/app/.react-styles.gen.ts')).toContain(`"title":"${title}"`);

      // In place: a module that imported the CSS Module reads the adopted names.
      const imported: Record<string, string> = { title: 'title_server', stale: 'stale_server' };
      const sameObject = imported;
      adoptCssModule(imported, { title: 'title_client', card: 'title_client card_client' });
      expect(sameObject).toEqual({ title: 'title_client', card: 'title_client card_client' });
    },
  );

  specTest(
    'loads a route stylesheet before the route renders on navigation, and links it once',
    { ...feature, check: 'client-navigation-loads-a-route-stylesheet-once' },
    async () => {
      expect(readGenerated(projectRoot, 'src/app/.react-client.gen.tsx')).toContain(
        "Promise.all([import('../../../src/app/about/page'), loadRouteStylesheets('root-about-page')])",
      );

      const window = new Window({ url: 'http://localhost/' });
      const globals = globalThis as Record<string, unknown>;
      const saved = { window: globals['window'], document: globals['document'] };
      globals['window'] = window;
      globals['document'] = window.document;
      try {
        window.document.head.innerHTML = '<link rel="stylesheet" href="/react/layout.css"><style>h1{}</style>';
        (window as unknown as { __putnamiStylesheets: Record<string, string[]> }).__putnamiStylesheets = {
          'root-layout': ['/react/layout.css'],
          'root-about-page': ['/react/about.css'],
        };
        let settled = false;
        const loading = loadRouteStylesheets('root-about-page').then(() => {
          settled = true;
        });
        const again = loadRouteStylesheets('root-about-page');
        const links = () =>
          [...window.document.querySelectorAll('link[rel="stylesheet"]')].map((l) => l.getAttribute('href'));
        expect(links()).toEqual(['/react/layout.css', '/react/about.css']);
        // Where the server writes route stylesheets: before a style the page added to the head.
        expect([...window.document.head.children].map((el) => el.getAttribute('href') ?? el.tagName)).toEqual([
          '/react/layout.css',
          '/react/about.css',
          'STYLE',
        ]);
        await Promise.resolve();
        expect(settled).toBe(false);
        window.document.querySelector('link[href="/react/about.css"]')?.dispatchEvent(new window.Event('load'));
        await Promise.all([loading, again]);
        expect(settled).toBe(true);
        // The layout's stylesheet the server linked is never linked again, nor is a route without any.
        await loadRouteStylesheets('root-layout');
        await loadRouteStylesheets('root-plain-page');
        expect(links()).toEqual(['/react/layout.css', '/react/about.css']);
      } finally {
        globals['window'] = saved.window;
        globals['document'] = saved.document;
        await window.happyDOM.close();
      }
    },
  );

  specTest(
    "compiles Tailwind with the project's bun-plugin-tailwind at build time",
    { ...feature, check: 'tailwind-compiles-at-build-time-when-its-plugin-is-installed' },
    () => {
      // A stand-in for the plugin, with Tailwind's shape: it compiles an `@import "tailwindcss"`
      // entry. The real plugin's output is proven in the browser and by the DX benchmark.
      const root = join(testRoot, 'stylesheet-app-tailwind');
      generateStylesheetApp(root, {
        'src/app/global.css': '@import "tailwindcss";\n',
        'node_modules/bun-plugin-tailwind/package.json':
          '{"name":"bun-plugin-tailwind","type":"module","main":"index.js"}\n',
        'node_modules/bun-plugin-tailwind/index.js': [
          'export default {',
          "  name: 'tailwind-stand-in',",
          '  setup(build) {',
          '    build.onLoad({ filter: /\\.css$/ }, async (args) => {',
          '      const text = await Bun.file(args.path).text();',
          '      if (!text.includes(\'@import "tailwindcss"\')) return undefined;',
          // Tailwind scans the sources under the build's root: it must be the project, not the workspace.
          '      return { contents: `.p-4{padding:1rem}.root{--root:"${build.config.root}"}`, loader: \'css\' };',
          '    });',
          '  },',
          '};',
          '',
        ].join('\n'),
      });
      const layoutCss = JSON.parse(
        readGenerated(root, 'src/app/.react-application.gen.tsx').match(/\.reactStylesheets\((\{.*?\}), /)?.[1] ?? '{}',
      )['root-layout'] as string[];
      expect(stylesheet(root, layoutCss[0])).toContain('.p-4{padding:1rem}');
      expect(stylesheet(root, layoutCss[0])).not.toContain('tailwindcss');
      expect(stylesheet(root, layoutCss[0])).toContain(`--root:"${root}"`);

      // Without the plugin, the build fails and names the packages to install.
      expect(() =>
        generateStylesheetApp(join(testRoot, 'stylesheet-app-tailwind-missing'), {
          'src/app/global.css': '@import "tailwindcss";\n',
        }),
      ).toThrow('bun add -d tailwindcss bun-plugin-tailwind');
    },
  );

  specTest(
    'ships no stylesheet loader, link or payload for an application that imports no CSS',
    { ...feature, check: 'an-app-without-css-ships-no-stylesheet-client-code' },
    async () => {
      const root = join(testRoot, 'stylesheet-app-plain');
      generateStylesheetApp(
        root,
        {
          'src/app/layout.tsx': readFileSync(join(projectRoot, 'src/app/layout.tsx'), 'utf8').replace(
            "import './global.css';\n",
            '',
          ),
          'src/app/page.tsx': readFileSync(join(projectRoot, 'src/app/plain/page.tsx'), 'utf8'),
          'src/app/about/page.tsx': readFileSync(join(projectRoot, 'src/app/plain/page.tsx'), 'utf8'),
          // A stylesheet no module imports does not count.
          'src/app/unused.css': '.unused { color: red; }\n',
        },
        [
          'src/app/global.css',
          'src/app/page.module.css',
          'src/app/about/about.css',
          'src/app/not-found.tsx',
          'src/app/not-found.css',
        ],
      );
      expect(bundleFiles(root).filter((name) => !name.endsWith('.js.gz'))).toEqual([]);
      expect(readGenerated(root, 'src/app/.react-client.gen.tsx')).not.toContain('loadRouteStylesheets');
      const app = readGenerated(root, 'src/app/.react-application.gen.tsx');
      expect(app).not.toContain('.reactStylesheets(');
      for (const name of bundleFiles(root)) {
        const js = new TextDecoder().decode(gunzipSync(readFileSync(join(root, '.gen', 'public', 'react', name))));
        expect(js).not.toContain('__putnamiStylesheets');
      }
      const plain = await serveStylesheetApp(root);
      try {
        const html = await (await fetch(`${plain.origin}/`)).text();
        expect(html).not.toContain('<link rel="stylesheet"');
        expect(html).not.toContain('__putnamiStylesheets');
      } finally {
        await plain.stop();
      }
    },
  );
});

describe('stylesheet layouts', () => {
  it('serves the stylesheet of an application whose root layout alone imports CSS', async () => {
    // Bun gives the one chunk that carries all the CSS the entry's stylesheet file: it must stay.
    const root = join(testRoot, 'stylesheet-app-layout-only');
    const plain = readFileSync(join(projectRoot, 'src/app/plain/page.tsx'), 'utf8');
    generateStylesheetApp(root, { 'src/app/page.tsx': plain, 'src/app/about/page.tsx': plain }, [
      'src/app/page.module.css',
      'src/app/about/about.css',
      'src/app/not-found.tsx',
      'src/app/not-found.css',
    ]);
    const app = await serveStylesheetApp(root);
    try {
      for (const path of ['/', '/about', '/plain']) {
        const hrefs = allLinkedHrefs(head(await (await fetch(`${app.origin}${path}`)).text()));
        expect(hrefs).toHaveLength(1);
        for (const href of hrefs) {
          const res = await fetch(`${app.origin}${href}`);
          expect(res.status).toBe(200);
          expect(await res.text()).toContain('.shell');
        }
      }
    } finally {
      await app.stop();
    }
  });

  it('builds eager stylesheets of identical content, and links that stylesheet once', () => {
    const root = join(testRoot, 'stylesheet-app-twin-eager');
    generateStylesheetApp(root, {
      'src/app/error.tsx': [
        "import { error } from '@putnami/web';",
        "import './error.css';",
        '',
        "export default error().render(function ErrorPage() { return <h1 className='nf'>Error</h1>; });",
        '',
      ].join('\n'),
      // Two stylesheets with one content give one output path.
      'src/app/error.css': '.twin { color: red; }\n',
      'src/app/not-found.css': '.twin { color: red; }\n',
    });
    const app = readGenerated(root, 'src/app/.react-application.gen.tsx');
    const entry = JSON.parse(app.match(/\.reactStylesheets\(\{.*?\}, (\[.*?\])\)/)?.[1] ?? '[]') as string[];
    expect(entry).toHaveLength(1);
    expect(entry[0]).toMatch(/\/react\/eager\.[a-z0-9]+\.css$/);
  });
});

/** Wait until `check` holds, polling, or fail after `ms`. */
async function eventually(check: () => Promise<boolean>, ms: number): Promise<void> {
  const deadline = Date.now() + ms;
  while (Date.now() < deadline) {
    if (await check()) return;
    await Bun.sleep(250);
  }
  throw new Error(`not reached within ${ms} ms`);
}

/** The stylesheet app copied outside any node_modules (Bun's watch ignores those), with its packages linked. */
function standaloneCopy(name: string): string {
  const dir = mkdtempSync(join(tmpdir(), `putnami-${name}-`));
  for (const entry of ['src', 'node_modules', 'putnami.json', 'tsconfig.json']) {
    cpSync(join(projectRoot, entry), join(dir, entry), { recursive: true, verbatimSymlinks: true });
  }
  // The type check putnami-build runs before it compiles needs the compiler and the Bun types, as an install leaves them.
  mkdirSync(join(dir, 'node_modules', '@types'), { recursive: true });
  symlinkSync(join(workspaceRoot, 'node_modules', 'typescript'), join(dir, 'node_modules', 'typescript'), 'junction');
  symlinkSync(
    join(workspaceRoot, 'node_modules', '@types', 'bun'),
    join(dir, 'node_modules', '@types', 'bun'),
    'junction',
  );
  for (const name of ['react', 'react-dom']) {
    symlinkSync(
      join(packageRoot, 'node_modules', '@types', name),
      join(dir, 'node_modules', '@types', name),
      'junction',
    );
  }
  writeFileSync(
    join(dir, 'package.json'),
    `${JSON.stringify({
      name: '@example/stylesheet-app',
      version: '0.0.0',
      private: true,
      main: 'src/main.ts',
      exports: { './serve': './src/serve.ts' },
      dependencies: {
        '@putnami/application': '*',
        '@putnami/runtime': '*',
        '@putnami/web': '*',
        react: '*',
        'react-dom': '*',
      },
    })}\n`,
  );
  writeFileSync(
    join(dir, 'src', 'serve.ts'),
    "import { bootstrapServe } from '@putnami/application';\nimport { app } from './main';\n\nawait bootstrapServe(app);\n",
  );
  return dir;
}

/**
 * The port a process that binds port 0 names on its output: the executable's
 * listening line, or the dev CLI's `serving on port N`. A port reserved here,
 * released, then handed to the process races every other process on the
 * machine: one that binds it in between answers this test's requests. Both
 * streams are read to their end, so neither pipe fills.
 */
async function announcedPort(
  server: ReturnType<typeof Bun.spawn>,
  pattern = /listening http:\/\/localhost:(\d+)/,
  timeoutMs = 30_000,
): Promise<number> {
  let text = '';
  const collect = async (stream: ReadableStream<Uint8Array>) => {
    const decoder = new TextDecoder();
    for await (const chunk of stream) text += decoder.decode(chunk, { stream: true });
  };
  void collect(server.stdout as ReadableStream<Uint8Array>);
  void collect(server.stderr as ReadableStream<Uint8Array>);
  const deadline = Date.now() + timeoutMs;
  for (;;) {
    const announced = pattern.exec(text);
    if (announced) return Number(announced[1]);
    if (server.exitCode !== null || Date.now() > deadline) {
      throw new Error(`the process named no port it listens on:\n${text}`);
    }
    await Bun.sleep(20);
  }
}

const applicationBin = (name: string) => join(packageRoot, '..', 'application', 'bin', name);

describe('without the Putnami CLI', () => {
  it('serves styled pages from the executable bun run build compiles', async () => {
    const dir = standaloneCopy('bun-build');
    let server: ReturnType<typeof Bun.spawn> | undefined;
    try {
      const build = Bun.spawnSync([process.execPath, applicationBin('putnami-build.ts'), '--project', dir], {
        cwd: dir,
        stdout: 'pipe',
        stderr: 'pipe',
      });
      expect(build.stderr.toString()).toContain('putnami-build: done');
      const executable = join(
        dir,
        'dist',
        readdirSync(join(dir, 'dist')).find((f) => f.startsWith('serve.bundled-')) ?? '',
      );
      server = Bun.spawn([executable], {
        cwd: dir,
        env: { ...process.env, PORT: '0', PWD: dir, PUTNAMI_PROJECT_ROOT: dir, NODE_ENV: 'production' },
        stdout: 'pipe',
        stderr: 'pipe',
      });
      const port = await announcedPort(server);
      const origin = `http://127.0.0.1:${port}`;
      await eventually(async () => (await fetch(origin).catch(() => undefined))?.ok === true, 30_000);
      const html = await (await fetch(`${origin}/`)).text();
      const title = html.match(/<h1 class="([^"]+)">Home<\/h1>/)?.[1];
      expect(readFileSync(join(dir, '.gen/src/app/.react-styles.gen.ts'), 'utf8')).toContain(`"title":"${title}"`);
      const hrefs = allLinkedHrefs(head(html));
      expect(hrefs.length).toBe(3);
      let css = '';
      for (const href of hrefs) {
        const res = await fetch(`${origin}${href}`);
        expect(res.status).toBe(200);
        expect(res.headers.get('cache-control')).toBe('public, max-age=31536000, immutable');
        css += await res.text();
      }
      expect(css).toContain(`.${title}{`);
      expect(css).toContain('.shell');
    } finally {
      server?.kill();
      await server?.exited;
      rmSync(dir, { recursive: true, force: true });
    }
  });

  it('rebuilds a stylesheet under bun dev when its CSS changes', async () => {
    const dir = standaloneCopy('bun-dev');
    // Port 0: the dev CLI's front binds a port of its own, which it names.
    const dev = Bun.spawn([process.execPath, applicationBin('putnami-dev.ts'), '--project', dir, '--port', '0'], {
      cwd: dir,
      env: { ...process.env, PWD: dir, PUTNAMI_PROJECT_ROOT: dir },
      stdout: 'pipe',
      stderr: 'pipe',
    });
    try {
      const port = await announcedPort(dev, /putnami-dev: generated in \d+ms, serving on port (\d+)/, 60_000);
      const origin = `http://127.0.0.1:${port}`;
      const aboutSheet = async () => {
        const html = await (await fetch(`${origin}/about`)).text();
        const href = linkedHrefs(head(html)).at(-1) ?? '';
        return { href, css: href ? await (await fetch(`${origin}${href}`)).text() : '' };
      };
      await eventually(async () => (await fetch(`${origin}/about`).catch(() => undefined))?.ok === true, 60_000);
      const before = await aboutSheet();
      expect(before.css).toContain('.about-heading');
      writeFileSync(join(dir, 'src/app/about/about.css'), '.about-heading { color: rgb(1, 2, 3); }\n');
      await eventually(async () => {
        const after = await aboutSheet().catch(() => ({ href: '', css: '' }));
        return after.href !== before.href && after.css.includes('#010203');
      }, 60_000);
    } finally {
      dev.kill();
      await dev.exited;
      rmSync(dir, { recursive: true, force: true });
    }
  });
});

describe('build failures and bundled servers', () => {
  it('reports a build error with its file, line and source', () => {
    const root = join(testRoot, 'stylesheet-app-broken');
    expect(() =>
      generateStylesheetApp(root, {
        'src/app/plain/page.tsx': 'export default function P() { return <h1>broken</h2>; }\n',
      }),
    ).toThrow(/at .*src\/app\/plain\/page\.tsx:1:\d+/);
  });

  specTest(
    'gives a server bundled from another directory the class names of the client bundle',
    { ...feature, check: 'a-css-module-renders-the-same-class-names-on-server-and-client' },
    () => {
      // A bundler run from elsewhere derives other class names; the styles module overrides them.
      writeFileSync(
        join(projectRoot, 'bundled-entry.ts'),
        [
          "import './.gen/src/app/.react-styles.gen';",
          "import styles from './src/app/page.module.css';",
          'console.log(JSON.stringify(styles));',
          '',
        ].join('\n'),
      );
      const elsewhere = mkdtempSync(join(tmpdir(), 'putnami-bundled-server-'));
      try {
        const build = Bun.spawnSync(
          [process.execPath, 'build', join(projectRoot, 'bundled-entry.ts'), '--target=bun', '--outdir', elsewhere],
          { cwd: elsewhere, stdout: 'pipe', stderr: 'pipe' },
        );
        expect(build.exitCode).toBe(0);
        const bundle = readFileSync(join(elsewhere, 'bundled-entry.js'), 'utf8');
        const run = Bun.spawnSync([process.execPath, join(elsewhere, 'bundled-entry.js')], { stdout: 'pipe' });
        const names = JSON.parse(run.stdout.toString()) as Record<string, string>;
        const client = readGenerated(projectRoot, 'src/app/.react-styles.gen.ts').match(/\{"title":"[^}]+\}/)?.[0];
        expect(names).toEqual(JSON.parse(client ?? '{}'));
        // The bundler's own names differ: without the styles module, hydration would not match.
        const own = bundle.match(/title: "(title_[\w-]+)"/)?.[1];
        expect(own).toBeDefined();
        expect(own).not.toBe(names['title']);
      } finally {
        rmSync(elsewhere, { recursive: true, force: true });
      }
    },
  );
});

describe('stylesheet links', () => {
  specTest(
    'links the entry stylesheet first, then each route stylesheet once, with localized routes',
    { ...feature, check: 'a-route-links-the-stylesheets-its-modules-import' },
    () => {
      const stylesheets = new RouteStylesheets(
        { 'root-layout': ['/a.css'], 'root-page': ['/b.css', '/a.css'] },
        ['/entry.css'],
        ['en', 'fr'],
      );
      expect(stylesheets.hrefs(['root-layout', 'root-page@fr'])).toEqual(['/entry.css', '/a.css', '/b.css']);
      expect(stylesheets.links(['root-layout'])).toBe(
        '<link rel="stylesheet" href="/entry.css"><link rel="stylesheet" href="/a.css">',
      );
      expect(withStylesheetLinks('<head><title>T</title></head>', '<link>')).toBe(
        '<head><link><title>T</title></head>',
      );
      expect(new RouteStylesheets({}, []).isEmpty).toBe(true);
      expect(new RouteStylesheets({}, []).clientScript).toBe('');
    },
  );
});

describe('CSS Modules from a package', () => {
  const root = join(testRoot, 'stylesheet-app-package');
  // A package outside the project, linked into its node_modules as a workspace links one.
  const widgets = join(testRoot, 'widget-package');
  let servedWithPackage: ServedStylesheetApp | undefined;

  beforeAll(async () => {
    rmSync(widgets, { recursive: true, force: true });
    const files: Record<string, string> = {
      'package.json': '{"name":"@example/widgets","version":"0.0.0","main":"src/index.ts","sideEffects":false}\n',
      'tsconfig.json': '{"compilerOptions":{"jsx":"react-jsx"}}\n',
      'src/widget.module.css': '.widget {\n\tcolor: rgb(0, 0, 200);\n}\n',
      'src/widget.tsx': [
        "import styles from './widget.module.css';",
        '',
        'export function Widget() {',
        '  return <p className={styles.widget}>A widget</p>;',
        '}',
        '',
      ].join('\n'),
      'src/index.ts': "export { Widget } from './widget';\n",
    };
    for (const [path, content] of Object.entries(files)) {
      mkdirSync(join(widgets, path, '..'), { recursive: true });
      writeFileSync(join(widgets, path), content);
    }
    generateStylesheetApp(
      root,
      {
        'src/app/widget/page.tsx': [
          "import { Widget } from '@example/widgets';",
          "import { page } from '@putnami/web';",
          '',
          'export default page().render(function WidgetPage() {',
          '  return <Widget />;',
          '});',
          '',
        ].join('\n'),
      },
      [],
      { '@example/widgets': widgets },
    );
    servedWithPackage = await serveStylesheetApp(root);
  }, 180_000);

  afterAll(async () => {
    await servedWithPackage?.stop();
    rmSync(widgets, { recursive: true, force: true });
  });

  specTest(
    'renders the class names of the client bundle for a CSS Module of a linked package, from sources and bundled',
    { ...feature, check: 'a-css-module-from-a-package-renders-the-same-class-names-on-server-and-client' },
    async () => {
      const client = readGenerated(root, 'src/app/.react-styles.gen.ts').match(/\{"widget":"[^}]+\}/)?.[0];
      expect(client).toBeDefined();
      const names = JSON.parse(client ?? '{}') as Record<string, string>;
      expect(names['widget']).toMatch(/^widget_[\w-]+$/);

      // The server, run from sources, renders the client's name, and the page links its rule.
      const html = await (await fetch(`${servedWithPackage?.origin}/widget`)).text();
      const rendered = html.match(/<p class="([^"]+)">A widget<\/p>/)?.[1];
      expect(rendered).toBe(names['widget']);
      const css = allLinkedHrefs(html)
        .map((href) => stylesheet(root, href))
        .join('\n');
      expect(css).toContain(`.${rendered}{`);

      // A server bundled from another directory renders the client's name too.
      writeFileSync(
        join(root, 'bundled-entry.ts'),
        [
          "import './.gen/src/app/.react-styles.gen';",
          "import { Widget } from '@example/widgets';",
          'console.log(JSON.stringify({ widget: Widget().props.className }));',
          '',
        ].join('\n'),
      );
      const elsewhere = mkdtempSync(join(tmpdir(), 'putnami-bundled-server-'));
      try {
        const build = Bun.spawnSync(
          [process.execPath, 'build', join(root, 'bundled-entry.ts'), '--target=bun', '--outdir', elsewhere],
          { cwd: elsewhere, stdout: 'pipe', stderr: 'pipe' },
        );
        expect(build.stderr.toString()).toBe('');
        expect(build.exitCode).toBe(0);
        const bundle = readFileSync(join(elsewhere, 'bundled-entry.js'), 'utf8');
        const run = Bun.spawnSync([process.execPath, join(elsewhere, 'bundled-entry.js')], {
          stdout: 'pipe',
          stderr: 'pipe',
          env: { ...process.env, NODE_ENV: 'production' },
        });
        expect(run.stderr.toString()).toBe('');
        expect(JSON.parse(run.stdout.toString())).toEqual({ widget: names['widget'] });
        // The bundler's own name differs: without the styles module, hydration would not match.
        const own = bundle.match(/widget: "(widget_[\w-]+)"/)?.[1];
        expect(own).toBeDefined();
        expect(own).not.toBe(names['widget']);
      } finally {
        rmSync(elsewhere, { recursive: true, force: true });
      }
    },
  );
});
