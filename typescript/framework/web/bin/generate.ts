#!/usr/bin/env bun
/**
 * @putnami/web:generate CLI command
 *
 * Standalone command for generating React client bundles and SSR routes.
 * Designed to be invoked as a subprocess with JSONL output.
 *
 * Usage:
 *   bunx @putnami/web:generate --putnami-context <path> --output jsonl
 */

import { Glob, write } from 'bun';
import { statSync } from 'node:fs';
import { basename } from 'node:path';
import { PutnamiConfig, warnMistakes } from '@putnami/application';
import { completeHttpRoutesEvaluation, writeHttpRoutesFragment } from '@putnami/application/http-routes';
import { useConfig } from '@putnami/runtime';
import {
  fileExists,
  getDirectoryName,
  joinPath,
  joinPosixPath,
  readPackageJson,
  readProjectConfigFile,
  relativePath,
  scanRootGenDir,
} from '@putnami/utils';
import {
  emitArtifact,
  emitLog,
  emitProgress,
  type HookContext,
  type HookResult,
  runHookCommand,
  standardHookModel,
} from '@putnami/utils/hooks';
import { islandIdFromFile } from '../src/client/island/island-types';
import { buildReactVendor, type CompilationResult, type ReactVendorBuild } from '../src/ssr/generator/build';
import { warnClientEnvReads } from '../src/ssr/generator/client-env-reads';
import { detectIslandStrategy, IslandClientGenerator } from '../src/ssr/generator/island.generator';
import { ReactClientGenerator } from '../src/ssr/generator/react-client.generator';
import { ReactApplicationGenerator } from '../src/ssr/generator/react-ssr.generator';
import {
  detectRouteLoaderInject,
  detectStaticConfig,
  prerenderStaticRoutes,
  type LayoutLoaderCandidate,
  type StaticRouteSpec,
} from '../src/ssr/generator/static-prerender';
import {
  buildManifest,
  formatManifestTable,
  type ManifestIsland,
  type ManifestRoute,
  serializeManifest,
} from '../src/ssr/manifest';
import {
  excludedRedirectRows,
  formatDiagnostic,
  type I18nBuild,
  localizeRows,
  resolveI18nBuild,
  translatedPathErrors,
  translatedRedirectRows,
} from '../src/ssr/i18n/build';
import { buildSitemap, SITEMAP_FILE } from '../src/ssr/i18n/sitemap';
import type { ReactApplication } from '../src/ssr/react-application';
import {
  buildWebAssetHttpRoutes,
  buildWebPageHttpRoutes,
  buildWebSitemapHttpRoutes,
  type WebPageRouteFact,
} from '../src/ssr/http-routes';
import { readPageProves } from '../src/ssr/page-proves';
import { PutnamiReactConfig } from '../src/ssr/react-ssr.config';
import {
  applyRoutePrefix,
  asRoute,
  folderIndexRoute,
  optionalCatchAllIndexes,
  outermostFirst,
} from '../src/ssr/react-ssr.utils';
import { CACHED_TASK_ENV, outsidePagesError, outsidePagesFolders, webResolutionError } from '../src/ssr/outside-pages';
import { assertPageExport, misnamedReactRouteFiles } from '../src/ssr/page-mistakes';
import { resolvePagesFolder, resolveScanRoots } from '../src/ssr/scan-roots.utils';
import { toStaticMeta } from '../src/ssr/static';
import { proveStaticRouteSafety } from '../src/ssr/static-di';
import { resolveGenerationConfig } from './generate-config';
import { readPublicSettings, writePublicSettingsModule } from '../src/ssr/generator/public-settings';

const generateModel = standardHookModel.extend({
  name: 'generate',
  description: 'Generate React client bundles and SSR routes',
});

/**
 * Run the React generation process.
 *
 * Every successful return reports a complete route evaluation, including a
 * project without a React app directory or route files, which contributes no
 * routes and writes no fragment.
 */
