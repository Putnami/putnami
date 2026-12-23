import { readFileSync } from 'node:fs';
import { isBuiltin } from 'node:module';
import { dirname, isAbsolute, join, relative } from 'node:path';
import { toPosixPath } from './path.utils';
import { findAncestorDirectory, getProject, getWorkspaceRoot } from './workspace.utils';

/** What the check reads of a package.json. */
interface Manifest {
  name?: string;
  exports?: unknown;
  [field: string]: unknown;
}

const DEPENDENCY_FIELDS = ['dependencies', 'devDependencies', 'peerDependencies', 'optionalDependencies'];

/**
 * Why the import of a package failed, and what to change, or undefined when
 * the error is no failed import of a package.
 *
 * Bun answers "Cannot find package" or "Could not resolve" in three cases that
 * need three fixes: the package does not export the path, the project does not
 * declare the package, or the package is declared and not installed. This
 * reads the package.json files to tell them apart.
 *
 * @param error - What an `import()` threw, or a message of a failed
 *   `Bun.build`. Its `specifier`, and its `referrer` or `position`, name the
 *   import.
 *
 * @example
 * ```typescript
 * try {
 *   await import(entry);
 * } catch (error) {
 *   throw new Error(explainImportError(error) ?? String(error), { cause: error });
 * }
 * ```
 */
export function explainImportError(error: unknown): string | undefined {
  const { specifier, referrer } = failedImport(error);
  const imported = specifier === undefined ? undefined : splitSpecifier(specifier);
  if (!imported || referrer === undefined || !isAbsolute(referrer)) return undefined;
  // An installed package that imports what it does not declare is no project to edit.
  if (toPosixPath(referrer).includes('/node_modules/')) return undefined;
  const importer = findAncestorDirectory(dirname(referrer), (dir) => readManifest(dir) !== undefined);
  const manifest = importer === undefined ? undefined : readManifest(importer);
  if (importer === undefined || !manifest) return undefined;

  const { name, subpath } = imported;
  const by = `imported by ${toPosixPath(relative(importer, referrer))}`;
  // A package imports itself by name through its own exports.
  const self = manifest.name === name;
  if (!self && !DEPENDENCY_FIELDS.some((field) => name in ((manifest[field] as object | undefined) ?? {}))) {
    const what = isWorkspacePackage(name)
      ? `a package of this workspace that ${manifest.name} does not declare`
      : `not a dependency of ${manifest.name}`;
    return `'${name}', ${by}, is ${what}: run \`putnami deps add ${name} --projects ${projectName(importer, manifest)}\``;
  }
  const installed = self ? manifest : installedManifest(name, importer);
  if (!installed) {
    return `'${name}', ${by}, is a dependency of ${manifest.name} that is not installed: run \`putnami install\``;
  }
  const exported = exportedPaths(installed);
  if (exported === undefined || exported.some((path) => covers(path, subpath))) {
    return `'${specifier}', ${by}, names no file of the package '${name}': check the path, or the file its package.json names`;
  }
  return (
    `'${specifier}', ${by}, is not exported by '${name}': import what it exports ` +
    `(${exported.map((path) => name + path.slice(1)).join(', ') || 'nothing'}), or add '${subpath}' to the exports of its package.json`
  );
}

/** The import an error names, and the file that states it. */
function failedImport(error: unknown): { specifier?: string; referrer?: string } {
  const { specifier, referrer, position } = (error ?? {}) as {
    specifier?: unknown;
    referrer?: unknown;
    position?: { file?: unknown } | null;
  };
  // A message of `Bun.build` leaves `referrer` empty and names the file in its position.
  const file = referrer || position?.file;
  return {
    specifier: typeof specifier === 'string' ? specifier : undefined,
    referrer: typeof file === 'string' ? file : undefined,
  };
}

/** The package and the path in it a bare specifier names, or undefined for a relative, absolute, URL or builtin one. */
function splitSpecifier(specifier: string): { name: string; subpath: string } | undefined {
  if (/^[./#]|:/.test(specifier) || isAbsolute(specifier) || isBuiltin(specifier)) return undefined;
  const parts = specifier.split('/');
  const name = parts.splice(0, specifier.startsWith('@') ? 2 : 1).join('/');
  return { name, subpath: parts.length > 0 ? `./${parts.join('/')}` : '.' };
}

function readManifest(dir: string): Manifest | undefined {
  return readJson(join(dir, 'package.json'));
}

function readJson(path: string): Manifest | undefined {
  try {
    return JSON.parse(readFileSync(path, 'utf8')) as Manifest;
  } catch {
    return undefined;
  }
}

/** The package.json of a package as Node resolution finds it from `from`. */
function installedManifest(name: string, from: string): Manifest | undefined {
  const holder = findAncestorDirectory(from, (dir) => readManifest(join(dir, 'node_modules', name)) !== undefined);
  return holder === undefined ? undefined : readManifest(join(holder, 'node_modules', name));
}

/** The name `--projects` takes: the one putnami.json gives, else the package's. */
function projectName(dir: string, manifest: Manifest): string {
  return readJson(join(dir, 'putnami.json'))?.name ?? manifest.name ?? '.';
}

function isWorkspacePackage(name: string): boolean {
  try {
    const project = getProject(name);
    return project !== undefined && !project.path.startsWith(join(getWorkspaceRoot(), 'node_modules'));
  } catch {
    // Outside a workspace, no package is one of its projects.
    return false;
  }
}

/** Whether an exports key, which may hold one `*`, names a subpath. */
function covers(key: string, subpath: string): boolean {
  const [prefix = '', suffix] = key.split('*');
  if (suffix === undefined) return key === subpath;
  return subpath.length >= key.length && subpath.startsWith(prefix) && subpath.endsWith(suffix);
}

/** The paths the exports of a package declare, or undefined without exports: every file can then be imported. */
function exportedPaths({ exports }: Manifest): string[] | undefined {
  if (exports === undefined || exports === null) return undefined;
  const paths =
    typeof exports === 'object'
      ? Object.entries(exports).flatMap(([key, target]) => (key.startsWith('.') && target !== null ? [key] : []))
      : [];
  return paths.length > 0 || Object.keys(exports).length === 0 ? paths : ['.'];
}
