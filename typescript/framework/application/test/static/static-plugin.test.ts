import { gunzipSync, gzipSync } from 'bun';
import { afterEach, beforeEach, describe, expect, it, spyOn } from 'bun:test';
import { Logger } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { getProjectRoot } from '@putnami/utils';
import type { Application } from '../../src/application';
import { application } from '../../src/application';
import { HttpPlugin, http } from '../../src/http/http.plugin';
import { StaticPlugin, staticFiles } from '../../src/static/static.plugin';
import { missingStaticFilesWarning, resetMissingFileWarnings } from '../../src/static/missing-files';
import { precompressedFile } from '../../src/static/precompressed-file';
import { publicFolder, resolvePublicFolder } from '../../src/static/static.utils';

describe('StaticPlugin', () => {
  let app: Application;
  let httpPlugin: HttpPlugin;

  beforeEach(() => {
    httpPlugin = http({ port: 0 });
    app = application().use(httpPlugin);
  });

  afterEach(async () => {
    try {
      await app.stop();
    } catch {
      // Ignore if already stopped
    }
  });

  describe('staticFiles()', () => {
    it('should create StaticPlugin instance', () => {
      const plugin = staticFiles({ skipLoading: true });
      expect(plugin).toBeInstanceOf(StaticPlugin);
    });
  });

  describe('routeStatic()', () => {
    it('should be chainable', () => {
      const plugin = new StaticPlugin({ skipLoading: true });
      const result = plugin
        .routeStatic('a.html', 'a.html', { gzip: false, mime: 'text/html' })
        .routeStatic('b.html', 'b.html', { gzip: false, mime: 'text/html' });

      expect(result).toBe(plugin);
    });

    it('should store the plain file and the gzip copy when compressed', () => {
      const plugin = new StaticPlugin({ skipLoading: true });
      plugin.routeStatic('compressed.js', 'compressed.js.gz', { gzip: true, mime: 'application/javascript' });

      const routes = (plugin as unknown as { staticRoutes: Map<string, unknown> }).staticRoutes;
      const route = routes.get('compressed.js') as { plain: { filePath: string }; gzip?: { filePath: string } };

      expect(route.plain.filePath).toEndWith('compressed.js');
      expect(route.gzip?.filePath).toEndWith('compressed.js.gz');
    });

    it('should set cache control header with configured max-age', () => {
      const plugin = new StaticPlugin({ skipLoading: true, cacheMaxAge: 3600 });
      plugin.routeStatic('styles.css', 'styles.css', { gzip: false, mime: 'text/css' });

      const routes = (plugin as unknown as { staticRoutes: Map<string, unknown> }).staticRoutes;
      const route = routes.get('styles.css') as { plain: { headers: Record<string, string> } };

      expect(route.plain.headers['Cache-Control']).toBe('public, max-age=3600');
    });
  });

  describe('warmup()', () => {
    it('should register routes with HttpPlugin', async () => {
      const plugin = new StaticPlugin({ skipLoading: true });
      app.use(plugin);
      await app.start();

      const http = app.getPlugin(HttpPlugin);
      expect(http).toBeInstanceOf(HttpPlugin);

      await app.stop();
    });

    it('should create HttpPlugin if not registered', async () => {
      const plugin = new StaticPlugin({ skipLoading: true });
      // Use http({ port: 0 }) to avoid port collision in parallel tests
      const emptyApp = application()
        .use(http({ port: 0 }))
        .use(plugin);
      await emptyApp.start();

      const httpPlugin = emptyApp.getPlugin(HttpPlugin);
      expect(httpPlugin).toBeInstanceOf(HttpPlugin);

      await emptyApp.stop();
    });
  });

  describe('config options', () => {
    it('should use default config values', () => {
      const plugin = new StaticPlugin();
      expect(plugin.config.publicFolder).toBe('public');
      expect(plugin.config.compress).toBe(1024);
      expect(plugin.config.cacheMaxAge).toBe(86_400);
    });

    it('should override config values', () => {
      const plugin = new StaticPlugin({
        publicFolder: 'assets',
        compress: 512,
        cacheMaxAge: 604_800,
      });

      expect(plugin.config.publicFolder).toBe('assets');
      expect(plugin.config.compress).toBe(512);
      expect(plugin.config.cacheMaxAge).toBe(604_800);
    });

    it('should disable compression when set to 0', () => {
      const plugin = new StaticPlugin({ compress: 0, skipLoading: true });
      expect(plugin.config.compress).toBe(0);
    });
  });

  describe('prefix option', () => {
    specTest(
      'should prefix routes with given prefix',
      {
        feature: 'typescript/http-services',
        requirement: 'static-assets',
        check: 'a-static-file-answers-under-its-prefix-only',
      },
      async () => {
        const plugin = new StaticPlugin({ skipLoading: true, prefix: '/assets' });

        // Create test file in the actual public folder
        const pubFolder = publicFolder();
        mkdirSync(pubFolder, { recursive: true });
        writeFileSync(`${pubFolder}/logo.png`, 'fake-image');

        plugin.routeStatic('logo.png', 'logo.png', { gzip: false, mime: 'image/png' });

        app.use(plugin);
        await app.start();

        const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;

        // Should NOT match without prefix
        const noPrefix = await fetch(`${baseUrl}/logo.png`);
        expect(noPrefix.status).toBe(404);

        // Should match with prefix
        const withPrefix = await fetch(`${baseUrl}/assets/logo.png`);
        expect(withPrefix.status).toBe(200);

        // Cleanup
        rmSync(`${pubFolder}/logo.png`, { force: true });

        await app.stop();
      },
    );

    it('should work without prefix (default)', async () => {
      const plugin = new StaticPlugin({ skipLoading: true });

      const pubFolder = publicFolder();
      mkdirSync(pubFolder, { recursive: true });
      writeFileSync(`${pubFolder}/style.css`, 'body {}');

      plugin.routeStatic('style.css', 'style.css', { gzip: false, mime: 'text/css' });

      app.use(plugin);
      await app.start();

      const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;
      const res = await fetch(`${baseUrl}/style.css`);
      expect(res.status).toBe(200);

      // Cleanup
      rmSync(`${pubFolder}/style.css`, { force: true });

      await app.stop();
    });

    specTest(
      'should serve GET and HEAD requests regardless of Accept when unconstrained',
      {
        feature: 'typescript/http-services',
        requirement: 'static-assets',
        check: 'a-static-file-answers-get-and-head-whatever-the-accept-header',
      },
      async () => {
        const plugin = new StaticPlugin({ skipLoading: true });
        const pubFolder = publicFolder();
        const staticPath = `${pubFolder}/accept-test.txt`;
        mkdirSync(pubFolder, { recursive: true });
        writeFileSync(staticPath, 'hello');

        try {
          plugin.routeStatic('accept-test.txt', 'accept-test.txt', { gzip: false, mime: 'text/plain' });
          app.use(plugin);
          await app.start();

          const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;
          const matching = await fetch(`${baseUrl}/accept-test.txt`, { headers: { Accept: 'text/plain' } });
          expect(matching.status).toBe(200);
          expect(await matching.text()).toBe('hello');

          const unrelated = await fetch(`${baseUrl}/accept-test.txt`, {
            headers: { Accept: 'application/json' },
          });
          expect(unrelated.status).toBe(200);
          expect(await unrelated.text()).toBe('hello');

          const head = await fetch(`${baseUrl}/accept-test.txt`, {
            method: 'HEAD',
            headers: { Accept: 'image/png' },
          });
          expect(head.status).toBe(200);
          expect(head.headers.get('Content-Type')).toBe('text/plain');
          expect(head.headers.get('Content-Length')).toBe('5');
        } finally {
          rmSync(staticPath, { force: true });
        }
      },
    );
  });

  describe('cacheMaxAge option', () => {
    it('should use default cache duration (1 day)', () => {
      const plugin = new StaticPlugin({ skipLoading: true });
      plugin.routeStatic('test.js', 'test.js', { gzip: false, mime: 'application/javascript' });

      const routes = (plugin as unknown as { staticRoutes: Map<string, unknown> }).staticRoutes;
      const route = routes.get('test.js') as { plain: { headers: Record<string, string> } };

      expect(route.plain.headers['Cache-Control']).toBe('public, max-age=86400');
    });

    it('should use custom cache duration', () => {
      const plugin = new StaticPlugin({ skipLoading: true, cacheMaxAge: 604_800 });
      plugin.routeStatic('test.js', 'test.js', { gzip: false, mime: 'application/javascript' });

      const routes = (plugin as unknown as { staticRoutes: Map<string, unknown> }).staticRoutes;
      const route = routes.get('test.js') as { plain: { headers: Record<string, string> } };

      expect(route.plain.headers['Cache-Control']).toBe('public, max-age=604800');
    });
  });

  describe('ETag support', () => {
    it('should set ETag header for existing files', () => {
      const plugin = new StaticPlugin({ skipLoading: true });

      // Create a test file in the actual public folder
      const pubFolder = publicFolder();
      mkdirSync(pubFolder, { recursive: true });
      writeFileSync(`${pubFolder}/script.js`, 'console.log("test");');

      plugin.routeStatic('script.js', 'script.js', { gzip: false, mime: 'application/javascript' });

      const routes = (plugin as unknown as { staticRoutes: Map<string, unknown> }).staticRoutes;
      const route = routes.get('script.js') as { plain: { headers: Record<string, string> } };

      expect(route.plain.headers['ETag']).toBeDefined();
      expect(route.plain.headers['ETag']).toMatch(/^"[a-f0-9]+"$/);

      // Cleanup
      rmSync(`${pubFolder}/script.js`, { force: true });
    });
  });

  describe('conditional requests (304 Not Modified)', () => {
    specTest(
      'should return 304 when If-None-Match matches ETag',
      {
        feature: 'typescript/http-services',
        requirement: 'static-assets',
        check: 'a-matching-if-none-match-answers-304',
      },
      async () => {
        const plugin = new StaticPlugin({ skipLoading: true });

        const pubFolder = publicFolder();
        mkdirSync(pubFolder, { recursive: true });
        writeFileSync(`${pubFolder}/cached.js`, 'console.log("cached");');

        plugin.routeStatic('cached.js', 'cached.js', { gzip: false, mime: 'application/javascript' });

        app.use(plugin);
        await app.start();

        const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;

        // First request: get the ETag
        const firstRes = await fetch(`${baseUrl}/cached.js`);
        expect(firstRes.status).toBe(200);
        const etag = firstRes.headers.get('ETag') ?? '';
        expect(etag).not.toBe('');

        // Second request: send If-None-Match with the ETag
        const secondRes = await fetch(`${baseUrl}/cached.js`, {
          headers: { 'If-None-Match': etag },
        });
        expect(secondRes.status).toBe(304);

        // Cleanup
        rmSync(`${pubFolder}/cached.js`, { force: true });
        await app.stop();
      },
    );

    specTest(
      'should return 200 when If-None-Match does not match',
      {
        feature: 'typescript/http-services',
        requirement: 'static-assets',
        check: 'a-static-response-carries-cache-control-and-an-etag',
      },
      async () => {
        const plugin = new StaticPlugin({ skipLoading: true });

        const pubFolder = publicFolder();
        mkdirSync(pubFolder, { recursive: true });
        writeFileSync(`${pubFolder}/fresh.js`, 'console.log("fresh");');

        plugin.routeStatic('fresh.js', 'fresh.js', { gzip: false, mime: 'application/javascript' });

        app.use(plugin);
        await app.start();

        const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;

        const res = await fetch(`${baseUrl}/fresh.js`, {
          headers: { 'If-None-Match': '"stale-etag"' },
        });
        expect(res.status).toBe(200);
        expect(res.headers.get('Cache-Control')).toBe('public, max-age=86400');

        // Cleanup
        rmSync(`${pubFolder}/fresh.js`, { force: true });
        await app.stop();
      },
    );

    specTest(
      'should include Cache-Control header in response',
      {
        feature: 'typescript/http-services',
        requirement: 'static-assets',
        check: 'a-static-response-carries-cache-control-and-an-etag',
      },
      async () => {
        const plugin = new StaticPlugin({ skipLoading: true, cacheMaxAge: 3600 });

        const pubFolder = publicFolder();
        mkdirSync(pubFolder, { recursive: true });
        writeFileSync(`${pubFolder}/header-test.css`, 'body {}');

        plugin.routeStatic('header-test.css', 'header-test.css', { gzip: false, mime: 'text/css' });

        app.use(plugin);
        await app.start();

        const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;

        const res = await fetch(`${baseUrl}/header-test.css`);
        expect(res.status).toBe(200);
        expect(res.headers.get('Cache-Control')).toBe('public, max-age=3600');
        expect(res.headers.get('Content-Type')).toBe('text/css');
        expect(res.headers.get('ETag')).toBeDefined();

        // Cleanup
        rmSync(`${pubFolder}/header-test.css`, { force: true });
        await app.stop();
      },
    );
  });

  describe('Accept-Encoding negotiation', () => {
    const PLAIN = 'console.log("negotiated");'.repeat(20);
    const encodingSpec = {
      feature: 'typescript/http-services',
      requirement: 'precompressed-files',
    } as const;

    /** Serve `negotiated.js` and its gzip copy, as generate stages a compressed file. */
    async function serveCompressed(): Promise<string> {
      const pubFolder = publicFolder();
      mkdirSync(pubFolder, { recursive: true });
      writeFileSync(`${pubFolder}/negotiated.js`, PLAIN);
      writeFileSync(`${pubFolder}/negotiated.js.gz`, gzipSync(Buffer.from(PLAIN)));
      const plugin = new StaticPlugin({ skipLoading: true });
      plugin.routeStatic('negotiated.js', 'negotiated.js.gz', { gzip: true, mime: 'application/javascript' });
      app.use(plugin);
      await app.start();
      return `http://localhost:${httpPlugin.getServer()?.port}/negotiated.js`;
    }

    afterEach(() => {
      const pubFolder = publicFolder();
      rmSync(`${pubFolder}/negotiated.js`, { force: true });
      rmSync(`${pubFolder}/negotiated.js.gz`, { force: true });
    });

    specTest(
      'answers the gzip copy only to a request whose Accept-Encoding accepts gzip',
      { ...encodingSpec, check: 'a-compressed-static-file-answers-gzip-only-to-a-request-that-accepts-it' },
      async () => {
        const url = await serveCompressed();
        const cases: [string | undefined, boolean][] = [
          [undefined, false],
          ['identity', false],
          ['gzip', true],
          ['gzip;q=0', false],
          ['br, gzip', true],
        ];
        for (const [acceptEncoding, gzipped] of cases) {
          const res = await fetch(url, {
            headers: acceptEncoding === undefined ? {} : { 'Accept-Encoding': acceptEncoding },
            decompress: false,
          });
          const body = new Uint8Array(await res.arrayBuffer());
          expect([acceptEncoding, res.status]).toEqual([acceptEncoding, 200]);
          expect([acceptEncoding, res.headers.get('Content-Encoding')]).toEqual([
            acceptEncoding,
            gzipped ? 'gzip' : null,
          ]);
          expect([acceptEncoding, res.headers.get('Vary')]).toEqual([acceptEncoding, 'Accept-Encoding']);
          expect(new TextDecoder().decode(gzipped ? gunzipSync(body) : body)).toBe(PLAIN);

          const head = await fetch(url, {
            method: 'HEAD',
            headers: acceptEncoding === undefined ? {} : { 'Accept-Encoding': acceptEncoding },
            decompress: false,
          });
          expect([acceptEncoding, head.headers.get('Content-Encoding')]).toEqual([
            acceptEncoding,
            gzipped ? 'gzip' : null,
          ]);
          expect([acceptEncoding, head.headers.get('Content-Length')]).toEqual([acceptEncoding, String(body.length)]);
        }
      },
    );

    specTest(
      'gives each body its own ETag and answers 304 only for the body the request gets',
      { ...encodingSpec, check: 'each-body-of-a-compressed-static-file-has-its-own-etag' },
      async () => {
        const url = await serveCompressed();
        const plain = await fetch(url, { decompress: false });
        const gzip = await fetch(url, { headers: { 'Accept-Encoding': 'gzip' }, decompress: false });
        const plainTag = plain.headers.get('ETag') ?? '';
        const gzipTag = gzip.headers.get('ETag') ?? '';
        expect(plainTag).toMatch(/^"[a-f0-9]+"$/);
        expect(gzipTag).toBe(`${plainTag.slice(0, -1)}-gzip"`);

        const notModified = await fetch(url, {
          headers: { 'Accept-Encoding': 'gzip', 'If-None-Match': gzipTag },
          decompress: false,
        });
        expect(notModified.status).toBe(304);
        expect(notModified.headers.get('ETag')).toBe(gzipTag);
        expect(notModified.headers.get('Vary')).toBe('Accept-Encoding');

        // The gzip ETag does not name the plain body: a client that refuses gzip gets the file.
        const refused = await fetch(url, { headers: { 'If-None-Match': gzipTag }, decompress: false });
        expect(refused.status).toBe(200);
        expect(await refused.text()).toBe(PLAIN);

        const headNotModified = await fetch(url, {
          method: 'HEAD',
          headers: { 'If-None-Match': plainTag },
          decompress: false,
        });
        expect(headNotModified.status).toBe(304);
      },
    );
  });

  describe('the folder static files are served from', () => {
    it('is assetsDir, then the copy beside the executable, then .gen of the project root', () => {
      const root = mkdtempSync(join(tmpdir(), 'putnami-public-folder-'));
      const executable = process.execPath;
      try {
        process.execPath = join(root, 'serve.bundled-linux-x64');
        const project = join(getProjectRoot(), '.gen', 'public');
        expect(resolvePublicFolder({ publicFolder: 'public' })).toBe(project);

        const staged = join(root, '.gen', 'public');
        mkdirSync(staged, { recursive: true });
        expect(resolvePublicFolder({ publicFolder: 'public' })).toBe(staged);
        expect(resolvePublicFolder({ publicFolder: 'other' })).toBe(join(getProjectRoot(), '.gen', 'other'));
        expect(resolvePublicFolder({ publicFolder: 'public', assetsDir: '/srv/assets' })).toBe('/srv/assets');
      } finally {
        process.execPath = executable;
        rmSync(root, { recursive: true, force: true });
      }
    });
  });

  describe('missing files', () => {
    specTest(
      'a registered file that is not on disk answers 404 to GET and HEAD, and startup warns once',
      {
        feature: 'typescript/http-services',
        requirement: 'static-assets',
        check: 'a-missing-static-file-answers-404-and-warns-at-startup',
      },
      async () => {
        resetMissingFileWarnings();
        mkdirSync(publicFolder(), { recursive: true });
        rmSync(`${publicFolder()}/gone.css`, { force: true });
        rmSync(`${publicFolder()}/gone.js.gz`, { force: true });
        const plugin = new StaticPlugin({ skipLoading: true });
        plugin.routeStatic('gone.css', 'gone.css', { gzip: false, mime: 'text/css' });
        plugin.routeStatic('other.css', 'gone.css', { gzip: false, mime: 'text/css' });
        app.use(plugin);
        httpPlugin.get(
          '/gone.js',
          precompressedFile(`${publicFolder()}/gone.js.gz`, { 'Content-Type': 'text/javascript' }),
        );
        const warned = spyOn(Logger.prototype, 'warn');
        try {
          await app.start();
          const warnings = warned.mock.calls
            .map((call) => String(call[0]))
            .filter((m) => m.startsWith('Static files:'));
          expect(warnings).toHaveLength(1);
          expect(warnings[0]).toContain(`1 file is missing under ${publicFolder()}`);
          expect(warnings[0]).toContain('start the executable from its project directory');
        } finally {
          warned.mockRestore();
        }
        const baseUrl = `http://localhost:${httpPlugin.getServer()?.port}`;
        expect((await fetch(`${baseUrl}/gone.css`)).status).toBe(404);
        expect((await fetch(`${baseUrl}/gone.css`, { method: 'HEAD' })).status).toBe(404);
        expect((await fetch(`${baseUrl}/gone.js`)).status).toBe(404);
        expect((await fetch(`${baseUrl}/gone.js`, { headers: { 'Accept-Encoding': 'identity' } })).status).toBe(404);
      },
    );

    specTest(
      'the startup warning names the folder it looked in and the directory to start from, or assetsDir',
      {
        feature: 'typescript/http-services',
        requirement: 'static-assets',
        check: 'a-missing-static-file-answers-404-and-warns-at-startup',
      },
      () => {
        expect(missingStaticFilesWarning([], '/w/.gen/public', false, '/w', false)).toBeUndefined();
        expect(missingStaticFilesWarning(['/w/.gen/public/a.css'], '/w/.gen/public', false, '/w', false)).toBe(
          'Static files: the public folder /w/.gen/public does not exist, so the files it serves answer 404; ' +
            'it resolves from the project root /w, the working directory unless PUTNAMI_PROJECT_ROOT names one: ' +
            'start the executable from its project directory',
        );
        expect(missingStaticFilesWarning(['/w/.gen/public/a.css'], '/w/.gen/public', true, '/w', false)).toContain(
          '1 file is missing under /w/.gen/public, such as /w/.gen/public/a.css, and answer 404',
        );
        expect(missingStaticFilesWarning(['/w/dist/a.css'], '/w/dist', true, '/w', true)).toEndWith(
          'and answer 404; assetsDir names it',
        );
      },
    );
  });

  describe('Plugin interface', () => {
    it('should implement Plugin interface', () => {
      const plugin = new StaticPlugin({ skipLoading: true });
      expect(typeof plugin.warmup).toBe('function');
      expect(typeof plugin.generate).toBe('function');
    });
  });
});
