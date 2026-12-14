/**
 * Package import specifiers for generated code (Server Only)
 *
 * A generated module imports the files it registers. When such a file belongs
 * to another package of the workspace, such as the route folder a library
 * exports, a relative import makes the compiler take the file as a source of
 * the importing project: a `rootDir` the project sets then fails the build
 * (TS6059). Imported through the owning package's name, the file resolves
 * through `node_modules` the way the project's own imports of that library do.
 *
 * @module @putnami/utils
 */

import { existsSync, readFileSync, realpathSync } from 'node:fs';
import { dirname, extname, join, relative } from 'node:path';
import { toPosixPath } from './path.utils';

const SOURCE_EXTENSIONS = ['.ts', '.tsx', '.js', '.jsx'];

interface PackageManifest {
  dir: string;
  name: string;
  hasExports: boolean;
  exports: unknown;
}

/** Reads package manifests once per directory. */
export class PackageLookup {
  private readonly manifests = new Map<string, PackageManifest | null>();

  /** The nearest package with a name at or above `dir`. */
  owner(dir: string): PackageManifest | undefined {
    let current = dir;
    for (;;) {
      const manifest = this.manifest(current);
      if (manifest) return manifest;
      const parent = dirname(current);
      if (parent === current) return undefined;
      current = parent;
    }
  }

  private manifest(dir: string): PackageManifest | null {
    const cached = this.manifests.get(dir);
    if (cached !== undefined) return cached;
    let manifest: PackageManifest | null = null;
    const path = join(dir, 'package.json');
    if (existsSync(path)) {
      try {
        const json = JSON.parse(readFileSync(path, 'utf8')) as { name?: unknown; exports?: unknown };
        if (typeof json.name === 'string' && json.name !== '') {
          manifest = { dir, name: json.name, hasExports: 'exports' in json, exports: json.exports };
        }
      } catch {
        manifest = null;
      }
    }
    this.manifests.set(dir, manifest);
    return manifest;
  }
}

/**
 * The specifier through which `fromFile` imports `targetFile` by package name,
 * or `undefined` when a relative import is the one to write: the target
 * belongs to the package of `fromFile`, to no named package, to a package that
 * does not resolve from `fromFile` to that same folder, or to a package whose
 * `exports` map does not expose it.
 *
 * Without an `exports` map, the specifier is the package name followed by the
 * file's path in the package, without its extension. With one, it is the
 * subpath whose target names the file, a `*` pattern included.
 *
 * @param fromFile - The absolute path of the generated module
 * @param targetFile - The absolute path of the imported file, with or without its extension
 * @param lookup - A manifest cache to share between calls
 *
 * @example
 * ```typescript
 * // apps/app/node_modules/@acme/api links libs/api, whose package.json has no exports map.
 * packageImportSpecifier('/ws/apps/app/.gen/x/loader.ts', '/ws/libs/api/src/api/items/get.ts');
 * // '@acme/api/src/api/items/get'
 * ```
 */
export function packageImportSpecifier(
  fromFile: string,
  targetFile: string,
  lookup: PackageLookup = new PackageLookup(),
): string | undefined {
  const target = withSourceExtension(targetFile);
  if (!target) return undefined;
  const owner = lookup.owner(dirname(target));
  if (!owner) return undefined;
  const importer = lookup.owner(dirname(fromFile));
  if (importer && realPath(importer.dir) === realPath(owner.dir)) return undefined;
  if (!resolvesTo(dirname(fromFile), owner)) return undefined;
  const file = `./${toPosixPath(relative(owner.dir, target))}`;
  if (file.startsWith('./../')) return undefined;
  const subpath = owner.hasExports
    ? exportedSubpath(owner.exports, file)
    : `/${file.slice(2, file.length - extname(file).length)}`;
  return subpath === undefined ? undefined : `${owner.name}${subpath}`;
}

/** The target with the source extension it has on disk, or undefined when none exists. */
function withSourceExtension(path: string): string | undefined {
  if (SOURCE_EXTENSIONS.includes(extname(path))) return existsSync(path) ? path : undefined;
  return SOURCE_EXTENSIONS.map((extension) => `${path}${extension}`).find((candidate) => existsSync(candidate));
}

function realPath(path: string): string {
  try {
    return realpathSync(path);
  } catch {
    return path;
  }
}

/** Whether `name`, looked up from `dir` as the module resolution does, is the package folder itself. */
function resolvesTo(dir: string, pkg: PackageManifest): boolean {
  const expected = realPath(pkg.dir);
  let current = dir;
  for (;;) {
    const candidate = join(current, 'node_modules', ...pkg.name.split('/'));
    if (existsSync(candidate)) return realPath(candidate) === expected;
    const parent = dirname(current);
    if (parent === current) return false;
    current = parent;
  }
}

/** The string targets of an `exports` value, conditions included, in their order. */
function stringTargets(value: unknown): string[] {
  if (typeof value === 'string') return [value];
  if (Array.isArray(value)) return value.flatMap(stringTargets);
  if (value && typeof value === 'object') return Object.values(value).flatMap(stringTargets);
  return [];
}

/**
 * The subpath, `''` for the package root, under which an `exports` map exposes
 * `file` (`./`-relative to the package, with its extension), or undefined.
 */
function exportedSubpath(exportsField: unknown, file: string): string | undefined {
  const isSubpathMap =
    exportsField !== null &&
    typeof exportsField === 'object' &&
    !Array.isArray(exportsField) &&
    Object.keys(exportsField).some((key) => key.startsWith('.'));
  const map: Record<string, unknown> = isSubpathMap ? (exportsField as Record<string, unknown>) : { '.': exportsField };
  for (const [key, value] of Object.entries(map)) {
    for (const target of stringTargets(value)) {
      const star = target.indexOf('*');
      if (star === -1) {
        if (!key.includes('*') && target === file) return key.slice(1);
        continue;
      }
      if (!key.includes('*')) continue;
      const prefix = target.slice(0, star);
      const suffix = target.slice(star + 1);
      if (file.length < prefix.length + suffix.length || !file.startsWith(prefix) || !file.endsWith(suffix)) continue;
      const middle = file.slice(prefix.length, file.length - suffix.length);
      // A subpath that would carry the source extension is not importable as is.
      if (SOURCE_EXTENSIONS.includes(extname(middle))) continue;
      return key.slice(1).replace('*', middle);
    }
  }
  return undefined;
}
