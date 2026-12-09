/**
 * The production build of a package whose exports select its development build
 * under every condition.
 *
 * Such a package ships `dist/development` and `dist/production` side by side,
 * but its package exports name only `dist/development`, whatever the
 * conditions: a bundler that follows them builds it with its development
 * warnings on. The client build resolves the bare imports of such a package
 * itself, with the bundler's browser conditions, and takes the file of the
 * same name under `dist/production` when the package ships it, by its real
 * path, as the bundler's own resolution does: two symlinks to one package stay
 * one module. React Router was such a package; no dependency of the client
 * bundles is one since `@putnami/web` runs on its own router.
 *
 * Every other package of a client bundle reaches its production build through
 * the build's own resolution: React and React DOM switch on `NODE_ENV`, which
 * the build folds to production, and a package with a `development` export
 * condition (Emotion's) selects its production files unless that condition is
 * passed, which the client build never does.
 */
import { existsSync, readFileSync, realpathSync } from 'node:fs';
import { delimiter, dirname, join } from 'node:path';
import type { BunPlugin } from 'bun';

/** The packages whose exports select their development build under every condition. */
export const DEVELOPMENT_ONLY_EXPORTS: readonly string[] = [];

/** The conditions Bun's browser target resolves an import with, in the order it tries them. */
const BROWSER_CONDITIONS = ['browser', 'module', 'import', 'default'];

/** The development folder of a package, with either path separator. */
const DEVELOPMENT_DIR = /([\\/])dist\1development\1/;

type ExportTarget = string | null | ExportTarget[] | { [condition: string]: ExportTarget };

/** The file an export entry selects under the conditions, as Node's resolution walks it. */
export function exportTarget(entry: ExportTarget | undefined, conditions: readonly string[]): string | undefined {
  if (entry === undefined || entry === null) return undefined;
  if (typeof entry === 'string') return entry;
  if (Array.isArray(entry)) {
    for (const item of entry) {
      const target = exportTarget(item, conditions);
      if (target) return target;
    }
    return undefined;
  }
  for (const [condition, value] of Object.entries(entry)) {
    if (condition !== 'default' && !conditions.includes(condition)) continue;
    const target = exportTarget(value, conditions);
    if (target) return target;
  }
  return undefined;
}

/** A bare import split into its package name and its export subpath (`.`, `./dom`). */
export function splitSpecifier(specifier: string): { name: string; subpath: string } {
  const parts = specifier.split('/');
  const length = specifier.startsWith('@') ? 2 : 1;
  const name = parts.slice(0, length).join('/');
  const rest = parts.slice(length).join('/');
  return { name, subpath: rest ? `./${rest}` : '.' };
}

/**
 * The production file a bare import of the package resolves to for the browser,
 * from the package's root; none when its exports select no development file or
 * the package ships no production file of the same name.
 */
export function productionBuildOf(packageRoot: string, subpath: string): string | undefined {
  const manifest = JSON.parse(readFileSync(join(packageRoot, 'package.json'), 'utf8')) as {
    exports?: Record<string, ExportTarget>;
  };
  const target = exportTarget(manifest.exports?.[subpath], BROWSER_CONDITIONS);
  if (!target) return undefined;
  const development = join(packageRoot, target);
  if (!DEVELOPMENT_DIR.test(development)) return undefined;
  const production = development.replace(DEVELOPMENT_DIR, '$1dist$1production$1');
  return existsSync(production) ? realpathSync(production) : undefined;
}

/**
 * The folder of the package an import from `fromDir` finds, as Node's resolution looks it up:
 * `node_modules/<name>` in each folder from `fromDir` up, then each `NODE_PATH` folder, which the
 * client build sets for a fresh workspace.
 */
export function packageRootFrom(
  name: string,
  fromDir: string,
  nodePath = process.env['NODE_PATH'] ?? '',
): string | undefined {
  const candidates: string[] = [];
  for (let dir = fromDir; ; dir = dirname(dir)) {
    candidates.push(join(dir, 'node_modules', name));
    if (dir === dirname(dir)) break;
  }
  for (const dir of nodePath.split(delimiter)) if (dir) candidates.push(join(dir, name));
  return candidates.find((dir) => existsSync(join(dir, 'package.json')));
}

const escapeRegExp = (text: string) => text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');

/** The bundler plugin that resolves each of {@link DEVELOPMENT_ONLY_EXPORTS} to its production build. */
export function productionBuildsPlugin(packages: readonly string[] = DEVELOPMENT_ONLY_EXPORTS): BunPlugin {
  const filter = new RegExp(`^(${packages.map(escapeRegExp).join('|')})(/.*)?$`);
  return {
    name: 'putnami-production-builds',
    setup(build) {
      // No package to resolve: an empty alternation would match every absolute path.
      if (packages.length === 0) return;
      build.onResolve({ filter }, (args) => {
        const { name, subpath } = splitSpecifier(args.path);
        const root = packageRootFrom(name, args.resolveDir || dirname(args.importer));
        const production = root ? productionBuildOf(root, subpath) : undefined;
        return production ? { path: production } : undefined;
      });
    },
  };
}
