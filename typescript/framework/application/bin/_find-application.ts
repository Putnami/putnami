/**
 * Shared helper for hook scripts that need to locate the workload's
 * Application instance — used by both `bin/generate.ts` (the preBuild hook)
 * and `bin/config-extract.ts` (the configExtract hook).
 *
 * The duck-typed check avoids tying us to the Application class identity:
 * once a workload bundles a copy of `@putnami/application`, the hook may
 * receive an `Application` from a sibling realm and `instanceof` checks
 * silently fail.
 */
import { posix } from 'node:path';
import { fileExists, joinPath, readPackageJson } from '@putnami/utils';
import { emitLog } from '@putnami/utils/hooks';
import type { Application } from '../src/application/application';
import type { Module } from '../src/application/module';

/**
 * Check if an object looks like an Application instance using duck typing.
 */
export function isApplicationLike(obj: unknown): obj is Application {
  if (!obj || typeof obj !== 'object') return false;
  const app = obj as Record<string, unknown>;
  return (
    typeof app['build'] === 'function' &&
    typeof app['use'] === 'function' &&
    typeof app['getPlugins'] === 'function' &&
    typeof app['start'] === 'function'
  );
}

/**
 * Check if an object looks like a Module instance, the unit a library exports
 * for an application to `use()`. Duck-typed for the same reason as
 * {@link isApplicationLike}. An Application is a Module too; it is not a
 * library module and is left out.
 */
export function isModuleLike(obj: unknown): obj is Module {
  if (!obj || typeof obj !== 'object' || isApplicationLike(obj)) return false;
  const module = obj as Record<string, unknown>;
  return (
    typeof module['use'] === 'function' &&
    typeof module['collectPlugins'] === 'function' &&
    typeof module['getRegistrations'] === 'function'
  );
}

/**
 * The name an exported module factory carries: `iamModule`, `identityModule`.
 * Only such a function is called, so a library's other exported functions,
 * such as a seed or a cleanup helper, never run at build time.
 */
const MODULE_FACTORY_NAME = /Module$/;

/**
 * An exported `…Module` function the build read no module from: it threw when
 * called with no argument, it returned a promise, or it was skipped because
 * the entry points export a module instance.
 */
export interface ModuleFactoryFailure {
  name: string;
  reason: 'threw' | 'async' | 'skipped';
  detail: string;
}

