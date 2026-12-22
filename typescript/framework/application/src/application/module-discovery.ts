/**
 * Reads the modules a loaded entry point exports: the Module instances it
 * exports or, when it exports none, those its exported `…Module` factories
 * return. Shared by the build hooks, which read a library's modules, and by
 * the resolver of the modules a module requires.
 *
 * The duck-typed checks avoid tying us to the Application class identity:
 * once a workload bundles a copy of `@putnami/application`, a hook may
 * receive an `Application` from a sibling realm and `instanceof` checks
 * silently fail.
 */
import type { Application } from './application';
import type { Module } from './module';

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
