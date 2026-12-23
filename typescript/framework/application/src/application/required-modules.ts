/**
 * Resolves the modules a set of modules requires from the project's workspace
 * dependencies: a domain library's module requires a token another domain
 * library's module provides, and that one may require more. The workspace
 * graph already says where to look, so neither a library's test database nor
 * its tests list those modules by hand.
 */
import { existsSync, readFileSync, realpathSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { type Token, tokenName } from '@putnami/runtime';
import { explainImportError } from '@putnami/utils';
import type { Module } from './module';
import { exportedModules, type ModuleFactory, modulesFromFactories } from './module-discovery';

/** The modules a workspace package exports, with the package they come from. */
interface PackageModules {
  readonly name: string;
  readonly dir: string;
  readonly modules: readonly Module[];
}

/** A workspace dependency whose modules were not read, and why. */
export interface UnloadedDependency {
  readonly name: string;
  readonly reason: string;
}

interface PackageJson {
  name?: string;
  main?: string;
  exports?: unknown;
  dependencies?: Record<string, string>;
}

/**
 * The modules of the project's workspace dependencies, followed transitively
 * through each package's own `dependencies`, that provide what `modules`
 * require and do not provide themselves, and the modules those require in
 * turn, each once. A dependency module exports either module instances or
 * `…Module` factories, which are called once with no argument, as the build
 * reads a library's modules.
 *
 * A requirement no dependency module provides is left to the application,
 * such as a token a plugin of the application provides. A requirement two
 * dependency modules provide publicly fails, naming both.
 *
 * @param modules - The modules to start, such as a library's own.
 * @param projectRoot - The directory of the project's package.json.
 * @param provided - Tokens provided already, such as by the application the
 *   modules start in: no module is added for them.
 * @param unloaded - Receives each workspace dependency that could not be
 *   loaded, when given: a requirement left unmet may be one it provides.
 */
export async function requiredWorkspaceModules(
  modules: readonly Module[],
  projectRoot: string,
  provided: Iterable<Token> = [],
  unloaded: UnloadedDependency[] = [],
): Promise<Module[]> {
  const packages = await workspacePackageModules(projectRoot, unloaded);
  const available = new Set<Token>(provided);
  const pending: Token[] = [];
  const added: Module[] = [];

  const take = (module: Module): void => {
    for (const token of publicTokens(module)) available.add(token);
    for (const candidate of [module, ...module.collectModules()]) pending.push(...candidate.getRequirements());
  };
  for (const module of modules) take(module);

  while (pending.length > 0) {
    const token = pending.shift() as Token;
    if (available.has(token)) continue;
    const providers = packages.flatMap((pkg) =>
      pkg.modules.filter((module) => publicTokens(module).has(token)).map((module) => ({ pkg, module })),
    );
    if (providers.length === 0) continue;
    if (providers.length > 1) {
      throw new Error(
        `${tokenName(token)} is provided by ${providers.map(({ pkg, module }) => `module '${module.name}' of ${pkg.name}`).join(' and ')}: ` +
          'keep one public provider of it among the workspace dependencies, or add the module that should provide it yourself',
      );
    }
    const { module } = providers[0] as { module: Module };
    added.push(module);
    take(module);
  }
  return added;
}

/** The tokens a module and the modules it holds provide publicly. */
export function publicTokens(module: Module): Set<Token> {
  const tokens = new Set<Token>();
  for (const candidate of [module, ...module.collectModules()]) {
    for (const { provider } of candidate.getRegistrations()) {
      if (provider.visibility !== 'private') tokens.add(provider.token);
    }
  }
  return tokens;
}

/**
 * The workspace packages the project depends on, transitively through their
 * `dependencies` declared with the `workspace:` protocol, each with the
 * modules its entry point exports. A package whose entry point exports no
 * module offers none; one that is not installed, or cannot be loaded, offers
 * none and is added to `unloaded`.
 */
async function workspacePackageModules(projectRoot: string, unloaded: UnloadedDependency[]): Promise<PackageModules[]> {
  const seen = new Set<string>([realpathSync(projectRoot)]);
  const queue: string[] = [realpathSync(projectRoot)];
  const packages: PackageModules[] = [];
  while (queue.length > 0) {
    const from = queue.shift() as string;
    for (const name of workspaceDependencies(readPackage(from))) {
      const dir = packageDir(name, from);
      if (!dir) {
        const reason = `${readPackage(from).name} depends on it and it is not installed: run \`putnami install\``;
        unloaded.push({ name, reason });
        continue;
      }
      if (seen.has(dir)) continue;
      seen.add(dir);
      queue.push(dir);
      // biome-ignore lint/performance/noAwaitInLoops: packages load one at a time, in graph order
      packages.push({ name, dir, modules: await loadPackageModules(name, dir, unloaded) });
    }
  }
  return packages;
}

function readPackage(dir: string): PackageJson {
  try {
    return JSON.parse(readFileSync(join(dir, 'package.json'), 'utf8')) as PackageJson;
  } catch {
    return {};
  }
}

function workspaceDependencies(pkg: PackageJson): string[] {
  return Object.entries(pkg.dependencies ?? {})
    .filter(([, spec]) => spec.startsWith('workspace:'))
    .map(([name]) => name)
    .sort();
}

/** The real directory of a dependency, as Node resolution finds it from `from`. */
function packageDir(name: string, from: string): string | undefined {
  for (let dir = from; ; dir = dirname(dir)) {
    const candidate = join(dir, 'node_modules', name);
    if (existsSync(join(candidate, 'package.json'))) return realpathSync(candidate);
    if (dirname(dir) === dir) return undefined;
  }
}

/** The modules a package's entry point exports: its instances, else what its `…Module` factories return. */
async function loadPackageModules(name: string, dir: string, unloaded: UnloadedDependency[]): Promise<Module[]> {
  const entry = packageEntry(dir, readPackage(dir));
  if (!entry) return [];
  let loaded: Record<string, unknown>;
  try {
    loaded = (await import(entry)) as Record<string, unknown>;
  } catch (error) {
    unloaded.push({
      name,
      reason: explainImportError(error) ?? (error instanceof Error ? error.message : String(error)),
    });
    return [];
  }
  const factories: ModuleFactory[] = [];
  const instances = exportedModules(loaded, factories);
  return instances.length > 0 ? instances : modulesFromFactories(factories);
}

function packageEntry(dir: string, pkg: PackageJson): string | undefined {
  const root = typeof pkg.exports === 'string' ? pkg.exports : rootExport(pkg.exports);
  for (const candidate of [root, pkg.main, 'src/index.ts']) {
    if (candidate && existsSync(join(dir, candidate))) return join(dir, candidate);
  }
  return undefined;
}

function rootExport(exports: unknown): string | undefined {
  if (!exports || typeof exports !== 'object') return undefined;
  const root = (exports as Record<string, unknown>)['.'];
  if (typeof root === 'string') return root;
  if (root && typeof root === 'object') {
    const conditions = root as Record<string, unknown>;
    for (const key of ['bun', 'import', 'default']) {
      if (typeof conditions[key] === 'string') return conditions[key] as string;
    }
  }
  return undefined;
}
