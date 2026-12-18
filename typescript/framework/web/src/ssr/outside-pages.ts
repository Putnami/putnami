import { existsSync, lstatSync, readdirSync, readFileSync, realpathSync } from 'node:fs';
import { dirname, isAbsolute, join, posix, relative, sep } from 'node:path';

/**
 * A pages folder outside the project directory: its path relative to the
 * project, in the `../` form a `filePatterns` entry is written in.
 */
export interface OutsidePagesFolder {
  /** Absolute path of the folder. */
  path: string;
  /** Path relative to the project, slash-separated, starting with `../`. */
  relativePath: string;
}

/** The `putnami.json` fields the check reads. */
export interface DeclaringConfig {
  extensions?: string[];
  options?: Record<string, Record<string, unknown>>;
}

/** The extension whose tasks run the generate step. */
const typescriptExtension = '@putnami/typescript';

/** The variable the CLI sets for a hook its cached task runs. */
export const CACHED_TASK_ENV = 'PUTNAMI_CACHED_TASK';

function toSlash(path: string): string {
  return path.split(sep).join('/');
}

function isOutside(rel: string): boolean {
  return rel === '..' || rel.startsWith('../') || isAbsolute(rel);
}

/**
 * The folders among `folders` that lie outside `projectRoot`. A folder inside
 * the project is keyed and watched by the extension's own inputs.
 */
export function outsidePagesFolders(projectRoot: string, folders: string[]): OutsidePagesFolder[] {
  const outside: OutsidePagesFolder[] = [];
  for (const path of folders) {
    const rel = toSlash(relative(projectRoot, path));
    if (isOutside(rel)) outside.push({ path, relativePath: rel });
  }
  return outside;
}

/**
 * The `filePatterns` of the extension layer: `options["@putnami/typescript"]`,
 * or the layer a reference of the project's `extensions` names, such as
 * `/typescript/extension`. The generate step of every command keys on that
 * layer alone, not on a command layer such as `options.build`.
 */
export function declaredFilePatterns(config: DeclaringConfig | undefined): string[] {
  const layers = new Set([typescriptExtension]);
  for (const ref of config?.extensions ?? []) {
    if (!ref.startsWith('@')) layers.add(ref);
  }
  const patterns: string[] = [];
  for (const layer of layers) {
    const values = config?.options?.[layer]?.['filePatterns'];
    if (!Array.isArray(values)) continue;
    for (const value of values) {
      if (typeof value === 'string' && value !== '') patterns.push(value);
    }
  }
  return patterns;
}

/**
 * Whether `pattern` selects every file below the project-relative folder
 * `rel`: the folder followed by a globstar, alone or with a star after it,
 * with an optional `git:` prefix. A pattern that names a folder above it is
 * not counted: it stops at the root of every project nested in that folder,
 * which may hold the pages.
 */
export function patternCoversFolder(pattern: string, rel: string): boolean {
  const p = pattern.startsWith('git:') ? pattern.slice(4) : pattern;
  const base = p.endsWith('/**') ? p.slice(0, -3) : p.endsWith('/**/*') ? p.slice(0, -5) : undefined;
  if (base === undefined || base.includes('*') || base.startsWith('!')) return false;
  return posix.normalize(base) === posix.normalize(rel);
}

/**
 * The outside pages folders that no declared pattern covers. Their files are
 * in no cache key and no watch, so a build would replay a stale result and a
 * dev server would not rebuild on an edit.
 */
export function undeclaredOutsideFolders(
  folders: OutsidePagesFolder[],
  config: DeclaringConfig | undefined,
): OutsidePagesFolder[] {
  const patterns = declaredFilePatterns(config);
  return folders.filter((folder) => !patterns.some((pattern) => patternCoversFolder(pattern, folder.relativePath)));
}

/**
 * The error a cached task reports for outside pages folders it cannot key:
 * one outside the workspace, which no cache key reads, declared or not, or one
 * no `filePatterns` declares, with the line that declares it.
 */
