// The files of a Next.js app and of the workspace around it: the walk that
// lists an app's sources, the app directory, the import alias of its
// tsconfig, and the resolution of an import specifier to a file.
import { existsSync, readdirSync, readFileSync, statSync } from 'node:fs';
import { join, posix } from 'node:path';

/** Directories no walk enters, besides hidden ones. */
const SKIPPED = new Set(['node_modules', 'dist', 'out', 'build', 'coverage', 'testdata']);

/** Hidden folders that hold outputs or a tool's state, which even a walk of
 * hidden directories leaves out. */
const HIDDEN_OUTPUTS = new Set(['.git', '.next', '.vercel', '.turbo', '.putnami', '.gen', '.netlify']);

/** Source file extensions, in the order an import without one resolves them. */
export const SOURCE_EXTENSIONS = ['.ts', '.tsx', '.js', '.jsx', '.mjs', '.cjs'];

/** The Next.js config names that mark an app directory. */
export const NEXT_CONFIGS = [
  'next.config.js',
  'next.config.mjs',
  'next.config.cjs',
  'next.config.ts',
  'next.config.mts',
];

/** Lists the files under dir, workspace-relative and sorted, skipping
 * dependencies, outputs and, unless `hidden` is set, hidden directories, such
 * as `.well-known` under an app directory. */
export function walkFiles(root: string, dir: string, hidden = false): string[] {
  const out: string[] = [];
  const visit = (rel: string) => {
    let entries: string[];
    try {
      entries = readdirSync(join(root, rel));
    } catch {
      return;
    }
    for (const name of entries.sort()) {
      const child = rel === '' || rel === '.' ? name : `${rel}/${name}`;
      let isDir = false;
      try {
        isDir = statSync(join(root, child)).isDirectory();
      } catch {
        continue;
      }
      if (isDir) {
        if ((name.startsWith('.') && !hidden) || SKIPPED.has(name) || HIDDEN_OUTPUTS.has(name)) continue;
        visit(child);
      } else {
        out.push(child);
      }
    }
  };
  visit(dir);
  return out;
}

/** The Next.js apps under root: each directory with a Next.js config and a
 * package.json that depends on next, workspace-relative, "." for the root. */
export function findApps(root: string): string[] {
  const apps: string[] = [];
  for (const file of walkFiles(root, '.')) {
    const base = posix.basename(file);
    if (!NEXT_CONFIGS.includes(base)) continue;
    const dir = posix.dirname(file);
    const pkg = readJSON(join(root, dir, 'package.json'));
    const deps = { ...(pkg?.['dependencies'] as object), ...(pkg?.['devDependencies'] as object) };
    if ('next' in deps && !apps.includes(dir)) apps.push(dir);
  }
  return apps.sort();
}

/** The App Router directory of an app: app/ or src/app/, workspace-relative. */
export function appDirOf(root: string, app: string): string | null {
  for (const rel of ['app', 'src/app']) {
    const dir = app === '.' ? rel : `${app}/${rel}`;
    if (existsSync(join(root, dir)) && statSync(join(root, dir)).isDirectory()) return dir;
  }
  return null;
}

/** The pages/ directory of an app, the Pages Router, or null. */
export function pagesDirOf(root: string, app: string): string | null {
  for (const rel of ['pages', 'src/pages']) {
    const dir = app === '.' ? rel : `${app}/${rel}`;
    if (existsSync(join(root, dir)) && statSync(join(root, dir)).isDirectory()) return dir;
  }
  return null;
}

export function readJSON(file: string): Record<string, unknown> | null {
  try {
    return JSON.parse(readFileSync(file, 'utf8')) as Record<string, unknown>;
  } catch {
    return null;
  }
}

/** The alias prefixes of an app's tsconfig paths, such as "@/" → "" for
 * `"@/*": ["./*"]`, mapping to app-relative directories. */
export function aliasesOf(root: string, app: string): Map<string, string> {
  const out = new Map<string, string>();
  const text = (() => {
    try {
      return readFileSync(join(root, app, 'tsconfig.json'), 'utf8');
    } catch {
      return '';
    }
  })();
  // tsconfig allows comments and trailing commas: strip them before parsing.
  const cleaned = text
    .replace(/("(?:\\.|[^"\\])*")|\/\/[^\n]*|\/\*[\s\S]*?\*\//g, (m, str) => str ?? '')
    .replace(/,\s*([}\]])/g, '$1');
  let paths: Record<string, string[]> = {};
  try {
    paths = (JSON.parse(cleaned || '{}')?.compilerOptions?.paths ?? {}) as Record<string, string[]>;
  } catch {
    paths = {};
  }
  for (const [pattern, targets] of Object.entries(paths)) {
    const target = targets[0];
    if (!pattern.endsWith('/*') || !target?.endsWith('/*')) continue;
    out.set(
      pattern.slice(0, -1),
      posix
        .normalize(target.slice(0, -1))
        .replace(/^\.\/?/, '')
        .replace(/^\.$/, ''),
    );
  }
  return out;
}

/** Resolves an import specifier of the file `from` to a workspace-relative
 * file of the app, or null for a package or a file that does not exist. */
export function resolveImport(
  root: string,
  app: string,
  aliases: Map<string, string>,
  from: string,
  specifier: string,
): string | null {
  for (const c of importCandidates(app, aliases, from, specifier)) {
    try {
      if (statSync(join(root, c)).isFile()) return c;
    } catch {
      // next candidate
    }
  }
  return null;
}

/** The workspace-relative files a relative or alias import specifier may
 * name, in the order they resolve, whether they exist or not; none for a
 * package. */
export function importCandidates(app: string, aliases: Map<string, string>, from: string, specifier: string): string[] {
  let base: string | null = null;
  if (specifier.startsWith('./') || specifier.startsWith('../')) {
    base = posix.normalize(posix.join(posix.dirname(from), specifier));
  } else {
    for (const [prefix, dir] of aliases) {
      if (specifier.startsWith(prefix)) {
        base = posix.normalize(posix.join(app, dir, specifier.slice(prefix.length)));
        break;
      }
    }
  }
  if (base === null) return [];
  return [base, ...SOURCE_EXTENSIONS.map((e) => base + e), ...SOURCE_EXTENSIONS.map((e) => `${base}/index${e}`)];
}

export function isSource(path: string): boolean {
  return SOURCE_EXTENSIONS.some((e) => path.endsWith(e)) && !path.endsWith('.d.ts');
}

/** Whether a workspace-relative path lies in the app at the workspace-relative
 * directory app, "." for the root. */
export function insideApp(app: string, path: string): boolean {
  return app === '.' ? !path.startsWith('../') : path.startsWith(`${app}/`);
}