async function runGenerate(_options: unknown, context: HookContext): Promise<HookResult> {
  const { projectRoot } = context;

  if (context.debug) {
    emitLog('debug', `Working directory: ${projectRoot}`);
  }

  const projectConfig = readProjectConfigFile(projectRoot);
  const configuredPutnamiBlock = projectConfig?.options?.['@putnami/web:generate'];
  const projectJson = readPackageJson(joinPath(projectRoot, 'package.json')) as
    | { name?: string; putnami?: unknown }
    | undefined;
  const legacyPutnamiBlock = projectJson?.putnami;
  // Resolve and validate before route discovery or any artifact write. Project
  // configuration is explicit; only package.json retains the legacy flat
  // React shape.
  const generationConfig = resolveGenerationConfig(legacyPutnamiBlock, configuredPutnamiBlock);
  for (const warning of generationConfig.warnings) emitLog('warn', warning);
  // The client build and the server read the same putnami: settings, so the
  // pages, the scripts and the manifest land in the folder the server serves.
  const putnami = useConfig(PutnamiConfig);
  const reactConf = useConfig(PutnamiReactConfig, {
    confInit: generationConfig.react,
  });
  const config = { ...putnami, ...reactConf };
  const i18n = await resolveI18n(projectRoot, configuredPutnamiBlock, context);
  const scanRoots = resolveScanRoots(projectRoot, config);
  if (scanRoots.length === 0) {
    emitLog('info', 'No React app directory found, skipping generation');
    return { exports: {}, assets: {}, data: { httpRoutes: completeHttpRoutesEvaluation() } };
  }

  // A pages folder outside the project is read by no input the extension
  // declares. Under a cached task of the CLI the project declares it, or a
  // cache hit would replay a stale result and a dev server would not rebuild
  // on an edit there; a run without the CLI keys and watches nothing.
  const outsideFolders = outsidePagesFolders(
    projectRoot,
    scanRoots.map((root) => root.scanPath),
  );
  if (outsideFolders.length > 0 && context.mode !== 'config-extract') {
    const keyed = process.env[CACHED_TASK_ENV] === 'true';
    const outsideError =
      (keyed ? outsidePagesError(context.workspaceRoot, projectRoot, outsideFolders, projectConfig) : undefined) ??
      webResolutionError(projectRoot, outsideFolders);
    if (outsideError) throw new Error(outsideError);
  }

  const outputScanPath = resolvePagesFolder(projectRoot, config.scanPath);
  const outputRelatifScanDir = relativePath(projectRoot, outputScanPath);

  // The folder ReactPlugin loads the route module from: under .gen/ at the
  // pages folder's path, or under .gen/@external/ for a folder outside the project.
  const genScanDirAbsolute = scanRootGenDir(projectRoot, outputScanPath);
  const resolvedGenScanDir = genScanDirAbsolute;

  const reactApplicationPath = joinPath(genScanDirAbsolute, '.react-application.gen.tsx');
  const reactClientPath = joinPath(genScanDirAbsolute, '.react-client.gen.tsx');
  const islandsEntryPath = joinPath(genScanDirAbsolute, '.react-islands.gen.ts');

  const appGenerator = new ReactApplicationGenerator(reactApplicationPath, outputRelatifScanDir, outputScanPath);
  // Under putnami-dev, Bun's dev server serves a development entry with hot
  // updates: generation writes that entry and builds no production client.
  // Only a serve-mode request asks for it; a build always ships the client.
  const devClient = context.mode === 'serve' && context.devClient === true;
  const clientGenerator = new ReactClientGenerator(reactClientPath, outputRelatifScanDir, outputScanPath, devClient);
  if (devClient && !clientGenerator.refreshRuntime) {
    emitLog(
      'warn',
      'react-refresh does not resolve from the project: an edited page or layout reloads the page instead of keeping its state. Add react-refresh to its devDependencies.',
    );
  }
  const islandGenerator = new IslandClientGenerator(islandsEntryPath, outputRelatifScanDir);
  if (i18n) appGenerator.setI18n({ settings: i18n.settings, messages: i18n.messages });
  // A client bundle of an application without locales drops the locale code it never runs.
  clientGenerator.localized = Boolean(i18n);
  islandGenerator.localized = Boolean(i18n);
  // The public settings: the client bundles inline them, and the module the server and the
  // development client import first sets them in process.env.
  const publicSettings = readPublicSettings(projectRoot, config.public, generationConfig.react.public);
  // The pages this step loads, to check them and to prerender them, read the values the client reads.
  Object.assign(process.env, publicSettings);
  clientGenerator.publicSettings = publicSettings;
  islandGenerator.publicSettings = publicSettings;
  emitArtifact('write', relativePath(projectRoot, writePublicSettingsModule(genScanDirAbsolute, publicSettings)));

  // Scan for React files
  const layouts: string[] = [];
  const pages: string[] = [];
  const errors: string[] = [];
  const notFounds: string[] = [];
  const staticSpecs: StaticRouteSpec[] = [];
  // Mutable manifest rows, keyed by route so the prerender pass can refine
  // each static route's hydration mode after rendering.
  type ManifestRow = Pick<ManifestRoute, 'route' | 'mode' | 'hydration' | 'revalidate' | 'diProvenStatic'>;
  const manifestRoutes = new Map<string, ManifestRow>();
  const manifestIslands: ManifestIsland[] = [];
  const httpPageRoutes: WebPageRouteFact[] = [];
  const layoutRoutes: string[] = [];

  emitProgress('Scanning for React components', 10, 'scan');

  // Every scan root registers its layouts before any root registers a page,
  // an error or a not-found page, so each of those attaches to its layout and
  // reads its middleware whatever the order of the scan roots.
  const roots = scanRoots.map((root) => ({
    root,
    options: {
      routePrefix: root.routePrefix,
      scannedDir: root.scanPath,
      relativeGenDir: relativePath(resolvedGenScanDir, root.scanPath),
    },
    layoutLoaders: [] as LayoutLoaderCandidate[],
  }));

  // A misnamed route file is a hint, never a failure: warned once per generation.
  const misnamedRoutes = misnamedReactRouteFiles(roots.map(({ root }) => root.scanPath));
  // A build forwards a hook log's level and message only: the message carries the fix and the page.
  if (misnamedRoutes) warnMistakes([misnamedRoutes]);

  for (const { root, options, layoutLoaders } of roots) {
    emitLog(
      'info',
      `Scanning React files in ${root.relativePath}${root.routePrefix ? ` (prefix ${root.routePrefix})` : ''}`,
    );

    for (const f of new Glob('**/layout.tsx').scanSync(root.scanPath)) {
      layouts.push(joinPath(root.relativePath, f));
      layoutRoutes.push(applyRoutePrefix(asRoute(f), root.routePrefix));
      appGenerator.addLayout(f, options);
      clientGenerator.addLayout(f, options);
      const loaderPath = joinPath(root.scanPath, getDirectoryName(f), 'layout.loader.ts');
      if (fileExists(loaderPath)) {
        layoutLoaders.push({ route: applyRoutePrefix(asRoute(f), root.routePrefix), absPath: loaderPath });
      }
    }
  }

  // An optional catch-all renders its folder's URL too, as its index page, unless a page of
  // any scan root answers that URL.
  const scannedPages = roots.map((entry) => ({
    ...entry,
    pageFiles: [...new Glob('**/page.tsx').scanSync(entry.root.scanPath)],
  }));
  const folderIndexes = new Set(
    optionalCatchAllIndexes(
      scannedPages.flatMap(({ root, pageFiles }) =>
        pageFiles.map((file) => ({ file, route: applyRoutePrefix(asRoute(file), root.routePrefix), root })),
      ),
    ).map(({ file, root }) => joinPath(root.scanPath, file)),
  );
  for (const { root, options, layoutLoaders, pageFiles } of scannedPages) {
    for (const f of pageFiles) {
      pages.push(joinPath(root.relativePath, f));
      await assertPageExport(joinPath(root.scanPath, f), joinPath(root.relativePath, f));
      // Detect `.static()` so the route is registered as SSG/ISR and pre-rendered.
      const staticConfig = await detectStaticConfig(joinPath(root.scanPath, f));
      const staticMeta = staticConfig ? toStaticMeta(staticConfig) : undefined;
      appGenerator.addPage(f, { ...options, staticMeta });
      clientGenerator.addPage(f, options);
      const folderIndex = folderIndexes.has(joinPath(root.scanPath, f));
      if (folderIndex) {
        appGenerator.addPage(f, { ...options, staticMeta, folderIndex: true });
        clientGenerator.addPage(f, { ...options, folderIndex: true });
      }
      const route = applyRoutePrefix(asRoute(f), root.routePrefix);
      const evidencePath = joinPath(root.relativePath, f);
      // A malformed `proves` export fails the build before any artifact is written.
      const proves = await readPageProves(joinPath(root.scanPath, f), evidencePath);
      const fact = {
        evidencePath,
        hasAction: fileExists(joinPath(root.scanPath, getDirectoryName(f), 'action.ts')),
        ...(proves ? { proves } : {}),
      };
      // A static page's pre-rendered paths list its folder's URL; a locale whose paths list none
      // lists it beside its catch-all template (see buildWebPageHttpRoutes).
      httpPageRoutes.push({ route, ...fact, ...(folderIndex && staticConfig ? { folderIndex: true } : {}) });
      if (folderIndex && !staticConfig) httpPageRoutes.push({ route: folderIndexRoute(route), ...fact });
      if (staticConfig) {
        staticSpecs.push({ route, staticConfig });
        // DI-graph static-safety proof. The web build subprocess has no
        // application DI registry, so the proof is bounded to the route/layout
        // loader roots visible from this route. Routes with DI roots or dynamic
        // tag/filter selectors fall back to the runtime guard (hybrid).
        const injectMeta = await detectRouteLoaderInject(
          route,
          joinPath(root.scanPath, getDirectoryName(f), 'loader.ts'),
          layoutLoaders,
        );
        const proof = proveStaticRouteSafety(
          { route, roots: injectMeta.tokens, dynamicRoots: injectMeta.dynamic },
          () => undefined,
        );
        // Hydration starts at `none`; the prerender pass upgrades to `islands`
        // for static pages that emit island markers.
        manifestRoutes.set(route, {
          route,
          mode: staticConfig.mode,
          hydration: 'none',
          diProvenStatic: proof.diProven,
          ...(staticConfig.revalidate ? { revalidate: staticConfig.revalidate } : {}),
        });
      } else {
        manifestRoutes.set(route, { route, mode: 'ssr', hydration: 'full' });
      }
      const row = manifestRoutes.get(route);
      if (folderIndex && row) manifestRoutes.set(folderIndexRoute(route), { ...row, route: folderIndexRoute(route) });
    }
  }

  for (const { root, options } of roots) {
    for (const f of new Glob('**/error.tsx').scanSync(root.scanPath)) {
      errors.push(joinPath(root.relativePath, f));
      appGenerator.addError(f, options);
      clientGenerator.addError(f, options);
    }
    // The outermost not-found page registers first: of two whose catch-alls
    // answer the same URLs, the first answers them, whatever the scan order.
    for (const f of outermostFirst(new Glob('**/not-found.tsx').scanSync(root.scanPath))) {
      notFounds.push(joinPath(root.relativePath, f));
      appGenerator.addNotFound(f, options);
      clientGenerator.addNotFound(f, options);
    }
    for (const f of new Glob('**/*.island.tsx').scanSync(root.scanPath)) {
      const id = islandIdFromFile(joinPath(root.routePrefix ?? '', f));
      appGenerator.addIsland(f, id, options);
      islandGenerator.add(f, id, options.relativeGenDir);
      manifestIslands.push({ id, strategy: await detectIslandStrategy(joinPath(root.scanPath, f)) });
    }
  }

  emitLog(
    'info',
    `Found ${layouts.length} layouts, ${pages.length} pages, ${errors.length} errors, ${notFounds.length} not-founds`,
  );

  if (i18n) {
    const pathErrors = translatedPathErrors(
      i18n.settings,
      httpPageRoutes.map((page) => page.route),
      layoutRoutes,
    );
    if (pathErrors.length > 0) {
      throw new Error(`${pathErrors.length} translated path error(s):\n${pathErrors.join('\n')}`);
    }
  }

  if (pages.length === 0 && layouts.length === 0) {
    emitLog('info', 'No React components found, skipping generation');
    return { exports: {}, assets: {}, data: { httpRoutes: completeHttpRoutesEvaluation() } };
  }

  emitProgress('Writing client generator', 30, 'generate');
  // Routes load their stylesheets on client navigation only when the application has CSS, so an
  // application without any ships the client JavaScript it shipped before.
  clientGenerator.routeStylesheets = hasStylesheetSources(
    projectRoot,
    scanRoots.map((root) => root.scanPath),
  );
  clientGenerator.write();
  emitArtifact('write', relativePath(projectRoot, reactClientPath));

  // React builds into one file of its own, which both bundles import, unless the application keeps
  // it in each bundle. Under putnami-dev the development entry imports React itself.
  let reactVendor: ReactVendorBuild | undefined;
  if (config.vendorChunk && !devClient) {
    emitProgress('Building the React file', 45, 'build');
    reactVendor = await buildReactVendor();
    emitArtifact('write', reactVendor.script.path, `Built the React file: ${reactVendor.script.path}`);
    clientGenerator.reactVendor = reactVendor.vendor;
    islandGenerator.reactVendor = reactVendor.vendor;
  }

  emitProgress('Building client bundles', 50, 'build');
  let clientBundle = await clientGenerator.build();
  const bundleHasCss = clientBundle.assets.some((asset) => asset.route.endsWith('.css'));
  if (clientGenerator.routeStylesheets !== bundleHasCss) {
    // The source scan guessed wrong: CSS only a package imports, or a stylesheet no module
    // imports. Build again, so the loader ships exactly when the bundle has CSS.
    clientGenerator.routeStylesheets = bundleHasCss;
    clientGenerator.write();
    clientBundle = await clientGenerator.build();
  }
  // Under putnami-dev the bundle still gives the stylesheets and CSS Module names the
  // server links and adopts; Bun's dev server serves the scripts.
  const addClientScripts: CompilationResult[] = devClient ? [] : clientBundle.scripts;
  for (const asset of clientBundle.assets) {
    emitArtifact('write', asset.path, `Built stylesheet asset: ${asset.path}`);
  }
  clientGenerator.writeDevStylesheets(clientBundle.styles);
  warnClientEnvReads(clientBundle.envReads, new Set(Object.keys(publicSettings)));

  for (const script of addClientScripts) {
    emitArtifact('write', script.path, `Built ${script.isEntry ? 'entry' : 'chunk'}: ${script.path}`);
  }

  // Build the islands hydration bundle (one entry + per-island chunks).
  let islandScripts: CompilationResult[] = [];
  if (islandGenerator.count > 0) {
    emitProgress('Building island bundles', 70, 'islands');
    emitLog('info', `Found ${islandGenerator.count} island(s)`);
    islandGenerator.write();
    islandScripts = await islandGenerator.build();
    for (const script of islandScripts) {
      emitArtifact('write', script.path, `Built island ${script.isEntry ? 'entry' : 'chunk'}: ${script.path}`);
    }
  }

  emitProgress('Writing SSR generator', 80, 'generate');
  appGenerator.addClientScripts(addClientScripts);
  // A page preloads the modules its hydration loads, which only a production bundle serves.
  if (!devClient) {
    appGenerator.addRouteScripts(
      clientGenerator.routeScriptMap(clientBundle.modules.byModule),
      clientBundle.modules.entry,
    );
  }
  if (reactVendor) appGenerator.addReactVendorScript(reactVendor.script);
  appGenerator.addStylesheets(
    clientBundle.assets,
    clientGenerator.routeStylesheetMap(clientBundle.styles.byModule),
    clientBundle.styles,
  );
  if (islandScripts.length > 0) {
    appGenerator.addIslandScripts(islandScripts);
  }
  appGenerator.write();
  emitArtifact('write', relativePath(projectRoot, reactApplicationPath));

  // Pre-render static routes (SSG/ISR) to zero-JS HTML.
  const prerenderedPaths = new Map<string, string[]>();
  if (staticSpecs.length > 0) {
    emitProgress('Pre-rendering static routes', 90, 'prerender');
    const staticDir = joinPath(projectRoot, '.gen', config.publicFolder, 'static');
    try {
      const appModule = (await import(reactApplicationPath)) as { default: ReactApplication };
      const prerendered = await prerenderStaticRoutes(appModule.default, staticSpecs, staticDir, (msg) =>
        emitLog('info', msg),
      );
      for (const p of prerendered) {
        prerenderedPaths.set(p.route, [...(prerenderedPaths.get(p.route) ?? []), p.pathname]);
        emitArtifact(
          'write',
          joinPath(config.publicFolder, 'static', p.file),
          `Pre-rendered ${p.pathname} (${p.mode})`,
        );
        // A static route that emitted island markers hydrates as `islands`.
        if (p.hasIslands) {
          const row = manifestRoutes.get(p.route);
          if (row) row.hydration = 'islands';
        }
        if (p.route.includes('*')) {
          for (const fact of httpPageRoutes) {
            if (fact.route !== p.route) continue;
            if (!fact.expandedPaths) fact.expandedPaths = [];
            fact.expandedPaths.push(p.pathname);
          }
        }
      }
      emitLog('info', `Pre-rendered ${prerendered.length} static page(s)`);
    } catch (error) {
      // Determinism violations and other fatal pre-render errors fail the build.
      emitLog('error', `Static pre-render failed: ${error instanceof Error ? error.message : String(error)}`);
      throw error;
    }
  }

  // A localized application's sitemap lists every page URL with its alternates.
  if (i18n) {
    const sitemapPath = joinPath(projectRoot, '.gen', config.publicFolder, SITEMAP_FILE);
    const pagesForSitemap = httpPageRoutes.map((page) => ({
      route: page.route,
      prerendered: prerenderedPaths.get(page.route) ?? [],
    }));
    await write(sitemapPath, buildSitemap(i18n.settings, pagesForSitemap));
    emitArtifact('write', relativePath(projectRoot, sitemapPath));
  }

  // Emit the per-route determinism manifest (route · mode · hydration · JS budget).
  const sumGzBytes = (scripts: CompilationResult[]): number =>
    scripts.reduce((total, s) => {
      try {
        return total + statSync(joinPath(projectRoot, '.gen', config.publicFolder, s.path)).size;
      } catch {
        return total;
      }
    }, 0);

  const manifest = buildManifest({
    routes: localizeRows(i18n?.settings, [...manifestRoutes.values()]),
    islands: manifestIslands,
    hydrateBytes: sumGzBytes(addClientScripts),
    islandsBytes: sumGzBytes(islandScripts),
    reactVendorBytes: reactVendor ? sumGzBytes([reactVendor.script]) : 0,
  });
  const manifestPath = joinPath(projectRoot, '.gen', 'putnami-web-manifest.json');
  await write(manifestPath, serializeManifest(manifest));
  emitArtifact('write', relativePath(projectRoot, manifestPath));
  emitLog('info', `Web rendering manifest (${manifest.totals.routes} routes):\n${formatManifestTable(manifest)}`);

  // Collect assets
  const assets: Record<string, string> = {};
  const vendorScripts = reactVendor ? [reactVendor.script] : [];
  for (const script of [...vendorScripts, ...addClientScripts, ...clientBundle.assets, ...islandScripts]) {
    const absolutePath = joinPath(projectRoot, '.gen', config.publicFolder, script.path);
    // An asset name is a forward-slash path on every platform.
    const assetKey = joinPosixPath(config.publicFolder, script.path);
    assets[assetKey] = absolutePath;
  }

  const projectName =
    context.projectName ||
    (projectConfig as { name?: string } | undefined)?.name ||
    projectJson?.name ||
    basename(projectRoot);
  const httpRoutesFragment = writeHttpRoutesFragment(projectRoot, 'web', projectName, [
    ...buildWebPageHttpRoutes([
      ...localizeRows(i18n?.settings, httpPageRoutes),
      ...excludedRedirectRows(i18n?.settings, httpPageRoutes),
      ...translatedRedirectRows(i18n?.settings, httpPageRoutes),
    ]),
    ...(i18n ? buildWebSitemapHttpRoutes(config.publicFolder) : []),
    ...buildWebAssetHttpRoutes(
      config.publicFolder,
      [...vendorScripts, ...addClientScripts, ...clientBundle.assets, ...islandScripts].map((script) => script.route),
    ),
  ]);
  emitArtifact('write', relativePath(projectRoot, httpRoutesFragment));

  emitProgress('Generation complete', 100, 'done');

  return {
    exports: {
      'react-loader': reactApplicationPath,
      'react-client-loader': reactClientPath,
    },
    assets,
    data: { httpRoutes: completeHttpRoutesEvaluation() },
  };
}