export function outsidePagesError(
  workspaceRoot: string,
  projectRoot: string,
  folders: OutsidePagesFolder[],
  config: DeclaringConfig | undefined,
): string | undefined {
  const workspace = realOrSelf(workspaceRoot);
  const beyond = folders.filter((folder) => isOutside(toSlash(relative(workspace, realOrSelf(folder.path)))));
  if (beyond.length > 0) {
    return `Pages folder ${beyond.map((f) => f.relativePath).join(', ')} lies outside the workspace (${workspaceRoot}): no cache key or watch reads it. Move it into the workspace.`;
  }
  const undeclared = undeclaredOutsideFolders(folders, config);
  if (undeclared.length === 0) return undefined;
  const patterns = undeclared.map((folder) => `"${folder.relativePath}/**"`).join(', ');
  return (
    `Pages folder ${undeclared.map((f) => f.relativePath).join(', ')} lies outside the project ${projectRoot}, ` +
    'and no filePatterns declares it, so the build cache would replay a stale result and putnami serve would not rebuild on an edit there. ' +
    `Declare it in putnami.json: "options": { "${typescriptExtension}": { "filePatterns": [${patterns}] } }.`
  );
}

function realOrSelf(path: string): string {
  try {
    return realpathSync(path);
  } catch {
    return path;
  }
}

/** The package root above a resolved module file: the nearest folder whose package.json is named `name`. */
function packageRoot(file: string, name: string): string | undefined {
  let dir = dirname(file);
  for (;;) {
    const manifest = join(dir, 'package.json');
    if (existsSync(manifest)) {
      try {
        if ((JSON.parse(readFileSync(manifest, 'utf8')) as { name?: string }).name === name) return realpathSync(dir);
      } catch {
        // An unreadable manifest names no package: keep climbing.
      }
    }
    const parent = dirname(dir);
    if (parent === dir) return undefined;
    dir = parent;
  }
}

/** Where `specifier` resolves its package from `dir`, or undefined when it does not resolve. */
export type PackageResolver = (specifier: string, dir: string) => string | undefined;

const bunResolver: PackageResolver = (specifier, dir) => {
  try {
    return Bun.resolveSync(specifier, dir);
  } catch {
    return undefined;
  }
};

const importsWeb = /(?:from\s*|import\s*\(\s*|import\s+)['"]@putnami\/web(?:\/[^'"]*)?['"]/;

/** The TypeScript files below `dir` that import `@putnami/web`, relative to `dir`. */
function filesImportingWeb(dir: string, prefix = ''): string[] {
  const found: string[] = [];
  let entries: string[];
  try {
    entries = readdirSync(dir);
  } catch {
    return found;
  }
  for (const name of entries.sort()) {
    if (name === 'node_modules' || name.startsWith('.')) continue;
    const path = join(dir, name);
    const rel = prefix ? `${prefix}/${name}` : name;
    let stats: ReturnType<typeof lstatSync>;
    try {
      // A link is not followed: a linked folder can loop back on its parent.
      stats = lstatSync(path);
    } catch {
      continue;
    }
    if (stats.isDirectory()) {
      found.push(...filesImportingWeb(path, rel));
    } else if (/\.(ts|tsx)$/.test(name) && importsWeb.test(readFileSync(path, 'utf8'))) {
      found.push(rel);
    }
  }
  return found;
}

/**
 * The error a build reports when a page under an outside folder imports
 * `@putnami/web` and that import does not resolve, from the folder, to the
 * copy the project resolves. The client build maps the project's copy to its
 * browser entry only, so another copy, or none, fails later on a Node.js
 * builtin and names framework files alone.
 */
export function webResolutionError(
  projectRoot: string,
  folders: OutsidePagesFolder[],
  resolve: PackageResolver = bunResolver,
): string | undefined {
  const projectEntry = resolve('@putnami/web', projectRoot);
  const projectCopy = projectEntry ? packageRoot(projectEntry, '@putnami/web') : undefined;
  const problems: string[] = [];
  for (const folder of folders) {
    const importers = filesImportingWeb(folder.path);
    if (importers.length === 0) continue;
    const entry = resolve('@putnami/web', folder.path);
    const copy = entry ? packageRoot(entry, '@putnami/web') : undefined;
    if (copy && copy === projectCopy) continue;
    const file = `${folder.relativePath}/${importers[0]}`;
    problems.push(
      copy
        ? `${file} imports @putnami/web, which resolves from ${folder.relativePath} to ${copy}, not to the project's copy ${projectCopy ?? '(none)'}`
        : `${file} imports @putnami/web, which does not resolve from ${folder.relativePath}`,
    );
  }
  if (problems.length === 0) return undefined;
  return `${problems.join('; ')}. Add @putnami/web to the dependencies of the package that holds the folder, at the project's version, and install.`;
}
