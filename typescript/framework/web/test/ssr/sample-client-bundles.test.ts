import { beforeAll, describe, expect, it } from 'bun:test';
import { cpSync, mkdirSync, readdirSync, readFileSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { specTest } from '@putnami/runtime/spectest';
import { checkBudget, formatBudgetReport, hasBudgetViolations } from '../../src/ssr/budget';
import type { BundleModules } from '../../src/ssr/generator/bundle-modules';
import type { WebManifest } from '../../src/ssr/manifest';

/**
 * The production client bundles of the `03-web` sample, checked in the gate.
 *
 * The samples carry the `e2e` tag, which the workspace's default selection
 * leaves out, so their own tests run only when named. This package's tests
 * run whenever a change reaches `@putnami/web` or what it depends on: they copy
 * the sample's sources into a consumer project, run the web build hook on it
 * as `putnami build` does, and check what it wrote:
 *
 * - the client-JS budget of each route against the sample's committed
 *   `web-manifest.baseline.json`;
 * - the modules of each production bundle, which include no development-only
 *   module;
 * - the React file both bundles import, and the bundles that keep React when
 *   the application turns that file off.
 */
const packageRoot = join(import.meta.dir, '..', '..');
const workspaceRoot = join(packageRoot, '..', '..', '..');
const sampleRoot = join(workspaceRoot, 'typescript', 'samples', '03-web');
const BASELINE_PATH = join(sampleRoot, 'web-manifest.baseline.json');
// A fixed path keeps the bundle bytes stable; under the ignored node_modules, a folder
// beside the sources would join the package's source binding while it exists.
const projectRoot = join(packageRoot, 'node_modules', '.putnami-test', 'sample-03-web');
// The same sample, configured with locales: the build keeps the locale code it runs.
const localizedRoot = join(packageRoot, 'node_modules', '.putnami-test', 'sample-03-web-localized');
const LOCALES = { locales: ['en'], defaultLocale: 'en', siteUrl: 'https://example.com' };
// The same sample, with React kept in each bundle.
const reactInBundlesRoot = join(packageRoot, 'node_modules', '.putnami-test', 'sample-03-web-react-in-bundles');

/** Growth a route may take over its baseline before the gate refuses it. */
const MAX_GROWTH_PERCENT = 5;
/** Ceiling for any single route, whatever the baseline says: 150 KiB gzipped. */
const MAX_ROUTE_BYTES = 153_600;

const REFRESH_COMMAND =
  './putnamiw build --projects @example/03-web && ' +
  'cp typescript/samples/03-web/.gen/putnami-web-manifest.json typescript/samples/03-web/web-manifest.baseline.json';

/**
 * The error barrel of `@putnami/runtime`, which client code reaches through the package's root
 * import: its sources in this workspace, or the package once installed.
 */
const RUNTIME_ERROR_BARREL = /(typescript\/framework\/runtime|@putnami\/runtime)\/src\/error\//;

/** Copy the sample into `root` and run the web build hook on it; `generate` is its generation configuration. */
async function generateSample(root: string, generate?: Record<string, unknown>): Promise<void> {
  rmSync(root, { recursive: true, force: true });
  mkdirSync(root, { recursive: true });
  for (const entry of ['src', 'package.json', 'putnami.json', 'tsconfig.json']) {
    cpSync(join(sampleRoot, entry), join(root, entry), { recursive: true });
  }
  if (generate !== undefined) {
    const config = readJson<{ options?: Record<string, unknown> }>(join(root, 'putnami.json'));
    config.options = { ...config.options, '@putnami/web:generate': generate };
    writeFileSync(join(root, 'putnami.json'), `${JSON.stringify(config, null, 2)}\n`);
  }
  const modules = join(root, 'node_modules');
  mkdirSync(join(modules, '@putnami'), { recursive: true });
  symlinkSync(packageRoot, join(modules, '@putnami', 'web'), 'junction');
  for (const name of ['application', 'runtime', 'analytics']) {
    symlinkSync(join(workspaceRoot, 'typescript', 'framework', name), join(modules, '@putnami', name), 'junction');
  }
  for (const name of ['react', 'react-dom']) {
    symlinkSync(join(packageRoot, 'node_modules', name), join(modules, name), 'junction');
  }
  const contextPath = join(root, 'context.json');
  writeFileSync(
    contextPath,
    `${JSON.stringify({
      workspaceRoot,
      projectRoot: root,
      extensionRoot: packageRoot,
      outputRoot: join(root, '.gen'),
      cacheRoot: join(root, '.cache'),
      debug: false,
      hook: 'preBuild',
      extension: '@putnami/web',
      projectName: '@example/03-web',
      mode: 'build',
    })}\n`,
  );
  const run = Bun.spawn(
    [process.execPath, 'run', join(packageRoot, 'bin', 'generate.ts'), '--putnami-context', contextPath],
    {
      cwd: root,
      stdout: 'pipe',
      stderr: 'pipe',
      timeout: 120_000,
    },
  );
  const [stdout, stderr, exitCode] = await Promise.all([
    new Response(run.stdout).text(),
    new Response(run.stderr).text(),
    run.exited,
  ]);
  if (exitCode !== 0) {
    throw new Error(`the web build hook failed on the 03-web sample:\n${stderr}${stdout}`);
  }
}

function readJson<T>(path: string): T {
  return JSON.parse(readFileSync(path, 'utf8')) as T;
}

beforeAll(async () => {
  await Promise.all([
    generateSample(projectRoot),
    generateSample(localizedRoot, { i18n: LOCALES }),
    generateSample(reactInBundlesRoot, { react: { vendorChunk: false } }),
  ]);
}, 200_000);

describe('the 03-web client-JS budget', () => {
  it('keeps every route of the sample within its committed budget', () => {
    const current = readJson<WebManifest>(join(projectRoot, '.gen', 'putnami-web-manifest.json'));
    const baseline = readJson<WebManifest>(BASELINE_PATH);
    const report = checkBudget(current, { maxGrowthPercent: MAX_GROWTH_PERCENT, maxBytes: MAX_ROUTE_BYTES }, baseline);
    if (hasBudgetViolations(report)) {
      const overCap = report.violations.some((violation) => violation.kind === 'over-budget');
      const remedy = overCap
        ? `A route reached the ${MAX_ROUTE_BYTES}-byte cap, which no baseline lifts: shrink its client JS, ` +
          'or raise MAX_ROUTE_BYTES in typescript/framework/web/test/ssr/sample-client-bundles.test.ts with the reason.'
        : `A route's client JS grew more than ${MAX_GROWTH_PERCENT} % over typescript/samples/03-web/web-manifest.baseline.json. ` +
          `Shrink it, or, when the growth is intended, refresh the baseline in this change:\n  ${REFRESH_COMMAND}`;
      throw new Error(`${formatBudgetReport(report)}\n\n${remedy}`);
    }
  });

  it('has a baseline entry for every route of the sample', () => {
    const current = readJson<WebManifest>(join(projectRoot, '.gen', 'putnami-web-manifest.json'));
    const baseline = new Set(readJson<WebManifest>(BASELINE_PATH).routes.map((route) => route.route));
    const missing = current.routes.map((route) => route.route).filter((route) => !baseline.has(route));
    if (missing.length > 0) {
      throw new Error(
        `No baseline for ${missing.join(', ')}: a new route is unbudgeted until the baseline holds it.\n  ${REFRESH_COMMAND}`,
      );
    }
  });
});

/** A module of the framework's router: its core or its React bindings. */
const ROUTER_MODULE =
  /(typescript\/framework|@putnami)\/web\/src\/(shared\/router\/router|client\/bindings\/provider)\./;

const BUNDLES = ['react', 'react-islands'];
/** The record of the React file both bundles import. */
const REACT_VENDOR = 'react-vendor';
/** React's production client, as a bundle record names it. */
const REACT_DOM_CLIENT = 'react-dom/cjs/react-dom-client.production.js';
const readBundle = (name: string, root = projectRoot) =>
  readJson<BundleModules>(join(root, '.gen', 'putnami-web-bundles', `${name}.json`));

describe('the 03-web production client bundles', () => {
  specTest(
    'record the modules each bundle includes, with no development-only module',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'dev-aids-stay-out-of-production',
      check: 'the-client-build-records-the-modules-each-bundle-includes',
    },
    () => {
      // The React file and, with React kept in them, each bundle carry React's production client:
      // the record reflects what was built.
      const bundles = [
        ...[...BUNDLES, REACT_VENDOR].map((name) => readBundle(name)),
        ...BUNDLES.map((name) => readBundle(name, reactInBundlesRoot)),
      ];
      // The hydrate bundle carries the framework's own router, and no React Router.
      expect(readBundle('react').modules.some((module) => ROUTER_MODULE.test(module))).toBe(true);
      expect(readBundle('react').modules.filter((module) => module.includes('/react-router/'))).toEqual([]);
      expect(readBundle(REACT_VENDOR).modules.some((module) => module.endsWith(REACT_DOM_CLIENT))).toBe(true);
      for (const bundle of bundles) {
        if (bundle.developmentOnly.length > 0) {
          throw new Error(
            `The ${bundle.bundle} production bundle includes development-only modules:\n  ${bundle.developmentOnly.join('\n  ')}\n` +
              'Guard each one with process.env.NODE_ENV !== "production" where it is used, so the production build drops it; ' +
              'a package whose exports name only its development build goes in DEVELOPMENT_ONLY_EXPORTS ' +
              '(src/ssr/generator/production-builds.ts).',
          );
        }
      }
    },
  );

  it('include no module of the @putnami/runtime error barrel', () => {
    // The barrel's exception classes and status table stay out of the client bundles: a client
    // module names an error status from its own table (src/client/form/status-text.ts).
    for (const bundle of BUNDLES.map((name) => readBundle(name))) {
      // The record names framework modules in the path form the pattern reads.
      expect(bundle.modules.some((module) => /(typescript\/framework|@putnami)\/web\/src\//.test(module))).toBe(true);
      const errors = bundle.modules.filter((module) => RUNTIME_ERROR_BARREL.test(module));
      if (errors.length > 0) {
        throw new Error(
          `The ${bundle.bundle} production bundle includes modules of the @putnami/runtime error barrel:\n  ${errors.join('\n  ')}\n` +
            'A client module imports @putnami/runtime: give it what it needs from a client module instead.',
        );
      }
    }
  });

  it('leave the router out of the islands bundle when no island renders a link', () => {
    // The sample's one island, a counter, renders no link, so no router component reaches the
    // islands bundle: components are created in pure expressions, with no top-level statement on them.
    const routerModules = readBundle('react-islands').modules.filter((module) => ROUTER_MODULE.test(module));
    if (routerModules.length > 0) {
      throw new Error(
        `The react-islands production bundle includes the router:\n  ${routerModules.join('\n  ')}\n` +
          'A module the islands entry reaches keeps a router component alive: create components in pure expressions ' +
          '(/* @__PURE__ */), with no top-level statement on them.',
      );
    }
  });
});

/** The locale modules of a bundle: those only a localized application runs in the browser. */
function localeModules(bundle: BundleModules): string[] {
  return bundle.modules
    .map(
      (module) =>
        /(?:typescript\/framework|@putnami)\/web\/src\/shared\/i18n\/(locale|messages|payload|route-aliases)\.ts$/.exec(
          module,
        )?.[1],
    )
    .filter((name): name is string => name !== undefined)
    .sort();
}

describe('the locale code of the 03-web client bundles', () => {
  it('stays out of both bundles of the sample, which serves no locale', () => {
    // The build hook tells each client build the application has no locale,
    // and the build drops the locale code of hydration and of links.
    expect(readBundle('react').modules.some((module) => module.endsWith('/shared/i18n/context.ts'))).toBe(true);
    for (const name of BUNDLES) expect(localeModules(readBundle(name))).toEqual([]);
  });

  it('stays in both bundles of the sample once it is configured with locales', () => {
    expect(localeModules(readBundle('react', localizedRoot))).toEqual([
      'locale',
      'messages',
      'payload',
      'route-aliases',
    ]);
    expect(localeModules(readBundle('react-islands', localizedRoot))).toEqual(['messages', 'payload']);
  });
});

/** The text of a gzipped file the build wrote under the sample's public folder. */
const publicText = (root: string, path: string) =>
  new TextDecoder().decode(Bun.gunzipSync(readFileSync(join(root, '.gen', 'public', path))));

/** The files of one folder under the sample's public folder, or none when it is missing. */
const publicFiles = (root: string, folder: string): string[] => {
  try {
    return readdirSync(join(root, '.gen', 'public', folder)).sort();
  } catch {
    return [];
  }
};

/** The entry of a bundle: `hydrate.main.<hash>.js.gz` or `islands.<hash>.js.gz`. */
const entryFile = (root: string, folder: string, base: string): string => {
  const entry = publicFiles(root, folder).find((name) => name.startsWith(`${base}.`) && name.endsWith('.js.gz'));
  if (!entry) throw new Error(`no ${base} entry under ${folder}/`);
  return `${folder}/${entry}`;
};

describe('the React file of the 03-web client bundles', () => {
  specTest(
    'holds React once, named by its bytes, and both bundles import it',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'react-file-cached-across-deploys',
      check: 'the-client-build-writes-react-into-one-file-both-bundles-import',
    },
    () => {
      const files = publicFiles(projectRoot, REACT_VENDOR);
      expect(files).toHaveLength(1);
      const [fileName] = files as [string];
      // The name is the hash of the file's bytes alone: the same React keeps its URL.
      const bytes = Bun.gunzipSync(readFileSync(join(projectRoot, '.gen', 'public', REACT_VENDOR, fileName)));
      const hash = new Bun.CryptoHasher('sha256').update(bytes).digest('hex').slice(0, 12);
      expect(fileName).toBe(`react.${hash}.js.gz`);
      const url = `/${REACT_VENDOR}/react.${hash}.js`;
      // Both entries import it, and neither bundle holds React itself.
      for (const entry of [
        entryFile(projectRoot, 'react', 'hydrate.main'),
        entryFile(projectRoot, 'react-islands', 'islands'),
      ]) {
        expect(publicText(projectRoot, entry)).toContain(JSON.stringify(url));
      }
      for (const name of BUNDLES) {
        expect(readBundle(name).modules.filter((module) => /\/react(-dom)?\/cjs\//.test(module))).toEqual([]);
      }
      // The manifest counts the file in the budget of each route that hydrates.
      const manifest = readJson<WebManifest>(join(projectRoot, '.gen', 'putnami-web-manifest.json'));
      const size = readFileSync(join(projectRoot, '.gen', 'public', REACT_VENDOR, fileName)).length;
      expect(manifest.bundles.reactVendorBytes).toBe(size);
      for (const route of manifest.routes) {
        if (route.hydration === 'full') expect(route.clientJsBytes).toBe(manifest.bundles.hydrateBytes + size);
        if (route.hydration === 'islands') expect(route.clientJsBytes).toBe(manifest.bundles.islandsBytes + size);
      }
    },
  );

  it('keeps its name when the application is built again from another folder', () => {
    // The localized build compiles other application code from another folder: the same React.
    expect(publicFiles(localizedRoot, REACT_VENDOR)).toEqual(publicFiles(projectRoot, REACT_VENDOR));
  });

  specTest(
    'stays in each bundle when the generation configuration turns it off',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'react-file-cached-across-deploys',
      check: 'vendor-chunk-false-keeps-react-in-each-bundle',
    },
    () => {
      expect(publicFiles(reactInBundlesRoot, REACT_VENDOR)).toEqual([]);
      for (const name of BUNDLES) {
        expect(readBundle(name, reactInBundlesRoot).modules.some((module) => module.endsWith(REACT_DOM_CLIENT))).toBe(
          true,
        );
      }
      expect(publicText(reactInBundlesRoot, entryFile(reactInBundlesRoot, 'react', 'hydrate.main'))).not.toContain(
        `/${REACT_VENDOR}/`,
      );
      const manifest = readJson<WebManifest>(join(reactInBundlesRoot, '.gen', 'putnami-web-manifest.json'));
      expect(manifest.bundles.reactVendorBytes).toBe(0);
    },
  );
});
