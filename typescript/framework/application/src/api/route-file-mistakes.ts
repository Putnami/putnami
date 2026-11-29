import { readFileSync } from 'node:fs';
import { type FrameworkMistake, formatMistake, frameworkDocs } from '@putnami/runtime';
import { getProjectRoot, joinPath, joinPosixPath, relativePath, toPosixPath } from '@putnami/utils';
import { emitLog } from '@putnami/utils/hooks';
import { Glob } from 'bun';

/** A scanned file that reads as a route file but does not match a route file name. */
export interface MisnamedRouteFile {
  /** The file, relative to the project root. */
  readonly file: string;
  /** The name the file must take to be served, relative to the project root. */
  readonly expected: string;
}

const SOURCE_FILES = '**/*.{ts,tsx,js,jsx,mts,cts,mjs,cjs}';
const SOURCE_EXTENSION = /\.(?:ts|tsx|js|jsx|mts|cts|mjs|cjs)$/i;
const PARAMETER_FILE = /^\[(?:\.\.\.)?[A-Za-z_][A-Za-z0-9_]*\]$/;

/**
 * The files of a scanned route folder that a router skips although their name
 * reads as a route file: a route file name with another case or extension
 * (`GET.ts`, `get.tsx`, `page.ts`), and a path parameter written as a file
 * (`[id].ts`) instead of a folder. `routeFiles` lists the exact names the
 * router serves; `primary` is the one a parameter file becomes. With
 * `caseSensitive`, a name in another case is left alone, for a folder where
 * `Page.tsx` can be a component. These are candidates: a caller keeps the ones
 * whose module is a route (it exports an endpoint or a component), so a helper
 * with a route-like name is left alone. With `dotted`, a name whose last segment is
 * a route file (`users.get.ts`) reads as that route file in a folder
 * (`users/get.ts`). Runs at generation time only: a served request never
 * scans.
 */
export function findMisnamedRouteFiles(
  scanPath: string,
  routeFiles: readonly string[],
  primary: string,
  options: { caseSensitive?: boolean; dotted?: boolean } = {},
): MisnamedRouteFile[] {
  const fold = (name: string) => (options.caseSensitive ? name : name.toLowerCase());
  const exact = new Set(routeFiles);
  const byBase = new Map(routeFiles.map((name) => [fold(name.replace(SOURCE_EXTENSION, '')), name]));
  const root = getProjectRoot();
  const misnamed: MisnamedRouteFile[] = [];
  for (const scanned of new Glob(SOURCE_FILES).scanSync({ cwd: scanPath })) {
    const file = toPosixPath(scanned);
    const slash = file.lastIndexOf('/');
    const directory = slash === -1 ? '' : file.slice(0, slash);
    const name = file.slice(slash + 1);
    if (exact.has(name)) continue;
    const base = name.replace(SOURCE_EXTENSION, '');
    let expected: string | undefined;
    if (PARAMETER_FILE.test(base)) {
      expected = joinPosixPath(directory, base, primary);
    } else if (!base.includes('.')) {
      const expectedName = byBase.get(fold(base));
      if (expectedName) expected = joinPosixPath(directory, expectedName);
    } else if (options.dotted) {
      // `users.get.ts`; another dotted name is another kind of file (`get.test.ts`, `get.d.ts`).
      const dot = base.lastIndexOf('.');
      const expectedName = byBase.get(fold(base.slice(dot + 1)));
      if (expectedName) expected = joinPosixPath(directory, ...base.slice(0, dot).split('.'), expectedName);
    }
    if (expected) {
      misnamed.push({
        file: toPosixPath(relativePath(root, joinPath(scanPath, file))),
        expected: toPosixPath(relativePath(root, joinPath(scanPath, expected))),
      });
    }
  }
  return misnamed.sort((a, b) => a.file.localeCompare(b.file));
}

/**
 * The mistake a generation reports, once, for the misnamed route files it
 * found: the first file, its fix and the page, and every other file in `also`.
 * A hint, never a failure: the build stays green.
 */
export function misnamedRouteFileMistake(
  kind: 'api' | 'react',
  files: readonly [MisnamedRouteFile, ...MisnamedRouteFile[]],
): FrameworkMistake {
  const code = `${kind === 'api' ? 'application' : 'web'}.misnamed-route-file`;
  const docs =
    kind === 'api' ? frameworkDocs('api', 'route-file-conventions') : frameworkDocs('react-routing', 'route-files');
  const [first, ...rest] = files.map(
    (f): FrameworkMistake => ({
      code,
      message: `${f.file} is not a route file name, so no route serves it`,
      fix: `rename it to ${f.expected}`,
      docs,
      file: f.file,
    }),
  ) as [FrameworkMistake, ...FrameworkMistake[]];
  return rest.length > 0 ? { ...first, also: rest } : first;
}

const LOADERS: Readonly<Record<string, 'ts' | 'tsx' | 'js' | 'jsx'>> = {
  ts: 'ts',
  mts: 'ts',
  cts: 'ts',
  tsx: 'tsx',
  js: 'js',
  mjs: 'js',
  cjs: 'js',
  jsx: 'jsx',
};

/**
 * The names a module exports, parsed from its source without running it
 * (comments and strings do not count). A source its extension cannot parse,
 * such as JSX in a `.ts` file, is parsed again as TSX. `undefined` when the
 * file cannot be read or parsed.
 */
export function exportedNames(absolutePath: string): string[] | undefined {
  let source: string;
  try {
    source = readFileSync(absolutePath, 'utf8');
  } catch {
    return undefined;
  }
  const extension = absolutePath.slice(absolutePath.lastIndexOf('.') + 1).toLowerCase();
  for (const loader of new Set([LOADERS[extension] ?? 'tsx', 'tsx' as const])) {
    try {
      return new Bun.Transpiler({ loader }).scan(source).exports;
    } catch {
      // Try the next loader.
    }
  }
  return undefined;
}

/**
 * Warns each mistake a generation found as a hook log event. The message is
 * the whole terminal text (the fix, the page and the other files), since a
 * build forwards a log's level and message only; `data.mistake` carries the
 * structured value for a tool that reads the event.
 */
export function warnMistakes(mistakes: readonly FrameworkMistake[]): void {
  for (const mistake of mistakes) emitLog('warn', formatMistake(mistake), { mistake });
}