/**
 * Whether the project's sources hold a stylesheet: a `.css` file under `src/` or a scan root,
 * outside `node_modules` and `.gen`.
 */
function hasStylesheetSources(projectRoot: string, scanPaths: string[]): boolean {
  const dirs = new Set([joinPath(projectRoot, 'src'), ...scanPaths]);
  for (const dir of dirs) {
    if (!fileExists(dir)) continue;
    for (const f of new Glob('**/*.css').scanSync(dir)) {
      if (!/(^|[\\/])(node_modules|\.gen)[\\/]/.test(f)) return true;
    }
  }
  return false;
}

/**
 * Read and check the project's localization before anything is written. An
 * error in a catalog or a message fails generation; so does a missing
 * translation when the build is a production one. Everything else is logged.
 */
async function resolveI18n(
  projectRoot: string,
  configuredPutnamiBlock: unknown,
  context: HookContext,
): Promise<I18nBuild | undefined> {
  const raw = (configuredPutnamiBlock as { i18n?: unknown } | undefined)?.i18n;
  if (raw === undefined) return undefined;
  const i18n = await resolveI18nBuild(projectRoot, raw, context.mode === 'build');
  const errors = i18n.diagnostics.filter((d) => d.level === 'error');
  for (const warning of i18n.diagnostics.filter((d) => d.level === 'warning')) {
    emitLog('warn', formatDiagnostic(warning));
  }
  const untranslated = i18n.diagnostics.filter((d) => d.code === 'missing' || d.code === 'stale').length;
  if (errors.length > 0) {
    const next = untranslated > 0 ? '\nRun `putnami i18n translate` to draft the missing translations.' : '';
    throw new Error(`${errors.length} localization error(s):\n${errors.map(formatDiagnostic).join('\n')}${next}`);
  }
  if (untranslated > 0) {
    emitLog('warn', `${untranslated} message(s) to translate; run \`putnami i18n translate\` to draft them`);
  }
  const stale = i18n.catalogs.filter((c) => c.outOfSync).map((c) => c.locale);
  if (stale.length > 0) {
    emitLog('info', `Catalogs out of sync with the messages (${stale.join(', ')}); run \`putnami i18n sync\``);
  }
  return i18n;
}

// Only run when executed directly, not when imported
if (import.meta.main) {
  runHookCommand({
    model: generateModel,
    extension: '@putnami/web',
    hook: 'preBuild',
    version: '0.0.3',
    run: runGenerate,
  });
}
