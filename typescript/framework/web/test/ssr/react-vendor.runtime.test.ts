/**
 * The React file at run time: a page entry built against it, with a CommonJS
 * dependency that reaches React through require(), renders with one React, in
 * happy-dom and, where a Chromium is present, in a real browser. The text and
 * byte checks of `sample-client-bundles.test.ts` cannot see a bundle that
 * builds and then runs two Reacts, or none.
 *
 * It also holds what the bundles may import from React: every name a build of
 * React exports, development included, and a clear error for any other.
 */
import { afterAll, beforeAll, describe, expect, it, setDefaultTimeout } from 'bun:test';
import { mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { specTest } from '@putnami/runtime/spectest';
import {
  type ReactVendor,
  reactModuleExports,
  runClientBuild,
  runReactVendorBuild,
} from '../../src/ssr/generator/client-build.worker';
import { CHROME, openBrowser } from '../utils/chromium';

setDefaultTimeout(120_000);

const packageRoot = join(import.meta.dir, '..', '..');
const fixtures = join(packageRoot, 'test', 'fixtures', 'react-vendor');
// Under the package's node_modules, where React resolves as it does for a project's bundles.
const root = join(packageRoot, 'node_modules', '.putnami-test', 'react-vendor-runtime');
const EXPECTED = '42 shared!';

let vendor: ReactVendor;
let vendorFile: string;
// The client build's worker runs with NODE_ENV=production, where React's development builds
// define no exports when loaded: the React file is built here the same way.
const testNodeEnv = process.env.NODE_ENV;

/** Build a fixture entry against the React file into its own folder; answers the entry's path. */
async function buildEntry(name: string): Promise<string> {
  const outdir = join(root, name);
  rmSync(outdir, { recursive: true, force: true });
  await runClientBuild({
    entrypoint: join(fixtures, name),
    outdir,
    entryNaming: 'entry.[ext]',
    reportPath: join(root, `${name}.report.json`),
    projectRoot: packageRoot,
    reactVendor: vendor,
  });
  return join(outdir, 'entry.js');
}

beforeAll(async () => {
  process.env.NODE_ENV = 'production';
  rmSync(root, { recursive: true, force: true });
  mkdirSync(root, { recursive: true });
  const outdir = join(root, 'react-vendor');
  const report = await runReactVendorBuild({
    kind: 'react-vendor',
    outdir,
    entryDir: root,
    reportPath: join(root, 'react-vendor.report.json'),
  });
  vendor = { url: `/react-vendor/${report.fileName}`, exports: report.exports };
  vendorFile = join(outdir, report.fileName);
});

afterAll(() => {
  process.env.NODE_ENV = testNodeEnv;
  rmSync(root, { recursive: true, force: true });
});

describe('a page entry that imports the React file', () => {
  let app: string;

  beforeAll(async () => {
    app = readFileSync(await buildEntry('app.tsx'), 'utf8');
  });

  specTest(
    'renders with one React, which a CommonJS dependency shares, in happy-dom',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'react-file-cached-across-deploys',
      check: 'the-client-build-writes-react-into-one-file-both-bundles-import',
    },
    () => {
      expect(app).toContain(JSON.stringify(vendor.url));
      // React itself stays in the React file: the entry holds the fixture and the names it re-exports.
      expect(app.length).toBeLessThan(8000);
      // happy-dom loads modules from the file system: the entry imports the React file by path.
      const entry = join(root, 'app.dom.js');
      writeFileSync(entry, app.replaceAll(JSON.stringify(vendor.url), JSON.stringify(vendorFile)));
      const child = Bun.spawnSync({
        cmd: [process.execPath, join(fixtures, 'dom.ts'), entry],
        cwd: packageRoot,
        stdout: 'pipe',
        stderr: 'pipe',
        timeout: 30_000,
      });
      if (child.exitCode !== 0) throw new Error(`the happy-dom process failed:\n${child.stderr.toString()}`);
      expect(JSON.parse(child.stdout.toString())).toEqual({ rendered: EXPECTED, errors: [] });
    },
  );

  (CHROME ? it : it.skip)('renders with one React in Chromium, which loads the React file at its URL', async () => {
    const html =
      '<!doctype html><html><head>' +
      `<link rel="modulepreload" href="${vendor.url}"></head>` +
      '<body><div id="root"></div><script type="module" src="/app.js"></script></body></html>';
    const files: Record<string, [string, string]> = {
      '/': [html, 'text/html'],
      '/app.js': [app, 'text/javascript'],
      [vendor.url]: [readFileSync(vendorFile, 'utf8'), 'text/javascript'],
    };
    const server = Bun.serve({
      port: 0,
      fetch: (request) => {
        const file = files[new URL(request.url).pathname];
        return file
          ? new Response(file[0], { headers: { 'content-type': file[1] } })
          : new Response('', { status: 404 });
      },
    });
    const page = await openBrowser(CHROME as string, `http://127.0.0.1:${server.port}/`);
    try {
      await page.waitFor('globalThis.__reactVendorRendered', EXPECTED, 'the page to render');
    } finally {
      await page.close();
      server.stop(true);
    }
  });
});

describe('what a bundle may import from React', () => {
  it('lists every name a build of React exports, development included', () => {
    const names = reactModuleExports('react', root);
    // `act` and `captureOwnerStack` are exports of React's development build only.
    expect(names).toEqual(expect.arrayContaining(['act', 'captureOwnerStack', 'useState', 'createContext']));
    expect(reactModuleExports('react-dom/client', root)).toEqual(expect.arrayContaining(['createRoot', 'hydrateRoot']));
    // The React file built under NODE_ENV=production lists them too.
    expect(vendor.exports['react']).toEqual(expect.arrayContaining(['act', 'captureOwnerStack']));
  });

  it('builds a named import of a development-only name, which a production bundle binds to undefined', async () => {
    const entry = readFileSync(await buildEntry('dev-only-name.ts'), 'utf8');
    expect(entry).toContain(JSON.stringify(vendor.url));
  });

  it('fails a named import of a name no build of React exports, and names the way out', async () => {
    const failure = await buildEntry('removed-name.ts').then(
      () => undefined,
      (error: unknown) => (error instanceof Error ? error.message : String(error)),
    );
    expect(failure).toContain('"findDOMNode" is not an export of react-dom');
    expect(failure).toContain('options["@putnami/web:generate"].react.vendorChunk: false');
  });
});
