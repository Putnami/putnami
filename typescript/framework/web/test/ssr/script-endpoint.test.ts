import { gunzipSync, gzipSync } from 'bun';
import { afterEach, describe, expect, spyOn } from 'bun:test';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { type Application, application, http } from '@putnami/application';
import { Logger } from '@putnami/runtime';
import { specTest } from '@putnami/runtime/spectest';
import { ReactScriptRegistry } from '../../src/ssr/react-script-registry';
import { registerScriptEndpoint } from '../../src/ssr/route-endpoint.utils';

const SCRIPT = 'console.log("hydrate");\n'.repeat(20);
const STYLESHEET = 'body { color: teal; }\n'.repeat(20);
const FONT = 'not-a-real-font';

const spec = { feature: 'typescript/web-application-delivery', requirement: 'client-file-encoding' } as const;

let app: Application | undefined;
let outdir: string | undefined;

afterEach(async () => {
  await app?.stop();
  app = undefined;
  if (outdir) rmSync(outdir, { recursive: true, force: true });
  outdir = undefined;
});

/** Serve a built script, a built stylesheet and a font, as the client build writes them. */
async function serveBuiltFiles(): Promise<string> {
  outdir = mkdtempSync(join(tmpdir(), 'putnami-script-endpoint-'));
  mkdirSync(join(outdir, 'react'));
  for (const [name, text] of [
    ['entry.abc.js', SCRIPT],
    ['chunk.abc.css', STYLESHEET],
  ] as const) {
    // The build ships each script and stylesheet gzipped alone.
    writeFileSync(join(outdir, 'react', `${name}.gz`), gzipSync(Buffer.from(text)));
  }
  writeFileSync(join(outdir, 'react', 'font.woff2'), FONT);

  const httpPlugin = http({ port: 0 });
  registerScriptEndpoint(httpPlugin, '/react/entry.abc.js', 'react/entry.abc.js.gz', outdir);
  registerScriptEndpoint(httpPlugin, '/react/chunk.abc.css', 'react/chunk.abc.css.gz', outdir);
  registerScriptEndpoint(httpPlugin, '/react/font.woff2', 'react/font.woff2', outdir);
  app = application().use(httpPlugin);
  await app.start();
  return `http://localhost:${httpPlugin.getServer()?.port}`;
}

describe('registerScriptEndpoint', () => {
  specTest(
    'answers the gzip file only to a request whose Accept-Encoding accepts gzip, and decompresses it for any other',
    { ...spec, check: 'a-client-script-answers-gzip-only-to-a-request-that-accepts-it' },
    async () => {
      const origin = await serveBuiltFiles();
      const cases: [string | undefined, boolean][] = [
        [undefined, false],
        ['identity', false],
        ['gzip', true],
        ['gzip;q=0', false],
        ['br, gzip', true],
      ];
      for (const [route, text, type] of [
        ['/react/entry.abc.js', SCRIPT, 'application/javascript'],
        ['/react/chunk.abc.css', STYLESHEET, 'text/css; charset=utf-8'],
      ] as const) {
        for (const [acceptEncoding, gzipped] of cases) {
          const res = await fetch(`${origin}${route}`, {
            headers: acceptEncoding === undefined ? {} : { 'Accept-Encoding': acceptEncoding },
            decompress: false,
          });
          const body = new Uint8Array(await res.arrayBuffer());
          const label = `${route} ${acceptEncoding}`;
          expect([label, res.status]).toEqual([label, 200]);
          expect([label, res.headers.get('Content-Encoding')]).toEqual([label, gzipped ? 'gzip' : null]);
          expect([label, res.headers.get('Vary')]).toEqual([label, 'Accept-Encoding']);
          expect(res.headers.get('Content-Type')).toBe(type);
          expect(res.headers.get('Cache-Control')).toBe('public, max-age=31536000, immutable');
          expect(new TextDecoder().decode(gzipped ? gunzipSync(body) : body)).toBe(text);
        }
      }
    },
  );

  specTest(
    'answers a file the build did not compress as it is, whatever the Accept-Encoding',
    { ...spec, check: 'a-client-script-answers-gzip-only-to-a-request-that-accepts-it' },
    async () => {
      const origin = await serveBuiltFiles();
      for (const acceptEncoding of [undefined, 'gzip']) {
        const res = await fetch(`${origin}/react/font.woff2`, {
          headers: acceptEncoding === undefined ? {} : { 'Accept-Encoding': acceptEncoding },
          decompress: false,
        });
        expect(res.headers.get('Content-Encoding')).toBeNull();
        expect(res.headers.get('Vary')).toBeNull();
        expect(await res.text()).toBe(FONT);
      }
    },
  );
});

describe('a missing client file', () => {
  specTest(
    'answers 404, and the registry warns once naming the folder and the directory to start from',
    { ...spec, check: 'a-missing-client-file-answers-404-and-warns-once' },
    async () => {
      // An executable started outside its project directory: the project root, the
      // working directory, holds no .gen/public.
      outdir = mkdtempSync(join(tmpdir(), 'putnami-missing-client-'));
      const previousRoot = process.env['PUTNAMI_PROJECT_ROOT'];
      process.env['PUTNAMI_PROJECT_ROOT'] = outdir;
      const warned = spyOn(Logger.prototype, 'warn');
      const httpPlugin = http({ port: 0 });
      try {
        const registry = new ReactScriptRegistry(httpPlugin, { publicFolder: 'public' } as never);
        registry.register('/react/hydrate.abc.js', 'react/hydrate.abc.js.gz');
        registry.register('/react/route.abc.css', 'react/route.abc.css.gz', false);
        registry.registerReactVendor('/react/react.abc.js', 'react/react.abc.js');
        const warnings = warned.mock.calls.map((call) => String(call[0])).filter((m) => m.startsWith('Static files:'));
        expect(warnings).toEqual([
          `Static files: the public folder ${join(outdir, '.gen', 'public')} does not exist, so the files it serves answer 404; ` +
            `it resolves from the project root ${outdir}, the working directory unless PUTNAMI_PROJECT_ROOT names one: ` +
            'start the executable from its project directory',
        ]);
      } finally {
        warned.mockRestore();
        if (previousRoot === undefined) delete process.env['PUTNAMI_PROJECT_ROOT'];
        else process.env['PUTNAMI_PROJECT_ROOT'] = previousRoot;
      }
      app = application().use(httpPlugin);
      await app.start();
      const origin = `http://localhost:${httpPlugin.getServer()?.port}`;
      for (const route of ['/react/hydrate.abc.js', '/react/route.abc.css', '/react/react.abc.js']) {
        for (const acceptEncoding of ['gzip', 'identity']) {
          const res = await fetch(`${origin}${route}`, { headers: { 'Accept-Encoding': acceptEncoding } });
          expect([route, acceptEncoding, res.status]).toEqual([route, acceptEncoding, 404]);
        }
      }
    },
  );
});
