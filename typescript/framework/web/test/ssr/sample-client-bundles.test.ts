import { beforeAll, describe, expect, it } from 'bun:test';
import { cpSync, mkdirSync, readFileSync, rmSync, symlinkSync, writeFileSync } from 'node:fs';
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
 *   module.
 */
const packageRoot = join(import.meta.dir, '..', '..');
const workspaceRoot = join(packageRoot, '..', '..', '..');
const sampleRoot = join(workspaceRoot, 'typescript', 'samples', '03-web');
const BASELINE_PATH = join(sampleRoot, 'web-manifest.baseline.json');
// A fixed path keeps the bundle bytes stable; under the ignored node_modules, a folder
// beside the sources would join the package's source binding while it exists.
const projectRoot = join(packageRoot, 'node_modules', '.putnami-test', 'sample-03-web');

/** Growth a route may take over its baseline before the gate refuses it. */
const MAX_GROWTH_PERCENT = 5;
/** Ceiling for any single route, whatever the baseline says: 150 KiB gzipped. */
const MAX_ROUTE_BYTES = 153_600;

const REFRESH_COMMAND =
  './putnamiw build --projects @example/03-web && ' +
  'cp typescript/samples/03-web/.gen/putnami-web-manifest.json typescript/samples/03-web/web-manifest.baseline.json';

/**
 * Development builds the bundles still include, each named with why it stays.
 *
 * React Router's exports select `dist/development` under every condition, so
 * its development warnings (`ENABLE_DEV_WARNINGS`) ship to the browser. Its
 * `dist/production` is about the same size (an A/B on this sample's hydrate
 * entry differed by 22 gzipped bytes); choosing it needs the client build to
 * resolve React Router itself, a change of its own.
 */
const KNOWN_DEVELOPMENT_BUILDS = [/\/react-router\/dist\/development\//];

/**
 * The error barrel of `@putnami/runtime`, which client code reaches through the package's root
 * import: its sources in this workspace, or the package once installed.
 */
const RUNTIME_ERROR_BARREL = /(typescript\/framework\/runtime|@putnami\/runtime)\/src\/error\//;

function generateSample(): void {
  rmSync(projectRoot, { recursive: true, force: true });
  mkdirSync(projectRoot, { recursive: true });
  for (const entry of ['src', 'package.json', 'putnami.json', 'tsconfig.json']) {
    cpSync(join(sampleRoot, entry), join(projectRoot, entry), { recursive: true });
  }
  const modules = join(projectRoot, 'node_modules');
  mkdirSync(join(modules, '@putnami'), { recursive: true });
  symlinkSync(packageRoot, join(modules, '@putnami', 'web'), 'junction');
  for (const name of ['application', 'runtime', 'analytics']) {
    symlinkSync(join(workspaceRoot, 'typescript', 'framework', name), join(modules, '@putnami', name), 'junction');
  }
  for (const name of ['react', 'react-dom']) {
    symlinkSync(join(packageRoot, 'node_modules', name), join(modules, name), 'junction');
  }
  const contextPath = join(projectRoot, 'context.json');
  writeFileSync(
    contextPath,
    `${JSON.stringify({
      workspaceRoot,
      projectRoot,
      extensionRoot: packageRoot,
      outputRoot: join(projectRoot, '.gen'),
      cacheRoot: join(projectRoot, '.cache'),
      debug: false,
      hook: 'preBuild',
      extension: '@putnami/web',
      projectName: '@example/03-web',
      mode: 'build',
    })}\n`,
  );
  const run = Bun.spawnSync(
    [process.execPath, 'run', join(packageRoot, 'bin', 'generate.ts'), '--putnami-context', contextPath],
    {
      cwd: projectRoot,
      stdout: 'pipe',
      stderr: 'pipe',
      timeout: 120_000,
    },
  );
  if (run.exitCode !== 0) {
    throw new Error(
      `the web build hook failed on the 03-web sample:\n${run.stderr.toString()}${run.stdout.toString()}`,
    );
  }
}

function readJson<T>(path: string): T {
  return JSON.parse(readFileSync(path, 'utf8')) as T;
}

beforeAll(() => {
  generateSample();
}, 150_000);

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

describe('the 03-web production client bundles', () => {
  const BUNDLES = ['react', 'react-islands'];
  const readBundle = (name: string) =>
    readJson<BundleModules>(join(projectRoot, '.gen', 'putnami-web-bundles', `${name}.json`));

  specTest(
    'record the modules each bundle includes, with no development-only module',
    {
      feature: 'typescript/web-application-delivery',
      requirement: 'dev-aids-stay-out-of-production',
      check: 'the-client-build-records-the-modules-each-bundle-includes',
    },
    () => {
      const bundles = BUNDLES.map(readBundle);
      for (const known of KNOWN_DEVELOPMENT_BUILDS) {
        if (!bundles.some((bundle) => bundle.developmentOnly.some((module) => known.test(module)))) {
          throw new Error(`${known} no longer matches a module of any bundle: remove it from the exceptions.`);
        }
      }
      for (const bundle of bundles) {
        // React's production client is in the bundle: the record reflects what was built.
        expect(bundle.modules.some((module) => module.endsWith('react-dom/cjs/react-dom-client.production.js'))).toBe(
          true,
        );
        const leaked = bundle.developmentOnly.filter(
          (module) => !KNOWN_DEVELOPMENT_BUILDS.some((known) => known.test(module)),
        );
        if (leaked.length > 0) {
          throw new Error(
            `The ${bundle.bundle} production bundle includes development-only modules:\n  ${leaked.join('\n  ')}\n` +
              'Guard each one with process.env.NODE_ENV !== "production" where it is used, so the production build drops it.',
          );
        }
      }
    },
  );

  it('include no module of the @putnami/runtime error barrel', () => {
    // The barrel's exception classes and status table stay out of the client bundles: a client
    // module names an error status from its own table (src/client/form/status-text.ts).
    for (const bundle of BUNDLES.map(readBundle)) {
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

  it('leave React Router out of the islands bundle when no island renders a link', () => {
    // The sample's one island, a counter, renders no link, so no router component reaches the
    // islands bundle: components are created in pure expressions, with no top-level statement on them.
    const routerModules = readBundle('react-islands').modules.filter((module) => module.includes('/react-router/'));
    if (routerModules.length > 0) {
      throw new Error(
        `The react-islands production bundle includes React Router:\n  ${routerModules.join('\n  ')}\n` +
          'A module the islands entry reaches keeps a router component alive: create components in pure expressions ' +
          '(/* @__PURE__ */), with no top-level statement on them.',
      );
    }
  });
});