/** Whether a function is a class: calling one without `new` throws. */
function isClass(fn: Function): boolean {
  return /^class[\s{]/.test(Function.prototype.toString.call(fn));
}

/** An exported `…Module` function, by its export name. */
export interface ModuleFactory {
  name: string;
  build: () => unknown;
}

/**
 * The Module instances a loaded entry point exports, and, in `factories` when
 * given, each exported function whose name ends in `Module` that is not a
 * class, once per function. No function is called here. An export that throws
 * when it is read or probed, such as a getter or a proxy, is neither.
 */
export function exportedModules(mod: Record<string, unknown>, factories?: ModuleFactory[]): Module[] {
  const modules: Module[] = [];
  for (const name of Object.keys(mod)) {
    let value: unknown;
    try {
      value = mod[name];
      if (isModuleLike(value)) {
        modules.push(value);
        continue;
      }
    } catch {
      // Not a module: reading it threw.
      continue;
    }
    if (typeof value !== 'function' || !MODULE_FACTORY_NAME.test(name) || isClass(value)) continue;
    if (factories && !factories.some((factory) => factory.build === value)) {
      factories.push({ name, build: value as () => unknown });
    }
  }
  return modules;
}

/**
 * The modules exported module factories return, each called once with no
 * argument. A library that lets each application build its own instance is
 * read this way. A factory that throws, or returns a promise, is recorded in
 * `failures`, when given, and contributes nothing.
 */
export function modulesFromFactories(factories: ModuleFactory[], failures?: ModuleFactoryFailure[]): Module[] {
  const modules: Module[] = [];
  for (const { name, build } of factories) {
    try {
      const built = build();
      if (built instanceof Promise) {
        // A rejection must not surface as an unhandled one.
        built.catch(() => {});
        failures?.push({ name, reason: 'async', detail: 'it returned a promise' });
      } else if (isModuleLike(built) && !modules.includes(built)) {
        modules.push(built);
      }
    } catch (error) {
      failures?.push({ name, reason: 'threw', detail: error instanceof Error ? error.message : String(error) });
    }
  }
  return modules;
}

/**
 * Try to extract an Application instance from a module's exports.
 *
 * Resolution order matches what `bin/generate.ts` has shipped since the
 * first preBuild hook: `app()` factory, `default` (instance or factory),
 * then `Application` named export.
 */
export function resolveApplicationFromModule(mod: Record<string, unknown>, debug?: boolean): Application | null {
  const log = debug ? (msg: string) => emitLog('debug', msg) : undefined;
  const appExport = mod['app'];
  const defaultExport = mod['default'];
  const applicationExport = mod['Application'];

  // Case 1: app() factory function (most common pattern)
  if (appExport && typeof appExport === 'function') {
    log?.('Found app() factory function, invoking...');
    const app = (appExport as () => unknown)();
    if (isApplicationLike(app)) {
      log?.('Result is Application-like (duck typing)');
      return app;
    }
    log?.('Result is NOT Application-like');
  }

  // Case 2: default export (could be factory or instance)
  if (defaultExport) {
    if (isApplicationLike(defaultExport)) {
      log?.('Found default export as Application-like instance');
      return defaultExport;
    }
    if (typeof defaultExport === 'function') {
      log?.('Found default export as factory function, invoking...');
      const app = (defaultExport as () => unknown)();
      if (isApplicationLike(app)) {
        log?.('Result is Application-like (duck typing)');
        return app;
      }
    }
  }

  // Case 3: Direct Application export
  if (isApplicationLike(applicationExport)) {
    log?.('Found Application export as Application-like instance');
    return applicationExport;
  }

  return null;
}

/**
 * One probed-but-failed entry point.
 *
 * `kind` separates the three very different reasons discovery comes up empty,
 * and the boundaries are load-bearing — a caller that treats them alike either
 * hides a broken build or breaks a working one:
 *
 * - `import-error` — the module could not be LOADED (a broken specifier, or an
 *   import of a module another extension has not generated yet). Never
 *   legitimate for a project that ships that entry point.
 * - `factory-error` — the module loaded; the `app()`/`default` factory threw
 *   while being invoked, so the Application it would return is unknown. The
 *   generate hook fails on it; config-extract treats it as any other missing
 *   Application.
 * - `no-application` — the module loaded and simply is not an app (a plain
 *   library that depends on `@putnami/application`). Legitimate.
 */
export interface EntryPointFailure {
  entryPoint: string;
  kind: 'import-error' | 'factory-error' | 'no-application';
  detail: string;
}

/** Render probe failures as the bullet list hook error messages use. */
export function formatEntryPointFailures(failures: EntryPointFailure[]): string {
  return failures.map((f) => `  - ${f.entryPoint}: ${f.detail}`).join('\n');
}

/**
 * Find and instantiate the Application from the project, probing
 * package.json's `main` field plus the conventional entry points.
 *
 * When `diagnostics` is provided, every probed-but-failed entry point is
 * recorded there (import errors, factories that threw, modules without an
 * Application export) so callers that must fail loudly on a missing app can
 * surface WHY discovery came up empty — the debug log alone is invisible in
 * non-debug runs. `failures` carries the same records classified (see
 * {@link EntryPointFailure}), for callers that must distinguish "could not be
 * loaded" from the legitimate misses. When `modules` is provided, each entry
 * point that loads and exposes no Application adds the Module instances it
 * exports there (see {@link exportedModules}), once each. When none exports
 * one, the modules its exported `…Module` factories return are added instead
 * (see {@link modulesFromFactories}), and the factories that threw or returned
 * a promise to `moduleFactoryFailures`.
 */
export async function findApplication(
  projectPath: string,
  debug?: boolean,
  diagnostics?: string[],
  failures?: EntryPointFailure[],
  modules?: Module[],
  moduleFactoryFailures?: ModuleFactoryFailure[],
): Promise<Application | null> {
  const log = debug ? (msg: string) => emitLog('debug', msg) : undefined;

  // Check package.json main field
  const packageJson = readPackageJson(joinPath(projectPath, 'package.json'));
  const mainEntry = packageJson?.main;

  // Try common entry points (deduped: package.json main usually IS one of
  // the conventional paths, and probing it twice doubles the diagnostics).
  const entryPoints = [
    ...new Set(
      ([mainEntry, 'src/main.ts', 'src/app.ts', 'src/index.ts'].filter(Boolean) as string[]).map((entry) =>
        posix.normalize(entry),
      ),
    ),
  ];
  // The module factories the entry points export, each once.
  const factories: ModuleFactory[] = [];

  log?.(`Looking for Application in entry points: ${entryPoints.join(', ')}`);

  for (const entryPoint of entryPoints) {
    const entryPath = joinPath(projectPath, entryPoint);

    if (!fileExists(entryPath)) {
      log?.(`Entry point not found: ${entryPoint}`);
      continue;
    }

    log?.(`Trying to import: ${entryPoint}`);

    // Loading the module and invoking its factory are probed in SEPARATE try
    // blocks on purpose. resolveApplicationFromModule CALLS `app()`/`default()`,
    // so sharing one try would report every factory that throws as if the module
    // itself were unloadable. Keeping them apart lets each caller give a module
    // that cannot be loaded and a factory that threw their own reason and remedy.
    let mod: Record<string, unknown>;
    try {
      mod = await import(entryPath);
    } catch (error) {
      log?.(`Failed to import ${entryPoint}: ${error}`);
      const detail = error instanceof Error ? error.message : String(error);
      diagnostics?.push(`${entryPoint}: ${detail}`);
      failures?.push({ entryPoint, kind: 'import-error', detail });
      continue;
    }

    try {
      log?.(`Module exports: ${Object.keys(mod).join(', ')}`);

      const app = resolveApplicationFromModule(mod, debug);
      if (app) {
        log?.(`Application found via ${entryPoint}`);
        return app;
      }

      log?.(`No valid Application instance from ${entryPoint}`);
      const detail = 'module loaded but exposed no Application export (app()/default/Application)';
      diagnostics?.push(`${entryPoint}: ${detail}`);
      failures?.push({ entryPoint, kind: 'no-application', detail });
      // A library: the modules it exports are what an application would use.
      if (modules) {
        for (const exported of exportedModules(mod, factories)) {
          if (!modules.includes(exported)) modules.push(exported);
        }
      }
    } catch (error) {
      log?.(`Application factory threw in ${entryPoint}: ${error}`);
      // The diagnostics string stays byte-identical to the pre-split shape:
      // config-extract already surfaces it and its wording is pinned by tests.
      const detail = error instanceof Error ? error.message : String(error);
      diagnostics?.push(`${entryPoint}: ${detail}`);
      failures?.push({ entryPoint, kind: 'factory-error', detail });
    }
  }

  // A library's factories are read only when its entry points export no
  // module they built: an exported instance is the configuration the library
  // chose, and a factory's default would add a second copy of its plugins.
  // A caller that collects no module, such as config-extract, runs no factory.
  if (modules && modules.length === 0) {
    modules.push(...modulesFromFactories(factories, moduleFactoryFailures));
  } else if (modules) {
    for (const { name } of factories) {
      moduleFactoryFailures?.push({ name, reason: 'skipped', detail: 'the entry point exports a module instance' });
    }
  }

  log?.('No Application found in any entry point');
  return null;
}
