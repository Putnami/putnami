#!/usr/bin/env bun
/**
 * @putnami/application:generate CLI command
 *
 * Standalone command for running the Application build phase.
 * Designed to be invoked as a subprocess with JSONL output.
 *
 * Usage:
 *   bunx @putnami/application:generate --putnami-context <path> --output jsonl
 */

import { copyFileSync, mkdirSync, readdirSync, statSync } from 'node:fs';
import { basename, isAbsolute, resolve as resolvePath } from 'node:path';
import {
  collectBundleContributions,
  emitMigrationBundle,
  emitInfraRequirements as emitMigrationInfraRequirements,
  isMigrationContributor,
  type MigrationBundleContributor,
  type MigrationSource,
} from '@putnami/migration';
import { emitInfraRequirements } from '@putnami/runtime';
import {
  fileExists,
  getDirectoryName,
  getWorkspaceRoot,
  joinPath,
  readPackageJson,
  readProjectConfigFile,
  relativePath,
  toPosixPath,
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
import { checkingSchemaFields } from '../src/api/route/schema-mistakes';
import { warnMistakes } from '../src/api/route-file-mistakes';
import type { Module } from '../src/application/module';
import { requiredWorkspaceModules } from '../src/application/required-modules';
import { completeHttpRoutesEvaluation, writeHttpRoutesFragment } from '../src/http-routes/generation';
import { activateBuildTimeConfig } from './_activate-config';
import {
  type EntryPointFailure,
  findApplication,
  formatEntryPointFailures,
  type ModuleFactoryFailure,
} from './_find-application';

const generateModel = standardHookModel.extend({
  name: 'generate',
  description: 'Run the Application build phase to generate code and assets',
});

type BuildAssetCopy = {
  from: string;
  to: string;
};

/**
 * Copy the assets declared in putnami.json `options.generate.assets`. The older
 * keys (`options["@putnami/application:generate"].assets`, package.json
 * `putnami.application.assets` / `putnami.build.assets`) are read after it, for
 * workspaces that still declare them; no owned project writes them.
 */
function copyPackageAssets(projectPath: string): Record<string, string> {
  const projectConfig = readProjectConfigFile(projectPath);
  const declared = projectConfig?.options?.['generate']?.['assets'];
  const optionAssets =
    declared === undefined
      ? optionalAssetList(projectConfig?.options?.['@putnami/application:generate']?.['assets'])
      : parseGenerateAssets(declared, projectPath);

  const projectJson = readPackageJson(joinPath(projectPath, 'package.json')) as
    | {
        putnami?: {
          build?: { assets?: BuildAssetCopy[] };
          application?: { assets?: BuildAssetCopy[] };
        };
      }
    | undefined;
  const legacyAssets = projectJson?.putnami?.application?.assets || projectJson?.putnami?.build?.assets;
  const configAssets = optionAssets || legacyAssets;
  // The option is bounded as the CLI's copy bounds it; the older keys keep their reading.
  const bounded = declared !== undefined;

  if (!Array.isArray(configAssets) || configAssets.length === 0) {
    return {};
  }

  const generatedRoot = joinPath(projectPath, '.gen');
  const assets: Record<string, string> = {};

  for (const entry of configAssets) {
    if (!entry?.from || !entry?.to) {
      continue;
    }
    const fromSpec = entry.from;
    const toSpec = entry.to.replace(/^\/+/, '');
    const sourceRoot = fromSpec.startsWith('/') ? getWorkspaceRoot() : projectPath;
    const sourcePath = joinPath(sourceRoot, fromSpec.replace(/^\/+/, ''));
    if (bounded) assertGenerateAssetBounds(entry, sourcePath, joinPath(generatedRoot, toSpec), generatedRoot);

    if (!fileExists(sourcePath)) {
      emitLog('warn', `skip asset copy (missing): ${sourcePath}`);
      continue;
    }

    const stat = statSync(sourcePath);
    if (stat.isDirectory()) {
      copyDirToGenerated(sourcePath, sourcePath, generatedRoot, toSpec, assets);
    } else {
      const destRelative = toSpec.endsWith('/') ? joinPath(toSpec, basename(sourcePath)) : toSpec;
      const destPath = joinPath(generatedRoot, destRelative);
      mkdirSync(getDirectoryName(destPath), { recursive: true });
      copyFileSync(sourcePath, destPath);
      assets[toPosixPath(destRelative)] = destPath;
    }
  }

  return assets;
}

/** The shape `options.generate.assets` takes, as the error of a value of another shape names it. */
export const GENERATE_ASSETS_SHAPE =
  'an array of {"from": "<file or folder; a leading / starts at the workspace root, otherwise at the project>", ' +
  '"to": "<path under .gen/, such as public/styles.css>"} objects';

/**
 * Reads `options.generate.assets`: a value that is not an array of objects
 * whose `from` and `to` are non-empty strings, and nothing else, fails
 * generate with the expected shape, as the CLI's copy does. A copy that
 * silently does nothing is found only once a file 404s in production.
 */
export function parseGenerateAssets(value: unknown, projectPath: string): BuildAssetCopy[] {
  const invalid = (detail: string) =>
    new Error(
      `${joinPath(projectPath, 'putnami.json')}: options.generate.assets ${detail}; it takes ${GENERATE_ASSETS_SHAPE}`,
    );
  if (!Array.isArray(value)) throw invalid('is not an array');
  return value.map((entry: unknown, index) => {
    if (typeof entry !== 'object' || entry === null || Array.isArray(entry)) {
      throw invalid(`entry ${index} is not an object`);
    }
    const fields = entry as Record<string, unknown>;
    for (const name of ['from', 'to']) {
      const field = fields[name];
      if (typeof field !== 'string' || field.trim() === '') throw invalid(`entry ${index} has no "${name}" string`);
    }
    const unknown = Object.keys(fields).find((name) => name !== 'from' && name !== 'to');
    if (unknown !== undefined) throw invalid(`entry ${index} has the unknown member "${unknown}"`);
    return { from: fields['from'] as string, to: fields['to'] as string };
  });
}

/**
 * Fails an `options.generate.assets` entry whose source resolves outside the
 * workspace, which the build's cache key does not read, or whose destination
 * resolves outside `.gen/`, as the CLI's copy does.
 */
function assertGenerateAssetBounds(
  entry: BuildAssetCopy,
  sourcePath: string,
  destPath: string,
  generatedRoot: string,
): void {
  const within = (path: string, dir: string) => {
    const relative = relativePath(resolvePath(dir), resolvePath(path));
    return relative !== '' && relative.split(/[\\/]/)[0] !== '..' && !isAbsolute(relative);
  };
  if (!within(sourcePath, getWorkspaceRoot())) {
    throw new Error(
      `options.generate.assets source "${entry.from}" resolves outside the workspace (${resolvePath(sourcePath)}); ` +
        'move the file into the workspace, or name it from the workspace root with a leading /',
    );
  }
  if (!within(destPath, generatedRoot)) {
    throw new Error(
      `options.generate.assets destination "${entry.to}" resolves outside .gen/; ` +
        `name a path under it, such as public/${basename(entry.from)}`,
    );
  }
}

/** An older key's list, read as it always was: anything but an array declares nothing. */
function optionalAssetList(value: unknown): BuildAssetCopy[] | undefined {
  return Array.isArray(value) ? (value as BuildAssetCopy[]) : undefined;
}

function copyDirToGenerated(
  sourceRoot: string,
  currentSource: string,
  generatedRoot: string,
  destBase: string,
  assets: Record<string, string>,
): void {
  for (const entry of readdirSync(currentSource)) {
    const entryPath = joinPath(currentSource, entry);
    const stat = statSync(entryPath);
    if (stat.isDirectory()) {
      copyDirToGenerated(sourceRoot, entryPath, generatedRoot, destBase, assets);
      continue;
    }
    const relativeFromSource = relativePath(sourceRoot, entryPath);
    const destRelative = joinPath(destBase, relativeFromSource);
    const destPath = joinPath(generatedRoot, destRelative);
    mkdirSync(getDirectoryName(destPath), { recursive: true });
    copyFileSync(entryPath, destPath);
    // An asset name is a forward-slash path on every platform.
    assets[toPosixPath(destRelative)] = destPath;
  }
}

/**
 * Run the Application generation process.
 */
/**
 * The generate hook, with the schema field check open for its whole run: an
 * endpoint module the application loads before route generation is checked too.
 */
function runGenerate(options: unknown, context: HookContext): Promise<HookResult> {
  return checkingSchemaFields(() => generate(options, context));
}

/** What to do about an entry point that cannot load for a reason the error does not explain. */
const UNLOADABLE_REMEDY =
  'Fix the entry point (package.json "main", src/main.ts, src/app.ts, or src/index.ts). ' +
  'An import of a generated module that does not exist yet means the extension that generates it must run first — ' +
  'see hooks.<kind>.order in putnami.extension.json.';

async function generate(_options: unknown, context: HookContext): Promise<HookResult> {
  const { projectRoot, debug } = context;

  if (debug) {
    emitLog('debug', `Starting pre-build hook for project at: ${projectRoot}`);
  }

  emitProgress('Copying package assets', 10, 'assets');
  const packageAssets = copyPackageAssets(projectRoot);

  if (Object.keys(packageAssets).length > 0) {
    emitLog('info', `Copied ${Object.keys(packageAssets).length} package assets`);
  }

  emitProgress('Finding Application', 30, 'discover');
  const discoveryFailures: EntryPointFailure[] = [];
  const libraryModules: Module[] = [];
  const moduleFactoryFailures: ModuleFactoryFailure[] = [];
  const app = await findApplication(
    projectRoot,
    debug,
    undefined,
    discoveryFailures,
    libraryModules,
    moduleFactoryFailures,
  );

  if (app) {
    if (debug) {
      emitLog('debug', 'Application found, calling app.build()');
    }

    emitProgress('Running Application.build()', 50, 'build');
    const result = await app.build({ debug, projectName: context.projectName });

    // Activate the full config registry BEFORE emitting the infra-requirements
    // fragment below. This hook is the only producer of that fragment on a
    // normal `putnami build`, and the extension reconciles the committed
    // `infra/requirements.json` from the fragments the moment the preBuild hooks
    // return (build_generate.go, doGenerate) — nothing runs a second, later sync.
    //
    // What `build()` leaves undone is the ConfigContributor walk. It already
    // imports the generated `*-loader` modules itself, from the capability
    // producer's postGenerate, so route-owned blocks were never the missing
    // half; dependency-owned blocks were. Reading the registry here without the
    // walk committed a deployability manifest short every secret a dependency
    // declares, while `schema/config.json` — written by the configExtract hook,
    // which does walk — listed them. The two manifests then disagree, and the
    // disagreement is invisible: an omitted secret NAME skips provisioning and
    // preflight instead of failing anything.
    //
    // The loader loop inside the helper is therefore a contract, not a repair:
    // it costs a module-cache hit on a real Application and keeps activation
    // readable in one place instead of resting on a side effect of capability
    // publication.
    //
    // The helper never throws for an app that predates the walk. This hook runs
    // on EVERY build, and `isApplicationLike` supports sibling-realm apps whose
    // method set is older, so that case degrades with a warning.
    emitProgress('Activating build-time config', 60, 'activate');
    await activateBuildTimeConfig(app, result, debug);

    const projectName =
      context.projectName ||
      (readProjectConfigFile(projectRoot) as { name?: string } | undefined)?.name ||
      (readPackageJson(joinPath(projectRoot, 'package.json')) as { name?: string } | undefined)?.name ||
      basename(projectRoot);
    const httpRoutesFragment = writeHttpRoutesFragment(
      projectRoot,
      'application',
      projectName,
      result.httpRoutes ?? [],
    );
    emitArtifact('write', relativePath(projectRoot, httpRoutesFragment));
    // A build forwards a hook log's level and message only: the message carries the fix and the page.
    warnMistakes(result.mistakes ?? []);
    // No `app.registerContributedConfigs()` here: `activateBuildTimeConfig`
    // above already ran the ConfigContributor walk, and it is the only call site
    // that may. Calling it again unguarded threw a raw TypeError on the
    // sibling-realm apps `isApplicationLike` deliberately supports — after
    // `build()` had already published its generated sources — which is the very
    // failure the helper's probe exists to degrade into a warning.
    const infraPath = emitInfraRequirements(projectRoot);
    if (debug && infraPath) {
      emitLog('debug', `Wrote config infra requirements scratch fragment: ${relativePath(projectRoot, infraPath)}`);
    }

    if (debug) {
      emitLog(
        'debug',
        `app.build() result - exports: ${JSON.stringify(result.exports || {})}, assets: ${Object.keys(result.assets || {}).length} files`,
      );
    }

    // Collect exports from GenerateResult
    const exports: Record<string, string> = {};
    if (result.exports) {
      for (const [exportName, exportPath] of Object.entries(result.exports)) {
        exports[exportName] = exportPath;
      }
    }

    // Collect assets from GenerateResult
    const assets = { ...packageAssets, ...(result.assets || {}) };

    emitProgress('Generation complete', 100, 'done');

    const totalExports = Object.keys(exports).length;
    const totalAssets = Object.keys(assets).length;
    if (totalExports > 0 || totalAssets > 0) {
      emitLog('info', `Generated ${totalExports} exports, ${totalAssets} assets`);
    }

    // The Application was evaluated and its route fragment written, so this run
    // certifies its route contribution. The hook runner adds no default.
    return { exports, assets, data: { httpRoutes: completeHttpRoutesEvaluation() } };
  }

  // An entry point that exists but cannot be LOADED is not "this project has no
  // Application" — it is a broken build, and returning empty exports here hides
  // it three layers away: the hook succeeds reporting no capability manifest,
  // and the extension fails much later with "generated server loaders require
  // schema/capabilities.json" and no cause.
  //
  // `import-error` and `factory-error` are fatal; only `no-application` is a
  // legitimate miss: a module that loads and exposes no Application is a plain
  // library and serves no route. The classification lives in findApplication
  // rather than being re-derived from the error text here.
  const unloadable = discoveryFailures.filter((failure) => failure.kind === 'import-error');
  if (unloadable.length > 0) {
    throw new Error(
      `generate: no Application could be loaded from ${projectRoot}, and these entry points could not be loaded at all:\n` +
        formatEntryPointFailures(unloadable) +
        (unloadable.every((failure) => failure.explained) ? '' : `\n${UNLOADABLE_REMEDY}`),
    );
  }

  // A factory that throws leaves the Application unevaluated: its routes,
  // capabilities and infra requirements are unknown, and a successful run would
  // report them as absent. The run fails before it writes any fragment.
  const unevaluated = discoveryFailures.filter((failure) => failure.kind === 'factory-error');
  if (unevaluated.length > 0) {
    throw new Error(
      'generate: the Application factory threw, so its routes and capabilities are unknown:\n' +
        `${formatEntryPointFailures(unevaluated)}\n` +
        'Make the factory evaluable without deploy-time values: read a secret or other deploy-time setting through ' +
        'the runtime config and require it when the Application starts, not when the factory runs.',
    );
  }

  if (debug) {
    emitLog('debug', 'No Application found - returning empty exports');
  }
  // No activation step here, and none is missing: with no Application there is
  // no plugin tree to walk for ConfigContributors and no build result to take
  // loaders from. Whatever the probed entry point registered at module level is
  // the whole registry, and this call still runs so a fragment left by an
  // earlier build — when the project DID have an Application — is removed before
  // the extension reconciles the committed manifest.
  emitInfraRequirements(projectRoot);
  for (const failure of moduleFactoryFailures) emitLog('warn', moduleFactoryWarning(failure));
  await emitLibraryMigrationArtifacts(
    [...libraryModules, ...(await requiredLibraryModules(libraryModules, projectRoot))],
    context.projectName,
    projectRoot,
    debug,
  );

  emitProgress('Generation complete', 100, 'done');

  // A library serves no route, so this run writes no route fragment. Its route
  // contribution is still evaluated: a module that loads and exposes no
  // Application contributes none, which is complete.
  return {
    exports: {},
    assets: packageAssets,
    data: { httpRoutes: completeHttpRoutesEvaluation() },
  };
}

/**
 * Emit the migration artifacts of a library: the migration infra fragment
 * (`.gen/infra/migration.json`) and the migration bundle
 * (`.gen/migration-bundle/`) of the migration sources the plugins of the
 * modules its entry points export contribute. The build then commits the
 * library's own `infra/requirements.json`, so `putnami test` provisions the
 * datasources the library's migrations target, and the test provider applies
 * the bundle.
 *
 * Unlike `Application.build()`, no plugin's `generate()` runs first: a plugin
 * that contributes its sources only once it generated contributes none here.
 * A plugin reached through two exported modules contributes once. Like the
 * application path, it emits only with the putnami project identity, so a run
 * outside the build-generate hook never writes the bundle. Sources that cannot
 * be collected or bundled together, such as two exported variants that put one
 * datasource in two schemas, are a warning: these artifacts serve the
 * library's test database only, so the library still builds, with neither
 * artifact. A library whose modules contribute no source writes neither and
 * removes those an earlier run left.
 */
async function emitLibraryMigrationArtifacts(
  modules: Module[],
  projectName: string | undefined,
  projectRoot: string,
  debug?: boolean,
): Promise<void> {
  if (!projectName) return;
  const plugins = new Set<unknown>();
  for (const module of modules) {
    for (const { plugin } of module.collectPlugins()) plugins.add(plugin);
  }
  let sources: MigrationSource[] = [];
  try {
    for (const plugin of plugins) {
      if (isMigrationContributor(plugin)) sources.push(...plugin.migrationSources());
    }
    // The bundle first: a bundle the runner would refuse fails before any
    // infra fragment names its schemas.
    await emitMigrationBundle([distinctOperations(sources)], projectName, projectRoot);
  } catch (error) {
    const names = modules.map((module) => module.name).join(', ');
    const detail = error instanceof Error ? error.message : String(error);
    emitLog(
      'warn',
      `the migrations of the modules this library exports (${names}) were not emitted, so its tests get no ` +
        `database from them: ${detail}`,
    );
    sources = [];
    await emitMigrationBundle(sources, projectName, projectRoot);
  }
  const manifest = emitMigrationInfraRequirements(sources, projectRoot);
  if (manifest?.databases?.length) {
    emitLog(
      'info',
      `the modules this library exports declare the database(s) ${manifest.databases.map((db) => db.name).join(', ')}; ` +
        'every workload that depends on the library declares them too, unless its infra/overrides.json ignores them',
    );
  } else if (debug && sources.length > 0) {
    emitLog('debug', `the ${sources.length} migration source(s) of the exported modules declare no database`);
  }
}

/**
 * The modules of the library's workspace dependencies that its exported
 * modules require, transitively: their migrations join the library's bundle,
 * so its tests get the tables those modules own. A requirement two of them
 * provide is a warning, and adds none.
 */
async function requiredLibraryModules(modules: Module[], projectRoot: string): Promise<Module[]> {
  if (modules.length === 0) return [];
  try {
    return await requiredWorkspaceModules(modules, projectRoot);
  } catch (error) {
    const detail = error instanceof Error ? error.message : String(error);
    emitLog('warn', `the modules this library requires from its workspace dependencies were not read: ${detail}`);
    return [];
  }
}

/**
 * One bundle contributor that carries each operation of `sources` once. Two
 * plugins can carry the same migrations, such as two exported modules that
 * each built the library's plugin; the runner would refuse an operation that
 * appears twice. Operations that differ, such as one migration name with two
 * bodies, both stay, so a real conflict still fails.
 */
function distinctOperations(sources: MigrationSource[]): MigrationBundleContributor {
  const { operations, payloads } = collectBundleContributions(sources);
  const seenOperations = new Set<string>();
  const seenPayloads = new Set<string>();
  const contribution = {
    operations: operations.filter((op) => {
      const key = JSON.stringify(op);
      if (seenOperations.has(key)) return false;
      seenOperations.add(key);
      return true;
    }),
    payloads: payloads.filter((payload) => {
      const key = JSON.stringify(payload);
      if (seenPayloads.has(key)) return false;
      seenPayloads.add(key);
      return true;
    }),
  };
  return { migrationBundleOperations: () => contribution };
}

/** The warning of an exported `…Module` function the build read no module from. */
function moduleFactoryWarning(failure: ModuleFactoryFailure): string {
  if (failure.reason === 'skipped') {
    return (
      `${failure.name}() was not called, as this library exports a module instance, which the build reads instead: ` +
      'the migrations of the module it returns do not reach its tests. Export that module as an instance too'
    );
  }
  const what =
    failure.reason === 'async' ? 'returned a promise' : `threw when called with no argument: ${failure.detail}`;
  const remedy =
    failure.reason === 'async'
      ? 'Return the module synchronously, or export the module instance it builds'
      : 'Give its parameters defaults, or export the module instance it builds';
  return (
    `${failure.name}() ${what}, so the migrations of the module it returns were not read and this library's ` +
    `tests get no database from them. ${remedy}`
  );
}

// Only run when executed directly, not when imported
if (import.meta.main) {
  runHookCommand({
    model: generateModel,
    extension: '@putnami/application',
    hook: 'preBuild',
    version: '0.0.3',
    run: runGenerate,
  });
}
